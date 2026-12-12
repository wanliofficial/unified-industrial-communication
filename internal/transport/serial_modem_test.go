//go:build linux

package transport

import (
	"errors"
	"syscall"
	"testing"
)

// modemStream 断言 serialStream 暴露 modem 控制线能力。
type modemStream interface {
	Stream
	modemLines() (rts, cts, dtr, dsr, dcd bool, err error)
	setRTS(on bool) error
}

// TestRTSBit 覆盖 RTS 位运算：置位/清位都不碰其它 modem 线。
//
// 这是 modem 方向控制里唯一不依赖硬件、可确定测试的部分。
func TestRTSBit(t *testing.T) {
	base := tiocmDTR | tiocmCTS | tiocmCD
	if got := rtsBit(base, true); got&tiocmRTS == 0 || got&(tiocmDTR|tiocmCTS|tiocmCD) != base {
		t.Fatalf("set on: %03x (want RTS plus base %03x)", got, base)
	}
	on := base | tiocmRTS
	if got := rtsBit(on, false); got&tiocmRTS != 0 || got&(tiocmDTR|tiocmCTS|tiocmCD) != base {
		t.Fatalf("set off: %03x (want base %03x without RTS)", got, base)
	}
}

// TestSerialStreamModemRTS 在支持 modem 线的设备上验证 setRTS 能被读回。
//
// pty 不实现 TIOCMGET/TIOCMSET（返回 ENOTTY），因此在 CI/无硬件环境里跳过；
// 真串口（或支持 modem 线的适配器）上才真正跑翻转断言。RTS 的位运算逻辑
// 已由 TestRTSBit 覆盖，不因跳过而失去回归保护。
func TestSerialStreamModemRTS(t *testing.T) {
	_, path := openPTY(t)
	s, err := OpenSerial(SerialConfig{Port: path, Baud: 9600, FlowControl: "rtscts"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	ss, ok := s.(modemStream)
	if !ok {
		t.Fatalf("%T must implement modemLines/setRTS", s)
	}

	if err := ss.setRTS(true); err != nil {
		if errors.Is(err, syscall.ENOTTY) || errors.Is(err, syscall.ENOSYS) {
			t.Skipf("pty has no modem lines (%v); RTS toggle needs real hardware", err)
		}
		t.Fatalf("setRTS(true): %v", err)
	}
	rts, _, _, _, _, err := ss.modemLines()
	if err != nil {
		t.Fatalf("modemLines: %v", err)
	}
	if !rts {
		t.Fatal("RTS should be on after setRTS(true)")
	}
	if err := ss.setRTS(false); err != nil {
		t.Fatalf("setRTS(false): %v", err)
	}
	rts, _, _, _, _, err = ss.modemLines()
	if err != nil {
		t.Fatalf("modemLines: %v", err)
	}
	if rts {
		t.Fatal("RTS should be off after setRTS(false)")
	}
}
