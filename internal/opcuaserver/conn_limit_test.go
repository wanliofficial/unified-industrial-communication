package opcuaserver

// conn_limit_test.go 守护「并发连接不得无上限，否则远程 DoS」。
//
// acceptLoop 每条连接起一个协程解析不可信字节。没有上限时，任何能连上端口
// 的人都能开成千上万条 TCP 连接，把 goroutine/内存吃光。这里用 MaxClients=1
// 精确触发：第一条连接占用槽位，第二条被立刻回绝（连接关闭），释放后新连接
// 又能被接受——既证明上限生效，也证明它不是「永久拒绝」。

import (
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// logBuf 是并发安全的日志缓冲。
type logBuf struct {
	mu  sync.Mutex
	str []string
}

func (b *logBuf) logf(msg string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.str = append(b.str, msg)
}

func (b *logBuf) contains(msg string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.str {
		if s == msg {
			return true
		}
	}
	return false
}

// snapshot 在锁内复制当前日志。诊断信息绝不能直接 `%v` 这个结构体——acceptLoop
// 可能正并发 logf，reflect 读字段会与写竞争（-race 下会被判成数据竞争）。
func (b *logBuf) snapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.str...)
}

// newLimitedServer 起一个 MaxClients=1 的最小服务端。
func newLimitedServer(t *testing.T) (*Server, *logBuf) {
	t.Helper()
	logs := &logBuf{}
	srv, err := New(Config{
		Addr:       "127.0.0.1:0",
		MaxClients: 1,
		Log:        logs.logf,
	})
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, logs
}

// dialRaw 拨到测试服务端，返回裸连接。
func dialRaw(t *testing.T, srv *Server) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

// isClosedByPeer 判断连接是否已被对端关闭（读到 EOF）。
func isClosedByPeer(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var b [1]byte
	_, err := c.Read(b[:])
	return err == io.EOF
}

// TestConnLimitRejectsBeyondMax 钉住并发连接上限：占满后新连接被立刻关闭，
// 且拒绝被记录；释放后新连接又能被接受。
func TestConnLimitRejectsBeyondMax(t *testing.T) {
	srv, logs := newLimitedServer(t)

	// 第一条连接：占用唯一槽位，保持打开。
	first := dialRaw(t, srv)
	defer first.Close()

	// 等第一条被 accept 并占住槽位；用「第二条必被拒」作为最终判据 + 轻轮询。
	deadline := time.Now().Add(2 * time.Second)
	for {
		second := dialRaw(t, srv)
		closed := isClosedByPeer(second)
		_ = second.Close()
		if closed {
			break // 被拒：符合预期
		}
		if time.Now().After(deadline) {
			t.Fatal("second connection was not rejected despite MaxClients=1")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 拒绝日志由 acceptLoop 在 conn.Close() 之后写：客户端先观测到 EOF、日志后落，
	// 因此不能「一读到 EOF 就断言日志已在」——那是高负载下必现的假红。这里给日志
	// 一个短暂的落盘窗口（判据不变：拒绝必须被记录），失败时用 snapshot 避免与
	// 并发的 logf 产生 reflect 读竞争。
	rejectDeadline := time.Now().Add(2 * time.Second)
	for !logs.contains("opcua_conn_rejected") {
		if time.Now().After(rejectDeadline) {
			t.Fatalf("rejected connection not logged: %v", logs.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 释放槽位后，新连接应被接受（不是永久拒绝）。
	_ = first.Close()
	accepted := false
	deadline = time.Now().Add(2 * time.Second)
	for !accepted && time.Now().Before(deadline) {
		c := dialRaw(t, srv)
		_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		var b [1]byte
		_, rerr := c.Read(b[:])
		_ = c.Close()
		if rerr != io.EOF {
			accepted = true // 被接受：读阻塞到超时，而不是立刻 EOF
		}
	}
	if !accepted {
		t.Fatal("server kept rejecting connections after a slot was released")
	}
}
