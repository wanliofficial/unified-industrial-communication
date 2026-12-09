package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"uic/internal/alarm"
	"uic/internal/audit"
	"uic/internal/auth"
	"uic/internal/cache"
	"uic/internal/config"
	"uic/internal/history"
	"uic/internal/model"
	"uic/internal/obs"
	"uic/internal/rbac"
)

// fakeBackend 实现全部 Backend 能力，只用内存数据，便于测接口契约。
type fakeBackend struct {
	health  Health
	ready   Ready
	version VersionInfo
	leader  LeaderInfo
	metrics string
	logs    []obs.Entry

	devices []DeviceView
	samples map[string]model.Sample
	writeFn func(ctx context.Context, device string, items []WriteItem) ([]WriteResult, error)

	cfg       json.RawMessage
	describe  config.DescribeInfo
	versions  []config.VersionInfo
	configs   map[string]json.RawMessage
	diff      config.Diff
	applyRes  config.ApplyResult
	rollbackR config.ApplyResult

	staged    StagedStatus
	beginFn   func(ctx context.Context, raw json.RawMessage, source string, policy StagedPolicy) (StagedStatus, error)
	advanceFn func(ctx context.Context, source string) (StagedStatus, error)
	abortFn   func(ctx context.Context, source string) (config.ApplyResult, error)

	commandFn func(ctx context.Context, action string, params map[string]any) (any, error)

	streamFn func(filter func(model.Sample) bool, buffer int) (<-chan cache.Event, func())

	bundle []byte

	// artifacts 是 DiagnosticsArtifact 的可控返回值（按名索引），artifactErr 非 nil
	// 时返回该错误。供 per-artifact 端点测试注入。
	artifacts   map[string][]byte
	artifactFn  func(name string) ([]byte, error)
	artifactErr error

	// probeReport 是 Probe 固定返回的响应（probeErr 非 nil 时返回该错误）。
	probeReport ProbeReport
	probeErr    error

	// probeQuery 记录最近一次调用入参，供路由/handler 测试断言。
	probeQuery ProbeQuery

	// logsLimit / pointsLimit 记录最近一次 Logs / Points 的 limit 入参，供
	// 「httpapi 层在调用后端前夹取响应条数上限」的测试断言。
	logsLimit   int
	pointsLimit int

	auditLog []audit.Record
	auditOff bool
	// auditState 是 required 模式门控的可控状态；auditProbe 控制探测结果。
	auditState AuditState
	auditProbe bool
	// probeCalls 记录 AuditProbe 被调用的次数（断言限流/半开语义）。
	probeCalls int

	alarms      []alarm.Status
	alarmCounts alarm.Counts
	ackFn       func(ctx context.Context, ids []string, all bool, by string) ([]alarm.Status, error)
	alarmCh     chan alarm.Event

	historyFn    func(q history.Query) (history.Result, error)
	historyStats history.Stats
	historyOn    bool

	mu       sync.Mutex
	recorded []string
}

func (f *fakeBackend) Health() Health       { return f.health }
func (f *fakeBackend) Ready() Ready         { return f.ready }
func (f *fakeBackend) Version() VersionInfo { return f.version }
func (f *fakeBackend) Leader() LeaderInfo   { return f.leader }
func (f *fakeBackend) Metrics() string      { return f.metrics }
func (f *fakeBackend) Logs(device, level string, limit int) []obs.Entry {
	f.logsLimit = limit
	return f.logs
}

func (f *fakeBackend) Devices(q string) []DeviceView {
	if q == "" {
		return f.devices
	}
	var out []DeviceView
	for _, d := range f.devices {
		if strings.Contains(d.ID, q) || strings.Contains(d.Name, q) {
			out = append(out, d)
		}
	}
	return out
}

func (f *fakeBackend) Device(id string) (DeviceView, bool) {
	for _, d := range f.devices {
		if d.ID == id {
			return d, true
		}
	}
	return DeviceView{}, false
}

func (f *fakeBackend) Points(fl PointFilter) []model.Sample {
	f.pointsLimit = fl.Limit
	var out []model.Sample
	for _, s := range f.samples {
		if fl.Device != "" && s.DeviceID != fl.Device {
			continue
		}
		out = append(out, s)
	}
	return out
}

func (f *fakeBackend) Point(device, point string) (model.Sample, bool) {
	s, ok := f.samples[device+"/"+point]
	return s, ok
}

func (f *fakeBackend) Write(ctx context.Context, device string, items []WriteItem) ([]WriteResult, error) {
	if f.writeFn != nil {
		return f.writeFn(ctx, device, items)
	}
	out := make([]WriteResult, 0, len(items))
	for _, it := range items {
		out = append(out, WriteResult{Point: it.Point, OK: true, Quality: model.QualityGood})
	}
	return out, nil
}

func (f *fakeBackend) Config() (json.RawMessage, error) { return f.cfg, nil }
func (f *fakeBackend) Describe() config.DescribeInfo    { return f.describe }
func (f *fakeBackend) ValidateConfig(raw json.RawMessage) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return Errf(422, "config.invalid", "bad config: %v", err)
	}
	return nil
}
func (f *fakeBackend) ApplyConfig(_ context.Context, raw json.RawMessage, source string) (config.ApplyResult, error) {
	return f.applyRes, nil
}
func (f *fakeBackend) ConfigVersions() []config.VersionInfo { return f.versions }
func (f *fakeBackend) ConfigVersion(id string) (json.RawMessage, error) {
	if v, ok := f.configs[id]; ok {
		return v, nil
	}
	return nil, Errf(http.StatusNotFound, "config.version_not_found", "no such version %q", id)
}
func (f *fakeBackend) ConfigDiff(from, to string) (config.Diff, error) { return f.diff, nil }
func (f *fakeBackend) Rollback(_ context.Context, version string) (config.ApplyResult, error) {
	return f.rollbackR, nil
}

func (f *fakeBackend) BeginStaged(ctx context.Context, raw json.RawMessage, source string, policy StagedPolicy) (StagedStatus, error) {
	if f.beginFn != nil {
		return f.beginFn(ctx, raw, source, policy)
	}
	return f.staged, nil
}

func (f *fakeBackend) AdvanceStaged(ctx context.Context, source string) (StagedStatus, error) {
	if f.advanceFn != nil {
		return f.advanceFn(ctx, source)
	}
	return f.staged, nil
}

func (f *fakeBackend) AbortStaged(ctx context.Context, source string) (config.ApplyResult, error) {
	if f.abortFn != nil {
		return f.abortFn(ctx, source)
	}
	return f.rollbackR, nil
}

func (f *fakeBackend) StagedStatusOf() StagedStatus { return f.staged }

func (f *fakeBackend) Command(ctx context.Context, action string, params map[string]any) (any, error) {
	if f.commandFn != nil {
		return f.commandFn(ctx, action, params)
	}
	return map[string]any{"ok": true}, nil
}

func (f *fakeBackend) Stream(filter func(model.Sample) bool, buffer int) (<-chan cache.Event, func()) {
	if f.streamFn != nil {
		return f.streamFn(filter, buffer)
	}
	ch := make(chan cache.Event, buffer)
	return ch, func() { close(ch) }
}

func (f *fakeBackend) Alarms(fl alarm.Filter) []alarm.Status {
	out := make([]alarm.Status, 0, len(f.alarms))
	for _, st := range f.alarms {
		if len(fl.States) > 0 && !slicesContainsState(fl.States, st.State) {
			continue
		}
		if len(fl.Severities) > 0 {
			ok := false
			for _, want := range fl.Severities {
				if st.Severity == want {
					ok = true
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, st)
	}
	return out
}

func (f *fakeBackend) Alarm(id string) (alarm.Status, bool) {
	for _, st := range f.alarms {
		if st.ID == id {
			return st, true
		}
	}
	return alarm.Status{}, false
}

func (f *fakeBackend) AlarmCounts() alarm.Counts { return f.alarmCounts }

func (f *fakeBackend) AckAlarms(ctx context.Context, ids []string, all bool, by string) ([]alarm.Status, error) {
	if f.ackFn != nil {
		return f.ackFn(ctx, ids, all, by)
	}
	var out []alarm.Status
	for _, st := range f.alarms {
		if all || slicesContains(ids, st.ID) {
			st.State = alarm.StateAcked
			st.Acknowledged = true
			st.AckBy = by
			out = append(out, st)
		}
	}
	return out, nil
}

func slicesContainsState(hay []alarm.State, needle alarm.State) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

func slicesContains(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

func (f *fakeBackend) AlarmStream(buffer int) (<-chan alarm.Event, func()) {
	if f.alarmCh == nil {
		f.alarmCh = make(chan alarm.Event, buffer)
	}
	return f.alarmCh, func() {}
}

func (f *fakeBackend) History(q history.Query) (history.Result, error) {
	if f.historyFn != nil {
		return f.historyFn(q)
	}
	return history.Result{Device: q.Device, Point: q.Point, From: q.From, To: q.To,
		Step: model.Duration(q.Step), Agg: q.Agg}, nil
}

func (f *fakeBackend) HistoryStats() (history.Stats, bool) {
	return f.historyStats, f.historyOn
}

func (f *fakeBackend) DiagnosticsBundle(ctx context.Context) ([]byte, error) {
	return f.bundle, nil
}

func (f *fakeBackend) DiagnosticsArtifact(ctx context.Context, name string) ([]byte, error) {
	if f.artifactErr != nil {
		return nil, f.artifactErr
	}
	if f.artifactFn != nil {
		return f.artifactFn(name)
	}
	if data, ok := f.artifacts[name]; ok {
		return data, nil
	}
	return nil, fmt.Errorf("diagnostics: unknown artifact %q", name)
}

func (f *fakeBackend) Probe(ctx context.Context, q ProbeQuery) (ProbeReport, error) {
	f.probeQuery = q
	if f.probeErr != nil {
		return ProbeReport{}, f.probeErr
	}
	return f.probeReport, nil
}

func (f *fakeBackend) AuditState() AuditState { return f.auditState }

func (f *fakeBackend) AuditProbe() bool {
	f.probeCalls++
	if !f.auditProbe {
		return false
	}
	// 探测成功等价于「审计恢复」：门控随之打开。
	f.auditState.Blocked = false
	return true
}

func (f *fakeBackend) AuditQuery(fl audit.Filter) (audit.Result, error) {
	if f.auditOff {
		return audit.Result{}, Errf(http.StatusConflict, "audit.disabled", "audit storage is not enabled")
	}
	items := make([]audit.Record, 0, len(f.auditLog))
	for i := len(f.auditLog) - 1; i >= 0; i-- {
		items = append(items, f.auditLog[i])
	}
	if fl.Limit > 0 && len(items) > fl.Limit {
		items = items[:fl.Limit]
	}
	return audit.Result{Items: items, Total: len(items), Scanned: len(f.auditLog)}, nil
}

func (f *fakeBackend) AuditVerify() (audit.VerifyResult, error) {
	if f.auditOff {
		return audit.VerifyResult{}, Errf(http.StatusConflict, "audit.disabled", "audit storage is not enabled")
	}
	return audit.VerifyResult{Checked: len(f.auditLog), OK: true}, nil
}

func (f *fakeBackend) AuditStats() (audit.Stats, bool) {
	if f.auditOff {
		return audit.Stats{}, false
	}
	return audit.Stats{Records: uint64(len(f.auditLog)), LastSeq: uint64(len(f.auditLog))}, true
}

func (f *fakeBackend) RecordHTTP(path string, code int, d time.Duration) {
	f.mu.Lock()
	f.recorded = append(f.recorded, path)
	f.mu.Unlock()
}

func newServer(t *testing.T, opt Options) (*Server, *fakeBackend) {
	t.Helper()
	be := &fakeBackend{
		health:  Health{Status: "ok"},
		ready:   Ready{Ready: true, Checks: []Check{{Name: "config", OK: true}}},
		version: VersionInfo{Version: "test", APIVer: 1},
		metrics: "# HELP x y\nx 1\n",
		devices: []DeviceView{{ID: "d1", Name: "device one", ConfiguredState: "enabled", RuntimeState: "collecting"}},
		samples: map[string]model.Sample{
			"d1/p1": {DeviceID: "d1", PointID: "p1", Value: model.NumValue(model.TypeFloat32, 1.5), Quality: model.QualityGood},
		},
		cfg:      json.RawMessage(`{"site":"test"}`),
		versions: []config.VersionInfo{{Version: "sha256:a", Current: true}},
		configs:  map[string]json.RawMessage{"sha256:a": json.RawMessage(`{"site":"a"}`)},
		bundle:   []byte("PK\x03\x04fake"),
	}
	s := New(opt, be, nil)
	return s, be
}

func TestAuthRequired(t *testing.T) {
	s, _ := newServer(t, Options{Token: "secret"})

	cases := []struct {
		path string
		code int
	}{
		{"/api/v1/health", 401},
		{"/healthz", 200},
		{"/readyz", 200},
		{"/api/v1/version", 200},
		{"/api/v1/metrics", 401},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.code {
			t.Fatalf("%s = %d, want %d", tc.path, rec.Code, tc.code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("authorized request = %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("wrong token = %d", rec.Code)
	}
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Error.Code != "auth.unauthorized" {
		t.Fatalf("code = %q", env.Error.Code)
	}
	if rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("missing WWW-Authenticate")
	}
}

func TestMetricsPublic(t *testing.T) {
	s, _ := newServer(t, Options{Token: "secret", MetricsPublic: true})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("metrics = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "uic_sse_clients") {
		t.Fatalf("missing sse metric: %s", rec.Body.String())
	}
}

func TestNotFoundEnvelope(t *testing.T) {
	s, _ := newServer(t, Options{})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices/ghost", nil))
	if rec.Code != 404 {
		t.Fatalf("code = %d", rec.Code)
	}
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Error.Code != "device.not_found" || env.Error.RequestID == "" {
		t.Fatalf("envelope = %+v", env)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id")
	}
}

func TestRequestIDPassthrough(t *testing.T) {
	s, _ := newServer(t, Options{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Header.Set("X-Request-Id", "client-123")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got != "client-123" {
		t.Fatalf("request id = %q", got)
	}
}

func TestDevicesAndPoints(t *testing.T) {
	s, _ := newServer(t, Options{})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices?q=device", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	var list struct {
		Items []DeviceView `json:"items"`
		Total int          `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || list.Items[0].ID != "d1" {
		t.Fatalf("list = %+v", list)
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/points/d1/p1", nil))
	if rec.Code != 200 {
		t.Fatalf("point code = %d", rec.Code)
	}
	var sm model.Sample
	if err := json.Unmarshal(rec.Body.Bytes(), &sm); err != nil {
		t.Fatal(err)
	}
	if sm.DeviceID != "d1" || sm.Quality != model.QualityGood {
		t.Fatalf("sample = %+v", sm)
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/points/d1/nope", nil))
	if rec.Code != 404 {
		t.Fatalf("missing point code = %d", rec.Code)
	}
}

func TestWriteOneAndBatch(t *testing.T) {
	s, be := newServer(t, Options{})
	be.writeFn = func(ctx context.Context, device string, items []WriteItem) ([]WriteResult, error) {
		if got := IdempotencyKey(ctx); got != "" && got != "idem-1" {
			t.Errorf("idempotency key = %q", got)
		}
		out := make([]WriteResult, 0, len(items))
		for _, it := range items {
			out = append(out, WriteResult{Point: it.Point, OK: true, Quality: model.QualityGood})
		}
		return out, nil
	}

	body := `{"point":"p1","value":{"type":"float32","num":2.5}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/p1/write", strings.NewReader(body))
	req.Header.Set("X-Idempotency-Key", "idem-1")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
	var res struct {
		Results []WriteResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 1 || !res.Results[0].OK {
		t.Fatalf("results = %+v", res.Results)
	}

	// path 与 body 的 point 不一致必须拒绝。
	req = httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/p2/write",
		strings.NewReader(`{"point":"p1","value":{"type":"float32","num":1}}`))
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("mismatch code = %d", rec.Code)
	}

	// 批量：空列表拒绝。
	req = httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/write", strings.NewReader(`{"writes":[]}`))
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("empty batch code = %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/write",
		strings.NewReader(`{"writes":[{"point":"p1","value":{"type":"float32","num":1}},{"point":"p2","value":{"type":"float32","num":2}}]}`))
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("batch code = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 2 {
		t.Fatalf("batch results = %+v", res.Results)
	}
}

// TestWriteRejectsBadIdempotencyKey 守护 X-Idempotency-Key 的有界与字符集：该键
// 会作为 runtime 幂等表的 map key（512 条上限）、集群模式下还随写请求进 raft
// 日志/快照复制。此前未做任何校验，客户端可塞到 MaxHeaderBytes（默认 1MiB）那么
// 长——几百条即可撑出数百 MiB 内存、把超大键复制进日志/快照（与 X-Request-Id
// 放大同类）。与 X-Request-Id 不同，非法键不静默丢弃而是 400：静默忽略会让客户端
// 以为「已去重」而实际没有，破坏重试语义。
func TestWriteRejectsBadIdempotencyKey(t *testing.T) {
	s, be := newServer(t, Options{})
	called := false
	be.writeFn = func(_ context.Context, _ string, items []WriteItem) ([]WriteResult, error) {
		called = true
		return []WriteResult{{Point: items[0].Point, OK: true, Quality: model.QualityGood}}, nil
	}
	body := `{"point":"p1","value":{"type":"float32","num":1}}`

	post := func(key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/p1/write", strings.NewReader(body))
		req.Header.Set("X-Idempotency-Key", key)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}

	// 正常键：放行，且键透传到后端。
	if rec := post("idem-1"); rec.Code != http.StatusOK {
		t.Fatalf("valid key code = %d body=%s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("valid key must reach the backend")
	}

	// 超长：1MiB 级别的键必须被拒，且后端不被调用。
	called = false
	if rec := post(strings.Repeat("x", maxIdempotencyKeyLen+1)); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized key code = %d, want 400", rec.Code)
	}
	if called {
		t.Fatal("oversized key must be rejected before reaching the backend")
	}

	// 含控制字符（换行）：挡住头注入/日志伪造。
	called = false
	if rec := post("idem\ninjected"); rec.Code != http.StatusBadRequest {
		t.Fatalf("control-char key code = %d, want 400", rec.Code)
	}
	if called {
		t.Fatal("control-char key must be rejected before reaching the backend")
	}

	// 恰好等于上限：放行（边界）。
	if rec := post(strings.Repeat("y", maxIdempotencyKeyLen)); rec.Code != http.StatusOK {
		t.Fatalf("at-limit key code = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBadJSONRejected(t *testing.T) {
	s, _ := newServer(t, Options{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/write", strings.NewReader(`{"writes":`))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("code = %d", rec.Code)
	}
	var env errorEnvelope
	json.Unmarshal(rec.Body.Bytes(), &env)
	if env.Error.Code != "request.bad_json" {
		t.Fatalf("code = %q", env.Error.Code)
	}

	// 未知字段必须拒绝（严格解码），避免拼写错误被静默忽略。
	req = httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/write",
		strings.NewReader(`{"writes":[],"typo":true}`))
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("unknown field code = %d", rec.Code)
	}
}

func TestConfigEndpoints(t *testing.T) {
	s, be := newServer(t, Options{})
	be.applyRes = config.ApplyResult{Version: "sha256:b", Applied: true}
	be.rollbackR = config.ApplyResult{Version: "sha256:a", Applied: true}
	be.diff = config.Diff{From: "sha256:a", To: "sha256:b", ChannelsAdded: []string{"ch2"}}

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	if rec.Code != 200 || rec.Body.String() != `{"site":"test"}` {
		t.Fatalf("config get = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/config/validate", strings.NewReader(`{"site":"x"}`)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Fatalf("validate = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/config/apply", strings.NewReader(`{"site":"x"}`)))
	if rec.Code != 200 {
		t.Fatalf("apply = %d %s", rec.Code, rec.Body.String())
	}
	var applied config.ApplyResult
	if err := json.Unmarshal(rec.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if !applied.Applied || applied.Restarted == nil {
		t.Fatalf("apply result = %+v (restartedDevices must be [] not null)", applied)
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config/versions", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "sha256:a") {
		t.Fatalf("versions = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config/versions/sha256:a", nil))
	if rec.Code != 200 || rec.Body.String() != `{"site":"a"}` {
		t.Fatalf("version = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config/diff?from=sha256:a&to=sha256:b", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ch2") {
		t.Fatalf("diff = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/config/rollback", strings.NewReader(`{"version":"sha256:a"}`)))
	if rec.Code != 200 {
		t.Fatalf("rollback = %d %s", rec.Code, rec.Body.String())
	}

	// 缺少 version 必须 400。
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/config/rollback", strings.NewReader(`{}`)))
	if rec.Code != 400 {
		t.Fatalf("rollback without version = %d", rec.Code)
	}
}

// TestConfigDescribe 验证站点侧只读镜像端点：它合并进程契约版本（apiVersion/
// schema/instanceId，来自 Version()）与配置描述（configVersion/site/影响面
// 计数，来自 Describe()），供中心管理平面做配置下发的版本协商与影响面预览。
// 这是中心拉取的唯一入口：configVersion 与本地目标哈希比对，相同则跳过下发。
func TestConfigDescribe(t *testing.T) {
	s, be := newServer(t, Options{})
	be.describe = config.DescribeInfo{
		ConfigVersion: "sha256:abc123",
		Site:          "plant-01",
		Devices:       12,
		Points:        340,
		Channels:      3,
	}
	be.version = VersionInfo{InstanceID: "uic-xxxx", Schema: 1, APIVer: 1}

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config/describe", nil))
	if rec.Code != 200 {
		t.Fatalf("describe = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"configVersion":"sha256:abc123"`,
		`"site":"plant-01"`,
		`"devices":12`,
		`"points":340`,
		`"channels":3`,
		`"apiVersion":1`,
		`"schemaVersion":1`,
		`"instanceId":"uic-xxxx"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("describe body %s missing %s", body, want)
		}
	}

	// 只读端点：任何角色只要有 config.read 即可查（operator 也行）。
	be.describe = config.DescribeInfo{Site: "plant-01"}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config/describe", nil))
	if rec.Code != 200 {
		t.Fatalf("describe as operator = %d", rec.Code)
	}
}

func TestCommand(t *testing.T) {
	s, be := newServer(t, Options{})
	be.commandFn = func(ctx context.Context, action string, params map[string]any) (any, error) {
		if action == "boom" {
			return nil, Errf(409, "outbox.disabled", "no sink")
		}
		if v, ok := params["_confirm"].(bool); !ok || !v {
			t.Errorf("confirm not propagated: %+v", params)
		}
		return map[string]any{"device": params["device"]}, nil
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/commands",
		strings.NewReader(`{"action":"driver.restart","params":{"device":"d1"},"confirm":true}`))
	s.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("command = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/commands", strings.NewReader(`{"action":"boom"}`)))
	if rec.Code != 409 {
		t.Fatalf("boom = %d", rec.Code)
	}
	var env errorEnvelope
	json.Unmarshal(rec.Body.Bytes(), &env)
	if env.Error.Code != "outbox.disabled" {
		t.Fatalf("code = %q", env.Error.Code)
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/commands", strings.NewReader(`{"params":{}}`)))
	if rec.Code != 400 {
		t.Fatalf("missing action = %d", rec.Code)
	}
}

func TestSSEHelloAndSample(t *testing.T) {
	s, be := newServer(t, Options{Heartbeat: time.Hour})
	be.streamFn = func(filter func(model.Sample) bool, buffer int) (<-chan cache.Event, func()) {
		ch := make(chan cache.Event, 4)
		sm := model.Sample{
			DeviceID: "d1", PointID: "p1", Value: model.NumValue(model.TypeFloat32, 2),
			Quality: model.QualityGood, Seq: 9,
		}
		if filter(sm) {
			ch <- cache.Event{Type: cache.EventSample, Sample: sm}
		}
		ch <- cache.Event{Type: cache.EventQuality, Sample: sm, From: model.QualityGood, To: model.QualityTimeout}
		return ch, func() {}
	}

	srv := httptest.NewServer(s)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		srv.URL+"/api/v1/stream?points=d1/p1", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" {
		t.Fatalf("content type = %q", resp.Header.Get("Content-Type"))
	}

	r := bufio.NewReader(resp.Body)
	var events []string
	var data []string
	for i := 0; i < 40; i++ {
		line, err := r.ReadString('\n')
		if err != nil {
			break
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			events = append(events, strings.TrimPrefix(line, "event: "))
		case strings.HasPrefix(line, "data: "):
			data = append(data, strings.TrimPrefix(line, "data: "))
		}
		if len(events) >= 3 {
			break
		}
	}
	cancel()
	if len(events) < 3 {
		t.Fatalf("events = %v data = %v", events, data)
	}
	if events[0] != "hello" || events[1] != "sample" || events[2] != "quality" {
		t.Fatalf("event order = %v", events)
	}
	var hello map[string]any
	if err := json.Unmarshal([]byte(data[0]), &hello); err != nil {
		t.Fatal(err)
	}
	if pts, ok := hello["points"].([]any); !ok || len(pts) != 1 || pts[0] != "d1/p1" {
		t.Fatalf("hello = %+v", hello)
	}
}

func TestSSEBadPattern(t *testing.T) {
	s, _ := newServer(t, Options{})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/stream?points=badpattern", nil))
	if rec.Code != 400 {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestDiagnosticsBundleHeaders(t *testing.T) {
	s, _ := newServer(t, Options{})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics/bundle", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("content type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, ".zip") {
		t.Fatalf("content disposition = %q", cd)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("empty bundle")
	}
}

func TestDiagnosticsArtifact(t *testing.T) {
	be := &fakeBackend{
		artifacts: map[string][]byte{
			"manifest":        []byte(`{"product":"uic"}`),
			"metrics":         []byte("# HELP x y\n"),
			"config.redacted": []byte(`{"site":"s"}`),
		},
	}
	s := New(Options{}, be, nil)

	// 每个合法 artifact 各返回正确 Content-Type、文件名与内容。
	for name, want := range be.artifacts {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
				"/api/v1/diagnostics/"+name, nil))
			if rec.Code != 200 {
				t.Fatalf("%s: code = %d, want 200 (body=%s)", name, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != diagnosticsArtifactMime[name] {
				t.Fatalf("%s: content type = %q, want %q", name, got, diagnosticsArtifactMime[name])
			}
			// 文件名必须带与其 Content-Type 相称的扩展名：调用方按扩展名决定
			// 用什么工具打开（.json 给 JSON 编辑器、.txt 给文本查看）。旧实现
			// 算好了带扩展名的 filename 却在写响应头时用回未带扩展名的名字，
			// 下载得到的是 uic-diag-metrics 这种无后缀文件。
			wantExt := ".json"
			if name == "metrics" {
				wantExt = ".txt"
			}
			if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "uic-diag-"+name+wantExt) {
				t.Fatalf("%s: content disposition = %q, want filename uic-diag-%s%s", name, cd, name, wantExt)
			}
			if rec.Body.String() != string(want) {
				t.Fatalf("%s: body = %q, want %q", name, rec.Body.String(), string(want))
			}
		})
	}

	// 未知 artifact 在路由层被 mime 表拦下，返回 404 + 稳定 code，且不触达后端。
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics/bogus", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown: code = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "diagnostics.unknown_artifact") {
		t.Fatalf("unknown: body = %s", rec.Body.String())
	}
}

func TestDiagnosticsArtifactBackendError(t *testing.T) {
	// 名称合法但后端生成失败时，错误如实上抛而非伪装成空文件。
	be := &fakeBackend{artifactErr: fmt.Errorf("boom")}
	s := New(Options{}, be, nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics/manifest", nil))
	if rec.Code == http.StatusOK {
		t.Fatalf("backend error swallowed: code = %d", rec.Code)
	}
}

func TestDiagnosticsArtifactUnavailable(t *testing.T) {
	// 后端返回「子系统未启用」哨兵时，端点须映射为 404 + 稳定 code，
	// 而非把它当 500 内部错误——这是调用方可预期的状态，不是服务端故障。
	be := &fakeBackend{artifactErr: fmt.Errorf("outbox not enabled: %w", ErrArtifactUnavailable)}
	s := New(Options{}, be, nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics/outbox", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "diagnostics.artifact_unavailable") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestCORSAndPreflight(t *testing.T) {
	s, _ := newServer(t, Options{AllowedOrigin: "https://ui.example"})
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/devices", nil)
	req.Header.Set("Origin", "https://ui.example")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 204 {
		t.Fatalf("preflight = %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://ui.example" {
		t.Fatal("missing CORS header")
	}
}

func TestBasePath(t *testing.T) {
	s, _ := newServer(t, Options{BasePath: "/uic"})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/uic/api/v1/health", nil))
	if rec.Code != 200 {
		t.Fatalf("base path = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != 404 {
		t.Fatalf("outside base path = %d", rec.Code)
	}
}

func TestMetricPathNormalization(t *testing.T) {
	s, _ := newServer(t, Options{})
	cases := map[string]string{
		"/api/v1/health":                     "/api/v1/health",
		"/api/v1/devices/d1":                 "/api/v1/devices/:device",
		"/api/v1/devices/d1/points":          "/api/v1/devices/:device/points",
		"/api/v1/points/d1/p1":               "/api/v1/points/:device/:point",
		"/api/v1/points/d1/p1/write":         "/api/v1/points/:device/:point/write",
		"/api/v1/points/d1/write":            "/api/v1/points/:device/write",
		"/api/v1/config/versions/sha256:abc": "/api/v1/config/versions/:id",
		"/api/v1/stream":                     "/api/v1/stream",
		// 固定诊断路由原样保留，动态 artifact 归一化。
		"/api/v1/diagnostics/bundle": "/api/v1/diagnostics/bundle",
		"/api/v1/diagnostics/probe":  "/api/v1/diagnostics/probe",
		"/api/v1/diagnostics/x.tar":  "/api/v1/diagnostics/:artifact",
		// 报警单条与确认带动态 id，且查不到会 404：必须归一化，否则任意 id
		// 都会成为新的指标标签、撑爆基数。
		"/api/v1/alarms/rule-high-temp":    "/api/v1/alarms/:id",
		"/api/v1/alarms/rule-low-tank/ack": "/api/v1/alarms/:id/ack",
		// 不存在（404）的设备/点位子路径同样不能把原始 id 带进标签。
		"/api/v1/devices/d1/whatever":     "/api/v1/devices/:device",
		"/api/v1/devices/d1/points/extra": "/api/v1/devices/:device/points",
		"/api/v1/points/d1/p1/extra":      "/api/v1/points/:device/:point",
		// 未命中任何已知路由的任意路径一律折叠成哨兵，不进标签。
		"/random-1":           metricPathOther,
		"/api/v1/nonexistent": metricPathOther,
		"/a/b/c/d/e":          metricPathOther,
		"/":                   metricPathOther,
	}
	for in, want := range cases {
		if got := s.metricPath(in); got != want {
			t.Fatalf("metricPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestMetricPathBoundedCardinality 是上面那条的性质化版本：同一类前缀下无论
// 出现多少个不同的路径参数，归一化后的标签集合都必须有限。这正是 metricPath
// 存在的理由——Prometheus 风格注册表从不回收标签组合。特别地，未命中任何已知
// 路由的任意路径（扫描器、404）必须全部折叠成同一个哨兵标签，否则随机 URL 就
// 能绕过归一化、无界增长标签集合。
func TestMetricPathBoundedCardinality(t *testing.T) {
	s, _ := newServer(t, Options{})
	ids := []string{"AAAA", "BBBB", "rule-x", "0", "../../../etc", "带空格"}
	templates := []string{
		"/api/v1/alarms/%s",
		"/api/v1/alarms/%s/ack",
		"/api/v1/devices/%s",
		"/api/v1/devices/%s/points",
		"/api/v1/devices/%s/points/extra",
		"/api/v1/devices/%s/whatever",
		"/api/v1/points/%s/p1",
		"/api/v1/points/d1/%s",
		"/api/v1/points/%s/p1/extra",
		"/api/v1/diagnostics/%s",
		// 任意未命中路由：这些是最容易被忽略的基数爆炸入口。
		"/%s",
		"/random/%s",
		"/anything/%s/deeper/%s",
	}
	seen := map[string]bool{}
	for _, tpl := range templates {
		for _, id := range ids {
			got := s.metricPath(fmt.Sprintf(tpl, id, id))
			if strings.Contains(got, id) {
				t.Fatalf("metricPath(%q) = %q 仍含原始路径参数 %q", tpl, got, id)
			}
			seen[got] = true
		}
	}
	// 13 个模板 × 6 个 id，但归一化后远少于 78 个标签，且全部不含原始 id。
	if len(seen) == 0 {
		t.Fatal("no labels produced")
	}
	t.Logf("归一化后得到 %d 个有限标签", len(seen))
}

func TestRecordsMetricPath(t *testing.T) {
	s, be := newServer(t, Options{})
	s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/devices/d1", nil))
	s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/devices/d2", nil))
	be.mu.Lock()
	defer be.mu.Unlock()
	if len(be.recorded) != 2 {
		t.Fatalf("recorded = %v", be.recorded)
	}
	if be.recorded[0] != "/api/v1/devices/:device" {
		t.Fatalf("recorded path = %q", be.recorded[0])
	}
}

// TestRecordsUnknownPathsCollapsed 验证未命中任何路由的任意路径（404、扫描器）
// 经 ServeHTTP 记录指标时都折叠成同一个哨兵标签——随机 URL 不得让标签集合
// 无界增长。这是 metricPath 那道防线在真实请求路径上的端到端守护。
func TestRecordsUnknownPathsCollapsed(t *testing.T) {
	s, be := newServer(t, Options{})
	for _, p := range []string{"/random-1", "/random-2", "/x/y/z", "/scan/aaa", "/scan/bbb"} {
		s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	be.mu.Lock()
	defer be.mu.Unlock()
	if len(be.recorded) != 5 {
		t.Fatalf("recorded = %d, want 5", len(be.recorded))
	}
	for i, got := range be.recorded {
		if got != metricPathOther {
			t.Fatalf("recorded[%d] = %q, want sentinel %q", i, got, metricPathOther)
		}
	}
}

func TestFailMapsContextErrors(t *testing.T) {
	s, be := newServer(t, Options{})
	be.commandFn = func(context.Context, string, map[string]any) (any, error) {
		return nil, context.DeadlineExceeded
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/commands", strings.NewReader(`{"action":"x"}`)))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("code = %d", rec.Code)
	}

	be.commandFn = func(context.Context, string, map[string]any) (any, error) {
		return nil, errors.New("unexpected")
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/commands", strings.NewReader(`{"action":"x"}`)))
	if rec.Code != 500 {
		t.Fatalf("internal code = %d", rec.Code)
	}
	var env errorEnvelope
	json.Unmarshal(rec.Body.Bytes(), &env)
	if env.Error.Code != "internal.error" || strings.Contains(env.Error.Message, "unexpected") {
		t.Fatalf("internal errors must not leak details: %+v", env.Error)
	}
}

func TestReadyNotReady(t *testing.T) {
	s, be := newServer(t, Options{})
	be.ready = Ready{Ready: false, Checks: []Check{{Name: "storage", OK: false, Detail: "ro"}}}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestBodyTooLarge(t *testing.T) {
	s, _ := newServer(t, Options{MaxBodyBytes: 16})
	big := `{"writes":[{"point":"p1","value":{"type":"float32","num":1}}]}`
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/write", strings.NewReader(big)))
	if rec.Code != 400 {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestSSEPatternParsing(t *testing.T) {
	p, err := parsePatterns("")
	if err != nil || !p.all {
		t.Fatalf("empty = %+v %v", p, err)
	}
	p, err = parsePatterns("d1/p1, d2/p2")
	if err != nil {
		t.Fatal(err)
	}
	if !p.match("d1", "p1") || !p.match("d2", "p2") || p.match("d1", "p2") {
		t.Fatalf("match rules wrong: %+v", p)
	}
	if got := p.String(); len(got) != 2 || got[0] != "d1/p1" {
		t.Fatalf("string = %v", got)
	}
	for _, bad := range []string{"nope", "/p1", "d1/", "d*/p1", "d1/p*"} {
		if _, err := parsePatterns(bad); err == nil {
			t.Fatalf("%q should be rejected", bad)
		}
	}
}

// TestStreamPatternCap 守护单条 SSE 订阅的 points 模式数上限：p.list 的每个元素都会
// 在 filter 里被 pat.match 逐条匹配，而 filter 对 cache.Set 发布的每个采样都调用
// 一次（采集热路径）。一个带超大 points 列表的连接（PermRead 即可）会让每条样本做
// O(N) 匹配，拖慢采集主链路。256 已远超实际需要。
func TestStreamPatternCap(t *testing.T) {
	// 恰好等于上限：放行（边界，锁住「>=」而非「>」的边界）。
	atCap := buildPatterns(maxStreamPatterns)
	if _, err := parsePatterns(atCap); err != nil {
		t.Fatalf("at-cap patterns rejected: %v", err)
	}
	// 超过上限：拒绝，且错误串点明「at most」。
	over := buildPatterns(maxStreamPatterns + 1)
	_, err := parsePatterns(over)
	if err == nil {
		t.Fatalf("over-cap patterns must be rejected")
	}
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
		t.Fatalf("over-cap status = %v, want 400", err)
	}
	if !strings.Contains(err.Error(), "at most") {
		t.Fatalf("over-cap error %q must mention the limit", err.Error())
	}
}

// buildPatterns 造 n 个合法 device/point 模式。
func buildPatterns(n int) string {
	parts := make([]string, 0, n)
	for i := 0; i < n; i++ {
		parts = append(parts, "d"+strconv.Itoa(i)+"/p")
	}
	return strings.Join(parts, ", ")
}

func TestWriteResultsShape(t *testing.T) {
	s, be := newServer(t, Options{})
	be.writeFn = func(ctx context.Context, device string, items []WriteItem) ([]WriteResult, error) {
		return []WriteResult{{Point: "p1", OK: false, Code: "point.not_found", Message: "nope"}}, nil
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/write",
		strings.NewReader(`{"writes":[{"point":"p1","value":{"type":"float32","num":1}}]}`)))
	if rec.Code != 200 {
		t.Fatalf("partial failure must stay 200, got %d", rec.Code)
	}
	var got struct {
		Results []WriteResult `json:"results"`
	}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if len(got.Results) != 1 || got.Results[0].Code != "point.not_found" {
		t.Fatalf("results = %+v", got.Results)
	}
}

// ---------------------------------------------------------------------------
// 报警
// ---------------------------------------------------------------------------

func alarmServer(t *testing.T) (*Server, *fakeBackend) {
	t.Helper()
	s, be := newServer(t, Options{})
	be.health = Health{Status: "ok", Alarms: alarm.Counts{Total: 3, Active: 1, Cleared: 1, Unknown: 1}}
	be.alarmCounts = be.health.Alarms
	be.alarms = []alarm.Status{
		{ID: "high-temp", Name: "高温", Severity: alarm.SeverityCritical, State: alarm.StateActive,
			Active: true, Count: 2, Message: "temperature above limit",
			UpdatedAt: time.Unix(1000, 0).UTC()},
		{ID: "low-level", Name: "低液位", Severity: alarm.SeverityWarning, State: alarm.StateCleared,
			Count: 1, UpdatedAt: time.Unix(1001, 0).UTC()},
		{ID: "ratio", Severity: alarm.SeverityInfo, State: alarm.StateNormal,
			UpdatedAt: time.Unix(1002, 0).UTC()},
	}
	return s, be
}

func TestAlarmsList(t *testing.T) {
	s, be := alarmServer(t)

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/alarms", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
	var env struct {
		Items  []alarm.Status `json:"items"`
		Total  int            `json:"total"`
		Counts alarm.Counts   `json:"counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Total != 3 || len(env.Items) != 3 {
		t.Fatalf("total = %d items = %d", env.Total, len(env.Items))
	}
	if env.Counts.Active != 1 || env.Counts.Total != 3 {
		t.Fatalf("counts = %+v", env.Counts)
	}
	if env.Items[0].ID != "high-temp" || env.Items[0].State != alarm.StateActive {
		t.Fatalf("first item = %+v", env.Items[0])
	}

	// 过滤条件透传给 backend。
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/alarms?state=active,cleared&severity=warning", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("filtered body = %s", rec.Body)
	}

	// 未知取值必须报错：静默忽略会返回「全部规则」，看起来像过滤生效了。
	for _, q := range []string{"state=bogus", "severity=fatal"} {
		rec = httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/alarms?"+q, nil))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "request.invalid") {
			t.Fatalf("%s: code = %d body = %s", q, rec.Code, rec.Body)
		}
	}
	_ = be
}

func TestAlarmGet(t *testing.T) {
	s, _ := alarmServer(t)

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/alarms/low-level", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
	var st alarm.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.ID != "low-level" || st.State != alarm.StateCleared {
		t.Fatalf("status = %+v", st)
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/alarms/nope", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "alarm.not_found") {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
}

func TestAlarmAckSingle(t *testing.T) {
	s, be := alarmServer(t)
	var gotBy string
	be.ackFn = func(_ context.Context, ids []string, all bool, by string) ([]alarm.Status, error) {
		gotBy = by
		if all || len(ids) != 1 || ids[0] != "high-temp" {
			t.Fatalf("ids = %v all = %v", ids, all)
		}
		return []alarm.Status{{ID: "high-temp", State: alarm.StateAcked, Acknowledged: true, AckBy: by}}, nil
	}

	// 空 body：允许（只靠路径 ID）。
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/alarms/high-temp/ack", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
	if gotBy != "" {
		t.Fatalf("by = %q", gotBy)
	}
	if !strings.Contains(rec.Body.String(), `"acknowledged"`) || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("body = %s", rec.Body)
	}

	// 带操作人。
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/alarms/high-temp/ack", strings.NewReader(`{"by":"alice"}`))
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotBy != "alice" {
		t.Fatalf("code = %d by = %q body = %s", rec.Code, gotBy, rec.Body)
	}

	// 单条确认不允许再用 body 指定 ids/all。
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/alarms/high-temp/ack", strings.NewReader(`{"all":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}

	// by 过长。
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/alarms/high-temp/ack",
		strings.NewReader(`{"by":"`+strings.Repeat("x", 65)+`"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
}

func TestAlarmAckErrorsPassThrough(t *testing.T) {
	s, be := alarmServer(t)
	be.ackFn = func(context.Context, []string, bool, string) ([]alarm.Status, error) {
		return nil, Errf(http.StatusConflict, "alarm.not_active", "alarm %q is normal", "high-temp")
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/alarms/high-temp/ack", nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "alarm.not_active") {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
}

func TestAlarmsAckBatch(t *testing.T) {
	s, be := alarmServer(t)
	var gotIDs []string
	var gotAll bool
	var gotBy string
	be.ackFn = func(_ context.Context, ids []string, all bool, by string) ([]alarm.Status, error) {
		gotIDs, gotAll, gotBy = ids, all, by
		return []alarm.Status{{ID: "high-temp", State: alarm.StateAcked, Acknowledged: true}}, nil
	}

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/alarms/ack", strings.NewReader(body)))
		return rec
	}

	if rec := post(`{"ids":["high-temp","low-level"],"by":"bob"}`); rec.Code != http.StatusOK {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body)
	}
	if len(gotIDs) != 2 || gotAll || gotBy != "bob" {
		t.Fatalf("ids = %v all = %v by = %q", gotIDs, gotAll, gotBy)
	}

	if rec := post(`{"all":true}`); rec.Code != http.StatusOK || !gotAll {
		t.Fatalf("all: code = %d body = %s", rec.Code, rec.Body)
	}

	// 参数互斥与缺省。
	for _, body := range []string{`{}`, `{"all":true,"ids":["x"]}`, `{"ids":[]}`} {
		if rec := post(body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: code = %d body = %s", body, rec.Code, rec.Body)
		}
	}
}

// TestAlarmsAckBatchIDCap 守护单次确认的 ID 数上限：ids 会逐项进 AckMany 校验、
// 并最终 join 成审计记录的 Target。没有上限时一个 4MB body 就能塞数万个 ID，
// 既做无界工作又写出一条近 4MB 的审计记录（配合保留策略可挤出真实记录）。
func TestAlarmsAckBatchIDCap(t *testing.T) {
	s, be := alarmServer(t)
	called := false
	be.ackFn = func(_ context.Context, ids []string, all bool, by string) ([]alarm.Status, error) {
		called = true
		return nil, nil
	}
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/alarms/ack", strings.NewReader(body)))
		return rec
	}
	mkIDs := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = `"a` + strconv.Itoa(i) + `"`
		}
		return `{"ids":[` + strings.Join(parts, ",") + `]}`
	}

	// 恰好等于上限：放行（锁住「>」而非「>=」的边界）。
	if rec := post(mkIDs(maxAckIDs)); rec.Code != http.StatusOK {
		t.Fatalf("at-limit ids: code = %d body = %s", rec.Code, rec.Body)
	}
	called = false
	// 超过上限：拒绝，且处理器根本不被调用（不做无界工作）。
	if rec := post(mkIDs(maxAckIDs + 1)); rec.Code != http.StatusBadRequest {
		t.Fatalf("over-limit ids: code = %d body = %s", rec.Code, rec.Body)
	}
	if called {
		t.Fatal("over-limit ack still reached the backend (unbounded work)")
	}
}

// TestWriteBatchCap 守护单次批量写入的条目数上限（100）：每条写入都会进 doWrite
// 的逐项处理（幂等键、审计记录、驱动下发）。没有上限时一个 4MB 的默认 body 就能
// 塞进上万个写入项，让单条请求做无界工作、并写出海量审计记录（与 alarms/ack 的
// maxAckIDs 同类放大，见 TestAlarmsAckBatchIDCap）。这里钉住：恰好 100 放行、
// 101 拒绝且后端根本不被调用（不做无界工作）。
func TestWriteBatchCap(t *testing.T) {
	s, be := newServer(t, Options{})
	called := false
	be.writeFn = func(_ context.Context, _ string, items []WriteItem) ([]WriteResult, error) {
		called = true
		out := make([]WriteResult, 0, len(items))
		for _, it := range items {
			out = append(out, WriteResult{Point: it.Point, OK: true})
		}
		return out, nil
	}
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/points/d1/write", strings.NewReader(body)))
		return rec
	}
	mkWrites := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = `{"point":"p1","value":{"type":"float32","num":1}}`
		}
		return `{"writes":[` + strings.Join(parts, ",") + `]}`
	}

	// 恰好等于上限：放行（锁住「>」而非「>=」的边界）。
	if rec := post(mkWrites(100)); rec.Code != http.StatusOK {
		t.Fatalf("at-limit writes: code = %d body = %s", rec.Code, rec.Body.String())
	}
	called = false
	// 超过上限：拒绝，且处理器根本不被调用（不做无界工作）。
	if rec := post(mkWrites(101)); rec.Code != http.StatusBadRequest {
		t.Fatalf("over-limit writes: code = %d body = %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("over-limit write batch still reached the backend (unbounded work)")
	}
}

// TestLogsLimitClamp：/api/v1/logs 的 limit 必须在 2000 处夹取。没有夹取时，
// 客户端可用 ?limit=999999 让单条请求拉取远超需要的日志——响应体积与后端逐条
// 组装的工作都被放大（与 writeBatch 的条目上限同类）。断言实际传到后端的 limit。
func TestLogsLimitClamp(t *testing.T) {
	s, be := newServer(t, Options{})
	for _, tc := range []struct {
		q    string
		want int
	}{
		{"?limit=999999", 2000},
		{"?limit=2000", 2000},
		{"?limit=50", 50},
		{"", 200}, // 默认
	} {
		be.logsLimit = -1
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/logs"+tc.q, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: code = %d body = %s", tc.q, rec.Code, rec.Body.String())
		}
		if be.logsLimit != tc.want {
			t.Fatalf("%q: logs limit passed to backend = %d, want %d", tc.q, be.logsLimit, tc.want)
		}
	}
}

// TestPointsLimitClamp：/api/v1/points 的 limit 必须在 1000 处夹取（默认 100）。
// 该端点是「跨设备扫点位」的入口，没有上界时 ?limit=999999 会让单请求拉取整个
// 站点所有点位并逐条序列化。断言实际传到后端的 PointFilter.Limit。
func TestPointsLimitClamp(t *testing.T) {
	s, be := newServer(t, Options{})
	for _, tc := range []struct {
		q    string
		want int
	}{
		{"?limit=999999", 1000},
		{"?limit=1000", 1000},
		{"?limit=10", 10},
		{"", 100}, // 默认
	} {
		be.pointsLimit = -1
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/points"+tc.q, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: code = %d body = %s", tc.q, rec.Code, rec.Body.String())
		}
		if be.pointsLimit != tc.want {
			t.Fatalf("%q: points limit passed to backend = %d, want %d", tc.q, be.pointsLimit, tc.want)
		}
	}
}

// TestReadConfigBodyLimit：配置端点走的是 `readConfig`（MaxBytesReader → io.ReadAll），
// 与其它端点的 json.Decoder 是**不同**的读 body 路径。静态守护
// （TestMaxBytesReaderSites）只钉住「MaxBytesReader 存在」，却挡不住「把上限调成
// 天文数字」这种变异——那样 io.ReadAll 会把整段超大 body 读进内存（一次 OOM 攻击）。
// 这里用一个很小的 MaxBodyBytes 放大：合法的小配置放行、超过上限的 body 必须以
// 400 拒绝（MaxBytesReader 在读超限时让 io.ReadAll 返回错误），堵住无界读取。
func TestReadConfigBodyLimit(t *testing.T) {
	s, _ := newServer(t, Options{MaxBodyBytes: 16})
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/config/validate", strings.NewReader(body)))
		return rec
	}

	// 合法的小配置（<= 16 字节）：放行。
	if rec := post(`{"a":1}`); rec.Code != http.StatusOK {
		t.Fatalf("small config: code = %d body = %s", rec.Code, rec.Body.String())
	}
	// 超过 MaxBodyBytes：必须 400（而不是把整段 body 读完再交给后端）。
	big := `{"site":"` + strings.Repeat("x", 64) + `"}`
	if rec := post(big); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized config body: code = %d body = %s, want 400", rec.Code, rec.Body.String())
	}
}

// TestStagedBeginBodyLimit：灰度发布入口（`POST /api/v1/config/staged`）是**第三处**
// 独立的读 body 路径（`MaxBytesReader` → `json.Decoder`，body.Config 承载整份目标
// 配置）。静态守护 `TestMaxBytesReaderSites` 只钉住调用存在，挡不住「把上限调成天文
// 数字」——那样一次超大 body 会被 `Decode` 原样塞进 `json.RawMessage` 再交给后端。
// 这里用很小的 `MaxBodyBytes` 放大：小 body 放行、超过上限的 body 必须以 400 拒绝。
func TestStagedBeginBodyLimit(t *testing.T) {
	s, _ := newServer(t, Options{MaxBodyBytes: 16})
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/config/staged", strings.NewReader(body)))
		return rec
	}

	// 小 body（<= 16 字节）且 config 非空：放行。
	if rec := post(`{"config":1}`); rec.Code != http.StatusOK {
		t.Fatalf("small staged body: code = %d body = %s", rec.Code, rec.Body.String())
	}
	// 超过 MaxBodyBytes：必须 400，而不是把整份超大 config 读完交给后端。
	big := `{"config":{"site":"` + strings.Repeat("x", 64) + `"}}`
	if rec := post(big); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized staged body: code = %d body = %s, want 400", rec.Code, rec.Body.String())
	}
}

func TestAlarmStream(t *testing.T) {
	s, be := alarmServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/alarms/stream?heartbeat=1s", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}

	be.alarmCh <- alarm.Event{
		Type: alarm.EventRaised, At: time.Unix(2000, 0).UTC(), From: alarm.StateNormal,
		Status: alarm.Status{ID: "high-temp", Severity: alarm.SeverityCritical, State: alarm.StateActive, Active: true},
	}

	br := bufio.NewReader(resp.Body)
	readEvent := func() string {
		var lines []string
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				t.Fatalf("read: %v (got %v)", err, lines)
			}
			trimmed := strings.TrimRight(line, "\n")
			if trimmed == "" {
				return strings.Join(lines, "\n")
			}
			lines = append(lines, trimmed)
		}
	}
	hello := readEvent()
	if !strings.Contains(hello, "event: hello") || !strings.Contains(hello, `"active":1`) {
		t.Fatalf("hello = %s", hello)
	}
	joined := readEvent()
	if !strings.Contains(joined, "event: raised") {
		t.Fatalf("missing event name:\n%s", joined)
	}
	if !strings.Contains(joined, `"id":"high-temp"`) {
		t.Fatalf("missing status payload:\n%s", joined)
	}
}

func TestHealthIncludesAlarmCounts(t *testing.T) {
	s, _ := alarmServer(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var h struct {
		Alarms alarm.Counts `json:"alarms"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	if h.Alarms.Total != 3 || h.Alarms.Active != 1 || h.Alarms.Cleared != 1 {
		t.Fatalf("alarms = %+v", h.Alarms)
	}
}

func TestHistoryQueryParsing(t *testing.T) {
	s, be := newServer(t, Options{Now: func() time.Time {
		return time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	}})
	var got history.Query
	be.historyFn = func(q history.Query) (history.Result, error) {
		got = q
		return history.Result{Device: q.Device, Point: q.Point, From: q.From, To: q.To,
			Step: model.Duration(q.Step), Agg: q.Agg, Count: 1,
			Points: []history.Point{{Time: q.From, Value: model.NumValue(model.TypeFloat64, 1.5),
				Quality: model.QualityGood}}}, nil
	}

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/history?device=press&point=power&from=-2h&step=5m&agg=avg&limit=100", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
	if got.Device != "press" || got.Point != "power" {
		t.Fatalf("query = %+v", got)
	}
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if !got.From.Equal(now.Add(-2 * time.Hour)) {
		t.Fatalf("from = %s", got.From)
	}
	// to 缺省时必须由 runtime/store 补成「现在」，而不是零值。
	if !got.To.IsZero() {
		t.Fatalf("to = %s, want zero so the store applies its default", got.To)
	}
	if got.Step != 5*time.Minute || got.Agg != history.AggAvg || got.Limit != 100 {
		t.Fatalf("step/agg/limit = %s/%s/%d", got.Step, got.Agg, got.Limit)
	}
	if !strings.Contains(rec.Body.String(), `"count":1`) {
		t.Fatalf("body = %s", rec.Body.String())
	}

	// 绝对时刻也要接受。
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/history?device=press&point=power&to=2026-03-01T12:00:00Z", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
	if !got.To.Equal(now) {
		t.Fatalf("to = %s", got.To)
	}
}

func TestHistoryQueryErrors(t *testing.T) {
	s, _ := newServer(t, Options{})
	cases := []struct {
		name string
		url  string
		code int
		want string
	}{
		{"no device", "/api/v1/history?point=power", 400, "device and point are required"},
		{"no point", "/api/v1/history?device=press", 400, "device and point are required"},
		{"bad from", "/api/v1/history?device=d&point=p&from=yesterday", 400, "history.invalid_range"},
		{"bad to", "/api/v1/history?device=d&point=p&to=12:00", 400, "history.invalid_range"},
		{"bad step", "/api/v1/history?device=d&point=p&step=five", 400, "history.invalid_query"},
		{"zero step", "/api/v1/history?device=d&point=p&step=0s", 400, "step must be"},
		{"bad agg", "/api/v1/history?device=d&point=p&step=1m&agg=p95", 400, "history.invalid_query"},
		{"bad limit", "/api/v1/history?device=d&point=p&limit=abc", 400, "limit"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.url, nil))
			if rec.Code != c.code {
				t.Fatalf("code = %d, want %d (body %s)", rec.Code, c.code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Fatalf("body = %s, want mention of %q", rec.Body.String(), c.want)
			}
		})
	}
}

func TestHistoryDisabled(t *testing.T) {
	s, be := newServer(t, Options{})
	be.historyFn = func(q history.Query) (history.Result, error) {
		return history.Result{}, Errf(http.StatusConflict, "history.disabled",
			"history storage is not enabled in this configuration")
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/history?device=d&point=p", nil))
	if rec.Code != 409 {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "history.disabled") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestHealthSerializesHistory(t *testing.T) {
	s, be := newServer(t, Options{})
	be.health = Health{Status: "ok", History: HistoryHealth{
		Enabled: true, Records: 42, Bytes: 4096, MaxBytes: 1 << 20, Segments: 2,
		Evicted: 3, Errors: 1,
	}}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	var body struct {
		History HistoryHealth `json:"history"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.History.Enabled || body.History.Records != 42 || body.History.Segments != 2 {
		t.Fatalf("history = %+v", body.History)
	}
	// 未启用时也要有 history 字段（enabled=false），否则客户端要写两套分支。
	be.health = Health{Status: "ok"}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if !strings.Contains(rec.Body.String(), `"history":{"enabled":false}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

// ---------------------------------------------------------------------------
// 网络探测
// ---------------------------------------------------------------------------

// TestProbeHandlerChannelParsing：channel/device 参数支持重复与逗号分隔，去空
// 去重，保持出现顺序；timeout 越界夹取到 [100ms,10s]。通过 fakeBackend 记录的
// 入参断言解析结果，与 runtime 真实实现解耦。
func TestProbeHandlerChannelParsing(t *testing.T) {
	s, be := newServer(t, Options{})

	cases := []struct {
		name     string
		target   string
		wantChan []string
		wantDev  []string
		wantTO   time.Duration
	}{
		{"省略=全部", "/api/v1/diagnostics/probe", nil, nil, 3 * time.Second},
		{"重复参数", "/api/v1/diagnostics/probe?channel=a&channel=b", []string{"a", "b"}, nil, 3 * time.Second},
		{"逗号分隔", "/api/v1/diagnostics/probe?channel=a,b,c", []string{"a", "b", "c"}, nil, 3 * time.Second},
		{"混合+去重+去空", "/api/v1/diagnostics/probe?channel=a,b&channel=b,,a", []string{"a", "b"}, nil, 3 * time.Second},
		{"设备参数", "/api/v1/diagnostics/probe?device=d1,d2", nil, []string{"d1", "d2"}, 3 * time.Second},
		{"通道与设备混合", "/api/v1/diagnostics/probe?channel=c&device=d", []string{"c"}, []string{"d"}, 3 * time.Second},
		{"超时夹取下界", "/api/v1/diagnostics/probe?timeout=1ms", nil, nil, 100 * time.Millisecond},
		{"超时夹取上界", "/api/v1/diagnostics/probe?timeout=9999s", nil, nil, 10 * time.Second},
		{"超时非法回退默认", "/api/v1/diagnostics/probe?timeout=abc", nil, nil, 3 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			be.probeQuery = ProbeQuery{}
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.target, nil))
			if rec.Code != 200 {
				t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
			}
			if !equalStrings(be.probeQuery.Channels, tc.wantChan) {
				t.Fatalf("channels = %v, want %v", be.probeQuery.Channels, tc.wantChan)
			}
			if !equalStrings(be.probeQuery.Devices, tc.wantDev) {
				t.Fatalf("devices = %v, want %v", be.probeQuery.Devices, tc.wantDev)
			}
			if be.probeQuery.Timeout != tc.wantTO {
				t.Fatalf("timeout = %v, want %v", be.probeQuery.Timeout, tc.wantTO)
			}
		})
	}
}

// TestProbeHandlerUnknownChannel：Backend 返回的未知 channel 错误必须原样
// 透出（runtime 在这里返回 400 probe.unknown_channel）。
func TestProbeHandlerUnknownChannel(t *testing.T) {
	s, be := newServer(t, Options{})
	be.probeErr = Errf(http.StatusBadRequest, "probe.unknown_channel", "channel(s) not found: x")

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics/probe?channel=x", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "probe.unknown_channel") {
		t.Fatalf("body = %s, want probe.unknown_channel", rec.Body.String())
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// scheduler 块必须始终出现在 /api/v1/health 里（包括 unknown），
// 否则客户端要写两套分支，且「卡死」与「字段缺失」无法区分。
func TestHealthSerializesScheduler(t *testing.T) {
	s, be := newServer(t, Options{})
	be.health = Health{Status: "stalled", Scheduler: SchedulerHealth{
		Verdict: "stalled", AgeMs: 32000, StallAfterMs: 15000,
	}}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	var body struct {
		Status    string          `json:"status"`
		Scheduler SchedulerHealth `json:"scheduler"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Scheduler.Verdict != "stalled" || body.Scheduler.AgeMs != 32000 {
		t.Fatalf("scheduler = %+v", body.Scheduler)
	}
	if body.Scheduler.StallAfterMs != 15000 {
		t.Fatalf("stallAfterMs = %d, want 15000", body.Scheduler.StallAfterMs)
	}
	if body.Status != "stalled" {
		t.Fatalf("status = %q", body.Status)
	}
	// verdict 为空时字段也必须存在（零值序列化为 "verdict":""），不让客户端猜。
	be.health = Health{Status: "ok"}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if !strings.Contains(rec.Body.String(), `"scheduler":{"verdict":""`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

// TestLeaderEndpoint 验证 GET /api/v1/leader 的契约：它是「写之前先问路」的
// 端点，因此必须低门槛可读，且字段完整（角色、leader 地址、复制水位）。
func TestLeaderEndpoint(t *testing.T) {
	s, be := newServer(t, Options{Token: "secret", MetricsPublic: false})
	be.leader = LeaderInfo{
		Enabled:     true,
		Role:        "follower",
		InstanceID:  "node-a",
		Term:        7,
		LeaderID:    "node-b",
		LeaderAddr:  "10.0.0.2:7000",
		CommitIndex: 123,
		Healthy:     true,
		Peers: []PeerInfo{
			{ID: "node-a", Addr: "10.0.0.1:7000", Voter: true},
			{ID: "node-b", Addr: "10.0.0.2:7000", Voter: true},
		},
	}

	// 未认证：与 /api/v1/health 同一档（需要读权限的凭据），避免把集群拓扑
	// 完全公开；但也不要求更高权限——运维与负载均衡都要能读它。
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/leader", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d, want 401", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/leader", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d (%s)", rec.Code, rec.Body)
	}
	var got LeaderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body)
	}
	if got.Role != "follower" || got.LeaderID != "node-b" || got.CommitIndex != 123 || !got.Healthy {
		t.Fatalf("leader = %+v", got)
	}
	if len(got.Peers) != 2 || got.Peers[1].Addr != "10.0.0.2:7000" {
		t.Fatalf("peers = %+v", got.Peers)
	}

	// /health 里也带同一份视图：一次抓取就能判断「本副本是不是 leader」，
	// 不必再打一个端点。
	be.health = Health{Status: "ok", Leader: be.leader}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("health unauthenticated = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var hb struct {
		Status string     `json:"status"`
		Leader LeaderInfo `json:"leader"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &hb); err != nil {
		t.Fatal(err)
	}
	if hb.Leader.LeaderID != "node-b" || hb.Status != "ok" {
		t.Fatalf("health leader = %+v status=%q", hb.Leader, hb.Status)
	}
	// follower 角色不得把整体健康判成故障。
	if hb.Status != "ok" {
		t.Fatalf("status = %q, want ok", hb.Status)
	}
}

// TestHealthzTimestampIsUTC 守护对外时间戳统一 UTC 的契约（规范 §4.8.5：
// 「所有对外时间戳都是 UTC」）。
//
// 注入一个 +08:00 时区的固定时刻，验证 /healthz 的 ts 字段仍是 UTC——
// 即偏移为 0、且与「同一时刻用 UTC 表示」数值相等。这条守护不依赖任何运行时
// 配置：时区不是可配置项，是契约，靠测试钉死「无论本机时区如何，对外都是 UTC」。
// 与 audit 包的 TestRecordTimesAreUTC 同源，覆盖北向 HTTP 这条对外链路。
func TestHealthzTimestampIsUTC(t *testing.T) {
	moment := time.Date(2026, 3, 1, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	s, _ := newServer(t, Options{Now: func() time.Time { return moment }})

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Status string `json:"status"`
		TS     string `json:"ts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v (body=%s)", err, rec.Body.String())
	}
	// 响应里的 ts 必须带 Z（UTC）后缀，不能带 +08:00。
	if !strings.HasSuffix(env.TS, "Z") {
		t.Fatalf("ts = %q, want UTC 'Z' suffix", env.TS)
	}
	parsed, err := time.Parse(time.RFC3339, env.TS)
	if err != nil {
		t.Fatalf("parse ts %q: %v", env.TS, err)
	}
	if _, offset := parsed.Zone(); offset != 0 {
		t.Fatalf("ts offset = %d, want 0 (UTC)", offset)
	}
	// 与注入时刻必须是同一绝对时刻（时区只是表示，时刻不变）。
	if !parsed.Equal(moment) {
		t.Fatalf("ts = %s, want same instant as %s", parsed, moment)
	}
}

// ---------------------------------------------------------------------------
// R-3 认证安全策略集成测试
// ---------------------------------------------------------------------------

// newPolicyServer 构造带认证 + 策略的 HTTP server。token 是 Bearer Token，
// policyThresholds 为 nil 时使用默认阈值（等保基线）。
func newPolicyServer(t *testing.T, token string, policyThresholds *auth.AuthPolicy) (*Server, *auth.Policy) {
	t.Helper()
	p := auth.NewPolicy(policyThresholds, nil)
	// 注入真实时钟（测试里用短超时 + time.Sleep 控制时间）。
	var st *auth.Reloadable
	if token != "" {
		users := []auth.User{{Name: "t", Role: rbac.RoleAdmin, Token: token}}
		store, err := auth.NewStore(users, "")
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		st = auth.NewReloadable(store)
	} else {
		st = auth.NewReloadable(nil)
	}
	s, _ := newServer(t, Options{
		Token:  token,
		Auth:   st,
		Policy: p,
	})
	return s, p
}

func doGet(t *testing.T, s *Server, token, remote string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.RemoteAddr = remote
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec
}

// TestPolicyIPLockout 守护 per-IP 失败锁定：5 次失败后该 IP 被 429 拒绝；
// 成功认证后计数器重置；锁定过期后解锁。
func TestPolicyIPLockout(t *testing.T) {
	token := "token-for-lockout-test-1234"
	pcfg := &auth.AuthPolicy{
		MaxAuthFailures: 3,
		LockoutDuration: 300 * time.Millisecond,
	}
	s, _ := newPolicyServer(t, token, pcfg)
	ip := "192.0.2.1:1234"

	// 前 3 次失败，均 401。
	for i := 0; i < 3; i++ {
		rec := doGet(t, s, "wrong-"+token, ip)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: want 401, got %d", i, rec.Code)
		}
	}
	// 第 4 次尝试被锁，429。
	rec := doGet(t, s, "wrong-"+token, ip)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after lockout: want 429, got %d\nbody=%s", rec.Code, rec.Body.String())
	}
	// 带正确 Token 也照样被锁（IP 级别锁定不认 Token）。
	rec = doGet(t, s, token, ip)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("locked IP with good token: want 429, got %d", rec.Code)
	}
	// 锁定过期后恢复。
	time.Sleep(350 * time.Millisecond)
	rec = doGet(t, s, token, ip)
	if rec.Code != http.StatusOK {
		t.Fatalf("after lockout expiry: want 200, got %d\nbody=%s", rec.Code, rec.Body.String())
	}
	// 成功后失败计数器重置：再错 3 次才会再次锁。
	for i := 0; i < 3; i++ {
		rec = doGet(t, s, "wrong-"+token, ip)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("after reset attempt %d: want 401, got %d", i, rec.Code)
		}
	}
	rec = doGet(t, s, "wrong-"+token, ip)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after reset lockout: want 429, got %d", rec.Code)
	}
}

// TestPolicyGlobalCircuitBreaker 守护全局熔断：不同 IP 累计失败达到阈值后
// 所有请求被 429 拒绝；窗口过期后恢复。
func TestPolicyGlobalCircuitBreaker(t *testing.T) {
	token := "token-for-global-test-1234"
	pcfg := &auth.AuthPolicy{
		GlobalMaxFailures:     3,
		GlobalFailureWindow:   500 * time.Millisecond,
		GlobalLockoutDuration: 1 * time.Second,
	}
	s, _ := newPolicyServer(t, token, pcfg)

	// 3 个不同 IP 各失败 1 次，累计 3 次触发全局熔断。
	for _, ip := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"} {
		rec := doGet(t, s, "wrong", ip+":1234")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("ip %s: want 401, got %d", ip, rec.Code)
		}
	}
	// 第 4 个 IP（甚至正确 Token）被全局熔断拒绝。
	rec := doGet(t, s, token, "192.0.2.4:1234")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("global circuit: want 429, got %d", rec.Code)
	}
	// 熔断过期后恢复。
	time.Sleep(1100 * time.Millisecond)
	rec = doGet(t, s, token, "192.0.2.4:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("after global expiry: want 200, got %d", rec.Code)
	}
}

// TestPolicySessionExpiry 守护会话闲置超时：Token 首次认证成功后 31 分钟（超时
// 30 分钟）再次使用被 401 拒绝（需轮换 Token）。
func TestPolicySessionExpiry(t *testing.T) {
	token := "token-for-session-test-1234"
	pcfg := &auth.AuthPolicy{
		IdleTimeout: 30 * time.Millisecond, // 测试用极短超时
	}
	s, _ := newPolicyServer(t, token, pcfg)

	// 首次认证成功。
	rec := doGet(t, s, token, "192.0.2.1:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("first auth: want 200, got %d", rec.Code)
	}
	// 在窗口内（10ms 后）仍然有效。
	time.Sleep(10 * time.Millisecond)
	rec = doGet(t, s, token, "192.0.2.1:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("within window: want 200, got %d", rec.Code)
	}
	// 超时后（35ms）被拒。
	time.Sleep(30 * time.Millisecond)
	rec = doGet(t, s, token, "192.0.2.1:1234")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("after idle timeout: want 401, got %d\nbody=%s", rec.Code, rec.Body.String())
	}
	// 错误 Token 也不应通过（不是「会话超时导致误放」）。
	rec = doGet(t, s, "wrong-token", "192.0.2.1:1234")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token after expiry: want 401, got %d", rec.Code)
	}
}

// TestPolicyTrustedProxyXFF 守护可信代理 IP 提取：请求来自可信代理时，XFF
// 最右侧非可信跳作为锁定对象；不可信代理的 XFF 被忽略。
func TestPolicyTrustedProxyXFF(t *testing.T) {
	token := "token-for-xff-test-1234"
	pcfg := &auth.AuthPolicy{
		TrustedProxies:    []string{"10.0.0.0/24"},
		MaxAuthFailures:   2,
		LockoutDuration:   5 * time.Second,
		IdleTimeout:       1 * time.Minute,
		GlobalMaxFailures: 10,
	}
	s, _ := newPolicyServer(t, token, pcfg)

	// 请求来自 10.0.0.5（可信代理），XFF 真实客户端 192.0.2.99。
	r := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	r.Header.Set("Authorization", "Bearer wrong-token")
	r.Header.Set("X-Forwarded-For", "192.0.2.99, 10.0.0.5")
	r.RemoteAddr = "10.0.0.5:8080"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("first failure via XFF: want 401, got %d", rec.Code)
	}
	// 真实客户端 IP 192.0.2.99 失败 2 次后被锁。
	r2 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	r2.Header.Set("Authorization", "Bearer wrong-token")
	r2.Header.Set("X-Forwarded-For", "192.0.2.99, 10.0.0.5")
	r2.RemoteAddr = "10.0.0.5:8080"
	rec2 := httptest.NewRecorder()
	s.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("second failure: want 401, got %d", rec2.Code)
	}
	// 第三次：真实客户端 192.0.2.99 被锁 429。
	r3 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	r3.Header.Set("Authorization", "Bearer wrong-token")
	r3.Header.Set("X-Forwarded-For", "192.0.2.99, 10.0.0.5")
	r3.RemoteAddr = "10.0.0.5:8080"
	rec3 := httptest.NewRecorder()
	s.ServeHTTP(rec3, r3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("real client locked: want 429, got %d", rec3.Code)
	}
	// 不可信代理 203.0.113.1 的 XFF 被忽略，按 RemoteAddr 锁定（203.0.113.1 还未失败过）。
	r4 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	r4.Header.Set("Authorization", "Bearer wrong-token")
	r4.Header.Set("X-Forwarded-For", "192.0.2.99") // 不可信代理，忽略
	r4.RemoteAddr = "203.0.113.1:1234"
	rec4 := httptest.NewRecorder()
	s.ServeHTTP(rec4, r4)
	if rec4.Code != http.StatusUnauthorized {
		t.Fatalf("untrusted proxy: want 401, got %d", rec4.Code)
	}
}

// R-4 口令到期集成测试。使用 /api/v1/health（需 auth.read）验证过期语义。

// TestTokenMaxAge_ExpiredHTTP 守护：token 超期后认证被拒绝（401）。
func TestTokenMaxAge_ExpiredHTTP(t *testing.T) {
	token := "token-for-maxage-expired-1234"
	issuedAt := time.Now().Add(-time.Hour)
	users := []auth.User{{Name: "t", Role: rbac.RoleAdmin, Token: token, TokenIssuedAt: issuedAt}}
	store, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := &auth.AuthPolicy{TokenMaxAge: 30 * time.Minute}
	s, _ := newPolicyServer(t, "", cfg)
	// 替换凭据表（带创建时间）。
	s.opt.Auth.(*auth.Reloadable).Set(store)
	rec := doGet(t, s, token, "192.0.2.1:1234")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token: want 401, got %d\nbody=%s", rec.Code, rec.Body.String())
	}
}

// TestTokenMaxAge_ValidWithinWindowHTTP 守护：token 在有效期内认证通过（200）。
func TestTokenMaxAge_ValidWithinWindowHTTP(t *testing.T) {
	token := "token-for-maxage-valid-1234"
	issuedAt := time.Now().Add(-5 * time.Minute)
	users := []auth.User{{Name: "t", Role: rbac.RoleAdmin, Token: token, TokenIssuedAt: issuedAt}}
	store, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := &auth.AuthPolicy{TokenMaxAge: 30 * time.Minute}
	s, _ := newPolicyServer(t, "", cfg)
	s.opt.Auth.(*auth.Reloadable).Set(store)
	rec := doGet(t, s, token, "192.0.2.1:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token: want 200, got %d\nbody=%s", rec.Code, rec.Body.String())
	}
}

// TestTokenMaxAge_LegacyTokenNeverExpiresHTTP 守护：未配 issuedAt 的 legacy token 永不过期。
func TestTokenMaxAge_LegacyTokenNeverExpiresHTTP(t *testing.T) {
	token := "legacy-no-issuedat-123456"
	users := []auth.User{{Name: "api", Role: rbac.RoleAdmin, Token: token}}
	store, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := &auth.AuthPolicy{TokenMaxAge: time.Minute}
	s, _ := newPolicyServer(t, "", cfg)
	s.opt.Auth.(*auth.Reloadable).Set(store)
	rec := doGet(t, s, token, "192.0.2.1:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy token: want 200, got %d", rec.Code)
	}
}

// TestTokenMaxAge_ZeroMaxAgeNoCheckHTTP 守护：tokenMaxAge 未配置时不做过期检查。
func TestTokenMaxAge_ZeroMaxAgeNoCheckHTTP(t *testing.T) {
	token := "token-zero-maxage-1234"
	issuedAt := time.Now().Add(-time.Hour)
	users := []auth.User{{Name: "t", Role: rbac.RoleAdmin, Token: token, TokenIssuedAt: issuedAt}}
	store, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	// TokenMaxAge 为零：不启用过期检查。
	cfg := &auth.AuthPolicy{TokenMaxAge: 0}
	s, _ := newPolicyServer(t, "", cfg)
	s.opt.Auth.(*auth.Reloadable).Set(store)
	rec := doGet(t, s, token, "192.0.2.1:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("maxAge=0: want 200, got %d", rec.Code)
	}
}

// TestAuthRevoke 验证主动吊销会话的端到端行为：
//   - admin 吊销某用户后，该用户的旧 Token 立即 401；
//   - 被吊销用户自己的旧 Token 不能调用 revoke 端点（权限不够）；
//   - 吊销全部时 except 豁免调用方；
//   - Open 模式拒绝吊销（无会话可吊销）。
func TestAuthRevoke(t *testing.T) {
	tokAlice := "alice-revoke-123456789012"
	tokBob := "bob-revoke-123456789012"
	tokAdmin := "admin-revoke-123456789012"
	users := []auth.User{
		{Name: "alice", Role: rbac.RoleViewer, Token: tokAlice},
		{Name: "bob", Role: rbac.RoleOperator, Token: tokBob},
		{Name: "admin", Role: rbac.RoleAdmin, Token: tokAdmin},
	}
	st, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(t, Options{Auth: auth.NewReloadable(st)})

	// admin 吊销 alice。
	code, body := doAs(t, s, tokAdmin, http.MethodPost, "/api/v1/auth/revoke", `{"user":"alice"}`)
	if code != http.StatusOK {
		t.Fatalf("revoke alice = %d %s", code, body)
	}
	// alice 旧 Token 立即 401。
	rec := doGet(t, s, tokAlice, "192.0.2.1:1234")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("alice after revoke = %d, want 401", rec.Code)
	}
	// bob 不受影响。
	rec = doGet(t, s, tokBob, "192.0.2.1:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("bob after alice revoke = %d", rec.Code)
	}

	// 吊销全部（except admin 自己）。
	code, body = doAs(t, s, tokAdmin, http.MethodPost, "/api/v1/auth/revoke-all",
		`{"except":"`+tokAdmin+`"}`)
	if code != http.StatusOK {
		t.Fatalf("revoke all = %d %s", code, body)
	}
	rec = doGet(t, s, tokBob, "192.0.2.1:1234")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bob after revoke all = %d, want 401", rec.Code)
	}
	rec = doGet(t, s, tokAdmin, "192.0.2.1:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin after revoke all (exempt) = %d", rec.Code)
	}

	// Open 模式拒绝吊销。
	openSt, _ := auth.NewStore(nil, "")
	s2, _ := newServer(t, Options{Auth: auth.NewReloadable(openSt)})
	code, _ = doAs(t, s2, tokAdmin, http.MethodPost, "/api/v1/auth/revoke", `{"user":"x"}`)
	if code != http.StatusConflict {
		t.Fatalf("revoke in open mode = %d, want 409", code)
	}
}

// TestAuthRevokeAllRejectsMalformedBody 守护「读不懂 ≠ 没写」：旧实现用
// `_ = Decode` 吞掉错误，一个截断的 `{"except":` 会被当成「无豁免」而吊销
// 全部会话（含调用方自己）。畸形 body 必须 400，且会话不受影响。
func TestAuthRevokeAllRejectsMalformedBody(t *testing.T) {
	tokAdmin := "admin-revoke-malformed-123"
	users := []auth.User{{Name: "admin", Role: rbac.RoleAdmin, Token: tokAdmin}}
	st, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(t, Options{Auth: auth.NewReloadable(st)})

	code, body := doAs(t, s, tokAdmin, http.MethodPost, "/api/v1/auth/revoke-all", `{"except":`)
	if code != http.StatusBadRequest {
		t.Fatalf("malformed body = %d %s, want 400", code, body)
	}
	if rec := doGet(t, s, tokAdmin, "192.0.2.1:1234"); rec.Code != http.StatusOK {
		t.Fatalf("admin got revoked by a malformed body: %d", rec.Code)
	}

	// 空 body 仍然合法：等价于 except 为空。但调用方自己始终豁免——旧实现把
	// 「空 except」当成「无豁免全部吊销」，会把执行 revoke-all 的管理员也一起踢
	// 下线，多副本部署里等于把所有 admin 锁死。现在空 body 也必须保住调用方。
	code, body = doAs(t, s, tokAdmin, http.MethodPost, "/api/v1/auth/revoke-all", "")
	if code != http.StatusOK {
		t.Fatalf("empty body = %d %s, want 200", code, body)
	}
	if rec := doGet(t, s, tokAdmin, "192.0.2.1:1234"); rec.Code != http.StatusOK {
		t.Fatalf("calling admin was locked out by empty-except revoke-all: %d", rec.Code)
	}
}

// TestAuthRevokeAllEmptyExceptKeepsCaller 专门守护「吊销全部时调用方自动豁免」：
// 无论 except 是否提供，执行吊销的管理员自己的会话都必须存活，否则一次忘传
// except 的调用就能把所有 admin 锁死。
func TestAuthRevokeAllEmptyExceptKeepsCaller(t *testing.T) {
	tokAdmin := "admin-selfkeep-123456"
	tokOther := "otheradmin-12345678"
	users := []auth.User{
		{Name: "admin", Role: rbac.RoleAdmin, Token: tokAdmin},
		{Name: "backup", Role: rbac.RoleAdmin, Token: tokOther},
	}
	st, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(t, Options{Auth: auth.NewReloadable(st)})

	// 空 except：吊销「非调用方」的所有会话，但调用方 admin 必须存活。
	code, body := doAs(t, s, tokAdmin, http.MethodPost, "/api/v1/auth/revoke-all", "")
	if code != http.StatusOK {
		t.Fatalf("revoke-all (empty except) = %d %s", code, body)
	}
	if rec := doGet(t, s, tokAdmin, "192.0.2.1:1234"); rec.Code != http.StatusOK {
		t.Fatalf("calling admin locked out by empty-except revoke-all: %d", rec.Code)
	}
	if rec := doGet(t, s, tokOther, "192.0.2.1:1234"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("non-calling admin should be revoked, got %d", rec.Code)
	}
}

// TestAuthRevokeRejectsOversizedBody 守护认证管理端点的请求体上限：这些
// 端点此前直接 json.Decode(r.Body) 而不加 MaxBytesReader，一个超大 body
// 会无界读取。用小 MaxBodyBytes 放大到可观测。
func TestAuthRevokeRejectsOversizedBody(t *testing.T) {
	tokAdmin := "admin-oversize-123456"
	tokAlice := "alice-oversize-123456"
	users := []auth.User{
		{Name: "admin", Role: rbac.RoleAdmin, Token: tokAdmin},
		{Name: "alice", Role: rbac.RoleViewer, Token: tokAlice},
	}
	st, err := auth.NewStore(users, "")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(t, Options{Auth: auth.NewReloadable(st), MaxBodyBytes: 64})
	big := strings.Repeat("a", 256)

	code, body := doAs(t, s, tokAdmin, http.MethodPost, "/api/v1/auth/revoke",
		`{"user":"`+big+`"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("oversized revoke body = %d %s, want 400", code, body)
	}
	// revoke-all 的超大 body 同样被拒，且绝不能因为「读失败」而执行吊销全部。
	code, body = doAs(t, s, tokAdmin, http.MethodPost, "/api/v1/auth/revoke-all",
		`{"except":"`+big+`"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("oversized revoke-all body = %d %s, want 400", code, body)
	}
	if rec := doGet(t, s, tokAlice, "192.0.2.1:1234"); rec.Code != http.StatusOK {
		t.Fatalf("oversized revoke-all body revoked sessions: alice = %d", rec.Code)
	}
}

// TestSecurityHeaders 守护 API 安全响应头：成功响应与认证失败响应都必须带，
// 避免「只在成功路径设置」导致 401/404 成为绕过面。
func TestSecurityHeaders(t *testing.T) {
	token := "security-headers-token-1234"
	s, _ := newServer(t, Options{Token: token})

	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	}
	check := func(label string, h http.Header) {
		t.Helper()
		for k, v := range want {
			if got := h.Get(k); got != v {
				t.Errorf("%s: %s = %q, want %q", label, k, got, v)
			}
		}
	}

	// 200（带 token）
	rec := doGet(t, s, token, "192.0.2.1:1234")
	check("200", rec.Header())

	// 401（无 token）
	r := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	r.RemoteAddr = "192.0.2.9:1234"
	rec401 := httptest.NewRecorder()
	s.ServeHTTP(rec401, r)
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("unauth = %d, want 401", rec401.Code)
	}
	check("401", rec401.Header())

	// 404（未知路由，带 token 走认证后仍要带头）
	rec404 := httptest.NewRecorder()
	r404 := httptest.NewRequest(http.MethodGet, "/api/v1/no-such-endpoint", nil)
	r404.Header.Set("Authorization", "Bearer "+token)
	r404.RemoteAddr = "192.0.2.1:1234"
	s.ServeHTTP(rec404, r404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("unknown route = %d, want 404", rec404.Code)
	}
	check("404", rec404.Header())
}
