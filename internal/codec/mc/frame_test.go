package mc

import (
	"bytes"
	"testing"
)

// TestFrame4EIs3EPlusSerial 用一条**结构性**不变式固定 4E 的布局：
// 4E 请求 = 副头部 54 00 + 串行号(2,LE) + 固定值 00 00 + 3E 请求的其余部分。
//
// 这比抄一份期望字节更可靠：它同时约束了两件事——「4E 没有改动字段顺序」
// 与「多出来的 4 字节在副头部之后而不是帧尾」。抄字节只能证明我抄的那次
// 是对的。
func TestFrame4EIs3EPlusSerial(t *testing.T) {
	base, err := BuildReadFrame(Frame3E, 0, 0xA8, 100, 2, false)
	if err != nil {
		t.Fatalf("3e: %v", err)
	}
	got, err := BuildReadFrame(Frame4E, 0x1234, 0xA8, 100, 2, false)
	if err != nil {
		t.Fatalf("4e: %v", err)
	}
	if len(got) != len(base)+4 {
		t.Fatalf("4e len = %d, want %d", len(got), len(base)+4)
	}
	want := []byte{0x54, 0x00, 0x34, 0x12, 0x00, 0x00}
	if !bytes.Equal(got[:6], want) {
		t.Fatalf("4e prefix = % x, want % x", got[:6], want)
	}
	if !bytes.Equal(got[6:], base[2:]) {
		t.Fatalf("4e body = % x, want 3e body % x", got[6:], base[2:])
	}
}

// TestFrameASCIIGolden 用一条**手算**的金帧钉住 ASCII 的字段宽度。
//
// 请求：D100 起读 2 个字。
//
//	"5000" 副头部
//	"00"   网络号
//	"FF"   PC 号
//	"03FF" 目标模块 IO 号
//	"00"   目标站号
//	"0018" 数据长度 = 监视定时器之后的字符数（4+4+4+2+6+4 = 24 = 0x18）
//	"0010" 监视定时器（0x0010 × 250ms = 4s）
//	"0401" 命令（批量读）
//	"0000" 子命令（字单位）
//	"A8"   软元件码（D）
//	"000064" 起始软元件 100
//	"0002" 点数
//
// 长度字段是这条金帧的关键：它计的是**字符数**而不是字节数，写成 0x0A
// 会让 PLC 少读 10 个字符，之后每条应答都错位。
func TestFrameASCIIGolden(t *testing.T) {
	got, err := BuildReadFrame(FrameASCII, 0, 0xA8, 100, 2, false)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	const want = "500000FF03FF000018001004010000A80000640002"
	if string(got) != want {
		t.Fatalf("ascii request =\n  %s\nwant\n  %s", got, want)
	}
}

// TestFrameASCIIWriteGolden 钉住 ASCII 写请求的数据段：字按 4 字符十六进制
// 书写，且**按数值**而不是按字节序——0x1234 写 "1234"，不是 "3412"。
func TestFrameASCIIWriteGolden(t *testing.T) {
	got, err := BuildWriteFrame(FrameASCII, 0, 0xA8, 100, 1, false, []byte{0x34, 0x12})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	const want = "500000FF03FF00001C001014010000A800006400011234"
	if string(got) != want {
		t.Fatalf("ascii write =\n  %s\nwant\n  %s", got, want)
	}
}

// TestFrameASCIIResponseRoundTrip 覆盖 ASCII 应答的编解码，并同时验证
// 「位应答按 1 字符一点、再打包成字节」这条口径。
func TestFrameASCIIResponseRoundTrip(t *testing.T) {
	words := []byte{0x34, 0x12, 0xCD, 0xAB}
	raw := BuildResponseFrame(FrameASCII, 0, false, 0, words)
	got, err := ParseResponseFrame(FrameASCII, false, raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !bytes.Equal(got, words) {
		t.Fatalf("words = % x, want % x", got, words)
	}

	// 10 个点：第 0、1、9 位为真。10 是偶数但不是 4 的倍数之外的形态，
	// 这里刻意选 8 的倍数之外的数，避免「按长度推断字/位」的错误实现蒙对。
	bits := PackBits([]bool{true, true, false, false, false, false, false, false, false, true})
	rawBits := BuildResponseFrame(FrameASCII, 0, true, 0, bits)
	gotBits, err := ParseResponseFrame(FrameASCII, true, rawBits)
	if err != nil {
		t.Fatalf("parse bits: %v", err)
	}
	if !bytes.Equal(gotBits, bits) {
		t.Fatalf("bits = % x, want % x", gotBits, bits)
	}
}

// TestFrameASCIIBitCountMultipleOfFour 是一条回归：8 个点也是 4 的整数倍，
// 若解码端「按长度猜字/位」，这条会解成 2 个字而静默给出错误数值。
func TestFrameASCIIBitCountMultipleOfFour(t *testing.T) {
	bits := PackBits([]bool{true, false, true, false, true, false, true, false})
	raw := BuildResponseFrame(FrameASCII, 0, true, 0, bits)
	got, err := ParseResponseFrame(FrameASCII, true, raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !bytes.Equal(got, bits) {
		t.Fatalf("bits = % x, want % x", got, bits)
	}
}

// TestFrameEndCodeASCII 证明 ASCII 应答的非零结束码被还原成 EndCodeError，
// 而不是被当成数据交给上层。
func TestFrameEndCodeASCII(t *testing.T) {
	raw := BuildResponseFrame(FrameASCII, 0, false, 0xC056, nil)
	_, err := ParseResponseFrame(FrameASCII, false, raw)
	if err == nil {
		t.Fatal("want end code error")
	}
	var ec *EndCodeError
	if !asEndCode(err, &ec) || ec.Code != 0xC056 {
		t.Fatalf("err = %v, want EndCodeError 0xC056", err)
	}
}

// TestParseFrameNames 固定帧名的接受面：配置里写 "3E"、"ASCII"、"1E" 都该生效，
// 写未知帧名必须明确报错而不是悄悄当成 3E——静默降级会让现场以为是接线问题。
func TestParseFrameNames(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Frame
	}{
		{"", Frame3E},
		{"3e", Frame3E},
		{"3E", Frame3E},
		{"4e", Frame4E},
		{"ascii", FrameASCII},
		{"3e-ascii", FrameASCII},
		{"1e", Frame1E},
		{"1E", Frame1E},
		{"a1e", Frame1E},
		{"1e-ascii", Frame1EASCII},
	} {
		got, err := ParseFrame(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseFrame(%q) = %v, %v", tc.in, got, err)
		}
	}
	if _, err := ParseFrame("5e"); err == nil {
		t.Fatal("unknown frame must be rejected explicitly")
	}
}

func asEndCode(err error, target **EndCodeError) bool {
	for err != nil {
		if e, ok := err.(*EndCodeError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
