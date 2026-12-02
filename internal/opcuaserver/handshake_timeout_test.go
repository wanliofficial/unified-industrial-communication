package opcuaserver

// handshake_timeout_test.go 守护「慢速耗尽连接不得白占 MaxClients 名额」。
//
// MaxClients 只是数量的硬上限，若一条连接连上后就再也不发（或发一半就停），
// 它会一直占着一个名额——攻击者只要开满 MaxClients 条「连上不发」的连接，就能
// 让所有真客户端连不进来。真实的 OPC UA 客户端连上后立刻 HEL→建通道→建会话→
// 激活，全程毫秒级；故服务端对「激活前」的读取加超时，激活后清掉（订阅 Publish
// 长轮询的合法静默期可能很长，不能被误关）。

import (
	"errors"
	"net"
	"testing"
	"time"

	ua "uic/internal/codec/opcua"
)

// newServerWithHandshakeTimeout 起一个只设握手超时的最小服务端。
func newServerWithHandshakeTimeout(t *testing.T, d time.Duration) *Server {
	t.Helper()
	srv, err := New(Config{
		Addr:             "127.0.0.1:0",
		HandshakeTimeout: d,
	})
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// expectClosedWithin 断言连接在给定时间内被对端关闭。必须区分「对端关闭」
// （读到 EOF / 连接重置）与「读超时」——后者说明连接还开着、只是没数据，
// 若把超时也当成已关闭，去掉超时的变异体会假 GREEN。
func expectClosedWithin(t *testing.T, conn net.Conn, within time.Duration) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(within))
	var b [1]byte
	_, err := conn.Read(b[:])
	if err == nil {
		t.Fatal("connection still open / unexpected data, want closed by server")
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("read timed out after %v: connection was NOT closed by server (still open)", within)
	}
}

// TestHandshakeTimeoutDefault：未配置时用默认 30s（不能让 0 变成「没有超时」）。
func TestHandshakeTimeoutDefault(t *testing.T) {
	srv, err := New(Config{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if got := srv.handshakeTimeout(); got != defaultHandshakeTimeout {
		t.Fatalf("handshakeTimeout() = %v, want %v", got, defaultHandshakeTimeout)
	}
}

// TestHandshakeTimeoutReapsIdleConnection：连上什么都不发，超时后被服务端关闭。
func TestHandshakeTimeoutReapsIdleConnection(t *testing.T) {
	srv := newServerWithHandshakeTimeout(t, 120*time.Millisecond)
	c := dialRaw(t, srv)
	defer c.Close()

	expectClosedWithin(t, c, 2*time.Second)
}

// TestHandshakeTimeoutReapsStalledAfterChannel：HEL + 建安全通道后停在「不激活」
// 那一步，也应被超时回收——证明超时覆盖到通道建立之后、会话激活之前，而不是
// 只保护「连上不发」这一种。
func TestHandshakeTimeoutReapsStalledAfterChannel(t *testing.T) {
	srv := newServerWithHandshakeTimeout(t, 120*time.Millisecond)
	c := dial(t, srv)
	c.hello(srv)
	c.open() // 安全通道已建立，但故意不 createSession/activate

	expectClosedWithin(t, c.conn, 2*time.Second)
}

// TestHandshakeTimeoutClearedAfterActivate：完整激活后，静默时间超过握手超时
// 也不许被关——订阅 Publish 长轮询的合法静默期可能远长于握手超时。激活后再发
// 请求必须照常得到应答。
func TestHandshakeTimeoutClearedAfterActivate(t *testing.T) {
	srv := newServerWithHandshakeTimeout(t, 120*time.Millisecond)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	c.createSession() // 激活

	// 静默超过握手超时（若未在激活后清除读取超时，这条连接会被关）。
	time.Sleep(400 * time.Millisecond)

	id, body := c.call(ua.SvcGetEndpointsRequest, ua.GetEndpointsRequest{
		Header:      ua.RequestHeader{RequestHandle: 1},
		EndpointURL: "",
	}.Encode())
	if id != ua.SvcGetEndpointsResponse {
		t.Fatalf("request after idle failed: service id %d: %v", id, decodeFault(t, body))
	}
}
