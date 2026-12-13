// Package dl698sim 提供 DL/T 698.45 内置从站（TCP，无安全，只读）。
//
// 只实现登录取信、建连取信与 GET-Request-Normal；分帧、SET/ACTION、安全层
// 不做。数值以 A-XDR 编码后的字节存入，从站不解释语义。
package dl698sim

import (
	"encoding/binary"
	"io"
	"net"
	"sync"

	dl698 "uic/internal/codec/dl698"
)

// Store 以 OAD（8 位十六进制）为键保存 A-XDR Data 字节。
type Store struct {
	mu sync.Mutex
	m  map[string][]byte
}

// NewStore 返回空存储。
func NewStore() *Store { return &Store{m: map[string][]byte{}} }

// SetData 写入一个对象的 A-XDR Data（含 tag）。
func (s *Store) SetData(oad string, data ...byte) {
	o, err := dl698.ParseOAD(oad)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[o.String()] = append([]byte(nil), data...)
}

// SetLongUnsigned 写入一个 long-unsigned（tag 18）。
func (s *Store) SetLongUnsigned(oad string, v uint16) {
	s.SetData(oad, dl698.TagLongUnsigned, byte(v>>8), byte(v))
}

// SetDoubleLong 写入一个 double-long（tag 5）。
func (s *Store) SetDoubleLong(oad string, v int32) {
	s.SetData(oad, dl698.TagDoubleLong, byte(uint32(v)>>24), byte(uint32(v)>>16), byte(uint32(v)>>8), byte(v))
}

// SetOctetString 写入 octet-string。
func (s *Store) SetOctetString(oad string, b []byte) {
	data := append([]byte{dl698.TagOctetString, byte(len(b))}, b...)
	s.SetData(oad, data...)
}

// SetArrayLongUnsigned 写入 array of long-unsigned。
func (s *Store) SetArrayLongUnsigned(oad string, vals ...uint16) {
	data := []byte{dl698.TagArray, byte(len(vals))}
	for _, v := range vals {
		data = append(data, dl698.TagLongUnsigned, byte(v>>8), byte(v))
	}
	s.SetData(oad, data...)
}

func (s *Store) get(oad string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.m[oad]...)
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

// ServeTCP 在 ln 上处理 698 帧。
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
		head := make([]byte, 3)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		if head[0] != dl698.Start {
			return
		}
		l := int(binary.LittleEndian.Uint16(head[1:3]))
		if l < 8 || l > 4096 {
			return
		}
		tail := make([]byte, l-1)
		if _, err := io.ReadFull(c, tail); err != nil {
			return
		}
		raw := append(head, tail...)
		f, err := dl698.ParseFrame(raw)
		if err != nil {
			return
		}
		out, err := answer(f.APDU, st)
		if err != nil {
			return
		}
		frame, err := dl698.BuildFrame(dl698.Frame{Control: 0x01 | (f.Control & 0x06), SA: f.SA, AddrType: f.AddrType, CA: f.CA, APDU: out})
		if err != nil {
			return
		}
		if _, err := c.Write(frame); err != nil {
			return
		}
	}
}

func answer(apdu []byte, st *Store) ([]byte, error) {
	if len(apdu) < 2 {
		return nil, io.ErrUnexpectedEOF
	}
	switch apdu[0] {
	case 0x01: // LINK-Request
		piid := apdu[1]
		return []byte{0x81, piid, 0x80, 0x00}, nil
	case 0x02: // CONNECT-Request
		piid := apdu[1]
		out := []byte{0x82, piid}
		out = append(out, make([]byte, 32)...) // 厂商版本信息
		out = append(out, 0x00, 0x10)
		out = append(out, repeat(0xFF, 8)...)
		out = append(out, repeat(0xFF, 16)...)
		out = append(out, 0x04, 0x00, 0x04, 0x00, 0x01, 0x04, 0x00)
		out = append(out, 0x00, 0x00, 0x00, 0x64)
		out = append(out, 0x00, 0x00, 0x00, 0x00)
		return out, nil
	case 0x05: // GET-Request
		if apdu[1] != 0x01 || len(apdu) < 8 {
			return []byte{0x85, 0x05, apdu[1]}, nil
		}
		oad := dl698.OAD{OI: binary.BigEndian.Uint16(apdu[3:5]), Attr: apdu[5], Index: apdu[6]}
		data := st.get(oad.String())
		if len(data) == 0 {
			return []byte{0x85, 0x01, apdu[2], apdu[3], apdu[4], apdu[5], apdu[6], 0x00, 0x00}, nil
		}
		out := []byte{0x85, 0x01, apdu[2], apdu[3], apdu[4], apdu[5], apdu[6]}
		out = append(out, data...)
		out = append(out, 0x00, 0x00)
		return out, nil
	}
	return nil, io.ErrUnexpectedEOF
}

func repeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

// PopulateDemo 填充演示值：通信地址 40010200、三相电压 20000200、
// 正向有功总 20010200。
func PopulateDemo(st *Store) {
	st.SetOctetString("40010200", []byte("123456789012"))
	st.SetArrayLongUnsigned("20000200", 2413, 2413, 2413)
	st.SetDoubleLong("20010200", 12345678)
}
