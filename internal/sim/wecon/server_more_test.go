package wecon_test

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 走「维控主站 → 从站」
// 的端到端回环，覆盖了 SetHolding/SetCoil/SetDiscrete 的**写入**；缺的是另一半：
// 读回接口 Holding/Discrete、建站失败分支、以及 Close 真的关掉监听。这些是薄封装
// 对外契约的一部分，直接调用即可，不需要再起主站。

import (
	"net"
	"testing"

	weconsim "uic/internal/sim/wecon"
)

// 非法监听地址必须在建站期报错，而不是返回一台可用的从站。
func TestNewServerError(t *testing.T) {
	if s, err := weconsim.NewServer("127.0.0.1:-1"); err == nil {
		_ = s.Close()
		t.Fatal("invalid listen address must fail")
	}
}

// Holding/Discrete 读回：高位 base、多值预置、未预置读零、置位/清位。
func TestReadBackAccessors(t *testing.T) {
	s, err := weconsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()
	if s.Addr() == "" {
		t.Fatal("Addr is empty")
	}

	// D 区 base 4096：D100→4196，多值预置落到连续字号。
	s.SetHolding(4196, 0x1234, 0x5678)
	if got := s.Holding(4196); got != 0x1234 {
		t.Fatalf("Holding(4196) = %#x, want 1234", got)
	}
	if got := s.Holding(4197); got != 0x5678 {
		t.Fatalf("Holding(4197) = %#x, want 5678", got)
	}
	if got := s.Holding(4198); got != 0 {
		t.Fatalf("unset Holding(4198) = %#x, want 0", got)
	}

	// X 区 base 57344：X10（八进制，点序 8）→57352。size 必须覆盖到这个高位。
	s.SetDiscrete(57352, true)
	if !s.Discrete(57352) {
		t.Fatal("Discrete(57352) = false, want true")
	}
	if s.Discrete(57353) {
		t.Fatal("unset Discrete(57353) = true, want false")
	}
	s.SetDiscrete(57352, false)
	if s.Discrete(57352) {
		t.Fatal("Discrete(57352) after clear = true, want false")
	}
}

// Close 必须真的关掉监听：之后向该地址拨号应当失败。
func TestCloseStopsListener(t *testing.T) {
	s, err := weconsim.NewServer("127.0.0.1:0")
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
