// Package inovancelink 的汇川 Computer Link（FX-Links）内置从站。
//
// 它提供一块字设备内存（D/R/T/C 的当前值），按 FX-Links 请求帧响应 WR/WW。
// 用途与其它内置从站一致：没有硬件时验证主站链路、CI 回归、故障注入。
//
// 从站不另写一套帧解析——它用 codec 的 ParseRequest，与主站组帧共用同一份
// 字段布局，避免「主站自检通过、对接真 PLC 全错」的假绿。
package inovancelink

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"

	ilcodec "uic/internal/codec/inovancelink"
)

// Server 是 FX-Links 从站。
type Server struct {
	ln      net.Listener
	station int

	mu   sync.Mutex
	word map[byte]map[int]uint16 // 字设备：字母 → 号 → 值
}

// NewServer 在 addr 上监听，站号取 0。addr 为 "127.0.0.1:0" 自动分配端口。
func NewServer(addr string) (*Server, error) {
	return NewServerStation(addr, 0)
}

// NewServerStation 指定站号。
func NewServerStation(addr string, station int) (*Server, error) {
	if _, err := ilcodec.ParseStation(fmt.Sprintf("%02X", station)); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, station: station, word: map[byte]map[int]uint16{}}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。
func (s *Server) Close() error { return s.ln.Close() }

// SetWord 预置一个字设备的字。
func (s *Server) SetWord(device byte, addr int, v uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensure(device)
	s.word[device][addr] = v
}

// Word 读取一个字设备的字。
func (s *Server) Word(device byte, addr int) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.word[device][addr]
}

func (s *Server) ensure(device byte) {
	if s.word[device] == nil {
		s.word[device] = map[int]uint16{}
	}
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
	for {
		raw, err := readRequest(conn)
		if err != nil {
			if err != io.EOF {
				logger.Debug("inovancelink sim read", "err", err)
			}
			return
		}
		resp, ok := s.respond(raw)
		if !ok {
			continue
		}
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

// readRequest 从连接上按 RequestLen 聚出一整条请求帧。
func readRequest(conn net.Conn) ([]byte, error) {
	buf := make([]byte, 0, 32)
	for {
		if n, ok := ilcodec.RequestLen(buf); ok {
			return append([]byte(nil), buf[:n]...), nil
		}
		if len(buf) > 512 {
			return nil, fmt.Errorf("inovancelink sim: request over 512 bytes")
		}
		chunk := make([]byte, 1)
		if _, err := io.ReadFull(conn, chunk); err != nil {
			return nil, err
		}
		buf = append(buf, chunk[0])
	}
}

// respond 处理一条请求帧。false 表示不是给本从站的（不应答）。
func (s *Server) respond(raw []byte) ([]byte, bool) {
	req, err := ilcodec.ParseRequest(raw)
	if err != nil {
		return nil, false
	}
	if req.Station != s.station {
		return nil, false
	}
	dev, ok := ilcodec.Lookup(string(req.Device))
	if !ok || dev.Kind != ilcodec.KindWord {
		// 位设备（BR/BW）或未知设备：不应答（本从站只做字设备）。
		return nil, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	switch req.Cmd {
	case ilcodec.CmdReadWords:
		if req.Count < 1 || req.Count > ilcodec.MaxWords {
			out, _ := ilcodec.BuildResponse(req.Station, nil)
			return out, true
		}
		data := make([]byte, 0, req.Count*2)
		for i := 0; i < req.Count; i++ {
			v := s.word[req.Device][req.Addr+i]
			data = append(data, byte(v>>8), byte(v))
		}
		out, err := ilcodec.BuildResponse(req.Station, data)
		if err != nil {
			return nil, false
		}
		return out, true
	case ilcodec.CmdWriteWords:
		if req.Count < 1 || len(req.Data) != req.Count*2 {
			out, _ := ilcodec.BuildResponse(req.Station, nil)
			return out, true
		}
		s.ensure(req.Device)
		for i := 0; i < req.Count; i++ {
			s.word[req.Device][req.Addr+i] = uint16(req.Data[i*2])<<8 | uint16(req.Data[i*2+1])
		}
		out, err := ilcodec.BuildResponse(req.Station, nil)
		if err != nil {
			return nil, false
		}
		return out, true
	}
	return nil, false
}
