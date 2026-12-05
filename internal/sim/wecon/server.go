// Package wecon 的内置从站：复用标准 Modbus TCP 从站，提供高位段软元件预置。
//
// 维控把软元件散布到 Modbus 地址空间的高段（M/D base 4096、X base 57344、
// Y base 61440……），本包不做地址翻译——它只是 modbus 从站的一层薄封装，让
// 调用方用「维控 base + 十进制点序」直接预置/读回，端到端等价于真实维控设备。
package wecon

import (
	mbsim "uic/internal/sim/modbus"
)

// Server 是内置维控从站（底层为 Modbus TCP 从站）。
//
// size 需覆盖维控最高位偏移（X base 57344），默认 65536。
type Server struct {
	inner *mbsim.Server
}

// NewServer 在 addr 上起从站（"127.0.0.1:0" 自动分配端口）。size 固定 65536
// 以覆盖维控 X/Y 的高位 base。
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

// SetHolding 预置保持寄存器（维控 D/TD/TC 当前值）。
func (s *Server) SetHolding(offset int, values ...uint16) { s.inner.SetHolding(offset, values...) }

// Holding 读回保持寄存器。
func (s *Server) Holding(offset int) uint16 { return s.inner.Holding(offset) }

// SetCoil 预置线圈（维控 M/S/Y/T/C 触点）。
func (s *Server) SetCoil(offset int, v bool) { s.inner.SetCoil(offset, v) }

// SetDiscrete 预置离散输入（维控 X）。
func (s *Server) SetDiscrete(offset int, v bool) { s.inner.SetDiscrete(offset, v) }

// Discrete 读回离散输入。
func (s *Server) Discrete(offset int) bool { return s.inner.Discrete(offset) }
