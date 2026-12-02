package modbus

// serial_reopen_panic_test.go 守护「串口重开路径的 panic 不得崩掉整个网关」。
//
// 帧处理 panic 已由 serveSerialOnce 收口。但 reopenSerial 自身跑在 serveSerial
// 主循环里、在 serveSerialOnce 的 recover 覆盖之外：它要关旧句柄、按配置重开端口，
// 任何一个未预见的意外 panic 都会从这个裸协程冒到进程顶层、带走整个网关——而
// 「串口断线」恰恰是现场最常见、最需要从站自愈的时刻。这里注入一个必 panic 的
// openSerial，钉住 reopenSerialSafely 把它转成 error（serveSerial 据此退避重试）。

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"uic/internal/obs"
	"uic/internal/transport"
)

// panicOnOpenServer 的 openSerial：第一次调用即 panic，模拟重开路径上的未预见意外。
type panicOnOpenServer struct {
	*Server
	calls int
}

// buf 是一个最小并发安全的日志缓冲。
type buf struct {
	mu  sync.Mutex
	str strings.Builder
}

func (b *buf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.str.Write(p)
}
func (b *buf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.str.String()
}

// TestReopenSerialSafelyContainsPanic 用注入的必 panic openSerial 触发重开路径
// panic，断言 reopenSerialSafely 把它转成 error（不冒到调用方）、计数 +1、日志含证据。
func TestReopenSerialSafelyContainsPanic(t *testing.T) {
	logs := &buf{}
	s := &Server{
		id:   "s",
		addr: "/dev/ttyUSB0",
		log:  slog.New(slog.NewTextHandler(logs, nil)),
		met:  obs.New(),
		// openSerial 直接 panic：复现重开路径上任何未预见的意外。
		openSerial: func(transport.SerialConfig) (serialPort, error) {
			panic("boom: serial reopen corruption")
		},
	}

	err := s.reopenSerialSafely()
	if err == nil {
		t.Fatal("reopen panic must surface as an error, not nil")
	}
	if !strings.Contains(err.Error(), "panic") {
		t.Fatalf("error should name the panic: %v", err)
	}
	if s.Stats().BadFrames < 1 {
		t.Fatal("reopen panic not counted in Stats.BadFrames")
	}
	if !strings.Contains(logs.String(), "slave_serial_reopen_panic") ||
		!strings.Contains(logs.String(), "boom: serial reopen corruption") {
		t.Fatalf("reopen panic log missing evidence:\n%s", logs.String())
	}
}

// TestReopenSerialSafelyDelegatesOnSuccess 守护正常路径不被误伤：openSerial 正常
// 返回时，reopenSerialSafely 应原样返回其结果与错误，而不是把成功的重开也当异常。
func TestReopenSerialSafelyDelegatesOnSuccess(t *testing.T) {
	s := &Server{
		id:   "s",
		addr: "/dev/ttyUSB0",
		st:   panicPort{}, // 旧句柄：reopenSerial 会先 Close 它
		openSerial: func(transport.SerialConfig) (serialPort, error) {
			return panicPort{}, nil
		},
	}
	if err := s.reopenSerialSafely(); err != nil {
		t.Fatalf("successful reopen must not error, got: %v", err)
	}
}

var _ = fmt.Sprint

// TestServeSerialWiresSafeReopen 钉住 serveSerial 的接线：主循环必须走
// reopenSerialSafely，而不是裸 reopenSerial。若接线改回裸调用，openSerial 的 panic
// 会从这个裸协程冒出，测试进程随之崩溃（红灯）。
//
// 构造：st=nil 让首帧 rtuLoop 立刻返回 "serial closed"（进重开路径），openSerial
// 必 panic。serveSerial 会先退避 1s 再重开，因此本用例有约 1s 的固定等待。
func TestServeSerialWiresSafeReopen(t *testing.T) {
	logs := &buf{}
	s := &Server{
		id:   "s",
		addr: "/dev/ttyUSB0",
		st:   nil, // 无句柄：serveSerialOnce 立刻返回 error，进入重开路径
		log:  slog.New(slog.NewTextHandler(logs, nil)),
		met:  obs.New(),
		openSerial: func(transport.SerialConfig) (serialPort, error) {
			panic("boom: serial reopen corruption")
		},
	}

	s.wg.Add(1)
	go s.serveSerial()

	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(logs.String(), "slave_serial_reopen_panic") {
		if time.Now().After(deadline) {
			s.mu.Lock()
			s.closed = true
			s.mu.Unlock()
			s.wg.Wait()
			t.Fatalf("serveSerial never reached the safe reopen path:\n%s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 停掉循环：Close 会让 serveSerial 的 sleep 提前返回并退出。
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.wg.Wait()

	if s.Stats().BadFrames < 1 {
		t.Fatal("reopen panic not counted in Stats.BadFrames")
	}
}
