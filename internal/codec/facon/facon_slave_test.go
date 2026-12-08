package facon

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// 本文件是「从站侧」的补强：主站 Build* 组帧 → 内置从站 ParseRequest 回环，
// 内置从站 BuildResponse/BuildErrorResponse 组应答 → ParseResponse 回环，
// 以及地址文法、计数、错误码与两侧 fail-closed 的确定性分支。
//
// 为什么要单列：主站只组帧、从站只解帧，两者各自「看起来对」但拼起来错位
// （例如把请求正文首字符误当错误码吞掉）是现场最难查的一类问题。这里逐条
// 用 Build 出来、带真实 LRC 的帧回灌解析器，保证两边对同一帧的理解一致。
//
// 说明：wordAddress 里 `width < 1`、`!area.Wordable` 两个防御分支与
// Lookup 的 `strings.EqualFold(a.Code, name)` 分支，在「Area 一律来自
// Lookup/Areas」的契约下不可达（区码最长 2 字符、全部位区 Wordable、
// lower(Code)==Key 使 Key 比较必然先命中）。为了不假造输入凑覆盖，
// 前两者改用导出函数 FormatWordAddress 接收手工构造的畸形 Area 触发——
// 这正是该防御分支存在的意义；EqualFold 分支如实记为不可达。

// ---------------------------------------------------------------------------
// 请求回环：每个主站组帧命令都被 ParseRequest 原样解出
// ---------------------------------------------------------------------------

func TestParseRequestRoundTrip(t *testing.T) {
	m := mustArea(t, "m")
	y := mustArea(t, "y")
	r := mustArea(t, "r")
	// mb 收编 ([]byte, error) 的组帧结果；多值转发要求参数恰好匹配。
	mb := func(frame []byte, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatalf("build frame failed: %v", err)
		}
		return frame
	}

	cases := []struct {
		name  string
		frame []byte
		cmd   string
		data  string
	}{
		{"status", mb(BuildStatus(1)), CmdStatus, ""},
		{"run", mb(BuildRunStop(1, true)), CmdRunStop, "1"},
		{"stop", mb(BuildRunStop(1, false)), CmdRunStop, "0"},
		{"read-bits", mb(BuildReadBits(1, m, 100, 10)), CmdReadBits, "0AM0100"},
		{"write-bits", mb(BuildWriteBits(1, m, 5, []bool{true, false, true, true})), CmdWriteBits, "04M00051011"},
		{"read-words", mb(BuildReadWords(1, r, 12, 3)), CmdReadWords, "03R00012"},
		{"write-words", mb(BuildWriteWords(1, y, 8, []byte{0xAA, 0xAA, 0x55, 0x55})), CmdWriteWords, "02WY0008AAAA5555"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, err := ParseRequest(c.frame)
			if err != nil {
				t.Fatalf("ParseRequest failed: %v", err)
			}
			if req.Station != 1 {
				t.Errorf("station = %d, want 1", req.Station)
			}
			if req.Cmd != c.cmd {
				t.Errorf("cmd = %q, want %q", req.Cmd, c.cmd)
			}
			if req.Data != c.data {
				t.Errorf("data = %q, want %q", req.Data, c.data)
			}
			if !bytes.Equal(req.Raw, c.frame) {
				t.Errorf("Raw not preserved")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 两侧 fail-closed：坏帧必须被拒，不能把噪声当命令执行
// ---------------------------------------------------------------------------

func TestParseRequestRejects(t *testing.T) {
	good, err := BuildStatus(1)
	if err != nil {
		t.Fatalf("BuildStatus failed: %v", err)
	}

	cases := []struct {
		name string
		raw  []byte
	}{
		{"too short", []byte{STX, '0', '1'}},
		{"bad STX", []byte{'A', '0', '1', '4', '0', '4', 'A', ETX}},
		{"missing ETX", []byte{STX, '0', '1', '4', '0', '4', 'A', 'Z'}},
		{"bad LRC", func() []byte {
			bad := append([]byte(nil), good...)
			bad[4] = '5' // 改命令码，LRC 立刻对不上
			return bad
		}()},
		// 结构完整、LRC 正确，但站号字段不是十六进制 → ParseStation 报错。
		{"invalid station", AppendLRC([]byte{STX, 'Z', 'Z', '4', '0'})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := ParseRequest(c.raw); err == nil {
				t.Fatalf("ParseRequest(% X) should fail", c.raw)
			}
		})
	}
}

func TestParseResponseBadStationAndEmptyBody(t *testing.T) {
	// 站号非十六进制 → ParseStation 错误分支。
	if _, err := ParseResponse(AppendLRC([]byte{STX, 'Z', 'Z', '4', '0'})); err == nil {
		t.Fatal("response with bad station should fail")
	}
	// 合法 8 字节帧、正文为空 → 没有错误码字符，必须拒绝。
	if _, err := ParseResponse(AppendLRC([]byte{STX, '0', '1', '4', '0'})); err == nil {
		t.Fatal("response with empty body should fail (no error code)")
	}
}

// ---------------------------------------------------------------------------
// 内置从站组应答 → 主站解析回环
// ---------------------------------------------------------------------------

func TestBuildResponseRoundTrip(t *testing.T) {
	frame, err := BuildResponse(1, CmdReadWords, "10A57FC40001")
	if err != nil {
		t.Fatalf("BuildResponse failed: %v", err)
	}
	if frame[0] != STX || frame[len(frame)-1] != ETX {
		t.Fatalf("frame not delimited by STX/ETX: % X", frame)
	}
	resp, err := ParseResponse(frame)
	if err != nil {
		t.Fatalf("ParseResponse failed: %v", err)
	}
	if !resp.OK() {
		t.Fatalf("expected OK response, got error %q", resp.ErrCode)
	}
	if resp.Cmd != CmdReadWords || resp.Data != "10A57FC40001" {
		t.Fatalf("resp = cmd %q data %q", resp.Cmd, resp.Data)
	}
	words, err := DecodeWords(resp.Data)
	if err != nil {
		t.Fatalf("DecodeWords failed: %v", err)
	}
	if want := []byte{0x10, 0xA5, 0x7F, 0xC4, 0x00, 0x01}; !bytes.Equal(words, want) {
		t.Fatalf("words = % X, want % X", words, want)
	}
}

func TestBuildErrorResponseRoundTrip(t *testing.T) {
	frame, err := BuildErrorResponse(1, CmdReadWords, 'A')
	if err != nil {
		t.Fatalf("BuildErrorResponse failed: %v", err)
	}
	// 本文只有错误码一个字符：STX+"01"+"46"+"A"+LRC+ETX。
	wantBody := []byte{STX, '0', '1', '4', '6', 'A'}
	if !bytes.Equal(frame, AppendLRC(wantBody)) {
		t.Fatalf("error response = % X, want % X", frame, AppendLRC(wantBody))
	}
	resp, err := ParseResponse(frame)
	if err != nil {
		t.Fatalf("ParseResponse failed: %v", err)
	}
	if resp.OK() {
		t.Fatal("expected an error response")
	}
	var ec *ErrorCode
	if !errors.As(resp.Err(), &ec) || ec.Code != 'A' {
		t.Fatalf("Err() = %v, want ErrorCode A", resp.Err())
	}
	if resp.Data != "" {
		t.Errorf("error response Data = %q, want empty", resp.Data)
	}
}

// ---------------------------------------------------------------------------
// Response / ErrorCode 分支
// ---------------------------------------------------------------------------

func TestResponseOKErr(t *testing.T) {
	ok := Response{ErrCode: '0'}
	if !ok.OK() {
		t.Error("ErrCode '0' should be OK")
	}
	if err := ok.Err(); err != nil {
		t.Errorf("OK response Err() = %v, want nil", err)
	}
	bad := Response{ErrCode: '9'}
	if bad.OK() {
		t.Error("ErrCode '9' should not be OK")
	}
	if bad.Err() == nil {
		t.Error("error response Err() = nil")
	}
}

func TestErrorCodeErrorAndText(t *testing.T) {
	known := &ErrorCode{Code: 'A'}
	if got := known.Text(); got != "illegal address" {
		t.Errorf("Text(A) = %q", got)
	}
	msg := known.Error()
	if !strings.Contains(msg, "error AH") || !strings.Contains(msg, "illegal address") {
		t.Errorf("Error() = %q", msg)
	}
	// 未收录的错误码 → 兜底文案。
	unknown := &ErrorCode{Code: 'Z'}
	if got := unknown.Text(); got != "unknown error code" {
		t.Errorf("Text(Z) = %q, want unknown error code", got)
	}
}

// ---------------------------------------------------------------------------
// 计数
// ---------------------------------------------------------------------------

func TestParseCountFields(t *testing.T) {
	cases := []struct {
		in   string
		want int
		bad  bool
	}{
		{"0A", 10, false},
		{"FF", 255, false},
		// 手册约定 "00" 表示 256，但 ParseCount 只做十六进制解析，返回 0；
		// "00=256" 是调用方的语义约定，不在本函数内。
		{"00", 0, false},
		{"5", 0, true},
		{"ZZ", 0, true},
	}
	for _, c := range cases {
		got, err := ParseCount(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("ParseCount(%q) should fail", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseCount(%q) failed: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseCount(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// 地址文法：位点 / 字地址
// ---------------------------------------------------------------------------

func TestParseBitAddressText(t *testing.T) {
	// 正常解析。
	if a, n, err := ParseBitAddress("M0100"); err != nil || a.Key != "m" || n != 100 {
		t.Fatalf("ParseBitAddress(M0100) = %+v,%d,%v", a, n, err)
	}
	if a, n, err := ParseBitAddress("X0000"); err != nil || a.Key != "x" || n != 0 {
		t.Fatalf("ParseBitAddress(X0000) = %+v,%d,%v", a, n, err)
	}
	// 缺数字（rest 为空）→ parseDecDigits 报错。
	if _, _, err := ParseBitAddress("M"); err == nil {
		t.Error("ParseBitAddress(M) should fail")
	}
	// 非十进制数字。
	if _, _, err := ParseBitAddress("MABCD"); err == nil {
		t.Error("ParseBitAddress(MABCD) should fail")
	}
	// 区码是字区（D 不是位区）→ 遍历跳过 → unknown。
	if _, _, err := ParseBitAddress("D0000"); err == nil {
		t.Error("ParseBitAddress(D0000) should fail")
	}
	// 完全未知区码。
	if _, _, err := ParseBitAddress("Q0000"); err == nil {
		t.Error("ParseBitAddress(Q0000) should fail")
	}
}

func TestParseWordAddressText(t *testing.T) {
	cases := []struct {
		in  string
		key string
		off int
		bad bool
	}{
		{"D00012", "d", 12, false},
		// 最长前缀匹配：RT 不能被 R 抢走。
		{"RT0007", "rt", 7, false},
		{"RC4095", "rc", 4095, false},
		{"F00000", "f", 0, false},
		// 位区带 W 前缀按字访问。
		{"WX0008", "x", 8, false},
		{"WY00024", "y", 24, false},
		// W 分支里的非十进制失败。
		{"WXABCD", "", 0, true},
		// W 分支里的未知区码。
		{"WZ0000", "", 0, true},
		// 非 W 分支里的非十进制失败。
		{"DABC", "", 0, true},
		// 非 W 分支、区码是位区（D/R/RT/RC/F 之后继续跳过位区）→ unknown。
		{"X00000", "", 0, true},
	}
	for _, c := range cases {
		a, n, err := ParseWordAddress(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("ParseWordAddress(%q) should fail", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseWordAddress(%q) failed: %v", c.in, err)
			continue
		}
		if a.Key != c.key || n != c.off {
			t.Errorf("ParseWordAddress(%q) = %q,%d; want %q,%d", c.in, a.Key, n, c.key, c.off)
		}
	}
}

// 数字串超出 int 范围时 strconv.Atoi 返回 ErrRange，走「bad decimal」分支。
func TestParseDecDigitsOverflow(t *testing.T) {
	if _, _, err := ParseBitAddress("M" + strings.Repeat("9", 30)); err == nil {
		t.Fatal("overflowing decimal digits should fail")
	}
}

func TestFormatAddresses(t *testing.T) {
	m := mustArea(t, "m")
	d := mustArea(t, "d")
	x := mustArea(t, "x")

	if got, err := FormatBitAddress(m, 100); err != nil || got != "M0100" {
		t.Fatalf("FormatBitAddress(m,100) = %q,%v", got, err)
	}
	if _, err := FormatBitAddress(m, -1); err == nil {
		t.Error("FormatBitAddress(m,-1) should fail")
	}
	if _, err := FormatBitAddress(m, 10000); err == nil {
		t.Error("FormatBitAddress(m,10000) should fail")
	}
	if got, err := FormatWordAddress(d, 12); err != nil || got != "D00012" {
		t.Fatalf("FormatWordAddress(d,12) = %q,%v", got, err)
	}
	if _, err := FormatWordAddress(d, 100000); err == nil {
		t.Error("FormatWordAddress(d,100000) should fail (5 digits max)")
	}
	if got, err := FormatWordAddress(x, 8); err != nil || got != "WX0008" {
		t.Fatalf("FormatWordAddress(x,8) = %q,%v", got, err)
	}
	if _, err := FormatWordAddress(x, 10000); err == nil {
		t.Error("FormatWordAddress(x,10000) should fail")
	}

	// 防御分支：只有当调用方手工构造畸形 Area 时才会触发（正常 Area 全来自
	// Lookup/Areas，不会出现这两种形状）。这里验证导出函数确实拦住了它们。
	if _, err := FormatWordAddress(Area{Code: "ABCDEF", Kind: KindWord}, 0); err == nil {
		t.Error("word area code of 6 chars should be rejected as too long")
	}
	if _, err := FormatWordAddress(Area{Code: "X", Kind: KindBit, Wordable: false}, 0); err == nil {
		t.Error("non-wordable bit area should be rejected for word access")
	}
}

// ---------------------------------------------------------------------------
// 区域表
// ---------------------------------------------------------------------------

func TestAreasAndKeys(t *testing.T) {
	all := Areas()
	if len(all) != 11 {
		t.Fatalf("Areas() has %d entries, want 11", len(all))
	}
	if all[0].Key != "x" || all[len(all)-1].Key != "f" {
		t.Errorf("Areas() order = first %q last %q", all[0].Key, all[len(all)-1].Key)
	}
	keys := Keys()
	want := []string{"x", "y", "m", "s", "t", "c", "d", "r", "rt", "rc", "f"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("Keys() = %v, want %v", keys, want)
	}
	// Areas 返回副本：改返回值不能污染内部表。
	all[0].Key = "mutated"
	if again := Areas(); again[0].Key != "x" {
		t.Error("Areas() did not return a copy")
	}
}

// ---------------------------------------------------------------------------
// Build* 的错误路径（参数越界 / 区型不符 / 站号非法）
// ---------------------------------------------------------------------------

func TestBuildErrorPaths(t *testing.T) {
	m := mustArea(t, "m")
	d := mustArea(t, "d")

	cases := []struct {
		name string
		fn   func() ([]byte, error)
	}{
		{"readbits word area", func() ([]byte, error) { return BuildReadBits(1, d, 0, 1) }},
		{"readbits bad start", func() ([]byte, error) { return BuildReadBits(1, m, 10000, 1) }},
		{"writebits word area", func() ([]byte, error) { return BuildWriteBits(1, d, 0, []bool{true}) }},
		{"writebits bad start", func() ([]byte, error) { return BuildWriteBits(1, m, -1, []bool{true}) }},
		{"readwords zero count", func() ([]byte, error) { return BuildReadWords(1, d, 0, 0) }},
		{"readwords bad offset", func() ([]byte, error) { return BuildReadWords(1, d, 100000, 1) }},
		{"writewords empty", func() ([]byte, error) { return BuildWriteWords(1, d, 0, nil) }},
		{"writewords odd", func() ([]byte, error) { return BuildWriteWords(1, d, 0, []byte{1}) }},
		{"writewords bad offset", func() ([]byte, error) { return BuildWriteWords(1, d, 100000, []byte{0, 0}) }},
		{"status bad station", func() ([]byte, error) { return BuildStatus(Station(255)) }},
		{"response over MaxData", func() ([]byte, error) {
			return BuildResponse(1, CmdStatus, strings.Repeat("A", MaxData+1))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := c.fn(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

// request 的正文上限是 500 字符；正好 500 必须通过，"0"+499 = 500。
func TestResponseDataAtLimit(t *testing.T) {
	data := strings.Repeat("A", MaxData-1) // "0"+data = MaxData 字符
	frame, err := BuildResponse(1, CmdStatus, data)
	if err != nil {
		t.Fatalf("BuildResponse at limit should succeed: %v", err)
	}
	resp, err := ParseResponse(frame)
	if err != nil {
		t.Fatalf("ParseResponse at limit failed: %v", err)
	}
	if !resp.OK() || resp.Data != data {
		t.Fatalf("round-trip at limit: OK=%v len(Data)=%d", resp.OK(), len(resp.Data))
	}
}

// ---------------------------------------------------------------------------
// FrameLen 超长：缓冲区超过 MaxFrame 仍无 ETX
// ---------------------------------------------------------------------------

func TestFrameLenOverMax(t *testing.T) {
	buf := bytes.Repeat([]byte{'A'}, MaxFrame+16)
	if n, ok := FrameLen(buf); ok || n != 0 {
		t.Fatalf("FrameLen(overlong) = %d,%v; want 0,false", n, ok)
	}
}

// ---------------------------------------------------------------------------
// ChecksumError.Error：携带的 LRC 与计算值都要出现在文案里
// ---------------------------------------------------------------------------

func TestChecksumErrorString(t *testing.T) {
	frame := []byte{0x02, 0x30, 0x31, 0x34, 0x30, 0x43, 0x37, 0x03}
	ce := &ChecksumError{Want: 0x00, Frame: frame}
	msg := ce.Error()
	if !strings.Contains(msg, "C7H") || !strings.Contains(msg, "00H") {
		t.Errorf("ChecksumError.Error() = %q, want carrier C7H and computed 00H", msg)
	}
	// Frame 太短时不能越界，仍返回可读文案。
	short := &ChecksumError{Want: 0x4A, Frame: []byte{0x02}}
	if msg := short.Error(); !strings.Contains(msg, "4AH") {
		t.Errorf("short ChecksumError.Error() = %q", msg)
	}
}

// DecodeWords 的高字节坏数据（err1 分支）；低字节坏数据由既有测试覆盖。
func TestDecodeWordsBadHighByte(t *testing.T) {
	if _, err := DecodeWords("Z1A5"); err == nil {
		t.Fatal("non-hex high byte should be rejected")
	}
}

// parseHexByte 长度不为 2 的防御分支。
func TestParseHexByteLen(t *testing.T) {
	if _, err := parseHexByte("A"); err == nil {
		t.Fatal("parseHexByte(A) should fail")
	}
	if v, err := parseHexByte("C7"); err != nil || v != 0xC7 {
		t.Fatalf("parseHexByte(C7) = %#x,%v", v, err)
	}
}
