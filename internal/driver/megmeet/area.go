// Package megmeet 实现麦格米特（Megmeet）PLC 的 Modbus 配置式 profile。
//
// 麦格米特的 Modbus 承载（RTU/ASCII/TCP）是标准 Modbus——本包不新写任何帧
// 编解码，也不复制 Modbus 的事务/批读/异常分类。它只做一件通用 modbus 栈做
// 不了的事：把厂商软元件区名（D/M/X/Y/...）翻译到 Modbus 四区并叠加地址基准，
// 然后委托 internal/driver/modbus。
//
// # 为什么是「配置式」而不是写死区表
//
// 与台达（ADR-0007）、维控/信捷（ADR-0008）不同，本仓库没有一份经确认的麦格
// 米特软元件地址表：区 → Modbus 区、地址基准、X/Y 是否八进制都缺一手依据。
// 按 ADR-0010 §3.3 的约定「没有地址表就不猜」，本包**不内置任何厂商区默认
// base**，而是由设备配置显式给出：
//
//	labels.areas = "d=holding:0,m=coil:2048,x=discrete:0:octal,y=coil:2048:octal"
//
// 语法：`name=area:base[:octal]`，逗号/分号/换行分隔；area ∈ holding|input|
// coil|discrete；base ≥ 0（Modbus 索引 = base + 点序）；第三段写 `octal` 表示
// 该区点序按八进制命名（仅作 CLI 显示提示，不改 offset）。
//
// 四个标准 Modbus 区（holding/input/coil/discrete）始终恒等映射，无需配置：
// 即便没有厂商地址表，也可以先用标准区名直连，把已知的寄存器映射跑起来。
// 厂商区名（d/r/m/s/x/y/t/c）则**必须**在 labels.areas 里声明，否则驱动在
// Open 时报错——宁可在装配期说清「缺地址表」，也不要让每个采集周期悄悄失败。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus 的
// tcp/rtu/ascii 三个驱动。
package megmeet

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

// areaSpec 描述一个软元件区落到 Modbus 的方式。
type areaSpec struct {
	Area  model.MappingArea // 目标 Modbus 四区
	Base  int               // 基准偏移：Modbus 索引 = Base + 十进制点序
	Octal bool              // 点序按八进制命名提示（不影响 offset）
}

// canonicalAreas 是四个标准 Modbus 区：恒等映射（base 0、非八进制）。
//
// 它们是 Modbus 的定义，不是对某台设备的猜测，因此不需要 labels.areas。
var canonicalAreas = map[string]areaSpec{
	string(model.MappingHolding):  {model.MappingHolding, 0, false},
	string(model.MappingInput):    {model.MappingInput, 0, false},
	string(model.MappingCoil):     {model.MappingCoil, 0, false},
	string(model.MappingDiscrete): {model.MappingDiscrete, 0, false},
}

// aliasCandidates 是点表地址层能识别、因而可被 labels.areas 赋义的厂商区名
// 前缀（四个标准区之外）。
//
// 为什么必须与 pointtable 的 megmeet 白名单一致：点表在导入期用固定的前缀
// 白名单切分 `area:offset`，写一个不在其中的名字（例如 `sd:0`）根本不会被
// 当成寄存器地址。驱动若允许任意名字，用户会配出一份「Open 通过、导入失败」
// 的配置。这里只放已经能与地址层对齐的常见单字母区名。
var aliasCandidates = map[string]bool{
	"d": true, // 数据寄存器
	"r": true, // 文件/扩展寄存器
	"m": true, // 内部继电器/辅助继电器
	"s": true, // 状态/特殊继电器
	"x": true, // 输入
	"y": true, // 输出
	"t": true, // 定时器
	"c": true, // 计数器
}

// Keys 返回全部可用的区名（四个标准区 + 可配置的厂商区名），已排序。
// 供 CLI/配置界面枚举 address.area。
func Keys() []string {
	out := make([]string, 0, len(canonicalAreas)+len(aliasCandidates))
	for k := range canonicalAreas {
		out = append(out, k)
	}
	for k := range aliasCandidates {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ParseAreaTable 解析设备 labels.areas。
//
// 空字符串返回空表（合法：此时只能用四个标准 Modbus 区）。任何写错都报错，
// 而不是跳过——配置里的一个笔误若被忽略，表现就是「某个区一直读不到」。
func ParseAreaTable(raw string) (map[string]areaSpec, error) {
	table := map[string]areaSpec{}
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
			return nil, fmt.Errorf("megmeet: labels.areas 项 %q 缺少 '='（语法 name=area:base[:octal]）", item)
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if !isAreaName(name) {
			return nil, fmt.Errorf("megmeet: labels.areas 区名 %q 非法（须为小写字母开头的字母/数字/下划线）", name)
		}
		if _, isCanonical := canonicalAreas[name]; isCanonical {
			return nil, fmt.Errorf("megmeet: labels.areas 不能重定义标准 Modbus 区 %q（它恒等映射，无需配置）", name)
		}
		if !aliasCandidates[name] {
			return nil, fmt.Errorf("megmeet: labels.areas 区名 %q 不在支持集合（%s）；点表前缀只识别这些名字",
				name, strings.Join(aliasNames(), ", "))
		}
		if _, dup := table[name]; dup {
			return nil, fmt.Errorf("megmeet: labels.areas 区名 %q 重复定义", name)
		}
		parts := strings.Split(specText, ":")
		if len(parts) < 2 || len(parts) > 3 {
			return nil, fmt.Errorf("megmeet: labels.areas 项 %q 格式错误（期望 area:base[:octal]）", item)
		}
		area := model.MappingArea(strings.ToLower(strings.TrimSpace(parts[0])))
		if !area.Valid() {
			return nil, fmt.Errorf("megmeet: labels.areas 项 %q 的目标区 %q 无效（holding|input|coil|discrete）",
				item, parts[0])
		}
		base, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || base < 0 || base > 65535 {
			return nil, fmt.Errorf("megmeet: labels.areas 项 %q 的 base %q 不是 0..65535 的整数",
				item, parts[1])
		}
		octal := false
		if len(parts) == 3 {
			switch strings.ToLower(strings.TrimSpace(parts[2])) {
			case "octal", "8":
				octal = true
			case "", "dec", "10":
				octal = false
			default:
				return nil, fmt.Errorf("megmeet: labels.areas 项 %q 的第三段 %q 无效（可省略，或写 octal）",
					item, parts[2])
			}
		}
		table[name] = areaSpec{Area: area, Base: base, Octal: octal}
	}
	return table, nil
}

// Lookup 在显式表里查厂商区名；未命中再查标准 Modbus 区。未知区返回 ok=false。
//
// 标准区优先于「显式表」，是因为 ParseAreaTable 已经禁止重定义它们——两者
// 不会冲突，这里把标准区放在兜底只是为了少传一次表。
func Lookup(table map[string]areaSpec, area string) (areaSpec, bool) {
	key := strings.ToLower(strings.TrimSpace(area))
	if s, ok := table[key]; ok {
		return s, true
	}
	s, ok := canonicalAreas[key]
	return s, ok
}

// IsWord 报告该区是否落在 Modbus 字区（保持/输入寄存器）。字区上的 bool 点位
// 必须带位号（读整字取位），位区（线圈/离散输入）则按点寻址、不需要位号。
func (s areaSpec) IsWord() bool {
	return s.Area == model.MappingHolding || s.Area == model.MappingInput
}

// IsBits 报告该区是否落在 Modbus 位区（线圈/离散输入）。
func (s areaSpec) IsBits() bool { return s.Area.IsBits() }

// OctalLabel 返回按八进制命名的显示标签（如 offset 8 → "X10"）；该区未标记
// octal 或 offset 为负时返回空串。
//
// 与台达/维控一样只是人类可读提示：平台统一用十进制点序，offset 原样透传，
// 不在这里做进制换算。
func OctalLabel(table map[string]areaSpec, area string, offset int) string {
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
func aliasNames() []string {
	out := make([]string, 0, len(aliasCandidates))
	for k := range aliasCandidates {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
