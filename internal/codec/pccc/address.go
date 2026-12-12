package pccc

import (
	"fmt"
	"strconv"
	"strings"
)

// LogicalAddr 是 PCCC 逻辑地址（文件号 + 类型 + 元素 + 子元素）。
type LogicalAddr struct {
	File       int
	FileType   byte
	Element    int
	SubElement int // Timer/Counter/Control 的结构字索引；位寻址时为字 0
	Bit        int // >=0 表示读取该字的第 Bit 位；-1 表示整字
}

// fileTypeCodes 把文件字母映射到 PCCC 文件类型码。
//
// 来源：1770-RM516 / PCCC 命令集常用表。首次接入某型号时建议用一条真实
// 读帧核对，不同固件对扩展文件（L/S 等）的编码可能不同。
var fileTypeCodes = map[string]byte{
	"O":  0x82, // Output
	"I":  0x83, // Input
	"S":  0x84, // Status
	"B":  0x85, // Binary（位文件）
	"T":  0x86, // Timer
	"C":  0x87, // Counter
	"R":  0x88, // Control
	"N":  0x89, // Integer
	"F":  0x8A, // Float
	"A":  0x8E, // ASCII
	"ST": 0x8D, // String
	"L":  0x91, // Long（扩展）
}

// wordSubElements 返回结构里「整字」子元素的字索引。
// Timer/Counter：PRE=字1、ACC=字2；Control：LEN=字1、POS=字2。
var wordSubElements = map[string]int{
	"PRE": 1,
	"ACC": 2,
	"LEN": 1,
	"POS": 2,
}

// bitSubElements 返回结构里「位」子元素在字 0 中的位号。
//
// SLC 结构字 0 的常见位布局（Timer/Counter/Control）。位语义依赖文件类型，
// 这里按最常见的 Timer/Counter/Control 合并表实现；遇到其它结构请用
// `/n` 显式位地址。
var bitSubElements = map[string]int{
	"EN": 15, "TT": 14, "DN": 13, // Timer
	"CU": 15, "CD": 14, "OV": 12, "UN": 11, // Counter 附加位
	"EU": 14, "EM": 12, "ER": 11, "UL": 10, "IN": 9, "FD": 8, // Control
}

// SubElementIndex 返回结构子元素名对应的字索引。
//
// 仅用于整字子元素（PRE/ACC/LEN/POS）。位子元素请用 SubElementBit。
func SubElementIndex(name string) (int, bool) {
	idx, ok := wordSubElements[normalizeName(name)]
	return idx, ok
}

// SubElementBit 返回位子元素名在字 0 中的位号。
func SubElementBit(name string) (int, bool) {
	bit, ok := bitSubElements[normalizeName(name)]
	return bit, ok
}

func normalizeName(name string) string {
	name = strings.ToUpper(strings.TrimSpace(name))
	i := 0
	for i < len(name) && name[i] >= 'A' && name[i] <= 'Z' {
		i++
	}
	return name[:i]
}

// ParseFileAddr 解析 "N7:0" / "B3:100/7" / "T4:0.ACC" / "T4:0.DN"。
func ParseFileAddr(s string) (LogicalAddr, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return LogicalAddr{}, fmt.Errorf("pccc: empty address")
	}
	subRaw, sep := "", byte(0)
	if i := strings.IndexAny(s, "/."); i >= 0 {
		subRaw = s[i+1:]
		sep = s[i]
		s = s[:i]
	}
	colon := strings.IndexByte(s, ':')
	if colon < 0 {
		return LogicalAddr{}, fmt.Errorf("pccc: address %q needs file:element", s)
	}
	prefix := strings.ToUpper(strings.TrimSpace(s[:colon]))
	rest := s[colon+1:]

	// 文件前缀 = 字母 + 文件号，例如 N7 / ST9 / B3。
	i := 0
	for i < len(prefix) && prefix[i] >= 'A' && prefix[i] <= 'Z' {
		i++
	}
	letter, numPart := prefix[:i], prefix[i:]
	if letter == "" || numPart == "" {
		return LogicalAddr{}, fmt.Errorf("pccc: bad file prefix %q", prefix)
	}
	ft, ok := fileTypeCodes[letter]
	if !ok {
		return LogicalAddr{}, fmt.Errorf("pccc: unknown file type %q", letter)
	}
	fileNum, err := strconv.Atoi(numPart)
	if err != nil || fileNum < 0 || fileNum > 255 {
		return LogicalAddr{}, fmt.Errorf("pccc: bad file number in %q", s)
	}
	elem, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil || elem < 0 || elem > 255 {
		return LogicalAddr{}, fmt.Errorf("pccc: bad element in %q", s)
	}

	a := LogicalAddr{File: fileNum, FileType: ft, Element: elem, Bit: -1}
	if subRaw == "" {
		return a, nil
	}
	if sep == '/' {
		bit, err := strconv.Atoi(strings.TrimSpace(subRaw))
		if err != nil || bit < 0 || bit > 15 {
			return LogicalAddr{}, fmt.Errorf("pccc: bit %q must be 0..15", subRaw)
		}
		a.SubElement = 0
		a.Bit = bit
		return a, nil
	}
	// '.' 结构子元素：整字或位。
	if idx, ok := SubElementIndex(subRaw); ok {
		a.SubElement = idx
		return a, nil
	}
	if bit, ok := SubElementBit(subRaw); ok {
		a.SubElement = 0
		a.Bit = bit
		return a, nil
	}
	return LogicalAddr{}, fmt.Errorf("pccc: unknown sub-element %q", subRaw)
}
