package runtime

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"uic/internal/audit"
	"uic/internal/obs"
)

// audit_forward_panic_test.go 守护「审计外发循环里的 panic 不得崩掉整个网关」。
//
// auditForwardLoop 是裸后台协程，flushForward -> Forwarder.Flush 会做 HMAC 签名、
// HTTP 外发，并通过 ForwardOptions.Observe 回调写指标。任何一处未预见的 panic
// 都会从这个裸协程冒到进程顶层、带走整个网关——而审计外发是 best-effort，绝不该
// 拖垮采集、北向 API 或其它连接。这里用一个真实 audit.Forwarder（收集端不可达、
// Observe 必 panic）走真实的 auditForwardLoop -> flushForward -> Flush 路径，断言
// panic 未冒到进程、计数与日志都在。

// TestAuditForwardLoopContainsPanic 用真实 auditForwardLoop 触发一次 panic，
// 断言被关住、计数与日志都在，且未冒到调用方。
func TestAuditForwardLoopContainsPanic(t *testing.T) {
	dir := t.TempDir()
	store, err := audit.Open(audit.Options{Dir: filepath.Join(dir, "audit"), Log: quietLog()})
	if err != nil {
		t.Fatalf("audit store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 写一条记录，让 Flush 有东西可发；收集端不可达时 post 失败，随后
	// f.notify() 会调用 Observe——那里必 panic。
	if _, err := store.Append(audit.Record{
		Time: time.Now(), User: "test", Action: "test.event", Result: audit.ResultOK,
	}); err != nil {
		t.Fatalf("append: %v", err)
	}

	logs := &lockedBuffer{}
	m := obs.New()
	fwd, err := audit.NewForwarder(store, audit.ForwardOptions{
		URL:        deadHTTPSEndpoint(t),
		CursorPath: filepath.Join(dir, "forward.cursor"),
		Batch:      10,
		Interval:   time.Hour, // 足够大：首帧 flush 与退出语义清晰
		Timeout:    time.Second,
		Log:        quietLog(),
		Observe:    func(audit.ForwardState) { panic("boom: audit forward observer") },
	})
	if err != nil {
		t.Fatalf("forwarder: %v", err)
	}

	rt := &Runtime{
		metrics: m,
		log:     slog.New(slog.NewTextHandler(logs, nil)),
	}
	rt.setForwarder(fwd)

	ctx, cancel := context.WithCancel(context.Background())
	rt.wg.Add(1)
	go rt.auditForwardLoop(ctx)
	t.Cleanup(func() {
		cancel()
		rt.wg.Wait()
	})

	// 首次 flushForward -> Flush -> post 失败 -> notify -> Observe panic。
	// panic 若不冒到进程，计数与日志必然都产生；冒到进程则测试进程崩溃（红灯）。
	//
	// 注意同步点：recover 里先 Inc 指标、后写日志（日志在指标之后）。只等指标
	// 会在高负载（-race、-count）下读到「指标已 +1、日志尚未落」的中间态而假红。
	// 因此同时轮询两者，等到日志也出现再断言——日志最后写，等到它就一定等到指标。
	deadline := time.Now().Add(5 * time.Second)
	for {
		gotLog := containsAll(logs.String(), "audit_forward_loop_panic", "boom: audit forward observer")
		if m.Value("uic_audit_forward_panics_total", nil) == 1 && gotLog {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("audit forward panic not fully observed: counter=%v logs=%q",
				m.Value("uic_audit_forward_panics_total", nil), logs.String())
		}
		time.Sleep(time.Millisecond)
	}

	if v := m.Value("uic_audit_forward_panics_total", nil); v != 1 {
		t.Fatalf("panic counter = %v, want 1", v)
	}
	if !containsAll(logs.String(), "audit_forward_loop_panic", "boom: audit forward observer") {
		t.Fatalf("panic log missing evidence:\n%s", logs.String())
	}
}
