package delta_test

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 走「Delta 主站 → 从站」
// 端到端回环，覆盖 SetHolding/SetCoil/SetDiscrete 的写入；缺的是读回接口 Holding、
// 建站失败分支、Close 真的关掉监听，以及 size=256 的边界（越界预置必须被丢弃）。

import (
	"net"
	"testing"

	deltasim "uic/internal/sim/delta"
)

// 非法监听地址必须在建站期报错。
func TestNewServerError(t *testing.T) {
	if s, err := deltasim.NewServer("127.0.0.1:-1"); err == nil {
		_ = s.Close()
		t.Fatal("invalid listen address must fail")
	}
}

// Holding 读回：多值预置、未预置读零、size=256 的越界丢弃。
func TestReadBackAccessors(t *testing.T) {
	s, err := deltasim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()
	if s.Addr() == "" {
		t.Fatal("Addr is empty")
	}

	s.SetHolding(100, 0x1234, 0x5678)
	if got := s.Holding(100); got != 0x1234 {
		t.Fatalf("Holding(100) = %#x, want 1234", got)
	}
	if got := s.Holding(101); got != 0x5678 {
		t.Fatalf("Holding(101) = %#x, want 5678", got)
	}
	if got := s.Holding(102); got != 0 {
		t.Fatalf("unset Holding(102) = %#x, want 0", got)
	}

	// size 固定 256：界内最高字号 255 可写，256 越界必须被丢弃。
	s.SetHolding(255, 0xABCD)
	if got := s.Holding(255); got != 0xABCD {
		t.Fatalf("Holding(255) = %#x, want ABCD", got)
	}
	s.SetHolding(256, 0x9999)
	if got := s.Holding(256); got != 0 {
		t.Fatalf("out-of-range Holding(256) = %#x, want 0 (size 256)", got)
	}
}

// Close 必须真的关掉监听：之后向该地址拨号应当失败。
func TestCloseStopsListener(t *testing.T) {
	s, err := deltasim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	addr := s.Addr()
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		_ = c.Close()
		t.Fatal("listener still accepts connections after Close")
	}
}
