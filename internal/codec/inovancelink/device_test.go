package inovancelink

import "testing"

// TestLookupDevice 区名映射到软元件字母与字/位种类。
func TestLookupDevice(t *testing.T) {
	cases := []struct {
		area   string
		letter byte
		kind   Kind
	}{
		{"d", 'D', KindWord}, {"r", 'R', KindWord}, {"t", 'T', KindWord}, {"c", 'C', KindWord},
		{"x", 'X', KindBit}, {"y", 'Y', KindBit}, {"m", 'M', KindBit}, {"s", 'S', KindBit},
	}
	for _, tc := range cases {
		dev, ok := Lookup(tc.area)
		if !ok {
			t.Fatalf("Lookup(%q) not found", tc.area)
		}
		if dev.Letter != tc.letter {
			t.Fatalf("Lookup(%q).Letter = %c, want %c", tc.area, dev.Letter, tc.letter)
		}
		if dev.Kind != tc.kind {
			t.Fatalf("Lookup(%q).Kind = %v, want %v", tc.area, dev.Kind, tc.kind)
		}
	}
	if _, ok := Lookup("zz"); ok {
		t.Fatal("Lookup(zz) should fail")
	}
	if len(Keys()) != 8 {
		t.Fatalf("Keys() = %v, want 8 entries", Keys())
	}
}
