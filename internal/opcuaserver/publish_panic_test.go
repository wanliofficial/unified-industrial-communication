package opcuaserver

// publish_panic_test.go 守护「客户端发来的一条 Publish 触发的 panic 不得崩掉整个网关」。
//
// Publish 在独立协程里跑（它会一直等到有通知或保活周期到），因此脱离了 serveConn 的
// recover。客户端是不可信的：畸形请求或订阅状态里的意外形态，任何一处 panic 都会从裸
// 协程冒到进程顶层、带走整个网关——对任何能连上端口的人就是远程 DoS。这里用 nil 连接
// 制造确定性 panic（handlePublish 返回 fault 后 sess.respond 在 nil net.Conn 上写必炸），
// 断言 servePublish 把 panic 关在这条请求内并记了日志。

import (
	"testing"

	ua "uic/internal/codec/opcua"
)

func TestServePublishContainsPanic(t *testing.T) {
	panics := 0
	s := &Server{log: func(msg string, _ ...any) {
		if msg == "opcua_publish_panic" {
			panics++
		}
	}}
	// 无会话、无订阅：handlePublish 立即返回 fault，随后 respond 向 nil 连接写 ⇒ panic。
	sess := &session{}
	body := ua.PublishRequest{Header: ua.RequestHeader{RequestHandle: 7}}.Encode()

	// 不得 panic 到调用方。
	s.servePublish(sess, body, 7)

	if panics != 1 {
		t.Fatalf("publish panic was not logged: log calls = %d, want 1", panics)
	}
}
