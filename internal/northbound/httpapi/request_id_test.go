package httpapi

// request_id_test.go 守护「客户端 X-Request-Id 有界且只含安全字符」。
//
// 请求 ID 是关联与审计用的短标识，此前直接采用客户端提供的值：对方可把它塞到
// MaxHeaderBytes（默认 1MiB）那么长，原样回写响应头并写进每条审计记录的
// RequestID 字段。配合审计保留策略，攻击者用少量超大 ID 请求就能把真实审计
// 记录挤出保留窗口（等保「审计记录保护」的可用性面）。现在超长或含控制字符的
// 值一律丢弃、改用服务端生成。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 触发一次会被审计的 401：带 Bearer 前缀但 Token 错误，走到 guard 的
// authDenied；同时把请求 ID 设成调用方给的值。
func requestID401(t *testing.T, s *Server, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("x", 24))
	if id != "" {
		req.Header.Set("X-Request-Id", id)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestRequestIDRejectsOversized(t *testing.T) {
	s, _, au := newRBACServer(t)
	huge := strings.Repeat("A", 5000)

	rec := requestID401(t, s, huge)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
	// 响应头不得回写超大 ID。
	if got := rec.Header().Get("X-Request-Id"); got == huge || len(got) > maxRequestIDLen {
		t.Fatalf("response echoed oversized request id (len=%d)", len(got))
	}
	// 审计记录的 RequestID 必须是短的服务端 ID，而不是那 5KB 原文——否则一条
	// 请求就能把 5KB 写进审计存储。
	evs := au.byAction("auth.unauthorized")
	if len(evs) == 0 {
		t.Fatal("expected an audited auth.unauthorized event")
	}
	if got := evs[len(evs)-1].RequestID; got == huge || len(got) > maxRequestIDLen {
		t.Fatalf("audit RequestID not bounded: len=%d", len(got))
	}
	if !strings.HasPrefix(evs[len(evs)-1].RequestID, "req-") {
		t.Fatalf("expected server-generated id, got %q", evs[len(evs)-1].RequestID)
	}
}

func TestRequestIDRejectsControlChars(t *testing.T) {
	s, _, _ := newRBACServer(t)
	// 换行是响应头注入 / 日志伪造的经典素材。
	rec := requestID401(t, s, "evil\r\nSet-Cookie: pwned=1")
	got := rec.Header().Get("X-Request-Id")
	if got == "" {
		t.Fatal("missing X-Request-Id")
	}
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("request id retained control chars: %q", got)
	}
	if strings.Contains(got, "Set-Cookie") {
		t.Fatalf("request id retained injected header: %q", got)
	}
}

func TestRequestIDAcceptsValid(t *testing.T) {
	s, _, _ := newRBACServer(t)
	const id = "trace-abc_123.4:5/6=7+8@9"
	rec := requestID401(t, s, id)
	if got := rec.Header().Get("X-Request-Id"); got != id {
		t.Fatalf("valid request id should pass through: got %q want %q", got, id)
	}
}

func TestSafeRequestIDBoundary(t *testing.T) {
	if !safeRequestID(strings.Repeat("a", maxRequestIDLen)) {
		t.Fatal("id of exactly max length must be accepted")
	}
	if safeRequestID(strings.Repeat("a", maxRequestIDLen+1)) {
		t.Fatal("id over max length must be rejected")
	}
	if safeRequestID("") {
		t.Fatal("empty id must be rejected")
	}
	if safeRequestID("has space") {
		t.Fatal("space must be rejected")
	}
}
