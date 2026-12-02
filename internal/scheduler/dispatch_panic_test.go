package scheduler

// dispatch_panic_test.go 守护「一次 OnState 回调里的 panic 不得带走整个网关，也不得让
// 状态派发协程静默退出」。
//
// OnState 的消费者是运行时装配的北向回调（JSON/Sparkplug 发布、审计），事件内容来自
// 设备状态迁移（错误摘要来自驱动读到的不可信字节）。panic 若从派发协程冒到进程顶层会
// 带走整个网关；若协程带着 panic 退出，设备状态变化就不再外发——外部看到的是「状态
// 永远停在旧值」，比崩溃更难发现。这里用一个「第一条事件必 panic」的回调走真实
// dispatchStates 循环，断言第二条事件仍被派发、panic 计了数、日志含栈。

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"uic/internal/obs"
)

func TestDispatchStatesContainsPanic(t *testing.T) {
	var logs bytes.Buffer
	m := obs.New()
	got := make(chan StateEvent, 1)

	s := New(Options{
		OnState: func(ev StateEvent) {
			if ev.DeviceID == "boom" {
				panic("boom: onstate publish")
			}
			got <- ev
		},
	}, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})), m)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.wg.Add(1)
	go s.dispatchStates(ctx)

	// 第一条事件触发 panic（必须被关在这条事件内，协程继续）。
	s.events <- StateEvent{DeviceID: "boom", To: StateFaulted}
	// 第二条事件必须仍被派发——这正是「协程没静默退出」的证据。
	s.events <- StateEvent{DeviceID: "ok", To: StateCollecting}

	select {
	case ev := <-got:
		if ev.DeviceID != "ok" {
			t.Fatalf("dispatched device = %q, want ok", ev.DeviceID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch goroutine stopped after the panicking event")
	}

	if v := m.Value("uic_state_dispatch_panics_total", obs.Labels{"device": "boom"}); v != 1 {
		t.Fatalf("panic counter = %v, want 1", v)
	}
	if logsText := logs.String(); !strings.Contains(logsText, "state_dispatch_panic") ||
		!strings.Contains(logsText, "stack=") {
		t.Fatalf("panic was not logged with a stack: %q", logsText)
	}

	cancel()
	s.wg.Wait()
}
