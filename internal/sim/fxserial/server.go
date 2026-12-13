// Package fxserialsim 提供 FX 编程口只读内置从站（TCP 回环）。
//
// 只实现 D 寄存器读（命令 '0'）；不实现写与位设备。
package fxserialsim

import (
	"io"
	"net"
	"sync"

	fxcodec "uic/internal/codec/fxserial"
)

// Store 以 D 寄存器号为键保存字。
type Store struct {
	mu sync.Mutex
	m  map[int]uint16
}

// NewStore 返回空存储。
func NewStore() *Store { return &Store{m: map[int]uint16{}} }

// SetD 写入连续 D 寄存器。
func (s *Store) SetD(begin int, vals ...uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range vals {
		s.m[begin+i] = v
	}
}

func (s *Store) get(reg int) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[reg]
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

// ServeTCP 在 ln 上处理 FX 帧。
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
		req, err := fxcodec.ParseRequest(raw)
		if err != nil {
			return
		}
		if req.Address < fxcodec.DBase {
			_, _ = c.Write([]byte{fxcodec.NAK})
			continue
		}
		reg := int(req.Address-fxcodec.DBase) / 2
		data := make([]byte, req.Bytes)
		for i := 0; i+1 < req.Bytes; i += 2 {
			v := st.get(reg + i/2)
			data[i], data[i+1] = byte(v), byte(v>>8)
		}
		if req.Bytes%2 == 1 {
			data[req.Bytes-1] = byte(st.get(reg + req.Bytes/2))
		}
		if _, err := c.Write(fxcodec.BuildResponse(data)); err != nil {
			return
		}
	}
}

func readFrame(c net.Conn) ([]byte, error) {
	buf := make([]byte, 0, 32)
	one := make([]byte, 1)
	for len(buf) < 256 {
		if _, err := io.ReadFull(c, one); err != nil {
			return nil, err
		}
		buf = append(buf, one[0])
		if one[0] == fxcodec.ETX && len(buf) >= 4 {
			tail := make([]byte, 2)
			if _, err := io.ReadFull(c, tail); err != nil {
				return nil, err
			}
			return append(buf, tail...), nil
		}
	}
	return nil, io.ErrUnexpectedEOF
}

// PopulateDemo 填充演示值：D0=1234、D1=42、D2..D3=float32 25.5（低字在前）。
func PopulateDemo(st *Store) {
	st.SetD(0, 1234, 42)
	bits := uint32(0x41CC0000) // 25.5
	st.SetD(2, uint16(bits&0xFFFF), uint16(bits>>16))
}
