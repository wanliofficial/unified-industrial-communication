package snmp

// 本文件补齐 ber.go 的错误分支：多字节标签拒绝、definite 长度的越界/非最短形式/
// 过长字节数、以及 encodeInt/decodeInt/decodeUnsigned 的边界。既有测试钉了正常
// 编解码金帧，但这些防御分支（针对畸形报文）此前没有逐一触发。

import (
	"strings"
	"testing"
)

// newReader 从字节构造一个 reader，便于直接测 tlv/length。
func newReader(b []byte) *reader { return &reader{buf: b} }

func TestReaderTLVMultiByteTag(t *testing.T) {
	// 0x1F 起是多字节标签：SNMP 不允许，必须拒绝。
	if _, _, err := newReader([]byte{0x1F, 0x01}).tlv(); err == nil ||
		!strings.Contains(err.Error(), "multi-byte tag") {
		t.Fatalf("multi-byte tag err = %v", err)
	}
}

func TestReaderTLVLengthExceedsBuffer(t *testing.T) {
	// 合法的 2 字节长度（0x82 = 值 0x1000），但报文只跟了 1 个字节内容：
	// tlv 必须报「需要的字节数超过剩余」。这是 length() 里那条「len-n 不足」检查
	// 在完整解析路径上唯一真正被触发的入口（单独调 length 时该检查恒被 n>4 覆盖）。
	if _, _, err := newReader([]byte{0x04, 0x82, 0x10, 0x00, 0xAA}).tlv(); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("over-long TLV err = %v, want wrap of errShort", err)
	}
}

func TestReaderTLVEmpty(t *testing.T) {
	if _, _, err := newReader(nil).tlv(); err == nil {
		t.Fatal("empty reader must fail with errShort")
	}
}

func TestReaderLengthBranches(t *testing.T) {
	// 长度前缀自身读不出来（报文在长度字节前就断了）。
	if _, err := newReader(nil).length(); err == nil {
		t.Fatal("empty length must fail")
	}
	// indefinite length（0x80）：SNMP 不允许。
	if _, err := newReader([]byte{0x80}).length(); err == nil ||
		!strings.Contains(err.Error(), "indefinite") {
		t.Fatalf("indefinite length err = %v", err)
	}
	// 长度字段用了 >4 字节（0x85 = 5 字节长度）：畸形，拒绝。
	if _, err := newReader([]byte{0x85, 0x00, 0x00, 0x00, 0x00, 0x00}).length(); err == nil ||
		!strings.Contains(err.Error(), "BER length uses") {
		t.Fatalf("overlong length field err = %v", err)
	}
	// 非最短形式：0x81 0x05 表示「1 字节长度、值 5」，但 5 < 0x80 应写成单字节。
	if _, err := newReader([]byte{0x81, 0x05}).length(); err == nil ||
		!strings.Contains(err.Error(), "non-minimal") {
		t.Fatalf("non-minimal length err = %v", err)
	}
	// 合法的两字节长度（值 ≥ 0x80）：0x81 0x80 = 128。
	if n, err := newReader([]byte{0x81, 0x80}).length(); err != nil || n != 128 {
		t.Fatalf("0x81 0x80 = %d, %v", n, err)
	}
}

func TestAppendLengthLongForm(t *testing.T) {
	// 短值直接单字节。
	if got := appendLength(nil, 5); string(got) != "\x05" {
		t.Fatalf("len 5 = % x", got)
	}
	// 128 需要长形式（0x81 0x80）。
	if got := appendLength(nil, 128); string(got) != "\x81\x80" {
		t.Fatalf("len 128 = % x", got)
	}
	// 256 → 0x82 0x01 0x00。
	if got := appendLength(nil, 256); string(got) != "\x82\x01\x00" {
		t.Fatalf("len 256 = % x", got)
	}
}

func TestDecodeIntEdges(t *testing.T) {
	// 空整数拒绝。
	if _, err := decodeInt(nil); err == nil || !strings.Contains(err.Error(), "empty INTEGER") {
		t.Fatalf("empty int err = %v", err)
	}
	// 超过 8 字节拒绝。
	if _, err := decodeInt(make([]byte, 9)); err == nil || !strings.Contains(err.Error(), "max 8") {
		t.Fatalf("9-byte int err = %v", err)
	}
	// 恰好 8 字节：全 0xFF 是 -1。
	if v, err := decodeInt([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}); err != nil || v != -1 {
		t.Fatalf("8x FF = %d, %v", v, err)
	}
	// 符号扩展：首字节最高位为 1 时高位补 1。
	if v, err := decodeInt([]byte{0x80}); err != nil || v != -128 {
		t.Fatalf("0x80 = %d, %v", v, err)
	}
}

func TestDecodeUnsignedEdges(t *testing.T) {
	// 空值拒绝。
	if _, err := decodeUnsigned(nil); err == nil || !strings.Contains(err.Error(), "empty unsigned") {
		t.Fatalf("empty unsigned err = %v", err)
	}
	// 超过 9 字节拒绝。
	if _, err := decodeUnsigned(make([]byte, 10)); err == nil || !strings.Contains(err.Error(), "max 9") {
		t.Fatalf("10-byte unsigned err = %v", err)
	}
	// 9 字节但首字节不是前导 0x00：无法用 uint64 表示，拒绝。
	if _, err := decodeUnsigned([]byte{0x01, 0, 0, 0, 0, 0, 0, 0, 0}); err == nil ||
		!strings.Contains(err.Error(), "leading zero") {
		t.Fatalf("9-byte no-leading-zero err = %v", err)
	}
	// 9 字节带前导 0x00：合法，值由后 8 字节决定。
	if v, err := decodeUnsigned([]byte{0x00, 0x80, 0, 0, 0, 0, 0, 0, 0}); err != nil || v != 0x8000000000000000 {
		t.Fatalf("9-byte with leading zero = %d, %v", v, err)
	}
}
