// Package vigor 的丰炜 Vigor 内置从站（模拟 VS 系列 PLC）。
//
// 它提供字设备内存（D/SD/R/T/C 的当前值）与位设备内存（X/Y/M/S/SM），按 Vigor
// 帧响应读字/写字/读位/写位/位在寄存器写。用途与其它内置从站一致：无硬件时验证
// 主站链路、CI 回归、故障注入。
//
// 从站不另写一套帧解析——它用 codec 的 ParseRequest，与主站组帧共用同一份字段
// 布局，避免「主站自检通过、对接真 PLC 全错」的假绿。
package vigor

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"

	vigcodec "uic/internal/codec/vigor"
)

// Server 是 Vigor 从站。
type Server struct {
	ln      net.Listener
	station int

	mu   sync.Mutex
	word map[string]map[int]uint16 // 字设备：区名 → 号 → 值
	bit  map[string]map[int]bool   // 位设备：区名 → 号 → 值
}

// NewServer 在 addr 上监听，站号取 0。addr 为 "127.0.0.1:0" 自动分配端口。
func NewServer(addr string) (*Server, error) {
	return NewServerStation(addr, 0)
}

// NewServerStation 指定站号（0..254）。
func NewServerStation(addr string, station int) (*Server, error) {
	if station < 0 || station > 254 {
		return nil, fmt.Errorf("vigor sim: station %d out of 0..254", station)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, station: station,
		word: map[string]map[int]uint16{},
		bit:  map[string]map[int]bool{}}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。
func (s *Server) Close() error { return s.ln.Close() }

// SetWord 预置一个字设备的字（area 用区名，如 "d"；addr 是字号）。
func (s *Server) SetWord(area string, addr int, v uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.word[area] == nil {
		s.word[area] = map[int]uint16{}
	}
	s.word[area][addr] = v
}

// Word 读取一个字设备的字。
func (s *Server) Word(area string, addr int) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.word[area][addr]
}

// SetBit 预置一个位设备（整点位）。
func (s *Server) SetBit(area string, addr int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bit[area] == nil {
		s.bit[area] = map[int]bool{}
	}
	s.bit[area][addr] = v
}

// Bit 读取一个位设备。
func (s *Server) Bit(area string, addr int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bit[area][addr]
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
				logger.Debug("vigor sim read", "err", err)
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
		if n, ok := vigcodec.RequestLen(buf); ok {
			return append([]byte(nil), buf[:n]...), nil
		}
		if len(buf) > 512 {
			return nil, fmt.Errorf("vigor sim: request over 512 bytes")
		}
		chunk := make([]byte, 1)
		if _, err := io.ReadFull(conn, chunk); err != nil {
			return nil, err
		}
		buf = append(buf, chunk[0])
	}
}

// respond 处理一条请求帧。false 表示不应答（非本站/坏帧）。
func (s *Server) respond(raw []byte) ([]byte, bool) {
	req, err := vigcodec.ParseRequest(raw)
	if err != nil {
		return nil, false
	}
	if req.Station != s.station {
		return nil, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	area, addr, bit, kind := decodeDevice(req.Device)
	if area == "" {
		out, _ := vigcodec.BuildResponseErr(req.Station, 0x31, nil) // 无此元件
		return out, true
	}

	switch req.Cmd {
	case vigcodec.CmdReadWord:
		if req.Count < 1 || req.Count > vigcodec.MaxWords {
			out, _ := vigcodec.BuildResponseErr(req.Station, 0x06, nil)
			return out, true
		}
		data := make([]byte, 0, req.Count*2)
		for i := 0; i < req.Count; i++ {
			v := s.word[area][addr+i]
			data = append(data, byte(v>>8), byte(v))
		}
		out, err := vigcodec.BuildResponse(req.Station, data)
		if err != nil {
			return nil, false
		}
		return out, true

	case vigcodec.CmdWriteWord:
		if req.Count < 1 || len(req.Data) != req.Count*2 {
			out, _ := vigcodec.BuildResponseErr(req.Station, 0x04, nil)
			return out, true
		}
		if s.word[area] == nil {
			s.word[area] = map[int]uint16{}
		}
		for i := 0; i < req.Count; i++ {
			s.word[area][addr+i] = uint16(req.Data[i*2])<<8 | uint16(req.Data[i*2+1])
		}
		out, _ := vigcodec.BuildResponse(req.Station, nil)
		return out, true

	case vigcodec.CmdReadBit:
		if req.Count < 1 || req.Count > vigcodec.MaxBits {
			out, _ := vigcodec.BuildResponseErr(req.Station, 0x06, nil)
			return out, true
		}
		nBytes := (req.Count + 7) / 8
		bits := make([]byte, nBytes)
		for i := 0; i < req.Count; i++ {
			if s.bit[area][addr+i] {
				bits[i/8] |= 1 << uint(i%8)
			}
		}
		out, err := vigcodec.BuildResponse(req.Station, bits)
		if err != nil {
			return nil, false
		}
		return out, true

	case vigcodec.CmdWriteBit:
		on := len(req.Data) > 0 && req.Data[0]&0x01 != 0
		if kind == kindBitOnReg {
			// D.b/R.b：把位写进对应字设备的相应位（读字可反映）。
			if s.word[area] == nil {
				s.word[area] = map[int]uint16{}
			}
			v := s.word[area][addr]
			if on {
				v |= 1 << uint(bit)
			} else {
				v &^= 1 << uint(bit)
			}
			s.word[area][addr] = v
		} else {
			if s.bit[area] == nil {
				s.bit[area] = map[int]bool{}
			}
			s.bit[area][addr] = on
		}
		out, _ := vigcodec.BuildResponse(req.Station, nil)
		return out, true
	}
	out, _ := vigcodec.BuildResponseErr(req.Station, 0x31, nil)
	return out, true
}

const (
	kindBitmap = iota
	kindBitOnReg
)

// decodeDevice 把 4 字节元件码还原成（区名、点号、位号、种类）。
func decodeDevice(code [4]byte) (string, int, int, int) {
	switch code[0] {
	case 0xA0, 0xA1, 0xA2, 0xA8, 0xAC, 0xAD:
		return wordArea(code[0]), bcdAddr(code), 0, kindBitmap
	case 0x90, 0x91, 0x92, 0x93, 0x94:
		return bitArea(code[0]), bcdAddr(code), 0, kindBitmap
	case 0x95, 0x97:
		// D.b / R.b：code[1] 高 4 位 = 个位，低 4 位 = 位号；其余为地址高位。
		area := "d"
		if code[0] == 0x97 {
			area = "r"
		}
		bit := int(code[1] & 0x0F)
		ones := int(code[1] >> 4)
		tens := bcd(code[2]) % 100
		hundreds := bcd(code[2]) / 100
		thousands := bcd(code[3]) % 100
		tenThousands := bcd(code[3]) / 100
		addr := tenThousands*10000 + thousands*1000 + hundreds*100 + tens*10 + ones
		return area, addr, bit, kindBitOnReg
	}
	return "", 0, 0, kindBitmap
}

func wordArea(code byte) string {
	switch code {
	case 0xA0:
		return "d"
	case 0xA1:
		return "sd"
	case 0xA2:
		return "r"
	case 0xA8:
		return "t"
	case 0xAC, 0xAD:
		return "c"
	}
	return ""
}

func bitArea(code byte) string {
	switch code {
	case 0x90:
		return "x"
	case 0x91:
		return "y"
	case 0x92:
		return "m"
	case 0x93:
		return "s"
	case 0x94:
		return "sm"
	}
	return ""
}

// bcdAddr 从元件码第 2..4 字节还原倒序 BCD 点号（6 位十进制）。
func bcdAddr(code [4]byte) int {
	lo, mid, hi := bcd(code[1]), bcd(code[2]), bcd(code[3])
	return hi*10000 + mid*100 + lo
}

// bcd 把 BCD 字节解成十进制值。
func bcd(b byte) int {
	return int(b>>4)*10 + int(b&0x0F)
}
