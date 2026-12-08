package knx

// 本文件补齐 DPT 编解码此前没覆盖的分支：Width、Accepts 的相容/越界判定、
// 1 位解码、载荷长度错误、布尔编码的数值/字符串/其它类型入口、非数值值、
// 无量纲单位的范围错误，以及直接调用 decodeFloat16/encodeFloat16 的入参校验。
//
// 如实记录两处不可达防御分支：Decode 里 KindUnsigned/KindSigned 的「越界」
// 检查——因为各 DPT 的 Min/Max 恰好等于其线宽能表达的范围（8 位无符号 Max=255
// =2^8-1，8 位有符号 -128..127），任何按线宽读出的原始值都落在声明范围内，
// 该检查只在「点表把 DPT 写窄了」即 dptTable 与线宽不一致时才可能触发，而
// 当前表是校准过的。

import (
	"strings"
	"testing"

	"uic/internal/model"
)

func TestDPTWidth(t *testing.T) {
	cases := map[string]int{"1.001": 1, "5.001": 8, "9.001": 16, "12.001": 32}
	for dp, want := range cases {
		d, err := ParseDPT(dp)
		if err != nil {
			t.Fatal(err)
		}
		if d.Width() != want {
			t.Fatalf("%s Width = %d, want %d", dp, d.Width(), want)
		}
	}
}

func TestDPTAcceptsBranches(t *testing.T) {
	d1, _ := ParseDPT("1.001")   // 1 位布尔
	d5, _ := ParseDPT("5.010")   // 8 位无符号
	d9, _ := ParseDPT("9.001")   // 16 位浮点
	d12, _ := ParseDPT("12.001") // 32 位无符号
	// 1 位 DPT 拒绝数值类型。
	if err := d1.Accepts(model.TypeFloat32); err == nil || !strings.Contains(err.Error(), "requires dataType bool") {
		t.Fatalf("1-bit accepts float32: %v", err)
	}
	// 8 位无符号 DPT 不能声明成 bool。
	if err := d5.Accepts(model.TypeBool); err == nil || !strings.Contains(err.Error(), "not a bool") {
		t.Fatalf("8-bit unsigned accepts bool: %v", err)
	}
	// 数值 DPT 拒绝字符串/字节。
	for _, dt := range []model.DataType{model.TypeString, model.TypeBytes} {
		if err := d9.Accepts(dt); err == nil {
			t.Fatalf("9.001 must not accept %s", dt)
		}
	}
	// 位宽超过目标类型容量时拒绝：32 位读进 uint16 会静默截断。
	if err := d12.Accepts(model.TypeUint16); err == nil || !strings.Contains(err.Error(), "holds only 16 bits") {
		t.Fatalf("32-bit accepts uint16: %v", err)
	}
	// 相容的组合放行。
	if err := d9.Accepts(model.TypeFloat32); err != nil {
		t.Fatalf("9.001 should accept float32: %v", err)
	}
	if err := d9.Accepts(model.TypeFloat64); err != nil {
		t.Fatalf("9.001 should accept float64: %v", err)
	}
}

func TestDPTDecodeBool(t *testing.T) {
	d1, _ := ParseDPT("1.001")
	p, err := d1.Decode(Payload{Bit: true}, model.TypeBool)
	if err != nil || !p.Bool {
		t.Fatalf("decode 1-bit true = %+v %v", p, err)
	}
	p, err = d1.Decode(Payload{Bit: false}, model.TypeBool)
	if err != nil || p.Bool {
		t.Fatalf("decode 1-bit false = %+v %v", p, err)
	}
}

func TestDPTDecodeWrongLength(t *testing.T) {
	d9, _ := ParseDPT("9.001") // 2 字节
	if _, err := d9.Decode(Payload{Data: []byte{0x01, 0x02, 0x03}}, model.TypeFloat32); err == nil {
		t.Fatal("3-byte payload for a 2-byte DPT must be rejected")
	}
	if _, err := d9.Decode(Payload{Data: nil}, model.TypeFloat32); err == nil {
		t.Fatal("empty payload for a 2-byte DPT must be rejected")
	}
}

func TestDPTDecodeScaled(t *testing.T) {
	// 5.001：原始 128 → 128 * 100/255 ≈ 50.196%。
	d5, _ := ParseDPT("5.001")
	p, err := d5.Decode(Payload{Data: []byte{0x80}}, model.TypeFloat32)
	if err != nil || p.Num < 50.1 || p.Num > 50.3 {
		t.Fatalf("scaled decode = %+v %v", p, err)
	}
}

// TestDPTDecodeUnsignedAndSignedPositive 覆盖无符号解码的成功路径，以及有符号
// 解码取正数（不走符号扩展分支）的路径。
func TestDPTDecodeUnsignedAndSignedPositive(t *testing.T) {
	d7, _ := ParseDPT("7.001") // 16 位无符号
	p, err := d7.Decode(Payload{Data: []byte{0xFF, 0xFF}}, model.TypeUint16)
	if err != nil || p.Num != 65535 {
		t.Fatalf("unsigned decode = %+v %v", p, err)
	}
	d8, _ := ParseDPT("8.001") // 16 位有符号
	p, err = d8.Decode(Payload{Data: []byte{0x00, 0x05}}, model.TypeInt16)
	if err != nil || p.Num != 5 {
		t.Fatalf("signed positive decode = %+v %v", p, err)
	}
}

// TestDPTDecodeAcceptsRejected Decode 入口先做 Accepts 检查：声明类型与 DPT
// 不相容时必须在解码前拒绝（如把 16 位浮点当 1 位布尔）。
func TestDPTDecodeAcceptsRejected(t *testing.T) {
	d9, _ := ParseDPT("9.001")
	if _, err := d9.Decode(Payload{Data: []byte{0x01, 0x02}}, model.TypeBool); err == nil {
		t.Fatal("16-bit float DPT must not decode into bool")
	}
}

// TestDPTEncodeBoolValueForms 布尔 DPT 接受 bool、数值 0/1、on/off 字符串，
// 其余一律拒绝（否则 `2` 会被静默当成 true）。
func TestDPTEncodeBoolValueForms(t *testing.T) {
	d1, _ := ParseDPT("1.001")
	if p, err := d1.Encode(model.BoolValue(true), model.TypeBool); err != nil || !p.Bit {
		t.Fatalf("bool true: %+v %v", p, err)
	}
	if p, err := d1.Encode(model.NumValue(model.TypeUint16, 1), model.TypeBool); err != nil || !p.Bit {
		t.Fatalf("numeric 1: %+v %v", p, err)
	}
	if p, err := d1.Encode(model.NumValue(model.TypeUint16, 0), model.TypeBool); err != nil || p.Bit {
		t.Fatalf("numeric 0: %+v %v", p, err)
	}
	for _, s := range []string{"on", "ON", " true ", "1"} {
		if p, err := d1.Encode(model.TextValue(model.TypeString, s), model.TypeBool); err != nil || !p.Bit {
			t.Fatalf("string %q -> true: %+v %v", s, p, err)
		}
	}
	for _, s := range []string{"off", "FALSE", "0"} {
		if p, err := d1.Encode(model.TextValue(model.TypeString, s), model.TypeBool); err != nil || p.Bit {
			t.Fatalf("string %q -> false: %+v %v", s, p, err)
		}
	}
	// 2 必须被拒绝。
	if _, err := d1.Encode(model.NumValue(model.TypeUint16, 2), model.TypeBool); err == nil {
		t.Fatal("numeric 2 must not encode as bool")
	}
	// 无法识别的字符串必须被拒绝。
	if _, err := d1.Encode(model.TextValue(model.TypeString, "maybe"), model.TypeBool); err == nil {
		t.Fatal("unrecognized bool string must fail")
	}
	// 非 bool/数值/字符串（如 bytes）必须被拒绝。
	if _, err := d1.Encode(model.BytesValue([]byte{1}), model.TypeBool); err == nil {
		t.Fatal("bytes value must not encode as bool")
	}
}

// TestDPTEncodeNonNumericValueWithNumericType Encode 不要求 v.Type 与声明的
// dataType 相同；当值是非数值（字符串）而声明类型是数值时，必须在 AsFloat
// 处兜住，而不是把字符串当 0 编码。
func TestDPTEncodeNonNumericValueWithNumericType(t *testing.T) {
	d9, _ := ParseDPT("9.001")
	if _, err := d9.Encode(model.TextValue(model.TypeString, "x"), model.TypeFloat32); err == nil {
		t.Fatal("string value against a numeric DPT must fail")
	}
	if _, err := d9.Encode(model.BytesValue([]byte{1}), model.TypeFloat32); err == nil {
		t.Fatal("bytes value against a numeric DPT must fail")
	}
}

// TestDPTEncodeUnitlessRangeError 无量纲 DPT 越界时的错误信息不带单位后缀
// （unitSuffix 的空串分支）。
func TestDPTEncodeUnitlessRangeError(t *testing.T) {
	d, _ := ParseDPT("5.010") // 脉冲计数，无量纲，8 位无符号 0..255
	if _, err := d.Encode(model.NumValue(model.TypeUint16, 256), model.TypeUint16); err == nil {
		t.Fatal("256 exceeds 5.010 range and must be rejected")
	}
}

// TestFloat16HelpersArityCheck 直接调用内部的 2 字节浮点助手，覆盖其入参校验：
// 长度不是 2、以及数值超出可表达范围。
func TestFloat16HelpersArityCheck(t *testing.T) {
	if _, err := decodeFloat16([]byte{0x01}); err == nil {
		t.Fatal("decodeFloat16 with 1 byte must fail")
	}
	if _, err := decodeFloat16(nil); err == nil {
		t.Fatal("decodeFloat16 with empty input must fail")
	}
	// 远超 2 字节浮点可表达范围（约 ±670760）。
	if _, err := encodeFloat16(1e9); err == nil {
		t.Fatal("encodeFloat16 with an out-of-range value must fail")
	}
	// 接近 0 的值统一编成 0x0000，避免 -0.005 被编成 0x8000。
	if b, err := encodeFloat16(-0.004); err != nil || b[0] != 0 || b[1] != 0 {
		t.Fatalf("tiny value encode = % X %v", b, err)
	}
}
