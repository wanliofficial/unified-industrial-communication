// 本文件把「整数值」与「按格式的线上字符串」互转，是上位链路读写的核心。
//
// 每个格式都有**定长**写法（应答里每个值占固定字符数），这正是收包拆值的
// 依据：`.S` 恒 6 字符（含符号，0 也带 `+`）、`.U` 恒 5 字符、`.H` 恒 4 字符。
// 写命令的值也必须按这个宽度发，否则 PLC 判格式错回 E1。
package keyence

import (
	"fmt"
	"strconv"
	"strings"
)

// FormatValue 把一个整数值按格式格式化成线上字符串（写命令用）。
//
//	f=FormatU, v=15025 → "15025"（不足 5 位左补 0）
//	f=FormatS, v=-25400 → "-25400"；v=0 → "+00000"
//	f=FormatH, v=0x1F   → "001F"
//	f=FormatD, v=1<<32 ... → 10 位
//	f=FormatNone（位）, v=true → "1"
func FormatValue(f Format, v int64) (string, error) {
	switch f {
	case FormatNone:
		// 位：0/1。
		if v != 0 && v != 1 {
			return "", fmt.Errorf("keyence: bit value must be 0 or 1, got %d", v)
		}
		return strconv.FormatInt(v, 10), nil
	case FormatU:
		if v < 0 || v > 65535 {
			return "", fmt.Errorf("keyence: .U value %d out of range 0..65535", v)
		}
		return fmt.Sprintf("%05d", v), nil
	case FormatS:
		if v < -32768 || v > 32767 {
			return "", fmt.Errorf("keyence: .S value %d out of range -32768..32767", v)
		}
		return signedStr(v, 5), nil
	case FormatH:
		if v < 0 || v > 0xFFFF {
			return "", fmt.Errorf("keyence: .H value %d out of range 0..65535", v)
		}
		return fmt.Sprintf("%04X", v), nil
	case FormatD:
		if v < 0 || v > 4294967295 {
			return "", fmt.Errorf("keyence: .D value %d out of range 0..4294967295", v)
		}
		return fmt.Sprintf("%010d", v), nil
	case FormatL:
		if v < -2147483648 || v > 2147483647 {
			return "", fmt.Errorf("keyence: .L value %d out of range -2147483648..2147483647", v)
		}
		return signedStr(v, 10), nil
	}
	return "", fmt.Errorf("keyence: unknown format %q", string(f))
}

// signedStr 生成带符号的定长字符串：正数补 `+`、负数用 ASCII 减号，总宽度 digits
// （含符号位）。0 → `+00000`。
func signedStr(v int64, digits int) string {
	if v < 0 {
		return fmt.Sprintf("-%0*d", digits, -v)
	}
	return fmt.Sprintf("+%0*d", digits, v)
}

// ParseValue 把一个按格式的线上字符串解析成整数值（读应答用）。
//
// 位格式返回 0/1；.H 按十六进制；其余按十进制（含符号）。
func ParseValue(f Format, s string) (int64, error) {
	s = strings.TrimSpace(s)
	switch f {
	case FormatNone:
		switch s {
		case "0":
			return 0, nil
		case "1":
			return 1, nil
		}
		return 0, fmt.Errorf("keyence: bit value %q must be 0 or 1", s)
	case FormatU:
		return parseDecInt(s, "U", 0, 65535)
	case FormatS:
		return parseDecInt(s, "S", -32768, 32767)
	case FormatH:
		v, err := strconv.ParseInt(s, 16, 64)
		if err != nil {
			return 0, fmt.Errorf("keyence: .H value %q is not hexadecimal: %w", s, err)
		}
		return v, nil
	case FormatD:
		return parseDecInt(s, "D", 0, 4294967295)
	case FormatL:
		return parseDecInt(s, "L", -2147483648, 2147483647)
	}
	return 0, fmt.Errorf("keyence: unknown format %q", string(f))
}

func parseDecInt(s, tag string, lo, hi int64) (int64, error) {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("keyence: .%s value %q is not decimal: %w", tag, s, err)
	}
	if v < lo || v > hi {
		return 0, fmt.Errorf("keyence: .%s value %d out of range %d..%d", tag, v, lo, hi)
	}
	return v, nil
}

// splitValues 把读应答的数据段按空格拆成一个个定长值字符串。
//
// 上位机是「一问一答」，不会有两条命令的值粘在一起；但帧头/帧尾的噪声
// （上一轮迟到字节）需要在这里被切干净——所以先按空格分词，再交给调用方
// 按格式逐一定宽校验。
func splitValues(data string) []string {
	return strings.Fields(data)
}
