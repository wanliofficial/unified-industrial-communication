package pccc

import (
	"testing"

	"uic/internal/model"
)

func TestLogicalAddrFromModel(t *testing.T) {
	cases := []struct {
		addr model.Address
		want LogicalAddr
	}{
		{model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 0, Bit: -1},
			LogicalAddr{File: 7, FileType: 0x89, Element: 0, Bit: -1}},
		{model.Address{Kind: model.AddressRegister, Area: "B3", Offset: 100, Bit: 7},
			LogicalAddr{File: 3, FileType: 0x85, Element: 100, Bit: 7}},
		{model.Address{Kind: model.AddressRegister, Area: "T4.ACC", Offset: 0, Bit: -1},
			LogicalAddr{File: 4, FileType: 0x86, Element: 0, SubElement: 2, Bit: -1}},
	}
	for i, c := range cases {
		got, err := LogicalAddrFromModel(c.addr)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if got != c.want {
			t.Fatalf("case %d: got %+v, want %+v", i, got, c.want)
		}
	}
}

func TestLogicalAddrFromModelRejectsNonRegister(t *testing.T) {
	if _, err := LogicalAddrFromModel(model.Address{Kind: model.AddressSymbol, Path: "A"}); err == nil {
		t.Fatal("non-register address must error")
	}
	if _, err := LogicalAddrFromModel(model.Address{Kind: model.AddressRegister}); err == nil {
		t.Fatal("empty area must error")
	}
}

func TestDecodeWordsLittleEndian(t *testing.T) {
	// N7:0 = 0x1092 = 4242 存为小端字节 92 10。
	v, err := DecodeWords([]byte{0x92, 0x10}, model.TypeInt16, "")
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if int16(v.Num) != 4242 {
		t.Fatalf("value = %v, want 4242", v.Num)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	in := model.NumValue(model.TypeInt32, -123456)
	b, err := EncodeWords(in, model.TypeInt32)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(b) != 4 {
		t.Fatalf("len = %d, want 4", len(b))
	}
	out, err := DecodeWords(b, model.TypeInt32, "")
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if int32(out.Num) != -123456 {
		t.Fatalf("roundtrip = %d, want -123456", int32(out.Num))
	}
}

func TestReverse(t *testing.T) {
	if got := Reverse([]byte{1, 2, 3, 4}); got[0] != 4 || got[3] != 1 {
		t.Fatalf("reverse = %v", got)
	}
}
