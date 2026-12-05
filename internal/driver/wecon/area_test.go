package wecon

import "testing"

func TestLookupAreas(t *testing.T) {
	cases := []struct {
		area      string
		wantArea  string // 期望 model 区小写名
		wantBase  int
		wantOctal bool
	}{
		{"d", "holding", 4096, false},
		{"D", "holding", 4096, false},
		{"m", "coil", 4096, false},
		{"M100", "", 0, false}, // 带数字的区名不应命中（区名与偏移分离）
		{"s", "coil", 49152, false},
		{"t", "coil", 0, false},
		{"c", "coil", 1536, false},
		{"td", "holding", 61440, false},
		{"tc", "holding", 62464, false},
		{"x", "discrete", 57344, true},
		{"y", "coil", 61440, true},
	}
	for _, c := range cases {
		spec, ok := Lookup(c.area)
		if c.wantBase == 0 && c.wantArea == "" {
			if ok {
				t.Errorf("Lookup(%q) 期望未命中，却得到 %+v", c.area, spec)
			}
			continue
		}
		if !ok {
			t.Errorf("Lookup(%q) 未命中", c.area)
			continue
		}
		if string(spec.area) != c.wantArea || spec.base != c.wantBase || spec.octal != c.wantOctal {
			t.Errorf("Lookup(%q) = {area:%s base:%d octal:%v}, 期望 {area:%s base:%d octal:%v}",
				c.area, spec.area, spec.base, spec.octal, c.wantArea, c.wantBase, c.wantOctal)
		}
	}
}

func TestKeysSorted(t *testing.T) {
	k := Keys()
	for i := 1; i < len(k); i++ {
		if k[i-1] > k[i] {
			t.Fatalf("Keys 未排序: %v", k)
		}
	}
}

func TestOctalLabelXY(t *testing.T) {
	if got := OctalLabel("x", 8); got != "X10" {
		t.Errorf("OctalLabel(x,8) = %q, 期望 X10", got)
	}
	if got := OctalLabel("d", 8); got != "" {
		t.Errorf("OctalLabel(d,8) = %q, 期望空（非 X/Y）", got)
	}
}
