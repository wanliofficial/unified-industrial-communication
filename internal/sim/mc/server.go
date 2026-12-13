// Package mc 实现三菱 MC 3E 帧的内置从站（模拟 PLC）。
//
// 它提供一块「字软元件 + 位软元件」的内存表，按 3E 帧响应读写请求。用途与
// 其它内置从站一致：没有硬件时验证主站链路、CI 回归、故障注入。
//
// 内存模型刻意简单：每个区一个 map，键是起始编号。位区按位寻址，字区按
// 字寻址。访问未配置的编号返回 0（真实 PLC 多数区也如此，读未定义寄存器
// 得到 0 而不是错误），写则落表。越界（超出区容量）返回 0xC054。
package mc

import (
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"

	mccodec "uic/internal/codec/mc"
)

// Server 是 MC 3E 从站。
type Server struct {
	ln net.Listener

	mu   sync.Mutex
	word map[string][]uint16 // 字区：按起始编号索引的字
	bit  map[string][]bool   // 位区：按起始编号索引的位
}

// NewServer 在 addr 上监听。addr 为 "127.0.0.1:0" 时由系统自动分配端口。
func NewServer(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:   ln,
		word: map[string][]uint16{},
		bit:  map[string][]bool{},
	}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。已建立的连接会在下一次读写时因对端关闭而退出。
func (s *Server) Close() error { return s.ln.Close() }

// SetWord 预置一个字软元件的值（测试与演示用）。
func (s *Server) SetWord(area string, index int, v uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	buf := ensureWord(s.word, normalizeArea(area), index+1)
	buf[index] = v
}

// Word 读取一个字软元件的当前值（测试/演示用）。
func (s *Server) Word(area string, index int) uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	buf, ok := s.word[normalizeArea(area)]
	if !ok || index < 0 || index >= len(buf) {
		return 0
	}
	return buf[index]
}

// SetBit 预置一个位软元件。
func (s *Server) SetBit(area string, index int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	buf := ensureBit(s.bit, normalizeArea(area), index+1)
	buf[index] = v
}

func normalizeArea(area string) string { return strings.ToLower(area) }

// handleWrite1E：1E 只有字写；位区的数据是「整字」载荷，按位拆开落表。
func (s *Server) handleWrite1E(r request, dev mccodec.Device) []byte {
	head, points, data := r.head, r.points, r.data
	if head < 0 || points <= 0 || points > mccodec.Max1EWords || len(data) != points*2 {
		return buildResponse(r, 0x0058, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if dev.Bit {
		base := head * 16
		buf := ensureBit(s.bit, dev.AreaKey(), base+points*16)
		for w := 0; w < points; w++ {
			word := binary.LittleEndian.Uint16(data[w*2:])
			for b := 0; b < 16; b++ {
				buf[base+w*16+b] = word&(1<<uint(b)) != 0
			}
		}
		return buildResponse(r, 0x0000, nil)
	}
	buf := ensureWord(s.word, dev.AreaKey(), head+points)
	for i := 0; i < points; i++ {
		buf[head+i] = binary.LittleEndian.Uint16(data[i*2:])
	}
	return buildResponse(r, 0x0000, nil)
}

func ensureWord(m map[string][]uint16, area string, n int) []uint16 {
	buf, ok := m[area]
	if !ok {
		buf = make([]uint16, n)
		m[area] = buf
		return buf
	}
	if len(buf) < n {
		grown := make([]uint16, n)
		copy(grown, buf)
		m[area] = grown
		buf = grown
	}
	return buf
}

func ensureBit(m map[string][]bool, area string, n int) []bool {
	buf, ok := m[area]
	if !ok {
		buf = make([]bool, n)
		m[area] = buf
		return buf
	}
	if len(buf) < n {
		grown := make([]bool, n)
		copy(grown, buf)
		m[area] = grown
		buf = grown
	}
	return buf
}

// serve 接受连接并各自服务。MC 3E 是「一问一答」的半双工协议，但 TCP 允许多
// 连接；每个连接独立缓冲。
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
		req, err := readRequest(conn)
		if err != nil {
			if err != io.EOF {
				logger.Debug("mc sim read", "err", err)
			}
			return
		}
		resp := s.respond(req)
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

// respond 处理一个请求并返回**同帧**应答。
func (s *Server) respond(r request) []byte {
	var dev mccodec.Device
	var ok bool
	if r.is1E() {
		dev, ok = mccodec.ByCode1E(r.code1E)
	} else {
		dev, ok = mccodec.ByCode(r.code)
	}
	if !ok {
		return buildResponse(r, 0xC056, nil) // 设备不支持
	}
	if r.cmd == mccodec.CommandRead {
		return s.handleRead(r, dev)
	}
	if r.cmd == mccodec.CommandWrite {
		return s.handleWrite(r, dev)
	}
	return buildResponse(r, 0xC050, nil) // 命令不支持
}

func (s *Server) handleRead(r request, dev mccodec.Device) []byte {
	head, points := r.head, r.points
	if r.is1E() {
		return s.handleRead1E(r, dev)
	}
	limit := 7168
	if !dev.Bit {
		limit = 960
	}
	if head < 0 || points <= 0 || head+points > limit {
		return buildResponse(r, 0xC054, nil) // 起始+点数越界
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if dev.Bit {
		buf := ensureBit(s.bit, dev.AreaKey(), head+points)
		bits := buf[head : head+points]
		return buildResponse(r, 0x0000, mccodec.PackBits(bits))
	}
	buf := ensureWord(s.word, dev.AreaKey(), head+points)
	words := buf[head : head+points]
	out := make([]byte, points*2)
	for i, w := range words {
		mccodec.PutWord(out[i*2:], w)
	}
	return buildResponse(r, 0x0000, out)
}

// handleRead1E：1E 只有字读，位区按「16 位一字」打包返回。
func (s *Server) handleRead1E(r request, dev mccodec.Device) []byte {
	head, points := r.head, r.points
	if head < 0 || points <= 0 || points > mccodec.Max1EWords {
		return buildResponse(r, 0x0054, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]byte, points*2)
	if dev.Bit {
		base := head * 16
		buf := ensureBit(s.bit, dev.AreaKey(), base+points*16)
		for w := 0; w < points; w++ {
			var word uint16
			for b := 0; b < 16; b++ {
				if buf[base+w*16+b] {
					word |= 1 << uint(b)
				}
			}
			mccodec.PutWord(out[w*2:], word)
		}
		return buildResponse(r, 0x0000, out)
	}
	buf := ensureWord(s.word, dev.AreaKey(), head+points)
	for i := 0; i < points; i++ {
		mccodec.PutWord(out[i*2:], buf[head+i])
	}
	return buildResponse(r, 0x0000, out)
}

func (s *Server) handleWrite(r request, dev mccodec.Device) []byte {
	head, points, sub, data := r.head, r.points, r.sub, r.data
	if r.is1E() {
		return s.handleWrite1E(r, dev)
	}
	limit := 7168
	if !dev.Bit {
		limit = 960
	}
	if head < 0 || points <= 0 || head+points > limit {
		return buildResponse(r, 0xC054, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if dev.Bit {
		if sub != mccodec.SubcommandBit || len(data) != (points+7)/8 {
			return buildResponse(r, 0xC058, nil)
		}
		buf := ensureBit(s.bit, dev.AreaKey(), head+points)
		bits := mccodec.UnpackBits(data, points)
		copy(buf[head:head+points], bits)
		return buildResponse(r, 0x0000, nil)
	}
	if sub != mccodec.SubcommandWord || len(data) != points*2 {
		return buildResponse(r, 0xC058, nil)
	}
	buf := ensureWord(s.word, dev.AreaKey(), head+points)
	for i := 0; i < points; i++ {
		buf[head+i] = binary.LittleEndian.Uint16(data[i*2:])
	}
	return buildResponse(r, 0x0000, nil)
}
