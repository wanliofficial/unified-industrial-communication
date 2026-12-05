package inovancelink

import (
	"sort"
	"strings"
)

// Kind 是软元件种类：字设备（WR/WW）或位设备（BR/BW，本轮不实现）。
type Kind int

const (
	// KindWord 是字设备：D / R / T / C 的当前值。
	KindWord Kind = iota
	// KindBit 是位设备：X / Y / M / S 的触点。本轮只有字设备帧，
	// 位设备会在驱动层被明确拒绝（见代码）。
	KindBit
)

func (k Kind) String() string {
	if k == KindBit {
		return "bit"
	}
	return "word"
}

// Device 描述一个软元件字母。
type Device struct {
	// Letter 是线上字母（大写）。
	Letter byte
	// Kind 是字/位种类。
	Kind Kind
	// Name 是中文名。
	Name string
}

// deviceTable 把配置里的区名（小写）映射到软元件。键一律小写。
//
// T/C 同时有「当前值（字）」与「触点（位）」两面；本包只登记当前值（字）
// 一面。触点需要 BR/BW，本轮不实现（见包注释边界）。
var deviceTable = map[string]Device{
	"d": {'D', KindWord, "数据寄存器 D"},
	"r": {'R', KindWord, "文件寄存器 R"},
	"t": {'T', KindWord, "定时器当前值 T"},
	"c": {'C', KindWord, "计数器当前值 C"},
	"x": {'X', KindBit, "输入继电器 X（八进制编号）"},
	"y": {'Y', KindBit, "输出继电器 Y（八进制编号）"},
	"m": {'M', KindBit, "内部继电器 M"},
	"s": {'S', KindBit, "状态继电器 S"},
}

// Lookup 按区名查软元件。大小写不敏感。未知区名返回 ok=false。
func Lookup(area string) (Device, bool) {
	d, ok := deviceTable[strings.ToLower(strings.TrimSpace(area))]
	return d, ok
}

// Keys 返回全部区名（小写、已排序），供枚举与帮助文本。
func Keys() []string {
	out := make([]string, 0, len(deviceTable))
	for k := range deviceTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
