// Package xgtsim 提供 LS XGT 内置从站（测试/演示用回环）。
//
// 只实现单块、单元素的读（0x54）与写（0x58）；连续块请求直接回「不支持」，
// 避免内置从站与真实 PLC 在数据长度字段的语义上装出同一个样子。
package xgtsim

import (
	"encoding/binary"
	"io"
	"net"
	"sync"

	xgtcodec "uic/internal/codec/xgt"
)

// Store 以变量名（%DW100）为键保存字节。
type Store struct {
	mu sync.Mutex
	m  map[string][]byte
}

// NewStore 返回空存储。
func NewStore() *Store { return &Store{m: map[string][]byte{}} }

// SetBytes 写入一段字节。
func (s *Store) SetBytes(addr string, data ...byte) {
	a, err := xgtcodec.NormalizeAddress(addr)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[a] = append([]byte(nil), data...)
}

// SetWord 写入连续 16 位字（小端）。
func (s *Store) SetWord(addr string, vals ...uint16) {
	a, err := xgtcodec.NormalizeAddress(addr)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	buf := make([]byte, len(vals)*2)
	for i, v := range vals {
		binary.LittleEndian.PutUint16(buf[i*2:], v)
	}
	s.m[a] = buf
}

// SetBool 写入一个位。
func (s *Store) SetBool(addr string, v bool) {
	b := byte(0)
	if v {
		b = 1
	}
	s.SetBytes(addr, b)
}

// Get 读取一段字节。
func (s *Store) Get(addr string) []byte {
	a, err := xgtcodec.NormalizeAddress(addr)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.m[a]...)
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

// ServeTCP 在 ln 上处理 XGT 请求。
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
		head := make([]byte, xgtcodec.HeaderLen)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		total, err := xgtcodec.FrameLen(head)
		if err != nil {
			return
		}
		raw := head
		if total > xgtcodec.HeaderLen {
			tail := make([]byte, total-xgtcodec.HeaderLen)
			if _, err := io.ReadFull(c, tail); err != nil {
				return
			}
			raw = append(raw, tail...)
		}
		req, err := xgtcodec.ParseRequest(raw)
		if err != nil {
			return
		}
		out, err := answer(req, st)
		if err != nil {
			return
		}
		if _, err := c.Write(out); err != nil {
			return
		}
	}
}

func answer(req xgtcodec.Request, st *Store) ([]byte, error) {
	switch req.Command {
	case xgtcodec.CmdRead:
		if req.DataType == xgtcodec.TypeContinue {
			return xgtcodec.BuildReply(req.Invoke, xgtcodec.CmdReadReply, req.DataType, 0x0001, nil)
		}
		n := sizeOf(req.DataType)
		data := st.Get(req.Address)
		if len(data) < n {
			data = append(data, make([]byte, n-len(data))...)
		}
		return xgtcodec.BuildReply(req.Invoke, xgtcodec.CmdReadReply, req.DataType, 0, data[:n])
	case xgtcodec.CmdWrite:
		st.SetBytes(req.Address, req.Data...)
		return xgtcodec.BuildReply(req.Invoke, xgtcodec.CmdWriteReply, req.DataType, 0, nil)
	}
	return xgtcodec.BuildReply(req.Invoke, xgtcodec.CmdWriteReply, req.DataType, 0x0001, nil)
}

func sizeOf(dt uint16) int {
	switch dt {
	case xgtcodec.TypeBit, xgtcodec.TypeByte:
		return 1
	case xgtcodec.TypeWord:
		return 2
	case xgtcodec.TypeDWord:
		return 4
	case xgtcodec.TypeLWord:
		return 8
	}
	return 1
}

// PopulateDemo 填充演示值：%DW0=1234、%DW1=42、%MX0=1。
func PopulateDemo(st *Store) {
	st.SetWord("%DW0", 1234)
	st.SetWord("%DW1", 42)
	st.SetBool("%MX0", true)
}
