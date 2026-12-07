// Package modbusprofile 是「厂商软元件区名 → 标准 Modbus 四区 + 地址基准」的
// 通用配置式 profile 机制，供没有确认地址表的厂商（麦格米特、安川 MEMOBUS 等）
// 复用。
//
// 它本身不做 I/O：真正的帧编解码、事务、批读、异常分类全部委托
// internal/driver/modbus 的 tcp/rtu/ascii 三个驱动。本包只做一件通用 Modbus
// 栈做不了的事：把厂商软元件区名（D/M/X/Y/...）翻译到 Modbus 四区并叠加地址
// 基准，然后把点位交给内层 Modbus 驱动。
//
// # 为什么是「配置式」而不是写死区表
//
// 本仓库没有这些厂商「经确认」的软元件地址表：区 → Modbus 区、地址基准、
// X/Y 是否八进制都缺一手依据。按 ADR-0010 §3.3 的约定「没有地址表就不猜」，
// 包**不内置任何厂商区默认 base**，而是由设备配置显式给出：
//
//	labels.areas = "d=holding:0,m=coil:2048,x=discrete:0:octal,y=coil:2048:octal"
//
// 语法：`name=area:base[:octal]`，逗号/分号/换行分隔；area ∈ holding|input|
// coil|discrete；base ≥ 0（Modbus 索引 = base + 点序）；第三段写 `octal` 表示
// 该区点序按八进制命名（仅作 CLI 显示提示，不改 offset）。
//
// 四个标准 Modbus 区（holding/input/coil/discrete）始终恒等映射，无需配置：
// 即便没有厂商地址表，也可以先用标准区名直连，把已知的寄存器映射跑起来。
// 厂商区名则**必须**在 labels.areas 里声明，否则驱动在 Open 时报错——宁可在
// 装配期说清「缺地址表」，也不要让每个采集周期悄悄失败。
package modbusprofile

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

// AreaSpec 描述一个软元件区落到 Modbus 的方式。
type AreaSpec struct {
	Area  model.MappingArea // 目标 Modbus 四区
	Base  int               // 基准偏移：Modbus 索引 = Base + 十进制点序
	Octal bool              // 点序按八进制命名提示（不影响 offset）
}

// canonicalAreas 是四个标准 Modbus 区：恒等映射（base 0、非八进制）。
//
// 它们是 Modbus 的定义，不是对某台设备的猜测，因此不需要 labels.areas。
var canonicalAreas = map[string]AreaSpec{
	string(model.MappingHolding):  {model.MappingHolding, 0, false},
	string(model.MappingInput):    {model.MappingInput, 0, false},
	string(model.MappingCoil):     {model.MappingCoil, 0, false},
	string(model.MappingDiscrete): {model.MappingDiscrete, 0, false},
}

// ParseAreaTable 解析设备 labels.areas。
//
// prefix 只用于错误文案（如 "megmeet" / "yaskawa"）；aliases 是该厂商可被
// 地址层识别、因而可被 labels.areas 赋义的区名集合。空字符串返回空表（合法：
// 此时只能用四个标准 Modbus 区）。任何写错都报错，而不是跳过——配置里的一个
// 笔误若被忽略，表现就是「某个区一直读不到」。
func ParseAreaTable(prefix, raw string, aliases map[string]bool) (map[string]AreaSpec, error) {
	table := map[string]AreaSpec{}
	items := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r'
	})
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, specText, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("%s: labels.areas 项 %q 缺少 '='（语法 name=area:base[:octal]）", prefix, item)
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if !isAreaName(name) {
			return nil, fmt.Errorf("%s: labels.areas 区名 %q 非法（须为小写字母开头的字母/数字/下划线）", prefix, name)
		}
		if _, isCanonical := canonicalAreas[name]; isCanonical {
			return nil, fmt.Errorf("%s: labels.areas 不能重定义标准 Modbus 区 %q（它恒等映射，无需配置）", prefix, name)
		}
		if !aliases[name] {
			return nil, fmt.Errorf("%s: labels.areas 区名 %q 不在支持集合（%s）；点表前缀只识别这些名字",
				prefix, name, strings.Join(aliasNames(aliases), ", "))
		}
		if _, dup := table[name]; dup {
			return nil, fmt.Errorf("%s: labels.areas 区名 %q 重复定义", prefix, name)
		}
		parts := strings.Split(specText, ":")
		if len(parts) < 2 || len(parts) > 3 {
			return nil, fmt.Errorf("%s: labels.areas 项 %q 格式错误（期望 area:base[:octal]）", prefix, item)
		}
		area := model.MappingArea(strings.ToLower(strings.TrimSpace(parts[0])))
		if !area.Valid() {
			return nil, fmt.Errorf("%s: labels.areas 项 %q 的目标区 %q 无效（holding|input|coil|discrete）",
				prefix, item, parts[0])
		}
		base, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || base < 0 || base > 65535 {
			return nil, fmt.Errorf("%s: labels.areas 项 %q 的 base %q 不是 0..65535 的整数",
				prefix, item, parts[1])
		}
		octal := false
		if len(parts) == 3 {
			switch strings.ToLower(strings.TrimSpace(parts[2])) {
			case "octal", "8":
				octal = true
			case "", "dec", "10":
				octal = false
			default:
				return nil, fmt.Errorf("%s: labels.areas 项 %q 的第三段 %q 无效（可省略，或写 octal）",
					prefix, item, parts[2])
			}
		}
		table[name] = AreaSpec{Area: area, Base: base, Octal: octal}
	}
	return table, nil
}

// Lookup 在显式表里查厂商区名；未命中再查标准 Modbus 区。未知区返回 ok=false。
//
// 标准区优先于「显式表」，是因为 ParseAreaTable 已经禁止重定义它们——两者
// 不会冲突，这里把标准区放在兜底只是为了少传一次表。
func Lookup(table map[string]AreaSpec, area string) (AreaSpec, bool) {
	key := strings.ToLower(strings.TrimSpace(area))
	if s, ok := table[key]; ok {
		return s, true
	}
	s, ok := canonicalAreas[key]
	return s, ok
}

// Keys 返回全部可用的区名（四个标准区 + 可配置的厂商区名），已排序。
// 供 CLI/配置界面枚举 address.area。
func Keys(aliases map[string]bool) []string {
	out := make([]string, 0, len(canonicalAreas)+len(aliases))
	for k := range canonicalAreas {
		out = append(out, k)
	}
	for k := range aliases {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsWord 报告该区是否落在 Modbus 字区（保持/输入寄存器）。字区上的 bool 点位
// 必须带位号（读整字取位），位区（线圈/离散输入）则按点寻址、不需要位号。
func (s AreaSpec) IsWord() bool {
	return s.Area == model.MappingHolding || s.Area == model.MappingInput
}

// IsBits 报告该区是否落在 Modbus 位区（线圈/离散输入）。
func (s AreaSpec) IsBits() bool { return s.Area.IsBits() }

// OctalLabel 返回按八进制命名的显示标签（如 offset 8 → "X10"）；该区未标记
// octal 或 offset 为负时返回空串。
//
// 与台达/维控一样只是人类可读提示：平台统一用十进制点序，offset 原样透传，
// 不在这里做进制换算。
func OctalLabel(table map[string]AreaSpec, area string, offset int) string {
	s, ok := Lookup(table, area)
	if !ok || !s.Octal || offset < 0 {
		return ""
	}
	name := strings.ToUpper(strings.TrimSpace(area))
	return name + strconv.FormatInt(int64(offset), 8)
}

// isAreaName 允许小写字母开头、后续字母/数字/下划线的区名。
func isAreaName(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

// aliasNames 返回可配置厂商区名（排序），用于错误提示。
func aliasNames(aliases map[string]bool) []string {
	out := make([]string, 0, len(aliases))
	for k := range aliases {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
