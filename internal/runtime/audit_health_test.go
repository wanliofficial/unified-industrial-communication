package runtime

// audit_health_test.go 守护等保 1.3 c)「审计中断必须可见」：审计连续写失败要
// 从「只有指标 + 日志」升级为 /healthz 的 status=degraded + problems 条目，
// 并在写恢复后自动清除。否则「目录被改权限/磁盘满」这类未授权中断会被埋在
// 日志里，等复盘时才发现那段时间是空白。

import (
	"context"
	"strings"
	"testing"
	"time"

	"uic/internal/audit"
	"uic/internal/northbound/httpapi"
	"uic/internal/obs"
)

// auditProblem 从健康快照里取出审计写失败的那条 problem。
func auditProblem(h httpapi.Health) *httpapi.Problem {
	for i := range h.Problems {
		if h.Problems[i].State == "audit-write-failing" {
			return &h.Problems[i]
		}
	}
	return nil
}

func TestAuditWriteFailureEscalatesToHealth(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, minimalAuditConfig(dir))
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	// 一开始没有审计故障。
	if p := auditProblem(rt.Health()); p != nil {
		t.Fatalf("unexpected audit problem before any failure: %+v", p)
	}

	// 制造写失败：把存储关掉，Append 会返回 ErrClosed。
	rt.mu.Lock()
	_ = rt.audit.Close()
	rt.mu.Unlock()
	for i := 0; i < auditFailThreshold; i++ {
		rt.Audit(audit.Record{Action: "test.write", Target: "x", User: "u", Role: "admin"})
	}
	if got := rt.auditFails(); got != auditFailThreshold {
		t.Fatalf("fail streak = %d, want %d", got, auditFailThreshold)
	}
	h := rt.Health()
	p := auditProblem(h)
	if p == nil {
		t.Fatalf("health must expose audit failure problem, got %+v", h)
	}
	if p.State != "audit-write-failing" {
		t.Fatalf("problem state = %q", p.State)
	}
	if !strings.Contains(p.Reason, "not recorded") {
		t.Fatalf("problem reason must explain evidence loss: %q", p.Reason)
	}
	if h.Status != "degraded" {
		t.Fatalf("status = %q, want degraded while audit is failing", h.Status)
	}
	if v := rt.metrics.Value("uic_audit_write_failing", obs.Labels{}); v != 1 {
		t.Fatalf("uic_audit_write_failing = %v, want 1", v)
	}

	// 恢复：换一个可写的存储，下一次成功写入必须清零连续失败并清除问题。
	fresh, err := audit.Open(audit.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	rt.audit = fresh
	rt.mu.Unlock()
	defer func() { _ = fresh.Close() }()
	rt.Audit(audit.Record{Action: "test.write", Target: "x", User: "u", Role: "admin"})

	if got := rt.auditFails(); got != 0 {
		t.Fatalf("fail streak after success = %d, want 0", got)
	}
	if p := auditProblem(rt.Health()); p != nil {
		t.Fatalf("audit problem must clear after recovery: %+v", p)
	}
	if v := rt.metrics.Value("uic_audit_write_failing", obs.Labels{}); v != 0 {
		t.Fatalf("uic_audit_write_failing after recovery = %v, want 0", v)
	}
}
