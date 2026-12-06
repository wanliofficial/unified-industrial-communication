// Package keyence 实现基恩士 KV 上位链路的内置从站（模拟 PLC）。
//
// 它提供一块「字区 + 继电器位区」的内存表，按上位链路帧响应读写请求。用途
// 与其它内置从站一致：没有硬件时验证主站链路、CI 回归、故障注入。
//
// 语义必须与主站完全对称：
//
//   - 字区（dm/w/em…）按字地址存储 16 位字；16 位格式（.U/.S/.H）一个值
//     占 1 字，32 位格式（.D/.L）一个值占 2 字（低字在前，KV 原生序）；
//   - 继电器区（r/mr/lr/cr/b/vb）按**平面编号**（通道×100+位号）存储 bool，
//     位格式一个点一个 bool；
//   - 强制置位/复位（ST/RS/STS/RSS）只作用于继电器区。
//
// 为什么不另写一套帧解析：主站与从站若各自实现「继电器通道×100+位号」「.D
// 低字在前」「.S 的 0 也带 +」这些细节，迟早漂移。漂移的表现是「主站自检
// 通过、对接真 PLC 全错」——最坏的一种假绿。因此这里复用 codec/keyence 的
// 解析与组帧。
package keyence

import (
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"

	keycodec "uic/internal/codec/keyence"
)

// Server 是 KV 上位链路从站。
type Server struct {
	ln net.Listener

	mu   sync.Mutex
	word map[string]map[int]uint16 // 字区：区名 → 字地址 → 16 位
	bit  map[string]map[int]bool   // 继电器：区名 → 平面编号 → bool
	// sp 是 T/C 的设定值（32 位），仅用于 T/C 三值演示。
	sp map[string]map[int]uint32
	// contact 是 T/C 的接点状态，仅用于 T/C 三值演示。
	contact map[string]map[int]bool
}

// NewServer 在 addr 上监听。addr 为 "127.0.0.1:0" 时由系统自动分配端口。
func NewServer(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:      ln,
		word:    map[string]map[int]uint16{},
		bit:     map[string]map[int]bool{},
		sp:      map[string]map[int]uint32{},
		contact: map[string]map[int]bool{},
	}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close 关闭监听。
func (s *Server) Close() error { return s.ln.Close() }

// SetWord 预置一个 16 位字（字区按字地址；继电器区按通道的位图）。
func (s *Server) SetWord(area string, addr int, v uint16) {
	a, ok := keycodec.Lookup(area)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Kind == keycodec.KindBit {
		s.ensureBit(a.Key)
		for b := 0; b < 16; b++ {
			s.bit[a.Key][addr*16+b] = v&(1<<uint(b)) != 0
		}
		return
	}
	s.ensureWord(a.Key)
	s.word[a.Key][addr] = v
}

// Word 读取一个 16 位字。
func (s *Server) Word(area string, addr int) uint16 {
	a, ok := keycodec.Lookup(area)
	if !ok {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Kind == keycodec.KindBit {
		var v uint16
		for b := 0; b < 16; b++ {
			if s.bit[a.Key][addr*16+b] {
				v |= 1 << uint(b)
			}
		}
		return v
	}
	return s.word[a.Key][addr]
}

// SetDWord 预置一个 32 位值（低字在前）。
func (s *Server) SetDWord(area string, addr int, v uint32) {
	a, ok := keycodec.Lookup(area)
	if !ok || a.Kind == keycodec.KindBit {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureWord(a.Key)
	s.word[a.Key][addr] = uint16(v)
	s.word[a.Key][addr+1] = uint16(v >> 16)
}

// DWord 读取一个 32 位值（低字在前）。
func (s *Server) DWord(area string, addr int) uint32 {
	a, ok := keycodec.Lookup(area)
	if !ok || a.Kind == keycodec.KindBit {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return uint32(s.word[a.Key][addr]) | uint32(s.word[a.Key][addr+1])<<16
}

// SetBit 预置一个继电器点（平面编号）。
func (s *Server) SetBit(area string, flat int, v bool) {
	a, ok := keycodec.Lookup(area)
	if !ok || a.Kind != keycodec.KindBit {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureBit(a.Key)
	s.bit[a.Key][flat] = v
}

// Bit 读取一个继电器点（平面编号）。
func (s *Server) Bit(area string, flat int) bool {
	a, ok := keycodec.Lookup(area)
	if !ok || a.Kind != keycodec.KindBit {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bit[a.Key][flat]
}

// SetTimerCounter 预置一个 T/C 三值（接点、当前值、设定值）。
func (s *Server) SetTimerCounter(area string, num int, contact bool, current, setpoint uint32) {
	a, ok := keycodec.Lookup(area)
	if !ok || a.Kind != keycodec.KindDWord {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureWord(a.Key)
	s.word[a.Key][2*num] = uint16(current)
	s.word[a.Key][2*num+1] = uint16(current >> 16)
	if s.sp[a.Key] == nil {
		s.sp[a.Key] = map[int]uint32{}
	}
	if s.contact[a.Key] == nil {
		s.contact[a.Key] = map[int]bool{}
	}
	s.sp[a.Key][num] = setpoint
	s.contact[a.Key][num] = contact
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
	rd := keycodec.NewReader(&tcpStream{conn: conn})
	for {
		raw, err := rd.Next()
		if err != nil {
			if err != io.EOF {
				logger.Debug("keyence sim read", "err", err)
			}
			return
		}
		resp := s.respond(raw)
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

// tcpStream 把 net.Conn 适配成 transport.Stream，供 keycodec.Reader 使用。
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

// respond 处理一条请求帧并返回应答帧。
func (s *Server) respond(raw []byte) []byte {
	req, err := keycodec.ParseRequest(raw)
	if err != nil {
		// 帧不可解析：回命令异常（E1）。地址越界的解析错在驱动侧已先被拦，
		// 能走到这里的多半是文法错。
		return keycodec.BuildError(keycodec.ErrCommand)
	}

	switch req.Cmd {
	case keycodec.CmdConnect:
		return keycodec.BuildConnectOK()
	case keycodec.CmdDisconnect:
		return keycodec.BuildConnectEnd()
	case keycodec.CmdQueryModel:
		return keycodec.BuildData("KV-NANO")
	case keycodec.CmdQueryMode:
		return keycodec.BuildData("RUN")
	case keycodec.CmdQueryErr:
		return keycodec.BuildData("0")
	case keycodec.CmdModePROG, keycodec.CmdModeRUN, keycodec.CmdClearErr:
		return keycodec.BuildOK()
	}

	s.mu.Lock()
	data, code, ok := s.execute(req)
	s.mu.Unlock()

	if !ok {
		return keycodec.BuildError(code)
	}
	if data == "" {
		return keycodec.BuildOK()
	}
	return keycodec.BuildData(data)
}

// execute 执行一条已解析的请求。ok=false 时 code 为错误码。调用方持有 s.mu。
func (s *Server) execute(req keycodec.Request) (data string, code keycodec.ErrCode, ok bool) {
	switch req.Cmd {
	case keycodec.CmdRead, keycodec.CmdReadSeries, keycodec.CmdReadErrLast:
		d, e := s.read(req)
		if e != "" {
			return "", e, false
		}
		return d, "", true

	case keycodec.CmdWrite, keycodec.CmdWriteSeries:
		if e := s.write(req); e != "" {
			return "", e, false
		}
		return "", "", true

	case keycodec.CmdForceSet, keycodec.CmdForceReset:
		if e := s.force(req, req.Cmd == keycodec.CmdForceSet); e != "" {
			return "", e, false
		}
		return "", "", true

	case keycodec.CmdForceSetS, keycodec.CmdForceResetS:
		if e := s.forceSeries(req, req.Cmd == keycodec.CmdForceSetS); e != "" {
			return "", e, false
		}
		return "", "", true
	}
	return "", keycodec.ErrCommand, false
}

// effectiveFormat 返回实际生效的数据格式：不带尾码时按区默认。
func effectiveFormat(a keycodec.Area, f keycodec.Format) keycodec.Format {
	if f != keycodec.FormatNone {
		return f
	}
	switch a.Kind {
	case keycodec.KindBit:
		return keycodec.FormatNone
	case keycodec.KindDWord:
		return keycodec.FormatD
	default:
		return keycodec.FormatU
	}
}

// read 执行读命令。
func (s *Server) read(req keycodec.Request) (string, keycodec.ErrCode) {
	a := req.Area
	count := req.Count
	if count < 1 {
		count = 1
	}

	// 继电器位读。
	if a.Kind == keycodec.KindBit && req.Format == keycodec.FormatNone {
		return s.readBits(a, req.Start, req.Bit, count)
	}

	// T/C 三值（仅在不带格式、单点时，按手册图返回 接点,当前值,设定值）。
	if a.Kind == keycodec.KindDWord && req.Format == keycodec.FormatNone && count == 1 &&
		(a.Key == "t" || a.Key == "c") {
		return s.readTimerCounter(a, req.Start)
	}

	f := effectiveFormat(a, req.Format)
	wide := f == keycodec.FormatD || f == keycodec.FormatL
	vals := make([]int64, count)
	for i := 0; i < count; i++ {
		if wide {
			lo, ok1 := s.wordValue(a, req.Start+2*i)
			hi, ok2 := s.wordValue(a, req.Start+2*i+1)
			if !ok1 || !ok2 {
				return "", keycodec.ErrDeviceRange
			}
			vals[i] = int64(uint32(lo) | uint32(hi)<<16)
		} else {
			w, ok := s.wordValue(a, req.Start+i)
			if !ok {
				return "", keycodec.ErrDeviceRange
			}
			vals[i] = int64(w)
		}
	}
	out, err := keycodec.EncodeValues(f, vals)
	if err != nil {
		return "", keycodec.ErrCommand
	}
	return out, ""
}

// readBits 读连续平面编号的继电器点，返回空格分隔的 0/1。
func (s *Server) readBits(a keycodec.Area, start, bit, count int) (string, keycodec.ErrCode) {
	flat := start*100 + bit
	parts := make([]string, count)
	for i := 0; i < count; i++ {
		if s.bit[a.Key][flat+i] {
			parts[i] = "1"
		} else {
			parts[i] = "0"
		}
	}
	return strings.Join(parts, " "), ""
}

// readTimerCounter 返回 T/C 的三值应答段。
func (s *Server) readTimerCounter(a keycodec.Area, num int) (string, keycodec.ErrCode) {
	lo, ok1 := s.wordValue(a, 2*num)
	hi, ok2 := s.wordValue(a, 2*num+1)
	if !ok1 || !ok2 {
		return "", keycodec.ErrDeviceRange
	}
	current := uint32(lo) | uint32(hi)<<16
	out, err := keycodec.EncodeTimerCounter(s.contact[a.Key][num], int64(current), int64(s.sp[a.Key][num]))
	if err != nil {
		return "", keycodec.ErrCommand
	}
	return out, ""
}

// wordValue 取一个字地址的 16 位值。继电器区按位图组装；字区直接读存储。
func (s *Server) wordValue(a keycodec.Area, addr int) (uint16, bool) {
	if addr < 0 {
		return 0, false
	}
	if a.Kind == keycodec.KindBit {
		var v uint16
		for b := 0; b < 16; b++ {
			if s.bit[a.Key][addr*16+b] {
				v |= 1 << uint(b)
			}
		}
		return v, true
	}
	return s.word[a.Key][addr], true
}

// write 执行写命令。
func (s *Server) write(req keycodec.Request) keycodec.ErrCode {
	a := req.Area
	// 写保护的设定值：TS/CS 只读，写入回 E4（禁止写入）。
	if a.Key == "ts" || a.Key == "cs" {
		return keycodec.ErrWriteProt
	}
	if a.Kind == keycodec.KindBit {
		// 继电器按字写：一个值 = 16 个接点。
		for i, v := range req.Values {
			s.setWordValue(a, req.Start+i, uint16(v))
		}
		return ""
	}
	f := effectiveFormat(a, req.Format)
	wide := f == keycodec.FormatD || f == keycodec.FormatL
	for i, v := range req.Values {
		if wide {
			u := uint32(v)
			s.setWordValue(a, req.Start+2*i, uint16(u))
			s.setWordValue(a, req.Start+2*i+1, uint16(u>>16))
		} else {
			s.setWordValue(a, req.Start+i, uint16(v))
		}
	}
	return ""
}

// setWordValue 写一个字地址。
func (s *Server) setWordValue(a keycodec.Area, addr int, v uint16) {
	if a.Kind == keycodec.KindBit {
		s.ensureBit(a.Key)
		for b := 0; b < 16; b++ {
			s.bit[a.Key][addr*16+b] = v&(1<<uint(b)) != 0
		}
		return
	}
	s.ensureWord(a.Key)
	s.word[a.Key][addr] = v
}

// force 执行单点强制置位/复位。
func (s *Server) force(req keycodec.Request, set bool) keycodec.ErrCode {
	if req.Area.Kind != keycodec.KindBit {
		return keycodec.ErrCommand
	}
	flat := req.Start*100 + req.Bit
	s.ensureBit(req.Area.Key)
	s.bit[req.Area.Key][flat] = set
	return ""
}

// forceSeries 执行连续强制置位/复位。
func (s *Server) forceSeries(req keycodec.Request, set bool) keycodec.ErrCode {
	if req.Area.Kind != keycodec.KindBit {
		return keycodec.ErrCommand
	}
	flat := req.Start*100 + req.Bit
	s.ensureBit(req.Area.Key)
	for i := 0; i < req.Count; i++ {
		s.bit[req.Area.Key][flat+i] = set
	}
	return ""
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
