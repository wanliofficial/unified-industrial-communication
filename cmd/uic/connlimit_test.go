package main

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeConn 是测试用的最小 net.Conn：只关心 Close 是否被调用、RemoteAddr 是什么，
// 其余方法满足接口即可（回调不会读写）。
type fakeConn struct {
	id     int
	addr   string
	closed bool
	mu     sync.Mutex
}

func (c *fakeConn) RemoteAddr() net.Addr { return fakeAddr{c.addr} }
func (c *fakeConn) LocalAddr() net.Addr  { return fakeAddr{"127.0.0.1:0"} }
func (c *fakeConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}
func (c *fakeConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}
func (c *fakeConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *fakeConn) Write(b []byte) (int, error)      { return len(b), nil }
func (c *fakeConn) SetDeadline(time.Time) error      { return nil }
func (c *fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fakeConn) SetWriteDeadline(time.Time) error { return nil }

type fakeAddr struct{ s string }

func (a fakeAddr) Network() string { return "tcp" }
func (a fakeAddr) String() string  { return a.s }

// net.Conn 接口满足性。
var _ net.Conn = (*fakeConn)(nil)

func newTestLogger() (*slog.Logger, *strings.Builder) {
	var buf strings.Builder
	h := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})
	return slog.New(h), &buf
}

// TestHTTPConnLimiterRejectsBeyondMax 走真实的 newHTTPConnLimiter 回调，验证：
// 上限内的连接放行、超限的新连接被立即关闭并记日志、关闭后名额被释放可再用，
// StateHijacked 同样释放名额。
func TestHTTPConnLimiterRejectsBeyondMax(t *testing.T) {
	log, buf := newTestLogger()
	const max = 2
	cs := newHTTPConnLimiter(max, log)

	c1 := &fakeConn{id: 1, addr: "10.0.0.1:1"}
	c2 := &fakeConn{id: 2, addr: "10.0.0.2:2"}
	c3 := &fakeConn{id: 3, addr: "10.0.0.3:3"}

	// 两条上限内：放行。
	cs(c1, http.StateNew)
	cs(c2, http.StateNew)
	if c1.isClosed() || c2.isClosed() {
		t.Fatal("connections within the limit must not be closed")
	}

	// 第三条超限：必须被关闭 + 记日志。真实生命周期里，这条被拒的连接在 conn.serve
	// 的 defer 里随后也会发 StateClosed——名额正是靠它回退，拒绝分支不得抢先 -1。
	buf.Reset()
	cs(c3, http.StateNew)
	if !c3.isClosed() {
		t.Fatal("connection beyond the limit must be closed")
	}
	if !strings.Contains(buf.String(), "http_conn_rejected") {
		t.Fatalf("rejection must be logged, got: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "10.0.0.3:3") {
		t.Fatalf("rejection log must carry the remote addr, got: %s", buf.String())
	}
	buf.Reset()
	cs(c3, http.StateClosed)

	// c1 关闭后释放一个名额；再开一条新的应当放行（证明计数正确回退）。
	// 真实生命周期：conn.serve 的 defer 在 c.close() 之后必然补发 StateClosed，
	// 名额正是在这里回退（拒绝分支不得抢先 -1，否则会被双扣）。
	cs(c1, http.StateClosed)
	c4 := &fakeConn{id: 4, addr: "10.0.0.4:4"}
	cs(c4, http.StateNew)
	if c4.isClosed() {
		t.Fatal("a connection within the freed slot must be accepted")
	}

	// StateHijacked 也释放名额：c2 被 hijack 后腾出一个名额，新连接应当放行
	// （证明 hijack 与 closed 一样会回退计数）。
	cs(c2, http.StateHijacked)
	c5 := &fakeConn{id: 5, addr: "10.0.0.5:5"}
	cs(c5, http.StateNew)
	if c5.isClosed() {
		t.Fatal("hijack must free a slot: a new connection within the freed slot must be accepted")
	}
	// 此时 c4、c5 占满两个名额；再开一条超限应被拒。
	buf.Reset()
	c6 := &fakeConn{id: 6, addr: "10.0.0.6:6"}
	cs(c6, http.StateNew)
	if !c6.isClosed() {
		t.Fatal("a connection beyond the limit must be closed even after a hijack freed a slot")
	}
}

// TestHTTPConnLimiterMaxOne 边界：max=1 时第二条连接即被拒。
func TestHTTPConnLimiterMaxOne(t *testing.T) {
	log, _ := newTestLogger()
	cs := newHTTPConnLimiter(1, log)

	c1 := &fakeConn{addr: "10.0.0.1:1"}
	cs(c1, http.StateNew)
	if c1.isClosed() {
		t.Fatal("first connection must be accepted when max=1")
	}
	c2 := &fakeConn{addr: "10.0.0.2:2"}
	cs(c2, http.StateNew)
	if !c2.isClosed() {
		t.Fatal("second connection must be rejected when max=1")
	}
}

// TestHTTPConnLimiterNoDoubleDecrementOnReject 守护一个双扣缺陷：net/http 在
// conn.serve 的 defer 里对每条被拒（已被 Close）的连接也会发 StateClosed。若拒绝
// 分支「先 -1、随后 StateClosed 再 -1」，每拒一条连接计数就净减 1，累计后 open 变
// 负、`open > max` 永不成立，这道连接上限会被彻底解除。
//
// 复现场景：占满 max 个名额 → 再开一条被拒 → 模拟真实生命周期补发 StateClosed →
// 此时名额必须仍然满（新的连接仍被拒）。旧实现在此会放行新连接。
func TestHTTPConnLimiterNoDoubleDecrementOnReject(t *testing.T) {
	log, _ := newTestLogger()
	const max = 2
	cs := newHTTPConnLimiter(max, log)

	c1 := &fakeConn{addr: "10.0.0.1:1"}
	c2 := &fakeConn{addr: "10.0.0.2:2"}
	c3 := &fakeConn{addr: "10.0.0.3:3"}
	cs(c1, http.StateNew)
	cs(c2, http.StateNew)

	// 第三条超限：拒绝并关连接。
	cs(c3, http.StateNew)
	if !c3.isClosed() {
		t.Fatal("third connection must be rejected when limit is full")
	}
	// 真实 net/http 会随后发 StateClosed（serve defer 里 c.close() 后 setState）。
	// 拒绝分支不得再 -1，否则与这次 -1 叠加成净 -2。
	cs(c3, http.StateClosed)

	// 名额仍被 c1/c2 占满：新的连接必须继续被拒。若计数被双扣漂成 0，这里会放行。
	c4 := &fakeConn{addr: "10.0.0.4:4"}
	cs(c4, http.StateNew)
	if !c4.isClosed() {
		t.Fatal("after a rejected connection's StateClosed, a new connection must still be rejected: the counter drifted negative and the cap is no longer enforced")
	}
}
