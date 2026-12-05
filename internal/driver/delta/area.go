// Package delta 实现台达 Delta PLC 的驱动 profile。
//
// Delta DVP/AS/AH 系列的串口（Modbus RTU/ASCII）与网口（Modbus TCP，端口
// 502）都是标准 Modbus——不新写任何帧编解码。本包只做三件 Delta 特有而
// 通用 modbus 栈不默认的事：
//
//  1. 软元件区名（d/r/m/x/y/s/t/c/...）到 Modbus 四区（holding/input/
//     coil/discrete）的映射（见 Lookup）。
//  2. 出厂串口参数（Modbus ASCII、7 数据位、偶校验），由 Meta 的 ConfigFields
//     声明；串口编码（ascii/rtu）由 Device.Labels["encoding"] 选择，默认 ascii。
//  3. X/Y 区的八进制命名提示（见 OctalLabel），仅用于 CLI 显示，不改 offset。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus 的
// tcp/rtu/ascii 三个驱动。
package delta

import (
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

// areaTable 把 Delta 软元件区名映射到 Modbus 四区。键一律小写。
//
// 依据 ADR-0007 §3.3 与 Delta 手册：D/R 是保持寄存器、M/S/Y/T/C 触点是
// 线圈、X 是输入离散量、TD/TC/TN/CN 是当前值字寄存器。
var areaTable = map[string]model.MappingArea{
	"d":  model.MappingHolding,  // 数据寄存器
	"r":  model.MappingHolding,  // 文件寄存器
	"m":  model.MappingCoil,     // 内部线圈
	"s":  model.MappingCoil,     // 辅助继电器
	"y":  model.MappingCoil,     // 输出
	"t":  model.MappingCoil,     // 定时器触点
	"c":  model.MappingCoil,     // 计数器触点
	"x":  model.MappingDiscrete, // 输入
	"td": model.MappingHolding,  // 定时器当前值
	"tc": model.MappingHolding,  // 定时器当前值
	"tn": model.MappingHolding,  // 定时器当前值
	"cn": model.MappingHolding,  // 计数器当前值
}

// Lookup 把 Delta 区名映射到 Modbus 四区。未知/空区名返回 ok=false。
func Lookup(area string) (model.MappingArea, bool) {
	m, ok := areaTable[strings.ToLower(strings.TrimSpace(area))]
	return m, ok
}

// Keys 返回全部 Delta 区名（小写、已排序），供 CLI/配置界面枚举。
func Keys() []string {
	out := make([]string, 0, len(areaTable))
	for k := range areaTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// OctalLabel 返回 X/Y 区的八进制对照标签（如 offset 8 → "X10"），其余区
// 返回空串。仅用于人类可读提示，不参与地址计算：平台统一用十进制点序，
// offset 原样作为 Modbus 索引。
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
