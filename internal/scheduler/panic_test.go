package scheduler

// panic_test.go 守护「驱动 panic 不得带走整个进程」。
//
// 驱动解析的是来自网络的不可信字节，畸形帧完全可能在驱动里 panic。采集跑在
// 每设备一个的独立协程里，若没有 recover，一个坏设备就能把采集协程的 panic
// 冒到进程顶层，**同时带走所有设备与北向 API**——这是边缘网关最不该有的失效
// 模式。这里既做端到端（真跑调度 goroutine），也直接钉住三个包装点
// （Collect/Probe/Close）。

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/obs"
)

// panicTarget 可以按调用点注入 panic。
type panicTarget struct {
	collects atomic.Int64
	probes   atomic.Int64
	closes   atomic.Int64

	panicCollect bool
	panicProbe   bool
	panicClose   bool
}

func (p *panicTarget) Collect(context.Context, *Lease) error {
	p.collects.Add(1)
	if p.panicCollect {
		panic("boom: malformed frame sliced past buffer")
	}
	return nil
}

func (p *panicTarget) Probe(context.Context, *Lease) error {
	p.probes.Add(1)
	if p.panicProbe {
		panic("boom: nil decoder in probe")
	}
	return nil
}

func (p *panicTarget) Close() error {
	p.closes.Add(1)
	if p.panicClose {
		panic("boom: double close of socket")
	}
	return nil
}

// recMet 记录计数器自增，供断言 uic_driver_panics_total 确实加过。
type recMet struct {
	mu  sync.Mutex
	inc map[string]float64
}

func newRecMet() *recMet { return &recMet{inc: map[string]float64{}} }

func (m *recMet) Inc(name string, _ obs.Labels) {
	m.mu.Lock()
	m.inc[name]++
	m.mu.Unlock()
}
func (m *recMet) Set(string, float64, obs.Labels)     {}
func (m *recMet) Observe(string, float64, obs.Labels) {}

func (m *recMet) count(name string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inc[name]
}

// syncBuffer 让「采集协程写日志、测试读日志」在 -race 下安全。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestCollectPanicIsContained 端到端：真跑调度 goroutine，让 Collect 一直 panic。
// 断言进程没崩（测试能继续）、panic 被计入指标与日志、设备退化为非 collecting。
func TestCollectPanicIsContained(t *testing.T) {
	tgt := &panicTarget{panicCollect: true}
	met := newRecMet()
	logs := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	ctx, cancel := context.WithCancel(context.Background())
	s := New(Options{Tick: 2 * time.Millisecond, BreakerThreshold: 100}, log, met)
	s.Start(ctx)
	t.Cleanup(func() { cancel(); s.Close(2 * time.Second) })

	if err := s.Add(dev("d1", 5*time.Millisecond, true), chan1(4), tgt); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first collect", func() bool { return tgt.collects.Load() >= 3 })

	if got := met.count("uic_driver_panics_total"); got < 1 {
		t.Fatalf("uic_driver_panics_total = %v, want >= 1 (panic not counted)", got)
	}
	if !bytes.Contains([]byte(logs.String()), []byte("driver_panic")) {
		t.Fatalf("panic was not logged with driver_panic; logs:\n%s", logs.String())
	}
	// 设备不应停在 collecting（每次采集都崩）。
	st, _ := s.StatusOf("d1")
	if st.RuntimeState == StateCollecting {
		t.Fatalf("device state = %q after repeated collect panics, want degraded/faulted", st.RuntimeState)
	}
}

// TestSafeCycleCallRecoversPanic 直接钉住 Collect/Probe 的 panic 收敛：返回
// ErrInternal（计入熔断），而不是让 panic 逃逸。
func TestSafeCycleCallRecoversPanic(t *testing.T) {
	s := New(Options{}, nil, newRecMet())
	ctx := context.Background()

	collectTgt := &panicTarget{panicCollect: true}
	d := &device{id: "d1", ch: chan1(1), target: collectTgt, slot: make(chan struct{}, 1)}
	err := s.safeCycleCall(ctx, d, &Lease{Device: "d1"}, false)
	if err == nil {
		t.Fatal("collect panic must surface as an error, not nil")
	}
	if got := driver.KindOf(err); got != driver.ErrInternal {
		t.Fatalf("panic error kind = %q, want internal", got)
	}
	if !driver.CountsTowardBreaker(err) {
		t.Fatal("a panic must count toward the breaker so the device backs off")
	}

	probeTgt := &panicTarget{panicProbe: true}
	d2 := &device{id: "d2", ch: chan1(1), target: probeTgt, slot: make(chan struct{}, 1)}
	err = s.safeCycleCall(ctx, d2, &Lease{Device: "d2"}, true)
	if err == nil || driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("probe panic = %v (kind %q), want internal error", err, driver.KindOf(err))
	}
}

// TestSafeCloseRecoversPanic 直接钉住 Close 的 panic 收敛：不逃逸、计入指标。
func TestSafeCloseRecoversPanic(t *testing.T) {
	met := newRecMet()
	s := New(Options{}, nil, met)
	tgt := &panicTarget{panicClose: true}
	d := &device{id: "d1", ch: chan1(1), target: tgt, slot: make(chan struct{}, 1)}

	// 不应 panic 到测试框架。
	s.safeClose(d)
	if tgt.closes.Load() != 1 {
		t.Fatalf("Close called %d times, want 1", tgt.closes.Load())
	}
	if met.count("uic_driver_panics_total") < 1 {
		t.Fatal("close panic not counted in uic_driver_panics_total")
	}
}

// 确保 stub 类型满足接口（编译期断言，防止签名漂移）。
var _ Target = (*panicTarget)(nil)
var _ Metrics = (*recMet)(nil)

// TestRemoveClosePanicIsContained 钉住 Remove 的接线：移除设备时 Close 跑在
// 独立协程里，必须经 safeClose；否则 Close panic 会直接崩进程。
func TestRemoveClosePanicIsContained(t *testing.T) {
	met := newRecMet()
	s := New(Options{}, nil, met)
	tgt := &panicTarget{panicClose: true}
	if err := s.Add(dev("d1", time.Second, true), chan1(1), tgt); err != nil {
		t.Fatal(err)
	}
	if !s.Remove("d1") {
		t.Fatal("Remove returned false for an existing device")
	}
	waitFor(t, "close called", func() bool { return tgt.closes.Load() >= 1 })
	waitFor(t, "close panic counted", func() bool { return met.count("uic_driver_panics_total") >= 1 })
}

// TestSchedulerClosePanicIsContained 钉住 Close() 的接线：关闭调度器时逐台
// 关闭设备，Close panic 必须被 safeClose 收敛。
func TestSchedulerClosePanicIsContained(t *testing.T) {
	met := newRecMet()
	ctx, cancel := context.WithCancel(context.Background())
	s := New(Options{Tick: 2 * time.Millisecond}, nil, met)
	s.Start(ctx)
	tgt := &panicTarget{panicClose: true}
	if err := s.Add(dev("d1", time.Hour, true), chan1(1), tgt); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := s.Close(2 * time.Second); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if tgt.closes.Load() < 1 {
		t.Fatalf("target.Close not called during scheduler Close")
	}
	if met.count("uic_driver_panics_total") < 1 {
		t.Fatal("close panic via scheduler Close not counted")
	}
}

// TestSubmitWritePanicIsContained 钉住写路径的 panic 收敛。写不只来自 HTTP：
// 从站主站（Modbus slave、OPC UA server）也经 SubmitWrite 触发下游写，且在各自
// 的 server 协程里、没有 HTTP 的 recover——驱动在写里 panic 必须在这里被拦下。
func TestSubmitWritePanicIsContained(t *testing.T) {
	met := newRecMet()
	ctx, cancel := context.WithCancel(context.Background())
	s := New(Options{Tick: 2 * time.Millisecond}, nil, met)
	s.Start(ctx)
	t.Cleanup(func() { cancel(); s.Close(2 * time.Second) })

	tgt := &panicTarget{}
	if err := s.Add(dev("d1", time.Hour, true), chan1(1), tgt); err != nil {
		t.Fatal(err)
	}
	err := s.SubmitWrite(context.Background(), "d1", func(context.Context) error {
		panic("boom: write parsing overflowed a register")
	})
	if err == nil {
		t.Fatal("write panic must surface as an error, not nil")
	}
	if got := driver.KindOf(err); got != driver.ErrInternal {
		t.Fatalf("write panic kind = %q, want internal", got)
	}
	if met.count("uic_driver_panics_total") < 1 {
		t.Fatal("write panic not counted in uic_driver_panics_total")
	}
	// 写 panic 后 slot/gate 必须已释放：设备仍能被正常写入。
	if err := s.SubmitWrite(context.Background(), "d1", func(context.Context) error { return nil }); err != nil {
		t.Fatalf("subsequent write failed (slot/gate leaked): %v", err)
	}
}
