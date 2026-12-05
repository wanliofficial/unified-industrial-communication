// Package xinje 的内置从站：复用标准 Modbus TCP 从站，提供高位段软元件预置。
//
// 信捷 X/Y/S 区有基准偏移且随系列不同（XC 与 XD/XL 两套），本包不做地址翻译——
// 它只是 modbus 从站的一层薄封装，让调用方用「base + 十进制点序」直接预置/读回，
// 端到端等价于真实信捷设备。测试用 XD 系列 base（X 20480、Y 24576）。
package xinje

import (
	mbsim "uic/internal/sim/modbus"
)

// Server 是内置信捷从站（底层为 Modbus TCP 从站）。
//
// size 需覆盖信捷最高位偏移（XD 系列 Y base 24576），默认 65536。
type Server struct {
	inner *mbsim.Server
}

// NewServer 在 addr 上起从站（"127.0.0.1:0" 自动分配端口）。size 固定 65536
// 以覆盖信捷 X/Y 的高位 base。
func NewServer(addr string) (*Server, error) {
	s, err := mbsim.NewServer(addr, 65536)
	if err != nil {
		return nil, err
	}
	return &Server{inner: s}, nil
}

// Addr 返回监听地址。
func (s *Server) Addr() string { return s.inner.Addr() }

// Close 关闭从站。
func (s *Server) Close() error { return s.inner.Close() }

// SetHolding 预置保持寄存器（信捷 D）。
func (s *Server) SetHolding(offset int, values ...uint16) { s.inner.SetHolding(offset, values...) }

// Holding 读回保持寄存器。
func (s *Server) Holding(offset int) uint16 { return s.inner.Holding(offset) }

// SetCoil 预置线圈（信捷 M/S/Y 触点）。
func (s *Server) SetCoil(offset int, v bool) { s.inner.SetCoil(offset, v) }

// SetDiscrete 预置离散输入（信捷 X）。
func (s *Server) SetDiscrete(offset int, v bool) { s.inner.SetDiscrete(offset, v) }

// Discrete 读回离散输入。
func (s *Server) Discrete(offset int) bool { return s.inner.Discrete(offset) }
