// Package gesrtpsim 提供 GE SRTP 内置从站（测试/演示用回环）。
//
// 只实现短帧（56 字节）的 READ/WRITE_SMEM 与全零帧握手，数据区在 6 字节内。
// 它不是 Series 90 的完整仿真：不做扩展帧、故障表、强制表与多包应答。
package gesrtpsim

import (
	"encoding/binary"
	"io"
	"net"
	"sync"

	srtpcodec "uic/internal/codec/srtp"
)

// Store 是内置从站的寄存器存储（按 selector<<16|index 索引）。
type Store struct {
	mu sync.Mutex
	m  map[uint32]uint16
}

// NewStore 返回空存储。
func NewStore() *Store { return &Store{m: map[uint32]uint16{}} }

func key(selector byte, index uint16) uint32 {
	return uint32(selector)<<16 | uint32(index)
}

// SetWord 写入连续 n 个 16 位字。
func (s *Store) SetWord(selector byte, index uint16, vals ...uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range vals {
		s.m[uint32(key(selector, index+uint16(i)))] = v
	}
}

// SetBytes 写入连续字节（字节区每个索引一个字节）。
func (s *Store) SetBytes(selector byte, index uint16, vals ...byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range vals {
		s.m[key(selector, index+uint16(i))] = uint16(v)
	}
}

// Word 读一个 16 位字。
func (s *Store) Word(selector byte, index uint16) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[key(selector, index)]
}

// ListenAndServe 在 addr 上监听并返回 listener（便于测试拿到实际端口）。
func ListenAndServe(addr string, st *Store) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go ServeTCP(ln, st)
	return ln, nil
}

// ServeTCP 在 ln 上监听并处理 SRTP 请求。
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
		frame := make([]byte, srtpcodec.HeaderLen)
		if _, err := io.ReadFull(c, frame); err != nil {
			return
		}
		if srtpcodec.IsInitFrame(frame) {
			if _, err := c.Write(srtpcodec.InitReply()); err != nil {
				return
			}
			continue
		}
		req, err := srtpcodec.ParseRequest(frame)
		if err != nil {
			return
		}
		payload, status := answer(req, st)
		reply, err := srtpcodec.BuildReply(req.Seq, status, 0, payload)
		if err != nil {
			return
		}
		if _, err := c.Write(reply); err != nil {
			return
		}
	}
}

func answer(req srtpcodec.Request, st *Store) ([]byte, byte) {
	switch req.Service {
	case srtpcodec.ServiceRead:
		if req.Count == 0 {
			return nil, 0x03
		}
		elem := elemLen(req.Selector)
		n := int(req.Count) * elem
		if n > srtpcodec.InlinePayload {
			return nil, 0x03
		}
		out := make([]byte, n)
		switch elem {
		case 2:
			for i := 0; i < int(req.Count); i++ {
				v := st.Word(req.Selector, req.Index+uint16(i))
				binary.LittleEndian.PutUint16(out[i*2:], v)
			}
		default:
			for i := 0; i < n; i++ {
				out[i] = byte(st.Word(req.Selector, req.Index+uint16(i)))
			}
		}
		return out, 0
	case srtpcodec.ServiceWrite:
		elem := elemLen(req.Selector)
		if elem == 2 {
			if len(req.Payload) < int(req.Count)*2 {
				return nil, 0x03
			}
			for i := 0; i < int(req.Count); i++ {
				st.SetWord(req.Selector, req.Index+uint16(i), binary.LittleEndian.Uint16(req.Payload[i*2:]))
			}
			return nil, 0
		}
		if len(req.Payload) < int(req.Count) {
			return nil, 0x03
		}
		st.SetBytes(req.Selector, req.Index, req.Payload[:req.Count]...)
		return nil, 0
	}
	return nil, 0x01
}

// elemLen 返回一个元素的线上字节数：字区 2，位/字节区 1。
func elemLen(selector byte) int {
	switch selector {
	case srtpcodec.SelR, srtpcodec.SelAI, srtpcodec.SelAQ:
		return 2
	}
	return 1
}

// PopulateDemo 填充一组演示值：%R1=1234、%R2=42、%M1=1。
func PopulateDemo(st *Store) {
	st.SetWord(srtpcodec.SelR, 0, 1234, 42)
	st.SetBytes(srtpcodec.SelBitM, 0, 1)
}
