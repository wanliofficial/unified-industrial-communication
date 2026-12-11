package inovancelink

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 走「汇川主站 → 从站」
// 端到端回环，只覆盖 D 区字读写与位设备拒绝；缺的是另一半：
//
//  1. 建站失败（非法站号/监听地址）、Close 真的关监听；
//  2. respond 的坏帧/非本站/位设备/超界计数分支（直接构造请求帧注入，这些是
//     Build* 因范围校验发不出的）；
//  3. handle/readRequest 在真实 socket 上不可确定性触发的分支（非 EOF 读错误、
//     应答写失败、非本站跳过、超 512 字节）用 stub net.Conn 注入。

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	ilcodec "uic/internal/codec/inovancelink"
)

// resum 重算请求帧尾部 2 位 SUM（覆盖 ENQ 之后到 SUM 之前）。
func resum(raw []byte) []byte {
	out := append([]byte(nil), raw...)
	s := ilcodec.Sum(out[1 : len(out)-2])
	const hex = "0123456789ABCDEF"
	out[len(out)-2] = hex[s>>4]
	out[len(out)-1] = hex[s&0x0f]
	return out
}

func startIno(t *testing.T) *Server {
	t.Helper()
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// -------------------------------------------------------------------------
// 建站 / 内存
// -------------------------------------------------------------------------

func TestNewServerStationValidation(t *testing.T) {
	for _, st := range []int{-1, 16, 255} {
		if s, err := NewServerStation("127.0.0.1:0", st); err == nil {
			_ = s.Close()
			t.Fatalf("station %d must be rejected", st)
		}
	}
	for _, st := range []int{0, 15} {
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

func TestSetWordWord(t *testing.T) {
	s := startIno(t)
	s.SetWord('D', 100, 0x1234)
	if got := s.Word('D', 100); got != 0x1234 {
		t.Fatalf("D100 = %04X, want 1234", got)
	}
	if got := s.Word('D', 101); got != 0 {
		t.Fatalf("unset D101 = %04X, want 0", got)
	}
	if got := s.Word('R', 0); got != 0 {
		t.Fatalf("unset R0 = %04X, want 0", got)
	}
}

// -------------------------------------------------------------------------
// respond：坏帧 / 非本站 / 位设备 / 超界计数
// -------------------------------------------------------------------------

func TestRespondRejects(t *testing.T) {
	s := startIno(t)
	wr, err := ilcodec.BuildReadWords(0, 'D', 0, 1)
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	// 坏帧。
	if _, ok := s.respond([]byte{0x00}); ok {
		t.Fatal("bad frame must be silent")
	}
	// 非本站（站号 5，从站 0）。
	foreign := append([]byte(nil), wr...)
	copy(foreign[1:3], "05")
	if _, ok := s.respond(resum(foreign)); ok {
		t.Fatal("foreign station must be silent")
	}
	// 位设备 M。
	bit, err := ilcodec.BuildReadWords(0, 'M', 0, 1)
	if err != nil {
		t.Fatalf("build bit: %v", err)
	}
	if _, ok := s.respond(bit); ok {
		t.Fatal("bit device must be silent")
	}
	// 未知命令 XX。
	badCmd := append([]byte(nil), wr...)
	copy(badCmd[5:7], "XX")
	if _, ok := s.respond(resum(badCmd)); ok {
		t.Fatal("unknown command must be silent")
	}
	// 读字计数 0 / 超 64：回空数据应答（Data 必须为空，而不是读出数据）。
	for _, cnt := range []string{"00", "41"} {
		bad := append([]byte(nil), wr...)
		copy(bad[13:15], cnt)
		out, ok := s.respond(resum(bad))
		if !ok {
			t.Fatalf("read count %s must answer, ok=false", cnt)
		}
		resp, err := ilcodec.ParseResponse(out)
		if err != nil {
			t.Fatalf("parse count %s: %v", cnt, err)
		}
		if resp.Data != "" {
			t.Fatalf("read count %s must answer empty data, got %q", cnt, resp.Data)
		}
	}
	// 写字计数与数据不符：回空数据应答。
	ww, err := ilcodec.BuildWriteWords(0, 'D', 0, []byte{0x12, 0x34})
	if err != nil {
		t.Fatalf("build write: %v", err)
	}
	badWW := append([]byte(nil), ww...)
	copy(badWW[13:15], "02") // 声明 2 字但只给 1 字数据
	out, ok := s.respond(resum(badWW))
	if !ok {
		t.Fatal("write count mismatch must answer")
	}
	if resp, err := ilcodec.ParseResponse(out); err != nil || resp.Data != "" {
		t.Fatalf("write mismatch must answer empty, got %q err=%v", resp.Data, err)
	}
}

// 各区字读写与多字字节序（直接 respond）。
func TestRespondWordAreas(t *testing.T) {
	s := startIno(t)
	for _, dev := range []byte{'D', 'R', 'T', 'C'} {
		s.SetWord(dev, 0, 0xABCD)
		rd, err := ilcodec.BuildReadWords(0, dev, 0, 1)
		if err != nil {
			t.Fatalf("build %c: %v", dev, err)
		}
		out, ok := s.respond(rd)
		if !ok {
			t.Fatalf("read %c silent", dev)
		}
		resp, err := ilcodec.ParseResponse(out)
		if err != nil {
			t.Fatalf("parse %c: %v", dev, err)
		}
		if resp.Data != "ABCD" {
			t.Fatalf("%c data = %q, want ABCD", dev, resp.Data)
		}
	}
	// 写字落盘。
	ww, err := ilcodec.BuildWriteWords(0, 'D', 5, []byte{0x12, 0x34})
	if err != nil {
		t.Fatalf("build write: %v", err)
	}
	if _, ok := s.respond(ww); !ok {
		t.Fatal("write silent")
	}
	if got := s.Word('D', 5); got != 0x1234 {
		t.Fatalf("D5 = %04X, want 1234", got)
	}
	// 多字读：地址逐字递增。
	s.SetWord('D', 10, 0x1111)
	s.SetWord('D', 11, 0x2222)
	rd2, err := ilcodec.BuildReadWords(0, 'D', 10, 2)
	if err != nil {
		t.Fatalf("build 2-word: %v", err)
	}
	out2, ok := s.respond(rd2)
	if !ok {
		t.Fatal("2-word read silent")
	}
	resp2, err := ilcodec.ParseResponse(out2)
	if err != nil {
		t.Fatalf("parse 2-word: %v", err)
	}
	if resp2.Data != "11112222" {
		t.Fatalf("2-word data = %q, want 11112222", resp2.Data)
	}
	// 多字写：地址逐字递增。
	ww2, err := ilcodec.BuildWriteWords(0, 'D', 20, []byte{0xAA, 0xBB, 0xCC, 0xDD})
	if err != nil {
		t.Fatalf("build 2-word write: %v", err)
	}
	if _, ok := s.respond(ww2); !ok {
		t.Fatal("2-word write silent")
	}
	if s.Word('D', 20) != 0xAABB || s.Word('D', 21) != 0xCCDD {
		t.Fatalf("D20/21 = %04X/%04X", s.Word('D', 20), s.Word('D', 21))
	}
}

// -------------------------------------------------------------------------
// handle / readRequest：stub net.Conn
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

func wrFrame(t *testing.T, station int) []byte {
	t.Helper()
	b, err := ilcodec.BuildReadWords(station, 'D', 0, 1)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return b
}

func TestHandleNonEOFReadError(t *testing.T) {
	s := startIno(t)
	c := &stubConn{readErr: errors.New("connection reset")}
	s.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
}

func TestHandleWriteFailure(t *testing.T) {
	s := startIno(t)
	c := &stubConn{rd: wrFrame(t, 0), writeErr: errors.New("broken pipe")}
	s.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
}

func TestHandleSkipsForeignStation(t *testing.T) {
	s := startIno(t)
	rd := append(wrFrame(t, 5), wrFrame(t, 0)...)
	c := &stubConn{rd: rd}
	s.handle(c)
	if n := countResp(c.wrote); n != 1 {
		t.Fatalf("responses = %d, want 1", n)
	}
}

func TestHandleTwoFrames(t *testing.T) {
	s := startIno(t)
	one := wrFrame(t, 0)
	c := &stubConn{rd: append(append([]byte(nil), one...), one...)}
	s.handle(c)
	if n := countResp(c.wrote); n != 2 {
		t.Fatalf("responses = %d, want 2", n)
	}
}

// countResp 数 wrote 里完整应答帧个数（STX 起始）。
func countResp(b []byte) int {
	n := 0
	for _, c := range b {
		if c == ilcodec.STX {
			n++
		}
	}
	return n
}

func TestReadRequestOversized(t *testing.T) {
	s := startIno(t)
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

// 空闲连接不能堵住 accept 循环。
func TestServerServesIdleConnection(t *testing.T) {
	s := startIno(t)
	idle, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatalf("dial idle: %v", err)
	}
	t.Cleanup(func() { _ = idle.Close() })

	c, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Write(wrFrame(t, 0)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	if _, err := c.Read(buf); err != nil {
		t.Fatalf("idle connection blocked the server: %v", err)
	}
}
