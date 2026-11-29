// R-4 口令到期强制更换的测试。核心语义：
//   - 配了 tokenIssuedAt + tokenMaxAge 且超期 → 拒绝
//   - 未配 tokenIssuedAt（存量/legacy token）→ 永不过期（向后兼容）
//   - tokenMaxAge 未配置（零值）→ 不启用过期检查
package auth

import (
	"crypto/sha256"
	"testing"
	"time"
)

// tokenSum 返回 token 的 sha256 哈希。
func tokenSum(t *testing.T, token string) [32]byte {
	t.Helper()
	return sha256.Sum256([]byte(token))
}

// --- 过期检查 ---

// newExpiryFixture 构造带创建时间的凭据表与策略，返回可注入时钟的策略。
func newExpiryFixture(t *testing.T, issuedAgo time.Duration, maxAge time.Duration) (*Store, *Policy, [32]byte, *fakeClock) {
	t.Helper()
	token := "token-for-expiry-test-1234"
	issuedAt := time.Now().Add(-issuedAgo)
	store, err := NewStore([]User{
		{Name: "u", Role: "viewer", Token: token, TokenIssuedAt: issuedAt},
	}, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p := NewPolicy(&AuthPolicy{TokenMaxAge: maxAge}, nil)
	clock := &fakeClock{t: time.Now()}
	p.now = clock.now
	return store, p, tokenSum(t, token), clock
}

func TestTokenFresh_ExpiredToken(t *testing.T) {
	store, p, sum, _ := newExpiryFixture(t, time.Hour, 30*time.Minute)
	if p.TokenFresh(store, sum) {
		t.Fatalf("token issued 1h ago with 30m maxAge: want expired (false), got fresh")
	}
}

func TestTokenFresh_ValidWithinWindow(t *testing.T) {
	store, p, sum, _ := newExpiryFixture(t, 5*time.Minute, 30*time.Minute)
	if !p.TokenFresh(store, sum) {
		t.Fatalf("token issued 5m ago with 30m maxAge: want fresh (true), got expired")
	}
}

func TestTokenFresh_ZeroMaxAgeNeverExpires(t *testing.T) {
	// maxAge=0（未配置）：不管 issuedAt 多久以前，都不强制过期。
	store, p, sum, _ := newExpiryFixture(t, 365*24*time.Hour, 0)
	if !p.TokenFresh(store, sum) {
		t.Fatalf("maxAge=0: token must never expire, got expired")
	}
}

func TestTokenFresh_LegacyTokenNeverExpires(t *testing.T) {
	// 未配 tokenIssuedAt 的存量 token（sum 不在表里或 issuedAt 为零）：不过期。
	token := "legacy-token-never-expires-12345"
	store, err := NewStore([]User{{Name: "api", Role: "admin", Token: token}}, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p := NewPolicy(&AuthPolicy{TokenMaxAge: time.Minute}, nil)
	p.now = (&fakeClock{t: time.Now()}).now
	if !p.TokenFresh(store, tokenSum(t, token)) {
		t.Fatalf("legacy token without issuedAt: must never expire, got expired")
	}
}

func TestTokenFresh_UnknownSumNeverExpires(t *testing.T) {
	// sum 不在凭据表里（如来自另一张表的哈希）：不过期（认证层先拒绝）。
	store, err := NewStore(nil, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p := NewPolicy(&AuthPolicy{TokenMaxAge: time.Minute}, nil)
	p.now = (&fakeClock{t: time.Now()}).now
	other := tokenSum(t, "totally-unknown-token-1234")
	if !p.TokenFresh(store, other) {
		t.Fatalf("unknown sum: must never expire (auth layer rejects), got expired")
	}
}

func TestStore_TokenIssuedAt(t *testing.T) {
	token := "issued-at-store-test-123456"
	issuedAt := time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC)
	store, err := NewStore([]User{{Name: "u", Role: "viewer", Token: token, TokenIssuedAt: issuedAt}}, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	sum := tokenSum(t, token)
	got, ok := store.TokenIssuedAt(sum)
	if !ok {
		t.Fatalf("TokenIssuedAt: want ok=true, got false")
	}
	if !got.Equal(issuedAt) {
		t.Fatalf("TokenIssuedAt: want %v, got %v", issuedAt, got)
	}
	// 不存在的 sum：ok=false。
	other := tokenSum(t, string(make([]byte, 24)))
	if _, ok := store.TokenIssuedAt(other); ok {
		t.Fatalf("TokenIssuedAt for unknown sum: want ok=false, got true")
	}
}

func TestStore_TokenIssuedAtLegacyZero(t *testing.T) {
	// legacy token（无 TokenIssuedAt）：issuedAt 为零值，TokenIssuedAt 返回 false。
	token := "legacy-issued-at-zero-123456"
	store, err := NewStore(nil, token)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	sum := tokenSum(t, token)
	if _, ok := store.TokenIssuedAt(sum); ok {
		t.Fatalf("legacy token TokenIssuedAt: want ok=false (zero time), got true")
	}
}

func TestTokenMaxAge_BoundaryExactly(t *testing.T) {
	// 恰好到 maxAge：now - issuedAt == maxAge 时已过期（严格大于才 fresh）。
	// 用同一时钟：now 固定在 t0，issuedAt = t0 - 30m。
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{t: now}
	token := "boundary-test-token-123456"
	store, err := NewStore([]User{{
		Name: "u", Role: "viewer", Token: token, TokenIssuedAt: now.Add(-30 * time.Minute),
	}}, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p := NewPolicy(&AuthPolicy{TokenMaxAge: 30 * time.Minute}, nil)
	p.now = clock.now
	sum := sha256.Sum256([]byte(token))
	// 现在 = t0，issuedAt = t0 - 30m，sub = 30m → 已过期（严格 < 才 fresh）。
	if p.TokenFresh(store, sum) {
		t.Fatalf("at maxAge boundary: want expired, got fresh")
	}
	// 往回拨 1ns：now = t0 - 1ns，sub = 30m - 1ns → 仍在窗口内。
	clock.advance(-time.Nanosecond)
	p2 := NewPolicy(&AuthPolicy{TokenMaxAge: 30 * time.Minute}, nil)
	p2.now = clock.now
	if !p2.TokenFresh(store, sum) {
		t.Fatalf("1ns before boundary: want fresh, got expired")
	}
}

func TestZZDebugExpiry(t *testing.T) {
	token := "token-for-expiry-test-1234"
	issuedAt := time.Now().Add(-time.Hour)
	store, err := NewStore([]User{{Name: "u", Role: "viewer", Token: token, TokenIssuedAt: issuedAt}}, "")
	if err != nil {
		t.Fatal(err)
	}
	p := NewPolicy(&AuthPolicy{TokenMaxAge: 30 * time.Minute}, nil)
	p.now = func() time.Time { return time.Now() }
	sum := sha256.Sum256([]byte(token))
	got, ok := store.TokenIssuedAt(sum)
	t.Logf("TokenIssuedAt ok=%v issuedAt=%v now=%v", ok, got, p.now())
	t.Logf("TokenFresh=%v maxAge=%v sub=%v", p.TokenFresh(store, sum), 30*time.Minute, p.now().Sub(got))
}
