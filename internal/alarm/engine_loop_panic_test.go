package alarm

// engine_loop_panic_test.go 守护「报警引擎定时协程里的 panic 不得让引擎静默停摆」。
//
// per-rule recover（evaluateLocked）只覆盖单条规则的求值；Sweep 自身还持有 e.mu、
// 调用 e.now()——这一层若 panic 会从引擎定时协程冒到进程顶层带走整个网关，或让
// 协程带着 panic 退出、报警永久静默停摆。这里用一个「武装后第一次调用即 panic、
// 之后正常」的时间源走真实 loop，断言 panic 未冒到调用方、日志含栈，且后续 tick
// 照常求值。

import (
	"bytes"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineLoopContainsSweepPanic(t *testing.T) {
	var logs bytes.Buffer
	// armed 让 New（reloadLocked 也会调用 now）走正常路径，只让 loop 的 sweep 触发。
	var armed atomic.Bool
	var armedCalls atomic.Int64
	var panicked atomic.Bool
	now := func() time.Time {
		if armed.Load() {
			armedCalls.Add(1)
			if panicked.CompareAndSwap(false, true) {
				panic("boom: alarm clock")
			}
		}
		return time.Now()
	}

	e, err := New(Options{
		Now:   now,
		Sweep: 20 * time.Millisecond,
		Log:   slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	armed.Store(true)
	e.Start(t.Context())
	t.Cleanup(e.Stop)

	// 等 loop 跑过两次求值：第一次 panic 被关住，第二次证明循环仍活着。
	deadline := time.Now().Add(5 * time.Second)
	for armedCalls.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("alarm loop stopped after panic (armed now called %d times)", armedCalls.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}

	if !bytes.Contains(logs.Bytes(), []byte("alarm_loop_panic")) ||
		!bytes.Contains(logs.Bytes(), []byte("boom: alarm clock")) {
		t.Fatalf("panic log missing evidence:\n%s", logs.String())
	}
}
