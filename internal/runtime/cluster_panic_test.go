package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"uic/internal/obs"
)

// panicHealthyConsensus 嵌入 fakeConsensus，只覆盖 Healthy：第一次调用即 panic，
// 之后委托真实实现。isLeader() = consensus.Healthy() && consensus.IsLeader()，因此
// clusterLoop 的第一次角色判定就会在这个 Health 调用上炸掉。
type panicHealthyConsensus struct {
	*fakeConsensus
	healthyCalls atomic.Int64
}

func (p *panicHealthyConsensus) Healthy() bool {
	// 第 1 次是 Start 同步初始化发布权（启动路径，不在裸协程里），放行；
	// 第 2 次是 clusterLoop 的 initial_role，正是要收敛的后台协程入口。
	if p.healthyCalls.Add(1) == 2 {
		panic("boom: cluster consensus")
	}
	return p.fakeConsensus.Healthy()
}

// cluster_panic_test.go 守护「集群循环里的 panic 不得崩掉整个网关」。
//
// clusterLoop 跑在裸后台协程里，每 500ms 推进角色判定、采集启停、指标、ack 台账
// 重放与成员对账，并调用共识层（raft 角色/任期/提交位）。任何一处 panic 都会从
// 这个裸协程冒到进程顶层、带走整个网关——而集群路径恰恰是「多副本里任意一个坏
// 状态」最容易触发异常的地方。这里用注入的共识实现在第一次 Healthy 调用上 panic，
// 走真实 clusterLoop，断言 panic 被关住、计数与日志都在，且循环仍活着（后续 tick
// 继续把 raft 指标写出去）。

func TestClusterLoopContainsConsensusPanic(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := fmt.Sprintf(`{
  "schemaVersion": 1,
  "site": "cl-site",
  "server": {"listen": "127.0.0.1:0"},
  "storage": {"dir": %q, "journal": false},
  "logging": {"level": "info"},
  "channels": [{"id": "ch", "protocol": "virtual",
    "transport": {"kind": "memory"}, "timeout": "1s"}],
  "devices": []
}`, dir)
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	cs := &panicHealthyConsensus{fakeConsensus: newFakeConsensus()}
	logs := &lockedBuffer{}
	rt, err := New(Options{
		ConfigPath: cfgPath,
		DataDir:    dir,
		Version:    "test",
		LogLevel:   "error",
		Consensus:  cs,
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	rt.log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelError}))

	ctx, cancel := context.WithCancel(context.Background())
	rt.Start(ctx)
	t.Cleanup(func() {
		cancel()
		_ = rt.Stop(5 * time.Second)
	})

	// clusterLoop 首次 applyRole 就会在 isLeader -> Healthy 上 panic。
	deadline := time.Now().Add(15 * time.Second)
	for rt.metrics.Value("uic_cluster_panics_total", obs.Labels{"op": "initial_role"}) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("cluster loop panic was not counted")
		}
		time.Sleep(20 * time.Millisecond)
	}

	if v := rt.metrics.Value("uic_cluster_panics_total", obs.Labels{"op": "initial_role"}); v != 1 {
		t.Fatalf("panic counter = %v, want 1", v)
	}
	if !containsAll(logs.String(), "cluster_loop_panic", "op=initial_role", "boom: cluster consensus") {
		t.Fatalf("panic log missing evidence:\n%s", logs.String())
	}

	// 循环必须仍活着：后续 tick 的 metrics 步骤会把 raft 任期写出去（fake 的 Term=3）。
	for rt.metrics.Value("uic_raft_term", nil) != 3 {
		if time.Now().After(deadline) {
			t.Fatal("cluster loop stopped after the panic (raft metrics frozen)")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
