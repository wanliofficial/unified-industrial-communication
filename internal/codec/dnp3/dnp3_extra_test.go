package dnp3

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

// 本文件补「链路帧预算 / 收帧 / 传输与重组 / 应用控制 / 对象解析与构造」的
// 错误分支与辅助函数。
//
// 与既有 dnp3_test.go 的分工：那边钉 CRC 标准值、金帧、往返与已修复的对象布局
// 错位；这边只补尚未走到的分支。字节序与 CRC 仍以标准校验值为锚，不用被测
// 实现自证。已有测试名不再重复。

// ---------------------------------------------------------------------------
// 链路帧
// ---------------------------------------------------------------------------

func TestEncodeFrameRejectsOversize(t *testing.T) {
	if _, err := EncodeFrame(ControlDir, 1, 2, make([]byte, MaxUserData+1)); err == nil {
		t.Fatalf("%d bytes user data accepted", MaxUserData+1)
	}
	if _, err := EncodeFrame(ControlDir, 1, 2, make([]byte, MaxUserData)); err != nil {
		t.Fatalf("data at the limit rejected: %v", err)
	}
}

func TestDecoderBuffered(t *testing.T) {
	var d Decoder
	if got := d.Buffered(); got != 0 {
		t.Fatalf("fresh Buffered = %d", got)
	}
	d.Feed([]byte{1, 2, 3})
	if got := d.Buffered(); got != 3 {
		t.Fatalf("Buffered after Feed = %d", got)
	}
}

func TestDecoderKeepsTrailingStart(t *testing.T) {
	// 缓冲区里没有成对的 0x05 0x64 起始符，尾部是单个 0x05：它可能是下一帧
	// 的第一个起始字节，必须保留而不是清空。
	var d Decoder
	d.Feed([]byte{0x00, 0x00, 0x05})
	if _, ok, err := d.Next(); err != nil || ok {
		t.Fatalf("Next = %v %v", ok, err)
	}
	if got := d.Buffered(); got != 1 {
		t.Fatalf("Buffered = %d, want 1 (trailing 0x05 kept)", got)
	}
	// 尾部不是 0x05 时清空。
	var d2 Decoder
	d2.Feed([]byte{0x00, 0x00, 0x11})
	if _, ok, err := d2.Next(); err != nil || ok {
		t.Fatalf("Next = %v %v", ok, err)
	}
	if got := d2.Buffered(); got != 0 {
		t.Fatalf("Buffered = %d, want 0 (cleared)", got)
	}
}

func TestDecoderRejectsBadLength(t *testing.T) {
	var d Decoder
	// LEN < 5 非法：报错误并跳过两个起始字节，而不是死等。需要 ≥10 字节才走到
	// 长度检查。
	body := make([]byte, 10)
	copy(body, []byte{Start1, Start2, 0x04, 0xC0, 0x01, 0x00})
	d.Feed(body)
	_, ok, err := d.Next()
	if err == nil || ok {
		t.Fatalf("Next = %v %v, want error", ok, err)
	}
	if got := d.Buffered(); got != len(body)-2 {
		t.Fatalf("Buffered = %d, want %d (start bytes skipped)", got, len(body)-2)
	}
}

func TestDecoderRejectsBadHeaderCRC(t *testing.T) {
	raw, err := EncodeFrame(ControlDir|ControlPrm|FuncResetLink, 1, 1024, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 头 CRC 覆盖 raw[2:8]：改控制字节（raw[3]）但保持 LEN，必被拒。
	raw[3] ^= 0xFF
	var d Decoder
	d.Feed(raw)
	_, ok, err := d.Next()
	if err == nil || ok {
		t.Fatalf("Next = %v %v, want header CRC error", ok, err)
	}
}

// ---------------------------------------------------------------------------
// 传输层与重组
// ---------------------------------------------------------------------------

func TestEncodeTransportEmpty(t *testing.T) {
	// 空负载仍产生一帧「FIR|FIN」的空传输头（保持上层「至少一片」的不变量）。
	chunks := EncodeTransport(nil, 0)
	if len(chunks) != 1 || len(chunks[0]) != 1 ||
		chunks[0][0] != (TransportFIR|TransportFIN) {
		t.Fatalf("nil payload = % X", chunks)
	}
	if chunks := EncodeTransport([]byte{}, 0); len(chunks) != 1 {
		t.Fatalf("empty payload produced %d chunks", len(chunks))
	}
	// 序号取低 6 位：0x30 在 0x3F 掩码下是 0x30，在错误的 0x0F 掩码下是 0x00。
	chunks = EncodeTransport(nil, 0x30)
	if chunks[0][0] != (TransportFIR | TransportFIN | 0x30) {
		t.Fatalf("seq mask = %#x", chunks[0][0])
	}
}

func TestReassemblerIgnoresPushWhileInactive(t *testing.T) {
	// 单帧：Push 一次即完成；随后再推属于「未在重组」，必须忽略而不是拼接。
	var r Reassembler
	out, done, err := r.Push(true, true, 0, []byte{1, 2})
	if err != nil || !done || len(out) != 2 {
		t.Fatalf("single = %v %v %v", out, done, err)
	}
	out, done, err = r.Push(false, false, 1, []byte{3})
	if err != nil || done || out != nil {
		t.Fatalf("push while inactive = %v %v %v, want ignored", out, done, err)
	}
}

func TestReassemblerRejectsSeqGap(t *testing.T) {
	var r Reassembler
	if _, _, err := r.Push(true, false, 5, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Push(false, true, 0, []byte("b")); err == nil {
		t.Fatal("sequence gap accepted")
	}
	// 出错后回到「未在重组」，下一条单帧正常完成。
	out, done, err := r.Push(true, true, 0, []byte("fresh"))
	if err != nil || !done || string(out) != "fresh" {
		t.Fatalf("after gap: %q %v %v", out, done, err)
	}
}

func TestReassemblerSeqWraps(t *testing.T) {
	// 6 位序号回绕：seq 63 之后是 0，必须连续而不是报序号错。
	var r Reassembler
	var got []byte
	for _, s := range []uint8{62, 63, 0, 1} {
		out, done, err := r.Push(s == 62, s == 1, s, []byte{byte(s)})
		if err != nil {
			t.Fatalf("seq %d: %v", s, err)
		}
		if done {
			got = out
		}
	}
	want := []byte{62, 63, 0, 1}
	if string(got) != string(want) {
		t.Fatalf("reassembled = % X, want % X", got, want)
	}
}

// ---------------------------------------------------------------------------
// 应用控制
// ---------------------------------------------------------------------------

func TestAppControlAllBits(t *testing.T) {
	ctrl := AppControl{FIR: true, FIN: true, CON: true, UNS: true, Seq: 0x0A}
	b := ctrl.Byte()
	// Seq 只占低 4 位：0x0A 恰好落在 0x0F 内，故全位置位字节是 0xFA（UNS/CON/FIN/FIR
	// 高四位 + Seq）。
	if b != 0xFA {
		t.Fatalf("Byte = %#x, want fa", b)
	}
	// 解析必须逐位还原。
	back := ParseAppControl(b)
	if back.FIR != ctrl.FIR || back.FIN != ctrl.FIN || back.CON != ctrl.CON ||
		back.UNS != ctrl.UNS || back.Seq != ctrl.Seq {
		t.Fatalf("ParseAppControl = %+v, want %+v", back, ctrl)
	}
	// 每个位单独置位。
	for _, mask := range []byte{0x80, 0x40, 0x20, 0x10} {
		got := ParseAppControl(mask)
		switch mask {
		case 0x80:
			if !got.FIR || got.FIN || got.CON || got.UNS {
				t.Fatalf("0x80 = %+v", got)
			}
		case 0x40:
			if got.FIR || !got.FIN || got.CON || got.UNS {
				t.Fatalf("0x40 = %+v", got)
			}
		case 0x20:
			if got.FIR || got.FIN || !got.CON || got.UNS {
				t.Fatalf("0x20 = %+v", got)
			}
		case 0x10:
			if got.FIR || got.FIN || got.CON || !got.UNS {
				t.Fatalf("0x10 = %+v", got)
			}
		}
	}
	// Seq 只取低 4 位。
	if got := ParseAppControl(0x1F).Seq; got != 0x0F {
		t.Fatalf("Seq = %#x, want 0xf", got)
	}
}

func TestDecodeAppTruncated(t *testing.T) {
	// 请求（<0x80）：不足 2 字节。
	if _, err := DecodeApp([]byte{0xC0}); err == nil {
		t.Fatal("1-byte request accepted")
	}
	// 响应（>=0x80）：不足 4 字节（没有 IIN 的空间）。
	if _, err := DecodeApp([]byte{0xC0, AppResponse, 0x01}); err == nil {
		t.Fatal("3-byte response accepted")
	}
	// 正常请求：无 IIN，对象从第 2 字节起。
	m, err := DecodeApp([]byte{0xC0, AppRead, 0xAA})
	if err != nil {
		t.Fatal(err)
	}
	if m.IIN != 0 || len(m.Objects) != 1 || m.Objects[0] != 0xAA {
		t.Fatalf("request decode = %+v", m)
	}
}

func TestUnsupportedErrorText(t *testing.T) {
	if got := (&UnsupportedError{Group: 0xEE, Variation: 7}).Error(); got !=
		"dnp3: unsupported object group 238 variation 7" {
		t.Fatalf("Error() = %q", got)
	}
}

// ---------------------------------------------------------------------------
// 对象头解析
// ---------------------------------------------------------------------------

func TestParseObjectsHeaderTruncated(t *testing.T) {
	if _, err := ParseObjects([]byte{GroupBinaryInput, 2}); err == nil {
		t.Fatal("2-byte header accepted")
	}
}

func TestParseObjectsBadPrefixAndQualifier(t *testing.T) {
	// 前缀限定词非法（高半字节 0x09）。
	if _, err := ParseObjects([]byte{GroupBinaryInput, 2, 0x91}); err == nil {
		t.Fatal("illegal prefix qualifier accepted")
	}
	// 范围限定词非法（低半字节 0x09）。
	if _, err := ParseObjects([]byte{GroupBinaryInput, 2, 0x09, 0, 0}); err == nil {
		t.Fatal("illegal range code accepted")
	}
}

func TestParseObjectsTimeGroup(t *testing.T) {
	// 组 50（时间）：All 限定词，按 6 字节切对象。给恰好 12 字节 = 2 个对象。
	var raw []byte
	raw = append(raw, GroupTime, 1, QualAllObjects)
	raw = append(raw, make([]byte, 12)...)
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 0 {
		t.Fatalf("time region produced %d value objects, want 0", len(objs))
	}
}

func TestParseObjectsTimeGroupTruncated(t *testing.T) {
	raw := []byte{GroupTime, 1, QualAllObjects, 1, 2, 3} // 不足 6 字节
	if _, err := ParseObjects(raw); err == nil {
		t.Fatal("truncated time object accepted")
	}
}

func TestParseRequestHeadersExtra(t *testing.T) {
	// READ：类 0 静态 + 类 1 事件，两个 All 限定词头。
	raw := []byte{
		GroupClass, 1, QualAllObjects,
		GroupClass, 2, QualAllObjects,
	}
	hs, err := ParseRequestHeaders(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(hs) != 2 || !hs[0].All || !hs[1].All ||
		hs[0].Group != GroupClass || hs[0].Variation != 1 || hs[1].Variation != 2 {
		t.Fatalf("headers = %+v", hs)
	}
}

func TestParseRequestHeadersTruncated(t *testing.T) {
	if _, err := ParseRequestHeaders([]byte{GroupClass, 1}); err == nil {
		t.Fatal("2-byte header accepted")
	}
}

func TestParseRequestHeadersBadQualifier(t *testing.T) {
	if _, err := ParseRequestHeaders([]byte{GroupClass, 1, 0x91}); err == nil {
		t.Fatal("illegal qualifier accepted")
	}
}

func TestParseRequestHeadersStopComputed(t *testing.T) {
	// StartStop8 + 前缀 0：头 {g,v,0x00,3,5} → start=3 count=3 stop=5。
	hs, err := ParseRequestHeaders([]byte{GroupBinaryInput, 1, QualStartStop8, 3, 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hs) != 1 || hs[0].Start != 3 || hs[0].Count != 3 || hs[0].Stop != 5 || hs[0].All {
		t.Fatalf("header = %+v", hs)
	}
	// StartStop16：同样计算 stop。
	hs, err = ParseRequestHeaders([]byte{GroupBinaryInput, 1, QualStartStop16, 0x10, 0, 0x14, 0})
	if err != nil {
		t.Fatal(err)
	}
	if hs[0].Start != 0x10 || hs[0].Count != 5 || hs[0].Stop != 0x14 {
		t.Fatalf("startstop16 header = %+v", hs[0])
	}
	// StartStop32。
	hs, err = ParseRequestHeaders([]byte{GroupBinaryInput, 1, QualStartStop32,
		2, 0, 0, 0, 4, 0, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	if hs[0].Start != 2 || hs[0].Count != 3 || hs[0].Stop != 4 {
		t.Fatalf("startstop32 header = %+v", hs[0])
	}
}

// TestParseRequestHeadersRangeError 覆盖 consumeRange 在请求头路径上的错误。
func TestParseRequestHeadersRangeError(t *testing.T) {
	// StartStop8 的 stop<start。
	if _, err := ParseRequestHeaders([]byte{GroupBinaryInput, 1, QualStartStop8, 5, 3}); err == nil {
		t.Fatal("stop<start accepted")
	}
	// 范围被截断。
	if _, err := ParseRequestHeaders([]byte{GroupBinaryInput, 1, QualStartStop8, 5}); err == nil {
		t.Fatal("truncated range accepted")
	}
	// 计算 stop 前发生错误时已解析的头不产出。
	hs, err := ParseRequestHeaders([]byte{
		GroupClass, 1, QualAllObjects,
		GroupBinaryInput, 1, QualStartStop8, 5, 3,
	})
	if err == nil || len(hs) != 1 {
		t.Fatalf("partial headers = %+v, err %v", hs, err)
	}
}

// ---------------------------------------------------------------------------
// 范围与索引
// ---------------------------------------------------------------------------

func TestConsumeRangeTruncated(t *testing.T) {
	for _, q := range []byte{QualStartStop8, QualStartStop16, QualStartStop32, QualCount8, QualCount16} {
		if _, _, _, err := consumeRange([]byte{}, &[]int{0}[0], q); err == nil {
			t.Fatalf("qualifier 0x%02X accepted with empty body", q)
		}
	}
}

func TestConsumeRangeInvalidStartStop(t *testing.T) {
	// 每个宽度都给一个 stop<start 的非法范围。
	cases := []struct {
		q    byte
		body []byte
	}{
		{QualStartStop8, []byte{5, 3}},
		{QualStartStop16, []byte{5, 0, 3, 0}},
		{QualStartStop32, []byte{5, 0, 0, 0, 3, 0, 0, 0}},
	}
	for _, c := range cases {
		pos := 0
		if _, _, _, err := consumeRange(c.body, &pos, c.q); err == nil {
			t.Fatalf("qualifier 0x%02X accepted stop<start", c.q)
		}
	}
}

func TestConsumeRangeZeroCount(t *testing.T) {
	for _, q := range []byte{QualCount8, QualCount16} {
		pos := 0
		if _, _, _, err := consumeRange([]byte{0, 0}, &pos, q); err == nil {
			t.Fatalf("qualifier 0x%02X accepted zero count", q)
		}
	}
}

func TestConsumeRangeAll(t *testing.T) {
	pos := 0
	start, count, all, err := consumeRange(nil, &pos, QualAllObjects)
	if err != nil || !all || count != -1 || start != 0 || pos != 0 {
		t.Fatalf("All = %d %d %v %v (pos %d)", start, count, all, err, pos)
	}
}

// TestConsumeRangeValid 覆盖 16/32 位范围的合法返回（stop>=start）。
func TestConsumeRangeValid(t *testing.T) {
	pos := 0
	body := []byte{0x10, 0x00, 0x14, 0x00} // 16..20
	start, count, all, err := consumeRange(body, &pos, QualStartStop16)
	if err != nil || all || start != 0x10 || count != 5 || pos != 4 {
		t.Fatalf("16-bit range = %d %d %v %v (pos %d)", start, count, all, err, pos)
	}
	pos = 0
	body = append(binary.LittleEndian.AppendUint32(nil, 100), binary.LittleEndian.AppendUint32(nil, 103)...)
	start, count, all, err = consumeRange(body, &pos, QualStartStop32)
	if err != nil || all || start != 100 || count != 4 || pos != 8 {
		t.Fatalf("32-bit range = %d %d %v %v (pos %d)", start, count, all, err, pos)
	}
}

func TestConsumeRangeUnsupportedCode(t *testing.T) {
	pos := 0
	if _, _, _, err := consumeRange(nil, &pos, 0x09); err == nil {
		t.Fatal("range code 0x09 accepted")
	}
}

func TestConsumeIndex(t *testing.T) {
	pos := 0
	idx, err := consumeIndex([]byte{0xAB}, &pos, 1)
	if err != nil || idx != 0xAB || pos != 1 {
		t.Fatalf("1-byte = %d %v (pos %d)", idx, err, pos)
	}
	pos = 0
	idx, err = consumeIndex([]byte{0x34, 0x12}, &pos, 2)
	if err != nil || idx != 0x1234 || pos != 2 {
		t.Fatalf("2-byte = %#x %v (pos %d)", idx, err, pos)
	}
	pos = 0
	idx, err = consumeIndex([]byte{0x78, 0x56, 0x34, 0x12}, &pos, 4)
	if err != nil || idx != 0x12345678 || pos != 4 {
		t.Fatalf("4-byte = %#x %v (pos %d)", idx, err, pos)
	}
	if _, err := consumeIndex([]byte{0}, &pos, 3); err == nil {
		t.Fatal("3-byte prefix accepted")
	}
	if _, err := consumeIndex([]byte{0}, &pos, 8); err == nil {
		t.Fatal("8-byte prefix accepted")
	}
	// size 不被 1/2/4 覆盖、且缓冲区足够长时要报「不支持的宽度」，而不是截断。
	pos = 0
	if _, err := consumeIndex([]byte{1, 2, 3, 4}, &pos, 3); err == nil {
		t.Fatal("unsupported 3-byte prefix (with enough bytes) accepted")
	}
	// 截断：缓冲区不够。
	p := []byte{1}
	if _, err := consumeIndex(p, &pos, 2); err == nil {
		t.Fatal("truncated index accepted")
	}
}

// ---------------------------------------------------------------------------
// 位布局与位值
// ---------------------------------------------------------------------------

func TestBitLayoutUnsupported(t *testing.T) {
	for _, gv := range [][2]byte{
		{GroupBinaryInput, 3}, {GroupBinaryEvent, 4},
		{GroupAnalogInput, 1}, {GroupClass, 1},
	} {
		if _, _, err := bitLayout(gv[0], gv[1]); err == nil {
			t.Fatalf("bitLayout(%d,%d) accepted", gv[0], gv[1])
		}
	}
}

func TestBitLayoutAllSupported(t *testing.T) {
	cases := []struct {
		g, v     byte
		flags    bool
		timeKind int
	}{
		{GroupBinaryInput, 1, false, 0},
		{GroupBinaryInput, 2, true, 0},
		{GroupDoubleBitInput, 1, false, 0},
		{GroupDoubleBitInput, 2, true, 0},
		{GroupBinaryOutput, 1, false, 0},
		{GroupBinaryEvent, 1, true, 0},
		{GroupBinaryEvent, 2, true, 6},
		{GroupBinaryEvent, 3, true, 2},
		{GroupDoubleBitEvent, 2, true, 6},
		{GroupBinaryOutputEvent, 1, true, 0},
		{GroupBinaryOutputEvent, 2, true, 6},
	}
	for _, c := range cases {
		flags, timeKind, err := bitLayout(c.g, c.v)
		if err != nil || flags != c.flags || timeKind != c.timeKind {
			t.Fatalf("bitLayout(%d,%d) = %v %d %v", c.g, c.v, flags, timeKind, err)
		}
	}
}

func TestBitValueGroups(t *testing.T) {
	// 双点量：bit7-6 原样取出（0..3）。
	if got := bitValue(GroupDoubleBitInput, 0x80); got != uint64(2) {
		t.Fatalf("double-bit value = %v", got)
	}
	// 二进制量：只看 bit7。
	if got := bitValue(GroupBinaryInput, 0x80); got != true {
		t.Fatalf("binary value = %v", got)
	}
	if got := bitValue(GroupBinaryInput, 0x00); got != false {
		t.Fatalf("binary value = %v", got)
	}
}

// ---------------------------------------------------------------------------
// parseBits
// ---------------------------------------------------------------------------

// TestParseBitsEventWithPrefix 用前缀限定词逐点解析二进制事件（带时标）。
//
// 注意 QualIndex8=0x17 的低半字节是 QualCount8：ParseObjects 先让 consumeRange
// 读一个「数量」字节（这里恒为 1），再进 parseBits 逐点读「索引+flags+时标」。
func TestParseBitsEventWithPrefix(t *testing.T) {
	ts := time.UnixMilli(1700000000123).UTC()
	var raw []byte
	raw = append(raw, GroupBinaryEvent, 2, QualIndex8)
	raw = append(raw, 1)         // consumeRange 的数量
	raw = append(raw, 3)         // 索引 3
	raw = append(raw, FlagState) // flags：bit7 置位 → 值为 true
	raw = append(raw, EncodeTime48(ts)...)
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 || objs[0].Index != 3 || !objs[0].HasFlags ||
		objs[0].Value != true || !objs[0].HasTime || !objs[0].When.Equal(ts) {
		t.Fatalf("event = %+v", objs[0])
	}
}

// TestParseBitsEventRelativeTime 相对时标事件（变体 3）：flags + 2 字节相对时。
func TestParseBitsEventRelativeTime(t *testing.T) {
	var raw []byte
	raw = append(raw, GroupBinaryEvent, 3, QualIndex8)
	raw = append(raw, 1)                         // consumeRange 的数量
	raw = append(raw, 7, FlagOnline, 0xE8, 0x03) // 索引 7 + 相对时 1000
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 || !objs[0].HasRel || objs[0].Relative != 1000 {
		t.Fatalf("relative event = %+v", objs[0])
	}
}

// TestParseBitsPrefixTruncations 覆盖前缀分支的逐类截断与拒绝。
func TestParseBitsPrefixTruncations(t *testing.T) {
	cases := [][]byte{
		// 变体 2 事件带前缀但无品质位。
		{GroupBinaryEvent, 2, QualIndex8, 1, 3},
		// 索引前缀被截断（数量在、索引缺）。
		{GroupBinaryEvent, 2, QualIndex8, 1},
		// flags 被截断。
		{GroupBinaryEvent, 2, QualIndex8, 1, 3, FlagOnline},
		// 绝对时标被截断（只给 3 字节）。
		{GroupBinaryEvent, 2, QualIndex8, 1, 3, FlagOnline, 1, 2, 3},
		// 相对时标被截断（只给 1 字节）。
		{GroupBinaryEvent, 3, QualIndex8, 1, 3, FlagOnline, 0xE8},
	}
	for _, c := range cases {
		if _, err := ParseObjects(c); err == nil {
			t.Fatalf("% X accepted", c)
		}
	}
}

// TestParseBitsLayoutErrors 覆盖 parseBits 里 bitLayout 报错与「带前缀但不带
// 品质位」的拒绝。
func TestParseBitsLayoutErrors(t *testing.T) {
	// 组 1 变体 3：bitLayout 不认识 → 不支持。
	if _, err := ParseObjects([]byte{GroupBinaryInput, 3, QualAllObjects, 0}); err == nil {
		t.Fatal("unsupported bit variation accepted")
	}
	// 组 1 变体 1（纯位图，无品质位）却带索引前缀 → 明确拒绝，而不是猜布局。
	if _, err := ParseObjects([]byte{GroupBinaryInput, 1, QualIndex8, 1, 0, 0x01}); err == nil {
		t.Fatal("indexed bitmap accepted")
	}
}

// TestParseBitsPackedVariants 覆盖无前缀的打包位图：静态量逐点、双点量 2 位。
func TestParseBitsPackedVariants(t *testing.T) {
	// 组 1 变体 2：3 个点各一个 flags 字节（All 限定词）。
	var flags []byte
	flags = append(flags, GroupBinaryInput, 2, QualAllObjects)
	flags = append(flags, 0x81, 0x00, 0x80)
	objs, err := ParseObjects(flags)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 3 || objs[0].Value != true || objs[1].Value != false ||
		objs[2].Value != true {
		t.Fatalf("packed flags = %+v", objs)
	}

	// 组 3 变体 1：双点量 2 位/点，2 字节放 8 个点。
	var packed []byte
	packed = append(packed, GroupDoubleBitInput, 1, QualAllObjects)
	packed = append(packed, 0xE4, 0x1B)
	objs, err = ParseObjects(packed)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 8 {
		t.Fatalf("double-bit packed = %d objects, want 8", len(objs))
	}
}

// TestParseBitsPackedRejections 无前缀事件与打包位截断。
func TestParseBitsPackedRejections(t *testing.T) {
	// 带时标的事件不允许无前缀写法。
	if _, err := ParseObjects([]byte{GroupBinaryEvent, 2, QualAllObjects, 0x81}); err == nil {
		t.Fatal("prefixless timed event accepted")
	}
	// 打包 flags 被截断：Count8 声明 5 点，只给 3 字节。
	if _, err := ParseObjects([]byte{GroupBinaryInput, 2, QualCount8, 5, 1, 2, 3}); err == nil {
		t.Fatal("truncated packed flags accepted")
	}
	// 双点量打包位被截断：Count8 声明 9 点（需 3 字节），只给 1 字节。
	if _, err := ParseObjects([]byte{GroupDoubleBitInput, 1, QualCount8, 9, 0xE4}); err == nil {
		t.Fatal("truncated double-bit packed accepted")
	}
}

// TestParseBitsAllCountUnknown 覆盖 all 分支 count<0 的兜底（flags 变体且
// 剩余字节算出的点数恰好为 0 时，count=rem 不会 <0；这里直接验证 count<0
// 不可达，仅确保空对象区不产出对象）。
func TestParseBitsEmpty(t *testing.T) {
	// 组 1 变体 1、All：rem=0 → count=0 → 无对象。
	objs, err := ParseObjects([]byte{GroupBinaryInput, 1, QualAllObjects})
	if err != nil || len(objs) != 0 {
		t.Fatalf("empty packed = %d %v", len(objs), err)
	}
}

// ---------------------------------------------------------------------------
// numericSpecOf
// ---------------------------------------------------------------------------

func TestNumericSpecOfAll(t *testing.T) {
	type want struct {
		size  int
		flags bool
		kind  byte
		time  bool
		cmd   bool
	}
	cases := []struct {
		g, v byte
		w    want
	}{
		{GroupCounter, 1, want{5, true, 'u', false, false}},
		{GroupCounter, 2, want{3, true, 'U', false, false}},
		{GroupCounter, 5, want{4, false, 'u', false, false}},
		{GroupCounter, 6, want{2, false, 'U', false, false}},
		{GroupCounterEvent, 1, want{5, true, 'u', false, false}},
		{GroupCounterEvent, 2, want{3, true, 'U', false, false}},
		{GroupCounterEvent, 5, want{11, true, 'u', true, false}},
		{GroupCounterEvent, 6, want{9, true, 'U', true, false}},
		{GroupFrozenCounter, 1, want{5, true, 'u', false, false}},
		{GroupFrozenCounter, 9, want{4, false, 'u', false, false}},
		{GroupFrozenCounter, 10, want{2, false, 'U', false, false}},
		{GroupFrozenCounterEvent, 1, want{5, true, 'u', false, false}},
		{GroupFrozenCounterEvent, 2, want{3, true, 'U', false, false}},
		{GroupFrozenCounterEvent, 5, want{11, true, 'u', true, false}},
		{GroupFrozenCounterEvent, 6, want{9, true, 'U', true, false}},
		{GroupAnalogInput, 1, want{5, true, 'i', false, false}},
		{GroupAnalogInput, 3, want{4, false, 'i', false, false}},
		{GroupAnalogInput, 4, want{2, false, 'I', false, false}},
		{GroupAnalogInput, 5, want{5, true, 'f', false, false}},
		{GroupAnalogInput, 6, want{9, true, 'd', false, false}},
		{GroupAnalogOutput, 1, want{5, true, 'i', false, false}},
		{GroupAnalogOutput, 2, want{3, true, 'I', false, false}},
		{GroupAnalogOutput, 3, want{5, true, 'f', false, false}},
		{GroupAnalogOutput, 4, want{9, true, 'd', false, false}},
		{GroupAnalogEvent, 1, want{5, true, 'i', false, false}},
		{GroupAnalogEvent, 2, want{3, true, 'I', false, false}},
		{GroupAnalogEvent, 3, want{11, true, 'i', true, false}},
		{GroupAnalogEvent, 4, want{9, true, 'I', true, false}},
		{GroupAnalogEvent, 5, want{5, true, 'f', false, false}},
		{GroupAnalogEvent, 6, want{9, true, 'd', false, false}},
		{GroupAnalogEvent, 7, want{11, true, 'f', true, false}},
		{GroupAnalogEvent, 8, want{15, true, 'd', true, false}},
		{GroupAnalogOutputBlock, 1, want{5, false, 'i', false, true}},
		{GroupAnalogOutputBlock, 2, want{3, false, 'I', false, true}},
		{GroupAnalogOutputBlock, 3, want{5, false, 'f', false, true}},
		{GroupAnalogOutputBlock, 4, want{9, false, 'd', false, true}},
		{GroupCROB, 1, want{11, false, 'c', false, false}},
	}
	for _, c := range cases {
		spec, ok := numericSpecOf(c.g, c.v)
		if !ok {
			t.Fatalf("numericSpecOf(%d,%d) = not ok", c.g, c.v)
		}
		if spec.size != c.w.size || spec.flags != c.w.flags || spec.kind != c.w.kind ||
			spec.time != c.w.time || spec.cmdStatus != c.w.cmd {
			t.Fatalf("numericSpecOf(%d,%d) = %+v, want %+v", c.g, c.v, spec, c.w)
		}
	}
	// 不支持的组/变体。
	for _, gv := range [][2]byte{
		{GroupCounter, 3}, {GroupCounterEvent, 7}, {GroupFrozenCounter, 3},
		{GroupFrozenCounterEvent, 7}, {GroupAnalogInput, 7},
		{GroupAnalogOutput, 5}, {GroupAnalogEvent, 9}, {GroupAnalogOutputBlock, 5},
		{GroupCROB, 2}, {GroupClass, 1},
	} {
		if _, ok := numericSpecOf(gv[0], gv[1]); ok {
			t.Fatalf("numericSpecOf(%d,%d) should be unsupported", gv[0], gv[1])
		}
	}
}

// ---------------------------------------------------------------------------
// 数值对象解析
// ---------------------------------------------------------------------------

// analogInputV1 组 30 变体 1（int32 + flags）的字节构造器。
//
// 用 QualIndex8（0x17）：ParseObjects 先让 consumeRange 读一个「数量」字节
// （这里恒为 1），再进 parseNumericGroup 逐点读「索引前缀 + flags + int32」。
func analogInputV1(idx byte, flags byte, value int32) []byte {
	var b []byte
	b = append(b, GroupAnalogInput, 1, QualIndex8, 1, idx)
	b = append(b, flags)
	b = binary.LittleEndian.AppendUint32(b, uint32(value))
	return b
}

func TestParseNumericKinds(t *testing.T) {
	// int32
	objs, err := ParseObjects(analogInputV1(1, FlagOnline, -2))
	if err != nil {
		t.Fatal(err)
	}
	if objs[0].Value != int64(-2) || !objs[0].HasFlags {
		t.Fatalf("int32 = %+v", objs[0])
	}
	// uint32（组 20 变体 5，无品质）
	var u []byte
	u = append(u, GroupCounter, 5, QualIndex8, 1, 2)
	u = binary.LittleEndian.AppendUint32(u, 4000000000)
	objs, err = ParseObjects(u)
	if err != nil {
		t.Fatal(err)
	}
	if objs[0].Value != uint64(4000000000) {
		t.Fatalf("uint32 = %+v", objs[0])
	}
	// int16（组 30 变体 2）
	var i16 []byte
	i16 = append(i16, GroupAnalogInput, 2, QualIndex8, 1, 3, FlagOnline)
	i16 = binary.LittleEndian.AppendUint16(i16, 0xFFFE) // -2
	objs, err = ParseObjects(i16)
	if err != nil {
		t.Fatal(err)
	}
	if objs[0].Value != int64(-2) {
		t.Fatalf("int16 = %+v", objs[0])
	}
	// uint16（组 20 变体 6）
	var u16 []byte
	u16 = append(u16, GroupCounter, 6, QualIndex8, 1, 4)
	u16 = binary.LittleEndian.AppendUint16(u16, 65535)
	objs, err = ParseObjects(u16)
	if err != nil {
		t.Fatal(err)
	}
	if objs[0].Value != uint64(65535) {
		t.Fatalf("uint16 = %+v", objs[0])
	}
	// float32（组 30 变体 5）
	var f32 []byte
	f32 = append(f32, GroupAnalogInput, 5, QualIndex8, 1, 5, FlagOnline)
	f32 = binary.LittleEndian.AppendUint32(f32, math.Float32bits(float32(1.5)))
	objs, err = ParseObjects(f32)
	if err != nil {
		t.Fatal(err)
	}
	if objs[0].Value != 1.5 {
		t.Fatalf("float32 = %+v", objs[0])
	}
	// float64（组 30 变体 6）
	var f64 []byte
	f64 = append(f64, GroupAnalogInput, 6, QualIndex8, 1, 6, FlagOnline)
	f64 = binary.LittleEndian.AppendUint64(f64, math.Float64bits(2.5))
	objs, err = ParseObjects(f64)
	if err != nil {
		t.Fatal(err)
	}
	if objs[0].Value != 2.5 {
		t.Fatalf("float64 = %+v", objs[0])
	}
}

func TestParseNumericTimed(t *testing.T) {
	ts := time.UnixMilli(1700000000456).UTC()
	// 组 32 变体 3：int32 + flags + 6 字节时标（11 字节）。
	var raw []byte
	raw = append(raw, GroupAnalogEvent, 3, QualIndex8, 1, 9)
	raw = append(raw, FlagOnline)
	raw = binary.LittleEndian.AppendUint32(raw, 1234)
	raw = append(raw, EncodeTime48(ts)...)
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 || objs[0].Value != int64(1234) || !objs[0].HasTime ||
		!objs[0].When.Equal(ts) {
		t.Fatalf("timed analog = %+v", objs[0])
	}
}

func TestParseNumericCmdStatus(t *testing.T) {
	// 组 41 变体 3：float32 + CommandStatus。用 AnalogOutputObjects 构造。
	raw, err := AnalogOutputObjects(11, 3, 4.0)
	if err != nil {
		t.Fatal(err)
	}
	// 把状态字节改成 5（从站拒绝）。
	raw[len(raw)-1] = 5
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !objs[0].HasCmdStatus || objs[0].CmdStatus != 5 || objs[0].Value != 4.0 {
		t.Fatalf("cmd status = %+v", objs[0])
	}
}

func TestParseNumericUnsupported(t *testing.T) {
	// 组 20 变体 3 未定义 → UnsupportedError。用 All 限定词（无需数量字节）。
	if _, err := ParseObjects([]byte{GroupCounter, 3, QualAllObjects}); err == nil {
		t.Fatal("unsupported numeric accepted")
	}
}

func TestParseNumericTruncations(t *testing.T) {
	cases := [][]byte{
		// 组 30 变体 1（int32+flags=5 字节）声明 1 点但值体不足。
		{GroupAnalogInput, 1, QualIndex8, 1, 1, FlagOnline},
		// 组 32 变体 3（int32+flags+时标=11 字节）时标被截断。
		{GroupAnalogEvent, 3, QualIndex8, 1, 1, FlagOnline, 0x01, 0x02, 0x03, 0x04},
		// 前缀分支：数量声明 1 点但完全没有索引字节 → consumeIndex 截断。
		{GroupCounter, 5, QualIndex8, 1},
		// 前缀分支：索引在、值不足。
		{GroupCounter, 5, QualIndex8, 1, 0},
	}
	for _, c := range cases {
		if _, err := ParseObjects(c); err == nil {
			t.Fatalf("% X accepted", c)
		}
	}
}

// TestParseNumericCountAndAll 覆盖 Count 限定词与 All 限定词的数值解析路径。
func TestParseNumericCountAndAll(t *testing.T) {
	// Count8：组 20 变体 5（4 字节无品质），count=2。
	var raw []byte
	raw = append(raw, GroupCounter, 5, QualCount8, 2)
	raw = binary.LittleEndian.AppendUint32(raw, 10)
	raw = binary.LittleEndian.AppendUint32(raw, 20)
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 2 || objs[0].Value != uint64(10) ||
		objs[1].Value != uint64(20) || objs[0].Index != 0 {
		t.Fatalf("count8 = %+v", objs)
	}
	// All：组 20 变体 6（2 字节无品质），4 字节 = 2 个点。
	var all []byte
	all = append(all, GroupCounter, 6, QualAllObjects)
	all = binary.LittleEndian.AppendUint16(all, 1)
	all = binary.LittleEndian.AppendUint16(all, 2)
	objs, err = ParseObjects(all)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 2 || objs[0].Value != uint64(1) {
		t.Fatalf("all = %+v", objs)
	}
}

// TestParseNumericCountZero 覆盖 Count 限定词 count=0 的拒绝。
func TestParseNumericCountZero(t *testing.T) {
	if _, err := ParseObjects([]byte{GroupCounter, 5, QualCount8, 0}); err == nil {
		t.Fatal("zero count accepted")
	}
}

// ---------------------------------------------------------------------------
// skipFixed / decodeTime48
// ---------------------------------------------------------------------------

func TestSkipFixedTimeObjects(t *testing.T) {
	// 组 50（6 字节）：Count8 指定 2 个时间对象。
	var raw []byte
	raw = append(raw, GroupTime, 1, QualCount8, 2)
	raw = append(raw, make([]byte, 12)...)
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	// skipFixed 不产出对象，但后续若有对象头才会被解析；这里只是消耗字节。
	if len(objs) != 0 {
		t.Fatalf("time-only region produced %d objects", len(objs))
	}
	// 组 52（2 字节）：All 限定词，6 字节 = 3 个延迟对象。
	var delay []byte
	delay = append(delay, GroupTimeDelay, 1, QualAllObjects)
	delay = append(delay, make([]byte, 6)...)
	if _, err := ParseObjects(delay); err != nil {
		t.Fatalf("time delay: %v", err)
	}
}

func TestSkipFixedTruncation(t *testing.T) {
	// 时间对象被截断（声明 2 个只给 3 字节）。
	if _, err := ParseObjects([]byte{GroupTime, 1, QualCount8, 2, 1, 2, 3}); err == nil {
		t.Fatal("truncated time accepted")
	}
	// 组 51（CTO，6 字节）同样按 6 字节切并校验截断。
	if _, err := ParseObjects([]byte{GroupTimeCTO, 1, QualCount8, 1, 1, 2}); err == nil {
		t.Fatal("truncated CTO time accepted")
	}
	// 组 52（延迟，2 字节）正常消耗。
	if _, err := ParseObjects([]byte{GroupTimeDelay, 1, QualCount8, 2, 1, 2, 3, 4}); err != nil {
		t.Fatalf("time delay: %v", err)
	}
}

func TestDecodeTime48(t *testing.T) {
	ts := time.UnixMilli(1700000000123).UTC()
	b := EncodeTime48(ts)
	if len(b) != 6 {
		t.Fatalf("EncodeTime48 len = %d", len(b))
	}
	if got := decodeTime48(b); !got.Equal(ts) {
		t.Fatalf("decodeTime48 = %v, want %v", got, ts)
	}
	// 短输入：返回零值时间（不 panic）。
	if got := decodeTime48([]byte{1, 2, 3}); !got.IsZero() {
		t.Fatalf("short decodeTime48 = %v, want zero", got)
	}
}

func TestDecodeTime48LittleEndian(t *testing.T) {
	// 48 位小端：最高字节只占 1 bit。
	b := []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x01}
	got := decodeTime48(b)
	if got.UnixMilli() != 0x1FFFFFFFFFF {
		t.Fatalf("48-bit LE = %d", got.UnixMilli())
	}
}

// ---------------------------------------------------------------------------
// 构造辅助
// ---------------------------------------------------------------------------

func TestEncodeHeaderAllQualifiers(t *testing.T) {
	h, err := EncodeHeader(GroupBinaryInput, 1, QualStartStop8, 3, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !bytesEqual(h, []byte{GroupBinaryInput, 1, QualStartStop8, 3, 7}) {
		t.Fatalf("start-stop8 = % X", h)
	}
	h, err = EncodeHeader(GroupBinaryInput, 1, QualStartStop16, 0x1234, 0x5678)
	if err != nil {
		t.Fatal(err)
	}
	if h[3] != 0x34 || h[4] != 0x12 || h[5] != 0x78 || h[6] != 0x56 {
		t.Fatalf("start-stop16 = % X", h)
	}
	h, err = EncodeHeader(GroupBinaryInput, 1, QualStartStop32, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(h[3:]) != 1 || binary.LittleEndian.Uint32(h[7:]) != 2 {
		t.Fatalf("start-stop32 = % X", h)
	}
	// All：忽略 start/stop。
	h, err = EncodeHeader(GroupClass, 1, QualAllObjects, 99, 99)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 3 {
		t.Fatalf("all = % X", h)
	}
	// Count 型：stop 承载数量。
	h, err = EncodeHeader(GroupBinaryInput, 1, QualCount8, 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	if h[3] != 5 {
		t.Fatalf("count8 = % X", h)
	}
	h, err = EncodeHeader(GroupBinaryInput, 1, QualCount16, 0, 0x1234)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(h[3:]) != 0x1234 {
		t.Fatalf("count16 = % X", h)
	}
}

func TestEncodeHeaderRangeOverflow(t *testing.T) {
	if _, err := EncodeHeader(GroupBinaryInput, 1, QualStartStop8, 0x100, 0); err == nil {
		t.Fatal("8-bit start overflow accepted")
	}
	if _, err := EncodeHeader(GroupBinaryInput, 1, QualStartStop8, 0, 0x100); err == nil {
		t.Fatal("8-bit stop overflow accepted")
	}
	if _, err := EncodeHeader(GroupBinaryInput, 1, QualStartStop16, 0x10000, 0); err == nil {
		t.Fatal("16-bit start overflow accepted")
	}
	if _, err := EncodeHeader(GroupBinaryInput, 1, QualStartStop16, 0, 0x10000); err == nil {
		t.Fatal("16-bit stop overflow accepted")
	}
	if _, err := EncodeHeader(GroupBinaryInput, 1, QualCount8, 0, 0x100); err == nil {
		t.Fatal("count8 overflow accepted")
	}
	if _, err := EncodeHeader(GroupBinaryInput, 1, QualCount16, 0, 0x10000); err == nil {
		t.Fatal("count16 overflow accepted")
	}
	// 32 位范围无溢出检查。
	if _, err := EncodeHeader(GroupBinaryInput, 1, QualStartStop32, 0xFFFFFFFF, 0xFFFFFFFF); err != nil {
		t.Fatalf("32-bit range rejected: %v", err)
	}
	// 不支持的限定词。
	if _, err := EncodeHeader(GroupBinaryInput, 1, 0x09, 0, 0); err == nil {
		t.Fatal("unsupported qualifier accepted")
	}
}

func TestClassObjects(t *testing.T) {
	got, err := ClassObjects(0, 1, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		GroupClass, 1, QualAllObjects,
		GroupClass, 2, QualAllObjects,
		GroupClass, 3, QualAllObjects,
		GroupClass, 4, QualAllObjects,
	}
	if !bytesEqual(got, want) {
		t.Fatalf("ClassObjects = % X, want % X", got, want)
	}
	if _, err := ClassObjects(4); err == nil {
		t.Fatal("class 4 accepted")
	}
}

func TestCROBObjectsRoundTrip(t *testing.T) {
	raw, err := CROBObjects(42, CROBPulseOn, 3, 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	// 金字节：组 12 / 变体 1 / QualIndex8 / count=1 / 索引 42 / code / count /
	// onTime(4, LE) / offTime(4, LE) / status(0)。code 与 count 是协议常量，
	// 硬编码在此以钉住 CROBPulseOn==0x01，避免「改常量、测试跟着改」的自证。
	want := []byte{GroupCROB, 1, QualIndex8, 1, 42, 0x01, 3,
		0xE8, 0x03, 0x00, 0x00, 0xD0, 0x07, 0x00, 0x00, 0x00}
	if !bytesEqual(raw, want) {
		t.Fatalf("CROBObjects = % X\nwant         % X", raw, want)
	}
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 || objs[0].Index != 42 {
		t.Fatalf("crob = %+v", objs[0])
	}
	c, ok := objs[0].Value.(CROB)
	if !ok || c.Code != CROBPulseOn || c.Count != 3 ||
		c.OnTime != 1000 || c.OffTime != 2000 || !c.Success() {
		t.Fatalf("crob value = %#v", objs[0].Value)
	}
	// Status 非零：Success() 为 false。
	raw[len(raw)-1] = 1
	objs, _ = ParseObjects(raw)
	c = objs[0].Value.(CROB)
	if c.Success() {
		t.Fatal("non-zero status reported success")
	}
}

// TestCROBControlCodes 钉住四个 CROB 控制码的协议取值（IEEE 1815 对象库）。
// 用字面量断言，避免「改常量、测试跟着改」的等价变异。
func TestCROBControlCodes(t *testing.T) {
	for _, c := range []struct {
		got  byte
		want byte
		name string
	}{
		{CROBPulseOn, 0x01, "PulseOn"},
		{CROBPulseOff, 0x02, "PulseOff"},
		{CROBLatchOn, 0x03, "LatchOn"},
		{CROBLatchOff, 0x04, "LatchOff"},
	} {
		if c.got != c.want {
			t.Fatalf("%s = %#x, want %#x", c.name, c.got, c.want)
		}
	}
}

func TestCROBObjectsIndexSizes(t *testing.T) {
	for idx, q := range map[uint32]byte{
		1: QualIndex8, 0xFF: QualIndex8,
		0x100: QualIndex16, 0xFFFF: QualIndex16,
		0x10000: QualIndex32, 0x123456: QualIndex32,
	} {
		raw, err := CROBObjects(idx, CROBLatchOn, 1, 0, 0)
		if err != nil {
			t.Fatalf("index %d: %v", idx, err)
		}
		if raw[2] != q {
			t.Fatalf("index %d qualifier = %#x, want %#x", idx, raw[2], q)
		}
	}
}

func TestAnalogOutputObjects(t *testing.T) {
	cases := []struct {
		v     byte
		value float64
	}{
		{1, -3}, {2, 7}, {3, 1.25}, {4, -2.5},
	}
	for _, c := range cases {
		raw, err := AnalogOutputObjects(9, c.v, c.value)
		if err != nil {
			t.Fatalf("variation %d: %v", c.v, err)
		}
		objs, err := ParseObjects(raw)
		if err != nil {
			t.Fatalf("variation %d parse: %v", c.v, err)
		}
		if len(objs) != 1 || objs[0].Index != 9 || !objs[0].HasCmdStatus ||
			objs[0].CmdStatus != 0 {
			t.Fatalf("variation %d = %+v", c.v, objs[0])
		}
		// 值类型随变体不同：v1/v2 是整型，v3/v4 是浮点。按变体取回数值再比。
		var got float64
		switch vv := objs[0].Value.(type) {
		case int64:
			got = float64(vv)
		case float64:
			got = vv
		default:
			t.Fatalf("variation %d value type %T", c.v, objs[0].Value)
		}
		if got != c.value {
			t.Fatalf("variation %d value = %v, want %v", c.v, got, c.value)
		}
	}
}

func TestAnalogOutputObjectsRejects(t *testing.T) {
	if _, err := AnalogOutputObjects(1, 0, 1); err == nil {
		t.Fatal("variation 0 accepted")
	}
	if _, err := AnalogOutputObjects(1, 5, 1); err == nil {
		t.Fatal("variation 5 accepted")
	}
}

func TestCROBObjects32BitIndex(t *testing.T) {
	const big = uint32(0x123456)
	raw, err := CROBObjects(big, CROBLatchOn, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if raw[2] != QualIndex32 {
		t.Fatalf("qualifier = %#x", raw[2])
	}
	objs, err := ParseObjects(raw)
	if err != nil {
		t.Fatal(err)
	}
	if objs[0].Index != big {
		t.Fatalf("index = %d, want %d", objs[0].Index, big)
	}
}

// ---------------------------------------------------------------------------
// 测试辅助
// ---------------------------------------------------------------------------

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
