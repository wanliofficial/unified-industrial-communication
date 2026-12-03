package runtime

import (
	"fmt"
	"testing"
	"time"
)

// TestIdemMapBounded 已守护「硬上限 + 淘汰最旧 + 保留最新」。这里补两条它没
// 覆盖的边界，都是 idemPutAt 里容量治理分支容易被改坏、却直接决定幂等保护
// 是否失效的性质：
//
//   - 同 key 覆盖不触发淘汰（守卫必须是「新 key 且达上限」而非常「达上限」）；
//   - 过期项在淘汰之前被清掉（否则会白删仍在有效期内的新近记录，留下本可
//     直接清掉的过期项）。
func newIdemRuntime() *Runtime {
	return &Runtime{idem: make(map[string]idemEntry)}
}

func TestIdemSameKeyDoesNotEvict(t *testing.T) {
	r := newIdemRuntime()
	now := time.Now()
	for i := 0; i < maxIdemEntries; i++ {
		r.idemPutAt(fmt.Sprintf("k-%d", i), nil, now)
	}
	// 覆盖一个既有 key：表大小不变，且不应淘汰任何其它条目——否则高频重试
	//（同一个 key）会误删其它仍在有效期内的幂等记录，让重放保护失效。
	r.idemPutAt("k-0", nil, now.Add(time.Second))
	if got := len(r.idem); got != maxIdemEntries {
		t.Fatalf("overwrite changed table size: %d, want %d", got, maxIdemEntries)
	}
	if _, ok := r.idem["k-1"]; !ok {
		t.Fatal("overwrite must not evict other entries")
	}
}

func TestIdemPurgesExpiredBeforeEvicting(t *testing.T) {
	r := newIdemRuntime()
	old := time.Now().Add(-2 * idemTTL)
	for i := 0; i < maxIdemEntries; i++ {
		r.idemPutAt(fmt.Sprintf("old-%d", i), nil, old)
	}
	// 全部已过期：插入一个新 key 应把表收敛到只剩新 key（先清过期），而不是
	// 先按 at 淘汰到低水位——那会白删、留下本可清掉的过期项。
	r.idemPutAt("fresh", nil, time.Now())
	if got := len(r.idem); got != 1 {
		t.Fatalf("after purge len = %d, want 1 (all expired removed, only fresh left)", got)
	}
	if _, ok := r.idem["fresh"]; !ok {
		t.Fatal("fresh entry missing")
	}
}
