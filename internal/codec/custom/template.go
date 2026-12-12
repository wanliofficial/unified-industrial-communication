// Package custom 实现「配置式原始帧」的编解码：请求帧由模板拼出，应答按
// 固定偏移切片。它不绑定任何厂商规范，服务的是那些**没有公开协议栈**的
// 私有设备——现场唯一能拿到的资料通常就是一段抓包。
//
// # 模板语法
//
// 模板是一串十六进制字节，中间可夹占位符（空白与换行被忽略）：
//
//	01 03 {addr} {count} {crc16}
//
//	{addr}   起始地址，宽度与字节序由配置给出
//	{count}  点数/字节数，宽度与字节序由配置给出
//	{data}   写入的数据（只用于写模板）
//	{crc16}  CRC-16/MODBUS（低字节在前），覆盖它之前的所有字节
//	{sum8}   8 位累加和，覆盖它之前的所有字节
//
// 设计上刻意**不做**表达式、不做条件分支、不做变长帧：一旦模板能编程，
// 它就会长成一门没人维护得动的 DSL。定长应答 + 固定偏移覆盖了抓包能直接
// 读出来的绝大多数私有协议；剩下的（长度字段在帧头中间、应答带变长 TLV）
// 应该走进程外驱动（ext 通道），而不是在这里堆特性。
package custom

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// Token 是模板里的占位符。
type Token int

const (
	TokenLiteral Token = iota
	TokenAddr
	TokenCount
	TokenData
	TokenCRC16
	TokenSum8
)

// Segment 是模板的一段。
type Segment struct {
	Kind Token
	// Lit 仅 Kind == TokenLiteral 时有值。
	Lit []byte
}

// Template 是解析后的模板。
type Template struct {
	Segments []Segment
	// uses 记录模板用到的占位符，供配置期做一致性检查。
	uses map[Token]bool
}

// Uses 报告模板是否引用了某个占位符。
func (t *Template) Uses(k Token) bool { return t.uses[k] }

// Params 是一次渲染的参数。
type Params struct {
	Addr       int
	Count      int
	Data       []byte
	AddrWidth  int
	CountWidth int
	Endian     binary.ByteOrder
}

// Parse 解析模板。
func Parse(s string) (*Template, error) {
	t := &Template{uses: map[Token]bool{}}
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',':
			i++
		case c == '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return nil, fmt.Errorf("custom: 模板在位置 %d 处的 { 没有闭合", i)
			}
			name := strings.ToLower(strings.TrimSpace(s[i+1 : i+end]))
			tok, err := tokenByName(name)
			if err != nil {
				return nil, err
			}
			t.Segments = append(t.Segments, Segment{Kind: tok})
			t.uses[tok] = true
			i += end + 1
		default:
			if i+1 >= len(s) {
				return nil, fmt.Errorf("custom: 位置 %d 处的十六进制不完整（需要两位）", i)
			}
			b, err := strconv.ParseUint(s[i:i+2], 16, 8)
			if err != nil {
				return nil, fmt.Errorf("custom: 位置 %d 处 %q 不是十六进制字节", i, s[i:i+2])
			}
			// 相邻字面量合并成一段，减少渲染时的循环次数。
			if n := len(t.Segments); n > 0 && t.Segments[n-1].Kind == TokenLiteral {
				t.Segments[n-1].Lit = append(t.Segments[n-1].Lit, byte(b))
			} else {
				t.Segments = append(t.Segments, Segment{Kind: TokenLiteral, Lit: []byte{byte(b)}})
			}
			i += 2
		}
	}
	if len(t.Segments) == 0 {
		return nil, fmt.Errorf("custom: 模板为空")
	}
	return t, nil
}

func tokenByName(name string) (Token, error) {
	switch name {
	case "addr", "address", "offset":
		return TokenAddr, nil
	case "count", "qty", "length":
		return TokenCount, nil
	case "data", "payload", "value":
		return TokenData, nil
	case "crc16", "crc":
		return TokenCRC16, nil
	case "sum8", "sum":
		return TokenSum8, nil
	}
	return 0, fmt.Errorf("custom: 未知占位符 {%s}（可用 addr/count/data/crc16/sum8）", name)
}

// Render 按参数拼出完整帧。
func (t *Template) Render(p Params) ([]byte, error) {
	if p.Endian == nil {
		p.Endian = binary.BigEndian
	}
	if p.AddrWidth <= 0 {
		p.AddrWidth = 2
	}
	if p.CountWidth <= 0 {
		p.CountWidth = 2
	}
	out := make([]byte, 0, 16)
	for _, seg := range t.Segments {
		switch seg.Kind {
		case TokenLiteral:
			out = append(out, seg.Lit...)
		case TokenAddr:
			b, err := encodeInt(p.Addr, p.AddrWidth, p.Endian)
			if err != nil {
				return nil, fmt.Errorf("custom: 地址 %d: %w", p.Addr, err)
			}
			out = append(out, b...)
		case TokenCount:
			b, err := encodeInt(p.Count, p.CountWidth, p.Endian)
			if err != nil {
				return nil, fmt.Errorf("custom: 点数 %d: %w", p.Count, err)
			}
			out = append(out, b...)
		case TokenData:
			out = append(out, p.Data...)
		case TokenCRC16:
			crc := CRC16Modbus(out)
			out = append(out, byte(crc), byte(crc>>8))
		case TokenSum8:
			var sum byte
			for _, b := range out {
				sum += b
			}
			out = append(out, sum)
		}
	}
	return out, nil
}

// encodeInt 按宽度与字节序编码非负整数。
//
// 超出宽度时**报错而不是截断**：截断会把「点位配到了 70000」变成一个
// 指向 4464 的合法请求，读到的是另一台设备的另一个量。
func encodeInt(v, width int, order binary.ByteOrder) ([]byte, error) {
	if v < 0 {
		return nil, fmt.Errorf("不能为负")
	}
	switch width {
	case 1:
		if v > 0xFF {
			return nil, fmt.Errorf("超出 1 字节范围（最大 255）")
		}
		return []byte{byte(v)}, nil
	case 2:
		if v > 0xFFFF {
			return nil, fmt.Errorf("超出 2 字节范围（最大 65535）")
		}
		b := make([]byte, 2)
		order.PutUint16(b, uint16(v))
		return b, nil
	case 4:
		if int64(v) > 0xFFFFFFFF {
			return nil, fmt.Errorf("超出 4 字节范围")
		}
		b := make([]byte, 4)
		order.PutUint32(b, uint32(v))
		return b, nil
	}
	return nil, fmt.Errorf("宽度只能是 1/2/4，得到 %d", width)
}

// CRC16Modbus 是 CRC-16/MODBUS（多项式 0xA001 反向、初值 0xFFFF）。
//
// 私有设备里它是出现频率最高的一种校验；与仓库里 Modbus/SL651 用的是同一个
// 算法族，因此这里不另起一份实现，直接给出标准写法。
func CRC16Modbus(b []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, c := range b {
		crc ^= uint16(c)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}
