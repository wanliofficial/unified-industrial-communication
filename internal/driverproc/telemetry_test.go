package driverproc

// telemetry_test.go 守护子进程侧的可观测性缓冲与宿主侧重放：
//
//  1. 第三方驱动拿到的 Log/Metrics 永不为 nil（内置驱动有多处不判空直接用）；
//  2. 日志/埋点有界，满了丢弃并计数，绝不无限增长；
//  3. 重放保留 guest 的原始时刻（等保 1.3 d 时间准确性），且尊重宿主的级别过滤
//     ——子进程日志不能因为「跨了进程」绕过日志级别；
//  4. 丢弃计数必须变成宿主侧告警，而不是让「驱动日志变少」成为谜。

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
)

func modelChannel(id, proto string) model.Channel {
	return model.Channel{ID: id, Protocol: proto}
}

func modelDevice(id string) model.Device { return model.Device{ID: id} }

// capLog 是测试用 slog 落地：记录级别、时刻、消息与合并后的属性。
type capLog struct {
	mu   sync.Mutex
	min  slog.Level
	recs []capRec
}

type capRec struct {
	Time  time.Time
	Level slog.Level
	Msg   string
	Attrs map[string]string
}

func newCapLog(min slog.Level) *capLog { return &capLog{min: min} }

func (c *capLog) logger() *slog.Logger { return slog.New(capHandler{log: c}) }

func (c *capLog) records() []capRec {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capRec(nil), c.recs...)
}

// capHandler 模拟真实 handler 的两段式语义：Enabled 决定「要不要记」，Handle
// 拿到的一定是已通过 Enabled 的记录（因此 Handle 内部不再过滤）。
type capHandler struct {
	log    *capLog
	attrs  []slog.Attr
	groups []string
}

func (h capHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.log.min }

func (h capHandler) Handle(_ context.Context, r slog.Record) error {
	m := map[string]string{}
	prefix := func(a slog.Attr) string {
		if len(h.groups) == 0 {
			return a.Key
		}
		return strings.Join(h.groups, ".") + "." + a.Key
	}
	for _, a := range h.attrs {
		m[prefix(a)] = a.Value.Resolve().String()
	}
	r.Attrs(func(a slog.Attr) bool {
		m[prefix(a)] = a.Value.Resolve().String()
		return true
	})
	h.log.mu.Lock()
	h.log.recs = append(h.log.recs, capRec{Time: r.Time, Level: r.Level, Msg: r.Message, Attrs: m})
	h.log.mu.Unlock()
	return nil
}

func (h capHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return capHandler{
		log:    h.log,
		attrs:  append(append([]slog.Attr(nil), h.attrs...), as...),
		groups: h.groups,
	}
}

func (h capHandler) WithGroup(name string) slog.Handler {
	return capHandler{
		log:    h.log,
		attrs:  h.attrs,
		groups: append(append([]string(nil), h.groups...), name),
	}
}

// capMetrics 是测试用 driver.Metrics：记录每次计数增量与观测值。
type capMetrics struct {
	mu       sync.Mutex
	counters map[string]float64
	observed map[string][]float64
}

func newCapMetrics() *capMetrics {
	return &capMetrics{counters: map[string]float64{}, observed: map[string][]float64{}}
}

func (m *capMetrics) Counter(name string, _ map[string]string) func(float64) {
	return func(d float64) {
		m.mu.Lock()
		m.counters[name] += d
		m.mu.Unlock()
	}
}

func (m *capMetrics) Observe(name string, v float64, _ map[string]string) {
	m.mu.Lock()
	m.observed[name] = append(m.observed[name], v)
	m.mu.Unlock()
}

func (m *capMetrics) counter(name string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counters[name]
}

func (m *capMetrics) observes(name string) []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]float64(nil), m.observed[name]...)
}

var _ driver.Metrics = (*capMetrics)(nil)

// TestDriverLoggerNeverNil 是这层存在的原因：驱动侧直接 cfg.Log.Warn 不得 panic。
func TestDriverLoggerNeverNil(t *testing.T) {
	s := NewService(nil, nil)
	lg := s.driverLogger(OpenArgs{Channel: modelChannel("ch1", "logguest"), Device: modelDevice("dev1")})
	if lg == nil {
		t.Fatal("driver logger must never be nil: built-in drivers dereference it without a nil check")
	}
	lg.Info("hello", "k", "v")
	tel := s.tel.drain()
	if len(tel.Logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(tel.Logs))
	}
	got := map[string]string{}
	for _, a := range tel.Logs[0].Attrs {
		got[a.Key] = a.Val
	}
	if got["device"] != "dev1" || got["channel"] != "ch1" || got["origin"] != "driverproc" {
		t.Fatalf("attrs = %v, want device/channel/origin", got)
	}
	if tel.Logs[0].Level != "info" || tel.Logs[0].Msg != "hello" || got["k"] != "v" {
		t.Fatalf("record = %+v", tel.Logs[0])
	}
}

// TestLogBufBoundedAndDropsCounted 钉住「有界」：写爆后丢弃并计数，drain 后复位。
func TestLogBufBoundedAndDropsCounted(t *testing.T) {
	b := newLogBuf()
	for i := 0; i < maxBufferedLogs+10; i++ {
		b.addLog(WireLogRecord{Level: "info", Msg: "x"})
	}
	tel := b.drain()
	if len(tel.Logs) != maxBufferedLogs {
		t.Fatalf("logs kept = %d, want %d", len(tel.Logs), maxBufferedLogs)
	}
	if tel.LogsDropped != 10 {
		t.Fatalf("LogsDropped = %d, want 10", tel.LogsDropped)
	}
	// drain 之后计数器必须复位，否则下一批会重复告警。
	tel2 := b.drain()
	if len(tel2.Logs) != 0 || tel2.LogsDropped != 0 {
		t.Fatalf("drain must reset: %+v", tel2)
	}

	for i := 0; i < maxBufferedMetrics+3; i++ {
		b.addObserve("m", float64(i), nil)
	}
	tel3 := b.drain()
	if len(tel3.Metrics) != maxBufferedMetrics || tel3.MetricsDropped != 3 {
		t.Fatalf("metrics kept=%d dropped=%d, want %d/3",
			len(tel3.Metrics), tel3.MetricsDropped, maxBufferedMetrics)
	}
}

// TestBufMetricsCounterAggregatesAndObservesSample 钉住 counter 聚合 vs observe 逐条。
func TestBufMetricsCounterAggregatesAndObservesSample(t *testing.T) {
	b := newLogBuf()
	m := bufMetrics{buf: b}
	c := m.Counter("reqs", map[string]string{"op": "read", "device": "d1"})
	c(1)
	c(2)
	m.Observe("latency", 0.5, map[string]string{"op": "read"})
	m.Observe("latency", 0.7, map[string]string{"op": "read"})

	tel := b.drain()
	if len(tel.Metrics) != 3 { // 1 个 counter + 2 个 observe
		t.Fatalf("metrics = %+v, want 1 counter + 2 observes", tel.Metrics)
	}
	var counter *WireMetric
	var latencies []float64
	for i := range tel.Metrics {
		x := tel.Metrics[i]
		switch x.Kind {
		case "counter":
			counter = &tel.Metrics[i]
		case "observe":
			latencies = append(latencies, x.Value)
		}
	}
	if counter == nil || counter.Value != 3 {
		t.Fatalf("counter = %+v, want aggregated 3", counter)
	}
	if counter.Labels["op"] != "read" || counter.Labels["device"] != "d1" {
		t.Fatalf("labels = %v", counter.Labels)
	}
	if len(latencies) != 2 || latencies[0] != 0.5 || latencies[1] != 0.7 {
		t.Fatalf("latencies = %v, want [0.5 0.7]", latencies)
	}
}

// TestBufHandlerGroupsAndLevels 钉住 group 扁平化与级别名。
func TestBufHandlerGroupsAndLevels(t *testing.T) {
	b := newLogBuf()
	lg := slog.New(newBufHandler(b)).WithGroup("net").With("peer", "10.0.0.1")
	lg.Debug("connect")
	lg.Error("boom", "err", "refused")

	tel := b.drain()
	if len(tel.Logs) != 2 {
		t.Fatalf("logs = %d", len(tel.Logs))
	}
	if tel.Logs[0].Level != "debug" || tel.Logs[1].Level != "error" {
		t.Fatalf("levels = %q/%q", tel.Logs[0].Level, tel.Logs[1].Level)
	}
	got := map[string]string{}
	for _, a := range tel.Logs[1].Attrs {
		got[a.Key] = a.Val
	}
	// WithGroup 在 With 之前：`peer` 也属于该 group（slog 的语义）。
	if got["net.peer"] != "10.0.0.1" {
		t.Fatalf("attr keys = %v, want net.peer", got)
	}
	if got["net.err"] != "refused" {
		t.Fatalf("attr keys = %v, want net.err", got)
	}
	if tel.Logs[1].Time == 0 {
		t.Fatal("record time must be captured (UnixNano != 0)")
	}
}

// TestWireAttrFlattensGroupAndDropsEmpty 覆盖跨进程日志属性的三处易错分支：
// group 值要展平成 `k=v k2=v2`（驱动常用 slog.Group 打结构化字段）、Any 值用
// fmt 呈现、空键属性直接丢弃（slog 的零值 Attr 不是「一条空属性」而是「什么都不是」）。
func TestWireAttrFlattensGroupAndDropsEmpty(t *testing.T) {
	got := wireAttr(slog.Group("g", "a", 1, "b", "x"))
	if got.Key != "g" || got.Val != "a=1 b=x" {
		t.Fatalf("group flatten = %+v, want {g a=1 b=x}", got)
	}
	if v := valueString(slog.Any("k", []int{1, 2}).Value); v != "[1 2]" {
		t.Fatalf("any value = %q, want %q", v, "[1 2]")
	}
	if out := appendWireAttr(nil, WireAttr{}); len(out) != 0 {
		t.Fatalf("empty attr should be dropped, got %v", out)
	}
	if out := appendWireAttr(nil, WireAttr{Key: "k", Val: "v"}); len(out) != 1 || out[0].Val != "v" {
		t.Fatalf("non-empty attr should be appended, got %v", out)
	}
}

// TestReplayPreservesTimeAndFiltersLevel 钉住宿主侧两条纪律：原始时刻 + 级别过滤。
func TestReplayPreservesTimeAndFiltersLevel(t *testing.T) {
	cap := newCapLog(slog.LevelWarn)
	h := NewHost(Options{Log: cap.logger()}, "logguest")
	h.setMetrics(newCapMetrics())

	orig := time.Date(2026, 3, 4, 5, 6, 7, 123456789, time.UTC)
	h.replayTelemetry(Telemetry{Logs: []WireLogRecord{
		{Time: orig.UnixNano(), Level: "debug", Msg: "should-be-filtered"},
		{Time: orig.UnixNano(), Level: "warn", Msg: "kept", Attrs: []WireAttr{{Key: "device", Val: "d1"}}},
	}})

	recs := cap.records()
	if len(recs) != 1 {
		t.Fatalf("records = %+v, want only the warn (debug must be filtered by host level)", recs)
	}
	if recs[0].Msg != "kept" || recs[0].Level != slog.LevelWarn {
		t.Fatalf("record = %+v", recs[0])
	}
	if !recs[0].Time.Equal(orig) {
		t.Fatalf("time = %v, want guest original %v（重放不得改写时刻）", recs[0].Time, orig)
	}
	if recs[0].Attrs["device"] != "d1" {
		t.Fatalf("attrs = %v", recs[0].Attrs)
	}
}

// TestReplayMetricsAndDroppedWarn 钉住埋点落地与「丢弃必须告警」。
func TestReplayMetricsAndDroppedWarn(t *testing.T) {
	m := newCapMetrics()
	cap := newCapLog(slog.LevelDebug)
	h := NewHost(Options{Log: cap.logger()}, "logguest")
	h.setMetrics(m)
	h.replayTelemetry(Telemetry{
		Metrics: []WireMetric{
			{Kind: "counter", Name: "opens", Labels: map[string]string{"device": "d1"}, Value: 4},
			{Kind: "observe", Name: "lat", Value: 0.25},
		},
		LogsDropped: 2, MetricsDropped: 1,
	})
	if got := m.counter("opens"); got != 4 {
		t.Fatalf("counter = %v, want 4", got)
	}
	if obs := m.observes("lat"); len(obs) != 1 || obs[0] != 0.25 {
		t.Fatalf("observes = %v", obs)
	}
	recs := cap.records()
	if len(recs) != 1 || recs[0].Msg != "driverproc_telemetry_dropped" {
		t.Fatalf("records = %+v, want a drop warning", recs)
	}
	if recs[0].Attrs["logs"] != "2" || recs[0].Attrs["metrics"] != "1" {
		t.Fatalf("drop warning attrs = %v", recs[0].Attrs)
	}
}

// TestReplayWithoutMetricsSinkKeepsLogs 钉住「埋点无落地目标时日志仍落地」：
// 日志不依赖注入，埋点依赖（Adatper.Open 才注入）。
func TestReplayWithoutMetricsSinkKeepsLogs(t *testing.T) {
	cap := newCapLog(slog.LevelDebug)
	h := NewHost(Options{Log: cap.logger()}, "logguest")
	h.replayTelemetry(Telemetry{
		Logs:    []WireLogRecord{{Level: "info", Msg: "still-here"}},
		Metrics: []WireMetric{{Kind: "counter", Name: "x", Value: 1}},
	})
	recs := cap.records()
	if len(recs) != 1 || recs[0].Msg != "still-here" {
		t.Fatalf("records = %+v, want the log line to survive", recs)
	}
}
