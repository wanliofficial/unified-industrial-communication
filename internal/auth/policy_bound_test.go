package auth

// policy_bound_test.go 守护「per-IP 失败表不得无界增长」。
//
// RecordFailure 按源地址建 per-IP 记录，只有「该地址再次访问（Allow 发现锁定
// 过期）」或「该地址成功认证（RecordSuccess）」时才删。轮换源地址（IPv6 一台
// 机器即可）会让这张表无界增长，把「防爆破」本身变成内存 DoS。这里钉住两个
// 性质：①表有硬上限，满了不再为新地址建档；②陈旧记录会被定期清理。同时验证
// 表满时全局熔断仍生效（分布式暴力破解的兜底不能被破坏）。

import (
	"testing"
	"time"
)

// newBoundPolicy 构造一个可注入时钟、调小上限的策略。globalMaxFailures 调很大，
// 以免全局熔断提前触发、掩盖 per-IP 表的增长行为。
func newBoundPolicy(maxTracked int) (*Policy, *time.Time) {
	p := NewPolicy(nil, nil)
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }
	p.maxTracked = maxTracked
	p.cfg.globalMaxFailures = 1 << 30 // 本用例只关心 per-IP 表
	return p, &clock
}

// TestPerIPDefaultCap：默认构造的策略使用 maxTrackedIPs 上限（不能是 0=无上限）。
func TestPerIPDefaultCap(t *testing.T) {
	p := NewPolicy(nil, nil)
	if p.maxTracked != maxTrackedIPs {
		t.Fatalf("default maxTracked = %d, want %d", p.maxTracked, maxTrackedIPs)
	}
	if p.maxTracked <= 0 {
		t.Fatal("default per-IP cap must be positive (0 would mean unbounded)")
	}
}

// TestPerIPTableBounded：轮换大量源地址，per-IP 表不得超过 maxTracked。
func TestPerIPTableBounded(t *testing.T) {
	p, _ := newBoundPolicy(3)
	for i := 0; i < 100; i++ {
		p.RecordFailure(ipN(i))
	}
	if got := len(p.perIP); got != 3 {
		t.Fatalf("per-IP table size = %d, want capped at 3", got)
	}
}

// TestPerIPTableFullStillCountsGlobal：表满后不再建档，但全局熔断仍照常计数、
// 照常触发——分布式暴力破解的兜底不能因为表满而失效。
func TestPerIPTableFullStillCountsGlobal(t *testing.T) {
	p, _ := newBoundPolicy(1)
	p.cfg.globalMaxFailures = 3

	p.RecordFailure("10.0.0.1") // 建档（len=1，占满）；globalCount=1
	if len(p.perIP) != 1 {
		t.Fatalf("len = %d, want 1", len(p.perIP))
	}
	p.RecordFailure("10.0.0.2") // 表满 → 不建档；globalCount=2
	p.RecordFailure("10.0.0.3") // 表满 → 不建档；globalCount=3 → 触发全局熔断
	if len(p.perIP) != 1 {
		t.Fatalf("per-IP table must stay at the cap, got %d", len(p.perIP))
	}
	if ok, why := p.Allow("10.0.0.4"); ok || why != "global circuit open" {
		t.Fatalf("global breaker must still trip when per-IP table is full, got ok=%v why=%q", ok, why)
	}
}

// TestPrunePerIPReclaimsStale：一次性失败、再也不出现的地址，过了重置阈值后应
// 被清理，把表位腾给新地址（否则表只会单调增长到上限）。
func TestPrunePerIPReclaimsStale(t *testing.T) {
	p, clock := newBoundPolicy(2)
	p.cfg.lockoutDuration = 10 * time.Millisecond

	p.RecordFailure("10.0.0.1") // 建档 ip1，lastSweep=t0
	if _, ok := p.perIP["10.0.0.1"]; !ok {
		t.Fatal("ip1 should be tracked")
	}

	// 前进到超过重置阈值（2*lockout）之后，再来一个新地址：
	// prune 应删掉陈旧的 ip1，再为 ip2 建档。
	*clock = clock.Add(30 * time.Millisecond)
	p.RecordFailure("10.0.0.2")

	if _, ok := p.perIP["10.0.0.1"]; ok {
		t.Fatal("stale ip1 should be pruned")
	}
	if _, ok := p.perIP["10.0.0.2"]; !ok {
		t.Fatal("fresh ip2 should be tracked")
	}
	if len(p.perIP) != 1 {
		t.Fatalf("len = %d, want 1 (ip1 pruned, ip2 added)", len(p.perIP))
	}
}

// TestRepeatFailureFromTrackedIPStillCounts：表满后，已在表里的地址继续失败仍
// 要累加、并最终触发 per-IP 锁定（不能被「新地址上限」逻辑误伤）。
func TestRepeatFailureFromTrackedIPStillCounts(t *testing.T) {
	p, _ := newBoundPolicy(1)
	p.cfg.maxAuthFailures = 2

	p.RecordFailure("10.0.0.5")
	p.RecordFailure("10.0.0.5") // 同一地址第二次失败 → 触发 per-IP 锁定

	if ok, why := p.Allow("10.0.0.5"); ok || why != "ip locked" {
		t.Fatalf("tracked ip must be locked after maxAuthFailures, got ok=%v why=%q", ok, why)
	}
}

func ipN(i int) string {
	return "10." + itoa(i/65536%256) + "." + itoa(i/256%256) + "." + itoa(i%256)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
