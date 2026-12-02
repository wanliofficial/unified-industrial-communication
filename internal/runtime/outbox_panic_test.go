package runtime

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"uic/internal/obs"
	"uic/internal/outbox"
)

// dispatchLoop 为每个 sink 跑一个后台协程，投递闭包做真实 I/O。若投递 panic 冒到
// 进程顶层会带走整个网关；若只在协程里死掉而未处理，该 sink 的记录会「只入队不
// 送出」——比崩溃更难发现。deliverSafe 把 panic 收敛成错误交回 drain：不推进确认
// 位点、记日志与计数。
//
// 这里走真实的 outbox.Store：入队一条，用一个必 panic 的 deliver 跑一次 drain，
// 断言不冒到调用方、计数 +1、记录仍待投递（未被错误地确认）；正对照用正常
// deliver 跑一次，断言记录被消费。若把 drain 里的调用改回裸 deliver，本用例直接
// 让测试进程崩溃（红灯），从而锁住接线本身而不只是辅助函数。
func TestDrainContainsDeliverPanic(t *testing.T) {
	dir := t.TempDir()
	box, err := outbox.Open(dir, outbox.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = box.Close() })

	now := time.Now()
	if _, err := box.Enqueue("s", "k1", []byte(`{"v":1}`), now); err != nil {
		t.Fatal(err)
	}

	m := obs.New()
	r := &Runtime{
		box:     box,
		metrics: m,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	// 必 panic 的投递。
	r.drain(context.Background(), "s", func(context.Context, []outbox.Record) (int, error) {
		panic("boom: webhook deliver")
	})

	if v := m.Value("uic_outbox_deliver_panics_total", obs.Labels{"sink": "s"}); v != 1 {
		t.Fatalf("panic counter = %v, want 1", v)
	}
	// panic 后不得确认位点：记录必须仍在队列里等下一拍重试。
	recs, err := box.Pending("s", 64, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("pending after panic = %d, want 1 (must not ack on panic)", len(recs))
	}

	// 正对照：正常投递应把记录消费掉，且不误计 panic。
	r.drain(context.Background(), "s", func(_ context.Context, recs []outbox.Record) (int, error) {
		return len(recs), nil
	})
	recs, err = box.Pending("s", 64, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Fatalf("pending after successful deliver = %d, want 0", len(recs))
	}
	if v := m.Value("uic_outbox_deliver_panics_total", obs.Labels{"sink": "s"}); v != 1 {
		t.Fatalf("successful deliver changed panic counter: %v", v)
	}
}
