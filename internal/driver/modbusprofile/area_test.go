package modbusprofile

import (
	"strings"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// testAliases 是一个代表性厂商区名集合，用于单元测试（机制与具体厂商无关）。
var testAliases = map[string]bool{"d": true, "r": true, "m": true, "s": true, "x": true, "y": true, "t": true, "c": true}

// TestParseAreaTable 解析显式区映射：大小写不敏感、逗号/分号/换行分隔、第三段 octal。
func TestParseAreaTable(t *testing.T) {
	raw := "d=holding:0, M=coil:2048; x=discrete:0:octal\ny=coil:2048:8 ; r=input:100"
	table, err := ParseAreaTable("test", raw, testAliases)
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

// TestParseAreaTableRejects 任何笔误都报错而不是跳过：缺 '='、非法名、重定义标准区、
// 不在集合、重复、格式错、目标区无效、base 越界、第三段非法。
func TestParseAreaTableRejects(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		subst string
	}{
		{"missing =", "d:holding:0", "缺少 '='"},
		{"bad name", "1d=holding:0", "非法"},
		{"redefine canonical", "holding=coil:0", "不能重定义标准"},
		{"not in set", "zz=holding:0", "不在支持集合"},
		{"duplicate", "d=holding:0,d=holding:1", "重复"},
		{"bad format", "d=holding", "格式错误"},
		{"bad target", "d=bogus:0", "无效"},
		{"bad base", "d=holding:abc", "base"},
		{"base range", "d=holding:70000", "base"},
		{"bad third", "d=holding:0:nine", "第三段"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseAreaTable("test", tc.raw, testAliases); err == nil {
				t.Fatalf("raw=%q 应报错", tc.raw)
			} else if !strings.Contains(err.Error(), tc.subst) {
				t.Fatalf("raw=%q 错误 %q 不含 %q", tc.raw, err.Error(), tc.subst)
			}
		})
	}
}

// TestParseAreaTablePrefix 错误文案带厂商 prefix。
func TestParseAreaTablePrefix(t *testing.T) {
	_, err := ParseAreaTable("yaskawa", "zz=holding:0", testAliases)
	if err == nil || !strings.Contains(err.Error(), "yaskawa") {
		t.Fatalf("错误应含 prefix yaskawa: %v", err)
	}
}

// TestOctalLabel 八进制标签仅在标记 octal 的区上生成。
func TestOctalLabel(t *testing.T) {
	table, err := ParseAreaTable("test", "x=discrete:0:octal,d=holding:0", testAliases)
	if err != nil {
		t.Fatalf("ParseAreaTable: %v", err)
	}
	if got := OctalLabel(table, "x", 8); got != "X10" {
		t.Fatalf("OctalLabel(x,8) = %q, want X10", got)
	}
	if got := OctalLabel(table, "d", 8); got != "" {
		t.Fatalf("未标记 octal 的区应返回空串，得 %q", got)
	}
	if got := OctalLabel(table, "x", -1); got != "" {
		t.Fatalf("负 offset 应返回空串，得 %q", got)
	}
}

// TestLookup 厂商区优先，未命中回落标准 Modbus 区，未知返回 false。
func TestLookup(t *testing.T) {
	table, _ := ParseAreaTable("test", "d=holding:4096", testAliases)
	if s, ok := Lookup(table, "d"); !ok || s.Base != 4096 || s.Area != model.MappingHolding {
		t.Fatalf("Lookup(d) = %+v ok=%v", s, ok)
	}
	if s, ok := Lookup(table, "holding"); !ok || s.Area != model.MappingHolding || s.Base != 0 {
		t.Fatalf("标准区 holding 应恒等: %+v ok=%v", s, ok)
	}
	if _, ok := Lookup(table, "zzz"); ok {
		t.Fatal("未知区应返回 ok=false")
	}
}

// TestKeys 返回排序后的全部可用区名（标准 + 厂商别名）。
func TestKeys(t *testing.T) {
	keys := Keys(testAliases)
	want := []string{"c", "coil", "d", "discrete", "holding", "input", "m", "r", "s", "t", "x", "y"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("Keys = %v, want %v", keys, want)
	}
}

// TestSpanTranslate 把区名换成 Modbus 区名并叠加 base。
func TestSpanTranslate(t *testing.T) {
	table, err := ParseAreaTable("test", "d=holding:4096,m=coil:4096,x=discrete:57344:octal", testAliases)
	if err != nil {
		t.Fatalf("ParseAreaTable: %v", err)
	}
	in := []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{
		{ID: "d100", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "m100", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeBool},
		{ID: "x8", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 8, Length: 1, Bit: -1}, DataType: model.TypeBool},
	}}}
	out, err := SpanTranslate(table, in)
	if err != nil {
		t.Fatalf("SpanTranslate: %v", err)
	}
	areas := []string{"holding", "coil", "discrete"}
	offs := []int{4196, 4196, 57352}
	for i, p := range out[0].Points {
		if p.Address.Area != areas[i] || p.Address.Offset != offs[i] {
			t.Fatalf("point %d = %q@%d, want %q@%d", i, p.Address.Area, p.Address.Offset, areas[i], offs[i])
		}
	}
}

// TestTranslateRejects 未知区、字区 bool 缺位号、位区数值、索引溢出都在翻译期报错。
func TestTranslateRejects(t *testing.T) {
	table, err := ParseAreaTable("test", "d=holding:0,m=coil:0,r=holding:65535", testAliases)
	if err != nil {
		t.Fatalf("ParseAreaTable: %v", err)
	}
	cases := []driver.PointRef{
		{ID: "u", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Bit: -1}, DataType: model.TypeUint16},
		{ID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Bit: -1}, DataType: model.TypeBool},
		{ID: "n", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "o", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 1, Bit: -1}, DataType: model.TypeUint16},
	}
	for _, p := range cases {
		if _, err := SpanTranslate(table, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{p}}}); err == nil {
			t.Fatalf("点位 %s 应报错", p.ID)
		}
	}
}

// TestReqTranslate 写入请求的区名同样翻译并叠加 base。
func TestReqTranslate(t *testing.T) {
	table, err := ParseAreaTable("test", "m=coil:4096", testAliases)
	if err != nil {
		t.Fatalf("ParseAreaTable: %v", err)
	}
	out, err := ReqTranslate(table, []driver.WriteRequest{{
		PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 100},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	if err != nil {
		t.Fatalf("ReqTranslate: %v", err)
	}
	if out[0].Address.Area != "coil" || out[0].Address.Offset != 4196 {
		t.Fatalf("write = %q@%d, want coil@4196", out[0].Address.Area, out[0].Address.Offset)
	}
}
