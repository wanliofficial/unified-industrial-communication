package keyence

// keyence_slave_test.go 补齐主站↔从站两侧对称性：主站组帧（Build*）→ 内置
// 从站解帧（ParseRequest）往返保真，从站组应答（BuildData/BuildOK/BuildError/
// 定时器三值）→ 主站解应答（ParseResponse）。frame.go/request.go 把「组帧」与
// 「拆帧」放在同一处、device.go 把「编号语义」集中定义，正是为防「主站自检过、
// 接真 PLC 全错」的字段漂移；没有往返校验这层保护是空的。
//
// 全部纯函数、无外部输入。金帧逐字节取自基恩士 KV Nano 手册（已在 keyence_test.go
// 复算），这里另用往返 + 从站侧构造的独立断言补齐，不靠被测代码自证。

import (
	"strings"
	"testing"
)

// reqTrim 去掉请求尾 CR，便于按文本比对请求体。
func reqTrim(b []byte) string { return strings.TrimRight(string(b), "\r\n") }

// TestParseRequestReadRoundTrip RD 单点读：区/编号/格式往返一致。
func TestParseRequestReadRoundTrip(t *testing.T) {
	dm, _ := Lookup("dm")
	raw, err := BuildRead(dm, 200, -1, FormatS)
	if err != nil {
		t.Fatalf("BuildRead: %v", err)
	}
	if want := "RD DM200.S"; reqTrim(raw) != want {
		t.Fatalf("RD request = %q, want %q", reqTrim(raw), want)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Cmd != CmdRead || req.Area.Key != "dm" || req.Start != 200 ||
		req.Bit != -1 || req.Format != FormatS || req.Count != 1 {
		t.Fatalf("req = %+v", req)
	}
}

// TestParseRequestReadSeriesRoundTrip RDS 连续读：Count 往返，IsSeries 为真。
func TestParseRequestReadSeriesRoundTrip(t *testing.T) {
	tc, _ := Lookup("tc")
	raw, err := BuildReadSeries(tc, 10, -1, FormatD, 4)
	if err != nil {
		t.Fatalf("BuildReadSeries: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Cmd != CmdReadSeries || req.Start != 10 || req.Count != 4 || !req.IsSeries() {
		t.Fatalf("req = %+v IsSeries=false", req)
	}
}

// TestParseRequestWriteRoundTrip WR 单点写：值往返、Count=1。
func TestParseRequestWriteRoundTrip(t *testing.T) {
	dm, _ := Lookup("dm")
	raw, err := BuildWrite(dm, 200, -1, FormatS, -25400)
	if err != nil {
		t.Fatalf("BuildWrite: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Cmd != CmdWrite || len(req.Values) != 1 || req.Values[0] != -25400 || req.Count != 1 {
		t.Fatalf("req = %+v values=%v", req, req.Values)
	}
}

// TestParseRequestWriteSeriesRoundTrip WRS 连续写：多值往返、Count 与值数一致。
func TestParseRequestWriteSeriesRoundTrip(t *testing.T) {
	dm, _ := Lookup("dm")
	vals := []int64{15025, -25400, 200}
	raw, err := BuildWriteSeries(dm, 200, -1, FormatS, vals)
	if err != nil {
		t.Fatalf("BuildWriteSeries: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Cmd != CmdWriteSeries || req.Count != 3 || !req.IsSeries() {
		t.Fatalf("req = %+v", req)
	}
	if len(req.Values) != 3 || req.Values[0] != 15025 || req.Values[1] != -25400 || req.Values[2] != 200 {
		t.Fatalf("values = %v", req.Values)
	}
}

// TestParseRequestForceRelayRelayNumber 继电器「通道×100+位号」往返：
// R105 → 通道 1、位 5（relayNumber(1,5)=105），deviceText 复原成 R105。
func TestParseRequestForceRelayRelayNumber(t *testing.T) {
	r, _ := Lookup("r")
	raw, err := BuildForceSet(r, 1, 5)
	if err != nil {
		t.Fatalf("BuildForceSet: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Start != 1 || req.Bit != 5 || req.Count != 1 {
		t.Fatalf("relay split = ch %d bit %d, want 1/5", req.Start, req.Bit)
	}
	if got := DeviceText(req.Area, req.Start, req.Bit, req.Format); got != "R105" {
		t.Fatalf("DeviceText = %q, want R105", got)
	}
}

// TestParseRequestForceSeries RSS 连续强制：Count 往返、IsSeries 为真。
func TestParseRequestForceSeries(t *testing.T) {
	b, _ := Lookup("b")
	raw, err := BuildForceResetS(b, 0x20, -1, 6)
	if err != nil {
		t.Fatalf("BuildForceResetS: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Cmd != CmdForceResetS || req.Count != 6 || !req.IsSeries() {
		t.Fatalf("req = %+v", req)
	}
}

// TestParseRequestQueryAndMode CR 类无参命令（含查询、模式、清错）往返。
func TestParseRequestQueryAndMode(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		cmd  string
	}{
		{"model", BuildQueryModel(), CmdQueryModel},
		{"mode", BuildQueryMode(), CmdQueryMode},
		{"err", BuildQueryErr(), CmdQueryErr},
		{"clearerr", BuildClearErr(), CmdClearErr},
		{"run", mustMode(t, true), CmdModeRUN},
		{"prog", mustMode(t, false), CmdModePROG},
	}
	for _, c := range cases {
		req, err := ParseRequest(c.raw)
		if err != nil {
			t.Fatalf("%s ParseRequest: %v", c.name, err)
		}
		if req.Cmd != c.cmd {
			t.Fatalf("%s cmd = %q, want %q", c.name, req.Cmd, c.cmd)
		}
	}
}

func mustMode(t *testing.T, run bool) []byte {
	t.Helper()
	b, err := BuildMode(run)
	if err != nil {
		t.Fatalf("BuildMode: %v", err)
	}
	return b
}

// TestParseRequestErrorPaths 覆盖从站解请求的 fail-closed 分支。
func TestParseRequestErrorPaths(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"empty", []byte("   \r"), "empty request"},
		{"unknown command", []byte("ZZ DM200.S\r"), "unknown command"},
		{"rd needs device", []byte("RD\r"), "needs a device"},
		{"rd extra token", []byte("RD DM200.S extra\r"), "takes only"},
		{"relay bit>15", []byte("RD R199\r"), "bit"}, // 199 的位号 99 > 15
	}
	for _, c := range cases {
		_, err := ParseRequest(c.raw)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: want error containing %q, got %v", c.name, c.want, err)
		}
	}

	// RDS 计数非正整数。
	if _, err := ParseRequest([]byte("RDS DM200.S 0\r")); err == nil ||
		!strings.Contains(err.Error(), "positive integer") {
		t.Fatalf("RDS count 0: %v", err)
	}
	// WRS 声明数量与值数不符。
	if _, err := ParseRequest([]byte("WRS DM200.S 2 15025\r")); err == nil ||
		!strings.Contains(err.Error(), "declares") {
		t.Fatalf("WRS count mismatch: %v", err)
	}
	// ST 作用于字设备（非继电器）必须被拒。
	if _, err := ParseRequest([]byte("ST DM200\r")); err == nil ||
		!strings.Contains(err.Error(), "bit device") {
		t.Fatalf("ST on word device: %v", err)
	}
	// ST 不带参数。
	if _, err := ParseRequest([]byte("ST\r")); err == nil ||
		!strings.Contains(err.Error(), "exactly one device") {
		t.Fatalf("ST no arg: %v", err)
	}
	// STS 参数个数不对。
	if _, err := ParseRequest([]byte("STS R1\r")); err == nil ||
		!strings.Contains(err.Error(), "device> <count>") {
		t.Fatalf("STS one arg: %v", err)
	}
	// STS 作用于字设备。
	if _, err := ParseRequest([]byte("STS DM200 3\r")); err == nil ||
		!strings.Contains(err.Error(), "bit device") {
		t.Fatalf("STS on word device: %v", err)
	}
	// 模式命令带参数被拒。
	if _, err := ParseRequest([]byte("M1 RUN\r")); err == nil ||
		!strings.Contains(err.Error(), "takes no argument") {
		t.Fatalf("M1 with arg: %v", err)
	}
	// RDS 数量超格式上限（.S 上限 256）：手工构造 257 的帧（BuildReadSeries 自身会拒）。
	if _, err := ParseRequest([]byte("RDS DM200.S 257\r")); err == nil ||
		!strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("RDS over limit: %v", err)
	}
}

// TestParseRequestToleratesMasterVariations 内置从站必须容忍主站的合法写法
// 变体：内部多余空格、写值带 + 号、位值接受 on/off/true/false 别名。
func TestParseRequestToleratesMasterVariations(t *testing.T) {
	// 内部多余空格被 Fields 归并。
	req, err := ParseRequest([]byte("WR   DM200   1\r"))
	if err != nil {
		t.Fatalf("WR extra spaces: %v", err)
	}
	if len(req.Values) != 1 || req.Values[0] != 1 {
		t.Fatalf("WR values = %v", req.Values)
	}
	// 写值带 + 号。
	req2, err := ParseRequest([]byte("WR DM200.S +15025\r"))
	if err != nil {
		t.Fatalf("WR +sign: %v", err)
	}
	if req2.Values[0] != 15025 {
		t.Fatalf("WR +15025 = %d", req2.Values[0])
	}
	// 位值别名 on/off/true/false。
	for _, kv := range []struct {
		s    string
		want int64
	}{
		{"on", 1}, {"off", 0}, {"true", 1}, {"false", 0}, {"1", 1}, {"0", 0},
	} {
		r, err := ParseRequest([]byte("WR R1 " + kv.s + "\r"))
		if err != nil {
			t.Fatalf("WR R1 %s: %v", kv.s, err)
		}
		if len(r.Values) != 1 || r.Values[0] != kv.want {
			t.Fatalf("WR R1 %s = %v", kv.s, r.Values)
		}
	}
}

func mustArea(t *testing.T, key string) Area {
	t.Helper()
	a, ok := Lookup(key)
	if !ok {
		t.Fatalf("Lookup(%q) failed", key)
	}
	return a
}

// TestParseResponseBuildRoundTrip 从站各类应答经主站 ParseResponse 解出。
func TestParseResponseBuildRoundTrip(t *testing.T) {
	// 读数据应答。
	data := BuildData("+15025 -25400")
	resp, err := ParseResponse(data)
	if err != nil {
		t.Fatalf("ParseResponse(data): %v", err)
	}
	if !resp.OK || resp.Data != "+15025 -25400" {
		t.Fatalf("resp = %+v", resp)
	}
	// 写/控制正常应答 OK。
	okResp, err := ParseResponse(BuildOK())
	if err != nil {
		t.Fatalf("ParseResponse(OK): %v", err)
	}
	if !okResp.OK || okResp.Data != "OK" {
		t.Fatalf("OK resp = %+v", okResp)
	}
	// 握手应答 CC。
	ccResp, err := ParseResponse(BuildConnectOK())
	if err != nil {
		t.Fatalf("ParseResponse(CC): %v", err)
	}
	if !ccResp.OK || ccResp.Data != "CC" {
		t.Fatalf("CC resp = %+v", ccResp)
	}
	// 异常应答 E1：OK=false、Err=ErrCommand。
	eResp, err := ParseResponse(BuildError(ErrCommand))
	if err != nil {
		t.Fatalf("ParseResponse(E1): %v", err)
	}
	if eResp.OK || eResp.Err != ErrCommand {
		t.Fatalf("error resp = %+v", eResp)
	}
	// 未定义错误码回落到 E1（BuildError 内 ErrCommand 兜底）。
	uResp, err := ParseResponse(BuildError(ErrCode("E9")))
	if err != nil {
		t.Fatalf("ParseResponse(E9): %v", err)
	}
	if uResp.OK || uResp.Err != ErrCommand {
		t.Fatalf("undefined err should fall back to E1, got %+v", uResp)
	}
}

// TestParseResponseErrorPaths 覆盖主站解应答的 fail-closed 与异常码判定分支。
func TestParseResponseErrorPaths(t *testing.T) {
	if _, err := ParseResponse([]byte("\r\n")); err == nil ||
		!strings.Contains(err.Error(), "empty response") {
		t.Fatalf("empty response: %v", err)
	}
	// 两位、以 E 开头、后跟 0..6 → 异常应答。
	for _, code := range []string{"E0", "E1", "E6"} {
		resp, err := ParseResponse([]byte(code + "\r\n"))
		if err != nil {
			t.Fatalf("ParseResponse(%s): %v", code, err)
		}
		if resp.OK || resp.Err != ErrCode(code) {
			t.Fatalf("%s should be error ack, got %+v", code, resp)
		}
	}
	// E7 不在 0..6：按正常数据应答处理（长度 2 但末字符非 0..6）。
	resp, err := ParseResponse([]byte("E7\r\n"))
	if err != nil {
		t.Fatalf("ParseResponse(E7): %v", err)
	}
	if !resp.OK || resp.Data != "E7" {
		t.Fatalf("E7 should be data, got %+v", resp)
	}
}

// TestEncodeDecodeValuesRoundTrip 一组多格式值经 EncodeValues→DecodeValues 往返。
func TestEncodeDecodeValuesRoundTrip(t *testing.T) {
	cases := []struct {
		f    Format
		vals []int64
	}{
		{FormatU, []int64{0, 15025, 65535}},
		{FormatS, []int64{-32768, 0, 32767}},
		{FormatH, []int64{0x1F, 0xABCD}},
		{FormatD, []int64{0, 4294967295}},
		{FormatL, []int64{-2147483648, 2147483647}},
		{FormatNone, []int64{0, 1, 0}},
	}
	for _, c := range cases {
		enc, err := EncodeValues(c.f, c.vals)
		if err != nil {
			t.Fatalf("EncodeValues(%s): %v", c.f, err)
		}
		got, err := DecodeValues(c.f, enc)
		if err != nil {
			t.Fatalf("DecodeValues(%s, %q): %v", c.f, enc, err)
		}
		if len(got) != len(c.vals) {
			t.Fatalf("%s: %d values, want %d", c.f, len(got), len(c.vals))
		}
		for i := range c.vals {
			if got[i] != c.vals[i] {
				t.Fatalf("%s value %d = %d, want %d", c.f, i, got[i], c.vals[i])
			}
		}
	}
}

// TestEncodeValuesError 越界值在建应答时即报错（避免发上线后被 PLC 回 E1）。
func TestEncodeValuesError(t *testing.T) {
	if _, err := EncodeValues(FormatU, []int64{70000}); err == nil {
		t.Fatal(".U out-of-range should error")
	}
	if _, err := EncodeValues(FormatNone, []int64{2}); err == nil {
		t.Fatal("bit value 2 should error")
	}
}

// TestEncodeDecodeTimerCounter T/C 三值应答（接点,当前值,设定值）往返。
// 注：此语义无逐字节真机帧可核，仅验证编解码自洽（EncodeTimerCounter 注释已声明）。
func TestEncodeDecodeTimerCounter(t *testing.T) {
	enc, err := EncodeTimerCounter(true, 15025, 200)
	if err != nil {
		t.Fatalf("EncodeTimerCounter: %v", err)
	}
	// 接点 1 + 当前值/设定值各按 .D 10 位定宽（逗号分隔，值左补零到 10 位）。
	if want := "1,0000015025,0000000200"; enc != want {
		t.Fatalf("EncodeTimerCounter = %q, want %q", enc, want)
	}
	contact, cur, sp, err := DecodeTimerCounter(enc)
	if err != nil {
		t.Fatalf("DecodeTimerCounter: %v", err)
	}
	if !contact || cur != 15025 || sp != 200 {
		t.Fatalf("decoded = contact %v cur %d sp %d", contact, cur, sp)
	}
	// 接点 0、零值往返。
	off, _ := EncodeTimerCounter(false, 0, 0)
	if off != "0,0000000000,0000000000" {
		t.Fatalf("off EncodeTimerCounter = %q, want 0,0000000000,0000000000", off)
	}
}

// TestDecodeTimerCounterErrors 解析 T/C 应答的错误分支。
func TestDecodeTimerCounterErrors(t *testing.T) {
	if _, _, _, err := DecodeTimerCounter("1,15025"); err == nil ||
		!strings.Contains(err.Error(), "must be") {
		t.Fatalf("wrong part count: %v", err)
	}
	if _, _, _, err := DecodeTimerCounter("2,15025,200"); err == nil ||
		!strings.Contains(err.Error(), "contact") {
		t.Fatalf("bad contact: %v", err)
	}
	if _, _, _, err := DecodeTimerCounter("1,abc,200"); err == nil {
		t.Fatalf("bad current: %v", err)
	}
}

// TestErrCodeTextAndDefined 错误码文本与 Defined 判定（E3 未定义）。
func TestErrCodeTextAndDefined(t *testing.T) {
	if !ErrCommand.Defined() || !ErrDeviceRange.Defined() || !ErrNoComment.Defined() {
		t.Fatal("E0/E1/E6 should be defined")
	}
	if (ErrCode("E3")).Defined() {
		t.Fatal("E3 is undefined")
	}
	if s := (ErrCode("E3")).Error(); !strings.Contains(s, "未定义") {
		t.Fatalf("E3 text = %q", s)
	}
	for _, c := range []ErrCode{ErrDeviceRange, ErrCommand, ErrNoProgram, ErrWriteProt, ErrBody, ErrNoComment} {
		if s := c.Error(); !strings.Contains(s, "PLC 错误") {
			t.Fatalf("%s text = %q", c, s)
		}
	}
}

// TestCommandName 命令码中文名：已知回中文名、未知原样返回。
func TestCommandName(t *testing.T) {
	if got := CommandName(CmdRead); got != "读" {
		t.Fatalf("CommandName(RD) = %q", got)
	}
	if got := CommandName("ZZ"); got != "ZZ" {
		t.Fatalf("unknown command name = %q, want ZZ", got)
	}
}

// TestBuilderErrorPaths 覆盖各主站构造器的校验失败分支：越界编号、越界计数、
// 非继电器强制、值越界。这些分支决定「明知越界还发上线」被挡在编解码层。
func TestBuilderErrorPaths(t *testing.T) {
	dm := mustArea(t, "dm")
	r := mustArea(t, "r")
	c := mustArea(t, "c") // 计数器，32 位 .D

	// RD / WR 编号越界。
	if _, err := BuildRead(dm, -1, -1, FormatU); err == nil {
		t.Fatal("negative start should be rejected")
	}
	if _, err := BuildWrite(dm, 99999, -1, FormatU, 0); err == nil {
		t.Fatal("out-of-range start should be rejected")
	}
	// RDS 计数越界（0 与超上限）。
	if _, err := BuildReadSeries(dm, 0, -1, FormatU, 0); err == nil {
		t.Fatal("RDS count 0 should be rejected")
	}
	if _, err := BuildReadSeries(dm, 0, -1, FormatU, 300); err == nil {
		t.Fatal("RDS count > 256 should be rejected")
	}
	// WRS 值数越界（0 与超上限）与空。
	if _, err := BuildWriteSeries(dm, 0, -1, FormatU, nil); err == nil {
		t.Fatal("WRS empty should be rejected")
	}
	if _, err := BuildWriteSeries(dm, 0, -1, FormatU, make([]int64, 300)); err == nil {
		t.Fatal("WRS > 256 values should be rejected")
	}
	// WR 值越界（.U 70000）。
	if _, err := BuildWrite(dm, 0, -1, FormatU, 70000); err == nil {
		t.Fatal("WR .U 70000 should be rejected")
	}
	// 强制命令作用于字设备被拒。
	if _, err := BuildForceSet(dm, 0, -1); err == nil {
		t.Fatal("BuildForceSet on word device should be rejected")
	}
	if _, err := BuildForceReset(dm, 0, -1); err == nil {
		t.Fatal("BuildForceReset on word device should be rejected")
	}
	if _, err := BuildForceSetS(dm, 0, -1, 3); err == nil {
		t.Fatal("BuildForceSetS on word device should be rejected")
	}
	if _, err := BuildForceResetS(c, 0, -1, 3); err == nil {
		t.Fatal("BuildForceResetS on 32-bit word device should be rejected")
	}
	// 强制连续计数越界。
	if _, err := BuildForceSetS(r, 0, 0, 0); err == nil {
		t.Fatal("force-series count 0 should be rejected")
	}
	if _, err := BuildForceResetS(r, 0, 0, 257); err == nil {
		t.Fatal("force-series count > 256 should be rejected")
	}
}

// TestBuilderForceRoundTrip BuildForceSet/BuildForceReset/BuildForceSetS/BuildForceResetS
// 正常路径：命令码与设备串往返（继电器通道×100+位号）。
func TestBuilderForceRoundTrip(t *testing.T) {
	r := mustArea(t, "r")
	cases := []struct {
		name string
		raw  []byte
		cmd  string
	}{
		{"ST", mustForce(t, func() ([]byte, error) { return BuildForceSet(r, 3, 7) }), CmdForceSet},
		{"RS", mustForce(t, func() ([]byte, error) { return BuildForceReset(r, 3, 7) }), CmdForceReset},
	}
	for _, c := range cases {
		if got := reqTrim(c.raw); !strings.HasPrefix(got, c.cmd+" R307") {
			t.Fatalf("%s frame = %q, want %s R307", c.name, got, c.cmd)
		}
		req, err := ParseRequest(c.raw)
		if err != nil {
			t.Fatalf("%s ParseRequest: %v", c.name, err)
		}
		if req.Cmd != c.cmd || req.Start != 3 || req.Bit != 7 {
			t.Fatalf("%s req = %+v", c.name, req)
		}
	}
	// 连续强制 STS/RSS <dev> <count>。
	s, _ := BuildForceSetS(r, 2, 1, 4)
	if got := reqTrim(s); got != "STS R201 4" {
		t.Fatalf("STS frame = %q, want STS R201 4", got)
	}
	reqS, err := ParseRequest(s)
	if err != nil {
		t.Fatalf("STS ParseRequest: %v", err)
	}
	if reqS.Count != 4 || !reqS.IsSeries() {
		t.Fatalf("STS req = %+v", reqS)
	}
}

func mustForce(t *testing.T, fn func() ([]byte, error)) []byte {
	t.Helper()
	b, err := fn()
	if err != nil {
		t.Fatalf("build force: %v", err)
	}
	return b
}

// TestFormatValueAllFormatsAndErrors 逐格式边界值与越界错误，以及未知格式。
func TestFormatValueAllFormatsAndErrors(t *testing.T) {
	ok := []struct {
		f    Format
		v    int64
		want string
	}{
		{FormatU, 0, "00000"}, {FormatU, 65535, "65535"},
		{FormatS, -32768, "-32768"}, {FormatS, 0, "+00000"}, {FormatS, 32767, "+32767"},
		{FormatH, 0, "0000"}, {FormatH, 0xFFFF, "FFFF"},
		{FormatD, 0, "0000000000"}, {FormatD, 4294967295, "4294967295"},
		{FormatL, -2147483648, "-2147483648"}, {FormatL, 2147483647, "+2147483647"},
		{FormatNone, 0, "0"}, {FormatNone, 1, "1"},
	}
	for _, c := range ok {
		got, err := FormatValue(c.f, c.v)
		if err != nil || got != c.want {
			t.Fatalf("FormatValue(%s,%d) = %q,%v, want %q", c.f, c.v, got, err, c.want)
		}
	}
	bad := []struct {
		f Format
		v int64
	}{
		{FormatNone, 2}, {FormatU, -1}, {FormatU, 65536},
		{FormatS, -32769}, {FormatS, 32768},
		{FormatH, -1}, {FormatH, 0x10000},
		{FormatD, -1}, {FormatD, 4294967296},
		{FormatL, -2147483649}, {FormatL, 2147483648},
		{Format(".Z"), 0},
	}
	for _, c := range bad {
		if _, err := FormatValue(c.f, c.v); err == nil {
			t.Fatalf("FormatValue(%s,%d) should error", c.f, c.v)
		}
	}
}

// TestParseValueErrorPaths ParseValue 各格式的非法输入与未知格式。
func TestParseValueErrorPaths(t *testing.T) {
	if _, err := ParseValue(FormatNone, "2"); err == nil {
		t.Fatal("bit 2 should be rejected")
	}
	if _, err := ParseValue(FormatU, "-1"); err == nil {
		t.Fatal(".U -1 should be rejected")
	}
	if _, err := ParseValue(FormatU, "x"); err == nil {
		t.Fatal(".U non-decimal should be rejected")
	}
	if _, err := ParseValue(FormatS, "40000"); err == nil {
		t.Fatal(".S out of range should be rejected")
	}
	if _, err := ParseValue(FormatH, "GG"); err == nil {
		t.Fatal(".H non-hex should be rejected")
	}
	if _, err := ParseValue(FormatD, "abc"); err == nil {
		t.Fatal(".D non-decimal should be rejected")
	}
	if _, err := ParseValue(FormatL, "9999999999"); err == nil {
		t.Fatal(".L out of range should be rejected")
	}
	if _, err := ParseValue(Format(".Z"), "0"); err == nil {
		t.Fatal("unknown format should be rejected")
	}
}

// TestParseDeviceVariants parseDevice 各分支：十六进制区、非十进制编号、
// 未知格式尾码、无编号、未知区码；以及 relay 编号非十进制。
func TestParseDeviceVariants(t *testing.T) {
	// 十六进制区 B / W。
	if a, start, _, _, err := parseDevice("B7FF"); err != nil || a.Code != "B" || start != 0x7FF {
		t.Fatalf("B7FF = %+v start=%d err=%v", a, start, err)
	}
	if a, start, _, _, err := parseDevice("W1A"); err != nil || a.Code != "W" || start != 0x1A {
		t.Fatalf("W1A = %+v start=%d err=%v", a, start, err)
	}
	// 位号 >15。
	if _, _, _, _, err := parseDevice("R199"); err == nil {
		t.Fatal("R199 bit 99 should be rejected")
	}
	// 十六进制区编号非法。
	if _, _, _, _, err := parseDevice("BZZ"); err == nil {
		t.Fatal("BZZ non-hex should be rejected")
	}
	// 十进制区编号非法。
	if _, _, _, _, err := parseDevice("DMX1"); err == nil {
		t.Fatal("DMX1 non-decimal should be rejected")
	}
	// 未知格式尾码。
	if _, _, _, _, err := parseDevice("DM200.Z"); err == nil {
		t.Fatal("DM200.Z unknown format should be rejected")
	}
	// 无编号。
	if _, _, _, _, err := parseDevice("DM"); err == nil {
		t.Fatal("DM without number should be rejected")
	}
	// 未知区码。
	if _, _, _, _, err := parseDevice("QQ1"); err == nil {
		t.Fatal("QQ1 unknown code should be rejected")
	}
}

// TestFormatWidthDefault 覆盖 width 的「未知格式回落 1」分支与 FormatNone=1。
func TestFormatWidthDefault(t *testing.T) {
	if got := Format(".Z").width(); got != 1 {
		t.Fatalf("unknown format width = %d, want 1", got)
	}
	if got := FormatNone.width(); got != 1 {
		t.Fatalf("FormatNone width = %d, want 1", got)
	}
}

// TestDecodeValuesError 覆盖 DecodeValues 的逐值解析失败分支。
func TestDecodeValuesError(t *testing.T) {
	if _, err := DecodeValues(FormatU, "15025 x"); err == nil {
		t.Fatal("bad value token should be rejected")
	}
	// 位格式：非 0/1 字符。
	if _, err := DecodeValues(FormatNone, "2"); err == nil {
		t.Fatal("bit 2 should be rejected")
	}
}

// TestEncodeTimerCounterError 覆盖 EncodeTimerCounter 当前值/设定值越界分支。
func TestEncodeTimerCounterError(t *testing.T) {
	if _, err := EncodeTimerCounter(true, -1, 0); err == nil {
		t.Fatal("negative current for .D should be rejected")
	}
	if _, err := EncodeTimerCounter(true, 0, -1); err == nil {
		t.Fatal("negative setpoint for .D should be rejected")
	}
}

// TestDecodeTimerCounterBadSetpoint 覆盖设定值解析失败分支。
func TestDecodeTimerCounterBadSetpoint(t *testing.T) {
	if _, _, _, err := DecodeTimerCounter("1,100,abc"); err == nil {
		t.Fatal("bad setpoint should be rejected")
	}
}

// TestParseWriteValue0xPrefix 覆盖 0x 前缀十六进制写值与非法 0x 值。
func TestParseWriteValue0xPrefix(t *testing.T) {
	dm := mustArea(t, "dm")
	req, err := ParseRequest([]byte("WR DM200.U 0x1F\r"))
	if err != nil {
		t.Fatalf("WR 0x1F: %v", err)
	}
	// .U 不是十六进制格式，0x1F 按 31 解析后 FormatValue(.U) 通过。
	if req.Values[0] != 31 {
		t.Fatalf("WR 0x1F = %d, want 31", req.Values[0])
	}
	// 0x 后非法。
	if _, err := ParseRequest([]byte("WR DM200.U 0xZZ\r")); err == nil {
		t.Fatal("0xZZ should be rejected")
	}
	// 越界 0x 值。
	if _, err := ParseRequest([]byte("WR DM200.U 0x10000\r")); err == nil {
		t.Fatal("0x10000 should be rejected for .U")
	}
	_ = dm
}

// TestParseRequestHandshake 握手 CR/CQ 经 ParseRequest 解出（无参、Cmd 正确）。
func TestParseRequestHandshake(t *testing.T) {
	for _, c := range []struct {
		raw []byte
		cmd string
	}{
		{BuildConnect(), CmdConnect},
		{BuildDisconnect(), CmdDisconnect},
	} {
		req, err := ParseRequest(c.raw)
		if err != nil {
			t.Fatalf("ParseRequest(%q): %v", c.raw, err)
		}
		if req.Cmd != c.cmd {
			t.Fatalf("cmd = %q, want %q", req.Cmd, c.cmd)
		}
	}
}

// TestParseRequestMoreErrorPaths 补齐 ParseRequest 各分支剩余的错误入口：
// 空帧、握手带参、RDS/WRS 形状错误、WR/WRS 编号越界与计数超上限、ST/STS
// 解析错误、查询带参、URD/UWR 识别、写值非十进制。
func TestParseRequestMoreErrorPaths(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"empty raw", []byte(""), "empty request"},
		{"only CRLF", []byte("\r\n"), "empty request"},
		{"connect with arg", []byte("CR X\r"), "takes no argument"},
		{"rds two tokens", []byte("RDS DM200.S\r"), "RDS needs <device> <count>"},
		{"wr two tokens", []byte("WR DM200.S\r"), "needs a device and a value"},
		{"wr bad device", []byte("WR XX1 5\r"), "unknown device code"},
		{"wrs three tokens", []byte("WRS DM200.S 2\r"), "WRS needs <device> <count> <values...>"},
		{"wrs count zero", []byte("WRS DM200.S 0 1\r"), "positive integer"},
		{"wr range", []byte("WR DM99999.S 1\r"), "out of range"},
		{"st bad device", []byte("ST XX1\r"), "unknown device code"},
		{"sts bad device", []byte("STS XX1 3\r"), "unknown device code"},
		{"sts count zero", []byte("STS R1 0\r"), "positive integer"},
		{"query with arg", []byte("?K X\r"), "takes no argument"},
		{"wr non-decimal", []byte("WR DM200.S abc\r"), "invalid syntax"},
	}
	for _, c := range cases {
		_, err := ParseRequest(c.raw)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: want %q, got %v", c.name, c.want, err)
		}
	}

	// WRS 值数超格式上限（.S 上限 256）：构造 257 个值。
	var sb strings.Builder
	sb.WriteString("WRS DM200.S 257")
	for i := 0; i < 257; i++ {
		sb.WriteString(" 1")
	}
	sb.WriteByte('\r')
	if _, err := ParseRequest([]byte(sb.String())); err == nil ||
		!strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("WRS over limit: %v", err)
	}

	// URD/UWR 仅识别命令、不再解析参数（形态依文档）。
	for _, cmd := range []string{"URD", "UWR"} {
		req, err := ParseRequest([]byte(cmd + " 0 DM0 1\r"))
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		if req.Cmd != cmd {
			t.Fatalf("%s cmd = %q", cmd, req.Cmd)
		}
	}
}

// TestBuilderMoreErrorPaths 补齐构造器的 checkRange 失败与 WRS 值越界分支。
func TestBuilderMoreErrorPaths(t *testing.T) {
	dm := mustArea(t, "dm")
	r := mustArea(t, "r")
	if _, err := BuildReadSeries(dm, 99999, -1, FormatU, 3); err == nil {
		t.Fatal("BuildReadSeries range should be rejected")
	}
	if _, err := BuildWriteSeries(dm, 99999, -1, FormatU, []int64{1}); err == nil {
		t.Fatal("BuildWriteSeries range should be rejected")
	}
	// WRS 单个值越界（.U 70000）。
	if _, err := BuildWriteSeries(dm, 0, -1, FormatU, []int64{70000}); err == nil {
		t.Fatal("BuildWriteSeries out-of-range value should be rejected")
	}
	// 强制命令编号越界（继电器通道上限 599）。
	if _, err := BuildForceSet(r, 99999, 0); err == nil {
		t.Fatal("BuildForceSet range should be rejected")
	}
	if _, err := BuildForceResetS(r, 99999, 0, 3); err == nil {
		t.Fatal("BuildForceResetS range should be rejected")
	}
}

// TestParseDeviceRelayNonDecimal 覆盖 relay 编号非十进制分支（R 后跟非数字）。
func TestParseDeviceRelayNonDecimal(t *testing.T) {
	if _, _, _, _, err := parseDevice("R12A"); err == nil ||
		!strings.Contains(err.Error(), "not decimal") {
		t.Fatalf("R12A should be non-decimal relay: %v", err)
	}
}

// TestDecodeTimerCounterContactZero 覆盖 contact "0" 分支。
func TestDecodeTimerCounterContactZero(t *testing.T) {
	contact, cur, sp, err := DecodeTimerCounter("0,100,200")
	if err != nil {
		t.Fatalf("DecodeTimerCounter: %v", err)
	}
	if contact || cur != 100 || sp != 200 {
		t.Fatalf("decoded = %v %d %d", contact, cur, sp)
	}
}
