package opcuaserver

// session_leak_test.go 守护「单条连接反复 CreateSession 不得让会话表无界增长」。
//
// handleCreateSession 每被调用一次就往 s.sessions 加一个 id 并写 sess.sessionID；
// 若不清理上一次的 sessionID，旧 id 会永久留在表里，只有最后一条会在断连时被删。
// 一条连接反复 CreateSession 即可让 s.sessions 无限增长（远程内存 DoS）。修复后
// 一条连接最多保留一个会话。

import (
	"testing"
	"time"

	ua "uic/internal/codec/opcua"
)

// sessionCount 在锁内读会话表大小，避免与 serve 协程竞争。
func sessionCount(srv *Server) int {
	srv.mu.RLock()
	defer srv.mu.RUnlock()
	return len(srv.sessions)
}

func createSessionOnce(c *client, handle uint32) {
	c.t.Helper()
	id, body := c.call(ua.SvcCreateSessionRequest, ua.CreateSessionRequest{
		Header:                  ua.RequestHeader{RequestHandle: handle},
		ClientDescription:       ua.ApplicationDescription{ApplicationName: ua.LocalizedText{Text: "uic-test"}},
		EndpointURL:             "opc.tcp://localhost",
		RequestedSessionTimeout: 600000,
	}.Encode())
	if id != ua.SvcCreateSessionResponse {
		c.t.Fatalf("create session service id = %d: %v", id, decodeFault(c.t, body))
	}
}

// TestRepeatedCreateSessionDoesNotLeak：同一条连接连续建多个会话，会话表应始终
// 只保留一个；断连后清零。
func TestRepeatedCreateSessionDoesNotLeak(t *testing.T) {
	srv, err := New(Config{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	c := dial(t, srv)
	c.hello(srv)
	c.open()

	for i := 0; i < 10; i++ {
		createSessionOnce(c, uint32(2+i))
		if got := sessionCount(srv); got != 1 {
			t.Fatalf("after create #%d, sessions = %d, want 1 (old session must be replaced, not leaked)", i+1, got)
		}
	}

	// 断连后连接持有的那一个会话也应被清掉。
	_ = c.conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for sessionCount(srv) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("session table not cleared after disconnect: %d left", sessionCount(srv))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
