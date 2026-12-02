package mqtt

// keepalive_panic_test.go 守护「保活协程里的 panic 不得崩掉整个网关」。
//
// keepaliveLoop 由 Connect 起在独立协程里，定期写 PINGREQ 并等 PINGRESP。
// 它持有的是底层 net.Conn（可能是 TLS/自定义包装），任何未预见的 panic 若
// 冒到进程顶层，会带走整个网关；即使协程带着 panic 退出，连接标志仍停在
// 「已连接」，外部看到的是「一直显示在线但再也发不出数据」。这里用一个写截止
// 时间必 panic 的 conn 精确触发该路径，断言 panic 被收敛成连接错误、断链。

import (
	"net"
	"strings"
	"testing"
	"time"
)

// panicDeadlineConn 在设置写截止时间时 panic，模拟畸形/已损坏的 conn 包装。
type panicDeadlineConn struct{ net.Conn }

func (panicDeadlineConn) SetWriteDeadline(time.Time) error {
	panic("boom: keepalive write deadline")
}

func TestKeepaliveLoopContainsPanic(t *testing.T) {
	base, peer := net.Pipe()
	defer peer.Close()

	c := New(Options{
		KeepAlive:  2 * time.Second, // interval = KeepAlive/2，下限 1s
		AckTimeout: 200 * time.Millisecond,
	})
	conn := panicDeadlineConn{Conn: base}
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	c.state.Store(2) // 已连接

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.keepaliveLoop(conn)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("keepaliveLoop did not exit after the panic")
	}

	if got := c.Stats().LastError; !strings.Contains(got, "keepalive panic") {
		t.Fatalf("LastError = %q, want it to record the keepalive panic", got)
	}
	// 连接必须被摘除：不要用「写失败」判断（net.Pipe 无缓冲，写会阻塞到
	// 超时，超时也返回错误，那样即使没关连接也会误判为已关闭）。
	if c.Stats().Connected {
		t.Fatal("client still marked connected after keepalive panic")
	}
	c.mu.Lock()
	cur := c.conn
	c.mu.Unlock()
	if cur != nil {
		t.Fatal("connection was not dropped after keepalive panic")
	}
}
