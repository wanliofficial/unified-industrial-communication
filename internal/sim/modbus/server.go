// Package modbus（sim）实现一个最小 Modbus TCP 从站，用于自测、演示与
// 驱动一致性测试。它复用 codec/modbus 的帧层与 CRC 实现，避免「主站与
// 从站各写一套」导致的语义漂移。
package modbus

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"time"
)

// Server 是一个内存寄存器模型的 Modbus TCP 从站。
type Server struct {
	ln     net.Listener
	mem    *store
	mu     sync.RWMutex // 只保护 ln/conns/closed
	conns  map[net.Conn]struct{}
	wg     sync.WaitGroup
	closed bool
}

// NewServer 创建从站；addr 为 "127.0.0.1:0" 时自动分配端口。
func NewServer(addr string, size int) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:    ln,
		mem:   newStore(size),
		conns: map[net.Conn]struct{}{},
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr 返回监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 停止监听并等待连接退出。
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.conns = map[net.Conn]struct{}{}
	s.mu.Unlock()

	err := s.ln.Close()
	// 关闭在飞连接，否则对端会一直阻塞到读超时（默认 60s），Close 变成慢操作。
	for _, c := range conns {
		_ = c.Close()
	}
	s.wg.Wait()
	return err
}

// SetHolding 预置保持寄存器。
func (s *Server) SetHolding(offset int, values ...uint16) { s.mem.setHolding(offset, values...) }

// Holding 读取保持寄存器。
func (s *Server) Holding(offset int) uint16 { return s.mem.holdingAt(offset) }

// SetCoil 预置线圈。
func (s *Server) SetCoil(offset int, v bool) { s.mem.setCoil(offset, v) }

// Coil 读取线圈。
func (s *Server) Coil(offset int) bool { return s.mem.coilAt(offset) }

// SetDiscrete 预置离散输入（FC2 的数据源）。
func (s *Server) SetDiscrete(offset int, v bool) { s.mem.setDiscrete(offset, v) }

// Discrete 读取离散输入。
func (s *Server) Discrete(offset int) bool { return s.mem.discreteAt(offset) }

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = c.Close()
			return
		}
		s.conns[c] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.conns, c)
				s.mu.Unlock()
			}()
			s.serve(c)
		}()
	}
}

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	for {
		_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
		head := make([]byte, 7)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		length := int(binary.BigEndian.Uint16(head[4:6]))
		if length < 2 || length > 260 {
			return
		}
		body := make([]byte, length-1)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		resp := s.mem.handle(body)
		out := make([]byte, 7+len(resp))
		copy(out[0:2], head[0:2])
		binary.BigEndian.PutUint16(out[2:4], 0)
		binary.BigEndian.PutUint16(out[4:6], uint16(len(resp)+1))
		out[6] = head[6]
		copy(out[7:], resp)
		_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := c.Write(out); err != nil {
			return
		}
	}
}
