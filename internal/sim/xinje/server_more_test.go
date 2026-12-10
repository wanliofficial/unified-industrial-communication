package xinje_test

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 走「信捷主站 → 从站」
// 的端到端回环（XD/XC 两套 base），覆盖了 SetHolding/SetCoil/SetDiscrete 的**写入**；
// 缺的是另一半：读回接口 Holding/Discrete、建站失败分支、以及 Close 真的关掉监听。
// 这些是薄封装对外契约的一部分，直接调用即可，不需要再起主站。

import (
	"net"
	"testing"

	xinjessim "uic/internal/sim/xinje"
)

// 非法监听地址必须在建站期报错，而不是返回一台可用的从站。
func TestNewServerError(t *testing.T) {
	if s, err := xinjessim.NewServer("127.0.0.1:-1"); err == nil {
		_ = s.Close()
		t.Fatal("invalid listen address must fail")
	}
}

// Holding/Discrete 读回：高位 base、多值预置、未预置读零、置位/清位。
func TestReadBackAccessors(t *testing.T) {
	s, err := xinjessim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()
	if s.Addr() == "" {
		t.Fatal("Addr is empty")
	}

	// D 区 base 0：多值预置落到连续字号；另测一个高位字号确保 size 覆盖。
	s.SetHolding(0, 0x1234, 0x5678)
	if got := s.Holding(0); got != 0x1234 {
		t.Fatalf("Holding(0) = %#x, want 1234", got)
	}
	if got := s.Holding(1); got != 0x5678 {
		t.Fatalf("Holding(1) = %#x, want 5678", got)
	}
	if got := s.Holding(2); got != 0 {
		t.Fatalf("unset Holding(2) = %#x, want 0", got)
	}
	s.SetHolding(30000, 0xABCD)
	if got := s.Holding(30000); got != 0xABCD {
		t.Fatalf("Holding(30000) = %#x, want ABCD", got)
	}

	// XD 系列 X base 20480：X0→20480。size 必须覆盖到这个高位。
	s.SetDiscrete(20480, true)
	if !s.Discrete(20480) {
		t.Fatal("Discrete(20480) = false, want true")
	}
	if s.Discrete(20481) {
		t.Fatal("unset Discrete(20481) = true, want false")
	}
	s.SetDiscrete(20480, false)
	if s.Discrete(20480) {
		t.Fatal("Discrete(20480) after clear = true, want false")
	}
}

// Close 必须真的关掉监听：之后向该地址拨号应当失败。
func TestCloseStopsListener(t *testing.T) {
	s, err := xinjessim.NewServer("127.0.0.1:0")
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
