package main

import (
	"encoding/binary"
	"testing"
	"time"

	mb "uic/internal/codec/modbus"
	mbsim "uic/internal/sim/modbus"
	"uic/internal/transport"
)

// TestMbreadUDPReadsHolding 用内置 UDP 从站验证 mbread 的 UDP（MBAP）链路：
// openBus("udp") → udpBus.Do → 解出 holding[0]。这也是 Task 6 的端到端验证
// （Task 8 的 `uic sim -transport` 尚未落地，故用从站库直接起一个 UDP 前端）。
func TestMbreadUDPReadsHolding(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 1234)

	bus, err := openBus("udp", srv.Addr(), "", transport.SerialConfig{}, time.Second)
	if err != nil {
		t.Fatalf("openBus udp: %v", err)
	}
	defer bus.Close()

	resp, err := bus.Do(1, []byte{mb.FCReadHoldingRegs, 0, 0, 0, 1})
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	if len(resp) < 4 {
		t.Fatalf("resp too short: % x", resp)
	}
	if got := binary.BigEndian.Uint16(resp[2:4]); got != 1234 {
		t.Fatalf("holding[0] = %d, want 1234", got)
	}
}
