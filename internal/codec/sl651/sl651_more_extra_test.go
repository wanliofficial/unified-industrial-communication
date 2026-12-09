package sl651

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// 本文件继续补强 sl651 的可达边角：构造器边界、批量要素的分段/越界、报文中
// 各时间字段的坏 BCD、Reader 分帧的截断，以及 LookupGuide 的小写十六进制。
// 与 extra_test.go 一致，复用既有 Builder/金帧，不引第三方。

// ---- 构造器：NewField / NewFieldRaw / NewFieldSeries 的边界 ----

// NewField/NewFieldSeries 对「长度不可推导」的引导符类（人工置数 F2H 等）
// 必须报「无默认宽度」而不是编出 0 宽字段。
func TestNewFieldVariableGuideNoWidth(t *testing.T) {
	if _, err := NewField(GRGZS, 0); !errors.Is(err, ErrBadElement) ||
		!contains(err.Error(), "no default width") {
		t.Errorf("NewField(F2H) = %v, want ErrBadElement 'no default width'", err)
	}
	if _, err := NewFieldSeries(GRGZS, []byte{1, 2, 3}); !errors.Is(err, ErrBadElement) ||
		!contains(err.Error(), "no default width") {
		t.Errorf("NewFieldSeries(F2H) = %v, want ErrBadElement 'no default width'", err)
	}
}

// NewFieldRaw/NewFieldSeries 对表外引导符报 ErrUnknownGuide。
func TestNewFieldRawUnknownGuide(t *testing.T) {
	if _, err := NewFieldRaw(0x99, []byte{1, 2, 3, 4}); !errors.Is(err, ErrUnknownGuide) {
		t.Errorf("NewFieldRaw(99) = %v, want ErrUnknownGuide", err)
	}
	if _, err := NewFieldSeries(0x99, []byte{1, 2, 3, 4}); !errors.Is(err, ErrUnknownGuide) {
		t.Errorf("NewFieldSeries(99) = %v, want ErrUnknownGuide", err)
	}
}

// BuildEvenReport 里要素的值宽度与声明宽度不符时，encodeField 必须失败而不是截断。
func TestBuildEvenFieldValueWidthMismatch(t *testing.T) {
	b := testBuilder()
	// GZ 声明 N(7,3) → 4 字节；这里给 3 字节的值，宽度对不上。
	fld := Field{Guide: GZ, DataDef: 0x20, Values: [][]byte{{0x01, 0x02, 0x03}}}
	step := TimeStep{0x00, 0x00, 0x30} // 30min
	if _, err := b.BuildEvenReport(1, time.Now(), b.Station, ClassRiver, time.Now(), step, fld); !errors.Is(err, ErrWidth) {
		t.Fatalf("BuildEvenReport = %v, want ErrWidth", err)
	}
}

// ---- 批量要素：Slots / slot / SlotBytes / SlotNumber ----

// Slots 的 value 下标越界返回 nil。用带段的 DRZ1 才能穿过「非批量要素」的
// 兜底分支——否则 g.Slot<=0 会先把越界挡掉，变异测不到。
func TestSlotsIndexOutOfRange(t *testing.T) {
	f := Field{Guide: GDRZ1, DataDef: 0xC2, Values: [][]byte{{0x01, 0x02, 0x03, 0x04}}}
	if f.Slots(-1) != nil || f.Slots(1) != nil {
		t.Fatal("Slots out-of-range index should be nil")
	}
}

// Slots：DRZ1（每段 2 字节）的数据长度不是 2 的整数倍时返回 nil，而不是切出半截段。
func TestSlotsNonMultipleOfSegment(t *testing.T) {
	// 直接构造：DRZ1 固定宽 24，但这里只关心「3 字节按 2 字节切」的边界。
	f := Field{Guide: GDRZ1, DataDef: 0xC2, Values: [][]byte{{0x01, 0x02, 0x03}}}
	if f.Slots(0) != nil {
		t.Fatal("DRZ1 with 3 bytes should not segment (3 % 2 != 0)")
	}
}

// slot：批量要素段下标越界返回 nil。
func TestSlotSegmentOutOfRange(t *testing.T) {
	f := Field{Guide: GDRZ1, DataDef: 0xC2, Values: [][]byte{{0x01, 0x02, 0x03, 0x04}}} // 2 段
	if f.slot(0, 5) != nil {
		t.Fatal("slot(0,5) on a 2-segment field should be nil")
	}
}

// SlotBytes：段下标越界返回 nil。
func TestSlotBytesOutOfRange(t *testing.T) {
	f := Field{Guide: GDRZ1, DataDef: 0xC2, Values: [][]byte{{0x01, 0x02, 0x03, 0x04}}}
	if got := f.SlotBytes(0, 9); got != nil {
		t.Fatalf("SlotBytes(0,9) = % x, want nil", got)
	}
}

// SlotNumber：非 HEX 要素（GZ）携带非 BCD 字节时必须报错，不能解出垃圾数。
func TestSlotNumberBadBCD(t *testing.T) {
	f := Field{Guide: GZ, DataDef: 0x20, Values: [][]byte{{0xAB, 0x00, 0x00, 0x00}}}
	if _, err := f.SlotNumber(0, 0); !errors.Is(err, ErrBadElement) {
		t.Fatalf("SlotNumber bad BCD = %v, want ErrBadElement", err)
	}
}

// ---- LookupGuide：小写十六进制两位写法命中表内引导符 ----

func TestLookupGuideLowercaseHex(t *testing.T) {
	// "3A" 小写化成 "3a"，走 parseHex2 的 a-f 分支，命中表内的 GZB(0x3A)。
	got, ok := LookupGuide("3A")
	if !ok || got != GZB {
		t.Fatalf("LookupGuide(3A) = %02X,%v, want 3A,true", got, ok)
	}
}

// IsResponse：自报类、查询应答类（沿用查询功能码）与表外功能码的判定。
func TestIsResponse(t *testing.T) {
	// 自报：上行方向恒为可解析报文。
	if !IsResponse(FuncTimed) || !IsResponse(FuncEven) || !IsResponse(FuncLink) {
		t.Fatal("uplink self-report funcs should be responses")
	}
	// 查询应答沿用查询功能码，配合上行方向即可解析。
	if !IsResponse(FuncQueryAll) || !IsResponse(FuncQueryPer) || !IsResponse(FuncQueryElem) {
		t.Fatal("query-reply funcs should be responses in uplink direction")
	}
	// 查询应答只覆盖实时/时段/指定要素三种；人工置数查询与表外功能码不算。
	if IsResponse(FuncQueryMan) || IsResponse(0xEE) {
		t.Fatal("manual-query and unknown funcs must not be responses")
	}
}

// ---- Reader：分帧各截断点 ----

// Reader：拿到起始符后、再读头部时底层失败，要把错误原样抛出而不是吞掉。
func TestReaderHeadThenTruncated(t *testing.T) {
	// 恰好 2 字节起始符，随后的 12 字节头部读失败（短读）。
	r := NewReader(&mockStream{data: []byte{Start, Start}})
	if _, err := r.Next(); err == nil {
		t.Fatal("Next should fail when the header read is truncated")
	}
}

// Parse：SYN 起始但整帧不足（少于 offSTX+4 字节）必须报 ErrShort。
func TestParseM3Truncated(t *testing.T) {
	raw := append([]byte(nil), goldenFrames[1][:14]...) // 恰好 minFrameLen
	raw[offSTX] = Syn                                   // 报文起始符位置放 SYN
	if _, err := Parse(raw); !errors.Is(err, ErrShort) {
		t.Fatalf("Parse(truncated M3) = %v, want ErrShort", err)
	}
}

// ---- 标准报文：时间字段坏 BCD、尾部残缺、宽度不可推导要素 ----

// stdReportFrame 造一帧合法定时报并解析成 Frame，便于按字节破坏。
func stdReportFrame(t *testing.T) *Frame {
	t.Helper()
	rt := time.Date(2024, 1, 11, 15, 49, 47, 0, time.UTC)
	b := testBuilder()
	z, err := NewField(GZ, 127)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := b.BuildReport(FuncTimed, 1, rt, b.Station, ClassRiver, rt, []Field{z}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// parseStdReport：发报时间含非 BCD 字节必须报错。
func TestStdReportBadReportTime(t *testing.T) {
	f := stdReportFrame(t)
	f.Body[2] = 0xAB
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad report time = %v, want ErrBadReport", err)
	}
}

// parseStdReport：观测时间含非 BCD 字节必须报错。
func TestStdReportBadObsTime(t *testing.T) {
	f := stdReportFrame(t)
	f.Body[18] = 0xAB
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad obs time = %v, want ErrBadReport", err)
	}
}

// parseStdReport：要素组后多出 1 个孤立字节时，保留已解析要素并把孤立字节落进 Rest。
func TestStdReportTrailingOddByte(t *testing.T) {
	f := stdReportFrame(t)
	f.Body = append(f.Body, 0x77) // 1 个孤立字节
	r, err := ParseReport(f)
	if err != nil {
		t.Fatalf("ParseReport: %v", err)
	}
	if len(r.Rest) != 1 || r.Rest[0] != 0x77 {
		t.Fatalf("Rest = % x, want [77]", r.Rest)
	}
}

// parseStdReport：要素声明宽度为 0（数据定义字节高 5 位为 0）时报 ErrBadElement，
// 而不是被前面的 ErrShort/ErrUnknownGuide/ErrUnsupported 守卫吞掉。
func TestStdReportZeroWidthField(t *testing.T) {
	f := stdReportFrame(t)
	f.Body[headLen] = GZ     // 要素引导符
	f.Body[headLen+1] = 0x00 // 数据定义字节高 5 位为 0 → 宽度 0
	if _, err := ParseReport(f); !errors.Is(err, ErrBadElement) {
		t.Fatalf("zero-width field = %v, want ErrBadElement", err)
	}
}

// ---- 链路维持报（2FH）：正文过短、发报时间坏 BCD ----

func TestLinkReportTooShort(t *testing.T) {
	f := &Frame{Func: FuncLink, Dir: DirUp, Body: make([]byte, 7)}
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("short link body = %v, want ErrBadReport", err)
	}
}

func TestLinkReportBadTime(t *testing.T) {
	f := &Frame{Func: FuncLink, Dir: DirUp}
	f.Body = []byte{0x00, 0x03, 0x24, 0x01, 0x11, 0x15, 0x49, 0xAB} // 末字节非 BCD
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad link time = %v, want ErrBadReport", err)
	}
}

// ---- 均匀时段报（31H）：头部破坏与各子字段错误 ----

// evenReportFrame 造一帧合法 31H 报文并解析成 Frame，便于按字节破坏。
func evenReportFrame(t *testing.T) *Frame {
	t.Helper()
	rt := time.Date(2024, 1, 11, 15, 49, 47, 0, time.UTC)
	b := testBuilder()
	step := TimeStep{0x00, 0x00, 0x30} // 30min
	fld, err := NewFieldSeries(GZ,
		EncodeBCD(100, 4), EncodeBCD(110, 4), EncodeBCD(120, 4))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := b.BuildEvenReport(1, rt, b.Station, ClassRiver, rt, step, fld)
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// parseEvenReport：地址标识符错（缺 F1F1）时 parseHead 必须报错。
func TestEvenReportBadHead(t *testing.T) {
	f := evenReportFrame(t)
	f.Body[8] = 0x00
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad head = %v, want ErrBadReport", err)
	}
}

// parseEvenReport：发报时间坏 BCD。
func TestEvenReportBadReportTime(t *testing.T) {
	f := evenReportFrame(t)
	f.Body[2] = 0xAB
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad report time = %v, want ErrBadReport", err)
	}
}

// parseEvenReport：观测时间坏 BCD。
func TestEvenReportBadObsTime(t *testing.T) {
	f := evenReportFrame(t)
	f.Body[18] = 0xAB
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad obs time = %v, want ErrBadReport", err)
	}
}

// parseEvenReport：时间步长码位置不是合法要素（FFXX）时报错。
func TestEvenReportBadStepField(t *testing.T) {
	f := evenReportFrame(t)
	f.Body[headLen] = 0xFF // 时间步长码位置放 FFXX 自定义扩展
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad step field = %v, want ErrBadReport", err)
	}
}

// parseEvenReport：要素位置不是合法要素时报错。
func TestEvenReportBadElementField(t *testing.T) {
	f := evenReportFrame(t)
	f.Body[headLen+5] = 0xFF // 时间步长码(3)+标识符头之后放 FFXX
	if _, err := ParseReport(f); !errors.Is(err, ErrBadReport) {
		t.Fatalf("bad element field = %v, want ErrBadReport", err)
	}
}
