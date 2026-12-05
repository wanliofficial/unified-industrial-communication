// Package xinje 实现信捷 PLC 的驱动 profile。
//
// 信捷 XC / XD / XL 系列（本包锁 XC + XD/XL 两套，见 ADR-0008）的串口
// （Modbus RTU/ASCII）与网口（Modbus TCP，端口 502）都是标准 Modbus——不新写
// 任何帧编解码。与台达不同，信捷 X/Y/S 区有基准偏移且**随系列不同**，本包按
// Device.Labels["series"]（xc/xd，默认 xd）选表：
//
//   - M/D 恒等（base 0）；X→discrete、Y→coil、S→coil，base 见 seriesTable。
//   - X/Y 八进制命名提示（见 OctalLabel），仅用于 CLI 显示，不改 offset。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus。
// 扩展模块地址（X10000…）与私有 InternalNet 不在本包（ADR-0008 §1/§6）。
package xinje

import (
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

type areaSpec struct {
	area  model.MappingArea
	base  int
	octal bool
}

// seriesTable[series][area] → areaSpec。键：series ∈ {xc, xd}，area ∈ {d,m,s,x,y}。
var seriesTable = map[string]map[string]areaSpec{
	"xc": {
		"d": {model.MappingHolding, 0, false},
		"m": {model.MappingCoil, 0, false},
		"s": {model.MappingCoil, 20480, false},
		"x": {model.MappingDiscrete, 16384, true},
		"y": {model.MappingCoil, 18432, true},
	},
	"xd": {
		"d": {model.MappingHolding, 0, false},
		"m": {model.MappingCoil, 0, false},
		"s": {model.MappingCoil, 28672, false},
		"x": {model.MappingDiscrete, 20480, true},
		"y": {model.MappingCoil, 24576, true},
	},
}

// Lookup 按区名与系列映射。series 空或未知按 xd（默认）。未知区返回 ok=false。
func Lookup(area, series string) (areaSpec, bool) {
	s := strings.ToLower(strings.TrimSpace(series))
	if s != "xc" {
		s = "xd" // 默认
	}
	tbl, ok := seriesTable[s]
	if !ok {
		tbl = seriesTable["xd"]
	}
	spec, ok := tbl[strings.ToLower(strings.TrimSpace(area))]
	return spec, ok
}

// Keys 返回核心信捷区名（小写、已排序）。
func Keys() []string {
	out := []string{"d", "m", "s", "x", "y"}
	sort.Strings(out)
	return out
}

// IsBits 报告该区是否落在 Modbus 位区（线圈/离散输入）。供 CLI 选择数据类型。
func (s areaSpec) IsBits() bool {
	return s.area == model.MappingCoil || s.area == model.MappingDiscrete
}

// OctalLabel 返回 X/Y 的八进制对照标签，其余区返回空串。仅提示，不参与计算。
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
