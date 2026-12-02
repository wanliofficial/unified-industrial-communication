package mqtt

// readloop_panic_test.go 守护「一条入站报文触发的 panic 不得崩掉整个网关」。
//
// readLoop 解析的是 Broker（半可信）发来的不可信字节，并同步调用调用方的
// OnMessage 回调。任何未预见的 panic 若冒到进程顶层，会带走整个网关（南向、
// 北向、所有连接一起退出）。这里用一个必 panic 的 OnMessage 精确触发该路径：
// 断言 readLoop 不把 panic 抛给调用方、把错误记进 Stats().LastError、并关闭
// 这条连接（由上层重连）。

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestReadLoopContainsOnMessagePanic(t *testing.T) {
	c := New(Options{
		OnMessage:  func(Publish) { panic("boom: onmessage callback") },
		MaxPacket:  1 << 20,
		AckTimeout: time.Second,
	})
	conn, peer := net.Pipe()
	defer peer.Close()

	// 让这条连接成为「当前连接」，使 dropConn 走正常的断链路径。
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	c.state.Store(2)

	pkt, err := PublishPacket(Message{Topic: "t", Payload: []byte("x")}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// net.Pipe 是无缓冲的：写入会阻塞到被读走，放到独立协程里。
	go func() { _, _ = peer.Write(pkt) }()

	// 不得 panic 到测试框架。
	c.readLoop(conn)

	if got := c.Stats().LastError; !strings.Contains(got, "panic") {
		t.Fatalf("LastError = %q, want it to record the panic", got)
	}
	// 连接应被关闭并从状态里摘除：Connected=false 且 c.conn 已清空。
	// （不要用「写失败」判断——net.Pipe 无缓冲，写会阻塞到超时，超时也会返回错误，
	// 那样即使没关连接也会误判为已关闭。）
	if c.Stats().Connected {
		t.Fatal("client still marked connected after read-loop panic")
	}
	c.mu.Lock()
	cur := c.conn
	c.mu.Unlock()
	if cur != nil {
		t.Fatal("connection was not dropped after read-loop panic")
	}
}
