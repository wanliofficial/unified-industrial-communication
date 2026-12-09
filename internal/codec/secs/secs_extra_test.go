package secscodec

// 本文件补齐 secs.go / messages.go 的边角分支：S1F4 纯值列表（EncodeValueReply /
// DecodeValueReply 此前 0% 覆盖）、S2F14/S1F12/S1F14/S6F11/S5F1 解码的各类拒绝、
// itemUint 的 U8 溢出与有符号负值、EncodeItem 的 nil 与 L 子项编码失败、decodeLen
// 的 1 字节长度不完整与非法字节数、Item.F4 的格式不符、以及帧层 Encode 控制消息
// 带载荷、Decode/FrameDataLen/ParseFrame 的长度护栏与 ParseFrame 的错误传播。
//
// 注：Decode 的 `payloadLen < 0` 与 ParseFrame 的 `total < 4` 两处子分支在 64 位
// 平台不可达（长度前缀含 10 字节头，int 为 64 位时 int(uint32)-10 不会为负；
// 4+int(uint32) 也不会 < 4——仅 32 位平台 int(n) 溢出时才可能），见 CHANGELOG。

import (
	"strings"
	"testing"
)

// mustEnc 把一个数据项编成 SECS-II 字节，测试里用来喂解码函数。
func mustEnc(t *testing.T, it *Item) []byte {
	t.Helper()
	b, err := EncodeItem(it)
	if err != nil {
		t.Fatalf("EncodeItem: %v", err)
	}
	return b
}

// putLen32 写 4 字节大端长度前缀。
func putLen32(b []byte, n uint32) {
	b[0] = byte(n >> 24)
	b[1] = byte(n >> 16)
	b[2] = byte(n >> 8)
	b[3] = byte(n)
}

// ---------------------------------------------------------------------------
// S1F4：纯值列表
// ---------------------------------------------------------------------------

func TestEncodeValueReplyEdges(t *testing.T) {
	// nil 值：按位置配对的前提是每一项都在。
	if _, err := EncodeValueReply([]*Item{nil}); err == nil {
		t.Fatal("nil value must error")
	}
	// 非法格式的子项：EncodeItem 失败必须上抛。
	if _, err := EncodeValueReply([]*Item{{Format: Format(15)}}); err == nil {
		t.Fatal("bad format value must error")
	}
	// 正常往返：S1F4 不回显 SVID，只有值。
	b, err := EncodeValueReply([]*Item{Int(FormatU4, 7), ASCII("x")})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, err := DecodeValueReply(b)
	if err != nil || len(got) != 2 {
		t.Fatalf("decode = %d items err=%v", len(got), err)
	}
	if v, _ := got[0].U4(); v != 7 {
		t.Fatalf("got[0] = %d, want 7", v)
	}
}

func TestDecodeValueReplyEdges(t *testing.T) {
	if _, err := DecodeValueReply(nil); err == nil {
		t.Fatal("empty body must error")
	}
	// 顶层不是 L：S1F4 应答体必须是 L,n。
	if _, err := DecodeValueReply(mustEnc(t, Int(FormatU4, 1))); err == nil {
		t.Fatal("non-list body must error")
	}
}

// ---------------------------------------------------------------------------
// S2F14 / S1F12 解码拒绝
// ---------------------------------------------------------------------------

func TestDecodeStatusReplyEdges(t *testing.T) {
	// 顶层不是 L。
	if _, err := DecodeStatusReply(mustEnc(t, Int(FormatU4, 1))); err == nil {
		t.Fatal("non-list body must error")
	}
	// 项为 L,2 但编号不是整数：must error（不能按位置硬猜）。
	bad := List(List(ASCII("id"), Int(FormatU4, 5)))
	if _, err := DecodeStatusReply(mustEnc(t, bad)); err == nil {
		t.Fatal("non-integer id must error")
	}
}

func TestDecodeStatusNameReplyEdges(t *testing.T) {
	if _, err := DecodeStatusNameReply(nil); err == nil {
		t.Fatal("empty body must error")
	}
	if _, err := DecodeStatusNameReply(mustEnc(t, Int(FormatU4, 1))); err == nil {
		t.Fatal("non-list body must error")
	}
	// 子项是 L,3 但编号不是整数。
	bad := List(List(ASCII("id"), ASCII("n"), ASCII("u")))
	if _, err := DecodeStatusNameReply(mustEnc(t, bad)); err == nil {
		t.Fatal("non-integer id must error")
	}
}

// ---------------------------------------------------------------------------
// S1F14 建立通信：COMMACK 解析错误
// ---------------------------------------------------------------------------

func TestDecodeCommAckCodeDecodeErr(t *testing.T) {
	if _, err := DecodeCommAckCode(nil); err == nil {
		t.Fatal("empty body must error")
	}
}

// ---------------------------------------------------------------------------
// S6F11 事件报告：各层拒绝
// ---------------------------------------------------------------------------

func TestDecodeEventReportEdges(t *testing.T) {
	if _, err := DecodeEventReport(nil); err == nil {
		t.Fatal("empty body must error")
	}
	// CEID 不是整数：L3 { U4, A, L0 }。
	ce := List(Int(FormatU4, 1), ASCII("bad"), List())
	if _, err := DecodeEventReport(mustEnc(t, ce)); err == nil {
		t.Fatal("non-integer CEID must error")
	}
	// RPTID 不是整数：L3 { U4, U4, L1 { L2 { A, L0 } } }。
	rp := List(Int(FormatU4, 1), Int(FormatU4, 2),
		List(List(ASCII("bad"), List())))
	if _, err := DecodeEventReport(mustEnc(t, rp)); err == nil {
		t.Fatal("non-integer RPTID must error")
	}
	// 报告取值不是 L,2：L3 { U4, U4, L1 { L2 { U4, L1 { U4 } } } }。
	val := List(Int(FormatU4, 1), Int(FormatU4, 2),
		List(List(Int(FormatU4, 3), List(Int(FormatU4, 4)))))
	if _, err := DecodeEventReport(mustEnc(t, val)); err == nil {
		t.Fatal("value not L,2 must error")
	}
	// VID 不是整数：L3 { U4, U4, L1 { L2 { U4, L1 { L2 { A, U4 } } } } }。
	vid := List(Int(FormatU4, 1), Int(FormatU4, 2),
		List(List(Int(FormatU4, 3), List(List(ASCII("bad"), Int(FormatU4, 4))))))
	if _, err := DecodeEventReport(mustEnc(t, vid)); err == nil {
		t.Fatal("non-integer VID must error")
	}
}

// ---------------------------------------------------------------------------
// S5F1 报警报告：ALID 解析错误
// ---------------------------------------------------------------------------

func TestDecodeAlarmReportEdges(t *testing.T) {
	if _, err := DecodeAlarmReport(nil); err == nil {
		t.Fatal("empty body must error")
	}
	// ALID 不是整数：L2 { B,1 ALCD, A ALID }。
	bad := List(&Item{Format: FormatBinary, Raw: []byte{0}}, ASCII("bad"))
	if _, err := DecodeAlarmReport(mustEnc(t, bad)); err == nil {
		t.Fatal("non-integer ALID must error")
	}
}

// ---------------------------------------------------------------------------
// itemUint：U8 溢出与有符号负值
// ---------------------------------------------------------------------------

func TestItemUintEdges(t *testing.T) {
	// U8 超过 32 位：编号空间只有 32 位，不能静默截断。
	if _, err := itemUint(Int(FormatU8, 1<<32)); err == nil {
		t.Fatal("U8 overflow must error")
	}
	// I1 负值与正值。
	if _, err := itemUint(Int(FormatI1, -5)); err == nil {
		t.Fatal("negative I1 must error")
	}
	if v, err := itemUint(Int(FormatI1, 5)); err != nil || v != 5 {
		t.Fatalf("I1 positive = %d %v, want 5", v, err)
	}
	// I2 正值（此前只走了符号判断，没测过放行路径）。
	if v, err := itemUint(Int(FormatI2, 5)); err != nil || v != 5 {
		t.Fatalf("I2 positive = %d %v, want 5", v, err)
	}
	// I4 负值。
	if _, err := itemUint(Int(FormatI4, -5)); err == nil {
		t.Fatal("negative I4 must error")
	}
}

// ---------------------------------------------------------------------------
// EncodeItem：nil 与 L 子项编码失败
// ---------------------------------------------------------------------------

func TestEncodeItemEdges(t *testing.T) {
	if _, err := EncodeItem(nil); err == nil {
		t.Fatal("nil item must error")
	}
	// L 里放一个未知格式的子项：错误必须指出是第几个子项。
	if _, err := EncodeItem(List(&Item{Format: Format(15)})); err == nil {
		t.Fatal("bad child format must error")
	}
}

// ---------------------------------------------------------------------------
// decodeLen：1 字节长度不完整与非法字节数
// ---------------------------------------------------------------------------

func TestDecodeLenEdges(t *testing.T) {
	// count=1 但没有任何字节。
	if _, err := decodeLen(nil, 1); err == nil {
		t.Fatal("1-byte length with empty body must error")
	}
	// 长度字节数只能是 1..3；raw=4 非法。
	if _, err := decodeLen([]byte{0, 0, 0, 0}, 4); err == nil {
		t.Fatal("4-byte length count must error")
	}
}

// ---------------------------------------------------------------------------
// Item.F4 格式不符
// ---------------------------------------------------------------------------

func TestItemF4FormatMismatch(t *testing.T) {
	it := &Item{Format: FormatU4, Raw: []byte{0, 0, 0, 0}}
	if _, err := it.F4(); err == nil {
		t.Fatal("F4 on U4 item must error")
	}
}

// ---------------------------------------------------------------------------
// 帧层：控制消息带载荷、长度护栏、ParseFrame 错误传播
// ---------------------------------------------------------------------------

func TestEncodeControlWithPayload(t *testing.T) {
	m := Message{MsgType: MsgTypeLinktestReq, Payload: []byte{1}}
	if _, err := Encode(m); err == nil {
		t.Fatal("control message with payload must error")
	}
}

func TestDecodeShortFrame(t *testing.T) {
	// 断言「need」：去掉长度守卫后，全零帧会因「长度字段 0 与实际 9 不一致」仍报错，
	// 光判 err!=nil 会把「本该在入口拒绝」误判为通过。
	if _, err := Decode(make([]byte, FrameLen-1)); err == nil || !strings.Contains(err.Error(), "need") {
		t.Fatalf("short frame err = %v, want need-%d", err, FrameLen)
	}
}

func TestDecodePayloadLenOverMax(t *testing.T) {
	// 长度前缀 = MaxPayload + 10 + 1，实际数据也凑够到 n+4，从而绕过「长度不一致」
	// 检查、专门命中 payloadLen 上限护栏（payloadLen<0 在 64 位不可达）。
	n := uint32(MaxPayload + headerLen + 1)
	b := make([]byte, int(n)+4)
	putLen32(b, n)
	if _, err := Decode(b); err == nil {
		t.Fatal("payload over max must error")
	}
}

func TestFrameDataLenShortLengthField(t *testing.T) {
	b := make([]byte, FrameLen)
	putLen32(b, headerLen-1) // 小于 10 字节头
	// 断言具体文案：去掉 n<headerLen 守卫后，n-headerLen 会 uint32 下溢成巨大值、
	// 被「超过上限」兜住，光判 err!=nil 测不出差别。
	if _, err := FrameDataLen(b); err == nil || !strings.Contains(err.Error(), "小于 10 字节头") {
		t.Fatalf("length field below header err = %v", err)
	}
}

func TestParseFrameShortLengthField(t *testing.T) {
	b := make([]byte, FrameLen)
	putLen32(b, headerLen-1)
	// 断言具体文案：去掉守卫后会被后续 Decode 的「frame N bytes, need 14」兜住。
	if _, _, err := ParseFrame(b); err == nil || !strings.Contains(err.Error(), "小于 10 字节头") {
		t.Fatalf("length field below header err = %v", err)
	}
}

func TestParseFramePayloadOverMax(t *testing.T) {
	b := make([]byte, FrameLen)
	putLen32(b, MaxPayload+headerLen+1)
	// 断言具体文案：去掉 plen 上限守卫后会被「长度不够（ErrTruncated）」兜住。
	if _, _, err := ParseFrame(b); err == nil || !strings.Contains(err.Error(), "超过上限") {
		t.Fatalf("payload over max err = %v", err)
	}
}

func TestParseFramePropagatesDecodeError(t *testing.T) {
	// 长度/总量都合法（10 字节头、无载荷），但 PType != 0：Decode 报错必须上抛。
	b := make([]byte, FrameLen)
	putLen32(b, headerLen)
	b[8] = 1 // PType 非 SECS-II
	if _, _, err := ParseFrame(b); err == nil {
		t.Fatal("ParseFrame must propagate Decode error")
	}
}
