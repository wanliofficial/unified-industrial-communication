package httpapi

// response_writedeadline_test.go 守护非 SSE 响应的「单次写回截止时间」：管理 HTTP
// 刻意不设全局 WriteTimeout（SSE 要能写数小时），普通请求/响应因此缺一道整体写
// 时限——客户端打开响应后停止读取、又不主动断开时，写会随内核发送缓冲区填满而
// 阻塞，处理协程与连接槽被无限期占住。writeWithDeadline 给这次写设一个截止，
// 写完（成败与否）清成零值，避免误伤 keep-alive 上的后续请求。

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// recordingDeadlineRW 记录每次被设置的写截止时间（按调用顺序），用来断言
// writeWithDeadline 的「先设未来时刻、后清零值」时序。ResponseController 需要
// 通过类型断言找到 SetWriteDeadline，这个假 writer 直接满足它。
type recordingDeadlineRW struct {
	http.ResponseWriter
	deadlines []time.Time
}

func (r *recordingDeadlineRW) SetWriteDeadline(t time.Time) error {
	r.deadlines = append(r.deadlines, t)
	return nil
}

func (r *recordingDeadlineRW) Flush() {}

// TestWriteJSONAppliesWriteDeadline：多数响应走 writeJSON（metrics/devices/audit/
// history 等，正是慢读者最可能卡住的大响应）。它必须经 writeWithDeadline 设截止，
// 否则这些响应仍会给慢读者无限期占住连接槽。
func TestWriteJSONAppliesWriteDeadline(t *testing.T) {
	rec := &recordingDeadlineRW{ResponseWriter: httptest.NewRecorder()}
	writeJSON(rec, http.StatusOK, map[string]any{"a": 1})
	if len(rec.deadlines) == 0 || rec.deadlines[0].IsZero() {
		t.Fatalf("writeJSON must set a write deadline, deadlines=%v", rec.deadlines)
	}
	if !rec.deadlines[len(rec.deadlines)-1].IsZero() {
		t.Fatal("writeJSON must clear the deadline after writing")
	}
}

// TestConfigGetAppliesWriteDeadline：直接写字节的端点（configGet/configVersion/
// bundle/diagnosticsArtifact）不走 writeJSON，必须各自经 writeWithDeadline。这里
// 经 ServeHTTP 走一遍 configGet，断言截止时间经 statusWriter.Unwrap 抵达底层 writer。
func TestConfigGetAppliesWriteDeadline(t *testing.T) {
	s, _ := newServer(t, Options{})
	rec := &recordingDeadlineRW{ResponseWriter: httptest.NewRecorder()}
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	if len(rec.deadlines) == 0 || rec.deadlines[0].IsZero() {
		t.Fatalf("configGet must set a write deadline via ServeHTTP, deadlines=%v", rec.deadlines)
	}
	if !rec.deadlines[len(rec.deadlines)-1].IsZero() {
		t.Fatal("configGet must clear the deadline after writing")
	}
}

// TestWriteWithDeadlineSetsThenClears：先设一个未来时刻的写截止，写完成后必须清成
// 零值。若不清，残留的（很快过期的）截止会让同一条 keep-alive 连接上的后续请求
// 一写就被打回。
func TestWriteWithDeadlineSetsThenClears(t *testing.T) {
	rec := &recordingDeadlineRW{ResponseWriter: httptest.NewRecorder()}
	if err := writeWithDeadline(rec, func() error { return nil }); err != nil {
		t.Fatalf("writeWithDeadline: %v", err)
	}
	if len(rec.deadlines) < 2 {
		t.Fatalf("deadlines recorded = %v, want at least set+clear", rec.deadlines)
	}
	if rec.deadlines[0].IsZero() {
		t.Fatalf("first deadline = zero, want a future time")
	}
	if !rec.deadlines[len(rec.deadlines)-1].IsZero() {
		t.Fatalf("last deadline = %v, want zero (cleared after write)", rec.deadlines[len(rec.deadlines)-1])
	}
}

// TestWriteWithDeadlinePropagatesError：写入错误必须原样返回。
func TestWriteWithDeadlinePropagatesError(t *testing.T) {
	rec := &recordingDeadlineRW{ResponseWriter: httptest.NewRecorder()}
	want := errors.New("write boom")
	if err := writeWithDeadline(rec, func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

// TestNonSSESlowReaderReaped：真实连接上，客户端只发请求、不读响应，handler 写一大块
// 数据；写截止时间一到，写失败、handler 返回，而不是无限阻塞在一个不读的客户端上。
func TestNonSSESlowReaderReaped(t *testing.T) {
	old := responseWriteTimeout
	responseWriteTimeout = 150 * time.Millisecond
	defer func() { responseWriteTimeout = old }()

	done := make(chan error, 1)
	payload := []byte(strings.Repeat("y", 8<<20)) // 8MB，必然填满发送/接收缓冲
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		done <- writeWithDeadline(w, func() error {
			_, err := w.Write(payload)
			return err
		})
	}))
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatalf("write request: %v", err)
	}
	// 之后一个字节都不读：让发送缓冲填满，服务端写最终阻塞。

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("write to a non-reading client returned nil error; want timeout/error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler still blocked writing to a non-reading client; write deadline not effective")
	}
}

// TestResponseWriteClearsDeadlineKeepsConnectionUsable：写完一个响应后必须清掉写
// 截止，否则同一条 keep-alive 连接上的下一个响应（若发生在原截止之后）会被立刻打回。
// 这里在同一连接上连发两次请求，中间等待超过 responseWriteTimeout，第二次仍必须成功。
func TestResponseWriteClearsDeadlineKeepsConnectionUsable(t *testing.T) {
	old := responseWriteTimeout
	responseWriteTimeout = 200 * time.Millisecond
	defer func() { responseWriteTimeout = old }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)

	// 第一次请求。
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatalf("write request 1: %v", err)
	}
	resp1, err := http.ReadResponse(br, req)
	if err != nil {
		t.Fatalf("read response 1: %v", err)
	}
	if _, err := io.Copy(io.Discard, resp1.Body); err != nil {
		t.Fatalf("drain response 1: %v", err)
	}
	_ = resp1.Body.Close()

	// 等到超过第一次写的截止时间，验证它确实被清掉了（否则第二次写会立刻超时）。
	time.Sleep(300 * time.Millisecond)

	// 第二次请求，复用同一 TCP 连接。
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("write request 2: %v", err)
	}
	resp2, err := http.ReadResponse(br, req)
	if err != nil {
		t.Fatalf("read response 2 (deadline likely not cleared): %v", err)
	}
	if _, err := io.Copy(io.Discard, resp2.Body); err != nil {
		t.Fatalf("second response truncated (stale write deadline left set): %v", err)
	}
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("second response status = %d, want 200", resp2.StatusCode)
	}
	_ = resp2.Body.Close()
}
