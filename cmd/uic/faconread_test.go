package main

import (
	"testing"

	faconcodec "uic/internal/codec/facon"
	"uic/internal/model"
)

func spanArea(t *testing.T, name string) faconcodec.Area {
	t.Helper()
	a, ok := faconcodec.Lookup(name)
	if !ok {
		t.Fatalf("area %q not found", name)
	}
	return a
}

// 位区布尔量按点号寻址：offset 是点号，不带位号。
func TestFaconReadSpanBitArea(t *testing.T) {
	a := spanArea(t, "m")
	span, err := faconReadSpan(a, 100, -1, 3, model.TypeBool)
	if err != nil {
		t.Fatalf("faconReadSpan: %v", err)
	}
	if len(span.Points) != 3 {
		t.Fatalf("got %d points, want 3", len(span.Points))
	}
	for i, p := range span.Points {
		if p.Address.Offset != 100+i {
			t.Errorf("point %d offset = %d, want %d", i, p.Address.Offset, 100+i)
		}
		if p.Address.Bit != -1 {
			t.Errorf("point %d bit = %d, want -1", i, p.Address.Bit)
		}
		if p.DataType != model.TypeBool {
			t.Errorf("point %d dtype = %s, want bool", i, p.DataType)
		}
	}
	// 位区再给 -bit 是配置错误（点号本身就是一个接点）。
	if _, err := faconReadSpan(a, 100, 3, 1, model.TypeBool); err == nil {
		t.Fatal("bit area with a bit suffix should be rejected")
	}
}

// 字区数值点位按字推进，步长由类型宽度决定。
func TestFaconReadSpanWordArea(t *testing.T) {
	d := spanArea(t, "d")
	span, err := faconReadSpan(d, 12, -1, 3, model.TypeUint16)
	if err != nil {
		t.Fatalf("faconReadSpan: %v", err)
	}
	for i, p := range span.Points {
		if p.Address.Offset != 12+i || p.Address.Length != 1 {
			t.Errorf("point %d = offset %d len %d, want offset %d len 1", i, p.Address.Offset, p.Address.Length, 12+i)
		}
	}

	// uint32 每点占 2 字：0、2。
	span, err = faconReadSpan(d, 0, -1, 2, model.TypeUint32)
	if err != nil {
		t.Fatalf("faconReadSpan u32: %v", err)
	}
	wantOffsets := []int{0, 2}
	for i, p := range span.Points {
		if p.Address.Offset != wantOffsets[i] || p.Address.Length != 2 {
			t.Errorf("u32 point %d = offset %d len %d, want offset %d len 2",
				i, p.Address.Offset, p.Address.Length, wantOffsets[i])
		}
	}
}

// 字区布尔量必须给位号；位区声明为数值类型时 offset 视为字号（W 前缀）。
func TestFaconReadSpanWordBoolAndBitAsWord(t *testing.T) {
	d := spanArea(t, "d")
	if _, err := faconReadSpan(d, 10, -1, 1, model.TypeBool); err == nil {
		t.Fatal("word-area bool without a bit should be rejected")
	}
	span, err := faconReadSpan(d, 10, 3, 1, model.TypeBool)
	if err != nil {
		t.Fatalf("faconReadSpan word bool: %v", err)
	}
	if p := span.Points[0]; p.Address.Offset != 10 || p.Address.Bit != 3 {
		t.Errorf("word bool = offset %d bit %d, want offset 10 bit 3", p.Address.Offset, p.Address.Bit)
	}

	y := spanArea(t, "y")
	span, err = faconReadSpan(y, 8, -1, 1, model.TypeUint16)
	if err != nil {
		t.Fatalf("faconReadSpan bit-as-word: %v", err)
	}
	if p := span.Points[0]; p.Address.Area != "y" || p.Address.Offset != 8 || p.DataType != model.TypeUint16 {
		t.Errorf("bit-as-word = %+v, want area y offset 8 uint16", p)
	}
}

func TestFaconReadSpanRejectsZeroQty(t *testing.T) {
	a := spanArea(t, "m")
	if _, err := faconReadSpan(a, 0, -1, 0, model.TypeBool); err == nil {
		t.Fatal("qty 0 should be rejected")
	}
}
