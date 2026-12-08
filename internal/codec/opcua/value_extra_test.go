package opcua

import (
	"testing"

	"uic/internal/model"
)

// 本文件补 value.go 的分支：PlatformType 未知类型、DecodeValue 的数值↔布尔/字符串
// 转换、variantNumber 的布尔、checkRange 的整数类型非整数拒绝、EncodeValue 的
// 布尔非数值拒绝、QualityOf 的兜底坏值。

func TestPlatformTypeUnknown(t *testing.T) {
	if dt, ok := PlatformType(99); ok || dt != "" {
		t.Fatalf("PlatformType(99) = %q %v, want empty false", dt, ok)
	}
	// 反向抽查几个已知映射。
	for _, c := range []struct {
		t    byte
		want model.DataType
	}{
		{TypeBoolean, model.TypeBool},
		{TypeSByte, model.TypeInt16},
		{TypeByte, model.TypeUint16},
		{TypeDateTime, model.TypeString},
		{TypeByteString, model.TypeBytes},
	} {
		if dt, ok := PlatformType(c.t); !ok || dt != c.want {
			t.Fatalf("PlatformType(%d) = %q %v, want %q", c.t, dt, ok, c.want)
		}
	}
}

func TestDecodeValueBoolFromNumber(t *testing.T) {
	// 数值解到布尔点位：非零为 true。走 variantNumber 路径而非布尔直读。
	v, err := DecodeValue(Variant{Type: TypeInt32, Int: 1}, model.TypeBool)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !v.Bool {
		t.Fatalf("1 -> bool = false")
	}
	v0, _ := DecodeValue(Variant{Type: TypeInt32, Int: 0}, model.TypeBool)
	if v0.Bool {
		t.Fatalf("0 -> bool = true")
	}
}

func TestDecodeValueStringFromNumber(t *testing.T) {
	// 整数数值转字符串走整数格式（118-119），无符号走无符号格式（121-122）。
	v, err := DecodeValue(Variant{Type: TypeInt32, Int: -42}, model.TypeString)
	if err != nil {
		t.Fatalf("decode int->string: %v", err)
	}
	if got := v.Text; got != "-42" {
		t.Fatalf("int->string = %q", got)
	}
	vu, err := DecodeValue(Variant{Type: TypeUInt32, Uint: 42}, model.TypeString)
	if err != nil {
		t.Fatalf("decode uint->string: %v", err)
	}
	if got := vu.Text; got != "42" {
		t.Fatalf("uint->string = %q", got)
	}
}

func TestVariantNumberBoolViaNumericWant(t *testing.T) {
	// 布尔 Variant 想落到整数点位：经 variantNumber 的布尔分支（1/0）。
	v, err := DecodeValue(Variant{Type: TypeBoolean, Bool: true}, model.TypeInt16)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if n, _ := v.AsFloat(); n != 1 {
		t.Fatalf("bool true -> int = %v", n)
	}
	vf, err := DecodeValue(Variant{Type: TypeBoolean, Bool: false}, model.TypeInt16)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if n, _ := vf.AsFloat(); n != 0 {
		t.Fatalf("bool false -> int = %v", n)
	}
}

func TestCheckRangeIntegerTypesRejectFraction(t *testing.T) {
	// int64/uint64 点位收到带小数的值：必须拒绝而不是截断（205-206/214-215）。
	if _, err := DecodeValue(Variant{Type: TypeDouble, Float: 1.5}, model.TypeInt64); err == nil {
		t.Fatal("1.5 into int64 accepted")
	}
	if _, err := DecodeValue(Variant{Type: TypeDouble, Float: 1.5}, model.TypeUint64); err == nil {
		t.Fatal("1.5 into uint64 accepted")
	}
	// 边界内的大整数仍能通过，不能误杀。
	if _, err := DecodeValue(Variant{Type: TypeDouble, Float: 1 << 40}, model.TypeUint64); err != nil {
		t.Fatalf("2^40 into uint64 rejected: %v", err)
	}
}

func TestEncodeValueBoolRejectsNonNumeric(t *testing.T) {
	// 把字符串写进布尔点位：无法判定数值，必须报错（250-255）。
	if _, err := EncodeValue(model.TypeBool, model.TextValue(model.TypeString, "true")); err == nil {
		t.Fatal("string -> bool accepted")
	}
	// 数值 0 写布尔是允许的（false）。
	if v, err := EncodeValue(model.TypeBool, model.NumValue(model.TypeInt32, 0)); err != nil || v.Bool {
		t.Fatalf("0 -> bool = %+v err=%v", v, err)
	}
}

func TestQualityOfFallbackBad(t *testing.T) {
	// 不匹配任何专用码的坏状态码兜底为 QualityBad（不是 comm/address/stale）。
	if got := QualityOf(StatusBadInternalError); got != model.QualityBad {
		t.Fatalf("internal error -> %s, want Bad", got)
	}
	// 未登记的 Bad 码同样兜底。
	if got := QualityOf(StatusBadNoData); got != model.QualityBad {
		t.Fatalf("no data -> %s, want Bad", got)
	}
}
