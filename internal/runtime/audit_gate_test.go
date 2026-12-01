package runtime

// audit_gate_test.go 守护 storage.audit.required 的 fail-closed 语义（等保
// 1.3 c「审计中断，确保日志记录受到保护」的软件侧收口）。
//
// 语义分三层，这里逐层钉住：
//   - required 模式下第一次写失败就关门（阈值 1，而不是默认的 3）；
//   - 门关后 /healthz 立刻 degraded，且问题文案说明「变更类请求被拒」；
//   - 门控是熔断器而不是永久开关：探测写入成功会清掉失败计数、门重新打开。
//     没有探测就会死锁——门关后没有业务写入，磁盘修好了也永远证明不了。

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"uic/internal/audit"
	"uic/internal/northbound/httpapi"
)

// requiredAuditConfig 在 minimalAuditConfig 基础上打开 required。
func requiredAuditConfig(dir string) map[string]any {
	cfg := minimalAuditConfig(dir)
	storage := cfg["storage"].(map[string]any)
	auditCfg := storage["audit"].(map[string]any)
	auditCfg["required"] = true
	return cfg
}

func TestAuditRequiredGateClosesOnFirstFailure(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, requiredAuditConfig(dir))
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	if st := rt.AuditState(); !st.Required || st.Blocked {
		t.Fatalf("initial audit state = %+v, want required and open", st)
	}

	// 制造写失败：关掉存储后 Append 返回 ErrClosed。
	rt.mu.Lock()
	_ = rt.audit.Close()
	rt.mu.Unlock()
	rt.Audit(audit.Record{Action: "test.write", Target: "x", User: "u", Role: "admin"})

	// 关键差异：required 模式下第一次失败就必须关门（默认阈值是 3）。
	if got := rt.auditFails(); got != 1 {
		t.Fatalf("fail streak = %d, want 1", got)
	}
	if st := rt.AuditState(); !st.Blocked {
		t.Fatalf("audit state = %+v, want blocked after the first failure", st)
	}

	h := rt.Health()
	if h.Status != "degraded" {
		t.Fatalf("status = %q, want degraded", h.Status)
	}
	p := auditProblem(h)
	if p == nil {
		t.Fatalf("health must expose audit failure problem: %+v", h)
	}
	if !strings.Contains(p.Reason, "mutating API requests are rejected") {
		t.Fatalf("problem reason must state the fail-closed consequence: %q", p.Reason)
	}
}

func TestAuditProbeReopensGateAfterRecovery(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, requiredAuditConfig(dir))
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	rt.mu.Lock()
	_ = rt.audit.Close()
	rt.mu.Unlock()
	rt.Audit(audit.Record{Action: "test.write", Target: "x", User: "u", Role: "admin"})
	if !rt.AuditState().Blocked {
		t.Fatal("gate must be closed after failure")
	}

	// 存储仍未恢复：探测失败，门保持关闭。
	if rt.AuditProbe() {
		t.Fatal("probe must fail while storage is still broken")
	}
	if !rt.AuditState().Blocked {
		t.Fatal("gate must stay closed after a failed probe")
	}

	// 换一个可写存储（模拟磁盘/权限被修好）。
	fresh, err := audit.Open(audit.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()
	rt.mu.Lock()
	rt.audit = fresh
	rt.mu.Unlock()

	// 跳过限流窗口：这里要验证的是「探测成功会开门」，不是等待 5 秒。
	rt.auditLastProbe.Store(0)
	if !rt.AuditProbe() {
		t.Fatal("probe must succeed once storage accepts writes")
	}
	if got := rt.auditFails(); got != 0 {
		t.Fatalf("fail streak after successful probe = %d, want 0", got)
	}
	if st := rt.AuditState(); st.Blocked {
		t.Fatalf("audit state = %+v, want open after successful probe", st)
	}
	if p := auditProblem(rt.Health()); p != nil {
		t.Fatalf("health problem must clear after probe recovery: %+v", p)
	}
}

// TestAuditProbeIsRateLimited 钉住探测限流：探测本身是一次真实写入，失败会
// 打 ERROR。没有限流，磁盘满时每个被拒请求都会写一条失败日志。
func TestAuditProbeIsRateLimited(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, requiredAuditConfig(dir))
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	rt.mu.Lock()
	_ = rt.audit.Close()
	rt.mu.Unlock()
	rt.Audit(audit.Record{Action: "test.write", Target: "x", User: "u", Role: "admin"})

	// 第一次探测真的尝试写（失败）；紧接着的第二次必须被限流跳过。
	if rt.AuditProbe() {
		t.Fatal("probe cannot succeed while storage is closed")
	}
	before := rt.auditErrors.Load()
	if rt.AuditProbe() {
		t.Fatal("second probe inside the rate-limit window must be skipped")
	}
	if got := rt.auditErrors.Load(); got != before {
		t.Fatalf("rate-limited probe performed a write: errors %d -> %d", before, got)
	}
}

// TestAuditStateNotRequiredNeverBlocks 钉住向后兼容：没配 required 时，即使
// 连续失败到阈值也只是健康降级，不会报告 Blocked（HTTP 层据此放行写请求）。
func TestAuditStateNotRequiredNeverBlocks(t *testing.T) {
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

	rt.mu.Lock()
	_ = rt.audit.Close()
	rt.mu.Unlock()
	for i := 0; i < auditFailThreshold; i++ {
		rt.Audit(audit.Record{Action: "test.write", Target: "x", User: "u", Role: "admin"})
	}
	if st := rt.AuditState(); st.Required || st.Blocked {
		t.Fatalf("audit state = %+v, want no gate when required=false", st)
	}
	if rt.AuditProbe() {
		t.Fatal("probe must be a no-op when required=false")
	}
	if h := rt.Health(); h.Status != "degraded" {
		t.Fatalf("status = %q, want degraded (health still escalates)", h.Status)
	}
}

// TestWriteRejectedWhenAuditGateClosed 钉住「门控不止在 HTTP 层」：从站主站
// 与 OPC UA server 的写都汇到 Runtime.Write，必须在同一条链路上判断，否则
// 「REST 写被拒、SCADA 写照旧」会留下无痕写入。
func TestWriteRejectedWhenAuditGateClosed(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, requiredAuditConfig(dir))
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	rt.mu.Lock()
	_ = rt.audit.Close()
	rt.mu.Unlock()
	rt.Audit(audit.Record{Action: "test.write", Target: "x", User: "u", Role: "admin"})

	_, err = rt.Write(ctx, "v1", []httpapi.WriteItem{{Point: "c"}})
	if err == nil {
		t.Fatal("write must be rejected while the audit gate is closed")
	}
	var ae *httpapi.APIError
	if !errors.As(err, &ae) || ae.Code != "audit.unavailable" {
		t.Fatalf("err = %v, want audit.unavailable", err)
	}
	if ae.Status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", ae.Status)
	}

	// 恢复存储后，探测成功即重新放行——门控是熔断器，不是永久开关。
	fresh, err := audit.Open(audit.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()
	rt.mu.Lock()
	rt.audit = fresh
	rt.mu.Unlock()
	rt.auditLastProbe.Store(0)
	if _, err := rt.Write(ctx, "v1", []httpapi.WriteItem{{Point: "c"}}); err != nil {
		t.Fatalf("write after probe recovery: %v", err)
	}
}
