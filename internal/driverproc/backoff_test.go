package driverproc

// backoff_test.go 钉住崩溃循环的重启退避：从基数逐次翻倍、到上限后不再增长。
// 这是「无资源限制」缺口的软件侧收口之一——崩溃循环的子进程最多按上限间隔被重拉，
// 而不是以固定短间隔无限重拉烧 CPU/刷日志。

import (
	"testing"
	"time"
)

func TestBackoffForGrowsAndCaps(t *testing.T) {
	base := 100 * time.Millisecond
	max := time.Second

	// 第 0 次（无崩溃）返回基数。
	if got := backoffFor(0, base, max); got != base {
		t.Fatalf("crashes=0: got %v, want %v", got, base)
	}
	// 逐次翻倍：1→2x, 2→4x, 3→8x，但不得超过 max。
	want := []time.Duration{
		1: 200 * time.Millisecond,
		2: 400 * time.Millisecond,
		3: 800 * time.Millisecond,
		4: time.Second, // 1.6s 会被压到 max
	}
	for crashes, exp := range want {
		if crashes == 0 {
			continue
		}
		if got := backoffFor(crashes, base, max); got != exp {
			t.Fatalf("crashes=%d: got %v, want %v", crashes, got, exp)
		}
	}
	// 即便崩溃很多次，也绝不越过上限。
	for _, crashes := range []int{5, 10, 50, 1000, 1 << 30} {
		if got := backoffFor(crashes, base, max); got != max {
			t.Fatalf("crashes=%d: got %v, want max %v", crashes, got, max)
		}
	}
}

func TestBackoffForMonotonic(t *testing.T) {
	base := 500 * time.Millisecond
	max := 5 * time.Minute
	prev := time.Duration(0)
	for crashes := 1; crashes <= 20; crashes++ {
		got := backoffFor(crashes, base, max)
		if got < prev {
			t.Fatalf("crashes=%d: backoff %v < previous %v (must be non-decreasing)", crashes, got, prev)
		}
		if got > max {
			t.Fatalf("crashes=%d: backoff %v exceeds max %v", crashes, got, max)
		}
		prev = got
	}
}

// TestBackoffForZeroFallbacks 验证零/负参数回退到默认值，且上限低于基数时被抬到基数
// （防运维把两者配反导致退避异常）。
func TestBackoffForZeroFallbacks(t *testing.T) {
	if got := backoffFor(1, 0, 0); got != 2*DefaultRestartBackoff {
		t.Fatalf("zero base/max: got %v, want %v", got, 2*DefaultRestartBackoff)
	}
	// 上限 < 基数：应被抬到基数，crashes=1 时也返回基数（不会低于基数）。
	base := time.Second
	got := backoffFor(1, base, 100*time.Millisecond)
	if got != base {
		t.Fatalf("max<base: got %v, want %v", got, base)
	}
	// 负崩溃次数按「无崩溃」处理。
	if got := backoffFor(-5, base, 5*time.Second); got != base {
		t.Fatalf("negative crashes: got %v, want %v", got, base)
	}
}
