package facon

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 走的是「驱动 +
// 从站」的端到端回环，只覆盖主站真正会发出的那些帧；从站的另一半职责是
// **拒绝**坏帧、坏地址、坏计数，这些路径驱动永远不会发，只能直接构造。
//
// 三条测试纪律：
//
//  1. 能走真实 TCP 的走真实 TCP（帧边界、站号过滤、粘包）；
//  2. 真实 socket 上不可确定性触发的分支（应答写失败、读错误种类）用
//     stub net.Conn 注入；
//  3. 纯内存函数（wordAt/setWordAt/readBits/writeBits/decodeWords）直接调，
//     把「请求结构本身不合法」的入参原样构造出来——这些是导出类型的契约
//     边界，不是实现细节。

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	faconcodec "uic/internal/codec/facon"
)

// mustArea 从 codec 查一个区，查不到就让测试失败。
func mustArea(t *testing.T, name string) faconcodec.Area {
	t.Helper()
	area, ok := faconcodec.Lookup(name)
	if !ok {
		t.Fatalf("no facon area named %q", name)
	}
	return area
}

// rawFrame 把「站号 + 命令码 + 正文」补成线上字节（STX...LRC ETX）。
func rawFrame(body string) []byte {
	frame := append([]byte{faconcodec.STX}, []byte(body)...)
	return faconcodec.AppendLRC(frame)
}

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

// readFrameOf 读到 ETX 为止，返回整帧（含 ETX）。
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
		if one[0] == faconcodec.ETX {
			return buf
		}
	}
}

// roundTripFrame 发一帧并读回应答原始字节。
func roundTripFrame(t *testing.T, conn net.Conn, body string) []byte {
	t.Helper()
	if _, err := conn.Write(rawFrame(body)); err != nil {
		t.Fatalf("write %q: %v", body, err)
	}
	return readFrameOf(t, conn)
}

// expectOK 断言这是一条无错应答并返回解析结果。
func expectOK(t *testing.T, raw []byte) faconcodec.Response {
	t.Helper()
	resp, err := faconcodec.ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse response %q: %v", raw, err)
	}
	if !resp.OK() {
		t.Fatalf("response %q carries error %c, want success", raw, resp.ErrCode)
	}
	return resp
}

// expectErrCode 断言这是一条指定错误码的异常应答。
func expectErrCode(t *testing.T, raw []byte, want byte) {
	t.Helper()
	resp, err := faconcodec.ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse response %q: %v", raw, err)
	}
	if resp.ErrCode != want {
		t.Fatalf("error code = %c, want %c (raw %q)", resp.ErrCode, want, raw)
	}
}

// silence 断言在短窗口内没有应答。
func silence(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err == nil && n > 0 {
		t.Fatalf("expected silence, got %x", buf[:n])
	}
}

// -------------------------------------------------------------------------
// 构造与站号校验
// -------------------------------------------------------------------------

func TestNewServerStationValidation(t *testing.T) {
	for _, station := range []int{255, 1000, -1} {
		if srv, err := NewServerStation("127.0.0.1:0", station); err == nil {
			_ = srv.Close()
			t.Fatalf("station %d must be rejected", station)
		}
	}
	// 广播站号（0）是合法站号：Validate 对它有豁免。
	srv, err := NewServerStation("127.0.0.1:0", int(faconcodec.Broadcast))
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

func TestSetWordAndWordGuards(t *testing.T) {
	srv := newSim(t)

	srv.SetWord("d", 5, 0x1234)
	if got := srv.Word("d", 5); got != 0x1234 {
		t.Fatalf("D5 = %04X, want 1234", got)
	}
	// 别名 "dr" 落到规范键 d。
	srv.SetWord("dr", 7, 0x9999)
	if got := srv.Word("d", 7); got != 0x9999 {
		t.Fatalf("D7 via alias = %04X, want 9999", got)
	}

	// 位区不能当字区写：SetWord 静默拒绝，Word 读回 0。
	srv.word[""] = map[int]uint16{0: 0xDEAD}
	srv.SetWord("m", 0, 0xFFFF)
	if got := srv.Word("m", 0); got != 0 {
		t.Fatalf("bit area as word = %04X, want 0", got)
	}
	// 未知区不能落到空键表上。
	srv.SetWord("bogus", 0, 1)
	if got := srv.word[""][0]; got != 0xDEAD {
		t.Fatalf("unknown area wrote into the empty-key table: %04X", got)
	}
	if got := srv.Word("bogus", 0); got != 0 {
		t.Fatalf("unknown area = %04X, want 0", got)
	}
}

func TestSetBitAndBitGuards(t *testing.T) {
	srv := newSim(t)

	srv.SetBit("m", 100, true)
	if !srv.Bit("m", 100) {
		t.Fatal("M100 should be set")
	}
	srv.SetBit("m", 100, false)
	if srv.Bit("m", 100) {
		t.Fatal("M100 should be clear")
	}
	if srv.Bit("m", 101) {
		t.Fatal("M101 must stay clear")
	}

	// 字区不能当位区写：SetBit 必须拒绝，且不得为它建位表。
	srv.SetBit("d", 0, true)
	if srv.bit["d"] != nil {
		t.Fatal("SetBit created a bit table for a word area")
	}
	// 字区不能当位区读：即便底层有值，Bit 也必须拒绝。
	srv.bit["d"] = map[int]bool{0: true}
	if srv.Bit("d", 0) {
		t.Fatal("word area as bit = true, want false")
	}

	// 未知区不能落到空键表上。
	srv.bit[""] = map[int]bool{1: true}
	srv.SetBit("bogus", 1, false)
	if !srv.bit[""][1] {
		t.Fatal("unknown area wrote into the empty-key bit table")
	}
	if srv.Bit("bogus", 1) {
		t.Fatal("unknown area must read back false")
	}
}

// -------------------------------------------------------------------------
// 位区按点读写（44H/45H）
// -------------------------------------------------------------------------

func TestWireBitRoundTrip(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// 45H：从 M0100 起写 4 个点。
	expectOK(t, roundTripFrame(t, conn, "01"+"45"+"04"+"M0100"+"1011"))
	want := []bool{true, false, true, true}
	for i, w := range want {
		if got := srv.Bit("m", 100+i); got != w {
			t.Fatalf("M%d = %v, want %v", 100+i, got, w)
		}
	}

	// 44H：读回同 4 个点。
	resp := expectOK(t, roundTripFrame(t, conn, "01"+"44"+"04"+"M0100"))
	if resp.Data != "1011" {
		t.Fatalf("M0100.. = %q, want 1011", resp.Data)
	}
	if resp.Cmd != faconcodec.CmdReadBits {
		t.Fatalf("echoed cmd = %q, want %q", resp.Cmd, faconcodec.CmdReadBits)
	}

	// 计数 00H 表示 256 点：首尾各置一位，其余必须全是 0。用一个尚未写过
	// 的区（Y），避免上面 M0100.. 的残留污染这次断言。
	srv.SetBit("y", 0, true)
	srv.SetBit("y", 255, true)
	resp = expectOK(t, roundTripFrame(t, conn, "01"+"44"+"00"+"Y0000"))
	if len(resp.Data) != 256 {
		t.Fatalf("256-point read returned %d chars", len(resp.Data))
	}
	if resp.Data[0] != '1' || resp.Data[255] != '1' {
		t.Fatalf("256-point read endpoints = %c..%c, want 1..1", resp.Data[0], resp.Data[255])
	}
	for i := 1; i < 255; i++ {
		if resp.Data[i] != '0' {
			t.Fatalf("point %d = %c, want 0", i, resp.Data[i])
		}
	}
}

// 45H 的计数 "00" 与 44H 一样表示 256 点。这条路径只写不读，必须单独
// 构造：一帧正文 263 字符，只有从站真的把 00 当 256 才会接受。
func TestWireWrite256Bits(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// X0 = 1，X255 = 1，其余 0；每 16 点里第 0 位为 1 便于验证位平面。
	bits := make([]byte, 256)
	for i := range bits {
		bits[i] = '0'
	}
	bits[0] = '1'
	bits[255] = '1'
	body := "01" + "45" + "00" + "X0000" + string(bits)
	expectOK(t, roundTripFrame(t, conn, body))

	if !srv.Bit("x", 0) || !srv.Bit("x", 255) {
		t.Fatal("count 00H write did not land on X0/X255")
	}
	if srv.Bit("x", 1) || srv.Bit("x", 128) {
		t.Fatal("count 00H write leaked into X1/X128")
	}
}

// 45H 计数非法但正文恰好凑满 256 点：ParseCount 出错时返回 0，会被「00=256」
// 改写成 256，再被长度守卫放行——只有计数错误本身被拒绝才回 '2'。这条用例
// 专门盯住「计数解析失败必须立即拒绝」，不能被后面的长度检查兜底掩盖。
func TestWireWriteBitsBadCountFullPayload(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	payload := strings.Repeat("0", 256)
	body := "01" + "45" + "GG" + "M0000" + payload // 263 字符，长度守卫会放行
	expectErrCode(t, roundTripFrame(t, conn, body), '2')
	// 计数被拒后不得落盘。
	if srv.Bit("m", 0) {
		t.Fatal("bad-count write must not land on M0")
	}
}

// -------------------------------------------------------------------------
// 字区读写（46H/47H）
// -------------------------------------------------------------------------

func TestWireWordRoundTrip(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	// 47H：写 D0..1，高字节在前。
	expectOK(t, roundTripFrame(t, conn, "01"+"47"+"02"+"D00000"+"1234"+"5678"))
	if w0, w1 := srv.Word("d", 0), srv.Word("d", 1); w0 != 0x1234 || w1 != 0x5678 {
		t.Fatalf("D = %04X/%04X, want 1234/5678", w0, w1)
	}
	resp := expectOK(t, roundTripFrame(t, conn, "01"+"46"+"02"+"D00000"))
	if resp.Data != "12345678" {
		t.Fatalf("D read = %q, want 12345678", resp.Data)
	}

	// 两位区码 RT 是 2 字母 + 4 位十进制。
	expectOK(t, roundTripFrame(t, conn, "01"+"47"+"01"+"RT0000"+"ABCD"))
	if got := srv.Word("rt", 0); got != 0xABCD {
		t.Fatalf("RT0 = %04X, want ABCD", got)
	}
	resp = expectOK(t, roundTripFrame(t, conn, "01"+"46"+"01"+"RT0000"))
	if resp.Data != "ABCD" {
		t.Fatalf("RT read = %q, want ABCD", resp.Data)
	}

	// 位区加 W 前缀按字寻址：写 Y 区字号 0 = 0xAAAA。
	expectOK(t, roundTripFrame(t, conn, "01"+"47"+"01"+"WY0000"+"AAAA"))
	for i := 0; i < 16; i++ {
		want := i%2 == 1
		if got := srv.Bit("y", i); got != want {
			t.Fatalf("Y%d = %v, want %v", i, got, want)
		}
	}
	resp = expectOK(t, roundTripFrame(t, conn, "01"+"46"+"01"+"WY0000"))
	if resp.Data != "AAAA" {
		t.Fatalf("WY read = %q, want AAAA", resp.Data)
	}
}

// -------------------------------------------------------------------------
// 状态与 RUN/STOP（40H/41H）
// -------------------------------------------------------------------------

func TestWireStatusAndRunStop(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	resp := expectOK(t, roundTripFrame(t, conn, "01"+"40"))
	if resp.Data != "000000" {
		t.Fatalf("status data = %q, want 000000", resp.Data)
	}

	for _, v := range []string{"0", "1"} {
		if resp := expectOK(t, roundTripFrame(t, conn, "01"+"41"+v)); resp.Data != "" {
			t.Fatalf("run/stop %q data = %q, want empty", v, resp.Data)
		}
	}
	// 正文必须是单个 '0'/'1'。
	expectErrCode(t, roundTripFrame(t, conn, "01"+"41"+"2"), '2')
	expectErrCode(t, roundTripFrame(t, conn, "01"+"41"), '2')
	expectErrCode(t, roundTripFrame(t, conn, "01"+"41"+"10"), '2')
}

// 未知命令码回 '4' 且原样回显。
func TestWireUnsupportedCommand(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	raw := roundTripFrame(t, conn, "01"+"48"+"00")
	expectErrCode(t, raw, '4')
	resp, err := faconcodec.ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Cmd != "48" {
		t.Fatalf("echoed cmd = %q, want 48", resp.Cmd)
	}
}

// -------------------------------------------------------------------------
// 坏正文（错误码 '2'/'A'）
// -------------------------------------------------------------------------

func TestWireBadBodies(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	cases := []struct {
		name string
		body string
		code byte
	}{
		{"read bits empty body", "01" + "44", '2'},
		{"read bits one-char body", "01" + "44" + "0", '2'},
		{"read bits bad count", "01" + "44" + "ZZ" + "M0100", '2'},
		{"read bits short address", "01" + "44" + "04" + "M010", '2'},
		{"read bits unknown area", "01" + "44" + "04" + "Q0100", 'A'},
		{"read bits word area", "01" + "44" + "04" + "D0100", 'A'},

		{"write bits empty body", "01" + "45", '2'},
		{"write bits bad count", "01" + "45" + "GG" + "M0100" + "11", '2'},
		{"write bits short data", "01" + "45" + "04" + "M0100" + "10", '2'},
		{"write bits unknown area", "01" + "45" + "02" + "Q0100" + "10", 'A'},
		{"write bits word area", "01" + "45" + "02" + "D0100" + "10", 'A'},

		{"read words short body", "01" + "46" + "01", '2'},
		{"read words zero count", "01" + "46" + "00" + "D0000", '2'},
		{"read words count over max", "01" + "46" + "41" + "D00000", '2'},
		{"read words unknown area", "01" + "46" + "01" + "Q00000", '2'},

		{"write words short body", "01" + "47" + "01", '2'},
		{"write words bad count", "01" + "47" + "XX" + "D00000" + "1234", '2'},
		{"write words payload short", "01" + "47" + "02" + "D00000" + "1234", '2'},
		{"write words payload long", "01" + "47" + "01" + "D00000" + "12345678", '2'},
		{"write words bad hex", "01" + "47" + "01" + "D00000" + "12G4", '2'},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expectErrCode(t, roundTripFrame(t, conn, tc.body), tc.code)
		})
	}
}

// -------------------------------------------------------------------------
// respond：坏帧、站号过滤、命令回显
// -------------------------------------------------------------------------

func TestRespondMalformedRequest(t *testing.T) {
	srv := newSim(t)

	corruptLRC := func(body string) []byte {
		bad := rawFrame(body)
		at := len(bad) - 3
		if bad[at] == '0' {
			bad[at] = '1'
		} else {
			bad[at] = '0'
		}
		return bad
	}

	cases := []struct {
		name   string
		raw    []byte
		silent bool
		code   byte
		cmd    string
	}{
		{"too short", []byte{faconcodec.STX}, true, 0, ""},
		{"bad station text", rawFrame("0G" + "44" + "04M0100"), true, 0, ""},
		{"bad LRC own station", corruptLRC("01" + "44" + "04M0100"), false, '4', "44"},
		{"bad LRC unknown cmd", corruptLRC("01" + "48" + "00"), false, '4', "48"},
		{"bad LRC foreign station", corruptLRC("02" + "44" + "04M0100"), true, 0, ""},
		{"foreign station", rawFrame("02" + "44" + "04M0100"), true, 0, ""},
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
			raw := readFrameOf(t, conn)
			expectErrCode(t, raw, tc.code)
			resp, err := faconcodec.ParseResponse(raw)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if resp.Cmd != tc.cmd {
				t.Fatalf("echoed cmd = %q, want %q", resp.Cmd, tc.cmd)
			}
		})
	}
}

// -------------------------------------------------------------------------
// execute / readBits / writeBits 的守卫分支（直接构造请求）
// -------------------------------------------------------------------------

func TestExecuteGuards(t *testing.T) {
	srv := newSim(t)
	m := mustArea(t, "m")

	cases := []struct {
		name string
		req  faconcodec.Request
		code byte
	}{
		{"read bits no body", faconcodec.Request{Cmd: faconcodec.CmdReadBits}, '2'},
		{"read bits bad count", faconcodec.Request{
			Cmd: faconcodec.CmdReadBits, Data: "ZZ",
		}, '2'},
		{"read bits short address", faconcodec.Request{
			Cmd: faconcodec.CmdReadBits, Data: "04M01",
		}, '2'},
		{"write bits no body", faconcodec.Request{Cmd: faconcodec.CmdWriteBits}, '2'},
		{"write bits bad count", faconcodec.Request{
			Cmd: faconcodec.CmdWriteBits, Data: "GG",
		}, '2'},
		{"read words short body", faconcodec.Request{
			Cmd: faconcodec.CmdReadWords, Data: "01D0",
		}, '2'},
		{"write words short body", faconcodec.Request{
			Cmd: faconcodec.CmdWriteWords, Data: "01D0",
		}, '2'},
		{"write words payload mismatch", faconcodec.Request{
			Cmd: faconcodec.CmdWriteWords, Data: "02D00000" + "1234",
		}, '2'},
		{"write words bad hex", faconcodec.Request{
			Cmd: faconcodec.CmdWriteWords, Data: "01D00000" + "12G4",
		}, '2'},
		{"run/stop no data", faconcodec.Request{Cmd: faconcodec.CmdRunStop}, '2'},
		{"unsupported", faconcodec.Request{Cmd: "48"}, '4'},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.mu.Lock()
			_, code := srv.execute(tc.req)
			srv.mu.Unlock()
			if code != tc.code {
				t.Fatalf("code = %c, want %c", code, tc.code)
			}
		})
	}

	// 位区地址落在字区上：'A'。
	srv.mu.Lock()
	_, code := srv.execute(faconcodec.Request{Cmd: faconcodec.CmdReadBits, Data: "04D0100"})
	srv.mu.Unlock()
	if code != 'A' {
		t.Fatalf("read bits on word area = %c, want A", code)
	}

	// 越界读（负起点不可能从线上来，直接构造）：'A'。
	if _, ok := srv.readBits(m, -1, 1); ok {
		t.Fatal("readBits must reject a negative start")
	}
	srv.mu.Lock()
	_, code = srv.execute(faconcodec.Request{Cmd: faconcodec.CmdReadBits, Data: "00Q0100"})
	srv.mu.Unlock()
	if code != 'A' {
		t.Fatalf("read bits unknown area = %c, want A", code)
	}
}

func TestReadBitsWriteBitsGuards(t *testing.T) {
	srv := newSim(t)
	m := mustArea(t, "m")

	for _, tc := range []struct {
		name  string
		start int
		count int
	}{
		{"negative start", -1, 1},
		{"zero count", 0, 0},
		{"count over max", 0, faconcodec.MaxBits + 1},
	} {
		if _, ok := srv.readBits(m, tc.start, tc.count); ok {
			t.Fatalf("%s: readBits accepted the request", tc.name)
		}
	}

	if srv.writeBits(m, -1, "1") {
		t.Fatal("writeBits must reject a negative start")
	}
	if srv.writeBits(m, 0, "") {
		t.Fatal("writeBits must reject empty data")
	}
	if srv.writeBits(m, 0, "1x0") {
		t.Fatal("writeBits must reject a non-bit digit")
	}

	// 合法的两位写入。
	if !srv.writeBits(m, 5, "10") {
		t.Fatal("writeBits rejected a valid write")
	}
	if !srv.Bit("m", 5) || srv.Bit("m", 6) {
		t.Fatal("writeBits did not land on M5/M6")
	}
}

func TestWordAtSetWordAtGuards(t *testing.T) {
	srv := newSim(t)
	m := mustArea(t, "m")
	d := mustArea(t, "d")

	if _, ok := srv.wordAt(d, -1); ok {
		t.Fatal("wordAt must reject a negative address")
	}
	if srv.setWordAt(d, -1, 1) {
		t.Fatal("setWordAt must reject a negative address")
	}

	// 位区按字：位图按位展开，第二个字的位平面整体后移 16 位。
	if !srv.setWordAt(m, 0, 0x8001) {
		t.Fatal("setWordAt(m,0) rejected")
	}
	if v, ok := srv.wordAt(m, 0); !ok || v != 0x8001 {
		t.Fatalf("wordAt(m,0) = %04X,%v want 8001,true", v, ok)
	}
	if !srv.Bit("m", 0) || !srv.Bit("m", 15) {
		t.Fatal("setWordAt did not set M0 and M15")
	}
	if !srv.setWordAt(m, 2, 0x0003) {
		t.Fatal("setWordAt(m,2) rejected")
	}
	if !srv.Bit("m", 32) || !srv.Bit("m", 33) {
		t.Fatal("setWordAt(m,2) did not set M32 and M33")
	}
	if srv.Bit("m", 2) || srv.Bit("m", 3) {
		t.Fatal("setWordAt(m,2) leaked into M2/M3")
	}
	// 位平面按字号 16 位对齐：字 2 必须从 M32 起，而不是 M16 起。
	if v, ok := srv.wordAt(m, 2); !ok || v != 0x0003 {
		t.Fatalf("wordAt(m,2) = %04X,%v want 0003,true", v, ok)
	}

	// 纯字区正常写。
	if !srv.setWordAt(d, 4, 0xBEEF) {
		t.Fatal("setWordAt(d,4) rejected")
	}
	if got := srv.Word("d", 4); got != 0xBEEF {
		t.Fatalf("D4 = %04X, want BEEF", got)
	}
}

func TestParseWordHeadGuards(t *testing.T) {
	srv := newSim(t)

	if _, _, _, err := srv.parseWordHead("01D0"); err == nil {
		t.Fatal("parseWordHead must reject a short body")
	}
	if _, _, _, err := srv.parseWordHead("00D00000"); err == nil {
		t.Fatal("parseWordHead must reject count 0")
	}
	if _, _, _, err := srv.parseWordHead("41D00000"); err == nil {
		t.Fatal("parseWordHead must reject count over MaxWords")
	}
	if _, _, _, err := srv.parseWordHead("XXD00000"); err == nil {
		t.Fatal("parseWordHead must reject a non-hex count")
	}
	count, area, start, err := srv.parseWordHead("02D00003")
	if err != nil {
		t.Fatalf("parseWordHead: %v", err)
	}
	if count != 2 || area.Key != "d" || start != 3 {
		t.Fatalf("parseWordHead = %d,%q,%d want 2,d,3", count, area.Key, start)
	}
}

func TestDecodeWordsGuards(t *testing.T) {
	if _, err := decodeWords("123"); err == nil {
		t.Fatal("decodeWords must reject a non-multiple-of-4 length")
	}
	// 小写与数字都要接受。
	got, err := decodeWords("00af" + "10F0")
	if err != nil {
		t.Fatalf("decodeWords: %v", err)
	}
	if len(got) != 2 || got[0] != 0x00AF || got[1] != 0x10F0 {
		t.Fatalf("decodeWords = %04X, want 00AF 10F0", got)
	}
	// 非十六进制字符被拒。
	if _, err := decodeWords("00G0"); err == nil {
		t.Fatal("decodeWords must reject a non-hex digit")
	}
	// 空串是合法的空序列。
	if out, err := decodeWords(""); err != nil || len(out) != 0 {
		t.Fatalf("decodeWords(\"\") = %v,%v want empty,nil", out, err)
	}
}

func TestParseStationOfAndCommandOf(t *testing.T) {
	if _, err := parseStationOf([]byte{faconcodec.STX}); err == nil {
		t.Fatal("a frame shorter than 3 bytes must not yield a station")
	}
	if _, err := parseStationOf([]byte{faconcodec.STX, '0'}); err == nil {
		t.Fatal("a 2-byte frame must not yield a station")
	}
	if _, err := parseStationOf([]byte{faconcodec.STX, '0', 'G'}); err == nil {
		t.Fatal("non-hex station text must not yield a station")
	}
	if st, err := parseStationOf([]byte{faconcodec.STX, '0', '7', '4', '4'}); err != nil || st != 7 {
		t.Fatalf("station = %v,%v want 7,nil", st, err)
	}
	if commandOf([]byte{faconcodec.STX, '0', '1', '4'}) != "" {
		t.Fatal("a frame shorter than 5 bytes must not yield a command")
	}
	if got := commandOf([]byte{faconcodec.STX, '0', '1', '4', '4'}); got != "44" {
		t.Fatalf("commandOf = %q, want 44", got)
	}
	// 恰好 5 字节：仍要把第 4、5 字节当命令码（最后一字节是 ETX）。
	if got := commandOf([]byte{faconcodec.STX, '0', '1', '4', faconcodec.ETX}); got != "4\x03" {
		t.Fatalf("commandOf(5 bytes) = %q, want %q", got, "4\x03")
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
	c := &stubConn{rd: rawFrame("01" + "46" + "01D00000"), writeErr: errors.New("broken pipe")}
	srv.handle(c)
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
	if c.wrote.Len() != 0 {
		t.Fatalf("wrote %x despite write error", c.wrote.Bytes())
	}
}

// 两条合法帧必须各自得到应答：写成「写成功就返回」时只会回第一条。
func TestHandleTwoFrames(t *testing.T) {
	srv := newSim(t)
	srv.SetWord("d", 0, 0x00AA)
	srv.SetWord("d", 1, 0x00BB)
	rd := append(rawFrame("01"+"46"+"01D00000"), rawFrame("01"+"46"+"01D00001")...)
	c := &stubConn{rd: rd}
	srv.handle(c)

	out := c.wrote.Bytes()
	if bytes.Count(out, []byte{faconcodec.ETX}) != 2 {
		t.Fatalf("responses = %x, want exactly two", out)
	}
}

// 站号不是本机的请求被跳过，连接继续处理下一帧。
func TestHandleSkipsForeignStation(t *testing.T) {
	srv := newSim(t)
	rd := append(rawFrame("02"+"46"+"01D00000"), rawFrame("01"+"46"+"01D00000")...)
	c := &stubConn{rd: rd}
	srv.handle(c)

	out := c.wrote.Bytes()
	if bytes.Count(out, []byte{faconcodec.ETX}) != 1 {
		t.Fatalf("responses = %x, want exactly one", out)
	}
	resp, err := faconcodec.ParseResponse(out)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Station != 1 {
		t.Fatalf("response station = %d, want 1", int(resp.Station))
	}
	if !resp.OK() {
		t.Fatalf("response carries error %c", resp.ErrCode)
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

// -------------------------------------------------------------------------
// 真实 TCP 上的帧边界
// -------------------------------------------------------------------------

// STX 之前的噪声必须被丢弃，随后的一整帧仍要正确处理。
func TestReaderDropsLeadingNoise(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	payload := append([]byte("garbage!"), rawFrame("01"+"46"+"01D00000")...)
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
	srv.SetWord("d", 0, 0x00AA)
	srv.SetWord("d", 1, 0x00BB)
	conn := dialRaw(t, srv)

	payload := append(rawFrame("01"+"46"+"01D00000"), rawFrame("01"+"46"+"01D00001")...)
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	if r := expectOK(t, readFrameOf(t, conn)); r.Data != "00AA" {
		t.Fatalf("first frame = %q, want 00AA", r.Data)
	}
	if r := expectOK(t, readFrameOf(t, conn)); r.Data != "00BB" {
		t.Fatalf("second frame = %q, want 00BB", r.Data)
	}
}

// 一段迟迟没有 ETX 的数据（超过单帧上限）必须让连接断开。
func TestReaderOversizedFrameDropsConnection(t *testing.T) {
	srv := newSim(t)
	conn := dialRaw(t, srv)

	payload := make([]byte, faconcodec.MaxFrame+64)
	payload[0] = faconcodec.STX
	for i := 1; i < len(payload); i++ {
		payload[i] = 'A'
	}
	if _, err := conn.Write(payload); err != nil {
		return // 对端提前关闭时写会失败，同样算通过
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := conn.Read(buf); err != nil {
			return // 连接被从站关闭，符合预期
		}
	}
}

// 一个空闲连接不能把整个从站堵住：accept 循环必须把每条连接交给独立的
// goroutine。串行处理时，先连上但不发数据的客户端会让后来者永远等不到应答。
func TestServerServesIdleConnection(t *testing.T) {
	srv := newSim(t)
	_ = dialRaw(t, srv) // 保持打开，一个字节都不发

	conn := dialRaw(t, srv)
	if _, err := conn.Write(rawFrame("01" + "46" + "01D00000")); err != nil {
		t.Fatalf("write: %v", err)
	}
	resp := expectOK(t, readFrameOf(t, conn))
	if resp.Station != 1 {
		t.Fatalf("response station = %d, want 1", int(resp.Station))
	}
}

// 站号路由：只有本机站号的请求被应答，响应里回显的也是本机站号（HEX）。
func TestServerStationRouting(t *testing.T) {
	srv, err := NewServerStation("127.0.0.1:0", 7)
	if err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	conn := dialRaw(t, srv)

	if _, err := conn.Write(rawFrame("01" + "46" + "01D00000")); err != nil {
		t.Fatalf("write: %v", err)
	}
	silence(t, conn)

	resp := expectOK(t, roundTripFrame(t, conn, "07"+"46"+"01D00000"))
	if resp.Station != 7 {
		t.Fatalf("response station = %d, want 7", int(resp.Station))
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

			body := fmt.Sprintf("01"+"47"+"01"+"D%05d", i) + "BEEF"
			if _, err := conn.Write(rawFrame(body)); err != nil {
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
				if one[0] == faconcodec.ETX {
					break
				}
			}
			if _, err := faconcodec.ParseResponse(buf); err != nil {
				t.Errorf("client %d parse ack %x: %v", i, buf, err)
				return
			}
			if got := srv.Word("d", i); got != 0xBEEF {
				t.Errorf("client %d left D%d = %04X", i, i, got)
			}
		}(i)
	}
	wg.Wait()
}
