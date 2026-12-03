package httpapi

// revoked_lockout_test.go 守护「被吊销的 Token 不得刷新会话、不得重置 per-IP 失败计数」。
//
// 旧实现把「主动吊销」判定放在 SessionAlive/RecordSuccess 之后：被吊销的 Token 仍会
// 先经 SessionAlive（登记/刷新会话）与 RecordSuccess（delete 掉该 IP 的失败计数），
// 才被 Revoked 拒绝。于是持有旧 Token 的攻击者每发一次请求就把自己的 per-IP 失败
// 计数清零一次，brute-force 锁定永远攒不起来（R-3 被架空）。修复后吊销判定前置，
// 在任何「成功」副作用之前直接拒绝。

import (
	"net/http"
	"testing"
	"time"

	"uic/internal/auth"
	"uic/internal/rbac"
)

func TestRevokedTokenDoesNotResetLockoutOrSession(t *testing.T) {
	token := "revoked-drift-token-1234567890"
	store, err := auth.NewStore([]auth.User{{Name: "t", Role: rbac.RoleAdmin, Token: token}}, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	st := auth.NewReloadable(store)
	p := auth.NewPolicy(&auth.AuthPolicy{
		MaxAuthFailures:   3,
		LockoutDuration:   5 * time.Second,
		GlobalMaxFailures: 1000, // 避免全局熔断干扰 per-IP 判定
		IdleTimeout:       time.Hour,
	}, nil)

	s, _ := newServer(t, Options{Token: token, Auth: st, Policy: p})
	ip := "192.0.2.10:1234"

	// 吊销该用户的 Token（凭据仍在库里，Authenticate 仍会成功，由 Revoked 拦下）。
	if n := st.RevokeUser("t"); n != 1 {
		t.Fatalf("revoke = %d, want 1", n)
	}

	// 第一次用被吊销的 Token：必须 401。
	rec := doGet(t, s, token, ip)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: want 401, got %d", rec.Code)
	}

	// 关键副作用断言：吊销判定必须发生在 SessionAlive 之前——不得为该 Token
	// 登记会话（旧实现会登记，sessions=1）。
	if _, _, sessions := p.DumpState(); sessions != 0 {
		t.Fatalf("revoked token registered a live session: sessions=%d, want 0", sessions)
	}

	// 关键锁定断言：被吊销的 Token 每次都必须让 per-IP 失败计数「累积」，最终
	// 触发 429 锁定。旧实现每次都清零计数，永远停在 1、永不锁定。
	got429 := false
	for i := 0; i < 5; i++ {
		rec := doGet(t, s, token, ip)
		switch rec.Code {
		case http.StatusTooManyRequests:
			got429 = true
		case http.StatusUnauthorized:
			// 仍在累积，继续。
		default:
			t.Fatalf("attempt %d: unexpected status %d", i, rec.Code)
		}
		if got429 {
			break
		}
	}
	if !got429 {
		t.Fatal("revoked token kept resetting the per-IP failure counter; lockout (429) never triggered")
	}
}
