package modbus

import (
	"encoding/binary"
	"sync"

	mbcodec "uic/internal/codec/modbus"
)

// store 是 Modbus 从站的寄存器/线圈内存模型与 PDU 处理。
//
// TCP 与 UDP 两个前端共用同一份实现：否则「主站与从站各写一套」的漂移会
// 变成「TCP 回 02、UDP 回 03」这类只在某一种承载上复现的伪故障。
type store struct {
	mu       sync.RWMutex
	holding  []uint16
	input    []uint16
	coils    []bool
	discrete []bool
}

func newStore(size int) *store {
	if size <= 0 {
		size = 10000
	}
	return &store{
		holding:  make([]uint16, size),
		input:    make([]uint16, size),
		coils:    make([]bool, size),
		discrete: make([]bool, size),
	}
}

func (s *store) setHolding(offset int, values ...uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range values {
		if offset+i >= 0 && offset+i < len(s.holding) {
			s.holding[offset+i] = v
		}
	}
}

func (s *store) holdingAt(offset int) uint16 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if offset < 0 || offset >= len(s.holding) {
		return 0
	}
	return s.holding[offset]
}

func (s *store) setCoil(offset int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if offset >= 0 && offset < len(s.coils) {
		s.coils[offset] = v
	}
}

func (s *store) setDiscrete(offset int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if offset >= 0 && offset < len(s.discrete) {
		s.discrete[offset] = v
	}
}

func (s *store) discreteAt(offset int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if offset < 0 || offset >= len(s.discrete) {
		return false
	}
	return s.discrete[offset]
}

func (s *store) coilAt(offset int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if offset < 0 || offset >= len(s.coils) {
		return false
	}
	return s.coils[offset]
}

// handle 处理一条请求 PDU，返回响应 PDU（含异常 PDU）。
func (s *store) handle(pdu []byte) []byte {
	fc, addr, qty, values, err := mbcodec.ParseRequestPDU(pdu)
	if err != nil {
		// 解析失败已经有明确的异常码（01 非法功能 / 03 非法数据值），
		// 透传它而不是统一回 01：否则主站会把「字段长度写错」当成
		// 「设备不认识这个功能码」，两条错误的处置方式完全不同。
		if pe, ok := err.(*mbcodec.PDUError); ok && pe.Code != 0 {
			return mbcodec.ExceptionPDU(pe.FC, pe.Code)
		}
		if len(pdu) > 0 {
			return mbcodec.ExceptionPDU(pdu[0], 1)
		}
		return mbcodec.ExceptionPDU(0, 1)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	switch fc {
	case mbcodec.FCReadHoldingRegs:
		return s.readRegs(fc, s.holding, addr, qty)
	case mbcodec.FCReadInputRegs:
		return s.readRegs(fc, s.input, addr, qty)
	case mbcodec.FCReadCoils:
		return s.readBits(fc, s.coils, addr, qty)
	case mbcodec.FCReadDiscreteInputs:
		return s.readBits(fc, s.discrete, addr, qty)
	case mbcodec.FCWriteSingleCoil:
		if addr < 0 || addr >= len(s.coils) || len(values) < 2 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		s.coils[addr] = binary.BigEndian.Uint16(values) == 0xFF00
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCWriteSingleRegister:
		if addr < 0 || addr >= len(s.holding) || len(values) < 2 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		s.holding[addr] = binary.BigEndian.Uint16(values)
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCWriteMultipleRegs:
		if addr < 0 || addr+qty > len(s.holding) || len(values) < qty*2 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		for i := 0; i < qty; i++ {
			s.holding[addr+i] = binary.BigEndian.Uint16(values[i*2:])
		}
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCWriteMultipleCoils:
		if addr < 0 || addr+qty > len(s.coils) {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		for i := 0; i < qty; i++ {
			byteIdx := i / 8
			if byteIdx >= len(values) {
				return mbcodec.ExceptionPDU(fc, 3)
			}
			s.coils[addr+i] = values[byteIdx]&(1<<uint(i%8)) != 0
		}
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCMaskWriteRegister:
		// FC22 是一个真正的原子操作：从站自己算 `(cur AND and) OR (or AND NOT and)`，
		// 不存在读-改-写窗口。它要能独立验证，否则「驱动优先走掩码写」这件事
		// 就只能靠真机确认。
		if addr < 0 || addr >= len(s.holding) || len(values) < 4 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		andMask := binary.BigEndian.Uint16(values[0:2])
		orMask := binary.BigEndian.Uint16(values[2:4])
		s.holding[addr] = mbcodec.ApplyMaskWrite(s.holding[addr], andMask, orMask)
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4], pdu[5], pdu[6]}
	}
	return mbcodec.ExceptionPDU(fc, 1)
}

func (s *store) readRegs(fc byte, regs []uint16, addr, qty int) []byte {
	// 数量值非法（0 或超过 125）与地址越界是两类异常：前者回 03
	// （Illegal Data Value），后者才回 02（Illegal Data Address）——
	// Modbus V1.1b3 §6.12 如此区分，libmodbus 同此。
	if qty <= 0 || qty > 125 {
		return mbcodec.ExceptionPDU(fc, 3)
	}
	if addr < 0 || addr+qty > len(regs) {
		return mbcodec.ExceptionPDU(fc, 2)
	}
	out := make([]byte, 2+qty*2)
	out[0] = fc
	out[1] = byte(qty * 2)
	for i := 0; i < qty; i++ {
		binary.BigEndian.PutUint16(out[2+i*2:], regs[addr+i])
	}
	return out
}

func (s *store) readBits(fc byte, bits []bool, addr, qty int) []byte {
	// 数量非法回 03、地址越界回 02，与读寄存器同一区分（V1.1b3 §6.11）。
	if qty <= 0 || qty > 2000 {
		return mbcodec.ExceptionPDU(fc, 3)
	}
	if addr < 0 || addr+qty > len(bits) {
		return mbcodec.ExceptionPDU(fc, 2)
	}
	n := (qty + 7) / 8
	out := make([]byte, 2+n)
	out[0] = fc
	out[1] = byte(n)
	for i := 0; i < qty; i++ {
		if bits[addr+i] {
			out[2+i/8] |= 1 << uint(i%8)
		}
	}
	return out
}
