package xinje

import "testing"

func TestLookupSeries(t *testing.T) {
	// XC 系列
	cases := []struct {
		series, area string
		wantArea     string
		wantBase     int
		wantOctal    bool
	}{
		{"xc", "d", "holding", 0, false},
		{"xc", "m", "coil", 0, false},
		{"xc", "x", "discrete", 16384, true},
		{"xc", "y", "coil", 18432, true},
		{"xc", "s", "coil", 20480, false},
		{"xd", "x", "discrete", 20480, true},
		{"xd", "y", "coil", 24576, true},
		{"xd", "s", "coil", 28672, false},
		{"", "m", "coil", 0, false}, // 空系列默认 XD
	}
	for _, c := range cases {
		spec, ok := Lookup(c.area, c.series)
		if !ok {
			t.Errorf("Lookup(%q,%q) 未命中", c.area, c.series)
			continue
		}
		if string(spec.area) != c.wantArea || spec.base != c.wantBase || spec.octal != c.wantOctal {
			t.Errorf("Lookup(%q,%q) = {%s base:%d octal:%v}, 期望 {%s base:%d octal:%v}",
				c.area, c.series, spec.area, spec.base, spec.octal, c.wantArea, c.wantBase, c.wantOctal)
		}
	}
	if _, ok := Lookup("q", "xd"); ok {
		t.Error("未知区 q 不应命中")
	}
}

func TestOctalLabelXY(t *testing.T) {
	if got := OctalLabel("y", 8); got != "Y10" {
		t.Errorf("OctalLabel(y,8) = %q, 期望 Y10", got)
	}
	if got := OctalLabel("m", 8); got != "" {
		t.Errorf("OctalLabel(m,8) = %q, 期望空", got)
	}
}
