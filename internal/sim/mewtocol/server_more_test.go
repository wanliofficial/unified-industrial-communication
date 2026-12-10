package mewtocol

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 走的是「驱动 +
// 从站」的端到端回环，只覆盖到主站真正会发出的那些帧；从站的另一半职责
// 是**拒绝**坏帧、坏地址、坏宽度，这些路径驱动永远不会发，只能直接构造。
//
// 三条测试纪律：
//
//  1. 能走真实 TCP 的走真实 TCP（帧边界、站号过滤、粘包）；
//  2. 真实 socket 上不可确定性触发的分支（应答写失败、读错误种类）用
//     stub net.Conn 注入；
//  3. 纯内存函数（wordAt/setWordAt/readRange/writeRange）直接调，并把
//     「请求结构本身不合法」的入参原样构造出来——这些是导出类型的契约
//     边界，不是实现细节。

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	mewcodec "uic/internal/codec/mewtocol"
)

// frameOf 把「不含 BCC 与 CR 的帧体」补成线上字节。
func frameOf(body string) []byte { return mewcodec.AppendBCC([]byte(body)) }

// dialRaw 建立一条裸 TCP 连接，测试结束关闭。
func dialRaw(t *testing.T, srv *Server) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// readFrameOf 读到第一个 CR 为止，返回整帧（含 CR）。
func readFrameOf(t *testing.T, conn net.Conn) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 0, 128)
	one := make([]byte, 1)
	for {
		n, err := conn.Read(one)
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		if n == 0 {
			continue
		}
		buf = append(buf, one[0])
		if one[0] == mewcodec.Terminator {
			return buf
		}
	}
}

// roundTripFrame 发一帧并读回应答原始字节。
func roundTripFrame(t *testing.T, conn net.Conn, body string) []byte {
	t.Helper()
	if _, err := conn.Write(frameOf(body)); err != nil {
		t.Fatalf("write %q: %v", body, err)
	}
	return readFrameOf(t, conn)
}

// expectOK 断言这是一条正常应答并返回解析结果。
func expectOK(t *testing.T, raw []byte) mewcodec.Response {
	t.Helper()
	resp, err := mewcodec.ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse response %q: %v", raw, err)
	}
	if resp.ErrCode != 0 {
		t.Fatalf("response %q carries error %02XH, want normal", raw, resp.ErrCode)
	}
	return resp
}

// expectErrCode 断言这是一条指定错误码的异常应答。
func expectErrCode(t *testing.T, raw []byte, want byte) {
	t.Helper()
	resp, err := mewcodec.ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse response %q: %v", raw, err)
	}
	if resp.ErrCode != want {
		t.Fatalf("error code = %02XH, want %02XH (raw %q)", resp.ErrCode, want, raw)
	}
}

// silence 断言在短窗口内没有应答。
func silence(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err == nil && n > 0 {
		t.Fatalf("expected silence, got %q", buf[:n])
	}
}

// -------------------------------------------------------------------------
// 构造与站号校验
// -------------------------------------------------------------------------

func TestNewServerStationValidation(t *testing.T) {
	for _, station := range []int{0, 100, -1, 1000} {
		if srv, err := NewServerStation("127.0.0.1:0", station); err == nil {
			_ = srv.Close()
			t.Fatalf("station %d must be rejected", station)
		}
	}
	// 广播站号（FF）是合法站号：Validate 对它有豁免。
	srv, err := NewServerStation("127.0.0.1:0", int(mewcodec.Broadcast))
	if err != nil {
		t.Fatalf("broadcast station must be accepted: %v", err)
	}
	if got := srv.Addr(); got == "" {
		t.Fatal("broadcast station server has an empty address")
	}
	// Close 必须真的关掉监听：之后再连应当失败。
	addr := srv.Addr()
	if err := srv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if conn, err := net.Dial("tcp", addr); err == nil {
		_ = conn.Close()
		t.Fatal("listener still accepts connections after Close")
	}

	// 地址不可监听：站号合法，错误来自 net.Listen。
	if srv, err := NewServerStation("127.0.0.1:-1", 1); err == nil {
		_ = srv.Close()
		t.Fatal("invalid listen address must be rejected")
	}
}

// -------------------------------------------------------------------------
// 内存表：SetWord / Word / SetBit / Bit
// -------------------------------------------------------------------------

func TestSetWordIndexAndWordAreas(t *testing.T) {
	srv := newSim(t)

	srv.SetWord("dt", 5, 0x1234)
	if got := srv.Word("dt", 5); got != 0x1234 {
		t.Fatalf("DT5 = %04X, want 1234", got)
	}

	// 别名 "d" 落到规范键 dt。
	srv.SetWord("d", 7, 0x9999)
	if got := srv.Word("dt", 7); got != 0x9999 {
		t.Fatalf("DT7 via alias = %04X, want 9999", got)
	}

	// 定时器值区与字区共用一张表。
	srv.SetWord("sv", 3, 0x00FF)
	if got := srv.Word("sv", 3); got != 0x00FF {
		t.Fatalf("SV3 = %04X, want 00FF", got)
	}

	// 索引寄存器：ID 是 IX/IY 的 32 位视图，写 ID 必须落到 ix/iy 上。
	srv.SetWord("id", 0, 0x1111)
	srv.SetWord("id", 1, 0x2222)
	if w0, w1 := srv.Word("ix", 0), srv.Word("iy", 0); w0 != 0x1111 || w1 != 0x2222 {
		t.Fatalf("id write left ix=%04X iy=%04X, want 1111/2222", w0, w1)
	}
	// 反过来读 ID 也要拼得出来。
	if got := srv.Word("id", 1); got != 0x2222 {
		t.Fatalf("ID high word = %04X, want 2222", got)
	}

	// 未知区静默忽略，而且不能落到空键表上：否则一个拼错的区名会与
	// 「空区名」共享同一张表，读回来的是别人的值。
	srv.word[""] = map[int]uint16{0: 0xDEAD}
	srv.SetWord("bogus", 0, 1)
	if got := srv.word[""][0]; got != 0xDEAD {
		t.Fatalf("unknown area wrote into the empty-key table: %04X", got)
	}
	if got := srv.Word("bogus", 0); got != 0 {
		t.Fatalf("unknown area = %04X, want 0", got)
	}
}

func TestSetBitUnknownArea(t *testing.T) {
	srv := newSim(t)

	srv.bit[""] = map[int]bool{1: true}
	srv.SetBit("bogus", 1, false)
	if !srv.bit[""][1] {
		t.Fatal("unknown area wrote into the empty-key bit table")
	}
	if srv.Bit("bogus", 1) {
		t.Fatal("unknown area must read back false")
	}

	srv.SetBit("x", 3, true)
	if !srv.Bit("x", 3) {
		t.Fatal("X3 should be set")
	}
	srv.SetBit("x", 3, false)
	if srv.Bit("x", 3) {
		t.Fatal("X3 should be clear")
	}
	if srv.Bit("x", 4) {
		t.Fatal("X4 must stay clear")
	}
}

// -------------------------------------------------------------------------
// respond：坏帧、站号过滤、广播
// -------------------------------------------------------------------------

func TestRespondMalformedRequest(t *testing.T) {
	srv := newSim(t)

	// 每个子用例一条新连接：坏帧不会留下 CR，同一条连接上后续子用例的
	// 字节会被收帧层当成上一帧的延续。
	corruptBCC := func(body string) []byte {
		bad := frameOf(body)
		at := len(bad) - 3
		if bad[at] == '0' {
			bad[at] = '1'
		} else {
			bad[at] = '0'
		}
		return bad
	}

	cases := []struct {
		name string
		raw  []byte
		// silent 为 true 表示不应答；否则期望的错误码。
		silent bool
		code   byte
	}{
		{"too short", []byte("%"), true, 0},
		// 只有头 + CR：收帧层能交出这一帧，但解析层和站号提取都失败。
		{"bare header with CR", []byte("%\r"), true, 0},
		{"bad station text", []byte("%ZZ#RDD0000000002"), true, 0},
		// 没有 CR 的帧永远到不了 respond：收帧层会一直等 CR。
		{"missing CR", []byte("%01#RDD0000000002"), true, 0},
		{"bad BCC", corruptBCC("%01#RDD0000000002"), false, 0x41},
		{"foreign station is silent", frameOf("%02#RDD0000000002"), true, 0},
		{"broadcast is silent", frameOf("%FF#RDD0000000002"), true, 0},
		{"bad BCC from foreign station is silent", corruptBCC("%02#RDD0000000002"), true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := dialRaw(t, srv)
			if _, err := conn.Write(tc.raw); err != nil {
				t.Fatalf("write: %v", err)
			}
			if tc.silent {
				silence(t, conn)
				return
			}
			expectErrCode(t, readFrameOf(t, conn), tc.code)
		})
	}
}

// -------------------------------------------------------------------------
// 数据区读写（RD/WD）：低字节在前、区码一位
// -------------------------------------------------------------------------

func TestWireDataAreaRoundTrip(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// LD 的区码是 "L"（一位），不是 "LD"。
	raw := roundTripFrame(t, conn, "%01#WDL0001000011"+"EFBE"+"0201")
	if r := expectOK(t, raw); r.Data != "" {
		t.Fatalf("write ack carries data %q, want empty", r.Data)
	}
	if got := srv.Word("ld", 10); got != 0xBEEF {
		t.Fatalf("LD10 = %04X, want BEEF", got)
	}
	if got := srv.Word("ld", 11); got != 0x0102 {
		t.Fatalf("LD11 = %04X, want 0102", got)
	}

	raw = roundTripFrame(t, conn, "%01#RDL0001000011")
	if r := expectOK(t, raw); r.Data != "EFBE0201" {
		t.Fatalf("LD read = %q, want EFBE0201", r.Data)
	}

	// FL 同理。
	roundTripFrame(t, conn, "%01#WDF0000300003"+"3412")
	if got := srv.Word("fl", 3); got != 0x1234 {
		t.Fatalf("FL3 = %04X, want 1234", got)
	}

	// 未预置的 DT 地址读为零。
	raw = roundTripFrame(t, conn, "%01#RDD0004200042")
	if r := expectOK(t, raw); r.Data != "0000" {
		t.Fatalf("DT66 = %q, want 0000", r.Data)
	}
}

// -------------------------------------------------------------------------
// 接点区按字读写（RCC/WCC）：一个字打包 16 个接点
// -------------------------------------------------------------------------

func TestWireContactWordRoundTrip(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// 写 X0 = 0b0000_0000_0000_0101（X0.0 与 X0.2 置位）。
	raw := roundTripFrame(t, conn, "%01#WCCX00000000"+"0500")
	expectOK(t, raw)
	if !srv.Bit("x", 0) || !srv.Bit("x", 2) || srv.Bit("x", 1) {
		t.Fatal("WCC did not set exactly X0.0 and X0.2")
	}

	// 按字读回同一位图。
	raw = roundTripFrame(t, conn, "%01#RCCX00000000")
	if r := expectOK(t, raw); r.Data != "0500" {
		t.Fatalf("RCC X0 = %q, want 0500", r.Data)
	}

	// 清掉一位再读。
	roundTripFrame(t, conn, "%01#WCCX00000000"+"0100")
	raw = roundTripFrame(t, conn, "%01#RCCX00000000")
	if r := expectOK(t, raw); r.Data != "0100" {
		t.Fatalf("RCC X0 after clear = %q, want 0100", r.Data)
	}
}

// -------------------------------------------------------------------------
// 单点/多点接点（RCS/RCP/WCS/WCP），含 T/C 的十进制编号
// -------------------------------------------------------------------------

func TestWireContactPointOperations(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// WCS 写 X0.1。
	expectOK(t, roundTripFrame(t, conn, "%01#WCSX00011"))
	if !srv.Bit("x", 1) {
		t.Fatal("WCS did not set X0.1")
	}

	// RCS 读 X0.1：应答数据段是单个 "1"/"0"。
	raw := roundTripFrame(t, conn, "%01#RCSX0001")
	if r := expectOK(t, raw); r.Data != "1" {
		t.Fatalf("RCS X0.1 = %q, want 1", r.Data)
	}
	raw = roundTripFrame(t, conn, "%01#RCSX0002")
	if r := expectOK(t, raw); r.Data != "0" {
		t.Fatalf("RCS X0.2 = %q, want 0", r.Data)
	}

	// RCP 一次读两个落不同区的接点。
	raw = roundTripFrame(t, conn, "%01#RCP2X0001Y0003")
	if r := expectOK(t, raw); r.Data != "10" {
		t.Fatalf("RCP = %q, want 10", r.Data)
	}

	// WCP 一次写两位：X0.5 置位、Y0.3 清零。
	expectOK(t, roundTripFrame(t, conn, "%01#WCP2X00051Y00030"))
	if !srv.Bit("x", 5) {
		t.Fatal("WCP did not set X0.5")
	}
	if srv.Bit("y", 3) {
		t.Fatal("WCP did not clear Y0.3")
	}

	// T/C 没有位号：一个号就是一个接点，编号全部十进制。
	expectOK(t, roundTripFrame(t, conn, "%01#WCST00101"))
	if !srv.Bit("t", 10) {
		t.Fatal("WCS did not set T10")
	}
	raw = roundTripFrame(t, conn, "%01#RCST0010")
	if r := expectOK(t, raw); r.Data != "1" {
		t.Fatalf("RCS T10 = %q, want 1", r.Data)
	}
	expectOK(t, roundTripFrame(t, conn, "%01#WCP2C09990T00100"))
	if srv.Bit("c", 999) {
		t.Fatal("WCP did not clear C999")
	}
	if srv.Bit("t", 10) {
		t.Fatal("WCP did not clear T10")
	}
}

// -------------------------------------------------------------------------
// 定时器/计数器值区（RS/WS/RK/WK）：没有区域码
// -------------------------------------------------------------------------

func TestWireTimerValueAreas(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// WS 写 SV0..1。
	expectOK(t, roundTripFrame(t, conn, "%01#WS00000001"+"34127856"))
	if w0, w1 := srv.Word("sv", 0), srv.Word("sv", 1); w0 != 0x1234 || w1 != 0x5678 {
		t.Fatalf("SV = %04X/%04X, want 1234/5678", w0, w1)
	}
	raw := roundTripFrame(t, conn, "%01#RS00000001")
	if r := expectOK(t, raw); r.Data != "34127856" {
		t.Fatalf("RS = %q, want 34127856", r.Data)
	}

	// WK/RK 走 EV 区，与 SV 互不干扰。
	expectOK(t, roundTripFrame(t, conn, "%01#WK00050005"+"CDAB"))
	if got := srv.Word("ev", 5); got != 0xABCD {
		t.Fatalf("EV5 = %04X, want ABCD", got)
	}
	if got := srv.Word("sv", 5); got != 0 {
		t.Fatalf("WK wrote into SV5 = %04X", got)
	}
	raw = roundTripFrame(t, conn, "%01#RK00050005")
	if r := expectOK(t, raw); r.Data != "CDAB" {
		t.Fatalf("RK = %q, want CDAB", r.Data)
	}
}

// -------------------------------------------------------------------------
// 索引寄存器（RDIX/RDID/WDIX/WDID）：宽度由区码固定
// -------------------------------------------------------------------------

func TestWireIndexRegisters(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// WDIX 带一个字。
	expectOK(t, roundTripFrame(t, conn, "%01#WDIX"+"000000000"+"3412"))
	if got := srv.Word("ix", 0); got != 0x1234 {
		t.Fatalf("IX = %04X, want 1234", got)
	}
	raw := roundTripFrame(t, conn, "%01#RDIX"+"000000000")
	if r := expectOK(t, raw); r.Data != "3412" {
		t.Fatalf("RDIX = %q, want 3412 (low byte first)", r.Data)
	}

	// WDID 带两个字：I0 低位、I1 高位。
	expectOK(t, roundTripFrame(t, conn, "%01#WDID"+"000000000"+"3412"+"7856"))
	if w0, w1 := srv.Word("ix", 0), srv.Word("iy", 0); w0 != 0x1234 || w1 != 0x5678 {
		t.Fatalf("WDID left ix=%04X iy=%04X, want 1234/5678", w0, w1)
	}
	raw = roundTripFrame(t, conn, "%01#RDID"+"000000000")
	if r := expectOK(t, raw); r.Data != "34127856" {
		t.Fatalf("RDID = %q, want 34127856", r.Data)
	}

	// 宽度错是数据错 61H，不是地址错：WDID 只带一个字会留下 I1 旧值。
	expectErrCode(t, roundTripFrame(t, conn, "%01#WDID"+"000000000"+"3412"), 0x61)
	expectErrCode(t, roundTripFrame(t, conn, "%01#WDIX"+"000000000"+"34127856"), 0x61)
	// 宽度错的写不能落到内存里。
	if w1 := srv.Word("iy", 0); w1 != 0x5678 {
		t.Fatalf("rejected WDID changed IY = %04X", w1)
	}
}

// -------------------------------------------------------------------------
// 地址越界（66H）
// -------------------------------------------------------------------------

func TestWireAddressOutOfRange(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// 一帧 26 个字，超过 MaxWords（24）。
	expectErrCode(t, roundTripFrame(t, conn, "%01#RDD0000000025"), 0x66)
	// 恰好 24 个字是合法的。
	expectOK(t, roundTripFrame(t, conn, "%01#RDD0000000023"))
}

// -------------------------------------------------------------------------
// execute / readRange / writeRange 的守卫分支（直接构造请求）
// -------------------------------------------------------------------------

func TestExecuteGuards(t *testing.T) {
	srv := newSim(t)
	dt := mustArea(t, "dt")
	ix := mustArea(t, "ix")
	x := mustArea(t, "x")

	cases := []struct {
		name string
		req  mewcodec.Request
		code byte
	}{
		{"WCS without contacts", mewcodec.Request{Cmd: mewcodec.CmdWriteContactOne}, 0x61},
		{"WCS negative word", mewcodec.Request{
			Cmd: mewcodec.CmdWriteContactOne, Contacts: []mewcodec.Contact{{Area: x, Word: -1}},
		}, 0x66},
		{"WCS bit above 15", mewcodec.Request{
			Cmd: mewcodec.CmdWriteContactOne, Contacts: []mewcodec.Contact{{Area: x, Word: 0, Bit: 16}},
		}, 0x66},
		{"RCS without contacts", mewcodec.Request{Cmd: "RCS"}, 0x61},
		{"WCP negative word", mewcodec.Request{
			Cmd: "WCP", Contacts: []mewcodec.Contact{{Area: x, Word: -1}},
		}, 0x66},
		{"unsupported command", mewcodec.Request{Cmd: "ZZ"}, 0x42},
		{"read too many words", mewcodec.Request{
			Cmd: mewcodec.CmdReadData, Area: dt, Start: 0, End: 24,
		}, 0x66},
		{"read non-positive span", mewcodec.Request{
			Cmd: mewcodec.CmdReadData, Area: dt, Start: 0, End: -1,
		}, 0x66},
		// 索引寄存器只有一个字：读 ID 的宽度去读 IX 会在第二个字上越界。
		{"read index past width", mewcodec.Request{
			Cmd: mewcodec.CmdReadData, Area: ix, Start: 0, End: 1,
		}, 0x66},
		{"write non-positive span", mewcodec.Request{
			Cmd: mewcodec.CmdWriteData, Area: dt, Start: 5, End: 4,
		}, 0x66},
		{"write data length mismatch", mewcodec.Request{
			Cmd: mewcodec.CmdWriteData, Area: dt, Start: 0, End: 1, Data: []byte{0},
		}, 0x66},
		{"WDIX carrying two words", mewcodec.Request{
			Cmd: mewcodec.CmdWriteData, Area: ix, Start: 0, End: 1, Data: []byte{0, 1, 2, 3},
		}, 0x61},
		{"WDID carrying one word", mewcodec.Request{
			Cmd: mewcodec.CmdWriteData, Area: mustArea(t, "id"), Start: 0, End: 0, Data: []byte{0, 1},
		}, 0x61},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.mu.Lock()
			_, code := srv.execute(tc.req)
			srv.mu.Unlock()
			if code != tc.code {
				t.Fatalf("code = %02XH, want %02XH", code, tc.code)
			}
		})
	}
}

func TestWriteRangeRejectsOutOfRangeSlot(t *testing.T) {
	srv := newSim(t)
	ix := mustArea(t, "ix")
	dt := mustArea(t, "dt")

	// 索引区越界：IX 只有一个字，第二个字的写入必须被拒。
	if srv.writeRange(mewcodec.Request{Area: ix, Start: 0, End: 4, Data: make([]byte, 10)}) {
		t.Fatal("writeRange accepted an out-of-range index slot")
	}
	// n 与数据长度自洽时正常写。
	if !srv.writeRange(mewcodec.Request{Area: dt, Start: 0, End: 0, Data: []byte{0x12, 0x34}}) {
		t.Fatal("writeRange rejected a valid word write")
	}
	if got := srv.Word("dt", 0); got != 0x1234 {
		t.Fatalf("DT0 = %04X, want 1234", got)
	}
}

// -------------------------------------------------------------------------
// wordAt / setWordAt 的边界
// -------------------------------------------------------------------------

func TestWordAtEdges(t *testing.T) {
	srv := newSim(t)
	ix := mustArea(t, "ix")
	x := mustArea(t, "x")

	if _, ok := srv.wordAt(ix, -1); ok {
		t.Fatal("wordAt must reject a negative address")
	}
	// 字区也要拒绝负地址，否则负偏移会悄悄写进一张新表。
	if _, ok := srv.wordAt(mustArea(t, "dt"), -1); ok {
		t.Fatal("wordAt must reject a negative address on a word area")
	}
	if _, ok := srv.wordAt(ix, 1); ok {
		t.Fatal("wordAt must reject an address past the index register width")
	}
	if v, ok := srv.wordAt(ix, 0); !ok || v != 0 {
		t.Fatalf("wordAt(ix,0) = %04X,%v want 0,true", v, ok)
	}

	// 接点区按字读就是 16 位位图。
	srv.SetBit("x", 0, true)
	srv.SetBit("x", 15, true)
	if v, ok := srv.wordAt(x, 0); !ok || v != 0x8001 {
		t.Fatalf("wordAt(x,0) = %04X,%v want 8001,true", v, ok)
	}
	// 第二字的位号不落回第一字。
	if v, ok := srv.wordAt(x, 1); !ok || v != 0 {
		t.Fatalf("wordAt(x,1) = %04X,%v want 0,true", v, ok)
	}
}

func TestSetWordAtEdges(t *testing.T) {
	srv := newSim(t)
	ix := mustArea(t, "ix")
	x := mustArea(t, "x")

	if srv.setWordAt(ix, -1, 1) {
		t.Fatal("setWordAt must reject a negative address")
	}
	if _, ok := srv.wordAt(mustArea(t, "dt"), -1); ok {
		t.Fatal("wordAt must reject a negative address on a word area")
	}
	// 字区同样要拒绝负地址：否则负偏移会写进一张新表。
	if srv.setWordAt(mustArea(t, "dt"), -1, 1) {
		t.Fatal("setWordAt must reject a negative address on a word area")
	}
	if srv.setWordAt(ix, 1, 1) {
		t.Fatal("setWordAt must reject an address past the index register width")
	}

	// 接点区按字写：位图按位展开。
	if !srv.setWordAt(x, 0, 0x8001) {
		t.Fatal("setWordAt(x,0) rejected")
	}
	if !srv.Bit("x", 0) || !srv.Bit("x", 15) {
		t.Fatal("setWordAt did not set X0.0 and X0.15")
	}
	for _, b := range []int{1, 7, 14} {
		if srv.Bit("x", b) {
			t.Fatalf("X0.%d must stay clear", b)
		}
	}

	// 第二个字的位平面必须整体后移 16 位，不能与第一个字重叠。
	if !srv.setWordAt(x, 2, 0x0003) {
		t.Fatal("setWordAt(x,2) rejected")
	}
	if !srv.Bit("x", 2*16) || !srv.Bit("x", 2*16+1) {
		t.Fatal("setWordAt(x,2) did not set X2.0 and X2.1")
	}
	for _, b := range []int{2, 3} {
		if srv.Bit("x", b) {
			t.Fatalf("X0.%d must stay clear", b)
		}
	}

	// 字区正常写。
	if !srv.setWordAt(mustArea(t, "dt"), 2, 0xABCD) {
		t.Fatal("setWordAt(dt,2) rejected")
	}
	if got := srv.Word("dt", 2); got != 0xABCD {
		t.Fatalf("DT2 = %04X, want ABCD", got)
	}
}

// -------------------------------------------------------------------------
// contactValue / setContact 的边界
// -------------------------------------------------------------------------

func TestContactValueAndSetContactEdges(t *testing.T) {
	srv := newSim(t)
	x := mustArea(t, "x")
	tArea := mustArea(t, "t")
	ix := mustArea(t, "ix")

	// T/C 的接点没有位号：contact 号就是 word，bit 被忽略。
	if !srv.setContact(mewcodec.Contact{Area: tArea, Word: 7, Value: true, HasValue: true}) {
		t.Fatal("setContact(T7) rejected")
	}
	if !srv.contactValue(mewcodec.Contact{Area: tArea, Word: 7}) {
		t.Fatal("contactValue(T7) = false, want true")
	}
	// C 与 T 同一套编号规则（全十进制、无位号）。
	cArea := mustArea(t, "c")
	if !srv.setContact(mewcodec.Contact{Area: cArea, Word: 999, Value: true, HasValue: true}) {
		t.Fatal("setContact(C999) rejected")
	}
	if !srv.contactValue(mewcodec.Contact{Area: cArea, Word: 999}) {
		t.Fatal("contactValue(C999) = false, want true")
	}
	if srv.contactValue(mewcodec.Contact{Area: cArea, Word: 998}) {
		t.Fatal("contactValue(C998) = true, want false")
	}

	// 负字号被拒。
	if srv.setContact(mewcodec.Contact{Area: x, Word: -1}) {
		t.Fatal("setContact must reject a negative word")
	}
	// 位号越界被拒。
	if srv.setContact(mewcodec.Contact{Area: x, Word: 0, Bit: 16}) {
		t.Fatal("setContact must reject bit 16")
	}
	if srv.setContact(mewcodec.Contact{Area: x, Word: 0, Bit: -1}) {
		t.Fatal("setContact must reject bit -1")
	}
	// 合法位号落到 word*16+bit。
	if !srv.setContact(mewcodec.Contact{Area: x, Word: 2, Bit: 3, Value: true, HasValue: true}) {
		t.Fatal("setContact(X2.3) rejected")
	}
	if !srv.Bit("x", 2*16+3) {
		t.Fatal("setContact(X2.3) did not land on contact 35")
	}
	if !srv.contactValue(mewcodec.Contact{Area: x, Word: 2, Bit: 3}) {
		t.Fatal("contactValue(X2.3) = false, want true")
	}
	if srv.contactValue(mewcodec.Contact{Area: x, Word: 2, Bit: 2}) {
		t.Fatal("contactValue(X2.2) = true, want false")
	}

	// indexSlot 的契约：ID 的 0/1 号分别落到 IX 与 IY 的 0 号；其它索引区
	// 原样保留序号。
	if key, slot := indexSlot(mustArea(t, "id"), 0); key != "ix" || slot != 0 {
		t.Fatalf("indexSlot(id,0) = %q,%d want ix,0", key, slot)
	}
	if key, slot := indexSlot(mustArea(t, "id"), 1); key != "iy" || slot != 0 {
		t.Fatalf("indexSlot(id,1) = %q,%d want iy,0", key, slot)
	}
	if key, slot := indexSlot(ix, 5); key != "ix" || slot != 5 {
		t.Fatalf("indexSlot(ix,5) = %q,%d want ix,5", key, slot)
	}
}

// -------------------------------------------------------------------------
// parseStationOf
// -------------------------------------------------------------------------

func TestParseStationOf(t *testing.T) {
	if _, err := parseStationOf([]byte("%0")); err == nil {
		t.Fatal("a frame shorter than 3 bytes must not yield a station")
	}
	if _, err := parseStationOf([]byte("%ZZ#RD")); err == nil {
		t.Fatal("non-decimal station text must not yield a station")
	}
	if _, err := parseStationOf([]byte("% 1#RD")); err == nil {
		t.Fatal("a one-character station field must not yield a station")
	}
	st, err := parseStationOf([]byte("%01#RDD0000000002"))
	if err != nil || st != 1 {
		t.Fatalf("station = %v,%v want 1,nil", st, err)
	}
	if st, err := parseStationOf([]byte("%FF#RD")); err != nil || st != mewcodec.Broadcast {
		t.Fatalf("broadcast station = %v,%v want 255,nil", st, err)
	}
}

// -------------------------------------------------------------------------
// handle / tcpStream：可控失败的 net.Conn
// -------------------------------------------------------------------------

type stubAddr struct{}

func (stubAddr) Network() string { return "stub" }
func (stubAddr) String() string  { return "stub" }

type stubConn struct {
	rd       []byte
	readErr  error
	writeErr error
	wrote    bytes.Buffer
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
	return c.wrote.Write(p)
}

func (c *stubConn) Close() error                     { c.closes++; return nil }
func (c *stubConn) LocalAddr() net.Addr              { return stubAddr{} }
func (c *stubConn) RemoteAddr() net.Addr             { return stubAddr{} }
func (c *stubConn) SetDeadline(time.Time) error      { return nil }
func (c *stubConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubConn) SetWriteDeadline(time.Time) error { return nil }

// 读错误不是 EOF 时打一条 debug 日志再返回：连接必须被关闭。
func TestHandleNonEOFReadError(t *testing.T) {
	srv := newSim(t)
	c := &stubConn{readErr: errors.New("connection reset by peer")}
	srv.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
}

// 应答写失败时 handle 必须返回，而不是继续读下一帧。
func TestHandleWriteFailure(t *testing.T) {
	srv := newSim(t)
	c := &stubConn{rd: frameOf("%01#RDD0000000002"), writeErr: errors.New("broken pipe")}
	srv.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
	if c.wrote.Len() != 0 {
		t.Fatalf("wrote %q despite write error", c.wrote.String())
	}
}

// 站号不是本机的请求被跳过，连接继续处理下一帧。
func TestHandleSkipsForeignStation(t *testing.T) {
	srv := newSim(t)
	rd := append(frameOf("%02#RDD0000000002"), frameOf("%01#RDD0000000002")...)
	c := &stubConn{rd: rd}
	srv.handle(c)

	out := c.wrote.Bytes()
	if bytes.Count(out, []byte{mewcodec.Terminator}) != 1 {
		t.Fatalf("responses = %q, want exactly one", out)
	}
	resp, err := mewcodec.ParseResponse(out)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Station != 1 {
		t.Fatalf("response station = %d, want 1", int(resp.Station))
	}
	if resp.ErrCode != 0 {
		t.Fatalf("response carries error %02XH", resp.ErrCode)
	}
}

func TestStreamAdapterErrors(t *testing.T) {
	if err := (&tcpStream{conn: &stubConn{writeErr: errors.New("boom")}}).Write([]byte("x")); err == nil {
		t.Fatal("Write must surface the underlying error")
	}
	c := &stubConn{}
	st := &tcpStream{conn: c}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
}

// 两条合法帧必须各自得到应答：写成「写成功就返回」时只会回第一条。
func TestHandleTwoFrames(t *testing.T) {
	srv := newSim(t)
	srv.SetWord("dt", 0, 0x00AA)
	srv.SetWord("dt", 1, 0x00BB)
	rd := append(frameOf("%01#RDD00000000"), frameOf("%01#RDD0000100001")...)
	c := &stubConn{rd: rd}
	srv.handle(c)

	out := c.wrote.Bytes()
	if bytes.Count(out, []byte{mewcodec.Terminator}) != 2 {
		t.Fatalf("responses = %q, want exactly two", out)
	}
}

// 一个空闲连接不能把整个从站堵住：accept 循环必须把每条连接交给独立的
// goroutine。串行处理时，先连上但不发数据的客户端会让后来者永远等不到应答。
func TestServerServesIdleConnection(t *testing.T) {
	srv := newSim(t)
	idle := dialRaw(t, srv) // 保持打开，一个字节都不发
	_ = idle

	conn := dialRaw(t, srv)
	if _, err := conn.Write(frameOf("%01#RDD0000000000")); err != nil {
		t.Fatalf("write: %v", err)
	}
	resp := expectOK(t, readFrameOf(t, conn))
	if resp.Station != 1 {
		t.Fatalf("response station = %d, want 1", int(resp.Station))
	}
}

// 站号路由：只有本机站号的请求被应答，响应里回显的也是本机站号。
func TestServerStationRouting(t *testing.T) {
	srv, err := NewServerStation("127.0.0.1:0", 7)
	if err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	conn := dialRaw(t, srv)

	if _, err := conn.Write(frameOf("%01#RDD0000000000")); err != nil {
		t.Fatalf("write: %v", err)
	}
	silence(t, conn)

	resp := expectOK(t, roundTripFrame(t, conn, "%07#RDD0000000000"))
	if resp.Station != 7 {
		t.Fatalf("response station = %d, want 7", int(resp.Station))
	}
}

// -------------------------------------------------------------------------
// 真实 TCP 上的帧边界
// -------------------------------------------------------------------------

// 头部之前的噪声必须被丢弃，随后的一整帧仍要正确处理。
func TestReaderDropsLeadingNoise(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	payload := append([]byte("garbage!"), frameOf("%01#RDD0000000002")...)
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	resp := expectOK(t, readFrameOf(t, conn))
	if resp.Station != 1 {
		t.Fatalf("station = %d, want 1", int(resp.Station))
	}
}

// 两条帧粘在同一个 TCP 段里：第二条不能被吞掉，也不能错位。
func TestReaderStickyFrames(t *testing.T) {
	srv := newSim(t)
	srv.SetWord("dt", 0, 0x00AA)
	srv.SetWord("dt", 1, 0x00BB)
	conn := dialRaw(t, srv)

	payload := append(frameOf("%01#RDD0000000000"), frameOf("%01#RDD0000100001")...)
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	if r := expectOK(t, readFrameOf(t, conn)); r.Data != "AA00" {
		t.Fatalf("first frame = %q, want AA00", r.Data)
	}
	if r := expectOK(t, readFrameOf(t, conn)); r.Data != "BB00" {
		t.Fatalf("second frame = %q, want BB00", r.Data)
	}
}

// 一段迟迟没有 CR 的数据（超过单帧上限）必须让连接断开，而不是无限吞字节。
func TestReaderOversizedFrameDropsConnection(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// 以头开始，随后全是非 CR 字节，长度超过 MaxFrame。
	payload := make([]byte, mewcodec.MaxFrame+64)
	payload[0] = mewcodec.Header
	for i := 1; i < len(payload); i++ {
		payload[i] = 'A'
	}
	if _, err := conn.Write(payload); err != nil {
		// 对端提前关闭时写会失败，同样算通过。
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := conn.Read(buf); err != nil {
			return // 连接被从站关闭，符合预期
		}
	}
}

// 并发连接：内存表读写必须串行化，-race 下无告警。
func TestConcurrentClients(t *testing.T) {
	srv := newSim(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conn, err := net.Dial("tcp", srv.Addr())
			if err != nil {
				t.Errorf("dial %d: %v", i, err)
				return
			}
			defer conn.Close()

			// 每个客户端先写自己的字，再读回，验证互不串扰。
			body := fmt.Sprintf("%%01#WDD%05d%05dEFBE", i, i)
			if _, err := conn.Write(frameOf(body)); err != nil {
				t.Errorf("client %d write: %v", i, err)
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			buf := make([]byte, 0, 32)
			one := make([]byte, 1)
			for {
				n, err := conn.Read(one)
				if err != nil || n == 0 {
					t.Errorf("client %d read ack: %v", i, err)
					return
				}
				buf = append(buf, one[0])
				if one[0] == mewcodec.Terminator {
					break
				}
			}
			if _, err := mewcodec.ParseResponse(buf); err != nil {
				t.Errorf("client %d parse ack %q: %v", i, buf, err)
				return
			}
			if got := srv.Word("dt", i); got != 0xBEEF {
				t.Errorf("client %d left DT%d = %04X", i, i, got)
			}
		}(i)
	}
	wg.Wait()
}
