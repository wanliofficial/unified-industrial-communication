package alarm

// engine_panic_test.go 守护「一条坏样本/配错的窗口规则触发的 panic 不得带走整个网关」。
//
// evaluateLocked 的输入是设备采样（不可信字节解码而来）与用户配置的判据/窗口
// 表达式。任何未预见的 panic 若从 OnSample（采集协程）或 Sweep（引擎定时协程）
// 冒到进程顶层，会带走整个网关——一条坏样本就足以让网关停摆。这里用一个必 panic
// 的窗口解析器精确触发该路径，断言 panic 被关在这一条规则内、记了日志、其余规则
// 与后续采样照常求值。

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"uic/internal/calc"
	"uic/internal/model"
)

func TestEvaluatePanicIsContained(t *testing.T) {
	var logs bytes.Buffer
	src := newSource()
	src.set("dev", "temp", 100, model.QualityGood)

	// 窗口解析器：只要被调用就 panic，模拟求值里的越界/空指针。
	window := func(string, time.Duration) (calc.WindowStats, bool) {
		panic("boom: alarm window evaluate")
	}

	e, err := New(Options{
		Rules: []Rule{
			// 排在最前：它 panic 后，后面的规则必须仍被求值。
			{ID: "boom", Severity: SeverityCritical, Expr: "avg(dev:temp, 5m) > 80"},
			{ID: "also", Severity: SeverityWarning, Point: "dev:temp", High: ptr(5)},
		},
		Lookup: src.lookup,
		Window: window,
		Log:    slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})),
		Now:    newFakeClock().Now,
		Sweep:  time.Hour,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Sweep（引擎定时协程路径）：不得 panic 到调用方。
	e.Sweep()
	// boom 自身没更新（仍是初始 normal），但排在它后面的 also 必须照常报警。
	mustState(t, e, "also", StateActive)
	if st := stateOf(t, e, "boom"); st.State != StateNormal {
		t.Fatalf("boom state = %s, want normal (panic must not raise)", st.State)
	}

	// OnSample（采集协程路径）：同样不得 panic 到调用方，且后续采样仍生效。
	e.OnSample(model.Sample{
		DeviceID: "dev", PointID: "temp",
		Value: model.NumValue(model.TypeFloat64, 100), Quality: model.QualityGood,
	})

	// 证据必须留下：日志里要有 panic 与规则 ID、并带栈。
	got := logs.String()
	if !strings.Contains(got, "alarm_evaluate_panic") {
		t.Fatalf("panic was not logged: %q", got)
	}
	if !strings.Contains(got, "rule=boom") {
		t.Fatalf("panic log lacks the rule id: %q", got)
	}
	if !strings.Contains(got, "stack=") {
		t.Fatalf("panic log lacks the stack: %q", got)
	}
}
