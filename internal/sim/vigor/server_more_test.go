package vigor

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 走「丰炜主站 → 从站」
// 端到端回环，只覆盖 d/m 两个区的读写主路径；缺的是另一半：
//
//  1. 全部字区（d/sd/r/t/c）与位区（x/y/m/s/sm）的元件码译码、D.b/R.b 的置位/清位；
//  2. 驱动不会主动发的坏帧：非法站号、未知元件、超界计数、写字数不符——这些只能
//     直接构造请求帧注入；
//  3. handle/readRequest 在真实 socket 上不可确定性触发的分支（非 EOF 读错误、
//     应答写失败、超 512 字节请求）用 stub net.Conn 注入。
//
// 能走真实 TCP 的走真实 TCP；纯函数（wordArea/bitArea/decodeDevice）直接单测。

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	vigcodec "uic/internal/codec/vigor"
)

// rawReq 手工组一条请求帧（DLE STX + 转义命令区 + DLE ETX + BCC），用于构造
// Build* 函数因范围校验而发不出的坏帧（未知元件、超界计数等）。
func rawReq(station, cmd byte, device [4]byte, count int, data []byte) []byte {
	num := 7 + len(data)
	cmdArea := []byte{station, byte(num), byte(num >> 8), cmd}
	cmdArea = append(cmdArea, device[:]...)
	cmdArea = append(cmdArea, byte(count), byte(count>>8))
	cmdArea = append(cmdArea, data...)
	esc := make([]byte, 0, len(cmdArea)+2)
	var sum byte
	for _, b := range cmdArea {
		sum += b
		if b == vigcodec.DLE {
			esc = append(esc, vigcodec.DLE, vigcodec.DLE)
		} else {
			esc = append(esc, b)
		}
	}
	const hex = "0123456789ABCDEF"
	out := []byte{vigcodec.DLE, vigcodec.STX}
	out = append(out, esc...)
	out = append(out, vigcodec.DLE, vigcodec.ETX, hex[sum>>4], hex[sum&0x0f])
	return out
}

func dev(code byte) [4]byte { return [4]byte{code, 0, 0, 0} }

// respErr 调 respond 并返回应答错误码；silent 表示不应答。错误码直接从帧里取
// （ParseResponse 会把非零错误码当错误拒绝，不能用来读错误应答）。
func respErr(t *testing.T, s *Server, raw []byte) (byte, bool) {
	t.Helper()
	out, ok := s.respond(raw)
	if !ok {
		return 0, false
	}
	// out = DLE ACK + 转义命令区 + DLE ETX + BCC；命令区 = 站号+数(2)+错误码+数据。
	body := out[2 : len(out)-4]
	cmdArea := make([]byte, 0, len(body))
	for i := 0; i < len(body); i++ {
		if body[i] == vigcodec.DLE {
			cmdArea = append(cmdArea, vigcodec.DLE)
			i++
		} else {
			cmdArea = append(cmdArea, body[i])
		}
	}
	if len(cmdArea) < 4 {
		t.Fatalf("short response command area %x", cmdArea)
	}
	return cmdArea[3], true
}

// -------------------------------------------------------------------------
// 建站与站号
// -------------------------------------------------------------------------

func TestNewServerStationValidation(t *testing.T) {
	for _, st := range []int{-1, 255, 1000} {
		if s, err := NewServerStation("127.0.0.1:0", st); err == nil {
			_ = s.Close()
			t.Fatalf("station %d must be rejected", st)
		}
	}
	for _, st := range []int{0, 254} {
		s, err := NewServerStation("127.0.0.1:0", st)
		if err != nil {
			t.Fatalf("station %d: %v", st, err)
		}
		_ = s.Close()
	}
	if s, err := NewServerStation("127.0.0.1:-1", 0); err == nil {
		_ = s.Close()
		t.Fatal("invalid listen address must fail")
	}
	// Close 真的关监听：之后再连应失败。
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	addr := s.Addr()
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		_ = c.Close()
		t.Fatal("listener still accepts after Close")
	}
}

// -------------------------------------------------------------------------
// wordArea / bitArea / decodeDevice
// -------------------------------------------------------------------------

func TestWordArea(t *testing.T) {
	cases := map[byte]string{0xA0: "d", 0xA1: "sd", 0xA2: "r", 0xA8: "t", 0xAC: "c", 0xAD: "c", 0xFF: ""}
	for code, want := range cases {
		if got := wordArea(code); got != want {
			t.Errorf("wordArea(%02X) = %q, want %q", code, got, want)
		}
	}
}

func TestBitArea(t *testing.T) {
	cases := map[byte]string{0x90: "x", 0x91: "y", 0x92: "m", 0x93: "s", 0x94: "sm", 0xFF: ""}
	for code, want := range cases {
		if got := bitArea(code); got != want {
			t.Errorf("bitArea(%02X) = %q, want %q", code, got, want)
		}
	}
}

func TestDecodeDevice(t *testing.T) {
	// 字/位元件：用 Build* 生成真实元件码再译回。
	for _, area := range []string{"d", "sd", "r", "t", "c"} {
		raw, err := vigcodec.BuildReadWords(0, area, 1234, 1)
		if err != nil {
			t.Fatalf("build %s: %v", area, err)
		}
		req, err := vigcodec.ParseRequest(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", area, err)
		}
		gotArea, addr, bit, kind := decodeDevice(req.Device)
		if gotArea != area || addr != 1234 || bit != 0 || kind != kindBitmap {
			t.Errorf("decodeDevice(%s) = %q,%d,%d,%d", area, gotArea, addr, bit, kind)
		}
	}
	for _, area := range []string{"x", "y", "m", "s", "sm"} {
		raw, err := vigcodec.BuildReadBits(0, area, 100, 1)
		if err != nil {
			t.Fatalf("build %s: %v", area, err)
		}
		req, _ := vigcodec.ParseRequest(raw)
		gotArea, addr, _, kind := decodeDevice(req.Device)
		if gotArea != area || addr != 100 || kind != kindBitmap {
			t.Errorf("decodeDevice(%s) = %q,%d,%d", area, gotArea, addr, kind)
		}
	}
	// D.b / R.b：位号与字号都要译回。
	for _, area := range []string{"d", "r"} {
		raw, err := vigcodec.BuildWriteBitOnReg(0, area, 10, 3, 1)
		if err != nil {
			t.Fatalf("build %s.b: %v", area, err)
		}
		req, _ := vigcodec.ParseRequest(raw)
		gotArea, addr, bit, kind := decodeDevice(req.Device)
		if gotArea != area || addr != 10 || bit != 3 || kind != kindBitOnReg {
			t.Errorf("decodeDevice(%s.10.3) = %q,%d,%d,%d", area, gotArea, addr, bit, kind)
		}
	}
	// 未知元件码。
	if area, _, _, _ := decodeDevice([4]byte{0xFF, 0, 0, 0}); area != "" {
		t.Errorf("unknown device decoded to %q", area)
	}
}

// -------------------------------------------------------------------------
// respond：坏帧 / 非本站 / 未知元件 / 超界计数
// -------------------------------------------------------------------------

func TestRespondRejects(t *testing.T) {
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	// 坏帧（ParseRequest 失败）→ 静默。
	if _, ok := respErr(t, s, []byte{0x00, 0x01}); ok {
		t.Fatal("bad frame must be silent")
	}
	// 非本站 → 静默。
	if _, ok := respErr(t, s, rawReq(5, vigcodec.CmdReadWord, dev(0xA0), 1, nil)); ok {
		t.Fatal("foreign station must be silent")
	}
	// 未知元件 → 0x31。
	if code, ok := respErr(t, s, rawReq(0, vigcodec.CmdReadWord, dev(0xFF), 1, nil)); !ok || code != 0x31 {
		t.Fatalf("unknown device = %02X ok=%v, want 31", code, ok)
	}
	// 读字计数 0 / 超 64 → 0x06。
	for _, count := range []int{0, 65} {
		if code, ok := respErr(t, s, rawReq(0, vigcodec.CmdReadWord, dev(0xA0), count, nil)); !ok || code != 0x06 {
			t.Fatalf("read word count %d = %02X ok=%v, want 06", count, code, ok)
		}
	}
	// 读位计数 0 / 超 1024 → 0x06。
	for _, count := range []int{0, 1025} {
		if code, ok := respErr(t, s, rawReq(0, vigcodec.CmdReadBit, dev(0x92), count, nil)); !ok || code != 0x06 {
			t.Fatalf("read bit count %d = %02X ok=%v, want 06", count, code, ok)
		}
	}
	// 写字计数 0（数据空，ParseRequest 放行）→ 0x04。
	if code, ok := respErr(t, s, rawReq(0, vigcodec.CmdWriteWord, dev(0xA0), 0, nil)); !ok || code != 0x04 {
		t.Fatalf("write word count 0 = %02X ok=%v, want 04", code, ok)
	}
}

// 各区读字/读位/写字/写位都能成功应答（覆盖 wordArea/bitArea 各分支）。
func TestRespondAllAreas(t *testing.T) {
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	for _, tc := range []struct {
		code byte
		cmd  byte
	}{
		{0xA0, vigcodec.CmdReadWord}, {0xA1, vigcodec.CmdReadWord}, {0xA2, vigcodec.CmdReadWord},
		{0xA8, vigcodec.CmdReadWord}, {0xAC, vigcodec.CmdReadWord},
		{0x90, vigcodec.CmdReadBit}, {0x91, vigcodec.CmdReadBit}, {0x92, vigcodec.CmdReadBit},
		{0x93, vigcodec.CmdReadBit}, {0x94, vigcodec.CmdReadBit},
	} {
		if code, ok := respErr(t, s, rawReq(0, tc.cmd, dev(tc.code), 1, nil)); !ok || code != 0 {
			t.Errorf("read %02X = %02X ok=%v, want success", tc.code, code, ok)
		}
	}
	// 写字 / 写位成功。
	if code, ok := respErr(t, s, rawReq(0, vigcodec.CmdWriteWord, dev(0xA0), 1, []byte{0x12, 0x34})); !ok || code != 0 {
		t.Fatalf("write word = %02X ok=%v", code, ok)
	}
	if s.Word("d", 0) != 0x1234 {
		t.Fatalf("D0 = %04X, want 1234", s.Word("d", 0))
	}
	if code, ok := respErr(t, s, rawReq(0, vigcodec.CmdWriteBit, dev(0x92), 1, []byte{0x01})); !ok || code != 0 {
		t.Fatalf("write bit = %02X ok=%v", code, ok)
	}
	if !s.Bit("m", 0) {
		t.Fatal("M0 should be set")
	}
}

// D.b 置位后清位：读字可见位被清掉。
func TestBitOnRegSetClear(t *testing.T) {
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.SetWord("d", 10, 0x0000)

	set, err := vigcodec.BuildWriteBitOnReg(0, "d", 10, 3, 1)
	if err != nil {
		t.Fatalf("build set: %v", err)
	}
	if code, ok := respErr(t, s, set); !ok || code != 0 {
		t.Fatalf("set bit = %02X ok=%v", code, ok)
	}
	if s.Word("d", 10)&(1<<3) == 0 {
		t.Fatal("D10 bit3 should be set")
	}
	clear, err := vigcodec.BuildWriteBitOnReg(0, "d", 10, 3, 0)
	if err != nil {
		t.Fatalf("build clear: %v", err)
	}
	if code, ok := respErr(t, s, clear); !ok || code != 0 {
		t.Fatalf("clear bit = %02X ok=%v", code, ok)
	}
	if s.Word("d", 10)&(1<<3) != 0 {
		t.Fatal("D10 bit3 should be cleared")
	}
}

// -------------------------------------------------------------------------
// 真实 TCP 回环（serve/handle/readRequest 主路径）
// -------------------------------------------------------------------------

func dialRaw(t *testing.T, s *Server) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func wireResp(t *testing.T, c net.Conn, req []byte) vigcodec.Response {
	t.Helper()
	if _, err := c.Write(req); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 0, 128)
	one := make([]byte, 1)
	for {
		n, err := c.Read(one)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		if n > 0 {
			buf = append(buf, one[0])
		}
		if resp, perr := vigcodec.ParseResponse(buf); perr == nil {
			return resp
		}
	}
}

func TestWireWordReadWrite(t *testing.T) {
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c := dialRaw(t, s)

	wr, err := vigcodec.BuildWriteWords(0, "d", 5, []byte{0xAB, 0xCD})
	if err != nil {
		t.Fatalf("build write: %v", err)
	}
	if resp := wireResp(t, c, wr); resp.ErrCode != 0 {
		t.Fatalf("write err = %02X", resp.ErrCode)
	}
	rd, err := vigcodec.BuildReadWords(0, "d", 5, 1)
	if err != nil {
		t.Fatalf("build read: %v", err)
	}
	resp := wireResp(t, c, rd)
	if resp.ErrCode != 0 || len(resp.Words) != 1 || resp.Words[0].Hi != 0xAB || resp.Words[0].Lo != 0xCD {
		t.Fatalf("read = %+v", resp)
	}
}

// -------------------------------------------------------------------------
// handle / readRequest：stub net.Conn 注入失败分支
// -------------------------------------------------------------------------

type stubAddr struct{}

func (stubAddr) Network() string { return "stub" }
func (stubAddr) String() string  { return "stub" }

type stubConn struct {
	rd       []byte
	readErr  error
	writeErr error
	wrote    []byte
	closes   int
}

func (c *stubConn) Read(p []byte) (int, error) {
	if c.readErr != nil {
		return 0, c.readErr
	}
	if len(c.rd) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.rd)
	c.rd = c.rd[n:]
	return n, nil
}
func (c *stubConn) Write(p []byte) (int, error) {
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	c.wrote = append(c.wrote, p...)
	return len(p), nil
}
func (c *stubConn) Close() error                     { c.closes++; return nil }
func (c *stubConn) LocalAddr() net.Addr              { return stubAddr{} }
func (c *stubConn) RemoteAddr() net.Addr             { return stubAddr{} }
func (c *stubConn) SetDeadline(time.Time) error      { return nil }
func (c *stubConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubConn) SetWriteDeadline(time.Time) error { return nil }

// 非 EOF 读错误：记日志后返回，连接必须被关闭。
func TestHandleNonEOFReadError(t *testing.T) {
	s, _ := NewServer("127.0.0.1:0")
	t.Cleanup(func() { _ = s.Close() })
	c := &stubConn{readErr: errors.New("connection reset")}
	s.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
}

// 应答写失败：handle 必须返回而不是继续读。
func TestHandleWriteFailure(t *testing.T) {
	s, _ := NewServer("127.0.0.1:0")
	t.Cleanup(func() { _ = s.Close() })
	c := &stubConn{rd: rawReq(0, vigcodec.CmdReadWord, dev(0xA0), 1, nil), writeErr: errors.New("broken pipe")}
	s.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
}

// 非本站帧被跳过（continue），连接继续处理下一帧。
func TestHandleSkipsForeignStation(t *testing.T) {
	s, _ := NewServer("127.0.0.1:0")
	t.Cleanup(func() { _ = s.Close() })
	rd := append(rawReq(5, vigcodec.CmdReadWord, dev(0xA0), 1, nil),
		rawReq(0, vigcodec.CmdReadWord, dev(0xA0), 1, nil)...)
	c := &stubConn{rd: rd}
	s.handle(c)
	if n := countFrames(c.wrote); n != 1 {
		t.Fatalf("responses = %d, want 1", n)
	}
}

// countFrames 数 wrote 里完整应答帧的个数（按 DLE ETX 结尾切）。
func countFrames(b []byte) int {
	n := 0
	for i := 0; i+1 < len(b); i++ {
		if b[i] == vigcodec.DLE && b[i+1] == vigcodec.ETX {
			n++
		}
	}
	return n
}

// 一个空闲连接不能把整个从站堵住：accept 循环必须把每条连接交给独立 goroutine。
func TestServerServesIdleConnection(t *testing.T) {
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	_ = dialRaw(t, s) // 保持打开，一个字节都不发

	c := dialRaw(t, s)
	rd, err := vigcodec.BuildReadWords(0, "d", 0, 1)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if resp := wireResp(t, c, rd); resp.ErrCode != 0 {
		t.Fatalf("idle connection blocked the server: err=%02X", resp.ErrCode)
	}
}

// 两条合法帧必须各自得到应答：写成「写成功就返回」时只会回第一条。
func TestHandleTwoFrames(t *testing.T) {
	s, _ := NewServer("127.0.0.1:0")
	t.Cleanup(func() { _ = s.Close() })
	one := rawReq(0, vigcodec.CmdReadWord, dev(0xA0), 1, nil)
	c := &stubConn{rd: append(append([]byte(nil), one...), one...)}
	s.handle(c)
	if n := countFrames(c.wrote); n != 2 {
		t.Fatalf("responses = %d, want 2", n)
	}
}

// 超过 512 字节仍不成帧：readRequest 报错，handle 关闭连接。
func TestReadRequestOversized(t *testing.T) {
	s, _ := NewServer("127.0.0.1:0")
	t.Cleanup(func() { _ = s.Close() })
	junk := make([]byte, 600)
	for i := range junk {
		junk[i] = 0xFF
	}
	c := &stubConn{rd: junk}
	s.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
	if len(c.wrote) != 0 {
		t.Fatal("oversized request must not be answered")
	}
}
