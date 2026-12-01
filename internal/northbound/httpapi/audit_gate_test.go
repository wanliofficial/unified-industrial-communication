package httpapi

// audit_gate_test.go 守护北向 API 在 storage.audit.required 下的 fail-closed
// 行为（等保 1.3 c）。
//
// 三层语义：
//   - 门关时，变更类请求得到 503 audit.unavailable + Retry-After，且处理器
//     根本没被执行（不能出现「拒了响应、写了设备」）；
//   - 只读请求与只读语义的 POST（配置校验）照常可用——审计故障时更需要看清
//     状态与校验配置；
//   - 门开着但「这个请求自己的审计写失败了」时，2xx 会被改写成 503，并如实
//     说明「操作可能已执行但未留痕」；已经返回 4xx 的请求保持原错误，不被
//     一个 503 掩盖。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"uic/internal/model"
)

const gateWriteBody = `{"point":"p1","value":{"type":"float32","num":2.5}}`

func postWrite(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/p1/write", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func errorCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v body=%s", err, rec.Body.String())
	}
	return env.Error.Code
}

func TestIsMutating(t *testing.T) {
	s, _ := newServer(t, Options{})
	cases := []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "/api/v1/devices", false},
		{http.MethodGet, "/api/v1/audit/verify", false},
		{http.MethodHead, "/api/v1/devices", false},
		{http.MethodOptions, "/api/v1/devices", false},
		{http.MethodPost, "/api/v1/points/d1/p1/write", true},
		{http.MethodPost, "/api/v1/config/apply", true},
		{http.MethodPost, "/api/v1/config/validate", false}, // 只读语义的 POST
		{http.MethodPut, "/api/v1/config", true},
		{http.MethodPatch, "/api/v1/devices/d1", true},
		{http.MethodDelete, "/api/v1/devices/d1", true},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := s.isMutating(r, tc.path); got != tc.want {
			t.Fatalf("%s %s: isMutating = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestAuditGateRejectsMutationsWhenBlocked(t *testing.T) {
	s, be := newServer(t, Options{})
	be.auditState = AuditState{Required: true, Blocked: true}
	writes := 0
	be.writeFn = func(_ context.Context, _ string, items []WriteItem) ([]WriteResult, error) {
		writes++
		out := make([]WriteResult, 0, len(items))
		for _, it := range items {
			out = append(out, WriteResult{Point: it.Point, OK: true, Quality: model.QualityGood})
		}
		return out, nil
	}

	rec := postWrite(t, s, gateWriteBody)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
	}
	if code := errorCodeOf(t, rec); code != "audit.unavailable" {
		t.Fatalf("error code = %q, want audit.unavailable", code)
	}
	if got := rec.Header().Get("Retry-After"); got != "5" {
		t.Fatalf("Retry-After = %q, want 5", got)
	}
	if writes != 0 {
		t.Fatalf("handler ran %d times while the gate is closed — refused response must not hide a real write", writes)
	}
	if be.probeCalls != 1 {
		t.Fatalf("probe calls = %d, want 1 (half-open attempt)", be.probeCalls)
	}

	// 只读请求不受门控影响：审计故障时运维更需要看得见状态。
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET while gate closed = %d, want 200", rec.Code)
	}

	// 只读语义的 POST（配置校验）照常可用。
	req = httptest.NewRequest(http.MethodPost, "/api/v1/config/validate", strings.NewReader(`{"site":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only POST while gate closed = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// 未知写方法也要被拦（漏拦一个写方法等于放行一条无痕写入）。
	req = httptest.NewRequest(http.MethodPut, "/api/v1/points/d1/p1/write", strings.NewReader(gateWriteBody))
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT while gate closed = %d, want 503", rec.Code)
	}
}

func TestAuditGateProbeReopens(t *testing.T) {
	s, be := newServer(t, Options{})
	be.auditState = AuditState{Required: true, Blocked: true}
	be.auditProbe = true // 探测成功 = 审计已恢复

	rec := postWrite(t, s, gateWriteBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 after successful probe (body=%s)", rec.Code, rec.Body.String())
	}
	if be.probeCalls != 1 {
		t.Fatalf("probe calls = %d, want 1", be.probeCalls)
	}
	if be.auditState.Blocked {
		t.Fatal("fake backend should report the gate reopened")
	}
}

func TestAuditGateRewritesSuccessWhenAuditWriteFailed(t *testing.T) {
	s, be := newServer(t, Options{})
	be.auditState = AuditState{Required: true}
	writes := 0
	be.writeFn = func(ctx context.Context, _ string, items []WriteItem) ([]WriteResult, error) {
		writes++
		// 模拟 runtime：业务动作已执行，但这条动作的审计写失败。
		MarkAuditFailure(ctx)
		out := make([]WriteResult, 0, len(items))
		for _, it := range items {
			out = append(out, WriteResult{Point: it.Point, OK: true, Quality: model.QualityGood})
		}
		return out, nil
	}

	rec := postWrite(t, s, gateWriteBody)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 when this request could not be audited (body=%s)", rec.Code, rec.Body.String())
	}
	if code := errorCodeOf(t, rec); code != "audit.unavailable" {
		t.Fatalf("error code = %q, want audit.unavailable", code)
	}
	// 诚实性：动作确实执行了，响应必须说明这一点，避免客户端盲目重试。
	if !strings.Contains(rec.Body.String(), "may have been applied") {
		t.Fatalf("response must warn that the operation may have been applied: %s", rec.Body.String())
	}
	if writes != 1 {
		t.Fatalf("writes = %d, want 1 (the mutation did happen)", writes)
	}
	if got := rec.Header().Get("Retry-After"); got != "5" {
		t.Fatalf("Retry-After = %q, want 5", got)
	}
}

// TestAuditGateKeepsClientErrorWhenAuditFailed 钉住「不掩盖真实错误」：handler
// 已经返回 4xx 时，即使审计也失败了，响应仍是那个 4xx——用 503 盖掉 400 会
// 让调用方以为是服务端故障并重试。
func TestAuditGateKeepsClientErrorWhenAuditFailed(t *testing.T) {
	s, be := newServer(t, Options{})
	be.auditState = AuditState{Required: true}
	be.writeFn = func(ctx context.Context, _ string, _ []WriteItem) ([]WriteResult, error) {
		MarkAuditFailure(ctx)
		return nil, Errf(http.StatusBadRequest, "request.invalid", "bad write")
	}

	rec := postWrite(t, s, gateWriteBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 preserved (body=%s)", rec.Code, rec.Body.String())
	}
	if code := errorCodeOf(t, rec); code != "request.invalid" {
		t.Fatalf("error code = %q, want request.invalid", code)
	}
}

// TestAuditGateBufferedResponseMatchesDirect 守护「缓冲不改变正常响应」：required
// 模式只是加了一层缓冲，成功响应必须与直连路径逐字节一致（含 Content-Type）。
func TestAuditGateBufferedResponseMatchesDirect(t *testing.T) {
	plain, _ := newServer(t, Options{})
	direct := postWrite(t, plain, gateWriteBody)

	guarded, be := newServer(t, Options{})
	be.auditState = AuditState{Required: true}
	buffered := postWrite(t, guarded, gateWriteBody)

	if buffered.Code != direct.Code {
		t.Fatalf("code = %d, want %d", buffered.Code, direct.Code)
	}
	if got, want := buffered.Body.String(), direct.Body.String(); got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
	if got, want := buffered.Header().Get("Content-Type"), direct.Header().Get("Content-Type"); got != want {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
	if got := buffered.Header().Get("X-Request-Id"); got == "" {
		t.Fatal("buffered response lost X-Request-Id")
	}
}

// TestAuditGateIgnoredWhenNotRequired 钉住向后兼容：默认配置（required=false）
// 下，即使后端报告审计失败，写请求照常执行并返回 2xx。
func TestAuditGateIgnoredWhenNotRequired(t *testing.T) {
	s, be := newServer(t, Options{})
	be.writeFn = func(ctx context.Context, _ string, items []WriteItem) ([]WriteResult, error) {
		MarkAuditFailure(ctx) // ctx 上没有标记时是空操作
		out := make([]WriteResult, 0, len(items))
		for _, it := range items {
			out = append(out, WriteResult{Point: it.Point, OK: true})
		}
		return out, nil
	}

	rec := postWrite(t, s, gateWriteBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 when required=false (body=%s)", rec.Code, rec.Body.String())
	}
}

// TestAuditStatsExposeGateState 钉住可观测性：审计水位里要能直接看到
// required/blocked，运维不必去猜「为什么写请求都被拒」。
func TestAuditStatsExposeGateState(t *testing.T) {
	s, be := newServer(t, Options{})
	be.auditState = AuditState{Required: true, Blocked: true}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/audit/stats", nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Required bool `json:"required"`
		Blocked  bool `json:"blocked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Required || !body.Blocked {
		t.Fatalf("stats gate state = %+v, want required+blocked", body)
	}
}
