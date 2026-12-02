package opcua

// subscription_panic_test.go 守护「服务端发来的畸形通知触发的 panic 不得崩掉整个网关」。
//
// run 跑在后台协程里，处理 OPC UA 服务端（不可信）发来的通知。任何未预见的 panic
// 若冒到进程顶层，会带走整个网关。这里用一个 Write 即 panic 的 transport.Stream 触发
// publishUntilError → c.write → stream.Write，断言 publishSafe 把 panic 收敛成一条错误
// （交回 run 的 markDown + 退避 + 重建订阅路径），并记了日志。

import (
	"context"
	"testing"
	"time"
)

// panicStream 的读写都 panic。
type panicStream struct{}

func (panicStream) Write([]byte) error           { panic("boom: opcua subscription write") }
func (panicStream) ReadFull(int) ([]byte, error) { panic("boom: opcua subscription read") }
func (panicStream) Close() error                 { return nil }

func TestPublishSafeContainsPanic(t *testing.T) {
	var logged bool
	s := &subState{
		deviceID:  "ua1",
		pubEvery:  time.Second,
		keepAlive: 1,
		values:    map[string]subValue{},
		byHandle:  map[uint32]*subPoint{},
		log:       func(string, ...any) { logged = true },
	}
	c := &conn{stream: panicStream{}, deviceID: "ua1"}
	s.conn = c

	// 不得 panic 到调用方。
	err := s.publishSafe(context.Background())
	if err == nil {
		t.Fatal("expected an error from the recovered panic")
	}
	if !logged {
		t.Fatal("panic was not logged")
	}
	c.mu.Lock()
	_ = c.stream
	c.mu.Unlock()
}

// TestRunContainsPublishPanic 走真实的 run 循环，锁住「run 调用的是 publishSafe 而非
// 裸 publishUntilError」这条接线：若接线被改回裸调用，panic 会从 run 协程冒到进程
// 顶层、直接崩掉测试进程（红灯）。
func TestRunContainsPublishPanic(t *testing.T) {
	s := &subState{
		deviceID:  "ua1",
		pubEvery:  time.Second,
		keepAlive: 1,
		values:    map[string]subValue{},
		byHandle:  map[uint32]*subPoint{},
		done:      make(chan struct{}),
		log:       func(string, ...any) {},
	}
	s.conn = &conn{stream: panicStream{}, deviceID: "ua1"}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.run(ctx)

	// 等到 run 把这条 panic 记成一次「订阅下线」。
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		down := s.lastErr
		s.mu.Unlock()
		if down != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run never recorded the recovered panic")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		t.Fatal("run did not stop after cancel")
	}
}
