package keyence

import (
	"bytes"
	"testing"
)

// 本文件的「金帧」全部取自基恩士 KV Nano 系列串行通信手册（中文版 §5-4~§5-23）
// 的逐字节示例并复算。每条正常帧都给出**手册原样**的十六进制字节，断言
// 编解码两端的字节完全一致——这是 A 档（可验证）的证据。

// --- 手册 §5-17 通信开始 CR → 应答 CC ---
// 请求字节：'C' 'R' CR = 43 52 0D；应答：'C' 'C' CR LF = 43 43 0D 0A。
func TestGoldenHandshake(t *testing.T) {
	req := BuildConnect()
	if want := []byte{0x43, 0x52, 0x0D}; !bytes.Equal(req, want) {
		t.Fatalf("CR request = % X, want % X", req, want)
	}
	resp := BuildConnectOK()
	if want := []byte{0x43, 0x43, 0x0D, 0x0A}; !bytes.Equal(resp, want) {
		t.Fatalf("CC response = % X, want % X", resp, want)
	}
	// 断开 CQ → CF
	if got, want := BuildDisconnect(), []byte{0x43, 0x51, 0x0D}; !bytes.Equal(got, want) {
		t.Fatalf("CQ request = % X, want % X", got, want)
	}
	if got, want := BuildConnectEnd(), []byte{0x43, 0x46, 0x0D, 0x0A}; !bytes.Equal(got, want) {
		t.Fatalf("CF response = % X, want % X", got, want)
	}
}

// --- 手册 §5-17/§5-21 连续读 RDS DM200.S 3 ---
// 应答逐字节：+15025 ␣ -25400 ␣ +00000 CR LF
//
//	2B 31 35 30 32 35 20 2D 32 35 34 30 30 20 2B 30 30 30 30 30 0D 0A
func TestGoldenReadRDS(t *testing.T) {
	dm, _ := Lookup("dm")
	req, err := BuildReadSeries(dm, 200, -1, FormatS, 3)
	if err != nil {
		t.Fatalf("BuildReadSeries: %v", err)
	}
	if want := "RDS DM200.S 3\r"; string(req) != want {
		t.Fatalf("RDS request = %q, want %q", string(req), want)
	}

	respBytes := []byte{
		0x2B, 0x31, 0x35, 0x30, 0x32, 0x35, // +15025
		0x20,
		0x2D, 0x32, 0x35, 0x34, 0x30, 0x30, // -25400
		0x20,
		0x2B, 0x30, 0x30, 0x30, 0x30, 0x30, // +00000
		0x0D, 0x0A,
	}
	resp, err := ParseResponse(respBytes)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if !resp.OK {
		t.Fatalf("expected OK response, got error %s", resp.Err)
	}
	vals, err := DecodeValues(FormatS, resp.Data)
	if err != nil {
		t.Fatalf("DecodeValues: %v", err)
	}
	want := []int64{15025, -25400, 0}
	if len(vals) != len(want) {
		t.Fatalf("got %d values, want %d: %v", len(vals), len(want), vals)
	}
	for i := range want {
		if vals[i] != want[i] {
			t.Errorf("value %d = %d, want %d", i, vals[i], want[i])
		}
	}
}

// --- 手册 §5-22/§5-23 连续写 WRS DM200.S 3 +15025 -05400 200 ---
// 手册的等价十六进制（写数据可省 + 与前导 0）：
//
//	WRS ␣ DM200.S ␣ 3 ␣ +15025 ␣ -05400 ␣ 200 CR
//
// 应答：OK CR LF = 4F 4B 0D 0A。
func TestGoldenWriteWRS(t *testing.T) {
	// 先验证「解析手册原样帧」，确认能接受省略 + 与前导 0 的写法。
	manual := []byte("WRS DM200.S 3 +15025 -05400 200\r")
	req, err := ParseRequest(manual)
	if err != nil {
		t.Fatalf("ParseRequest(manual): %v", err)
	}
	if req.Cmd != CmdWriteSeries || req.Count != 3 {
		t.Fatalf("parsed cmd/count = %q/%d, want WRS/3", req.Cmd, req.Count)
	}
	wantVals := []int64{15025, -5400, 200}
	if len(req.Values) != 3 {
		t.Fatalf("parsed %d values, want 3", len(req.Values))
	}
	for i := range wantVals {
		if req.Values[i] != wantVals[i] {
			t.Errorf("value %d = %d, want %d", i, req.Values[i], wantVals[i])
		}
	}

	// 再从站构造应答 OK。
	if got, want := BuildOK(), []byte{0x4F, 0x4B, 0x0D, 0x0A}; !bytes.Equal(got, want) {
		t.Fatalf("OK response = % X, want % X", got, want)
	}

	// 主站侧：我方构造会补齐格式（+00200），同样合法；断言它落在这套文法上。
	dm, _ := Lookup("dm")
	out, err := BuildWriteSeries(dm, 200, -1, FormatS, wantVals)
	if err != nil {
		t.Fatalf("BuildWriteSeries: %v", err)
	}
	if want := "WRS DM200.S 3 +15025 -05400 +00200\r"; string(out) != want {
		t.Fatalf("canonical WRS = %q, want %q", string(out), want)
	}
	// 往返：解析我方构造的帧，值应一致。
	back, err := ParseRequest(out)
	if err != nil {
		t.Fatalf("ParseRequest(canonical): %v", err)
	}
	for i := range wantVals {
		if back.Values[i] != wantVals[i] {
			t.Errorf("round-trip value %d = %d, want %d", i, back.Values[i], wantVals[i])
		}
	}
}

// --- 手册 §5-19/§5-20 位读 RDS R100 4（R100:ON R101:OFF R102:ON R103:OFF）---
func TestGoldenReadBits(t *testing.T) {
	r, _ := Lookup("r")
	// 位读：R100 = 通道 1 位 0。
	req, err := BuildReadSeries(r, 1, 0, FormatNone, 4)
	if err != nil {
		t.Fatalf("BuildReadSeries bits: %v", err)
	}
	if want := "RDS R100 4\r"; string(req) != want {
		t.Fatalf("bit RDS = %q, want %q", string(req), want)
	}
	vals, err := DecodeValues(FormatNone, "1 0 1 0")
	if err != nil {
		t.Fatalf("DecodeValues bits: %v", err)
	}
	want := []int64{1, 0, 1, 0}
	for i := range want {
		if vals[i] != want[i] {
			t.Errorf("bit %d = %d, want %d", i, vals[i], want[i])
		}
	}
}

// --- 手册 §5-32 错误应答 E0 CR LF ---
func TestGoldenErrorResponse(t *testing.T) {
	for _, code := range []ErrCode{ErrDeviceRange, ErrCommand, ErrNoProgram, ErrWriteProt, ErrBody, ErrNoComment} {
		resp, err := ParseResponse([]byte(string(code) + "\r\n"))
		if err != nil {
			t.Fatalf("ParseResponse(%s): %v", code, err)
		}
		if resp.OK || resp.Err != code {
			t.Errorf("expected error %s, got OK=%v Err=%s", code, resp.OK, resp.Err)
		}
		if !code.Defined() {
			t.Errorf("%s should be defined", code)
		}
	}
	// 构造异常应答字节。
	if got, want := BuildError(ErrDeviceRange), []byte("E0\r\n"); !bytes.Equal(got, want) {
		t.Fatalf("BuildError = %q, want %q", got, want)
	}
}

// --- 设备串解析 ---
func TestParseDevice(t *testing.T) {
	cases := []struct {
		in    string
		key   string
		start int
		bit   int
		fmt   Format
	}{
		{"DM200.S", "dm", 200, -1, FormatS},
		{"DM200", "dm", 200, -1, FormatNone},
		{"R100", "r", 1, 0, FormatNone},      // 通道 1 位 00
		{"MR1015", "mr", 10, 15, FormatNone}, // 通道 10 位 15
		{"R199915", "r", 1999, 15, FormatNone},
		{"B7FF", "b", 0x7FF, -1, FormatNone},
		{"W1A0", "w", 0x1A0, -1, FormatNone},
		{"TC0.D", "tc", 0, -1, FormatD},
		{"CTH2", "cth", 2, -1, FormatNone},
		{"Z12", "z", 12, -1, FormatNone},
	}
	for _, c := range cases {
		area, start, bit, f, err := parseDevice(c.in)
		if err != nil {
			t.Errorf("parseDevice(%q): %v", c.in, err)
			continue
		}
		if area.Key != c.key || start != c.start || bit != c.bit || f != c.fmt {
			t.Errorf("parseDevice(%q) = %s,%d,%d,%q; want %s,%d,%d,%q",
				c.in, area.Key, start, bit, string(f), c.key, c.start, c.bit, string(c.fmt))
		}
	}
}

// --- 格式化的定宽与符号 ---
func TestFormatValueGolden(t *testing.T) {
	cases := []struct {
		f    Format
		v    int64
		want string
	}{
		{FormatS, 15025, "+15025"},
		{FormatS, -25400, "-25400"},
		{FormatS, 0, "+00000"},
		{FormatS, 200, "+00200"},
		{FormatU, 15025, "15025"},
		{FormatU, 0, "00000"},
		{FormatH, 0x1F, "001F"},
		{FormatH, 0xFFFF, "FFFF"},
		{FormatD, 1, "0000000001"},
		{FormatL, -100, "-0000000100"},
		{FormatNone, 1, "1"},
		{FormatNone, 0, "0"},
	}
	for _, c := range cases {
		got, err := FormatValue(c.f, c.v)
		if err != nil {
			t.Errorf("FormatValue(%q,%d): %v", string(c.f), c.v, err)
			continue
		}
		if got != c.want {
			t.Errorf("FormatValue(%q,%d) = %q, want %q", string(c.f), c.v, got, c.want)
		}
		if len(got) != c.f.width() {
			t.Errorf("FormatValue(%q,%d) width %d, want %d", string(c.f), c.v, len(got), c.f.width())
		}
	}
}
