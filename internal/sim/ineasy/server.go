// Package ineasy 的汇川 EasyNet 内置从站（模拟汇川 PLC）。
//
// ============================ 诚实边界 ============================
//
// 本从站镜像 ineasy codec 的**契约**（B 档逆向、未经真机验证），用于无硬件时验证主站
// 链路、CI 回归、故障注入。**它不构成与真机一致的证据**——真机字节序、len 语义、CRC
// 覆盖范围均为逆向假设，需真机核对。
package ineasy

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"

	inecodec "uic/internal/codec/ineasy"
)

// Server 是 EasyNet 从站。
type Server struct {
	ln      net.Listener
	station int

	mu   sync.Mutex
	word map[uint32]uint16 // 字设备内存（扁平地址空间）
}

// NewServer 在 addr 上监听。addr 为 "127.0.0.1:0" 自动分配端口。
func NewServer(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, word: map[uint32]uint16{}}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。
func (s *Server) Close() error { return s.ln.Close() }

// SetWord 预置一个字设备的字。
func (s *Server) SetWord(addr uint32, v uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.word[addr] = v
}

// Word 读取一个字设备的字。
func (s *Server) Word(addr uint32) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.word[addr]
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
				logger.Debug("ineasy sim read", "err", err)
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

// readFrame 从连接上按 FrameLen 聚出一整条帧。
//
// 用 bufio.Reader 的内部缓冲承载「多读」的字节：一次 Read 可能读进超过一帧的字节，
// 这些字节留在 bufio 缓冲里，下一轮 readFrame 继续用，不会丢。
func readFrame(r *bufio.Reader) ([]byte, error) {
	buf := make([]byte, 0, 32)
	tmp := make([]byte, 1)
	for {
		if n, ok := inecodec.FrameLen(buf); ok {
			return append([]byte(nil), buf[:n]...), nil
		}
		if len(buf) > 512 {
			return nil, fmt.Errorf("ineasy sim: frame over 512 bytes")
		}
		if _, err := r.Read(tmp); err != nil {
			return nil, err
		}
		buf = append(buf, tmp[0])
	}
}

// respond 处理一条请求帧。
func (s *Server) respond(raw []byte) ([]byte, bool) {
	req, err := inecodec.ParseRequest(raw)
	if err != nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.FC {
	case inecodec.FcRead:
		payload := make([]byte, 0, req.Count*2)
		for i := uint32(0); i < uint32(req.Count); i++ {
			v := s.word[req.Addr+i]
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], v)
			payload = append(payload, b[:]...)
		}
		out, _ := inecodec.BuildResponse(inecodec.FcRead, payload)
		return out, true
	case inecodec.FcWriteSingle:
		s.word[req.Addr] = req.Value
		out, _ := inecodec.BuildResponse(inecodec.FcWriteSingle, nil)
		return out, true
	case inecodec.FcWriteMulti:
		for i := 0; i < req.Count; i++ {
			s.word[req.Addr+uint32(i)] = binary.LittleEndian.Uint16(req.Data[i*2:])
		}
		out, _ := inecodec.BuildResponse(inecodec.FcWriteMulti, nil)
		return out, true
	}
	out, _ := inecodec.BuildResponse(req.FC, nil)
	return out, true
}
