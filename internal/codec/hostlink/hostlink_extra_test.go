package hostlink

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// 本文件补「错误类型文本 / 组帧与解析的拒绝分支 / 字面量与辅助函数 / 收帧」。
//
// 与既有 hostlink_test.go 的分工：那边钉手册金帧、FCS 范围、帧预算与
// 请求↔应答↔FINS 往返；这边只补尚未走到的错误分支与辅助函数。金帧仍是
// 手写的十六进制串，坏帧只在金帧上改一个字符再由**独立**的异或重算 FCS，
// 不用被测代码自证。

// fcsOf 是测试侧独立的异或校验，刻意不复用包里的 FCS，避免「用被测
// 实现生成期望值」。逐字节异或与手册定义完全一致。
func fcsOf(b []byte) byte {
	var x byte
	for _, c := range b {
		x ^= c
	}
	return x
}

// frameFromBody 把「@ 到正文末字符」的 body 包成完整帧（含独立算出的 FCS/`*`/CR）。
func frameFromBody(t *testing.T, body string) []byte {
	t.Helper()
	return withCR(body + hexUpper(fcsOf([]byte(body))) + "*")
}

// goldenBody 去掉金帧末尾的两位 FCS 与 `*`。
func goldenBody(golden string) string {
	return golden[:len(golden)-3]
}

// replaceAt 返回把 golden 里第 i 个字符换成 c、**保留原 FCS** 的帧体（含 `*`）。
// 用于构造 FCS 不符的帧——重新算 FCS 会把它变回合法帧。
func replaceAt(golden string, i int, c byte) string {
	b := []byte(golden)
	b[i] = c
	return string(b)
}

// mutate 返回把 golden 里第 i 个字符换成 c 后、按独立异或重算 FCS 的新帧。
func mutate(t *testing.T, golden string, i int, c byte) []byte {
	t.Helper()
	b := []byte(goldenBody(golden))
	b[i] = c
	return frameFromBody(t, string(b))
}

// ---------------------------------------------------------------------------
// 错误类型
// ---------------------------------------------------------------------------

func TestFCSMismatchTextAndClass(t *testing.T) {
	// 直接用金帧改一个数据字符、**保留原 FCS**，得到一条校验不符的帧。
	frame := withCR(replaceAt(goldenReadResponse, 17, '9'))
	_, err := ParseResponse(frame)
	var mm *FCSMismatch
	if !errors.As(err, &mm) {
		t.Fatalf("err = %v, want *FCSMismatch", err)
	}
	msg := mm.Error()
	if !strings.Contains(msg, "FCS mismatch") ||
		!strings.Contains(msg, hexUpper(mm.Got)) || !strings.Contains(msg, hexUpper(mm.Want)) {
		t.Fatalf("FCSMismatch.Error() = %q", msg)
	}
	// 校验错是线路问题，不是点位问题——必须能标记为通信错误。
	if !mm.Comm() {
		t.Fatal("FCSMismatch must be classified as a comm error")
	}
}

func TestEndCodeTextAll(t *testing.T) {
	known := map[byte]string{
		0x00: "normal completion",
		0x01: "not executable in RUN mode",
		0x02: "not executable in MONITOR mode",
		0x03: "user memory write-protected",
		0x04: "address overflow",
		0x0b: "not executable in PROGRAM mode",
		0x13: "FCS error",
		0x14: "format error",
		0x15: "entry number data error",
		0x16: "command not supported",
		0x18: "frame length error",
		0x19: "not executable",
		0x20: "could not create I/O table",
		0x21: "not executable due to CPU Unit error",
		0x23: "user memory protected",
	}
	for code, want := range known {
		if got := EndCodeText(code); got != want {
			t.Errorf("EndCodeText(0x%02X) = %q, want %q", code, got, want)
		}
	}
	if got := EndCodeText(0x7f); got != "unknown end code" {
		t.Fatalf("unknown = %q", got)
	}
	// Error() 必须把结束码与文字说明一起给出。
	msg := (&EndCodeError{Code: 0x14}).Error()
	if !strings.Contains(msg, "0x14") || !strings.Contains(msg, "format error") {
		t.Fatalf("EndCodeError.Error() = %q", msg)
	}
}

func TestUnitMismatchTextAndClass(t *testing.T) {
	e := &UnitMismatch{Got: 3, Want: 7}
	msg := e.Error()
	for _, want := range []string{"03", "07", "same unit number"} {
		if !strings.Contains(msg, want) {
			t.Errorf("UnitMismatch.Error() = %q, missing %q", msg, want)
		}
	}
	if !e.Comm() {
		t.Fatal("UnitMismatch must be a comm error")
	}
}

func TestSIDMismatchTextAndClass(t *testing.T) {
	e := &SIDMismatch{Got: 0x01, Want: 0x02}
	msg := e.Error()
	for _, want := range []string{"01", "02", "late response"} {
		if !strings.Contains(msg, want) {
			t.Errorf("SIDMismatch.Error() = %q, missing %q", msg, want)
		}
	}
	if !e.Comm() {
		t.Fatal("SIDMismatch must be a comm error")
	}
}

// ---------------------------------------------------------------------------
// 组帧上限
// ---------------------------------------------------------------------------

func TestBuildResponseRejectsOutOfRange(t *testing.T) {
	if _, err := BuildResponse(Response{Unit: MaxUnit + 1}); err == nil {
		t.Fatal("unit 32 must be rejected")
	}
	// 数据上限是 1076 字符 = 538 字节；多一个字节必须拒绝。
	if _, err := BuildResponse(Response{Data: make([]byte, MaxDataChars/2+1)}); err == nil {
		t.Fatal("oversized response data must be rejected")
	}
	if _, err := BuildResponse(Response{Data: make([]byte, MaxDataChars/2)}); err != nil {
		t.Fatalf("data at the limit must fit: %v", err)
	}
}

// TestBuildUnitIsDecimal 钉住单元号是两位**十进制**、等待时间是单位**十六进制**。
// 把单元号按十六进制写（31 → "1F"）是这套协议最常见的进制陷阱。
func TestBuildUnitIsDecimal(t *testing.T) {
	frame, err := Build(Request{Unit: 31, Wait: 12, MRC: 1, SRC: 1})
	if err != nil {
		t.Fatal(err)
	}
	if string(frame[1:3]) != "31" {
		t.Fatalf("unit field = %q, want \"31\" (decimal, not 1F)", frame[1:3])
	}
	if frame[5] != 'C' {
		t.Fatalf("wait field = %q, want 'C' (single hex digit)", frame[5])
	}
	// 应答的单元号同样是十进制。
	resp, err := BuildResponse(Response{Unit: 31})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp[1:3]) != "31" {
		t.Fatalf("response unit field = %q, want \"31\"", resp[1:3])
	}
}

func TestFromFINSRejectsShort(t *testing.T) {
	if _, err := FromFINS(0, 0, 0, make([]byte, 11)); err == nil {
		t.Fatal("11-byte FINS frame must be rejected")
	}
	if _, err := FromFINS(0, 0, 0, make([]byte, 12)); err != nil {
		t.Fatalf("12-byte FINS frame must be accepted: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 解析的拒绝分支
// ---------------------------------------------------------------------------

func TestParseRequestRejects(t *testing.T) {
	// split 失败：太短 / 不以 @ 开头 / 定界符缺失。
	if _, err := ParseRequest([]byte("@00FA")); err == nil {
		t.Fatal("short request accepted")
	}
	if _, err := ParseRequest(mutate(t, goldenReadRequest, 0, 'A')); err == nil {
		t.Fatal("request not starting with @ accepted")
	}
	// 等待时间不是十六进制字符（split 先校验 FCS，故改字符后重算）。
	if _, err := ParseRequest(mutate(t, goldenReadRequest, 5, 'G')); err == nil {
		t.Fatal("bad wait digit accepted")
	}
	// 头字段不是十六进制。
	if _, err := ParseRequest(mutate(t, goldenReadRequest, 6, 'G')); err == nil {
		t.Fatal("bad ICF accepted")
	}
	// 正文含非十六进制字符（长度仍为偶数）。
	if _, err := ParseRequest(mutate(t, goldenReadRequest, 18, 'G')); err == nil {
		t.Fatal("bad command text accepted")
	}
	// 单元号不是十进制。
	if _, err := ParseRequest(mutate(t, goldenReadRequest, 1, 'A')); err == nil {
		t.Fatal("non-decimal unit accepted")
	}
}

func TestParseResponseRejects(t *testing.T) {
	// 结束码不是十六进制。
	if _, err := ParseResponse(mutate(t, goldenReadResponse, 5, 'G')); err == nil {
		t.Fatal("bad end code accepted")
	}
	// 头字段不是十六进制。
	if _, err := ParseResponse(mutate(t, goldenReadResponse, 7, 'G')); err == nil {
		t.Fatal("bad ICF accepted")
	}
	// FINS 结束码的高字节 / 低字节不是十六进制。
	if _, err := ParseResponse(mutate(t, goldenReadResponse, 19, 'G')); err == nil {
		t.Fatal("bad FINS end code hi accepted")
	}
	if _, err := ParseResponse(mutate(t, goldenReadResponse, 21, 'G')); err == nil {
		t.Fatal("bad FINS end code lo accepted")
	}
	// 数据域含非十六进制字符。
	lastData := len(goldenBody(goldenReadResponse)) - 1
	if _, err := ParseResponse(mutate(t, goldenReadResponse, lastData, 'G')); err == nil {
		t.Fatal("bad data field accepted")
	}
	// 单元号不是十进制。
	if _, err := ParseResponse(mutate(t, goldenReadResponse, 1, 'A')); err == nil {
		t.Fatal("non-decimal unit accepted")
	}
}

// TestSplitRejectsBadFCSField 覆盖「FCS 两位本身不是十六进制」，
// 它与「FCS 值不符」是两条不同的分支。
func TestSplitRejectsBadFCSField(t *testing.T) {
	body := goldenBody(goldenReadResponse)
	bad := body + "ZZ" + "*"
	if _, err := ParseResponse(withCR(bad)); err == nil ||
		!strings.Contains(err.Error(), "bad FCS field") {
		t.Fatalf("err = %v, want bad FCS field", err)
	}
}

// TestParseBodyFieldErrors 直接覆盖精简头每个字段的坏字面量分支
// （通过完整帧构造需要六份不同的坏帧，这里直接喂公共头更聚焦）。
func TestParseBodyFieldErrors(t *testing.T) {
	good := "40000000" + "0101" + "0011"
	if _, _, err := parseBody([]byte(good)); err != nil {
		t.Fatalf("good body rejected: %v", err)
	}
	cases := []struct {
		name string
		body string
		want string
	}{
		{"过短", "40000000", "body too short"},
		{"ICF", "G0000000" + "0101", "bad ICF"},
		{"DA2", "40G00000" + "0101", "bad DA2"},
		{"SA2", "4000G000" + "0101", "bad SA2"},
		{"SID", "400000G0" + "0101", "bad SID"},
		{"MRC", "40000000" + "G101", "bad command code"},
		{"SRC", "40000000" + "01G1", "bad command code"},
		{"正文奇数长度", "40000000" + "0101" + "001", "odd number"},
	}
	for _, c := range cases {
		_, _, err := parseBody([]byte(c.body))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// 字面量与辅助函数
// ---------------------------------------------------------------------------

func TestHexVal(t *testing.T) {
	cases := []struct {
		c    byte
		want byte
		ok   bool
	}{
		{'0', 0, true}, {'9', 9, true},
		{'A', 10, true}, {'F', 15, true},
		{'a', 10, true}, {'f', 15, true},
		{'G', 0, false}, {'/', 0, false},
	}
	for _, c := range cases {
		got, ok := hexVal(c.c)
		if got != c.want || ok != c.ok {
			t.Errorf("hexVal(%q) = %d,%v; want %d,%v", c.c, got, ok, c.want, c.ok)
		}
	}
	// parseHex1 接受小写、拒绝非十六进制。
	if v, err := parseHex1('b'); err != nil || v != 11 {
		t.Fatalf("parseHex1('b') = %d, %v", v, err)
	}
	if _, err := parseHex1('g'); err == nil {
		t.Fatal("parseHex1('g') accepted")
	}
}

func TestParseHex2Rejects(t *testing.T) {
	if _, err := parseHex2([]byte("A")); err == nil {
		t.Fatal("1-char hex accepted")
	}
	if _, err := parseHex2([]byte("GA")); err == nil {
		t.Fatal("bad high nibble accepted")
	}
	if _, err := parseHex2([]byte("AG")); err == nil {
		t.Fatal("bad low nibble accepted")
	}
	if v, err := parseHex2([]byte("af")); err != nil || v != 0xaf {
		t.Fatalf("parseHex2(af) = %02X, %v", v, err)
	}
}

func TestParseDec2Rejects(t *testing.T) {
	if _, err := parseDec2([]byte("1")); err == nil {
		t.Fatal("1-char decimal accepted")
	}
	if _, err := parseDec2([]byte("1A")); err == nil {
		t.Fatal("non-decimal accepted")
	}
	if v, err := parseDec2([]byte("31")); err != nil || v != 31 {
		t.Fatalf("parseDec2(31) = %d, %v", v, err)
	}
}

func TestDecodeHexAll(t *testing.T) {
	if _, err := decodeHexAll([]byte("123")); err == nil {
		t.Fatal("odd hex accepted")
	}
	if b, err := decodeHexAll(nil); err != nil || b != nil {
		t.Fatalf("decodeHexAll(nil) = %v, %v", b, err)
	}
	if _, err := decodeHexAll([]byte("GG")); err == nil {
		t.Fatal("bad hex accepted")
	}
	if b, err := decodeHexAll([]byte("00FF")); err != nil || !bytes.Equal(b, []byte{0x00, 0xFF}) {
		t.Fatalf("decodeHexAll = % X, %v", b, err)
	}
}

// TestFINSKeepsDistinctCommandCodes 用 MRC≠SRC 的应答钉住 FINS 帧里
// out[10]=MRC、out[11]=SRC 的顺序。用 MRC==SRC 的样例无法区分两者。
func TestFINSKeepsDistinctCommandCodes(t *testing.T) {
	resp := Response{ICF: 0x40, MRC: 0x01, SRC: 0x02, FinsEndCode: 0x1103}
	frame := resp.FINS()
	if len(frame) < 14 {
		t.Fatalf("FINS frame too short: %d", len(frame))
	}
	if frame[10] != 0x01 || frame[11] != 0x02 {
		t.Fatalf("MRC/SRC = %02X/%02X, want 01/02", frame[10], frame[11])
	}
}

func TestWordsFor(t *testing.T) {
	cases := []struct {
		bits, write bool
		want        int
	}{
		{true, true, MaxWriteBits},
		{true, false, MaxReadBits},
		{false, true, MaxWriteWords},
		{false, false, MaxReadWords},
	}
	for _, c := range cases {
		if got := WordsFor(c.bits, c.write); got != c.want {
			t.Errorf("WordsFor(%v,%v) = %d, want %d", c.bits, c.write, got, c.want)
		}
	}
	// 数字必须与字符预算一致，不能照抄 FINS/TCP 的 999。
	if MaxReadBits*2 > MaxDataChars || MaxWriteBits*2 > MaxTextChars {
		t.Fatal("bit limits exceed the character budget")
	}
}

func TestPeekUnit(t *testing.T) {
	if _, err := PeekUnit([]byte("@0")); err == nil {
		t.Fatal("too-short frame accepted")
	}
	if _, err := PeekUnit([]byte("X00FA0")); err == nil {
		t.Fatal("frame not starting with @ accepted")
	}
	if got, err := PeekUnit(withCR(goldenReadRequest)); err != nil || got != 0 {
		t.Fatalf("PeekUnit = %d, %v", got, err)
	}
	// 单元号非十进制：PeekUnit 只做尽力定位，仍应报错而不是回 0。
	if _, err := PeekUnit([]byte("@A0FA0")); err == nil {
		t.Fatal("non-decimal unit accepted")
	}
	if got, err := PeekUnit([]byte("@31FA0")); err != nil || got != 31 {
		t.Fatalf("PeekUnit(31) = %d, %v", got, err)
	}
}

// ---------------------------------------------------------------------------
// 收帧
// ---------------------------------------------------------------------------

func TestReaderNextEOF(t *testing.T) {
	r := NewReader(&fakeStream{})
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("Next on empty stream = %v, want io.EOF", err)
	}
}

func TestReadFramePropagatesNextError(t *testing.T) {
	r := NewReader(&fakeStream{})
	if _, err := r.ReadFrame(0, 0); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame on empty stream = %v, want io.EOF", err)
	}
}

func TestReadFramePropagatesParseError(t *testing.T) {
	// FCS 不符：ReadFrame 必须把解析错误原样上抛，而不是当成一条应答。
	r := NewReader(&fakeStream{buf: withCR(replaceAt(goldenReadResponse, 17, '9'))})
	_, err := r.ReadFrame(0, 0)
	var mm *FCSMismatch
	if !errors.As(err, &mm) {
		t.Fatalf("err = %v, want *FCSMismatch", err)
	}
}
