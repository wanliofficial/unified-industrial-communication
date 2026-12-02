package opcuaserver

// write_timeout_test.go 守护「客户端只连不读不得让服务端 Write 永久阻塞」。
//
// 客户端完成握手后若停止读取，内核发送缓冲会被填满，服务端的 Write 会永久
// 阻塞——一个协程和它占的 MaxClients 名额就此泄漏。session.write 在每次写前
// 设置写截止时间，读不动的客户端会被断开。用 net.Pipe（同步内存管道，Write 会
// 一直阻塞到对端读）精确复现「对端不读」，不依赖真实 socket 缓冲大小。

import (
	"errors"
	"net"
	"testing"
	"time"
)

// TestWriteTimeoutDefault：未配置时用默认 10s（0 不能变成「没有超时」）。
func TestWriteTimeoutDefault(t *testing.T) {
	srv, err := New(Config{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if got := srv.writeTimeout(); got != 10*time.Second {
		t.Fatalf("writeTimeout() = %v, want 10s", got)
	}
}

// TestSessionWriteSucceeds：对端正常读取时，写在超时前完成（正对照，防「把
// 截止时间设成过去」这类改错把一切写都打死）。
func TestSessionWriteSucceeds(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	// 对端持续读取。
	go func() {
		buf := make([]byte, 64)
		for {
			if _, err := clientConn.Read(buf); err != nil {
				return
			}
		}
	}()

	sess := &session{conn: serverConn, writeTimeout: time.Second}
	done := make(chan error, 1)
	go func() {
		_, err := sess.write([]byte("hello"))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("write to reading peer should succeed, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write to reading peer blocked")
	}
}

// TestSessionWriteTimesOutWhenPeerStalls：对端不读时写必须在超时后返回错误，
// 而不是永久阻塞。
func TestSessionWriteTimesOutWhenPeerStalls(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	// 故意不读 clientConn。

	sess := &session{conn: serverConn, writeTimeout: 100 * time.Millisecond}
	done := make(chan error, 1)
	go func() {
		_, err := sess.write([]byte("blocked"))
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("write to stalled peer must fail after the write deadline, got nil")
		}
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			// net.Pipe 的截止时间错误是 *net.OpError 且 Timeout()==true。
			// 只要不是超时错误就说明「写超时」没生效（可能是被别的错误掩盖）。
			t.Fatalf("want timeout error from stalled write, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write to stalled peer blocked forever (write deadline not applied)")
	}
}
