package mewtocol

// 本文件补齐既有测试没覆盖到的路径：各 Build* 的「非法站号 / 越界 / 非该区 /
// 超字数」拒绝分支、ParseRequest 的正文分支错误、应答与请求的错误类型文本、
// 以及几个一直没被调用过的纯函数（Keys / Words / ErrorClass.String / Buffered）。
//
// 与 mewtocol_test.go 的分工：那份钉的是「正确帧长什么样」，这份钉的是
// 「坏东西必须被挡在哪个门口」。两者都不能少——只有正向用例时，把某个校验
// 删掉测试照样绿；只有拒绝用例时，又没人证明合法帧真的能过。

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// wreq 造一条用 "**" 免校验的请求帧：站号 01，BCC 位写成 **。
//
// ParseRequest 的一侧必须容忍主站免校验（手册允许），因此正文里放什么都能
// 走到「BCC 之后」的解析逻辑——这样测正文分支时不必为每条坏帧重算 BCC。
func wreq(body string) []byte {
	return []byte("%01#" + body + "**\r")
}

// bulkStream 一次性把整段缓冲交给 ReadFull：与逐字节交货的 fakeStream 相对，
// 它让缓冲区里能同时留下一整个帧，从而测到 Reader.Buffered。
type bulkStream struct {
	data []byte
	pos  int
}

func (b *bulkStream) ReadFull(n int) ([]byte, error) {
	if b.pos >= len(b.data) {
		return nil, io.EOF
	}
	out := append([]byte(nil), b.data[b.pos:]...)
	b.pos = len(b.data)
	return out, nil
}

func (b *bulkStream) Write(p []byte) error { return nil }
func (b *bulkStream) Close() error         { return nil }

// ---------------------------------------------------------------------------
// 一直没被调用过的纯函数
// ---------------------------------------------------------------------------

func TestKeysListsCanonicalAreas(t *testing.T) {
	got := Keys()
	if len(got) != len(Areas()) {
		t.Fatalf("Keys() len = %d, want %d", len(got), len(Areas()))
	}
	want := map[string]bool{"dt": false, "x": false, "ix": false, "id": false, "sv": false, "ev": false}
	for _, k := range got {
		if _, ok := want[k]; ok {
			want[k] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("Keys() missing %q", k)
		}
	}
}

func TestErrorClassStrings(t *testing.T) {
	cases := []struct {
		c    ErrorClass
		want string
	}{
		{ClassLink, "link"},
		{ClassProcedure, "procedure"},
		{ClassProcessing, "processing"},
		{ClassApplication, "application"},
		{ClassUnknown, "unknown"},
	}
	for _, c := range cases {
		if got := c.c.String(); got != c.want {
			t.Errorf("ErrorClass(%d).String() = %q, want %q", int(c.c), got, c.want)
		}
	}
}

func TestWordsCountsQuartets(t *testing.T) {
	if got := Words(""); got != 0 {
		t.Errorf("Words(\"\") = %d, want 0", got)
	}
	if got := Words("6300"); got != 1 {
		t.Errorf("Words(\"6300\") = %d, want 1", got)
	}
	if got := Words("63004433"); got != 2 {
		t.Errorf("Words(\"63004433\") = %d, want 2", got)
	}
}

// ---------------------------------------------------------------------------
// Reader.Buffered：缓冲区里尚未消费的字节数
// ---------------------------------------------------------------------------

func TestReaderBufferedHoldsLeftover(t *testing.T) {
	f1 := frame("%01$RD0063")
	f2 := frame("%01$WD")
	r := NewReader(&bulkStream{data: append(append([]byte(nil), f1...), f2...)})
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if r.Buffered() != len(f2) {
		t.Fatalf("Buffered() = %d, want %d (second frame held)", r.Buffered(), len(f2))
	}
	got, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, f2) {
		t.Fatalf("second frame = %q, want %q", got, f2)
	}
	if r.Buffered() != 0 {
		t.Fatalf("Buffered() after draining = %d, want 0", r.Buffered())
	}
}

// ---------------------------------------------------------------------------
// 各 Build* 的非法站号：站号校验在每条命令的最前面，必须一致地拦住
// ---------------------------------------------------------------------------

func TestBuildersRejectBadStation(t *testing.T) {
	bad := Station(0)
	x := mustArea(t, "x")
	checks := []struct {
		name string
		fn   func() ([]byte, error)
	}{
		{"BuildReadWords", func() ([]byte, error) { return BuildReadWords(bad, mustArea(t, "dt"), 0, 1) }},
		{"BuildWriteWords", func() ([]byte, error) { return BuildWriteWords(bad, mustArea(t, "dt"), 0, []byte{0, 1}) }},
		{"BuildReadContactWords", func() ([]byte, error) { return BuildReadContactWords(bad, x, 0, 1) }},
		{"BuildWriteContactWords", func() ([]byte, error) { return BuildWriteContactWords(bad, x, 0, []byte{0, 1}) }},
		{"BuildReadContact", func() ([]byte, error) { return BuildReadContact(bad, x, 0, 0) }},
		{"BuildReadContacts", func() ([]byte, error) { return BuildReadContacts(bad, []Contact{{Area: x}}) }},
		{"BuildWriteContact", func() ([]byte, error) { return BuildWriteContact(bad, x, 0, 0, true) }},
		{"BuildWriteContacts", func() ([]byte, error) { return BuildWriteContacts(bad, []Contact{{Area: x, HasValue: true}}) }},
		{"BuildReadTimerValues", func() ([]byte, error) { return BuildReadTimerValues(bad, mustArea(t, "sv"), 0, 1) }},
		{"BuildWriteTimerValues", func() ([]byte, error) { return BuildWriteTimerValues(bad, mustArea(t, "sv"), 0, []byte{0, 1}) }},
		{"BuildResponse", func() ([]byte, error) { return BuildResponse(bad, CmdReadData, "0063") }},
		{"BuildErrorResponse", func() ([]byte, error) { return BuildErrorResponse(bad, 0x41) }},
	}
	for _, c := range checks {
		if _, err := c.fn(); err == nil {
			t.Errorf("%s: bad station should be rejected", c.name)
		}
	}
}

// ---------------------------------------------------------------------------
// BuildReadContactWords：RCC 的地址是 4 位，越界与非该区都要拦
// ---------------------------------------------------------------------------

func TestBuildReadContactWordsRejects(t *testing.T) {
	x := mustArea(t, "x")
	for _, c := range []struct {
		name string
		area Area
		s, e int
	}{
		{"word area", mustArea(t, "dt"), 0, 1},
		{"start negative", x, -1, 1},
		{"start too large", x, 10000, 10001},
		{"end before start", x, 2, 1},
		{"end too large", x, 0, 10000},
		{"over word limit", x, 0, MaxWords}, // MaxWords+1 个字
	} {
		if _, err := BuildReadContactWords(1, c.area, c.s, c.e); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestBuildWriteContactWordsRejects(t *testing.T) {
	x := mustArea(t, "x")
	for _, c := range []struct {
		name string
		area Area
		s    int
		data []byte
	}{
		{"word area", mustArea(t, "dt"), 0, []byte{0, 1}},
		{"start negative", x, -1, []byte{0, 1}},
		{"start too large", x, 10000, []byte{0, 1}},
		{"odd data", x, 0, []byte{1}},
		{"empty data", x, 0, nil},
		{"over word limit", x, 0, make([]byte, (MaxWords+1)*2)},
		{"write past space", x, 9999, []byte{0, 1, 0, 2}}, // 9999 + 2 字 → 10000 越界
	} {
		if _, err := BuildWriteContactWords(1, c.area, c.s, c.data); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestBuildReadContactRejects(t *testing.T) {
	x := mustArea(t, "x")
	for _, c := range []struct {
		name string
		area Area
		w, b int
	}{
		{"word area", mustArea(t, "dt"), 0, 0},
		{"bit too large", x, 0, 16},
		{"bit negative", x, 0, -1},
		{"word too large", x, 1000, 0},
		{"negative word", x, -1, 0},
	} {
		if _, err := BuildReadContact(1, c.area, c.w, c.b); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestBuildReadContactsRejects(t *testing.T) {
	if _, err := BuildReadContacts(1, []Contact{{Area: mustArea(t, "dt")}}); err == nil {
		t.Error("non-contact area in RCP should be rejected")
	}
	if _, err := BuildReadContacts(1, []Contact{{Area: mustArea(t, "x"), Word: 1000, Bit: 0}}); err == nil {
		t.Error("out-of-range contact in RCP should be rejected")
	}
}

func TestBuildWriteContactsRejects(t *testing.T) {
	if _, err := BuildWriteContacts(1, []Contact{{Area: mustArea(t, "dt"), HasValue: true}}); err == nil {
		t.Error("non-contact area in WCP should be rejected")
	}
	if _, err := BuildWriteContacts(1, []Contact{{Area: mustArea(t, "x"), Word: 1000, Bit: 0, HasValue: true}}); err == nil {
		t.Error("out-of-range contact in WCP should be rejected")
	}
}

func TestBuildWriteContactRejects(t *testing.T) {
	if _, err := BuildWriteContact(1, mustArea(t, "dt"), 0, 0, true); err == nil {
		t.Error("writing a contact on a word area should be rejected")
	}
	if _, err := BuildWriteContact(1, mustArea(t, "x"), 0, -1, true); err == nil {
		t.Error("negative bit should be rejected")
	}
	if _, err := BuildWriteContact(1, mustArea(t, "x"), -1, 0, true); err == nil {
		t.Error("negative word should be rejected")
	}
}

// ---------------------------------------------------------------------------
// 定时器/计数器 SV/EV：timerCommand 的四条合法映射与非法区
// ---------------------------------------------------------------------------

func TestBuildReadTimerValuesRejects(t *testing.T) {
	sv := mustArea(t, "sv")
	for _, c := range []struct {
		name string
		area Area
		s, e int
	}{
		{"non-timer area", mustArea(t, "dt"), 0, 1},
		{"start negative", sv, -1, 1},
		{"start too large", sv, 10000, 10001},
		{"end before start", sv, 2, 1},
		{"end too large", sv, 0, 10000},
		{"over word limit", sv, 0, MaxWords},
	} {
		if _, err := BuildReadTimerValues(1, c.area, c.s, c.e); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestBuildWriteTimerValuesRejects(t *testing.T) {
	sv := mustArea(t, "sv")
	for _, c := range []struct {
		name string
		area Area
		s    int
		data []byte
	}{
		{"non-timer area", mustArea(t, "dt"), 0, []byte{0, 1}},
		{"start negative", sv, -1, []byte{0, 1}},
		{"start too large", sv, 10000, []byte{0, 1}},
		{"odd data", sv, 0, []byte{1}},
		{"empty data", sv, 0, nil},
		{"over word limit", sv, 0, make([]byte, (MaxWords+1)*2)},
		{"write past space", sv, 9999, []byte{0, 1, 0, 2}},
	} {
		if _, err := BuildWriteTimerValues(1, c.area, c.s, c.data); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestTimerCommandMapsFourForms(t *testing.T) {
	for _, c := range []struct {
		area  Area
		write bool
		want  string
	}{
		{mustArea(t, "sv"), false, CmdReadSetValue},
		{mustArea(t, "sv"), true, CmdWriteSetValue},
		{mustArea(t, "ev"), false, CmdReadElapsed},
		{mustArea(t, "ev"), true, CmdWriteElapsed},
	} {
		got, err := timerCommand(c.area, c.write)
		if err != nil {
			t.Fatalf("timerCommand(%s,%v): %v", c.area.Key, c.write, err)
		}
		if got != c.want {
			t.Errorf("timerCommand(%s,%v) = %q, want %q", c.area.Key, c.write, got, c.want)
		}
	}
	if _, err := timerCommand(mustArea(t, "dt"), false); err == nil {
		t.Error("word area is not a timer command")
	}
	if _, err := timerCommand(mustArea(t, "x"), true); err == nil {
		t.Error("contact area is not a timer command")
	}
}

// ---------------------------------------------------------------------------
// 接点编号：负字地址、解析侧的进制与长度
// ---------------------------------------------------------------------------

func TestContactNumberNegativeWord(t *testing.T) {
	if _, err := ContactNumber(mustArea(t, "x"), -1, 0); err == nil {
		t.Error("negative word should be rejected")
	}
}

func TestParseContactNumberRejects(t *testing.T) {
	x := mustArea(t, "x")
	for _, s := range []string{"000", "00000", "0G1F", "001G", "001Z"} {
		if _, _, err := ParseContactNumber(x, s); err == nil {
			t.Errorf("ParseContactNumber(%q) should fail", s)
		}
	}
	// T/C 是全十进制：非十进制字符与负号都要拒。
	tc := mustArea(t, "t")
	if _, _, err := ParseContactNumber(tc, "10A0"); err == nil {
		t.Error("non-decimal T address should be rejected")
	}
	if _, _, err := ParseContactNumber(tc, "-001"); err == nil {
		t.Error("negative T address should be rejected")
	}
}

// ---------------------------------------------------------------------------
// 应答：正常应答无错、ChecksumError 的两种文本形态
// ---------------------------------------------------------------------------

func TestResponseErrNilForOK(t *testing.T) {
	r, err := ParseResponse(resp(t, "RD0063"))
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() {
		t.Fatal("expected OK")
	}
	if r.Err() != nil {
		t.Fatalf("Err() on OK response = %v, want nil", r.Err())
	}
}

// 不带 Note 的 ChecksumError（帧里 BCC 是两位十六进制、但值算错）走的是
// 「frame carries XXH, computed YYH」那条文本；带 Note 的（"**"）走另一条。
func TestChecksumErrorMessageWithoutNote(t *testing.T) {
	frame := resp(t, "RD0063")
	frame[len(frame)-3] = '0'
	frame[len(frame)-2] = '0'
	_, err := ParseResponse(frame)
	var ce *ChecksumError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ChecksumError", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "computed") {
		t.Fatalf("ChecksumError.Error() should report the computed BCC: %q", msg)
	}
	if strings.Contains(msg, "block check, which") {
		t.Fatalf("a plain mismatch should not use the wildcard note: %q", msg)
	}
}

// 异常应答里的错误码必须本身是两位十六进制；写成 "GG" 要明确拒绝。
func TestParseResponseBadErrorCode(t *testing.T) {
	body := []byte("%01!GG")
	b := BCC(body)
	frame := append([]byte(nil), body...)
	frame = append(frame, hexDigits[b>>4], hexDigits[b&0x0f], Terminator)
	_, err := ParseResponse(frame)
	if err == nil {
		t.Fatal("non-hex error code should be rejected")
	}
	if !strings.Contains(err.Error(), "error code") {
		t.Fatalf("error should name the bad error code: %v", err)
	}
}

func TestDecodeWordsBadLowByte(t *testing.T) {
	if _, err := DecodeWords("G300"); err == nil {
		t.Error("bad low byte should be rejected")
	}
}

func TestParseHexByteLength(t *testing.T) {
	for _, s := range []string{"", "6", "ABC"} {
		if _, err := parseHexByte(s); err == nil {
			t.Errorf("parseHexByte(%q) should fail on length", s)
		}
	}
	if v, err := parseHexByte("1d"); err != nil || v != 0x1D {
		t.Errorf("parseHexByte(\"1d\") = %v, %v, want 0x1D", v, err)
	}
}

func TestEchoCodeShort(t *testing.T) {
	if got := EchoCode("R"); got != "R" {
		t.Errorf("EchoCode(\"R\") = %q, want \"R\"", got)
	}
	if got := EchoCode(""); got != "" {
		t.Errorf("EchoCode(\"\") = %q, want \"\"", got)
	}
}

// ---------------------------------------------------------------------------
// ParseRequest：外层结构与每条命令的正文分支
// ---------------------------------------------------------------------------

func TestParseRequestStructuralRejects(t *testing.T) {
	cases := map[string][]byte{
		"too short":      []byte("%01\r"),
		"no CR":          []byte("%01#RDD0110501107"),
		"bad header":     append([]byte("X01#RDD0110501107"), Terminator),
		"body too short": []byte("%01#R\r"),
		"bad station":    []byte("%0X#RDD0110501107**\r"),
	}
	for name, frame := range cases {
		if _, err := ParseRequest(frame); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestParseRequestBadBCC(t *testing.T) {
	// 真实的 BCC 位但值算错。
	if _, err := ParseRequest([]byte("%01#RDD011050110700\r")); err == nil {
		t.Error("wrong BCC value should be rejected")
	}
	// BCC 位不是十六进制。
	if _, err := ParseRequest([]byte("%01#RDD0110501107ZZ\r")); err == nil {
		t.Error("non-hex BCC field should be rejected")
	}
}

func TestParseRequestRDBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("RDZ010000002")); err == nil {
		t.Error("unknown data code should be rejected")
	}
	if _, err := ParseRequest(wreq("RDIX100000000")); err == nil {
		t.Error("non-zero index register address should be rejected")
	}
	if _, err := ParseRequest(wreq("RDIX1")); err == nil {
		t.Error("short index register address should be rejected")
	}
	if _, err := ParseRequest(wreq("RDD0110501107XX")); err == nil {
		t.Error("trailing characters after RD range should be rejected")
	}
}

func TestParseRequestWDBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("WDZ0100000026300")); err == nil {
		t.Error("unknown data code should be rejected")
	}
	if _, err := ParseRequest(wreq("WDIX1000000006300")); err == nil {
		t.Error("non-zero index register address should be rejected")
	}
	if _, err := ParseRequest(wreq("WDD0110A000026300")); err == nil {
		t.Error("hex address should be rejected")
	}
}

func TestParseRequestRCCWCCBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("RCC")); err == nil {
		t.Error("RCC without a contact code should be rejected")
	}
	if _, err := ParseRequest(wreq("RCCZ0000")); err == nil {
		t.Error("unknown contact code should be rejected")
	}
	if _, err := ParseRequest(wreq("RCCX000A")); err == nil {
		t.Error("non-decimal word should be rejected")
	}
	if _, err := ParseRequest(wreq("RCCX00000002XX")); err == nil {
		t.Error("trailing characters after RCC range should be rejected")
	}
	if _, err := ParseRequest(wreq("WCCX0000000263006300")); err == nil {
		t.Error("WCC data length mismatch should be rejected")
	}
}

func TestParseRequestSingleContactBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("RCSX")); err == nil {
		t.Error("short contact spec should be rejected")
	}
	if _, err := ParseRequest(wreq("RCSZ0000")); err == nil {
		t.Error("unknown contact code should be rejected")
	}
	if _, err := ParseRequest(wreq("RCSX0G10")); err == nil {
		t.Error("out-of-range contact number should be rejected")
	}
	if _, err := ParseRequest(wreq("RCSX00001X")); err == nil {
		t.Error("trailing characters after RCS contact should be rejected")
	}
	if _, err := ParseRequest(wreq("WCSX0000")); err == nil {
		t.Error("WCS without a data digit should be rejected")
	}
	if _, err := ParseRequest(wreq("WCSX00002")); err == nil {
		t.Error("WCS data digit must be 0 or 1")
	}
	if _, err := ParseRequest(wreq("WCSX00001X")); err == nil {
		t.Error("trailing characters after WCS data should be rejected")
	}
}

func TestParseRequestMultiContactBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("RCP")); err == nil {
		t.Error("RCP without a point count should be rejected")
	}
	if _, err := ParseRequest(wreq("RCP0X0000")); err == nil {
		t.Error("point count 0 should be rejected")
	}
	if _, err := ParseRequest(wreq("RCP9X0000")); err == nil {
		t.Error("point count 9 (> 8) should be rejected")
	}
	if _, err := ParseRequest(wreq("RCPXX0000")); err == nil {
		t.Error("non-digit point count should be rejected")
	}
	if _, err := ParseRequest(wreq("RCP1Z")); err == nil {
		t.Error("unknown contact code in list should be rejected")
	}
	if _, err := ParseRequest(wreq("RCP1X0000XX")); err == nil {
		t.Error("trailing characters after RCP list should be rejected")
	}
	if _, err := ParseRequest(wreq("WCP1X0000")); err == nil {
		t.Error("WCP point without a data digit should be rejected")
	}
	if _, err := ParseRequest(wreq("WCP1X00002")); err == nil {
		t.Error("WCP data digit must be 0 or 1")
	}
}

func TestParseRequestTimerValueBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("RS000A0002")); err == nil {
		t.Error("non-decimal timer address should be rejected")
	}
	if _, err := ParseRequest(wreq("RS00000002XX")); err == nil {
		t.Error("trailing characters after RS range should be rejected")
	}
	if _, err := ParseRequest(wreq("WS0000000263006300")); err == nil {
		t.Error("WS data length mismatch should be rejected")
	}
	if _, err := ParseRequest(wreq("RK000A0002")); err == nil {
		t.Error("non-decimal EV address should be rejected")
	}
}

func TestParseRequestCommandFallback(t *testing.T) {
	if _, err := ParseRequest(wreq("Z")); err == nil {
		t.Fatal("a body shorter than a command code should be rejected")
	}
	if _, err := ParseRequest(wreq("ZZ0000")); err == nil {
		t.Error("an unknown two-letter command should be rejected")
	}
}

// ---------------------------------------------------------------------------
// 补齐「起始字段合法、结束字段出错」这类只在第二个 parseDec 上跌倒的分支
// ---------------------------------------------------------------------------

// BuildWriteWords 用在接点区上：KindContact 落不到任何一个字区 case。
func TestBuildWriteWordsOnContactArea(t *testing.T) {
	if _, err := BuildWriteWords(1, mustArea(t, "x"), 0, []byte{0, 1}); err == nil {
		t.Error("writing words on a contact area should be rejected")
	}
}

// 应答符号既不是 $ 也不是 !：结构、站号、BCC 都合法，只有第三个符号字节未知。
func TestParseResponseUnexpectedSymbol(t *testing.T) {
	body := []byte("%01X0063")
	b := BCC(body)
	frame := append([]byte(nil), body...)
	frame = append(frame, hexDigits[b>>4], hexDigits[b&0x0f], Terminator)
	_, err := ParseResponse(frame)
	if err == nil {
		t.Fatal("unknown response symbol should be rejected")
	}
	if !strings.Contains(err.Error(), "symbol") {
		t.Fatalf("error should name the bad symbol: %v", err)
	}
}

// RD：起始地址合法，结束地址字段被截断。
func TestParseRequestRDEndAddress(t *testing.T) {
	if _, err := ParseRequest(wreq("RDD011050")); err == nil {
		t.Error("RD end address that runs off the frame should be rejected")
	}
}

// WD：起始地址合法，结束地址字段混入了十六进制字符。
func TestParseRequestWDEndAddress(t *testing.T) {
	if _, err := ParseRequest(wreq("WDD01105A00026300")); err == nil {
		t.Error("WD end address with a hex digit should be rejected")
	}
}

// WD 索引寄存器写：合法 IX/ID 写走通索引分支（起始 0、结束由字数决定），
// 而截断的数据字段被 DecodeWords 挡住。
func TestParseRequestWDIndexWrite(t *testing.T) {
	r := req(t, "%01#WDIX0000000006300")
	if r.Area.Key != "ix" || r.Start != 0 || r.End != 0 {
		t.Fatalf("IX write range = %d..%d, want 0..0", r.Start, r.End)
	}
	if !bytes.Equal(r.Data, []byte{0x00, 0x63}) {
		t.Fatalf("IX write data = % X", r.Data)
	}
	r = req(t, "%01#WDID00000000002000100")
	if r.End != 1 || len(r.Data) != 4 {
		t.Fatalf("ID write: End=%d data=% X, want End=1 with 4 bytes", r.End, r.Data)
	}
	if _, err := ParseRequest(wreq("WDIX000000000630")); err == nil {
		t.Error("truncated index write data should be rejected")
	}
}

// RCC：起始字合法，结束字字段混入十六进制字符。
func TestParseRequestRCCEndWord(t *testing.T) {
	if _, err := ParseRequest(wreq("RCCX0000AB00")); err == nil {
		t.Error("RCC end word with a hex digit should be rejected")
	}
}

// WCC：数据字段被截断（DecodeWords 出错）、字数与结束地址不自洽，
// 以及一条完全合法的 WCC（走通 req.Data 赋值）。
func TestParseRequestWCCDataBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("WCCX00000000630")); err == nil {
		t.Error("WCC with truncated data should be rejected")
	}
	if _, err := ParseRequest(wreq("WCCX0000000263006300")); err == nil {
		t.Error("WCC data length mismatch should be rejected")
	}
	// 合法 WCC：起始 0000、结束 0000、一个字的负载。
	r := req(t, "%01#WCCX000000006300")
	if r.Area.Key != "x" || r.Start != 0 || r.End != 0 {
		t.Fatalf("WCC range = %d..%d, want 0..0", r.Start, r.End)
	}
	if !bytes.Equal(r.Data, []byte{0x00, 0x63}) || r.Words() != 1 {
		t.Fatalf("WCC data = % X, words = %d, want one word 0063", r.Data, r.Words())
	}
}

// WD 字数与结束地址必须自洽：这里起始 0000、结束 0000（声明 1 字），
// 却带了两字数据——错误必须落在「declares N words」这条上，而不是被
// DecodeWords 先拦下。
func TestParseRequestWDLengthMismatch(t *testing.T) {
	frame := AppendBCC([]byte("%01#WDD000000000063006300"))
	_, err := ParseRequest(frame)
	if err == nil {
		t.Fatal("WD declaring 1 word but carrying 2 should be rejected")
	}
	if !strings.Contains(err.Error(), "declares") {
		t.Fatalf("error should be the word-count mismatch, got: %v", err)
	}
}

// RS/RK：起始地址合法，结束地址字段被截断。
func TestParseRequestTimerEndAddress(t *testing.T) {
	if _, err := ParseRequest(wreq("RS00000A")); err == nil {
		t.Error("RS end address that runs off the frame should be rejected")
	}
}

// WS：数据字段被截断（DecodeWords 出错）。
func TestParseRequestWriteTimerDataBranches(t *testing.T) {
	if _, err := ParseRequest(wreq("WS00000002630")); err == nil {
		t.Error("WS with truncated data should be rejected")
	}
}

// parseDec：字段比要求的位数短。
func TestParseDecShortField(t *testing.T) {
	if _, err := ParseRequest(wreq("RDD0110")); err == nil {
		t.Error("RD start address that is too short should be rejected")
	}
}

// ---------------------------------------------------------------------------
// Reader：缓冲区里同时留着「噪声 + 帧头」时，把头之前的噪声计入 Dropped
// ---------------------------------------------------------------------------

func TestReaderTrimsLeadingNoiseInBuffer(t *testing.T) {
	// bulkStream 一次性交货，缓冲区里留下「噪声 + 帧头」，Reader 必须
	// 从 '%' 处切帧并把前面的字节当作噪声丢弃。
	want := frame("%01$RD0063")
	r := NewReader(&bulkStream{data: append([]byte("xxAB"), want...)})
	got, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = %q, want %q", got, want)
	}
	if r.Dropped() != 4 {
		t.Fatalf("Dropped() = %d, want 4", r.Dropped())
	}
}
