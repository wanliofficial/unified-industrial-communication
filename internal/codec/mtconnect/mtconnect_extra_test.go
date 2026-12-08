package mtconnect

// 本文件补齐 mtconnect.go 的辅助方法与解析边角：Index/Streams/ErrorDocument 的
// nil 接收者与各集合方法、conditionRank 全表、isLevelName、normalizeCategory、
// mergeItems 的分支、BuildIndex 空 dataItemId 跳过、charsetReader/latin1Reader
// 的直喂、convertItem 的平铺条件分支、convertCondition 的内层属性继承、
// walkComponent 的命名与嵌套、ParseDevices/ParseError 的空/畸形/错根分支。
// 既有测试钉了正常解析与合并语义，但这些防御与方法分支此前没有逐一覆盖。

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// nil 接收者与集合方法
// ---------------------------------------------------------------------------

func TestNilReceivers(t *testing.T) {
	var s *Streams
	if got := s.Items(); got != nil {
		t.Fatalf("nil Streams.Items() = %v, want nil", got)
	}
	var idx *Index
	if got := idx.Len(); got != 0 {
		t.Fatalf("nil Index.Len() = %d, want 0", got)
	}
	if got := idx.IDs(); got != nil {
		t.Fatalf("nil Index.IDs() = %v, want nil", got)
	}
	if it, ok := idx.Lookup("x"); ok || it.DataItemID != "" {
		t.Fatalf("nil Index.Lookup = %+v ok=%v", it, ok)
	}
	var e *ErrorDocument
	if got := e.Error(); got != "MTConnect error" {
		t.Fatalf("nil ErrorDocument.Error() = %q", got)
	}
}

func TestIndexLenIDsAndLookup(t *testing.T) {
	items := []Item{
		{DataItemID: "a", Sequence: 1},
		{DataItemID: "b", Sequence: 2},
		{DataItemID: "a", Sequence: 3}, // 重复
		{DataItemID: "", Sequence: 4},  // 空 ID 跳过
	}
	idx := BuildIndex(items)
	if idx.Len() != 2 {
		t.Fatalf("Len = %d, want 2", idx.Len())
	}
	if idx.Duplicates != 1 {
		t.Fatalf("Duplicates = %d, want 1", idx.Duplicates)
	}
	// IDs 已排序且去重。
	if ids := idx.IDs(); len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Fatalf("IDs = %v, want [a b]", ids)
	}
	// 命中与不命中。
	if it, ok := idx.Lookup("a"); !ok || it.Sequence != 3 {
		t.Fatalf("Lookup(a) = %+v ok=%v, want seq 3", it, ok)
	}
	if _, ok := idx.Lookup("zzz"); ok {
		t.Fatal("Lookup(zzz) must miss")
	}
	// IDs 返回的是副本，改动不影响内部顺序。
	ids := idx.IDs()
	ids[0] = "mutated"
	if idx.IDs()[0] != "a" {
		t.Fatal("IDs must return a copy")
	}
}

// ---------------------------------------------------------------------------
// 直接可调用的小函数
// ---------------------------------------------------------------------------

func TestConditionRankAll(t *testing.T) {
	cases := map[ConditionLevel]int{
		ConditionFault:          3,
		ConditionWarning:        2,
		ConditionUnavailable:    1,
		ConditionNormal:         0,
		ConditionLevel("BOGUS"): 4, // 未知级别 fail-closed，高于 FAULT
		ConditionLevel(""):      4,
	}
	for lv, want := range cases {
		if got := conditionRank(lv); got != want {
			t.Fatalf("conditionRank(%q) = %d, want %d", lv, got, want)
		}
	}
}

func TestIsLevelName(t *testing.T) {
	for _, s := range []string{"NORMAL", "warning", "  Fault  ", "unavailable"} {
		if !isLevelName(s) {
			t.Fatalf("isLevelName(%q) = false", s)
		}
	}
	for _, s := range []string{"SYSTEM", "TEMPERATURE", "", "faulty"} {
		if isLevelName(s) {
			t.Fatalf("isLevelName(%q) = true", s)
		}
	}
}

func TestNormalizeCategory(t *testing.T) {
	cases := map[string]Category{
		"sample":    CategorySample,
		"  EVENT ":  CategoryEvent,
		"Condition": CategoryCondition,
		"bogus":     CategoryUnknown,
		"":          CategoryUnknown,
	}
	for in, want := range cases {
		if got := normalizeCategory(in); got != want {
			t.Fatalf("normalizeCategory(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestZeroIfUnset(t *testing.T) {
	fallback := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// 文本可解析 → 返回解析结果。
	if got := zeroIfUnset("2026-05-05T10:00:00Z", fallback); got.Year() != 2026 || got.Month() != 5 {
		t.Fatalf("zeroIfUnset(valid) = %v", got)
	}
	// 文本不可解析 → 返回兜底。
	if got := zeroIfUnset("", fallback); !got.Equal(fallback) {
		t.Fatalf("zeroIfUnset(invalid) = %v, want fallback", got)
	}
	if got := zeroIfUnset("nope", fallback); !got.Equal(fallback) {
		t.Fatalf("zeroIfUnset(garbage) = %v, want fallback", got)
	}
}

func TestValueAndUnavailable(t *testing.T) {
	// 条件观测的 Value 是级别。
	cond := Item{Category: CategoryCondition, Condition: ConditionFault, Text: "ignored"}
	if cond.Value() != "FAULT" {
		t.Fatalf("condition Value = %q", cond.Value())
	}
	if !cond.IsCondition() || !cond.LevelKnown() {
		t.Fatalf("fault IsCondition=%v LevelKnown=%v (both want true)", cond.IsCondition(), cond.LevelKnown())
	}
	// 级别缺失的条件：IsCondition=false 但 LevelKnown=false（不能当普通文本）。
	unknown := Item{Category: CategoryCondition, Text: "OVERHEAT"}
	if unknown.IsCondition() {
		t.Fatal("missing level must not be a known condition")
	}
	if unknown.LevelKnown() {
		t.Fatal("missing level must report LevelKnown=false")
	}
	if unknown.Value() != "OVERHEAT" {
		t.Fatalf("missing-level Value = %q, want trimmed text", unknown.Value())
	}
	// Unavailable：条件级别与普通文本两条路径。
	if !(&Item{Category: CategoryCondition, Condition: ConditionUnavailable}).Unavailable() {
		t.Fatal("UNAVAILABLE condition must be unavailable")
	}
	if !(&Item{Text: "  unavailable  "}).Unavailable() {
		t.Fatal("case-insensitive unavailable text must be unavailable")
	}
	if (&Item{Text: "1.0"}).Unavailable() {
		t.Fatal("a normal value must not be unavailable")
	}
}

// ---------------------------------------------------------------------------
// mergeItems 分支直喂
// ---------------------------------------------------------------------------

func TestMergeItemsBranches(t *testing.T) {
	mk := func(id string, seq uint64, cat Category, lvl ConditionLevel) Item {
		return Item{DataItemID: id, Sequence: seq, Category: cat, Condition: lvl}
	}
	// 都是条件、级别不同：取更严重。
	if r := mergeItems(mk("a", 5, CategoryCondition, ConditionWarning),
		mk("a", 9, CategoryCondition, ConditionFault)); r.Condition != ConditionFault {
		t.Fatalf("fault must beat warning, got %q", r.Condition)
	}
	// 都是条件、级别相同、序号更大者胜。
	if r := mergeItems(mk("a", 5, CategoryCondition, ConditionFault),
		mk("a", 9, CategoryCondition, ConditionFault)); r.Sequence != 9 {
		t.Fatalf("same rank, later seq must win, got %d", r.Sequence)
	}
	// 都是条件、级别相同、序号更小者保留。
	if r := mergeItems(mk("a", 9, CategoryCondition, ConditionFault),
		mk("a", 5, CategoryCondition, ConditionFault)); r.Sequence != 9 {
		t.Fatalf("same rank, earlier seq must lose, got %d", r.Sequence)
	}
	// 一条条件一条采样：保留条件。
	if r := mergeItems(mk("a", 5, CategoryCondition, ConditionFault),
		mk("a", 9, CategorySample, "")); r.Category != CategoryCondition {
		t.Fatal("condition must beat sample")
	}
	if r := mergeItems(mk("a", 5, CategorySample, ""),
		mk("a", 9, CategoryCondition, ConditionFault)); r.Category != CategoryCondition {
		t.Fatal("condition must beat sample (reverse order)")
	}
	// 都不是条件、序号大者胜。
	if r := mergeItems(mk("a", 5, CategorySample, ""),
		mk("a", 9, CategorySample, "")); r.Sequence != 9 {
		t.Fatalf("non-condition later seq must win, got %d", r.Sequence)
	}
	// 都不是条件、序号相同取靠后（next）。
	if r := mergeItems(mk("a", 5, CategorySample, ""),
		mk("a", 5, CategoryEvent, "")); r.Category != CategoryEvent {
		t.Fatalf("equal seq must take next, got %q", r.Category)
	}
}

// ---------------------------------------------------------------------------
// charsetReader / latin1Reader 直喂
// ---------------------------------------------------------------------------

func TestCharsetReaderPassthrough(t *testing.T) {
	for _, cs := range []string{"", "utf-8", "UTF-8", "us-ascii", " ascii "} {
		r, err := charsetReader(cs, strings.NewReader("hello"))
		if err != nil {
			t.Fatalf("charsetReader(%q) err = %v", cs, err)
		}
		b, _ := io.ReadAll(r)
		if string(b) != "hello" {
			t.Fatalf("charsetReader(%q) = %q", cs, b)
		}
	}
}

func TestCharsetReaderLatin1(t *testing.T) {
	for _, cs := range []string{"iso-8859-1", "latin1", "windows-1252", "cp1252"} {
		if _, err := charsetReader(cs, strings.NewReader("x")); err != nil {
			t.Fatalf("charsetReader(%q) should accept latin-1, got %v", cs, err)
		}
	}
}

func TestCharsetReaderUnsupported(t *testing.T) {
	if _, err := charsetReader("UTF-16", strings.NewReader("x")); err == nil {
		t.Fatal("UTF-16 must be rejected")
	}
}

func TestLatin1ReaderBoundaries(t *testing.T) {
	// bufio.Reader 支持 UnreadByte，用来测 latin1Reader 的「缓冲区放不下」分支。
	br := bufio.NewReader(bytes.NewReader([]byte{0xE9, 0xE9})) // 两个 é（latin-1）
	l := &latin1Reader{r: br}
	// 只给 1 字节缓冲：第一个 é 需要 2 字节装不下，必须 UnreadByte 后返回 0。
	p := make([]byte, 1)
	n, err := l.Read(p)
	if n != 0 || err != nil {
		t.Fatalf("tight buffer: n=%d err=%v, want 0,nil", n, err)
	}
	// 再给 4 字节缓冲，读到两个 é 的 UTF-8（各 0xC3 0xA9）。
	p2 := make([]byte, 4)
	n2, _ := l.Read(p2)
	if n2 != 4 || p2[0] != 0xC3 || p2[1] != 0xA9 || p2[2] != 0xC3 || p2[3] != 0xA9 {
		t.Fatalf("latin1 decode = % x (%d bytes)", p2[:n2], n2)
	}
}

// TestLatin1ReaderMidReadEOF 覆盖「已读若干字节后遇到 EOF」分支（返回 n>0）。
func TestLatin1ReaderMidReadEOF(t *testing.T) {
	l := &latin1Reader{r: bufio.NewReader(bytes.NewReader([]byte{0xE9}))} // 单个 é
	p := make([]byte, 3)
	n, err := l.Read(p)
	if n != 2 || err != nil || p[0] != 0xC3 || p[1] != 0xA9 {
		t.Fatalf("mid-read EOF: n=%d err=%v bytes=% x, want 2,nil,0xC3A9", n, err, p[:n])
	}
}

// TestLatin1ReaderEmptyInput 覆盖「尚未读到任何字节就 EOF」分支（返回 0, err）。
func TestLatin1ReaderEmptyInput(t *testing.T) {
	l := &latin1Reader{r: bufio.NewReader(bytes.NewReader(nil))}
	p := make([]byte, 4)
	n, err := l.Read(p)
	if n != 0 || err != io.EOF {
		t.Fatalf("empty input: n=%d err=%v, want 0, EOF", n, err)
	}
}

// ---------------------------------------------------------------------------
// ParseDevices / ParseError 的空、畸形、错根
// ---------------------------------------------------------------------------

func TestParseDevicesEmptyAndMalformed(t *testing.T) {
	if _, err := ParseDevices([]byte("")); err == nil {
		t.Fatal("empty devices body must error")
	}
	if _, err := ParseDevices([]byte("   ")); err == nil {
		t.Fatal("whitespace devices body must error")
	}
	if _, err := ParseDevices([]byte("<MTConnectDevices><Header></MTConnectDevices>")); err == nil {
		t.Fatal("malformed devices XML must error")
	}
}

func TestParseDevicesWrongRoot(t *testing.T) {
	_, err := ParseDevices([]byte(`<html><body>nope</body></html>`))
	if err == nil || !strings.Contains(err.Error(), "unexpected root element") ||
		!strings.Contains(err.Error(), "MTConnectDevices") {
		t.Fatalf("wrong root err = %v", err)
	}
}

func TestParseDevicesErrorDocument(t *testing.T) {
	doc := `<MTConnectError><Header version="2.0"/>` +
		`<Errors><Error errorCode="INTERNAL_ERROR">boom</Error></Errors></MTConnectError>`
	_, err := ParseDevices([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "INTERNAL_ERROR") {
		t.Fatalf("devices error doc err = %v", err)
	}
}

func TestParseErrorEmptyAndMalformed(t *testing.T) {
	if _, ok := ParseError([]byte("")); ok {
		t.Fatal("empty body must not be an error document")
	}
	if _, ok := ParseError([]byte("<MTConnectError><Header></MTConnectError>")); ok {
		t.Fatal("malformed XML must not parse as error document")
	}
}

// TestMergeItemsNonConditionKeepsPrevOnLowerSeq 覆盖「非条件、next 序号更小」分支。
func TestMergeItemsNonConditionKeepsPrevOnLowerSeq(t *testing.T) {
	prev := Item{DataItemID: "a", Sequence: 9, Category: CategorySample, Text: "prev"}
	next := Item{DataItemID: "a", Sequence: 5, Category: CategorySample, Text: "next"}
	r := mergeItems(prev, next)
	if r.Sequence != 9 || r.Text != "prev" {
		t.Fatalf("lower-seq next must lose, got seq=%d text=%q", r.Sequence, r.Text)
	}
}

// TestParseStreamsFlatConditionTypeAttr 覆盖 convertItem 的「元素名非级别、但
// type 属性是级别」分支：`<System type="WARNING">` 且内层无级别元素。
func TestParseStreamsFlatConditionTypeAttr(t *testing.T) {
	doc := `<MTConnectStreams><Header/><Streams><DeviceStream name="d" uuid="u">` +
		`<ComponentStream component="Controller" name="c"><Conditions>` +
		`<System dataItemId="alm" type="WARNING" sequence="3">hot</System>` +
		`</Conditions></ComponentStream></DeviceStream></Streams></MTConnectStreams>`
	s, err := ParseStreams([]byte(doc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	it, ok := s.Index().Lookup("alm")
	if !ok {
		t.Fatal("alm missing")
	}
	if it.Condition != ConditionWarning {
		t.Fatalf("Condition = %q, want WARNING (from type attr)", it.Condition)
	}
	// type 属性是级别时，条件类型回退到元素名 "System"。
	if it.Type != "System" {
		t.Fatalf("Type = %q, want System", it.Type)
	}
}

// TestParseStreamsConditionInheritsOuterAttrs 覆盖两层条件里内层级别元素
// 缺失 dataItemId/timestamp/sequence/text 时从外层补齐的分支。
func TestParseStreamsConditionInheritsOuterAttrs(t *testing.T) {
	// 外层 System 带 dataItemId/sequence/type/timestamp 与正文；内层 Fault
	// 什么附属属性都不写，全部从外层继承。
	doc := `<MTConnectStreams><Header/><Streams><DeviceStream name="d" uuid="u">` +
		`<ComponentStream component="Controller" name="c"><Conditions>` +
		`<System dataItemId="alm" sequence="7" type="SYSTEM" timestamp="2026-01-01T00:00:00Z">outer-text` +
		`<Fault/></System>` +
		`</Conditions></ComponentStream></DeviceStream></Streams></MTConnectStreams>`
	s, err := ParseStreams([]byte(doc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	it, ok := s.Index().Lookup("alm")
	if !ok {
		t.Fatal("alm missing")
	}
	if it.DataItemID != "alm" || it.Sequence != 7 || it.Type != "System" {
		t.Fatalf("inherited attrs = %+v", it)
	}
	if it.Text != "outer-text" {
		t.Fatalf("inherited text = %q, want outer-text", it.Text)
	}
	if it.Timestamp.IsZero() {
		t.Fatal("inherited timestamp must be parsed, got zero")
	}
}

// TestParseDevicesComponentNoNameAndNested 覆盖 walkComponent 的「无 name 回落
// 到 id」与「递归进子组件」两个分支。
func TestParseDevicesComponentNoNameAndNested(t *testing.T) {
	doc := `<MTConnectDevices><Header version="2.0"/><Devices>` +
		`<Device id="dev1" name="Dev"><DataItems>` +
		`<DataItem category="SAMPLE" type="POSITION" id="dtop"/>` +
		`</DataItems><Components>` +
		// 无 name：label 回落到 id "axes"。
		`<Linear id="axes"><DataItems>` +
		`<DataItem category="SAMPLE" type="POSITION" id="xabs"/>` +
		`</DataItems><Components>` +
		// 嵌套一层。
		`<Rotary id="sp"><DataItems>` +
		`<DataItem category="SAMPLE" type="SPINDLE_SPEED" id="rpm"/>` +
		`</DataItems></Rotary>` +
		`</Components></Linear>` +
		`</Components></Device></Devices></MTConnectDevices>`
	devs, err := ParseDevices([]byte(doc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	d := devs.Devices[0]
	comp := map[string]string{}
	for _, di := range d.DataItems {
		comp[di.ID] = di.Component
	}
	if comp["dtop"] != "Dev" {
		t.Fatalf("device-level item component = %q, want Dev", comp["dtop"])
	}
	if comp["xabs"] != "axes" {
		t.Fatalf("no-name component item = %q, want axes", comp["xabs"])
	}
	if comp["rpm"] != "axes/sp" {
		t.Fatalf("nested component item = %q, want axes/sp", comp["rpm"])
	}
}
