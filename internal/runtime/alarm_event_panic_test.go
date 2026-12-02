package runtime

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uic/internal/alarm"
	"uic/internal/model"
	"uic/internal/obs"
	"uic/internal/outbox"
	"uic/internal/scheduler"
)

// alarmPanicSink 在第一条报警事件上 panic，之后正常计数。用来验证事件循环
// 的 panic 收敛而不依赖 MQTT 客户端。
type alarmPanicSink struct {
	calls atomic.Int64
}

func (s *alarmPanicSink) deliver(context.Context, []outbox.Record) (int, error) {
	return 0, nil
}
func (s *alarmPanicSink) onState(scheduler.StateEvent) {}
func (s *alarmPanicSink) onRemove(string)              {}
func (s *alarmPanicSink) onAlarmEvent(alarm.Event) {
	if s.calls.Add(1) == 1 {
		panic("boom: alarm sink")
	}
}
func (s *alarmPanicSink) seedAlarms([]alarm.Status) {}
func (s *alarmPanicSink) setMetrics(*obs.Metrics)   {}
func (s *alarmPanicSink) setActive(bool)            {}
func (s *alarmPanicSink) close() error              { return nil }

// alarmEventLoop 跑在裸协程里，事件来自报警引擎对设备采样（不可信字节解码
// 而来）的求值，输出是日志、指标与北向发布。sink 或指标刷新里任何一处 panic
// 都会从这个裸协程冒到进程顶层、带走整个网关；即使协程带着 panic 退出，后续
// 报警事件也不再外发（外部看到「报警永远停在旧值」）。这里让真实循环收到的
// 第一条事件在 sink 里必 panic，断言：panic 未冒到进程、计数与日志都在、
// 后续事件仍被处理。把接线改回裸调用或删掉计数/日志，本用例分别崩溃或断言失败。
func TestAlarmEventLoopContainsSinkPanic(t *testing.T) {
	high := 10.0
	var srcMu sync.Mutex
	src := map[string]model.Sample{}
	lookup := func(dev, pt string) (model.Sample, bool) {
		srcMu.Lock()
		defer srcMu.Unlock()
		s, ok := src[dev+"/"+pt]
		return s, ok
	}
	eng, err := alarm.New(alarm.Options{
		Rules:  []alarm.Rule{{ID: "hi", Point: "dev:pt", High: &high}},
		Lookup: lookup,
		Log:    quietLog(),
	})
	if err != nil {
		t.Fatalf("alarm engine: %v", err)
	}

	logs := &lockedBuffer{}
	m := obs.New()
	sink := &alarmPanicSink{}
	rt := &Runtime{
		alarms:   eng,
		mqttSink: sink,
		metrics:  m,
		log:      slog.New(slog.NewTextHandler(logs, nil)),
	}

	ctx, cancel := context.WithCancel(context.Background())
	rt.wg.Add(1)
	go rt.alarmEventLoop(ctx)
	t.Cleanup(func() {
		cancel()
		rt.wg.Wait()
	})

	feed := func(v float64) {
		s := model.Sample{
			DeviceID: "dev", PointID: "pt", Quality: model.QualityGood,
			CollectedAt: time.Now(),
			Value:       model.NumValue(model.TypeFloat64, v),
		}
		srcMu.Lock()
		src["dev/pt"] = s
		srcMu.Unlock()
		eng.OnSample(s)
	}

	// 事件循环可能还没订阅上引擎，第一次跃迁会丢；反复在高/低之间切换，
	// 直到 sink 真的收到一条（并 panic 被关住）。
	deadline := time.Now().Add(5 * time.Second)
	for i := 0; sink.calls.Load() < 1; i++ {
		if time.Now().After(deadline) {
			t.Fatal("alarm event loop never delivered an event")
		}
		if i%2 == 0 {
			feed(20)
		} else {
			feed(5)
		}
		time.Sleep(2 * time.Millisecond)
	}

	// panic 之后循环必须还活着：继续切换，直到第二条事件被处理。
	for i := 0; sink.calls.Load() < 2; i++ {
		if time.Now().After(deadline) {
			t.Fatalf("alarm event loop stopped after panic (calls=%d)", sink.calls.Load())
		}
		if i%2 == 0 {
			feed(20)
		} else {
			feed(5)
		}
		time.Sleep(2 * time.Millisecond)
	}

	if got := m.Value("uic_alarm_event_panics_total", obs.Labels{"op": "event", "type": "raised"}) +
		m.Value("uic_alarm_event_panics_total", obs.Labels{"op": "event", "type": "cleared"}); got != 1 {
		t.Fatalf("event panic counter = %v, want 1", got)
	}
	if !containsAll(logs.String(), "alarm_event_panic", "op=event", "boom: alarm sink") {
		t.Fatalf("panic log missing evidence:\n%s", logs.String())
	}
}
