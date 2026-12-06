// 本文件是「软元件表」与「数据格式表」——上位链路的寻址语义全在这里。
//
// 手册把这些做成机型相关的表（KV-8000/7500/5500/Nano 各自的可寻址范围
// 与一次可读写的点数不同）。本实现取 KV Nano 手册给出的表作为公共子集：
// 编号范围以手册为界，一次读写上限按格式区分（16 位格式 1..256、32 位
// 格式 1..128）。真机型号差异由驱动的地址校验兜住（越界回 E0/E1），
// 这里只固化「公共的、可在手册里逐条查到」的那部分。
package keyence

import "fmt"

// Kind 是软元件种类，决定它默认的数据格式与读写的组织方式。
type Kind int

const (
	// KindBit 是继电器/位元件：R/B/MR/LR/CR/VB。不带格式时按位（0/1），
	// 带 .U/.S/.H 时可按「连续 16/32 个接点」当一个字/双字读。
	KindBit Kind = iota
	// KindWord 是 16 位字元件：DM/W/TM/Z/CM/VM/EM/FM/ZF。默认 .U。
	KindWord
	// KindDWord 是 32 位字元件：T/TC/TS/C/CC/CS/CTH/CTC。默认 .D，一个值占 2 字。
	KindDWord
)

// Format 是数据格式尾码（`.S` 等）。空 FormatNone 表示「不带尾码」，
// 此时按软元件默认格式解释。
type Format string

const (
	// FormatNone 不带尾码：继电器按位、字元件按默认（.U / .D）。
	FormatNone Format = ""
	// FormatU 无符号 16 位十进制，5 字符（00000..65535）。
	FormatU Format = ".U"
	// FormatS 有符号 16 位十进制，6 字符（-32768..+32767，0 也带 +）。
	FormatS Format = ".S"
	// FormatH 十六进制 16 位，4 字符（0000..FFFF）。
	FormatH Format = ".H"
	// FormatD 无符号 32 位十进制，10 字符（0000000000..4294967295），占 2 字。
	FormatD Format = ".D"
	// FormatL 有符号 32 位十进制，11 字符（-2147483648..+2147483647），占 2 字。
	FormatL Format = ".L"
)

// width 返回该格式下一个值占的字符数（应答里每个值的定长宽度）。
func (f Format) width() int {
	switch f {
	case FormatNone:
		return 1 // 位
	case FormatU:
		return 5
	case FormatS:
		return 6
	case FormatH:
		return 4
	case FormatD:
		return 10
	case FormatL:
		return 11
	}
	return 1
}

// words 返回该格式下一个值占的字数（16 位 = 1，32 位 = 2，位 = 1/16 字）。
//
// 位格式读一个「字」时是 16 个接点打包成 1 个字；读单个接点只占 1 位，
// 但组织上仍按字边界处理。这里给「按字读位」的宽度：1。
func (f Format) words() int {
	switch f {
	case FormatD, FormatL:
		return 2
	}
	return 1
}

// valid 判断格式尾码是否被本实现识别。
func (f Format) valid() bool {
	switch f {
	case FormatNone, FormatU, FormatS, FormatH, FormatD, FormatL:
		return true
	}
	return false
}

// Area 描述一个可寻址软元件区。
type Area struct {
	// Code 是线上软元件类型码（DM/R/MR/…）。
	Code string
	// Key 是配置里用的规范短名（小写）。
	Key  string
	Kind Kind
	// Name 中文说明。
	Name string
	// Hex 表示编号用十六进制书写（B/VB/W 为真，其余为假）。
	Hex bool
	// Relay 表示 R/MR/LR/CR 的「通道 + 2 位十进制位号」编号（B/VB 是平面
	// 十六进制编号，不算 Relay）。
	Relay bool
	// Default 是不带尾码时的默认格式。
	Default Format
	// Min/Max 是编号范围（含端点）。Relay 区的 Max 是「位号上限前的最大
	// 通道号」，实际最大编号是 Max*100+15。
	Min, Max int
}

// areas 是软元件表。顺序按手册展示：先继电器，再字元件，最后定时器/计数器。
var areas = []Area{
	// 继电器（位）。R/MR/LR/CR 是「通道 + 2 位位号」；B/VB 是十六进制平面编号。
	{Code: "R", Key: "r", Kind: KindBit, Name: "继电器 R", Relay: true, Min: 0, Max: 599},
	{Code: "B", Key: "b", Kind: KindBit, Name: "链路继电器 B", Hex: true, Min: 0, Max: 0x1FFF},
	{Code: "MR", Key: "mr", Kind: KindBit, Name: "内部辅助继电器 MR", Relay: true, Min: 0, Max: 599},
	{Code: "LR", Key: "lr", Kind: KindBit, Name: "锁存继电器 LR", Relay: true, Min: 0, Max: 199},
	{Code: "CR", Key: "cr", Kind: KindBit, Name: "控制继电器 CR", Relay: true, Min: 0, Max: 89},
	{Code: "VB", Key: "vb", Kind: KindBit, Name: "工作继电器 VB", Hex: true, Min: 0, Max: 0x1FFF},

	// 字元件（16 位，默认 .U）。
	{Code: "DM", Key: "dm", Kind: KindWord, Name: "数据内存 DM", Default: FormatU, Min: 0, Max: 32767},
	{Code: "W", Key: "w", Kind: KindWord, Name: "链路寄存器 W", Hex: true, Default: FormatU, Min: 0, Max: 0x3FFF},
	{Code: "EM", Key: "em", Kind: KindWord, Name: "扩展数据内存 EM", Default: FormatU, Min: 0, Max: 32767},
	{Code: "FM", Key: "fm", Kind: KindWord, Name: "扩展数据内存 FM", Default: FormatU, Min: 0, Max: 32767},
	{Code: "ZF", Key: "zf", Kind: KindWord, Name: "扩展文件寄存器 ZF", Default: FormatU, Min: 0, Max: 32767},
	{Code: "TM", Key: "tm", Kind: KindWord, Name: "临时数据内存 TM", Default: FormatU, Min: 0, Max: 511},
	{Code: "Z", Key: "z", Kind: KindWord, Name: "索引寄存器 Z", Default: FormatU, Min: 1, Max: 12},
	{Code: "CM", Key: "cm", Kind: KindWord, Name: "控制内存 CM", Default: FormatU, Min: 0, Max: 8999},
	{Code: "VM", Key: "vm", Kind: KindWord, Name: "工作内存 VM", Default: FormatU, Min: 0, Max: 9999},

	// 定时器/计数器（32 位，默认 .D）。T/C 读一个点返回「接点,当前值,设定值」。
	{Code: "T", Key: "t", Kind: KindDWord, Name: "定时器 T", Default: FormatD, Min: 0, Max: 511},
	{Code: "TC", Key: "tc", Kind: KindDWord, Name: "定时器当前值 TC", Default: FormatD, Min: 0, Max: 511},
	{Code: "TS", Key: "ts", Kind: KindDWord, Name: "定时器设定值 TS", Default: FormatD, Min: 0, Max: 511},
	{Code: "C", Key: "c", Kind: KindDWord, Name: "计数器 C", Default: FormatD, Min: 0, Max: 255},
	{Code: "CC", Key: "cc", Kind: KindDWord, Name: "计数器当前值 CC", Default: FormatD, Min: 0, Max: 255},
	{Code: "CS", Key: "cs", Kind: KindDWord, Name: "计数器设定值 CS", Default: FormatD, Min: 0, Max: 255},
	{Code: "CTH", Key: "cth", Kind: KindDWord, Name: "高速计数器 CTH", Default: FormatD, Min: 0, Max: 3},
	{Code: "CTC", Key: "ctc", Kind: KindDWord, Name: "高速计数器比较值 CTC", Default: FormatD, Min: 0, Max: 7},
}

// Lookup 按规范键查软元件区。
func Lookup(key string) (Area, bool) {
	for _, a := range areas {
		if a.Key == key {
			return a, true
		}
	}
	return Area{}, false
}

// Keys 返回全部规范键（错误信息用）。
func Keys() []string {
	out := make([]string, 0, len(areas))
	for _, a := range areas {
		out = append(out, a.Key)
	}
	return out
}

// FormatKeys 返回全部数据格式尾码（错误信息用）。
func FormatKeys() []string {
	return []string{string(FormatNone), string(FormatU), string(FormatS), string(FormatH), string(FormatD), string(FormatL)}
}

// relayNumber 把「通道 + 位号」合成继电器平面编号（R100 = 通道 1 位 00）。
func relayNumber(channel, bit int) int { return channel*100 + bit }

// deviceText 把一个区 + 编号 + 位号 + 格式合成线上软元件文本。
//
//	DM200.S   → 字元件，编号 200，格式 .S
//	R100      → 继电器，通道 1 位 00（1*100+0），不带格式（位）
//	B7FF      → 十六进制平面编号
func deviceText(a Area, num, bit int, f Format) string {
	var id string
	switch {
	case a.Relay:
		id = fmt.Sprintf("%s%d", a.Code, relayNumber(num, bit))
	case a.Hex:
		id = fmt.Sprintf("%s%X", a.Code, num)
	default:
		id = fmt.Sprintf("%s%d", a.Code, num)
	}
	return id + string(f)
}

// maxPoints 返回该格式下一次可读写的点数上限（16 位 256、32 位 128）。
func maxPoints(f Format) int {
	if f == FormatD || f == FormatL {
		return 128
	}
	return 256
}

// DeviceText 返回软元件在线上帧里的写法（诊断输出用）。继电器按「通道×100+
// 位号」合成平面编号，十六进制区用大写十六进制，其余十进制，再拼接格式尾码。
func DeviceText(a Area, num, bit int, f Format) string {
	return deviceText(a, num, bit, f)
}

// MaxBits 是位格式一次连续读写的点数上限。手册给继电器单帧 256 点的上限。
const MaxBits = 256
