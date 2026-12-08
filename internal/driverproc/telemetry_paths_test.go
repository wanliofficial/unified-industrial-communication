package driverproc

// telemetry_paths_test.go 补齐 telemetry.go 几处确定性边界：counter 在缓冲满时的丢弃、
// 无标签 counter 的聚合键、slog 记录零时间的呈现、以及 warn 级别名。它们决定
// 「埋点不无界增长 / 聚合键正确 / 日志时间不伪造」——缓冲满不丢弃会吃光内存，
// 聚合键错会让不同标签的 counter 被错误合并。

import (
	"context"
	"log/slog"
	"testing"
)

// TestAddCounterDropsWhenBufferFull 覆盖 counter 在缓冲已满时的丢弃分支（71-74）：
// 与 observe 共用 maxBufferedMetrics 上限，满了之后新 counter 只计丢弃数、不追加，
// 防止子进程侧埋点无界增长吃光内存。
func TestAddCounterDropsWhenBufferFull(t *testing.T) {
	b := newLogBuf()
	// 先用 observe 填满缓冲（每个各占一条）。
	for i := 0; i < maxBufferedMetrics; i++ {
		b.addObserve("m", float64(i), nil)
	}
	// 再来一个新 key 的 counter：缓冲已满 → 丢弃，不追加。
	b.addCounter("late", map[string]string{"op": "read"}, 1)
	tel := b.drain()
	if len(tel.Metrics) != maxBufferedMetrics {
		t.Fatalf("metrics kept = %d, want %d (counter must not exceed cap)", len(tel.Metrics), maxBufferedMetrics)
	}
	if tel.MetricsDropped != 1 {
		t.Fatalf("MetricsDropped = %d, want 1 (over-cap counter counted as drop)", tel.MetricsDropped)
	}
}

// TestMetricKeyWithoutLabels 覆盖无标签时聚合键就是 name（123-125）：否则 key 会带上
// 空分隔符，与「同名无标签」的另一次调用对不上，counter 无法聚合。
func TestMetricKeyWithoutLabels(t *testing.T) {
	if got := metricKey("reqs", nil); got != "reqs" {
		t.Fatalf("metricKey with no labels = %q, want %q", got, "reqs")
	}
	if got := metricKey("reqs", map[string]string{}); got != "reqs" {
		t.Fatalf("metricKey with empty labels = %q, want %q", got, "reqs")
	}
	// 有标签时按排序拼接，键稳定、可聚合（与 map 迭代顺序无关）。
	if got := metricKey("reqs", map[string]string{"b": "2", "a": "1"}); got != "reqs\x1fa=1\x1fb=2" {
		t.Fatalf("metricKey with labels = %q", got)
	}
}

// TestHandleZeroTimeAndWarnLevel 覆盖 Handle 的零时间分支（167-169，记录 Time 为零值时
// 落 0 而不是负的 UnixNano 巨值）与 levelName 的 warn 分支（253-254）。
func TestHandleZeroTimeAndWarnLevel(t *testing.T) {
	b := newLogBuf()
	h := newBufHandler(b)

	// slog.Record 零值作业：Time 是 time.Time{}（IsZero==true）。
	var rec slog.Record
	rec.Level = slog.LevelWarn
	rec.Message = "slow link"
	if err := h.Handle(context.Background(), rec); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	tel := b.drain()
	if len(tel.Logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(tel.Logs))
	}
	if tel.Logs[0].Time != 0 {
		t.Fatalf("zero record time should map to 0, got %d", tel.Logs[0].Time)
	}
	if tel.Logs[0].Level != "warn" {
		t.Fatalf("LevelWarn should render as %q, got %q", "warn", tel.Logs[0].Level)
	}

	// levelName 的四个短名逐一对齐（与宿主侧 parseLevel 成对）。
	for lvl, want := range map[slog.Level]string{
		slog.LevelDebug: "debug",
		slog.LevelInfo:  "info",
		slog.LevelWarn:  "warn",
		slog.LevelError: "error",
	} {
		if got := levelName(lvl); got != want {
			t.Fatalf("levelName(%v) = %q, want %q", lvl, got, want)
		}
	}
}
