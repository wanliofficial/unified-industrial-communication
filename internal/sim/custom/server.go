// Package custom 是「配置式原始帧」的演示从站：一台虚构的私有设备。
//
// ============================ 诚实边界 ============================
//
// 这里**没有**任何厂商规范可言——`custom` 驱动的意义就是「协议由用户用模板
// 定义」，因此本从站实现的是 `examples/custom.json` 里那份**示例帧**：
//
//	读：AA 01 {addr:2} {count:2} {crc16:2}   →  AA 01 00 {count} {data} {crc16}
//	写：AA 02 {addr:2} {data:2}   {crc16:2}   →  （不应答）
//
// 另有一套**长度前缀**应答（FramingLengthPrefixed），用于演示驱动的变长定界：
//
//	读：AA 01 {addr:2} {count:2} {crc16:2}   →  AA 01 {len:2 BE} {data:len} {crc16}
//
// 两套共用同一份请求帧与同一块内存，只有应答的定界方式不同——这正是
// `responseLengthAt` 那一组配置在现实中的样子：协议是同一家的，某一代产品
// 换成了带长度字段的应答。
//
// 它的用途只有两个：让示例配置在没有真实设备时能跑起来，以及给 CI 一个
// 可控的对端。**它不是任何真实设备的证据**——真实设备必须用 `customread -raw`
// 对着抓包逐字节核对模板与 responseSkip。
package custom

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"

	customcodec "uic/internal/codec/custom"
)

// 示例帧的常量。与 examples/custom.json 的模板一一对应。
const (
	cmdRead  = 0x01
	cmdWrite = 0x02
	// headerLen 是「AA + 命令 + 地址」的长度；之后读命令跟 2 字节数量、
	// 写命令跟 2 字节数据，再各自跟 2 字节 CRC。
	headerLen = 4
	tailLen   = 4
)

// Framing 是应答的定界方式。
type Framing int

const (
	// FramingFixed 是定长应答：AA 01 00 {count} {data} {crc16}，长度由请求决定。
	FramingFixed Framing = iota
	// FramingLengthPrefixed 是长度前缀应答：AA 01 {len:2 BE} {data:len} {crc16}。
	// 长度字段只数数据字节，不含尾部 CRC——对应驱动里 responseLengthBias=2。
	FramingLengthPrefixed
)

// Server 是演示从站。
type Server struct {
	ln      net.Listener
	framing Framing
	mu      sync.Mutex
	mem     []byte
}

// NewServer 在 addr 上监听，使用定长应答。addr 为 "127.0.0.1:0" 自动分配端口。
func NewServer(addr string) (*Server, error) { return newServer(addr, FramingFixed) }

// NewLengthPrefixedServer 与 NewServer 相同，但应答带 2 字节长度前缀。
func NewLengthPrefixedServer(addr string) (*Server, error) {
	return newServer(addr, FramingLengthPrefixed)
}

func newServer(addr string, framing Framing) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, framing: framing, mem: make([]byte, 4096)}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。
func (s *Server) Close() error { return s.ln.Close() }

// Set 把 bytes 写进数据区的 off 处。
func (s *Server) Set(off int, b ...byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if off < 0 || off+len(b) > len(s.mem) {
		return
	}
	copy(s.mem[off:], b)
}

// Bytes 读数据区的一段。
func (s *Server) Bytes(off, n int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if off < 0 || n < 0 || off+n > len(s.mem) {
		return nil
	}
	return append([]byte(nil), s.mem[off:off+n]...)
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
	r := bufio.NewReader(conn)
	for {
		req, err := readRequest(r)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				logger.Debug("custom sim read", "err", err)
			}
			return
		}
		resp, ok := s.respond(req)
		if !ok || resp == nil {
			continue
		}
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

type request struct {
	cmd    byte
	addr   int
	count  int
	data   []byte
	hasCRC bool
}

// readRequest 按示例帧的形状聚出一条请求。
//
// 请求帧长固定（4 + 4），两种应答形态共用它；变长只发生在**应答**方向，
// 这也是私有设备最常见的形态（主站知道要读几个，从站回多少要看情况）。
func readRequest(r *bufio.Reader) (request, error) {
	head := make([]byte, headerLen)
	if _, err := io.ReadFull(r, head); err != nil {
		return request{}, err
	}
	if head[0] != 0xAA {
		return request{}, errors.New("custom sim: bad sync byte")
	}
	tail := make([]byte, tailLen)
	if _, err := io.ReadFull(r, tail); err != nil {
		return request{}, err
	}
	req := request{cmd: head[1], addr: int(binary.BigEndian.Uint16(head[2:4]))}
	// 校验 CRC 只用于判定「这条帧本身是否完整」，不对内容做任何解释。
	want := customcodec.CRC16Modbus(append(append([]byte(nil), head...), tail[:2]...))
	req.hasCRC = binary.LittleEndian.Uint16(tail[2:]) == want
	switch req.cmd {
	case cmdRead:
		req.count = int(binary.BigEndian.Uint16(tail[0:2]))
	case cmdWrite:
		req.data = tail[0:2]
	}
	return req, nil
}

// respond 处理一条请求，返回应答（写命令返回 nil 表示不应答）。
func (s *Server) respond(req request) ([]byte, bool) {
	if !req.hasCRC {
		// CRC 错就沉默：真实私有设备对坏帧的典型反应就是不回，而不是回一个
		// 错误码。沉默会让主站超时，这正是「模板算错 CRC 覆盖范围」在现场
		// 表现出的现象——本从站保留这个行为，方便用它复现该故障。
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.cmd {
	case cmdRead:
		if req.addr < 0 || req.count < 0 || req.addr+req.count > len(s.mem) {
			return nil, false
		}
		var out []byte
		if s.framing == FramingLengthPrefixed {
			out = []byte{0xAA, cmdRead, byte(req.count >> 8), byte(req.count)}
		} else {
			out = []byte{0xAA, cmdRead, 0, byte(req.count)}
		}
		out = append(out, s.mem[req.addr:req.addr+req.count]...)
		crc := customcodec.CRC16Modbus(out)
		out = append(out, byte(crc), byte(crc>>8))
		return out, true
	case cmdWrite:
		if req.addr < 0 || req.addr+2 > len(s.mem) {
			return nil, false
		}
		copy(s.mem[req.addr:], req.data)
		return nil, true // 示例帧的写命令不应答（writeResponse=0）
	}
	return nil, false
}
