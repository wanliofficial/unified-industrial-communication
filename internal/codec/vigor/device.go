package vigor

import (
	"sort"
	"strings"
)

// Kind 是软元件种类：字设备（读 0x20/写 0x28）或位设备（读 0x21/写 0x29）。
type Kind int

const (
	// KindWord 是字设备：D / SD / R / T / C 的当前值。
	KindWord Kind = iota
	// KindBit 是位设备：X / Y / M / S / SM 的线圈/触点（整点即一位）。
	KindBit
)

func (k Kind) String() string {
	if k == KindBit {
		return "bit"
	}
	return "word"
}

// Device 描述一个软元件区。
type Device struct {
	// Area 是区名（小写）。
	Area string
	// Kind 是字/位种类。
	Kind Kind
	// Name 是中文名。
	Name string
}

// deviceTable 把配置区名（小写）映射到软元件区。键一律小写。
//
// 字设备 D/SD/R/T/C；位设备 X/Y/M/S/SM。位在寄存器（D.b/R.b）不在此表——它是
// 另一条编码路径，由驱动的 address.bit 表达（见 bitOnRegDevice）。
var deviceTable = map[string]Device{
	"d":  {"d", KindWord, "数据寄存器 D"},
	"sd": {"sd", KindWord, "特殊寄存器 SD（D9000~，也可写 d 的 addr≥9000）"},
	"r":  {"r", KindWord, "文件寄存器 R"},
	"t":  {"t", KindWord, "定时器当前值 T"},
	"c":  {"c", KindWord, "计数器当前值 C（C≥200 为 32 位）"},
	"x":  {"x", KindBit, "输入继电器 X（八进制编号）"},
	"y":  {"y", KindBit, "输出继电器 Y（八进制编号）"},
	"m":  {"m", KindBit, "辅助继电器 M（M≥9000 归 SM）"},
	"s":  {"s", KindBit, "步进继电器 S"},
	"sm": {"sm", KindBit, "特殊继电器 SM"},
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

// MaxWords 是一帧能读/写的字数上限（命令码 20H/28H：最多 64 words）。
const MaxWords = 64

// MaxBits 是一帧能读的位数上限（命令码 21H：最多 1024 bits）。
const MaxBits = 1024
