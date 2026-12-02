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

	"uic/internal/clockmon"
	"uic/internal/obs"
)

// watchdog_panic_test.go 守护「看门狗循环里的 panic 不得崩掉整个网关」。
//
// watchdog 跑在裸后台协程里，每秒推进设备 stale 降级、灰度健康判定、调度器
// 活性、系统时钟采样四个子系统。任何一处 panic 都会从这个裸协程冒到进程顶层、
// 带走整个网关——而看门狗恰恰是「进程还活着但采集卡死」的最后一道观测，它自己
// 反而不该成为新的崩溃源。这里用 ClockSource 注入一个「第一次采样就 panic、
// 之后恢复正常」的时钟源，走真实 watchdog 循环，断言 panic 未冒到进程、计数与
// 日志都在，且循环仍活着（后续 tick 继续调用时钟源）。

func TestWatchdogContainsClockPanic(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := fmt.Sprintf(`{
  "schemaVersion": 1,
  "site": "wd-site",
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

	// 前两次采样 panic（seed 一次 + watchdog 首个 tick 一次），之后正常：
	// 同时覆盖「启动播种」与「后台 tick」两条接线都做了收敛。calls 递增既是
	// 「panic 只触发两次」的依据，也是「循环仍活着」的证据。
	var calls atomic.Int64
	src := func() clockmon.Reading {
		if calls.Add(1) <= 2 {
			panic("boom: watchdog clock")
		}
		return clockmon.SystemSource()()
	}

	logs := &lockedBuffer{}
	rt, err := New(Options{
		ConfigPath:  cfgPath,
		DataDir:     dir,
		Version:     "test",
		LogLevel:    "error",
		ClockSource: src,
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	// 把运行时日志改到可断言的缓冲（New 里按 LogLevel 建了 logger，这里覆盖）。
	rt.log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelError}))

	ctx, cancel := context.WithCancel(context.Background())
	rt.Start(ctx)
	t.Cleanup(func() {
		cancel()
		_ = rt.Stop(5 * time.Second)
	})

	// watchdog 每秒 tick；等它跑过 seed 与首个 tick 两次时钟采样并各触发一次 panic。
	deadline := time.Now().Add(15 * time.Second)
	for rt.metrics.Value("uic_watchdog_panics_total", obs.Labels{"op": "clock"}) == 0 ||
		rt.metrics.Value("uic_watchdog_panics_total", obs.Labels{"op": "clock_seed"}) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("watchdog clock panic was not counted")
		}
		time.Sleep(20 * time.Millisecond)
	}

	if v := rt.metrics.Value("uic_watchdog_panics_total", obs.Labels{"op": "clock"}); v != 1 {
		t.Fatalf("clock panic counter = %v, want 1", v)
	}
	if v := rt.metrics.Value("uic_watchdog_panics_total", obs.Labels{"op": "clock_seed"}); v != 1 {
		t.Fatalf("clock_seed panic counter = %v, want 1", v)
	}
	if !containsAll(logs.String(), "watchdog_panic", "op=clock", "boom: watchdog clock") {
		t.Fatalf("panic log missing evidence:\n%s", logs.String())
	}

	// 循环必须仍活着：panic 之后时钟源继续被每秒调用。若 watchdog 带着 panic
	// 退出，calls 会停在 1。
	before := calls.Load()
	for calls.Load() <= before {
		if time.Now().After(deadline) {
			t.Fatal("watchdog stopped calling the clock source after the panic")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
