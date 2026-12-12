package custom

import (
	"fmt"
	"strings"
)

// ParseHex 把一段抓包文本解析成字节。
//
// 现场拿到的十六进制几乎没有统一格式：Wireshark 的「aa 01 00 02」、串口助手
// 的「AA010002」、某些工具的「0xAA, 0x01, 0x00, 0x02」、或者直接从文档里
// 复制的「AA-01-00-02」。要求人先手动改成一种格式，正是这一步最容易出错，
// 所以这里一次全接受。
//
// 规则：
//   - 空白、逗号、分号、短横线、冒号、下划线都是分隔符；
//   - "0x" / "0X" 前缀被忽略；
//   - 剩下的必须是偶数个十六进制字符。
func ParseHex(s string) ([]byte, error) {
	var digits []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			digits = append(digits, c)
		case c == 'x' || c == 'X':
			// 只吞掉紧跟在 0 后面的 x，避免把 "xx" 之类当成数字。
			if len(digits) > 0 && digits[len(digits)-1] == '0' {
				digits = digits[:len(digits)-1]
			}
		case c == ' ', c == '\t', c == '\r', c == '\n',
			c == ',', c == ';', c == '-', c == ':', c == '_', c == '|':
			// 分隔符
		default:
			return nil, fmt.Errorf("第 %d 个字符 %q 不是十六进制或已知分隔符", i+1, c)
		}
	}
	if len(digits) == 0 {
		return nil, fmt.Errorf("没有十六进制字符")
	}
	if len(digits)%2 != 0 {
		return nil, fmt.Errorf("十六进制字符数 %d 是奇数，无法按字节切分", len(digits))
	}
	out := make([]byte, len(digits)/2)
	for i := 0; i < len(out); i++ {
		hi, err := hexVal(digits[i*2])
		if err != nil {
			return nil, err
		}
		lo, err := hexVal(digits[i*2+1])
		if err != nil {
			return nil, err
		}
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func hexVal(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, fmt.Errorf("%q 不是十六进制字符", c)
}

// FormatFindings 把推断结果排成给人看的文本。
//
// 刻意不打印「置信度」之类的分数：每一条结论要么在全部样本上成立、要么不在，
// 没有中间态。一个百分比只会让人去讨论那个数字。
func FormatFindings(findings []Finding) string {
	if len(findings) == 0 {
		return "没有找到任何结论。\n"
	}
	var b strings.Builder
	for i, f := range findings {
		fmt.Fprintf(&b, "[%d] %s\n    %s\n", i+1, kindLabel(f.Kind), f.Summary)
		if f.Note != "" {
			fmt.Fprintf(&b, "    · %s\n", f.Note)
		}
		if len(f.Labels) > 0 {
			fmt.Fprintf(&b, "    可粘进配置：\n")
			keys := make([]string, 0, len(f.Labels))
			for k := range f.Labels {
				keys = append(keys, k)
			}
			sortStrings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "      \"%s\": \"%s\",\n", k, f.Labels[k])
			}
		}
		if i != len(findings)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func kindLabel(kind string) string {
	switch kind {
	case "length":
		return "长度字段"
	case "checksum":
		return "尾部校验"
	case "prefix":
		return "公共前缀"
	}
	return kind
}

// sortStrings 是插入排序。这里最多 4 个键，没必要为此引入 sort 包。
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
