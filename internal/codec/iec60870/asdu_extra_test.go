package iec60870

// 本文件补齐 asdu.go 里此前未覆盖的错误/夹紧/标志位分支：剖面对外校验、无 IOA
// 报文的多对象拒绝、ORG/阴/阳与测试位的写入、MaxASDU 上限、解码器的坏元素与
// 截断、appendElement 的越界与 select 位、归一化分母夹紧。都用独立重算的期望值
// 断言，不复用被测实现自身生成的字节。

import (
	"encoding/binary"
	"math"
	"testing"
)

// TestEncodeQDSOverflowBit QDS 的 OV 位落在 bit0。
func TestEncodeQDSOverflowBit(t *testing.T) {
	b := encodeQDS(QOverflow)
	if b&0x01 == 0 {
		t.Fatalf("OV must land in bit0: %02X", b)
	}
	if b&0x0E != 0 {
		t.Fatalf("OV must not leak into reserved bits: %02X", b)
	}
	// 全品质：每个有定义的位都要点亮。
	full := encodeQDS(QOverflow | QBlocked | QSubstituted | QNotTopical | QInvalid)
	if full != 0x01|0x10|0x20|0x40|0x80 {
		t.Fatalf("full QDS = %02X", full)
	}
}

// TestEncodeNormalizedClamp 归一化分母是 32768：越界值夹紧到 ±满量程，且不会回绕。
func TestEncodeNormalizedClamp(t *testing.T) {
	if got := encodeNormalized(2); got != 0x7FFF {
		t.Fatalf("normalized(2) = 0x%04X, want 0x7FFF", got)
	}
	if got := encodeNormalized(-2); got != 0x8000 {
		t.Fatalf("normalized(-2) = 0x%04X, want 0x8000", got)
	}
	if got := encodeNormalized(0.5); got != 0x4000 {
		t.Fatalf("normalized(0.5) = 0x%04X, want 0x4000", got)
	}
	// 解码必须互逆（同一分母）。
	if n := normalized([]byte{0x00, 0x40}); n != 0.5 {
		t.Fatalf("normalized decode = %v, want 0.5", n)
	}
}

// TestDecodeElementRejectsBad 解码器对未知类型与截断元素报错，而非返回垃圾。
func TestDecodeElementRejectsBad(t *testing.T) {
	if _, _, err := decodeElement(200, []byte{0x01}); err == nil {
		t.Fatal("unknown type must fail")
	}
	// 短浮点元素需 5 字节，给 3 字节必须报截断。
	if _, _, err := decodeElement(TypeMeasuredFloat, []byte{1, 2, 3}); err == nil {
		t.Fatal("truncated float element must fail")
	}
	// 双点元素只有 1 字节，给 0 字节必须报截断。
	if _, _, err := decodeElement(TypeDoublePoint, nil); err == nil {
		t.Fatal("empty double-point element must fail")
	}
	// 双点位值必须逐位解出：值 1（0b01）落在 bit0。用 0x02 掩码会把它读成 0。
	o, n, err := decodeElement(TypeDoublePoint, []byte{0x01})
	if err != nil || n != 1 {
		t.Fatalf("double-point decode = %+v n=%d err=%v", o, n, err)
	}
	if o.Uint != 1 {
		t.Fatalf("double-point value = %d, want 1", o.Uint)
	}
}

// TestAppendElementErrors appendElement 对越界值、非法命令值与未知类型报错。
func TestAppendElementErrors(t *testing.T) {
	cases := []struct {
		name string
		typ  byte
		obj  Object
	}{
		{"double point >3", TypeDoublePoint, Object{Uint: 4}},
		{"double point time >3", TypeDoublePointTime, Object{Uint: 4}},
		{"double command >3", TypeDoubleCommand, Object{Uint: 9}},
		{"step command 0", TypeStepCommand, Object{Uint: 0}},
		{"scaled setpoint overflow", TypeSetpointScaled, Object{Num: 40000}},
		{"normalized setpoint out of range", TypeSetpointNormalized, Object{Num: 2}},
		{"unknown type", 200, Object{}},
	}
	for _, c := range cases {
		if _, err := appendElement(nil, c.typ, c.obj); err == nil {
			t.Fatalf("%s: expected error", c.name)
		}
	}
}

// TestAppendElementSelectBits 各命令元素的 select（S）位落在 bit7。
func TestAppendElementSelectBits(t *testing.T) {
	// 双点命令 select：值 2（合）+ S。
	b, err := appendElement(nil, TypeDoubleCommand, Object{Uint: 2, Select: true})
	if err != nil {
		t.Fatal(err)
	}
	if b[0] != 2|0x80 {
		t.Fatalf("double cmd select byte = 0x%02X, want 0x82", b[0])
	}
	// 调节步命令 select：方向 2（升）+ S。
	b, err = appendElement(nil, TypeStepCommand, Object{Uint: rcsHigher, Select: true})
	if err != nil {
		t.Fatal(err)
	}
	if b[0] != rcsHigher|0x80 {
		t.Fatalf("step cmd select byte = 0x%02X", b[0])
	}
	// 归一化设定值 select：值 0.5 + S。
	b, err = appendElement(nil, TypeSetpointNormalized, Object{Num: 0.5, Select: true})
	if err != nil {
		t.Fatal(err)
	}
	if b[len(b)-1]&0x80 == 0 {
		t.Fatalf("normalized select bit not set: %02X", b[len(b)-1])
	}
	// 短浮点设定值 select。
	b, err = appendElement(nil, TypeSetpointFloat, Object{Num: 12.25, Select: true})
	if err != nil {
		t.Fatal(err)
	}
	if b[len(b)-1]&0x80 == 0 {
		t.Fatalf("float select bit not set: %02X", b[len(b)-1])
	}
}

// TestParseASDUProfileInvalidProfile 剖面对外校验在解析入口生效。
func TestParseASDUProfileInvalidProfile(t *testing.T) {
	if _, err := ParseASDUProfile([]byte{TypeSinglePoint, 0x01, 3, 1, 2, 3, 4, 5}, Profile{OrgSize: 5, CASize: 2, IOASize: 3}); err == nil {
		t.Fatal("invalid profile must be rejected on parse")
	}
}

// TestParseASDUProfileZeroObjects 零对象：无尾随字节时正常返回；有尾随字节时报错。
func TestParseASDUProfileZeroObjects(t *testing.T) {
	// 104 剖面头 = ORG(1)+CA(2) = 3 字节，加 3 字节固定头 = 6 字节，count=0 无尾随。
	raw := []byte{TypeSinglePoint, 0x00, CauseSpontaneous, 1, 0x02, 0x00}
	a, err := ParseASDUProfile(raw, Profile104)
	if err != nil {
		t.Fatalf("zero objects must parse: %v", err)
	}
	if len(a.Objects) != 0 {
		t.Fatalf("objects = %d, want 0", len(a.Objects))
	}
	// 同样的头，但多出一个尾随字节。
	trailing := append(append([]byte{}, raw...), 0xFF)
	if _, err := ParseASDUProfile(trailing, Profile104); err == nil {
		t.Fatal("trailing bytes without objects must fail")
	}
}

// TestParseASDUProfileSQOverflow SQ=1 的连续 IOA 递增越过地址空间上限时报错。
func TestParseASDUProfileSQOverflow(t *testing.T) {
	// 1 字节 IOA 空间上限 0xFF。首 IOA=0xFF，count=2，SQ=1：第二对象递增到 0x100
	// 越界。短浮点元素 5 字节，两个对象共 10 字节。
	p := Profile{OrgSize: 0, CASize: 1, IOASize: 1}
	raw := []byte{
		TypeMeasuredFloat, 0x82, CauseSpontaneous, 0x01, // 头：类型/SQ+count2/原因/CA
		0xFF,          // 首 IOA = 255（=上限）
		0, 0, 0, 0, 0, // 元素 0（5 字节）
		0, 0, 0, 0, 0, // 元素 1（5 字节）
	}
	if _, err := ParseASDUProfile(raw, p); err == nil {
		t.Fatal("sequential IOA overflow must fail")
	}
}

// TestBuildASDUProfileInvalidProfile BuildASDUProfile 入口做剖面对外校验。
func TestBuildASDUProfileInvalidProfile(t *testing.T) {
	if _, err := BuildASDUProfile(ASDU{TypeID: TypeSinglePoint}, Profile{OrgSize: 0, CASize: 0, IOASize: 2}); err == nil {
		t.Fatal("CA size 0 must be rejected")
	}
}

// TestBuildASDUProfileORGNoByte 设置了 ORG 地址但剖面无 ORG 字节时报错。
func TestBuildASDUProfileORGNoByte(t *testing.T) {
	p := Profile{OrgSize: 0, CASize: 2, IOASize: 3} // 无 ORG 字节
	if _, err := BuildASDUProfile(ASDU{TypeID: TypeSinglePoint, Originator: 5,
		Objects: []Object{{IOA: 1}}}, p); err == nil {
		t.Fatal("originator without ORG octet must fail")
	}
}

// TestBuildASDUProfileNoIOAMultiObject 无 IOA 类型的 ASDU（召唤/时钟同步/初始化结束）
// 只能带一个对象。
func TestBuildASDUProfileNoIOAMultiObject(t *testing.T) {
	if _, err := BuildASDUProfile(ASDU{TypeID: TypeEndOfInit,
		Objects: []Object{{Qualifier: 1}, {Qualifier: 2}}}, Profile104); err == nil {
		t.Fatal("no-IOA type with 2 objects must fail")
	}
	// 无 IOA 类型但对象带了 IOA 也报错。
	if _, err := BuildASDUProfile(ASDU{TypeID: TypeEndOfInit, Originator: 0,
		Objects: []Object{{IOA: 5, Qualifier: 1}}}, Profile{OrgSize: 0, CASize: 2, IOASize: 3}); err == nil {
		t.Fatal("no-IOA type carrying an IOA must fail")
	}
}

// TestBuildASDUFlagsNegativeTest Negative（阴）位落在 cot bit6、Test（测试）位落在 bit7。
func TestBuildASDUFlagsNegativeTest(t *testing.T) {
	raw, err := BuildASDU(ASDU{TypeID: TypeSinglePoint, Cause: CauseSpontaneous,
		CommonAddr: 1, Negative: true, Test: true, Objects: []Object{{IOA: 1, Bool: true}}})
	if err != nil {
		t.Fatal(err)
	}
	cot := raw[2]
	if cot&0x40 == 0 {
		t.Fatalf("negative bit (bit6) not set: %02X", cot)
	}
	if cot&0x80 == 0 {
		t.Fatalf("test bit (bit7) not set: %02X", cot)
	}
	a, err := ParseASDU(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Negative || !a.Test {
		t.Fatalf("flags lost: negative=%v test=%v", a.Negative, a.Test)
	}
}

// TestBuildASDUExceedsMaxASDU 超过 MaxASDU 上限的 ASDU 必须报错，而不是发出超长帧。
func TestBuildASDUExceedsMaxASDU(t *testing.T) {
	// 64 个单点对象 × (3 字节 IOA + 1 字节 SIQ) = 256 字节，加 6 字节头 = 262 > MaxASDU(249)。
	objs := make([]Object, 0, 64)
	for i := 0; i < 64; i++ {
		objs = append(objs, Object{IOA: uint32(i + 1), Bool: true})
	}
	if _, err := BuildASDU(ASDU{TypeID: TypeSinglePoint, Cause: CauseSpontaneous,
		CommonAddr: 1, Objects: objs}); err == nil {
		t.Fatal("ASDU exceeding MaxASDU must fail")
	}
}

// TestBuildSetpointNormalizedRoundTrip 归一化设定值在 -1..1 内时经 BuildSetpointNormalized
// 编码、ParseASDU 解码，值取回且类型正确。
func TestBuildSetpointNormalizedRoundTrip(t *testing.T) {
	raw, err := BuildSetpointNormalized(1, 7, 0.5, false)
	if err != nil {
		t.Fatal(err)
	}
	a, err := ParseASDU(raw)
	if err != nil {
		t.Fatal(err)
	}
	if a.TypeID != TypeSetpointNormalized || a.Objects[0].IOA != 7 {
		t.Fatalf("asdu = %+v", a)
	}
	if math.Abs(a.Objects[0].Num-0.5) > 1e-4 {
		t.Fatalf("num = %v, want 0.5", a.Objects[0].Num)
	}
	// 越界值直接拒绝。
	if _, err := BuildSetpointNormalized(1, 7, 2, false); err == nil {
		t.Fatal("out-of-range normalized setpoint must fail")
	}
}

// TestBuildASDUProfileNon104Width 非 104 剖面（ORG 0 / CA 1 / IOA 2）往返一致，
// 覆盖 HeaderLen 随剖面变化的分支。
func TestBuildASDUProfileNon104Width(t *testing.T) {
	p := Profile{OrgSize: 0, CASize: 1, IOASize: 2}
	in := ASDU{TypeID: TypeMeasuredFloat, Cause: CausePeriodic, CommonAddr: 7,
		Objects: []Object{{IOA: 0x1234, Num: 42.5, Quality: QSubstituted}}}
	raw, err := BuildASDUProfile(in, p)
	if err != nil {
		t.Fatal(err)
	}
	if want := p.HeaderLen() + 2 + 5; len(raw) != want {
		t.Fatalf("frame = %d bytes, want %d", len(raw), want)
	}
	out, err := ParseASDUProfile(raw, p)
	if err != nil {
		t.Fatal(err)
	}
	if out.Objects[0].IOA != 0x1234 {
		t.Fatalf("ioa = 0x%X, want 0x1234", out.Objects[0].IOA)
	}
}

// TestAppendElementBCDRoundTrip 位串元素按小端 4 字节往返，逐位无损。
func TestAppendElementBitstring(t *testing.T) {
	b, err := appendElement(nil, TypeBitstring, Object{Uint: 0x80000001})
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 4 || binary.LittleEndian.Uint32(b) != 0x80000001 {
		t.Fatalf("bitstring bytes = % X", b)
	}
}
