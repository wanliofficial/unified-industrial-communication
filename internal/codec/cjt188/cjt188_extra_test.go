package cjt188

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// 本文件补「从站/边界/辅助」覆盖：Parse 的各类坏帧、FrameLen、WriteRequest、
// ParseReply/ParseAddrReply/ParseErrorReply 的拒绝分支、DI 家族与类型名、
// 字段 schema 辅助、值 / 时间 / 状态的编解码边界，以及分帧 Reader 与 WriteFrame。
// 金帧仍只来自厂商/标准或独立手算，不用被测代码自证。

// ---------------------------------------------------------------------------
// 内存 transport.Stream
// ---------------------------------------------------------------------------

type fakeStream struct {
	buf     []byte
	pos     int
	chunk   int
	written []byte
}

func (f *fakeStream) Write(p []byte) error {
	f.written = append(f.written, p...)
	return nil
}

func (f *fakeStream) ReadFull(n int) ([]byte, error) {
	if f.pos >= len(f.buf) {
		return nil, io.EOF
	}
	want := n
	if f.chunk > 0 && want > f.chunk {
		want = f.chunk
	}
	end := f.pos + want
	if end > len(f.buf) {
		end = len(f.buf)
	}
	out := append([]byte(nil), f.buf[f.pos:end]...)
	f.pos = end
	return out, nil
}

func (f *fakeStream) Close() error { return nil }

// header11 造一个只有固定头、数据域未到的缓冲区（L=3）：用于 FrameLen 与
// 「缓冲区超 maxFrame」的判定。
func header11(l byte) []byte {
	b := make([]byte, FixedLen)
	b[0] = StartByte
	b[1] = 0x10
	b[9] = CtrlRead
	b[10] = l
	return b
}

// ---------------------------------------------------------------------------
// ParseAddr 边界
// ---------------------------------------------------------------------------

func TestParseAddrBoundaries(t *testing.T) {
	// 空地址。
	if _, err := ParseAddr("   "); err == nil {
		t.Fatal("empty address must fail")
	}
	// 低字节段 AA 作为通配保留（逐段接受）。
	a, err := ParseAddr("000000000000AA")
	if err != nil {
		t.Fatalf("wildcard AA pair should parse: %v", err)
	}
	if !a.HasWildcard() || a[0] != 0xAA {
		t.Fatalf("addr = %X, want A0=AA", a[:])
	}
	// 空格与连字符应被忽略。
	a1, err := ParseAddr("0000-0805 000001")
	if err != nil {
		t.Fatalf("dashes/spaces: %v", err)
	}
	if a1.String() != "00000805000001" {
		t.Fatalf("addr = %s", a1.String())
	}
}

// ---------------------------------------------------------------------------
// Build / Parse / FrameLen
// ---------------------------------------------------------------------------

func TestBuildRejectsOversizeData(t *testing.T) {
	if _, err := Build(0x10, mustAddr(t, "00000805000001"), CtrlRead, make([]byte, MaxData+1)); err == nil {
		t.Fatal("data over MaxData must fail")
	}
}

func TestParseNoiseAndBadFrames(t *testing.T) {
	// 完全没有起始符：丢弃到只剩最后 1 字节，报 incomplete。
	_, consumed, err := Parse([]byte{0x11, 0x22, 0x33})
	if !errors.Is(err, ErrIncomplete) || consumed != 2 {
		t.Fatalf("noise: consumed=%d err=%v", consumed, err)
	}
	// 有起始符但固定头未收齐。
	_, consumed, err = Parse([]byte{StartByte, 0x10, 0x00})
	if !errors.Is(err, ErrIncomplete) || consumed != 0 {
		t.Fatalf("short header: consumed=%d err=%v", consumed, err)
	}
	// L 超过上限：说明这个 0x68 是数据里的偶发字节，跳过它。
	bad := header11(MaxData + 1)
	_, consumed, err = Parse(bad)
	if !errors.Is(err, ErrBadFrame) || consumed != 1 {
		t.Fatalf("oversize L: consumed=%d err=%v", consumed, err)
	}
	// 正文未收齐。
	full, err := ReadRequest(0x10, mustAddr(t, "00000805000001"), DIReadData, 0x00)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Parse(full[:len(full)-4]); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("truncated body: %v", err)
	}
	// 收齐了但结束符不对。
	badEnd := append([]byte(nil), full...)
	badEnd[len(badEnd)-1] = 0x17
	if _, _, err := Parse(badEnd); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("bad end byte: %v", err)
	}
}

func TestFrameLen(t *testing.T) {
	// 无起始符。
	if n, ok := FrameLen([]byte{0x11, 0x22}); ok || n != 0 {
		t.Fatalf("no start = %d,%v", n, ok)
	}
	// 头未收齐。
	if _, ok := FrameLen([]byte{StartByte, 0x10}); ok {
		t.Fatal("short header should be incomplete")
	}
	// L 超上限。
	if _, ok := FrameLen(header11(MaxData + 1)); ok {
		t.Fatal("oversize L should be rejected")
	}
	// 正常帧：长度 = 前导 + 整帧。
	full, _ := ReadRequest(0x10, mustAddr(t, "00000805000001"), DIReadData, 0x00)
	if n, ok := FrameLen(full); !ok || n != len(full) {
		t.Fatalf("FrameLen(full) = %d,%v; want %d,true", n, ok, len(full))
	}
}

// ---------------------------------------------------------------------------
// WriteRequest
// ---------------------------------------------------------------------------

func TestWriteRequest(t *testing.T) {
	addr := mustAddr(t, "00000805000001")
	fr, err := WriteRequest(0x10, addr, DIReadData, 0x07, []byte{0x12, 0x34})
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := Parse(fr)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Ctrl != CtrlWrite {
		t.Fatalf("ctrl = %02X", parsed.Ctrl)
	}
	// 数据域 = DI(2) + SER + payload。
	if !bytes.Equal(parsed.Data, []byte{0x90, 0x1F, 0x07, 0x12, 0x34}) {
		t.Fatalf("data = %X", parsed.Data)
	}
	// 超过写数据上限：3 + payload 超 MaxWriteData。
	payload := make([]byte, MaxWriteData-2) // 3 + 48 = 51 > 50
	if _, err := WriteRequest(0x10, addr, DIReadData, 0x00, payload); err == nil {
		t.Fatal("oversize write data must fail")
	}
}

// ---------------------------------------------------------------------------
// 应答解析：拒绝分支
// ---------------------------------------------------------------------------

func TestParseReplyRejects(t *testing.T) {
	addr := mustAddr(t, "00000805000001")
	// 非应答帧（方向位 0）。
	if _, err := ParseReply(Frame{Ctrl: CtrlRead, Addr: addr}); err == nil {
		t.Fatal("request frame is not a reply")
	}
	// 应答数据域不足 DI+SER。
	if _, err := ParseReply(Frame{Ctrl: CtrlRead | BitReply, Addr: addr, Data: []byte{0x90}}); err == nil {
		t.Fatal("short reply data must fail")
	}
}

func TestExceptionError(t *testing.T) {
	ex := &Exception{Ctrl: CtrlWrite | BitReply | BitError, SER: 2, ST: 0x0804}
	msg := ex.Error()
	for _, want := range []string{"C4", "SER 2", "0x0804"} {
		if !bytes.Contains([]byte(msg), []byte(want)) {
			t.Errorf("Error() = %q, missing %q", msg, want)
		}
	}
}

func TestParseErrorReplyVariants(t *testing.T) {
	addr := mustAddr(t, "00000805000001")
	// 非异常帧。
	if _, err := ParseErrorReply(Frame{Ctrl: CtrlRead | BitReply, Addr: addr}); err == nil {
		t.Fatal("non-error frame must fail")
	}
	// L=01 的厂商变体：只有 SER，ST 记为 0。
	er, err := ParseErrorReply(Frame{Ctrl: CtrlRead | BitReply | BitError, Addr: addr, Data: []byte{0x05}})
	if err != nil || er.SER != 0x05 || er.ST != 0 {
		t.Fatalf("L=01 variant = %+v, %v", er, err)
	}
	// 其它长度无法解释。
	if _, err := ParseErrorReply(Frame{Ctrl: CtrlRead | BitReply | BitError, Addr: addr, Data: []byte{0x01, 0x02}}); err == nil {
		t.Fatal("2-byte error data must fail")
	}
}

func TestExceptionOfNonError(t *testing.T) {
	if err := ExceptionOf(Frame{Ctrl: CtrlRead | BitReply}); err != nil {
		t.Fatalf("non-error frame should map to nil, got %v", err)
	}
}

func TestParseReadReplyMismatches(t *testing.T) {
	addr := mustAddr(t, "00000805000001")
	// 底层 ParseReply 失败（非应答帧）。
	if _, err := ParseReadReply(Frame{Ctrl: CtrlRead, Addr: addr}, DIReadData, 0x00); err == nil {
		t.Fatal("non-reply frame must fail")
	}
	// 应答 DI 与请求不符。
	wrongDI := Frame{Ctrl: CtrlRead | BitReply, Addr: addr, Data: []byte{0x91, 0x1F, 0x00}}
	if _, err := ParseReadReply(wrongDI, DIReadData, 0x00); err == nil {
		t.Fatal("DI mismatch must fail")
	}
	// 序列号不符。
	wrongSER := Frame{Ctrl: CtrlRead | BitReply, Addr: addr, Data: []byte{0x90, 0x1F, 0x05}}
	if _, err := ParseReadReply(wrongSER, DIReadData, 0x00); err == nil {
		t.Fatal("SER mismatch must fail")
	}
	// 匹配时原样返回。
	ok := Frame{Ctrl: CtrlRead | BitReply, Addr: addr, Data: []byte{0x90, 0x1F, 0x00, 0xAB}}
	reply, err := ParseReadReply(ok, DIReadData, 0x00)
	if err != nil || reply.SER != 0x00 || len(reply.Payload) != 1 || reply.Payload[0] != 0xAB {
		t.Fatalf("matched reply = %+v, %v", reply, err)
	}
}

func TestParseAddrReplyRejects(t *testing.T) {
	addr := mustAddr(t, "00000805000001")
	// 异常应答 → 返回 *Exception。
	exErr := ExceptionOf(Frame{Ctrl: CtrlRead | BitReply | BitError, Data: []byte{0x02, 0, 0}})
	var ex *Exception
	if !errors.As(exErr, &ex) {
		t.Fatalf("want *Exception, got %v", exErr)
	}
	if _, _, err := ParseAddrReply(Frame{Ctrl: CtrlRead | BitReply | BitError, Addr: addr, Data: []byte{0x02, 0, 0}}); err == nil {
		t.Fatal("error reply must fail")
	}
	// 非应答帧。
	if _, _, err := ParseAddrReply(Frame{Ctrl: CtrlRead, Addr: addr}); err == nil {
		t.Fatal("request frame must fail")
	}
	// 应答数据域过短（ParseReply 报错）。
	if _, _, err := ParseAddrReply(Frame{Ctrl: CtrlRead | BitReply, Addr: addr, Data: []byte{0x81}}); err == nil {
		t.Fatal("short reply data must fail")
	}
	// 仍回广播地址：对方没填表号。
	if _, _, err := ParseAddrReply(Frame{Ctrl: CtrlRead | BitReply, Addr: BroadcastAddr, Data: []byte{0x81, 0x0A, 0x00}}); err == nil {
		t.Fatal("broadcast address reply must fail")
	}
}

// ---------------------------------------------------------------------------
// DI 家族 / 类型名 / 单位
// ---------------------------------------------------------------------------

func TestDIFromBytesShort(t *testing.T) {
	if _, err := DIFromBytes([]byte{0x90}); err == nil {
		t.Fatal("one byte cannot form a DI")
	}
}

func TestFamilyStringAndOf(t *testing.T) {
	cases := []struct {
		f    Family
		name string
	}{
		{FamilyWater, "水表"},
		{FamilyHeat, "热量表"},
		{FamilyGas, "燃气表"},
		{FamilyOther, "其他仪表"},
	}
	for _, c := range cases {
		if got := c.f.String(); got != c.name {
			t.Errorf("Family(%d).String() = %q, want %q", c.f, got, c.name)
		}
	}
	if got := FamilyOf(0x1A); got != FamilyWater {
		t.Errorf("FamilyOf(0x1A) = %v", got)
	}
	if got := FamilyOf(0x25); got != FamilyHeat {
		t.Errorf("FamilyOf(0x25) = %v", got)
	}
	if got := FamilyOf(0x3A); got != FamilyGas {
		t.Errorf("FamilyOf(0x3A) = %v", got)
	}
	if got := FamilyOf(0x4A); got != FamilyOther {
		t.Errorf("FamilyOf(0x4A) = %v", got)
	}
}

func TestTypeName(t *testing.T) {
	cases := map[byte]string{
		0x10: "冷水水表",
		0x11: "生活热水水表",
		0x12: "直饮水水表",
		0x13: "中水水表",
		0x20: "热量表（计热量）",
		0x21: "热量表（计冷量）",
		0x30: "燃气表",
		0x40: "电度表/其他仪表",
	}
	for t0, want := range cases {
		if got := TypeName(t0); got != want {
			t.Errorf("TypeName(%02X) = %q, want %q", t0, got, want)
		}
	}
	if got := TypeName(0x55); !bytes.Contains([]byte(got), []byte("未定义仪表类型")) {
		t.Errorf("TypeName(0x55) = %q", got)
	}
}

func TestQtyUnit(t *testing.T) {
	cases := map[Qty]string{
		QtyNone:   "",
		QtyVolume: "m³",
		QtyFlow:   "m³/h",
		QtyEnergy: "GJ",
		QtyPower:  "kW",
	}
	for q, want := range cases {
		if got := q.Unit(); got != want {
			t.Errorf("Qty(%d).Unit() = %q, want %q", q, got, want)
		}
	}
}

func TestFieldString(t *testing.T) {
	f := Field{Name: "当前累积流量", Offset: 5}
	if got := f.String(); got != "当前累积流量@5" {
		t.Fatalf("Field.String() = %q", got)
	}
}

func TestTotalWidthAndFieldList(t *testing.T) {
	// 未收录 DI。
	if _, err := TotalWidth(0x10, DI{Hi: 0x91, Lo: 0x1F}); err == nil {
		t.Fatal("unknown DI width must fail")
	}
	if got := FieldList(0x10, DI{Hi: 0x91, Lo: 0x1F}); got != "" {
		t.Fatalf("FieldList(unknown) = %q, want empty", got)
	}
	// 水表：全部字段都带单位/时间/状态字。
	water := FieldList(0x10, DIReadData)
	for _, want := range []string{"0=当前累积流量(m³)", "10=实时时间(时间)", "17=状态(状态字)"} {
		if !bytes.Contains([]byte(water), []byte(want)) {
			t.Errorf("water FieldList = %q, missing %q", water, want)
		}
	}
	// 热量表：温度字段无规范单位 → 无括号分支。
	heat := FieldList(0x20, DIReadData)
	if !bytes.Contains([]byte(heat), []byte("25=供水温度")) || bytes.Contains([]byte(heat), []byte("25=供水温度(")) {
		t.Errorf("heat FieldList temperature branch = %q", heat)
	}
}

// ---------------------------------------------------------------------------
// DecodeField / FormatField 边界
// ---------------------------------------------------------------------------

func TestDecodeFieldBranches(t *testing.T) {
	// FieldTime 里 ParseTime 失败。
	tf := Field{Kind: FieldTime, Length: 7, Name: "时间"}
	if _, err := DecodeField(tf, []byte{0xFF, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("bad time bytes must fail")
	}
	// FieldNumber 里 BCD 失败。
	nf := Field{Kind: FieldNumber, Length: 2, Name: "数"}
	if _, err := DecodeField(nf, []byte{0xFF, 0x00}); err == nil {
		t.Fatal("bad BCD must fail")
	}
	// 单位代号不在标准表。
	uf := Field{Kind: FieldNumber, Length: 2, Qty: QtyVolume, Name: "体积"}
	if _, err := DecodeField(uf, []byte{0x01, 0x00, 0x99}); err == nil {
		t.Fatal("unknown unit code must fail")
	}
	// 未实现的字段类型。
	if _, err := DecodeField(Field{Kind: FieldKind(99), Length: 1, Name: "x"}, []byte{0x00}); err == nil {
		t.Fatal("unknown field kind must fail")
	}
}

func TestFormatFieldBranches(t *testing.T) {
	// 时间解析失败 → HexBytes。
	tf := Field{Kind: FieldTime, Length: 7, Name: "时间"}
	rawTime := []byte{0xFF, 0, 0, 0, 0, 0, 0}
	if got := FormatField(tf, rawTime); got != HexBytes(rawTime) {
		t.Fatalf("bad time format = %q, want %q", got, HexBytes(rawTime))
	}
	// 状态字少于 2 字节 → HexBytes。
	sf := Field{Kind: FieldStatus, Length: 2, Name: "状态"}
	if got := FormatField(sf, []byte{0x01}); got != "01" {
		t.Fatalf("short status format = %q", got)
	}
	// 状态字正常（v&3==0 是「阀门开」，不是空）。
	if got := FormatField(sf, []byte{0x00, 0x00}); got != "0x0000（阀门开）" {
		t.Fatalf("status format = %q", got)
	}
	// 数值解码失败 → HexBytes。
	uf := Field{Kind: FieldNumber, Length: 2, Qty: QtyVolume, Name: "体积"}
	rawU := []byte{0x01, 0x00, 0x99}
	if got := FormatField(uf, rawU); got != HexBytes(rawU) {
		t.Fatalf("bad unit format = %q", got)
	}
	// 累积工作时间 → "h"（温度分支已由既有测试覆盖）。
	work, _ := LookupField(0x20, DIReadData, 31)
	workRaw, _ := EncodeBCD(123456, 3)
	if got := FormatField(work, workRaw); got != "123456 h" {
		t.Fatalf("work format = %q", got)
	}
	// 无单位且非温度/工作时间的数值 → 纯数字。
	plain := Field{Kind: FieldNumber, Length: 2, Name: "其它"}
	plainRaw, _ := EncodeBCD(42, 2)
	if got := FormatField(plain, plainRaw); got != "42" {
		t.Fatalf("plain format = %q", got)
	}
}

// ---------------------------------------------------------------------------
// BCD 编解码边界
// ---------------------------------------------------------------------------

func TestDecodeBCDWidth(t *testing.T) {
	if _, err := DecodeBCD(nil); err == nil {
		t.Fatal("empty BCD must fail")
	}
	if _, err := DecodeBCD(make([]byte, 9)); err == nil {
		t.Fatal("9-byte BCD must fail")
	}
}

func TestEncodeBCDBranches(t *testing.T) {
	if _, err := EncodeBCD(1, 0); err == nil {
		t.Fatal("width 0 must fail")
	}
	if _, err := EncodeBCD(1, 9); err == nil {
		t.Fatal("width 9 must fail")
	}
	if _, err := EncodeBCD(100, 1); err == nil {
		t.Fatal("value over 1-byte BCD range must fail")
	}
}

func TestEncodeScaled(t *testing.T) {
	if _, err := EncodeScaled(-1, 4, 2, QtyVolume, 0x2C); err == nil {
		t.Fatal("negative value must fail")
	}
	// 12.34 → 1234 BCD + 单位字节。
	b, err := EncodeScaled(12.34, 4, 2, QtyVolume, 0x2C)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 5 || b[4] != 0x2C {
		t.Fatalf("scaled = %X", b)
	}
	if v, err := DecodeBCD(b[:4]); err != nil || v != 1234 {
		t.Fatalf("scaled bcd = %v, %v", v, err)
	}
	// QtyNone 不追加单位字节。
	nb, err := EncodeScaled(55, 2, 0, QtyNone, 0)
	if err != nil || len(nb) != 2 {
		t.Fatalf("no-unit scaled = %X, %v", nb, err)
	}
	// 超出 BCD 位宽。
	if _, err := EncodeScaled(100, 1, 0, QtyNone, 0); err == nil {
		t.Fatal("overflow must fail")
	}
}

// ---------------------------------------------------------------------------
// 时间
// ---------------------------------------------------------------------------

func TestParseTimeBoundaries(t *testing.T) {
	if _, err := ParseTime([]byte{0, 0, 0}); err == nil {
		t.Fatal("short time must fail")
	}
	// 1999 年超出 2000..2099。
	if _, err := ParseTime([]byte{0x00, 0x00, 0x00, 0x01, 0x01, 0x99, 0x19}); err == nil {
		t.Fatal("year 1999 must fail")
	}
	// 日、分、秒越界。
	base := []byte{0x00, 0x00, 0x00, 0x01, 0x01, 0x00, 0x20}
	day32 := append([]byte(nil), base...)
	day32[3] = 0x32
	if _, err := ParseTime(day32); err == nil {
		t.Fatal("day 32 must fail")
	}
	min60 := append([]byte(nil), base...)
	min60[1] = 0x60
	if _, err := ParseTime(min60); err == nil {
		t.Fatal("minute 60 must fail")
	}
	sec60 := append([]byte(nil), base...)
	sec60[0] = 0x60
	if _, err := ParseTime(sec60); err == nil {
		t.Fatal("second 60 must fail")
	}
}

func TestFromCompactTimeBranches(t *testing.T) {
	// 两位年份：自动补 2000。
	tm, err := FromCompactTime(150511220131)
	if err != nil {
		t.Fatalf("YY compact: %v", err)
	}
	if tm.Format("2006-01-02 15:04:05") != "2015-05-11 22:01:31" {
		t.Fatalf("YY compact = %s", tm.Format("2006-01-02 15:04:05"))
	}
	// 年份越界。
	if _, err := FromCompactTime(19990101000000); err == nil {
		t.Fatal("year 1999 must fail")
	}
	// 月份越界。
	if _, err := FromCompactTime(20151301000000); err == nil {
		t.Fatal("month 13 must fail")
	}
	// 不存在的日期。
	if _, err := FromCompactTime(20150230000000); err == nil {
		t.Fatal("Feb 30 must fail")
	}
}

func TestCheckDateParts(t *testing.T) {
	if err := CheckDateParts(13, 1, 0, 0, 0); err == nil {
		t.Error("month 13")
	}
	if err := CheckDateParts(1, 0, 0, 0, 0); err == nil {
		t.Error("day 0")
	}
	if err := CheckDateParts(1, 1, 24, 0, 0); err == nil {
		t.Error("hour 24")
	}
	if err := CheckDateParts(1, 1, 0, 60, 0); err == nil {
		t.Error("minute 60")
	}
	if err := CheckDateParts(1, 1, 0, 0, 60); err == nil {
		t.Error("second 60")
	}
	if err := CheckDateParts(1, 1, 0, 0, 0); err != nil {
		t.Errorf("valid parts: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 状态字
// ---------------------------------------------------------------------------

func TestEncodeStatusRoundTrip(t *testing.T) {
	b := EncodeStatus(0x0804)
	if !bytes.Equal(b, []byte{0x04, 0x08}) {
		t.Fatalf("EncodeStatus = %X", b)
	}
	if got := uint16(b[0]) | uint16(b[1])<<8; got != 0x0804 {
		t.Fatalf("decode = %04X", got)
	}
}

func TestStatusTextBranches(t *testing.T) {
	cases := map[uint16]string{
		0x0000: "阀门开",
		0x0001: "阀门关",
		0x0003: "阀门异常",
		0x0002: "正常",
		0x0004: "阀门开，电池欠压/读数异常",
		0x0007: "阀门异常，电池欠压/读数异常",
	}
	for v, want := range cases {
		if got := StatusText(v); got != want {
			t.Errorf("StatusText(%04X) = %q, want %q", v, got, want)
		}
	}
}

// ---------------------------------------------------------------------------
// 单位表 / HexBytes / TrimFloat
// ---------------------------------------------------------------------------

func TestUnitTable(t *testing.T) {
	if got := UnitTable(QtyVolume); got != "29 2C" {
		t.Fatalf("volume units = %q", got)
	}
	if got := UnitTable(QtyFlow); got != "32 35" {
		t.Fatalf("flow units = %q", got)
	}
	if got := UnitTable(QtyEnergy); got == "" {
		t.Fatal("energy units should not be empty")
	}
	if got := UnitTable(QtyPower); got != "14 17 1A" {
		t.Fatalf("power units = %q", got)
	}
	if got := UnitTable(QtyNone); got != "" {
		t.Fatalf("none units = %q", got)
	}
}

func TestHexBytes(t *testing.T) {
	if got := HexBytes([]byte{0x01, 0x02, 0x03}); got != "030201" {
		t.Fatalf("HexBytes = %q", got)
	}
}

func TestTrimFloat(t *testing.T) {
	if got := TrimFloat(3); got != "3" {
		t.Fatalf("TrimFloat(3) = %q", got)
	}
	if got := TrimFloat(1.5); got != "1.5" {
		t.Fatalf("TrimFloat(1.5) = %q", got)
	}
}

// ---------------------------------------------------------------------------
// Reader / WriteFrame
// ---------------------------------------------------------------------------

func TestReaderReassemblesAndCounts(t *testing.T) {
	full, err := ReadRequest(0x10, mustAddr(t, "00000805000001"), DIReadData, 0x00)
	if err != nil {
		t.Fatal(err)
	}
	st := &fakeStream{buf: full}
	r := NewReader(st)
	if got := r.Buffered(); got != 0 {
		t.Fatalf("fresh Buffered = %d", got)
	}
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if fr.Ctrl != CtrlRead || fr.Type != 0x10 {
		t.Fatalf("frame = ctrl %02X type %02X", fr.Ctrl, fr.Type)
	}
	if got := r.Buffered(); got != 0 {
		t.Fatalf("Buffered after frame = %d", got)
	}
}

func TestReaderSkipsLeadingNoise(t *testing.T) {
	full, _ := ReadRequest(0x10, mustAddr(t, "00000805000001"), DIReadData, 0x00)
	noisy := append([]byte{0x00, 0x01, 0x02}, full...)
	r := NewReader(&fakeStream{buf: noisy})
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if fr.Addr.String() != "00000805000001" {
		t.Fatalf("addr = %s", fr.Addr.String())
	}
}

func TestReaderOverMaxFrame(t *testing.T) {
	r := &Reader{st: &fakeStream{buf: header11(3)}, maxFrame: 5}
	if _, err := r.Next(); err == nil {
		t.Fatal("buffer over maxFrame must error")
	}
}

func TestReaderEOF(t *testing.T) {
	r := NewReader(&fakeStream{})
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("Next on empty stream = %v, want io.EOF", err)
	}
}

func TestWriteFrame(t *testing.T) {
	st := &fakeStream{}
	if err := WriteFrame(st, nil); err == nil {
		t.Fatal("empty frame must fail")
	}
	full, _ := ReadRequest(0x10, mustAddr(t, "00000805000001"), DIReadData, 0x00)
	if err := WriteFrame(st, full); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if !bytes.Equal(st.written, full) {
		t.Fatalf("written = %X, want %X", st.written, full)
	}
}
