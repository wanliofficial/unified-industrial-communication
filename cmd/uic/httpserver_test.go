package main

// httpserver_test.go 守护管理 HTTP 服务端的超时配置，重点是 ReadTimeout：
// 它必须切断「发完头、声明 Content-Length 后慢速滴灌正文」的连接（ReadHeaderTimeout
// 只管头、IdleTimeout 只管请求之间空闲，二者都盖不住「请求进行中读 body」），
// 同时不得误伤 SSE 这类超过 ReadTimeout 的长时间写。

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// serveOnLoopback 在回环随机端口上启动 srv，返回监听地址。
func serveOnLoopback(t *testing.T, srv *http.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// TestManagementServerConfig：钉住超时装配，尤其 ReadTimeout 必须为正、WriteTimeout
// 必须为 0（SSE 长连接，不能设写超时）。
func TestManagementServerConfig(t *testing.T) {
	srv := newManagementServer("127.0.0.1:0", http.NewServeMux())
	if srv.ReadTimeout <= 0 {
		t.Fatal("ReadTimeout must be positive to bound slow request bodies")
	}
	if srv.ReadHeaderTimeout <= 0 {
		t.Fatal("ReadHeaderTimeout must be positive")
	}
	if srv.IdleTimeout <= 0 {
		t.Fatal("IdleTimeout must be positive")
	}
	if srv.MaxHeaderBytes <= 0 {
		t.Fatal("MaxHeaderBytes must be positive")
	}
	if srv.WriteTimeout != 0 {
		t.Fatal("WriteTimeout must stay 0: SSE long-lived responses must not be cut")
	}
}

// TestManagementServerReadTimeoutCutsSlowBody：发完头、声明正文长度后只发 1 字节
// 再挂起，处理协程必须被 ReadTimeout 及时唤醒（否则会无限期占住连接槽）。
func TestManagementServerReadTimeoutCutsSlowBody(t *testing.T) {
	handlerDone := make(chan struct{})
	srv := newManagementServer("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body) // 慢速正文会一直阻塞到这里
		close(handlerDone)
	}))
	srv.ReadTimeout = 200 * time.Millisecond
	srv.ReadHeaderTimeout = 200 * time.Millisecond
	addr := serveOnLoopback(t, srv)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n"); err != nil {
		t.Fatalf("write headers: %v", err)
	}
	if _, err := conn.Write([]byte("x")); err != nil { // 只发 1 字节后挂起
		t.Fatalf("write partial body: %v", err)
	}

	select {
	case <-handlerDone:
		// ReadTimeout 触发，ReadAll 返回、handler 结束——正是我们要的收敛。
	case <-time.After(3 * time.Second):
		t.Fatal("handler blocked reading a slow body past ReadTimeout; the connection goroutine would leak")
	}
}

// TestManagementServerLongWriteSurvivesReadTimeout：SSE 式「写一半、停超过
// ReadTimeout、再写」必须两段都送达。这证明过期的读截止时间不会切断写方向，
// 即 ReadTimeout 与「不设 WriteTimeout」并不冲突。
func TestManagementServerLongWriteSurvivesReadTimeout(t *testing.T) {
	const first, second = "FIRSTCHUNK", "SECONDCHUNK"
	srv := newManagementServer("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, first)
		if fl != nil {
			fl.Flush()
		}
		time.Sleep(400 * time.Millisecond) // > ReadTimeout
		_, _ = io.WriteString(w, second)
		if fl != nil {
			fl.Flush()
		}
	}))
	srv.ReadTimeout = 200 * time.Millisecond
	srv.ReadHeaderTimeout = 200 * time.Millisecond
	addr := serveOnLoopback(t, srv)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatalf("write request: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var buf bytes.Buffer
	tmp := make([]byte, 128)
	for {
		n, rerr := conn.Read(tmp)
		buf.Write(tmp[:n])
		if bytes.Contains(buf.Bytes(), []byte(first)) && bytes.Contains(buf.Bytes(), []byte(second)) {
			return // 两段都收到
		}
		if rerr != nil {
			break
		}
	}
	t.Fatalf("did not receive both SSE-like chunks across ReadTimeout: %q", buf.String())
}
