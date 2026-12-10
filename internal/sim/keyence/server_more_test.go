package keyence

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	keycodec "uic/internal/codec/keyence"
)

// 本文件补齐 server_test.go 没覆盖到的路径。分三层：
//
//   - 真实 TCP 回环（raw 客户端，自己组帧/收帧）：从站的线上语义——格式尾码、
//     继电器通道×100+位号、写保护、错误码、粘包与拆包、超长噪声断链；
//   - 进程内直接调用（SetWord/Word/SetDWord/.../execute/effectiveFormat）：
//     这些导出/未导出的状态机分支在真实链路上要么被上层驱动提前拦掉（越界
//     地址）、要么构造不出（负地址），只能直接喂；
//   - stub net.Conn 注入 handle：应答写失败这条路径在真实 socket 上不可确定性
//     触发（小应答第一次写几乎总是成功），用可控失败的 conn 替代。
//
// 既有 server_test.go 一行不改，helper（newSim）直接复用。

// -------------------------------------------------------------------------
// raw 客户端：真实 TCP + 自己切帧
// -------------------------------------------------------------------------

type rawUplink struct {
	t *testing.T
	c net.Conn
}

func dialRaw(t *testing.T, srv *Server) *rawUplink {
	t.Helper()
	c, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial sim: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return &rawUplink{t: t, c: c}
}

func (r *rawUplink) send(s string) {
	r.t.Helper()
	_ = r.c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.WriteString(r.c, s); err != nil {
		r.t.Fatalf("send %q: %v", s, err)
	}
}

// readFrame 读到 CR LF 为止（应答恒以这两个字节结尾）。
func (r *rawUplink) readFrame() string {
	r.t.Helper()
	var b []byte
	one := make([]byte, 1)
	for len(b) < 4096 {
		_ = r.c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.ReadFull(r.c, one); err != nil {
			r.t.Fatalf("read frame (got %q): %v", b, err)
		}
		b = append(b, one[0])
		if len(b) >= 2 && b[len(b)-2] == '\r' && b[len(b)-1] == '\n' {
			return string(b)
		}
	}
	r.t.Fatalf("frame too long: %q", b)
	return ""
}

// do 发一帧并读回应答。
func (r *rawUplink) do(req string) string {
	r.t.Helper()
	r.send(req)
	return r.readFrame()
}

// want 断言一帧应答等于期望值。
func (r *rawUplink) want(req, want string) {
	r.t.Helper()
	if got := r.do(req); got != want {
		r.t.Fatalf("respond(%q) = %q, want %q", req, got, want)
	}
}

// expectClosed 断言连接被服务端关闭（读到 EOF/重置，而不是超时）。
func (r *rawUplink) expectClosed() {
	r.t.Helper()
	_ = r.c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 128)
	for {
		n, err := r.c.Read(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				r.t.Fatal("connection stayed open (read timed out instead of closing)")
			}
			return
		}
		if n > 0 {
			r.t.Fatalf("unexpected data before close: %q", buf[:n])
		}
	}
}

// -------------------------------------------------------------------------
// 生命周期
// -------------------------------------------------------------------------

func TestNewServerListenError(t *testing.T) {
	// 端口已被占用：监听错误在构造期暴露，而不是起一个永远不 Accept 的协程。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if _, err := NewServer(ln.Addr().String()); err == nil {
		t.Fatal("NewServer accepted an already-bound address")
	}

	srv := newSim(t)
	if !strings.HasPrefix(srv.Addr(), "127.0.0.1:") {
		t.Fatalf("Addr = %q", srv.Addr())
	}
	// 第二次 Close 返回底层监听的 use-of-closed，但不 panic。
	if err := srv.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := srv.Close(); err == nil {
		t.Fatal("second Close returned nil, want use-of-closed")
	}
}

// -------------------------------------------------------------------------
// 内存表访问器
// -------------------------------------------------------------------------

func TestTableAccessors(t *testing.T) {
	srv := newSim(t)

	// 未知区：五个访问器都必须是 no-op / 零值，不能 panic，也不能悄悄建出
	// 一张以空串/错误区名为键的表（后面的断言依赖「表里只有真区域」）。
	srv.SetWord("nope", 1, 0x1234)
	srv.SetDWord("nope", 1, 0x12345678)
	srv.SetBit("nope", 1, true)
	srv.SetTimerCounter("nope", 1, true, 10, 20)
	if n := len(srv.word) + len(srv.bit) + len(srv.sp) + len(srv.contact); n != 0 {
		t.Fatalf("unknown-area setters created %d table entries", n)
	}
	if got := srv.Word("nope", 1); got != 0 {
		t.Fatalf("Word(nope) = %04X", got)
	}
	if got := srv.DWord("nope", 1); got != 0 {
		t.Fatalf("DWord(nope) = %08X", got)
	}
	if srv.Bit("nope", 1) {
		t.Fatal("Bit(nope) = true")
	}

	// 字区：16 位直接存，32 位低字在前。
	srv.SetWord("dm", 5, 0xBEEF)
	if got := srv.Word("dm", 5); got != 0xBEEF {
		t.Fatalf("dm5 = %04X, want BEEF", got)
	}
	srv.SetDWord("dm", 6, 0x11223344)
	if got := srv.DWord("dm", 6); got != 0x11223344 {
		t.Fatalf("dm6.D = %08X", got)
	}
	if lo, hi := srv.Word("dm", 6), srv.Word("dm", 7); lo != 0x3344 || hi != 0x1122 {
		t.Fatalf("dm6/7 = %04X/%04X, want 3344/1122", lo, hi)
	}

	// 位区：SetWord 把 16 位摊平成平面编号 addr*16+b；Word 反向组装。
	srv.SetWord("r", 4, 0x00A5) // 0xA5 = 1010 0101 → 位 0,2,5,7
	if got := srv.Word("r", 4); got != 0x00A5 {
		t.Fatalf("r4 word = %04X, want 00A5", got)
	}
	for _, c := range []struct {
		flat int
		want bool
	}{{64, true}, {65, false}, {66, true}, {69, true}, {71, true}, {67, false}} {
		if got := srv.Bit("r", c.flat); got != c.want {
			t.Fatalf("r%d = %v, want %v", c.flat, got, c.want)
		}
	}

	// SetBit/Bit 单点。
	srv.SetBit("r", 70, true)
	if !srv.Bit("r", 70) {
		t.Fatal("r70 should be true")
	}
	srv.SetBit("r", 70, false)
	if srv.Bit("r", 70) {
		t.Fatal("r70 should be false")
	}

	// 类型不匹配必须拒绝：32 位写到继电器、位写到字区、T/C 三值写到字区。
	// 除了返回值，还要确认它们没有在错误的种类下建出表——否则拒绝在读取端
	// 看起来一样（读仍是零值），却会在后续真实写入时露出脏数据。
	srv.SetDWord("r", 0, 0xFFFFFFFF)
	if got := srv.DWord("r", 0); got != 0 {
		t.Fatalf("DWord on relay = %08X, want 0 (rejected)", got)
	}
	if _, ok := srv.word["r"]; ok {
		t.Fatal("SetDWord created a word table for a relay area")
	}
	srv.SetBit("dm", 0, true)
	if srv.Bit("dm", 0) {
		t.Fatal("SetBit on a word area should be rejected")
	}
	if _, ok := srv.bit["dm"]; ok {
		t.Fatal("SetBit created a bit table for a word area")
	}
	srv.SetWord("dm", 90, 0x1111)
	srv.SetTimerCounter("dm", 0, true, 7, 8)
	if got := srv.Word("dm", 90); got != 0x1111 {
		t.Fatalf("SetTimerCounter touched a word area: dm90 = %04X", got)
	}
	if _, ok := srv.sp["dm"]; ok {
		t.Fatal("SetTimerCounter created a T/C table for a word area")
	}
	if _, ok := srv.contact["dm"]; ok {
		t.Fatal("SetTimerCounter created a contact table for a word area")
	}

	// T/C 三值落盘：当前值占 2 字（低字在前），设定值/接点单独存。
	srv.SetTimerCounter("t", 2, true, 0x00010002, 42)
	if got := srv.DWord("t", 4); got != 0x00010002 {
		t.Fatalf("t2 current = %08X", got)
	}
}

// wordValue 的负地址防御：真实请求的 Start 由 codec 保证非负，这条只能直接调。
func TestWordValueNegativeAddress(t *testing.T) {
	srv := newSim(t)
	dm, _ := keycodec.Lookup("dm")
	if _, ok := srv.wordValue(dm, -1); ok {
		t.Fatal("wordValue(-1) reported ok")
	}
	if _, ok := srv.wordValue(dm, 0); !ok {
		t.Fatal("wordValue(0) reported !ok")
	}
}

// effectiveFormat：不带尾码时按区默认（位区仍是位、32 位区 .D、其余 .U）。
func TestEffectiveFormat(t *testing.T) {
	bit, _ := keycodec.Lookup("r")
	word, _ := keycodec.Lookup("dm")
	dword, _ := keycodec.Lookup("t")

	cases := []struct {
		name string
		a    keycodec.Area
		f    keycodec.Format
		want keycodec.Format
	}{
		{"bit default", bit, keycodec.FormatNone, keycodec.FormatNone},
		{"dword default", dword, keycodec.FormatNone, keycodec.FormatD},
		{"word default", word, keycodec.FormatNone, keycodec.FormatU},
		{"explicit wins on word", word, keycodec.FormatS, keycodec.FormatS},
		{"explicit wins on bit", bit, keycodec.FormatU, keycodec.FormatU},
	}
	for _, c := range cases {
		if got := effectiveFormat(c.a, c.f); got != c.want {
			t.Errorf("%s: effectiveFormat = %q, want %q", c.name, got, c.want)
		}
	}
}

// -------------------------------------------------------------------------
// execute：驱动拦不到的路径（负地址、Count=0、非继电器强制、未知命令）
// -------------------------------------------------------------------------

func TestExecuteDirect(t *testing.T) {
	srv := newSim(t)
	dm, _ := keycodec.Lookup("dm")
	tmr, _ := keycodec.Lookup("t")
	relay, _ := keycodec.Lookup("r")
	ts, _ := keycodec.Lookup("ts")

	exec := func(req keycodec.Request) (string, keycodec.ErrCode, bool) {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.execute(req)
	}

	// 负起始编号：窄格式、宽格式、T/C 三值三条路径都回 E0（编号异常）。
	for _, f := range []keycodec.Format{keycodec.FormatU, keycodec.FormatD} {
		if _, code, ok := exec(keycodec.Request{Cmd: keycodec.CmdRead, Area: dm, Start: -1, Count: 1, Format: f}); ok || code != keycodec.ErrDeviceRange {
			t.Fatalf("read %q at -1: ok=%v code=%q", f, ok, code)
		}
	}
	if _, code, ok := exec(keycodec.Request{Cmd: keycodec.CmdRead, Area: tmr, Start: -1, Count: 1}); ok || code != keycodec.ErrDeviceRange {
		t.Fatalf("T/C read at -1: ok=%v code=%q", ok, code)
	}

	// Count=0 按 1 点处理。
	srv.SetWord("dm", 0, 7)
	data, code, ok := exec(keycodec.Request{Cmd: keycodec.CmdRead, Area: dm, Start: 0, Count: 0, Format: keycodec.FormatU})
	if !ok || code != "" || data != "00007" {
		t.Fatalf("count 0 read = %q/%q/%v, want 00007", data, code, ok)
	}

	// 单点强制只能作用于继电器：字区回 E1。
	if _, code, ok := exec(keycodec.Request{Cmd: keycodec.CmdForceSet, Area: dm, Bit: 0}); ok || code != keycodec.ErrCommand {
		t.Fatalf("force on word area: ok=%v code=%q", ok, code)
	}
	// 连续强制同理。
	if _, code, ok := exec(keycodec.Request{Cmd: keycodec.CmdForceSetS, Area: dm, Bit: 0, Count: 2}); ok || code != keycodec.ErrCommand {
		t.Fatalf("force series on word area: ok=%v code=%q", ok, code)
	}

	// 连续强制成功：通道 5 位 3 起 4 点 → 平面 503..506。
	if _, code, ok := exec(keycodec.Request{Cmd: keycodec.CmdForceSetS, Area: relay, Start: 5, Bit: 3, Count: 4}); !ok || code != "" {
		t.Fatalf("force series on relay: ok=%v code=%q", ok, code)
	}
	for flat := 503; flat <= 506; flat++ {
		if !srv.Bit("r", flat) {
			t.Fatalf("r%d not set by forceSeries", flat)
		}
	}

	// 写保护：TS 回 E4。
	if _, code, ok := exec(keycodec.Request{Cmd: keycodec.CmdWrite, Area: ts, Start: 0, Values: []int64{1}}); ok || code != keycodec.ErrWriteProt {
		t.Fatalf("write TS: ok=%v code=%q", ok, code)
	}

	// 能解析、但本从站不执行的命令（如设时间/扩展缓冲）回 E1。
	if _, code, ok := exec(keycodec.Request{Cmd: "ZZ"}); ok || code != keycodec.ErrCommand {
		t.Fatalf("unknown cmd: ok=%v code=%q", ok, code)
	}
}

// -------------------------------------------------------------------------
// 真实 TCP：字区读写的全部格式
// -------------------------------------------------------------------------

func TestRawUplinkWordFormats(t *testing.T) {
	srv := newSim(t)
	srv.SetWord("dm", 0, 0x0063)
	srv.SetDWord("dm", 2, 0x12345678)
	srv.SetWord("dm", 10, 1)
	srv.SetWord("dm", 11, 2)
	srv.SetWord("dm", 12, 3)

	c := dialRaw(t, srv)

	// 不带尾码按 .U（5 位定宽）；.S 带符号；.H 十六进制。
	c.want("RD DM0\r", "00099\r\n")
	c.want("RD DM0.S\r", "+00099\r\n")
	c.want("RD DM0.H\r", "0063\r\n")

	// 32 位：.D 10 位无符号、.L 11 位带符号，低字在前。
	c.want("RD DM2.D\r", "0305419896\r\n")
	c.want("RD DM2.L\r", "+0305419896\r\n")

	// 连续读：RDS 带点数；RDE 是本实现的别名，只认单点。
	c.want("RDS DM10 3\r", "00001 00002 00003\r\n")
	c.want("RDE DM10\r", "00001\r\n")

	// 连续读 32 位：两个值各自占 2 字。
	c.want("RDS DM2.D 2\r", "0305419896 0000000000\r\n")
}

// -------------------------------------------------------------------------
// 真实 TCP：字区写
// -------------------------------------------------------------------------

func TestRawUplinkWordWrites(t *testing.T) {
	srv := newSim(t)
	c := dialRaw(t, srv)

	c.want("WR DM20.U 123\r", "OK\r\n")
	if got := srv.Word("dm", 20); got != 123 {
		t.Fatalf("dm20 = %d, want 123", got)
	}

	c.want("WRS DM21.U 3 7 8 9\r", "OK\r\n")
	for i, want := range []uint16{7, 8, 9} {
		if got := srv.Word("dm", 21+i); got != want {
			t.Fatalf("dm%d = %d, want %d", 21+i, got, want)
		}
	}

	// .S 写 -1：落盘为 FFFF。
	c.want("WR DM30.S -1\r", "OK\r\n")
	if got := srv.Word("dm", 30); got != 0xFFFF {
		t.Fatalf("dm30 = %04X, want FFFF", got)
	}
	// .S 允许省略正号。
	c.want("WR DM30.S 12345\r", "OK\r\n")
	if got := srv.Word("dm", 30); got != 12345 {
		t.Fatalf("dm30 = %d, want 12345", got)
	}

	// .H 的 0x 前缀按十六进制解析；不带前缀按十进制（与 ParseValue 对称）。
	c.want("WR DM31.H 0x1f\r", "OK\r\n")
	if got := srv.Word("dm", 31); got != 0x1F {
		t.Fatalf("dm31 = %04X, want 001F", got)
	}
	c.want("WR DM31.H 32\r", "OK\r\n")
	if got := srv.Word("dm", 31); got != 0x20 {
		t.Fatalf("dm31 = %04X, want 0020", got)
	}

	// 32 位写：低字在前；.L 的 -1 落盘为 FFFFFFFF。
	c.want("WR DM32.D 305419896\r", "OK\r\n")
	if got := srv.DWord("dm", 32); got != 0x12345678 {
		t.Fatalf("dm32.D = %08X", got)
	}
	c.want("WR DM34.L -1\r", "OK\r\n")
	if got := srv.DWord("dm", 34); got != 0xFFFFFFFF {
		t.Fatalf("dm34.L = %08X", got)
	}
}

// -------------------------------------------------------------------------
// 真实 TCP：继电器位读、强制置位/复位、按字写继电器
// -------------------------------------------------------------------------

func TestRawUplinkRelayAndForce(t *testing.T) {
	srv := newSim(t)
	c := dialRaw(t, srv)

	// 位格式读：通道×100+位号。
	srv.SetBit("r", 300, true)
	srv.SetBit("r", 302, true)
	srv.SetBit("r", 303, true)
	c.want("RDS R300 4\r", "1 0 1 1\r\n")
	c.want("RD R300\r", "1\r\n")
	c.want("RD R301\r", "0\r\n")

	// 单点强制置位/复位。
	c.want("ST R100\r", "OK\r\n")
	if !srv.Bit("r", 100) {
		t.Fatal("ST R100 did not set r100")
	}
	c.want("RD R100\r", "1\r\n")
	c.want("RS R100\r", "OK\r\n")
	if srv.Bit("r", 100) {
		t.Fatal("RS R100 did not reset r100")
	}
	c.want("RD R100\r", "0\r\n")

	// 连续强制：从通道 1 位 1 起 3 点 → 平面 101..103。
	c.want("STS R101 3\r", "OK\r\n")
	for flat := 101; flat <= 103; flat++ {
		if !srv.Bit("r", flat) {
			t.Fatalf("STS R101 3 did not set r%d", flat)
		}
	}
	c.want("RDS R101 3\r", "1 1 1\r\n")
	c.want("RSS R101 3\r", "OK\r\n")
	c.want("RDS R101 3\r", "0 0 0\r\n")

	// 按字写继电器：一个值 = 16 个接点（平面 addr*16+b），与格式化读对称。
	srv.SetBit("r", 32, false)
	srv.SetBit("r", 48, true)
	c.want("WRS R200 2 1 0\r", "OK\r\n")
	if !srv.Bit("r", 32) {
		t.Fatal("WRS R200 2 1 0 did not set the low bit of word 2")
	}
	if srv.Bit("r", 48) {
		t.Fatal("WRS R200 2 1 0 did not clear word 3")
	}
	c.want("RD R200.U\r", "00001\r\n")
	// 带尾码时按「通道」取 16 位块（不是「通道×100+位号」）：R201 与 R200
	// 同属通道 2，读到同一个字；通道 3 才是下一块。
	c.want("RD R201.U\r", "00001\r\n")
	c.want("RD R300.U\r", "00000\r\n")
}

// -------------------------------------------------------------------------
// 真实 TCP：T/C 三值与报警/维护命令
// -------------------------------------------------------------------------

func TestRawUplinkTimerCounterAndMaintenance(t *testing.T) {
	srv := newSim(t)
	srv.SetTimerCounter("t", 0, true, 12345, 500)
	srv.SetTimerCounter("t", 1, false, 7, 9)
	// 当前值超过 16 位：三值应答必须把高字拼回去。
	srv.SetTimerCounter("t", 3, false, 65538, 42)
	srv.SetTimerCounter("c", 0, false, 4294967295, 0)

	c := dialRaw(t, srv)

	// 不带尾码、单点：接点,当前值,设定值。
	c.want("RD T0\r", "1,0000012345,0000000500\r\n")
	c.want("RD T1\r", "0,0000000007,0000000009\r\n")
	c.want("RD T3\r", "0,0000065538,0000000042\r\n")
	// 带尾码就不走三值：按 .D 返回当前值。
	c.want("RD T0.D\r", "0000012345\r\n")
	// 连续读两点：两个 .D 值（第二点是 T1 的当前值）。
	c.want("RDS T0 2\r", "0000012345 0000000007\r\n")
	// .L 装不下 4294967295：编码失败回 E1，而不是发一个越界的值。
	c.want("RD C0.L\r", "E1\r\n")

	// 握手/查询/模式/清错。
	c.want("CR\r", "CC\r\n")
	c.want("?K\r", "KV-NANO\r\n")
	c.want("?M\r", "RUN\r\n")
	c.want("?E\r", "0\r\n")
	c.want("M0\r", "OK\r\n")
	c.want("M1\r", "OK\r\n")
	c.want("ER\r", "OK\r\n")
	c.want("CQ\r", "CF\r\n")
}

// -------------------------------------------------------------------------
// 真实 TCP：错误码与文法拒绝
// -------------------------------------------------------------------------

func TestRawUplinkErrorFrames(t *testing.T) {
	srv := newSim(t)
	srv.SetWord("dm", 70, 40000) // .S 装不下 → 编码期 E1
	c := dialRaw(t, srv)

	cases := []struct {
		req  string
		want string
		why  string
	}{
		{"RD DM70.S\r", "E1\r\n", ".S 值越界"},
		{"RD DM40000\r", "E1\r\n", "编号越界（解析期）"},
		{"RD DM0.X\r", "E1\r\n", "未知格式尾码"},
		{"RD\r", "E1\r\n", "缺设备"},
		{"RDS DM0 0\r", "E1\r\n", "点数必须为正"},
		{"RDS DM0 300\r", "E1\r\n", "超过 256 点上限"},
		{"WRS DM0.U 2 1\r", "E1\r\n", "声明点数与值个数不符"},
		{"WR DM0.U\r", "E1\r\n", "缺值"},
		{"WR DM0.U 70000\r", "E1\r\n", ".U 值越界"},
		{"WR DM0 2\r", "E1\r\n", "位值只能是 0/1"},
		{"ST DM0\r", "E1\r\n", "强制目标不是继电器"},
		{"STS DM0 2\r", "E1\r\n", "连续强制目标不是继电器"},
		{"@@\r", "E1\r\n", "无法识别的区码"},
		{"CR extra\r", "E1\r\n", "握手不接受参数"},
		{"WRT\r", "E1\r\n", "可解析但不执行的命令"},
		{"URD\r", "E1\r\n", "扩展缓冲命令不执行"},
		{"RDC\r", "E1\r\n", "读注释命令不执行"},
		{"BE\r", "E1\r\n", "存储体切换不执行"},
		{"WR TS0.D 100\r", "E4\r\n", "定时器设定值写保护"},
		{"WR CS0.D 100\r", "E4\r\n", "计数器设定值写保护"},
	}
	for _, tc := range cases {
		if got := c.do(tc.req); got != tc.want {
			t.Errorf("%s: respond(%q) = %q, want %q", tc.why, tc.req, got, tc.want)
		}
	}

	// 一长串错误帧之后连接仍然可用（从站不因单帧语法错断链）。
	c.want("CR\r", "CC\r\n")
}

// -------------------------------------------------------------------------
// 真实 TCP：粘包、拆包、噪声
// -------------------------------------------------------------------------

func TestRawUplinkPipelinedAndSplitFrames(t *testing.T) {
	srv := newSim(t)
	c := dialRaw(t, srv)

	// 两条命令一次写入：必须一问一答，不能被当成一条。
	c.send("CR\rCQ\r")
	if got := c.readFrame(); got != "CC\r\n" {
		t.Fatalf("first pipelined response = %q", got)
	}
	if got := c.readFrame(); got != "CF\r\n" {
		t.Fatalf("second pipelined response = %q", got)
	}

	// 一帧拆成两次到达。
	c.send("RD D")
	time.Sleep(10 * time.Millisecond)
	c.send("M0\r")
	if got := c.readFrame(); got != "00000\r\n" {
		t.Fatalf("split frame response = %q", got)
	}

	// 帧首 CR/LF 噪声（上一轮残留）必须被丢掉，不能拼进下一帧。
	c.send("\r\n\r\nCR\r")
	if got := c.readFrame(); got != "CC\r\n" {
		t.Fatalf("response after leading noise = %q", got)
	}
}

// 两条连接各自一问一答：serve 必须为每条连接起独立处理协程，
// 否则后一条连接在第一条断开前永远收不到应答。
func TestRawConcurrentConnections(t *testing.T) {
	srv := newSim(t)
	a := dialRaw(t, srv)
	b := dialRaw(t, srv)

	a.want("CR\r", "CC\r\n")
	b.want("CR\r", "CC\r\n")
	a.want("?K\r", "KV-NANO\r\n")
	b.want("?M\r", "RUN\r\n")
	b.want("CQ\r", "CF\r\n")
	a.want("CQ\r", "CF\r\n")
}

// 一直没有 CR 的超长数据：Reader 到上限报错，handle 关连接；serve 继续服务。
func TestRawUplinkOversizedFrameClosesConnection(t *testing.T) {
	srv := newSim(t)
	c := dialRaw(t, srv)
	c.send(strings.Repeat("A", keycodec.MaxFrame+16))
	c.expectClosed()

	// 监听不能因此退出：新连接照常握手。
	c2 := dialRaw(t, srv)
	if got := c2.do("CR\r"); got != "CC\r\n" {
		t.Fatalf("server stopped serving after an oversized frame: %q", got)
	}
}

// -------------------------------------------------------------------------
// handle / tcpStream：用可控失败的 net.Conn 注入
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

func TestHandleStubConn(t *testing.T) {
	srv := newSim(t)

	// 两帧依次处理，应答按序写回；读到 EOF 后关闭连接。
	ok := &stubConn{rd: []byte("CR\rCQ\r")}
	srv.handle(ok)
	if got := ok.wrote.String(); got != "CC\r\nCF\r\n" {
		t.Fatalf("responses = %q", got)
	}
	if ok.closes != 1 {
		t.Fatalf("closes = %d, want 1", ok.closes)
	}

	// 应答写失败：handle 必须立刻返回并关连接（真实 socket 上这条写失败
	// 只在 peer 已重置时出现，无法确定性构造）。
	broken := &stubConn{rd: []byte("CR\rCQ\r"), writeErr: errors.New("boom")}
	srv.handle(broken)
	if broken.closes != 1 {
		t.Fatalf("closes after write failure = %d, want 1", broken.closes)
	}

	// 读错误（非 EOF）：只记日志后返回。
	srv.handle(&stubConn{readErr: errors.New("reset")})
}

func TestTCPStreamAdapter(t *testing.T) {
	srv := newSim(t)
	_ = srv

	c := &stubConn{rd: []byte("abcd")}
	st := &tcpStream{conn: c}

	if err := st.Write([]byte("xy")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := c.wrote.String(); got != "xy" {
		t.Fatalf("wrote = %q", got)
	}
	buf, err := st.ReadFull(3)
	if err != nil || string(buf) != "abc" {
		t.Fatalf("ReadFull = %q, %v", buf, err)
	}
	// 剩余不足：io.ReadFull 必须报错，不能返回半帧。
	if _, err := st.ReadFull(3); err == nil {
		t.Fatal("ReadFull of a short buffer returned no error")
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}

	// Write 错误透传（handle 靠它判断对端是否已断）。
	if err := (&tcpStream{conn: &stubConn{writeErr: errors.New("boom")}}).Write([]byte("x")); err == nil {
		t.Fatal("Write swallowed the underlying error")
	}
}

// 非 EOF 的读错误要留一条 debug 日志供现场定位；正常 EOF（对端断开）不记。
// 日志本身不可从外部观察，这里换掉 slog 的默认 handler 来断言它确实写了。
func TestHandleLogsNonEOFReadError(t *testing.T) {
	srv := newSim(t)

	h := &captureHandler{}
	old := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(old) })

	srv.handle(&stubConn{readErr: errors.New("reset")})
	if !h.has("keyence sim read") {
		t.Fatalf("non-EOF read error logged nothing; got %v", h.messages())
	}

	h.clear()
	srv.handle(&stubConn{}) // 立刻 EOF
	if h.has("keyence sim read") {
		t.Fatalf("plain EOF logged a debug record; got %v", h.messages())
	}
}

type captureHandler struct {
	mu   sync.Mutex
	msgs []string
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = append(h.msgs, r.Message)
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) has(msg string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.msgs {
		if m == msg {
			return true
		}
	}
	return false
}

func (h *captureHandler) messages() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.msgs...)
}

func (h *captureHandler) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = nil
}

// -------------------------------------------------------------------------
// respond 直接调用：空帧/纯空白
// -------------------------------------------------------------------------

func TestRespondEmptyFrames(t *testing.T) {
	srv := newSim(t)
	for _, raw := range [][]byte{nil, []byte(""), []byte("\r\n"), []byte("   \r")} {
		if got := string(srv.respond(raw)); got != "E1\r\n" {
			t.Errorf("respond(%q) = %q, want E1", raw, got)
		}
	}
}
