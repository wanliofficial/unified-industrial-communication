// Package ppisim 提供 S7-200 PPI 内置从站（TCP 回环）。
//
// 实现 SD1 探测/轮询、SD2 S7-Job 的 E5 确认与 AckData 应答；内存区按字节
// 数组保存。只做基础读写命令。
package ppisim

import (
	"encoding/binary"
	"io"
	"net"
	"sync"

	ppicodec "uic/internal/codec/ppi"
)

// Store 保存各区域的字节。
type Store struct {
	mu  sync.Mutex
	mem map[byte][]byte
	da  byte
}

// NewStore 返回空存储。da 是从站站号。
func NewStore(da byte) *Store {
	return &Store{mem: map[byte][]byte{}, da: da}
}

func (s *Store) area(code byte) []byte {
	b, ok := s.mem[code]
	if !ok {
		b = make([]byte, 0x10000)
		s.mem[code] = b
	}
	return b
}

// SetBytes 写入区域字节。
func (s *Store) SetBytes(code byte, offset int, data ...byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.area(code)
	copy(b[offset:], data)
}

// GetBytes 读取区域字节（测试用）。
func (s *Store) GetBytes(code byte, offset, n int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.area(code)
	return append([]byte(nil), b[offset:offset+n]...)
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

// ServeTCP 在 ln 上处理 PPI 帧。
func ServeTCP(ln net.Listener, st *Store) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go handle(c, st)
	}
}

type pending struct {
	pdu []byte
}

func handle(c net.Conn, st *Store) {
	defer c.Close()
	var pend *pending
	for {
		raw, err := readFrame(c)
		if err != nil {
			return
		}
		switch raw[0] {
		case ppicodec.SD1:
			da, sa, fc := raw[1], raw[2], raw[3]
			switch fc {
			case ppicodec.FCProbe:
				// 应答：10 SA DA 00 FCS 16
				out := ppicodec.BuildSD1(sa, da, 0x00)
				if _, err := c.Write(out); err != nil {
					return
				}
			case ppicodec.FCPoll:
				if pend == nil {
					continue
				}
				frame, err := ppicodec.BuildSD2(sa, da, ppicodec.FCReply, pend.pdu)
				if err != nil {
					return
				}
				pend = nil
				if _, err := c.Write(frame); err != nil {
					return
				}
			}
		case ppicodec.SD2:
			f, err := ppicodec.ParseSD2(raw)
			if err != nil || f.FC != ppicodec.FCJob {
				return
			}
			rep, ok := answer(f.PDU, st)
			if !ok {
				return
			}
			pend = &pending{pdu: rep}
			if _, err := c.Write([]byte{ppicodec.ACK}); err != nil {
				return
			}
		}
	}
}

func answer(pdu []byte, st *Store) ([]byte, bool) {
	if len(pdu) < 12 || pdu[0] != 0x32 {
		return nil, false
	}
	seqHi, seqLo := pdu[4], pdu[5]
	fn := pdu[10]
	paramLen := int(binary.BigEndian.Uint16(pdu[6:8]))
	if len(pdu) < 10+paramLen || paramLen < 12 {
		return nil, false
	}
	spec := pdu[12 : 10+paramLen]
	if len(spec) < 12 || spec[0] != 0x12 {
		return nil, false
	}
	transport := spec[3]
	count := int(binary.BigEndian.Uint16(spec[4:6]))
	area := spec[8]
	bitAddr := int(spec[9])<<16 | int(spec[10])<<8 | int(spec[11])

	st.mu.Lock()
	defer st.mu.Unlock()
	mem := st.area(area)

	switch fn {
	case 0x04: // read
		if count < 1 || count > 200 {
			return nil, false
		}
		var data []byte
		if transport == 0x01 { // bit
			data = make([]byte, count)
			for i := 0; i < count; i++ {
				bit := bitAddr + i
				byteIdx := bit / 8
				if byteIdx < len(mem) && mem[byteIdx]&(1<<uint(bit%8)) != 0 {
					data[i] = 1
				}
			}
		} else {
			off := bitAddr / 8
			if off < 0 || off+count > len(mem) {
				return nil, false
			}
			data = append([]byte(nil), mem[off:off+count]...)
		}
		bits := len(data) * 8
		if transport == 0x01 {
			bits = len(data)
		}
		if len(data)%2 != 0 {
			data = append(data, 0)
		}
		item := []byte{0xFF, 0x04, byte(bits >> 8), byte(bits)}
		item = append(item, data...)
		out := []byte{0x32, 0x01, 0x00, 0x00, seqHi, seqLo, 0x00, 0x02, 0x00, byte(len(item)), 0x04, 0x01}
		out[9] = byte(len(item))
		out = append(out, item...)
		return out, true
	case 0x05: // write
		dataStart := 10 + paramLen
		if len(pdu) < dataStart+4 {
			return nil, false
		}
		item := pdu[dataStart:]
		bits := int(binary.BigEndian.Uint16(item[2:4]))
		isBit := transport == 0x01 || transport == 0x03
		n := (bits + 7) / 8
		if isBit {
			n = bits
		}
		if len(item) < 4+n {
			return nil, false
		}
		payload := item[4 : 4+n]
		if isBit {
			for i := 0; i < n; i++ {
				bit := bitAddr + i
				byteIdx := bit / 8
				if payload[i] != 0 {
					mem[byteIdx] |= 1 << uint(bit%8)
				} else {
					mem[byteIdx] &^= 1 << uint(bit%8)
				}
			}
		} else {
			off := bitAddr / 8
			copy(mem[off:], payload)
		}
		return []byte{0x32, 0x01, 0x00, 0x00, seqHi, seqLo, 0x00, 0x02, 0x00, 0x01, 0x05, 0x01, 0xFF}, true
	}
	return nil, false
}

func readFrame(c net.Conn) ([]byte, error) {
	buf := make([]byte, 0, 64)
	one := make([]byte, 1)
	for len(buf) < 300 {
		if _, err := io.ReadFull(c, one); err != nil {
			return nil, err
		}
		buf = append(buf, one[0])
		if n, ok := ppicodec.FrameLen(buf); ok {
			if len(buf) < n {
				rest := make([]byte, n-len(buf))
				if _, err := io.ReadFull(c, rest); err != nil {
					return nil, err
				}
				buf = append(buf, rest...)
			}
			return buf[:n], nil
		}
	}
	return nil, io.ErrUnexpectedEOF
}

// PopulateDemo 填充演示值：M0.0=on、V0=1234、V2=42。
func PopulateDemo(st *Store) {
	st.SetBytes(ppicodec.AreaM, 0, 0x01)
	st.SetBytes(ppicodec.AreaV, 0, 0xD2, 0x04, 0x2A, 0x00)
}
