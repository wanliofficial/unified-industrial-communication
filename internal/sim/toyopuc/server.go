// Package toyopucsim 提供 TOYOPUC Computer Link 内置从站（TCP 回环）。
//
// 只实现基础区字读写字（0x1C/0x1D）与位读写（0x20/0x21）；扩展区、多点、
// 中继命令不做。
package toyopucsim

import (
	"encoding/binary"
	"io"
	"net"
	"sync"

	tpcodec "uic/internal/codec/toyopuc"
)

// Store 以线上地址（区基址 + 序号）为键保存字/位。
type Store struct {
	mu sync.Mutex
	m  map[uint16]uint16
}

// NewStore 返回空存储。
func NewStore() *Store { return &Store{m: map[uint16]uint16{}} }

// SetWord 写入连续字。
func (s *Store) SetWord(address int, vals ...uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range vals {
		s.m[uint16(address+i)] = v
	}
}

// SetBit 置位。
func (s *Store) SetBit(address int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v {
		s.m[uint16(address)] = 1
	} else {
		s.m[uint16(address)] = 0
	}
}

func (s *Store) get(address int) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[uint16(address)]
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

// ServeTCP 在 ln 上处理 TOYOPUC 请求。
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
		head := make([]byte, 4)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		length := int(binary.LittleEndian.Uint16(head[2:4]))
		if length < 1 || length > 0xFFFF {
			return
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		out, rc := answer(body[0], body[1:], st)
		if _, err := c.Write(tpcodec.BuildResponse(rc, body[0], out)); err != nil {
			return
		}
	}
}

func answer(cmd byte, data []byte, st *Store) ([]byte, byte) {
	switch cmd {
	case tpcodec.CmdWordRead:
		if len(data) < 4 {
			return nil, 0x25
		}
		addr := int(binary.LittleEndian.Uint16(data[0:2]))
		n := int(binary.LittleEndian.Uint16(data[2:4]))
		if n < 1 || n > tpcodec.MaxWords {
			return nil, 0x41
		}
		out := make([]byte, n*2)
		for i := 0; i < n; i++ {
			v := st.get(addr + i)
			binary.LittleEndian.PutUint16(out[i*2:], v)
		}
		return out, 0
	case tpcodec.CmdWordWrite:
		if len(data) < 4 || (len(data)-2)%2 != 0 {
			return nil, 0x25
		}
		addr := int(binary.LittleEndian.Uint16(data[0:2]))
		for i := 2; i+1 < len(data); i += 2 {
			v := binary.LittleEndian.Uint16(data[i:])
			st.SetWord(addr+(i-2)/2, v)
		}
		return nil, 0
	case tpcodec.CmdBitRead:
		if len(data) < 2 {
			return nil, 0x25
		}
		addr := int(binary.LittleEndian.Uint16(data[0:2]))
		if st.get(addr) != 0 {
			return []byte{1}, 0
		}
		return []byte{0}, 0
	case tpcodec.CmdBitWrite:
		if len(data) < 3 {
			return nil, 0x25
		}
		addr := int(binary.LittleEndian.Uint16(data[0:2]))
		st.SetBit(addr, data[2] != 0)
		return nil, 0
	}
	return nil, 0x23
}

// PopulateDemo 填充演示值：D0=1234、D1=42、M0=on。
func PopulateDemo(st *Store) {
	st.SetWord(0x1000, 1234)
	st.SetWord(0x1001, 42)
	st.SetBit(0x1800, true)
}
