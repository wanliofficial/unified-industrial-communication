// Package wecon 实现维控 WeCon PLC 的驱动 profile。
//
// 维控 LX 系列（本包锁 LX5V 约定，见 ADR-0008）的串口（Modbus RTU/ASCII）与
// 网口（Modbus TCP，端口 502）都是标准 Modbus——不新写任何帧编解码。与台达
// 不同，维控把软元件散布到 Modbus 地址空间的高段，本包做两件事：
//
//  1. 软元件区名 → {Modbus 四区, 基准偏移}（见 Lookup）。Modbus 索引 = base +
//     十进制点序。例：M100→coil 4196、D100→holding 4196、X10(八进制)→discrete 57352。
//  2. X/Y 区的八进制命名提示（见 OctalLabel），仅用于 CLI 显示，不改 offset。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus 的
// tcp/rtu/ascii 三个驱动。
package wecon

import (
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

// areaSpec 描述一个软元件区落到 Modbus 的方式。
type areaSpec struct {
	area  model.MappingArea // 目标 Modbus 四区
	base  int               // 基准偏移：Modbus 索引 = base + 十进制点序
	octal bool              // X/Y：点序按八进制命名提示
}

// areaTable 把维控软元件区名映射到 areaSpec。键一律小写。
// 依据 ADR-0008 §2.2（Snet WeCon_Lx5v 映射，多方交叉一致）。
var areaTable = map[string]areaSpec{
	"d":  {model.MappingHolding, 4096, false},  // 数据寄存器
	"r":  {model.MappingHolding, 32768, false}, // 文件寄存器
	"m":  {model.MappingCoil, 4096, false},     // 内部线圈
	"s":  {model.MappingCoil, 49152, false},    // 状态线圈
	"t":  {model.MappingCoil, 0, false},        // 定时器触点
	"c":  {model.MappingCoil, 1536, false},     // 计数器触点
	"td": {model.MappingHolding, 61440, false}, // 定时器当前值
	"tv": {model.MappingHolding, 61440, false}, // 定时器当前值（别名）
	"tc": {model.MappingHolding, 62464, false}, // 计数器当前值
	"cv": {model.MappingHolding, 62464, false}, // 计数器当前值（别名）
	"x":  {model.MappingDiscrete, 57344, true}, // 输入（八进制）
	"y":  {model.MappingCoil, 61440, true},     // 输出（八进制）
}

// Lookup 把维控区名映射到 areaSpec。未知/空区名返回 ok=false。
func Lookup(area string) (areaSpec, bool) {
	s, ok := areaTable[strings.ToLower(strings.TrimSpace(area))]
	return s, ok
}

// IsBits 报告该区是否落在 Modbus 位区（线圈/离散输入）。供 CLI 选择数据类型。
func (s areaSpec) IsBits() bool {
	return s.area == model.MappingCoil || s.area == model.MappingDiscrete
}

// Keys 返回全部维控区名（小写、已排序），供 CLI/配置界面枚举。
func Keys() []string {
	out := make([]string, 0, len(areaTable))
	for k := range areaTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// OctalLabel 返回 X/Y 区的八进制对照标签（如 offset 8 → "X10"），其余区返回空串。
// 仅用于人类可读提示，不参与地址计算：平台统一用十进制点序，offset 原样透传。
func OctalLabel(area string, offset int) string {
	a := strings.ToLower(strings.TrimSpace(area))
	if a != "x" && a != "y" {
		return ""
	}
	if offset < 0 {
		return ""
	}
	return strings.ToUpper(a) + strconv.FormatInt(int64(offset), 8)
}
