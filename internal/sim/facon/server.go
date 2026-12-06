// Package facon 实现永宏 FACON 的内置从站（模拟 PLC）。
//
// 它提供一块「位区（按点号）+ 字区（按字号）」的内存表，按 FACON 帧响应
// 读写请求。用途与其它内置从站一致：没有硬件时验证主站链路、CI 回归、
// 故障注入。
//
// 语义必须与主站完全对称：
//
//   - 位区（x/y/m/s/t/c）按点号存储，一个点号一个 bool；命令 44/45 直接按点
//     读写；
//   - 字区（d/r/rt/rc/f）按字号存储 16 位字；命令 46/47 按字读写；
//   - 位区按字读写（命令 46/47 带 W 前缀）时，一个字号 = 16 个连续接点打包
//     成的位图：第 n 位 = 点号 addr*16+n。
//
// 为什么不另写一套帧解析：主站与从站若各自实现「LRC 含 STX」「计数在地址
// 之前」「字高字节在前」这些细节，迟早漂移。漂移的表现是「主站自检通过、
// 对接真 PLC 全错」——最坏的一种假绿。因此这里复用 codec/facon 的解析与
// 组帧。
package facon

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"

	faconcodec "uic/internal/codec/facon"
)

// Server 是 FACON 从站。
type Server struct {
	ln net.Listener

	// station 是本从站应答的站号。收到其它站号的请求一律不应答。
	station faconcodec.Station

	mu   sync.Mutex
	word map[string]map[int]uint16 // 字区：区名 → 字号 → 值
	bit  map[string]map[int]bool   // 位区：区名 → 点号 → 值
}

// NewServer 在 addr 上监听，站号取 1。addr 为 "127.0.0.1:0" 时由系统
// 自动分配端口。
func NewServer(addr string) (*Server, error) {
	return NewServerStation(addr, 1)
}

// NewServerStation 指定站号。
func NewServerStation(addr string, station int) (*Server, error) {
	st := faconcodec.Station(station)
	if err := st.Validate(); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:      ln,
		station: st,
		word:    map[string]map[int]uint16{},
		bit:     map[string]map[int]bool{},
	}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。
func (s *Server) Close() error { return s.ln.Close() }

// SetWord 预置一个字区的值。
func (s *Server) SetWord(area string, addr int, v uint16) {
	a, ok := faconcodec.Lookup(area)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Kind != faconcodec.KindWord {
		return
	}
	s.ensureWord(a.Key)
	s.word[a.Key][addr] = v
}

// Word 读取一个字区的值。
func (s *Server) Word(area string, addr int) uint16 {
	a, ok := faconcodec.Lookup(area)
	if !ok {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Kind != faconcodec.KindWord {
		return 0
	}
	return s.word[a.Key][addr]
}

// SetBit 预置一个位区的点。
func (s *Server) SetBit(area string, point int, v bool) {
	a, ok := faconcodec.Lookup(area)
	if !ok || a.Kind != faconcodec.KindBit {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureBit(a.Key)
	s.bit[a.Key][point] = v
}

// Bit 读取一个位区的点。
func (s *Server) Bit(area string, point int) bool {
	a, ok := faconcodec.Lookup(area)
	if !ok || a.Kind != faconcodec.KindBit {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bit[a.Key][point]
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
	rd := faconcodec.NewReader(&tcpStream{conn: conn})
	for {
		raw, err := rd.Next()
		if err != nil {
			if err != io.EOF {
				logger.Debug("facon sim read", "err", err)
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

// tcpStream 把 net.Conn 适配成 transport.Stream，供 faconcodec.Reader 使用。
type tcpStream struct {
	conn net.Conn
}

func (t *tcpStream) Write(p []byte) error {
	_, err := t.conn.Write(p)
	return err
}

func (t *tcpStream) ReadFull(n int) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(t.conn, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (t *tcpStream) Close() error { return t.conn.Close() }

// respond 处理一条请求帧。第二个返回值为 false 表示「这条请求不是给本
// 从站的」或「广播，不应答」。
func (s *Server) respond(raw []byte) ([]byte, bool) {
	req, err := faconcodec.ParseRequest(raw)
	if err != nil {
		// 帧不可解析：尽量取出站号回一个格式错；取不出只能沉默。
		st, perr := parseStationOf(raw)
		if perr != nil || st != s.station {
			return nil, false
		}
		out, berr := faconcodec.BuildErrorResponse(st, commandOf(raw), '4')
		if berr != nil {
			return nil, false
		}
		return out, true
	}
	if req.Station != s.station {
		return nil, false
	}

	s.mu.Lock()
	data, code := s.execute(req)
	s.mu.Unlock()

	var (
		out    []byte
		buildE error
	)
	if code != '0' {
		out, buildE = faconcodec.BuildErrorResponse(req.Station, req.Cmd, code)
	} else {
		out, buildE = faconcodec.BuildResponse(req.Station, req.Cmd, data)
	}
	if buildE != nil {
		return nil, false
	}
	return out, true
}

// execute 执行一条已解析的请求，返回应答数据段与错误码（'0' 表示成功）。
// 调用方持有 s.mu。
func (s *Server) execute(req faconcodec.Request) (string, byte) {
	switch req.Cmd {
	case faconcodec.CmdReadBits:
		if len(req.Data) < 2 {
			return "", '2'
		}
		count, err := faconcodec.ParseCount(req.Data[:2])
		if err != nil {
			return "", '2'
		}
		if count == 0 {
			count = faconcodec.MaxBits
		}
		if count < 1 || count > faconcodec.MaxBits || len(req.Data) < 7 {
			return "", '2'
		}
		area, start, err := faconcodec.ParseBitAddress(req.Data[2:7])
		if err != nil || area.Kind != faconcodec.KindBit {
			return "", 'A'
		}
		bits, ok := s.readBits(area, start, count)
		if !ok {
			return "", 'A'
		}
		return bits, '0'

	case faconcodec.CmdWriteBits:
		if len(req.Data) < 2 {
			return "", '2'
		}
		count, err := faconcodec.ParseCount(req.Data[:2])
		if err != nil {
			return "", '2'
		}
		if count == 0 {
			count = faconcodec.MaxBits
		}
		if count < 1 || count > faconcodec.MaxBits || len(req.Data) < 7+count {
			return "", '2'
		}
		area, start, err := faconcodec.ParseBitAddress(req.Data[2:7])
		if err != nil || area.Kind != faconcodec.KindBit {
			return "", 'A'
		}
		if !s.writeBits(area, start, req.Data[7:7+count]) {
			return "", 'A'
		}
		return "", '0'

	case faconcodec.CmdReadWords:
		count, area, start, err := s.parseWordHead(req.Data)
		if err != nil {
			return "", '2'
		}
		vals := make([]uint16, count)
		for i := 0; i < count; i++ {
			v, ok := s.wordAt(area, start+i)
			if !ok {
				return "", 'A'
			}
			vals[i] = v
		}
		return encodeWords(vals), '0'

	case faconcodec.CmdWriteWords:
		count, area, start, err := s.parseWordHead(req.Data)
		if err != nil {
			return "", '2'
		}
		payload := req.Data[8:]
		if len(payload) != count*4 {
			return "", '2'
		}
		vals, err := decodeWords(payload)
		if err != nil {
			return "", '2'
		}
		for i, v := range vals {
			if !s.setWordAt(area, start+i, v) {
				return "", 'A'
			}
		}
		return "", '0'

	case faconcodec.CmdStatus:
		// STATUS1..STATUS3，三个字节。模拟一台 RUN、无错误的 PLC。
		return "000000", '0'

	case faconcodec.CmdRunStop:
		if len(req.Data) != 1 || (req.Data[0] != '0' && req.Data[0] != '1') {
			return "", '2'
		}
		return "", '0'
	}
	return "", '4' // 命令不支持
}

// parseWordHead 解析 46/47 的正文头：计数(2) + 字地址(6)。
func (s *Server) parseWordHead(data string) (count int, area faconcodec.Area, start int, err error) {
	if len(data) < 8 {
		return 0, faconcodec.Area{}, 0, fmt.Errorf("short word body")
	}
	count, err = faconcodec.ParseCount(data[:2])
	if err != nil || count < 1 || count > faconcodec.MaxWords {
		return 0, faconcodec.Area{}, 0, fmt.Errorf("bad word count")
	}
	area, start, err = faconcodec.ParseWordAddress(data[2:8])
	return count, area, start, err
}

// readBits 读连续 count 个点，返回 '0'/'1' 串。
func (s *Server) readBits(area faconcodec.Area, start, count int) (string, bool) {
	if start < 0 || count < 1 || count > faconcodec.MaxBits {
		return "", false
	}
	var sb strings.Builder
	sb.Grow(count)
	for i := 0; i < count; i++ {
		if s.bit[area.Key][start+i] {
			sb.WriteByte('1')
		} else {
			sb.WriteByte('0')
		}
	}
	return sb.String(), true
}

// writeBits 写连续 count 个点。
func (s *Server) writeBits(area faconcodec.Area, start int, bits string) bool {
	if start < 0 || len(bits) < 1 {
		return false
	}
	s.ensureBit(area.Key)
	for i := 0; i < len(bits); i++ {
		switch bits[i] {
		case '0':
			s.bit[area.Key][start+i] = false
		case '1':
			s.bit[area.Key][start+i] = true
		default:
			return false
		}
	}
	return true
}

// wordAt 按区种类取出一个「字」。
//
// 位区按字读时，一个字就是 16 个接点打包成的位图：第 n 位对应点号
// word*16+n。纯字区直接读存储。
func (s *Server) wordAt(area faconcodec.Area, addr int) (uint16, bool) {
	if addr < 0 {
		return 0, false
	}
	if area.Kind == faconcodec.KindBit {
		var v uint16
		for b := 0; b < 16; b++ {
			if s.bit[area.Key][addr*16+b] {
				v |= 1 << uint(b)
			}
		}
		return v, true
	}
	return s.word[area.Key][addr], true
}

func (s *Server) setWordAt(area faconcodec.Area, addr int, v uint16) bool {
	if addr < 0 {
		return false
	}
	if area.Kind == faconcodec.KindBit {
		s.ensureBit(area.Key)
		for b := 0; b < 16; b++ {
			s.bit[area.Key][addr*16+b] = v&(1<<uint(b)) != 0
		}
		return true
	}
	s.ensureWord(area.Key)
	s.word[area.Key][addr] = v
	return true
}

func (s *Server) ensureWord(area string) {
	if s.word[area] == nil {
		s.word[area] = map[int]uint16{}
	}
}

func (s *Server) ensureBit(area string) {
	if s.bit[area] == nil {
		s.bit[area] = map[int]bool{}
	}
}

// encodeWords 把字值编成每字 4 个 HEX 字符（高字节在前，与主站一致）。
func encodeWords(vals []uint16) string {
	const hexDigits = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(vals) * 4)
	for _, v := range vals {
		sb.WriteByte(hexDigits[v>>12&0x0f])
		sb.WriteByte(hexDigits[v>>8&0x0f])
		sb.WriteByte(hexDigits[v>>4&0x0f])
		sb.WriteByte(hexDigits[v&0x0f])
	}
	return sb.String()
}

// decodeWords 把每字 4 个 HEX 字符解成字值。
func decodeWords(s string) ([]uint16, error) {
	if len(s)%4 != 0 {
		return nil, fmt.Errorf("word data length %d is not a multiple of 4", len(s))
	}
	out := make([]uint16, 0, len(s)/4)
	for i := 0; i < len(s); i += 4 {
		var v uint16
		for k := 0; k < 4; k++ {
			c := s[i+k]
			var d byte
			switch {
			case c >= '0' && c <= '9':
				d = c - '0'
			case c >= 'A' && c <= 'F':
				d = c - 'A' + 10
			case c >= 'a' && c <= 'f':
				d = c - 'a' + 10
			default:
				return nil, fmt.Errorf("bad hex digit %q", string(c))
			}
			v = v<<4 | uint16(d)
		}
		out = append(out, v)
	}
	return out, nil
}

// parseStationOf 从原始帧里尽量取出站号。
func parseStationOf(raw []byte) (faconcodec.Station, error) {
	if len(raw) < 3 {
		return 0, fmt.Errorf("frame too short")
	}
	return faconcodec.ParseStation(strings.TrimSpace(string(raw[1:3])))
}

// commandOf 从原始帧里尽量取出命令码（解析失败时回显用）。
func commandOf(raw []byte) string {
	if len(raw) < 5 {
		return ""
	}
	return string(raw[3:5])
}
