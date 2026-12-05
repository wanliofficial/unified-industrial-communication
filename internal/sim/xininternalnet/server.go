// Package xininternalnet 的信捷 InternalNet 内置从站（模拟 PLC）。
//
// ============================ 诚实边界 ============================
//
// 本从站镜像 xininternalnet codec 的**契约**（B 档逆向、未经真机验证），用于无
// 硬件时验证主站链路、CI 回归、故障注入。**它不构成与真机一致的证据**——DataCode
// 语义、地址字节序、位打包序均为逆向假设，需真机核对。
package xininternalnet

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"

	xin "uic/internal/codec/xininternalnet"
)

// Server 是 InternalNet 从站。按 DataCode 分区的字/位内存。
type Server struct {
	ln net.Listener

	mu   sync.Mutex
	word map[byte]map[uint32]uint16
	bit  map[byte]map[uint32]bool
}

// NewServer 在 addr 上监听。addr 为 "127.0.0.1:0" 自动分配端口。
func NewServer(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:   ln,
		word: map[byte]map[uint32]uint16{},
		bit:  map[byte]map[uint32]bool{},
	}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。
func (s *Server) Close() error { return s.ln.Close() }

// SetWord 预置某 DataCode 区的一个字。
func (s *Server) SetWord(code byte, addr uint32, v uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.word[code]
	if m == nil {
		m = map[uint32]uint16{}
		s.word[code] = m
	}
	m[addr] = v
}

// Word 读取某 DataCode 区的一个字。
func (s *Server) Word(code byte, addr uint32) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.word[code][addr]
}

// SetBit 预置某 DataCode 区的一个位。
func (s *Server) SetBit(code byte, addr uint32, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.bit[code]
	if m == nil {
		m = map[uint32]bool{}
		s.bit[code] = m
	}
	m[addr] = on
}

// Bit 读取某 DataCode 区的一个位。
func (s *Server) Bit(code byte, addr uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bit[code][addr]
}

func (s *Server) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	logger := slog.Default()
	r := bufio.NewReader(conn)
	for {
		frame, err := readFrame(r)
		if err != nil {
			if err != io.EOF {
				logger.Debug("xininternalnet sim read", "err", err)
			}
			return
		}
		resp, ok := s.respond(frame)
		if !ok {
			continue
		}
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

// readFrame 按 MBAP 长度域聚出一整条帧。bufio 缓冲承载多读的字节，不丢。
func readFrame(r *bufio.Reader) ([]byte, error) {
	buf := make([]byte, 0, 32)
	tmp := make([]byte, 1)
	for {
		if n, ok := xin.FrameLen(buf); ok {
			return append([]byte(nil), buf[:n]...), nil
		}
		if len(buf) > 512 {
			return nil, fmt.Errorf("xininternalnet sim: frame over 512 bytes")
		}
		if _, err := r.Read(tmp); err != nil {
			return nil, err
		}
		buf = append(buf, tmp[0])
	}
}

func (s *Server) respond(raw []byte) ([]byte, bool) {
	req, err := xin.ParseRequest(raw)
	if err != nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.FC {
	case xin.FCWordRead:
		data := make([]byte, 0, req.Count*2)
		for i := 0; i < req.Count; i++ {
			v := s.word[req.DataCode][req.Addr+uint32(i)]
			data = append(data, byte(v), byte(v>>8)) // 线上每字小端（低字节在前）
		}
		out, _ := xin.BuildResponse(req.TXID, req.Station, xin.FCWordRead, data)
		return out, true
	case xin.FCWordWrite:
		m := s.word[req.DataCode]
		if m == nil {
			m = map[uint32]uint16{}
			s.word[req.DataCode] = m
		}
		for i := 0; i < req.Count; i++ {
			m[req.Addr+uint32(i)] = uint16(req.Data[i*2]) | uint16(req.Data[i*2+1])<<8
		}
		out, _ := xin.BuildResponse(req.TXID, req.Station, xin.FCWordWrite, nil)
		return out, true
	case xin.FCBitRead:
		data := make([]byte, (req.Count+7)/8)
		m := s.bit[req.DataCode]
		for i := 0; i < req.Count; i++ {
			if m[req.Addr+uint32(i)] {
				data[i/8] |= 1 << uint(i%8) // LSB 在前
			}
		}
		out, _ := xin.BuildResponse(req.TXID, req.Station, xin.FCBitRead, data)
		return out, true
	case xin.FCBitWrite:
		m := s.bit[req.DataCode]
		if m == nil {
			m = map[uint32]bool{}
			s.bit[req.DataCode] = m
		}
		for i := 0; i < req.Count; i++ {
			v := false
			if i/8 < len(req.Data) {
				v = (req.Data[i/8]>>uint(i%8))&1 == 1
			}
			m[req.Addr+uint32(i)] = v
		}
		out, _ := xin.BuildResponse(req.TXID, req.Station, xin.FCBitWrite, nil)
		return out, true
	}
	out, _ := xin.BuildResponse(req.TXID, req.Station, req.FC, nil)
	return out, true
}
