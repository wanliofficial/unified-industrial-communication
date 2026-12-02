package opcuaserver

// body_timeout_test.go 守护「消息正文读取不得无限期挂起」。
//
// 会话激活后，头部读取刻意不设超时（让 Publish 长轮询的合法静默期成立）。
// 若正文读取也不设超时，一个已激活客户端只要发一个「宣称有正文」的头、随后
// 永不发完/滴灌，就能无限期占住一条连接槽与至多 8MB 缓冲——MaxClients 条
// 连接即可放大成数 GB 内存占用。修复后正文读取独立设上限，超时即断开。

import (
	"testing"
	"time"

	ua "uic/internal/codec/opcua"
)

// TestBodyReadTimeoutReapsActivatedStall：已激活连接只发头、不发正文，服务端
// 应在 HandshakeTimeout 内断开。
func TestBodyReadTimeoutReapsActivatedStall(t *testing.T) {
	srv, err := New(Config{
		Addr:             "127.0.0.1:0",
		HandshakeTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession() // 激活（此后的头部读取不设超时）

	// 构造一条合法的 MSG，但只发送其 8 字节连接头：服务端会据 Size 分配正文
	// 缓冲、设正文读取上限，然后等不到正文而超时断开。
	c.seq++
	msg := ua.EncodeSecureMessage(ua.MsgMessage, c.ch, c.tok,
		ua.SequenceHeader{Number: c.seq, RequestID: c.seq},
		ua.SvcReadRequest, ua.ReadRequest{
			Header: ua.RequestHeader{RequestHandle: 77, AuthenticationToken: token},
			Nodes:  []ua.ReadValueID{{NodeID: ua.StringNode(2, "Plant.Temperature"), AttributeID: ua.AttrValue}},
		}.Encode())
	if len(msg) <= 8 {
		t.Fatalf("message too short: %d", len(msg))
	}
	c.write(msg[:8]) // 只发头，正文一个字节都不发

	// 客户端后续读取应看到 EOF（服务端主动断开），而不是一直挂到自己的读超时。
	if !isClosedByPeer(c.conn) {
		t.Fatal("server did not close the connection after body read stall; body read has no timeout")
	}
}
