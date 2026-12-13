// Package hostlinkcsim 提供 Omron Host Link C-mode 内置从站（TCP/串口回环）。
//
// 只实现字区 RR/RL/RH/RD/RJ/RC 与写命令，以及 RG 完成标志；EM 区、多帧、
// 位写不做。
package hostlinkcsim

import (
	"io"
	"net"
	"strings"
	"sync"

	hlcodec "uic/internal/codec/hostlink"
)

// Store 以「命令码 << 16 | 起始地址」为键保存字。
type Store struct {
	mu sync.Mutex
	m  map[uint32]uint16
}

// NewStore 返回空存储。
func NewStore() *Store { return &Store{m: map[uint32]uint16{}} }

func key(code string, addr int) uint32 {
	c := uint32(code[0])<<24 | uint32(code[1])<<16
	return c | uint32(addr)&0xFFFF
}

// SetWord 写入连续字（读命令码，如 RD）。
func (s *Store) SetWord(code string, begin int, vals ...uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range vals {
		s.m[key(strings.ToUpper(code), begin+i)] = v
	}
}

// SetBit 写一个位（读命令码，如 RD）。
func (s *Store) SetBit(code string, begin, bit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(strings.ToUpper(code), begin)
	v := s.m[k]
	s.m[k] = v | 1<<uint(bit)
}

func (s *Store) get(code string, addr int) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[key(strings.ToUpper(code), addr)]
}

// ListenAndServe 监听并返回 listener。
func ListenAndServe(addr string, st *Store) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go ServeTCP(ln, st)
	return ln, nil
}

// ServeTCP 在 ln 上处理 C-mode 帧。
func ServeTCP(ln net.Listener, st *Store) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go handle(c, st)
	}
}

func handle(c net.Conn, st *Store) {
	defer c.Close()
	for {
		raw, err := readFrame(c)
		if err != nil {
			return
		}
		req, err := hlcodec.ParseCRequest(raw)
		if err != nil {
			return
		}
		out, end := answer(req, st)
		frame, err := hlcodec.BuildCResponse(req.Unit, req.Code, end, out)
		if err != nil {
			return
		}
		if _, err := c.Write(frame); err != nil {
			return
		}
	}
}

func answer(req hlcodec.CRequest, st *Store) ([]byte, byte) {
	switch req.Code {
	case "RR", "RL", "RH", "RD", "RJ", "RC":
		out := make([]byte, 0, req.Count*2)
		for i := 0; i < req.Count; i++ {
			v := st.get(req.Code, req.Begin+i)
			out = append(out, byte(v), byte(v>>8))
		}
		return out, 0
	case "RG":
		out := make([]byte, 0, req.Count*2)
		for i := 0; i < req.Count; i++ {
			v := st.get(req.Code, req.Begin+i)
			out = append(out, byte(v), byte(v>>8))
		}
		return out, 0
	case "WR", "WL", "WH", "WD", "WJ", "WC":
		readCode := codeForWrite(req.Code)
		for i := 0; i*2+1 < len(req.Data); i++ {
			v := uint16(req.Data[i*2]) | uint16(req.Data[i*2+1])<<8
			st.SetWord(readCode, req.Begin+i, v)
		}
		return nil, 0
	}
	return nil, 0x16
}

func codeForWrite(code string) string {
	switch code {
	case "WR":
		return "RR"
	case "WL":
		return "RL"
	case "WH":
		return "RH"
	case "WD":
		return "RD"
	case "WJ":
		return "RJ"
	case "WC":
		return "RC"
	}
	return code
}

func readFrame(c net.Conn) ([]byte, error) {
	buf := make([]byte, 0, 64)
	prevStar := false
	one := make([]byte, 1)
	for len(buf) < hlcodec.MaxFrame {
		if _, err := io.ReadFull(c, one); err != nil {
			return nil, err
		}
		buf = append(buf, one[0])
		if one[0] == '\r' && prevStar {
			return buf, nil
		}
		prevStar = one[0] == '*'
	}
	return nil, io.ErrUnexpectedEOF
}

// PopulateDemo 填充演示值：DM0=1234、DM1=0x0004、AR0=7。
func PopulateDemo(st *Store) {
	st.SetWord("RD", 0, 1234, 0x0004)
	st.SetWord("RJ", 0, 7)
}
