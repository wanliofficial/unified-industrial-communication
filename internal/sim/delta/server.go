// Package delta 的内置从站：复用标准 Modbus TCP 从站，提供 Delta 语义的
// 预置辅助。
//
// Delta 各软元件区在 Modbus 从站侧就是标准 holding/coil/discrete/input 区，
// 因此本包不做任何地址翻译——它只是 modbus 从站的一层薄封装，让调用方用
// 「Delta 概念」预置值，而不必关心 Modbus 区名。
package delta

import (
	mbsim "uic/internal/sim/modbus"
)

// Server 是内置 Delta 从站（底层为 Modbus TCP 从站）。
type Server struct{ inner *mbsim.Server }

// NewServer 在 addr 上起从站（"127.0.0.1:0" 自动分配端口）。
func NewServer(addr string) (*Server, error) {
	s, err := mbsim.NewServer(addr, 256)
	if err != nil {
		return nil, err
	}
	return &Server{inner: s}, nil
}

// Addr 返回监听地址。
func (s *Server) Addr() string { return s.inner.Addr() }

// Close 关闭从站。
func (s *Server) Close() error { return s.inner.Close() }

// SetHolding 预置保持寄存器（Delta D/R/TD/TC/TN/CN）。
func (s *Server) SetHolding(offset int, values ...uint16) { s.inner.SetHolding(offset, values...) }

// Holding 读回保持寄存器。
func (s *Server) Holding(offset int) uint16 { return s.inner.Holding(offset) }

// SetCoil 预置线圈（Delta M/S/Y/T/C 触点）。
func (s *Server) SetCoil(offset int, v bool) { s.inner.SetCoil(offset, v) }

// SetDiscrete 预置离散输入（Delta X 区）。
func (s *Server) SetDiscrete(offset int, v bool) { s.inner.SetDiscrete(offset, v) }
