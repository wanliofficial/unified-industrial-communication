package driverproc

// telemetry.go 是子进程侧的可观测性实现：给第三方驱动提供**非 nil** 的
// driver.OpenConfig.Log 与 Metrics，把它们的输出缓存在有界缓冲里，随每次 RPC
// 应答搭车回传宿主（见 wire.Telemetry）。
//
// 为什么必须有这一层：driver.OpenConfig.Log 的契约是「可用」，内置驱动里有直接
// `cfg.Log.Warn(...)`（不判空）的写法，iec104/iec101/knx/secs/iec61850/dnp3/
// mtconnect 都持有它。进程外驱动若拿到 nil，第一次打日志就是子进程 panic——
// 表现为「这台设备的驱动莫名其妙反复崩」，排查成本极高。Metrics 同理：驱动按
// 契约可以不判空就用（`cfg.Metrics.Observe(...)`），nil 会在 Open 里直接炸。
//
// 有界是硬要求：日志/埋点的速率由第三方驱动决定，不能让它把子进程内存吃光，也
// 不能让一次 RPC 应答塞进无上界的数据。缓冲满了丢新记录 + 计数，宿主收到后告警。

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"uic/internal/driver"
)

const (
	// maxBufferedLogs 是缓冲的日志条数上限。256 条 ≈ 一轮采集里一两台设备的
	// 排障输出；再多就说明驱动在刷屏，丢新并计数比无限增长更安全。
	maxBufferedLogs = 256
	// maxBufferedMetrics 是缓冲的埋点条数上限（counter 共享一条，observe 各一条）。
	maxBufferedMetrics = 256
)

// logBuf 是一个有界的日志/埋点缓冲。并发安全（驱动可能有多条连接同时打日志）。
type logBuf struct {
	mu      sync.Mutex
	logs    []WireLogRecord
	metrics []WireMetric
	// counters 按 name+labels 聚合。键是 name 与排序后的 labels 拼接，避免每次
	// drain 都生成一堆同名同标签的单点增量（那会让宿主侧指标曲线变成锯齿）。
	// 值是 metrics 切片的下标，累加直接写回切片元素。
	counters     map[string]int
	logDrops     uint64
	metricsDrops uint64
}

func newLogBuf() *logBuf {
	return &logBuf{counters: map[string]int{}}
}

// addLog 追加一条日志；满了就丢弃并计数（保留先到的上下文，丢最新的噪音）。
func (b *logBuf) addLog(r WireLogRecord) {
	b.mu.Lock()
	if len(b.logs) >= maxBufferedLogs {
		b.logDrops++
	} else {
		b.logs = append(b.logs, r)
	}
	b.mu.Unlock()
}

// addCounter 累加一个计数器增量。
func (b *logBuf) addCounter(name string, labels map[string]string, delta float64) {
	key := metricKey(name, labels)
	b.mu.Lock()
	defer b.mu.Unlock()
	if i, ok := b.counters[key]; ok {
		b.metrics[i].Value += delta
		return
	}
	if len(b.metrics) >= maxBufferedMetrics {
		b.metricsDrops++
		return
	}
	b.counters[key] = len(b.metrics)
	b.metrics = append(b.metrics, WireMetric{
		Kind: "counter", Name: name, Labels: cloneLabels(labels), Value: delta,
	})
}

// addObserve 追加一次观测值（直方图/分位数需要样本本身）。
func (b *logBuf) addObserve(name string, v float64, labels map[string]string) {
	b.mu.Lock()
	if len(b.metrics) >= maxBufferedMetrics {
		b.metricsDrops++
	} else {
		b.metrics = append(b.metrics, WireMetric{
			Kind: "observe", Name: name, Labels: cloneLabels(labels), Value: v,
		})
	}
	b.mu.Unlock()
}

// drain 取走当前批次并清空缓冲。丢弃计数随批次一起返回（宿主据此告警）。
func (b *logBuf) drain() Telemetry {
	b.mu.Lock()
	t := Telemetry{
		Logs:           b.logs,
		Metrics:        b.metrics,
		LogsDropped:    b.logDrops,
		MetricsDropped: b.metricsDrops,
	}
	b.logs, b.metrics = nil, nil
	b.counters = map[string]int{}
	b.logDrops, b.metricsDrops = 0, 0
	b.mu.Unlock()
	return t
}

func cloneLabels(l map[string]string) map[string]string {
	if len(l) == 0 {
		return nil
	}
	out := make(map[string]string, len(l))
	for k, v := range l {
		out[k] = v
	}
	return out
}

// metricKey 用「name + 排序后的 label」作聚合键。
func metricKey(name string, labels map[string]string) string {
	if len(labels) == 0 {
		return name
	}
	var sb strings.Builder
	sb.WriteString(name)
	// 不排序也能做键（同一 map 的迭代顺序不稳定 → 键不稳定），所以排序是必须的。
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		sb.WriteString("\x1f")
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(labels[k])
	}
	return sb.String()
}

// sortStrings 是插入排序：标签数量极少（个位数），避免为一个键引入 sort 包外的
// 依赖面（其实标准库 sort 也在，但这里点开可见的行为更省心）。
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// bufHandler 是 slog.Handler 的有界缓冲实现。派生（With/WithAttrs）共享同一个
// logBuf，因此 `logger.With("device", id)` 出来的记录仍进同一条流。
type bufHandler struct {
	buf    *logBuf
	attrs  []WireAttr
	groups []string
}

func newBufHandler(buf *logBuf) *bufHandler { return &bufHandler{buf: buf} }

func (h *bufHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *bufHandler) Handle(_ context.Context, rec slog.Record) error {
	t := rec.Time.UnixNano()
	if rec.Time.IsZero() {
		t = 0
	}
	out := WireLogRecord{Time: t, Level: levelName(rec.Level), Msg: rec.Message}
	for _, a := range h.attrs {
		out.Attrs = append(out.Attrs, h.prefixed(a))
	}
	rec.Attrs(func(a slog.Attr) bool {
		out.Attrs = appendWireAttr(out.Attrs, h.prefixed(wireAttr(a)))
		return true
	})
	h.buf.addLog(out)
	return nil
}

func (h *bufHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]WireAttr, 0, len(h.attrs)+len(attrs))
	next = append(next, h.attrs...)
	for _, a := range attrs {
		next = append(next, wireAttr(a))
	}
	return &bufHandler{buf: h.buf, attrs: next, groups: h.groups}
}

func (h *bufHandler) WithGroup(name string) slog.Handler {
	return &bufHandler{
		buf:    h.buf,
		attrs:  h.attrs,
		groups: append(append([]string(nil), h.groups...), name),
	}
}

// prefixed 给键加上 group 前缀（`grp.key`），扁平化跨进程。
func (h *bufHandler) prefixed(a WireAttr) WireAttr {
	if len(h.groups) == 0 {
		return a
	}
	return WireAttr{Key: strings.Join(h.groups, ".") + "." + a.Key, Val: a.Val}
}

// appendWireAttr 丢掉空键（slog 的空 Attr 是「什么都不是」），其余原样追加。
func appendWireAttr(dst []WireAttr, a WireAttr) []WireAttr {
	if a.Key == "" {
		return dst
	}
	return append(dst, a)
}

// wireAttr 把 slog.Attr 展平成键值串。Group 值递归展开成 `parent.child`。
func wireAttr(a slog.Attr) WireAttr {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		var sb strings.Builder
		for i, ga := range v.Group() {
			if i > 0 {
				sb.WriteString(" ")
			}
			sb.WriteString(ga.Key)
			sb.WriteString("=")
			sb.WriteString(valueString(ga.Value))
		}
		return WireAttr{Key: a.Key, Val: sb.String()}
	}
	return WireAttr{Key: a.Key, Val: valueString(v)}
}

func valueString(v slog.Value) string {
	v = v.Resolve()
	if v.Kind() == slog.KindString {
		return v.String()
	}
	if v.Kind() == slog.KindAny {
		return fmt.Sprint(v.Any())
	}
	// 其余（bool/int/float/duration/time）用 slog 自己的呈现，避免与宿主侧
	// 日志格式不一致。
	return v.String()
}

// levelName 是 slog.Level 的短名，必须与 host 侧 parseLevel 成对（改一处即改两处）。
func levelName(l slog.Level) string {
	switch {
	case l < slog.LevelInfo:
		return "debug"
	case l < slog.LevelWarn:
		return "info"
	case l < slog.LevelError:
		return "warn"
	default:
		return "error"
	}
}

// bufMetrics 是 driver.Metrics 的缓冲实现：Counter 返回的闭包在 guest 内累加，
// Observe 逐条入缓冲。两者都在 drain 时随 RPC 应答回传。
type bufMetrics struct{ buf *logBuf }

func (m bufMetrics) Counter(name string, labels map[string]string) func(float64) {
	return func(delta float64) { m.buf.addCounter(name, labels, delta) }
}

func (m bufMetrics) Observe(name string, v float64, labels map[string]string) {
	m.buf.addObserve(name, v, labels)
}

// 编译期断言：这一层必须实现 driver 的接口，否则等于没接。
var _ driver.Metrics = bufMetrics{}

// driverLogger 构造交给第三方驱动的日志器：基础属性（device/channel/来源）在
// 派生时固定，驱动再 With 就会叠加而不是覆盖。
func (s *Service) driverLogger(args OpenArgs) *slog.Logger {
	return slog.New(newBufHandler(s.tel).WithAttrs([]slog.Attr{
		slog.String("device", args.Device.ID),
		slog.String("channel", args.Channel.ID),
		slog.String("protocol", args.Channel.Protocol),
		slog.String("origin", "driverproc"),
	}))
}
