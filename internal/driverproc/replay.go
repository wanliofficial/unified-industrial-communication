package driverproc

// replay.go 是宿主侧的遥测落地：把子进程随应答回传的日志与埋点重放到主进程的
// slog.Logger 与 driver.Metrics 上。这样「进程外驱动」与「进程内驱动」在运维视图里
// 没有区别——同一份日志流、同一份指标、同一套告警。
//
// 三条纪律：
//   - 时间保真：用 guest 记录的原始时刻重建 slog.Record，而不是宿主收到时刻。
//     否则「驱动在 12:00:03 重连失败」会显示成「12:00:09」，排障时线序全乱。
//   - 级别过滤：重放前先问宿主 logger 的 Enabled。宿主配 warn 时，子进程的 debug
//     噪音不该因为「已经跨了进程」而绕过滤进来。
//   - 丢弃可见：guest 缓冲满时丢的是它自己的记录，宿主必须把丢弃计数打成告警，
//     而不是让「驱动日志变少了」变成一个查不出原因的谜。

import (
	"context"
	"log/slog"
	"time"

	"uic/internal/driver"
)

// setMetrics 设置子进程埋点的落地目标（Runtime 在 Open 时注入的真实指标注册表）。
//
// 由 Adapter.Open 调用：driver.OpenConfig.Metrics 是随设备装配传入的，宿主据此
// 把「子进程里的埋点」写回同一注册表。为零（尚未有设备 Open 过）时，埋点丢弃
// ——日志仍然落地，因为日志不依赖注入。
func (h *Host) setMetrics(m driver.Metrics) {
	h.mu.Lock()
	h.metrics = m
	h.mu.Unlock()
}

// replayTelemetry 重放一个批次。
func (h *Host) replayTelemetry(t Telemetry) {
	if len(t.Logs) > 0 {
		h.replayLogs(t.Logs)
	}
	if len(t.Metrics) > 0 {
		h.mu.Lock()
		m := h.metrics
		h.mu.Unlock()
		if m != nil {
			for _, x := range t.Metrics {
				switch x.Kind {
				case "counter":
					// Counter 返回的是累加闭包：这里一次把本批次累计增量加回去，
					// 与在子进程里逐次累加等价（指标是累加的，中间态无意义）。
					m.Counter(x.Name, x.Labels)(x.Value)
				case "observe":
					m.Observe(x.Name, x.Value, x.Labels)
				}
			}
		}
	}
	if t.LogsDropped > 0 || t.MetricsDropped > 0 {
		h.log.Warn("driverproc_telemetry_dropped",
			"proto", h.protoID,
			"logs", int64(t.LogsDropped), "metrics", int64(t.MetricsDropped),
			"detail", "子进程侧的日志/埋点缓冲已满：这些记录未回传，不是「驱动没输出」")
	}
}

// replayLogs 把 guest 日志重放进宿主日志流。
func (h *Host) replayLogs(recs []WireLogRecord) {
	ctx := context.Background()
	for _, r := range recs {
		lvl := parseLevel(r.Level)
		// 先问 Enabled：宿主级别过滤必须对子进程日志同样生效。
		if !h.log.Enabled(ctx, lvl) {
			continue
		}
		ts := time.Unix(0, r.Time)
		if r.Time == 0 {
			ts = time.Now()
		}
		rec := slog.NewRecord(ts, lvl, r.Msg, 0)
		for _, a := range r.Attrs {
			rec.AddAttrs(slog.String(a.Key, a.Val))
		}
		_ = h.log.Handler().Handle(ctx, rec)
	}
}

// parseLevel 是 levelName 的逆运算；未知级别按 info 处理（宁可多显示一条，也不
// 因为一个陌生的级别名把整条日志吞掉）。
func parseLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
