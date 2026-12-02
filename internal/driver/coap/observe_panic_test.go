package coap

// observe_panic_test.go 守护「一条设备推送触发的 panic 不得崩掉整个网关」。
//
// pump 跑在后台协程里，读的是设备（不可信）推来的 CoAP 通知，再由 handleMessage
// 处理。任何未预见的 panic 若冒到进程顶层，会带走整个网关。这里用一个 Write 即
// panic 的 link 触发 handleMessage 内的写入路径（对不属于任何观察关系的 CON 回
// RST），断言 safeHandleMessage 把 panic 关在这条通知内：计数 +1、链路被丢弃、
// 不冒到调用方。

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	coapcodec "uic/internal/codec/coap"
)

// panicLink 的写操作 panic，读返回预置数据（pump 测试用）。
type panicLink struct {
	closed   atomic.Bool
	readData []byte
}

func (l *panicLink) Write([]byte) error          { panic("boom: coap observe write") }
func (l *panicLink) Read() ([]byte, error)       { return l.readData, nil }
func (l *panicLink) SetDeadline(time.Time) error { return nil }
func (l *panicLink) Close() error                { l.closed.Store(true); return nil }

// countingMetrics 只关心某个 counter 被加了多少。
type countingMetrics struct {
	name   string
	count  atomic.Int64
	labels map[string]string
}

func (m *countingMetrics) Counter(name string, labels map[string]string) func(float64) {
	m.name = name
	m.labels = labels
	return func(d float64) { m.count.Add(int64(d)) }
}
func (m *countingMetrics) Observe(string, float64, map[string]string) {}

func TestSafeHandleMessageContainsPanic(t *testing.T) {
	l := &panicLink{}
	m := &countingMetrics{}
	o := &observeState{
		devID:   "sensor1",
		metrics: m,
		link:    l,
		byPath:  map[string]*obsPoint{},
		points:  map[string]*obsPoint{},
		values:  map[string]obsValue{},
	}

	// 不匹配任何观察关系令牌的 CON ⇒ handleMessage 回 RST ⇒ link.Write panic。
	// 不得 panic 到测试框架。
	o.safeHandleMessage(coapcodec.Message{
		Type: coapcodec.TypeConfirmable, Token: []byte{0xAA}, MID: 1,
	})

	if m.name != "uic_coap_observe_panics_total" {
		t.Fatalf("panic counter name = %q, want uic_coap_observe_panics_total", m.name)
	}
	if m.labels["device"] != "sensor1" {
		t.Fatalf("panic counter device label = %q, want sensor1", m.labels["device"])
	}
	if m.count.Load() != 1 {
		t.Fatalf("panic counter = %d, want 1", m.count.Load())
	}
	o.mu.Lock()
	still := o.link
	o.mu.Unlock()
	if still != nil {
		t.Fatal("link was not dropped after observe panic")
	}
	if !l.closed.Load() {
		t.Fatal("dropped link was not closed")
	}
}

// TestPumpContainsHandlePanic 走真实的 pump 循环，锁住「pump 调用的是 safeHandleMessage
// 而不是裸 handleMessage」这条接线：若接线被改回裸调用，panic 会从 pump 协程冒到进程
// 顶层、直接崩掉测试进程（红灯）。
func TestPumpContainsHandlePanic(t *testing.T) {
	dg, err := coapcodec.Encode(coapcodec.Message{
		Type: coapcodec.TypeConfirmable, Token: []byte{0xAA}, MID: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	l := &panicLink{readData: dg}
	m := &countingMetrics{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := &observeState{
		devID:   "sensor1",
		metrics: m,
		link:    l,
		byPath:  map[string]*obsPoint{},
		points:  map[string]*obsPoint{},
		values:  map[string]obsValue{},
		// 丢链路后 pump 会走 ensure：让它稳定失败，避免真的去建连。
		dialLink: func(context.Context) (obsLink, error) { return nil, errors.New("no dial") },
	}

	done := make(chan struct{})
	go func() { o.pump(ctx); close(done) }()

	deadline := time.Now().Add(2 * time.Second)
	for m.count.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("pump never handled the panicking notification")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not stop after cancel")
	}
}
