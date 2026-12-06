package megmeet

import (
	"strings"
	"testing"

	"uic/internal/model"
)

// TestParseAreaTable 解析显式区映射：大小写不敏感、逗号/分号/换行分隔、
// 第三段 octal。
func TestParseAreaTable(t *testing.T) {
	raw := "d=holding:0, M=coil:2048; x=discrete:0:octal\ny=coil:2048:8 ; r=input:100"
	table, err := ParseAreaTable(raw)
	if err != nil {
		t.Fatalf("ParseAreaTable: %v", err)
	}
	if len(table) != 5 {
		t.Fatalf("table = %+v, want 5 entries", table)
	}
	cases := []struct {
		name  string
		area  model.MappingArea
		base  int
		octal bool
	}{
		{"d", model.MappingHolding, 0, false},
		{"m", model.MappingCoil, 2048, false},
		{"x", model.MappingDiscrete, 0, true},
		{"y", model.MappingCoil, 2048, true},
		{"r", model.MappingInput, 100, false},
	}
	for _, tc := range cases {
		got, ok := table[tc.name]
		if !ok {
			t.Fatalf("table 缺 %q", tc.name)
		}
		if got.Area != tc.area || got.Base != tc.base || got.Octal != tc.octal {
			t.Fatalf("%q = %+v, want {%s %d %v}", tc.name, got, tc.area, tc.base, tc.octal)
		}
	}
}

// TestParseAreaTableEmpty 空/仅分隔符返回空表（合法：只用标准 Modbus 区）。
func TestParseAreaTableEmpty(t *testing.T) {
	for _, raw := range []string{"", "  ", ",,;;\n"} {
		table, err := ParseAreaTable(raw)
		if err != nil {
			t.Fatalf("ParseAreaTable(%q): %v", raw, err)
		}
		if len(table) != 0 {
			t.Fatalf("ParseAreaTable(%q) = %+v, want empty", raw, table)
		}
	}
}

// TestParseAreaTableRejects 变异体：每个写错的配置都必须在解析期报错，
// 而不是被静默忽略。
func TestParseAreaTableRejects(t *testing.T) {
	cases := map[string]string{
		"缺等号":      "d",
		"缺 base":   "d=holding",
		"字段过多":     "d=holding:0:octal:extra",
		"目标区无效":    "d=bogus:0",
		"base 负数":  "d=holding:-1",
		"base 越界":  "d=holding:70000",
		"base 非整数": "d=holding:abc",
		"第三段无效":    "d=holding:0:dunno",
		"重复定义":     "d=holding:0,d=coil:1",
		"重定义标准区":   "holding=coil:0",
		"不支持的区名":   "sd=holding:0",
		"非法区名":     "@=holding:0",
		"空区名":      "=holding:0",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseAreaTable(raw); err == nil {
				t.Fatalf("ParseAreaTable(%q) 应报错", raw)
			}
		})
	}
}

// TestLookup 厂商区名查显式表，标准区名恒等兜底，大小写不敏感。
func TestLookup(t *testing.T) {
	table, err := ParseAreaTable("d=holding:4096")
	if err != nil {
		t.Fatalf("ParseAreaTable: %v", err)
	}
	if s, ok := Lookup(table, "D"); !ok || s.Area != model.MappingHolding || s.Base != 4096 {
		t.Fatalf("Lookup(D) = %+v, %v", s, ok)
	}
	if s, ok := Lookup(table, "holding"); !ok || s.Area != model.MappingHolding || s.Base != 0 {
		t.Fatalf("Lookup(holding) = %+v, %v", s, ok)
	}
	if s, ok := Lookup(table, "coil"); !ok || s.Area != model.MappingCoil {
		t.Fatalf("Lookup(coil) = %+v, %v", s, ok)
	}
	if _, ok := Lookup(table, "m"); ok {
		t.Fatal("未配置的 m 不应命中")
	}
}

// TestOctalLabel 只有标记 octal 的区才给出八进制显示标签，且不改 offset。
func TestOctalLabel(t *testing.T) {
	table, err := ParseAreaTable("x=discrete:0:octal,y=coil:8:octal,d=holding:0")
	if err != nil {
		t.Fatalf("ParseAreaTable: %v", err)
	}
	if got := OctalLabel(table, "x", 8); got != "X10" {
		t.Fatalf("OctalLabel(x,8) = %q, want X10", got)
	}
	if got := OctalLabel(table, "y", 9); got != "Y11" {
		t.Fatalf("OctalLabel(y,9) = %q, want Y11", got)
	}
	for _, area := range []string{"d", "holding", "unknown"} {
		if got := OctalLabel(table, area, 8); got != "" {
			t.Fatalf("OctalLabel(%s,8) = %q, want empty", area, got)
		}
	}
	if got := OctalLabel(table, "x", -1); got != "" {
		t.Fatalf("OctalLabel(x,-1) = %q, want empty", got)
	}
}

// TestKeys 枚举包含四个标准区和全部可配置厂商区名。
func TestKeys(t *testing.T) {
	keys := Keys()
	want := []string{"c", "coil", "d", "discrete", "holding", "input", "m", "r", "s", "t", "x", "y"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("Keys() = %v, want %v", keys, want)
	}
}
