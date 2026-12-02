package httpapi

// sse_writedeadline_test.go 守护 SSE 的「每写截止时间」：客户端打开流后停止读取、
// 又不主动断开时，服务端写会随发送缓冲区填满而阻塞。管理 HTTP 刻意不设全局
// WriteTimeout（SSE 要能写数小时），若不设每写截止，该连接的处理协程会被一个
// 「不读的客户端」永久占住。sseFlushWrite 在每次写前设一个写截止时间，写不动
// 就返回错误、handler 结束、连接被回收。

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeFlushRW 是一个最小的 ResponseWriter+Flusher，用来单测 sseFlushWrite 的
// 错误传播与 flush 行为（ResponseController 对它返回 NotSupported，被忽略）。
type fakeFlushRW struct {
	header  http.Header
	err     error
	flushed bool
}

func (f *fakeFlushRW) Header() http.Header         { return f.header }
func (f *fakeFlushRW) Write(p []byte) (int, error) { return len(p), f.err }
func (f *fakeFlushRW) WriteHeader(int)             {}
func (f *fakeFlushRW) Flush()                      { f.flushed = true }

// TestSSEFlushWritePropagatesError：写错误必须原样返回，且失败时不 flush。
func TestSSEFlushWritePropagatesError(t *testing.T) {
	want := errors.New("write boom")
	fw := &fakeFlushRW{header: http.Header{}, err: want}
	got := sseFlushWrite(fw, fw, func() error { return want })
	if !errors.Is(got, want) {
		t.Fatalf("error = %v, want %v", got, want)
	}
	if fw.flushed {
		t.Fatal("must not flush after a write error")
	}
}

// TestSSEFlushWriteFlushesOnSuccess：写成功必须 flush，把数据立刻推给客户端。
func TestSSEFlushWriteFlushesOnSuccess(t *testing.T) {
	fw := &fakeFlushRW{header: http.Header{}}
	if err := sseFlushWrite(fw, fw, func() error { return nil }); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !fw.flushed {
		t.Fatal("successful write must flush")
	}
}

// TestSSEWriteDeadlineReapsStalledClient：真实连接上，客户端只发请求、不读响应，// handler 持续写大块 SSE；写截止时间一到，写失败、handler 必须结束，而不是无限
// 阻塞在一个不读的客户端上。
func TestSSEWriteDeadlineReapsStalledClient(t *testing.T) {
	old := sseWriteTimeout
	sseWriteTimeout = 150 * time.Millisecond
	defer func() { sseWriteTimeout = old }()

	done := make(chan struct{})
	payload := strings.Repeat("x", 256<<10) // 256KB/次，尽快填满发送/接收缓冲
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		for {
			err := sseFlushWrite(w, fl, func() error {
				return writeSSE(w, "ev", "", payload)
			})
			if err != nil {
				close(done)
				return
			}
		}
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
	case <-done:
		// 写截止时间触发、handler 返回——连接不会因「不读的客户端」而泄漏。
	case <-time.After(8 * time.Second):
		t.Fatal("SSE handler still blocked on a non-reading client; write deadline not effective")
	}
}

// deadlineRW 记录被设置的写截止时间，用来验证 statusWriter 能把 ResponseController
// 的截止时间透传到底层连接（生产路径 SSE handler 拿到的就是 statusWriter）。
type deadlineRW struct {
	http.ResponseWriter
	got time.Time
	set bool
}

func (d *deadlineRW) SetWriteDeadline(t time.Time) error { d.got, d.set = t, true; return nil }
func (d *deadlineRW) Flush()                             {}

// TestStatusWriterUnwrapReachesDeadline：statusWriter 必须实现 Unwrap，否则
// http.ResponseController 在它这层就报 NotSupported，SSE 的写截止永远不会下发到
// 真实连接。这里用实现了 SetWriteDeadline 的底层 writer 断言截止时间一路到达。
func TestStatusWriterUnwrapReachesDeadline(t *testing.T) {
	code := 0
	under := &deadlineRW{ResponseWriter: httptest.NewRecorder()}
	sw := &statusWriter{ResponseWriter: under, code: &code}
	want := time.Now().Add(time.Second)
	if err := http.NewResponseController(sw).SetWriteDeadline(want); err != nil {
		t.Fatalf("SetWriteDeadline through statusWriter failed: %v", err)
	}
	if !under.set || !under.got.Equal(want) {
		t.Fatalf("deadline not delivered to underlying writer (set=%v got=%v want=%v)", under.set, under.got, want)
	}
}
