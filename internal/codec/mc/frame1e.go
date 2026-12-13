// A 兼容 1E 帧的纯函数编解码（FX3U-ENET / FX3U-ENET-ADP 等）。
//
// 二进制请求（固定 12 字节头，无长度字段）：
//
//	01|03 | FF | 定时器(2 LE) | 起始软元件号(4 LE) | 软元件码(2 LE) | 点数(1) | 00 | [写入数据]
//	读=0x01、写=0x03；软元件码是两字节 ASCII（'D' ' ' = 0x4420），按小端上线。
//
// 二进制响应（定长，由请求点数决定）：
//
//	80|81 | 结束码(1) | [错误码(1)] | 数据
//	0x81 = 字应答、0x80 = 位应答；结束码非零时紧随 1 字节错误码，无数据。
//
// ASCII 帧是同一组字段的十六进制文本：每字节 2 字符、多字节字段按**大端**
// 书写（定时器/起始号/软元件码），整个报文 24 字符头 + 数据。
//
// 边界与 3E 的做法一致：不在 codec 里猜「对端会不会支持某区」，只做
// 「区名 → 软元件码」的白名单与长度校验；未收录的区直接报错。
package mc

import (
	"encoding/binary"
	"fmt"
	"strings"

	"uic/internal/driver"
)

const (
	// Max1EWords 是单条 1E 请求的字点数上限（FX3U-ENET 手册口径 64 字）。
	Max1EWords = 64

	// Subheader1ERead/Subheader1EWrite 是 1E 二进制副头部。
	Subheader1ERead  byte = 0x01
	Subheader1EWrite byte = 0x03

	// Subheader1EResponseWord/Subheader1EResponseBit 是 1E 应答副头部。
	Subheader1EResponseWord byte = 0x81
	Subheader1EResponseBit  byte = 0x80

	header1ELen = 12
)

// devices1E 是 1E 帧的软元件码表（两字节 ASCII，按小端读成 uint16）。
//
// 与 3E 的差异不只是宽度：FX 的 R 是扩展寄存器（'R '），不是 3E 的文件
// 寄存器 0xAF；W/ZR/SD/SW/B/F/L/SM 等区在 1E 这一代不存在，刻意不映射，
// 配置期报错比发到 PLC 上等一个异常结束码清楚。
var devices1E = map[string]uint16{
	"d":  0x4420, // 'D '
	"r":  0x5220, // 'R '
	"tn": 0x544E, // 'TN'
	"cn": 0x434E, // 'CN'
	"x":  0x5820, // 'X '
	"y":  0x5920, // 'Y '
	"m":  0x4D20, // 'M '
	"s":  0x5320, // 'S '
}

// Lookup1E 按区名查 1E 软元件码。
func Lookup1E(area string) (uint16, bool) {
	code, ok := devices1E[strings.ToLower(area)]
	return code, ok
}

// ByCode1E 按 1E 软元件码反查区名（内置从站解析请求时用）。
func ByCode1E(code uint16) (Device, bool) {
	for area, c := range devices1E {
		if c == code {
			d, ok := Lookup(area)
			return d, ok
		}
	}
	return Device{}, false
}

// Is1EArea 返回区名是否在 1E 帧的支持范围内。
func Is1EArea(area string) bool {
	_, ok := Lookup1E(area)
	return ok
}

// BuildRead1E 构造 1E 字批量读请求。位软元件也按字读：调用方负责把
// 「位起点/位数量」换算成「字起点/字数」，再自行拆位（FX 的位寄存器
// 没有独立的位读命令可跨区复用）。
func BuildRead1E(code uint16, head, points int) ([]byte, error) {
	return build1E(false, code, head, points, nil)
}

// BuildWrite1E 构造 1E 字批量写请求，data 每点 2 字节小端。
func BuildWrite1E(code uint16, head, points int, data []byte) ([]byte, error) {
	if len(data) != points*2 {
		return nil, fmt.Errorf("mc 1e: word write needs %d bytes for %d points, got %d", points*2, points, len(data))
	}
	return build1E(true, code, head, points, data)
}

func build1E(write bool, code uint16, head, points int, data []byte) ([]byte, error) {
	if head < 0 || head > 0xFFFFFF {
		return nil, fmt.Errorf("mc 1e: head device %d out of range 0..%#x", head, 0xFFFFFF)
	}
	if points <= 0 || points > Max1EWords {
		return nil, fmt.Errorf("mc 1e: points %d out of range 1..%d", points, Max1EWords)
	}
	sub := Subheader1ERead
	if write {
		sub = Subheader1EWrite
	}

	raw := make([]byte, header1ELen, header1ELen+len(data))
	raw[0] = sub
	raw[1] = 0xFF
	binary.LittleEndian.PutUint16(raw[2:], DefaultTimer)
	binary.LittleEndian.PutUint32(raw[4:], uint32(head))
	binary.LittleEndian.PutUint16(raw[8:], code)
	raw[10] = byte(points)
	raw[11] = 0x00
	return append(raw, data...), nil
}

// BuildRead1EASCII 构造 1E ASCII 读请求（十六进制文本）。
func BuildRead1EASCII(code uint16, head, points int) ([]byte, error) {
	return build1EASCII(false, code, head, points, nil)
}

// BuildWrite1EASCII 构造 1E ASCII 写请求。
func BuildWrite1EASCII(code uint16, head, points int, data []byte) ([]byte, error) {
	if len(data) != points*2 {
		return nil, fmt.Errorf("mc 1e: word write needs %d bytes for %d points, got %d", points*2, points, len(data))
	}
	return build1EASCII(true, code, head, points, data)
}

func build1EASCII(write bool, code uint16, head, points int, data []byte) ([]byte, error) {
	raw, err := build1E(write, code, head, points, data)
	if err != nil {
		return nil, err
	}
	// ASCII 帧的多字节字段按大端书写：定时器、起始号、软元件码在二进制
	// 缓冲里是小端，这里逐字段翻转后整体转成十六进制文本。
	binary.BigEndian.PutUint16(raw[2:], binary.LittleEndian.Uint16(raw[2:]))
	binary.BigEndian.PutUint32(raw[4:], binary.LittleEndian.Uint32(raw[4:]))
	binary.BigEndian.PutUint16(raw[8:], binary.LittleEndian.Uint16(raw[8:]))
	headText := raw[:header1ELen]
	payload := raw[header1ELen:]

	var b strings.Builder
	b.Grow((len(headText) + len(payload)) * 2)
	for _, v := range headText {
		fmt.Fprintf(&b, "%02X", v)
	}
	// 数据段保持线上字节序（每字低字节在前），与对照实现的 asciize 一致。
	for _, v := range payload {
		fmt.Fprintf(&b, "%02X", v)
	}
	return []byte(b.String()), nil
}

// Frame1EError 是 1E 的异常应答（结束码 + 错误码）。
type Frame1EError struct {
	EndCode   byte
	ErrorCode byte
}

func (e *Frame1EError) Error() string {
	if e.ErrorCode != 0 {
		return fmt.Sprintf("mc 1e: end code %#02x, error code %#02x", e.EndCode, e.ErrorCode)
	}
	return fmt.Sprintf("mc 1e: end code %#02x", e.EndCode)
}

// Kind 把 1E 异常应答归类。1E 的结束码表是设备级枚举，没有公开一手码表
// 时按协议错处理：重发同一请求不会改变结果，但也不能当成链路故障熔断。
func (e *Frame1EError) Kind() driver.ErrorKind {
	return driver.ErrProtocol
}

// ParseResponse1E 解析 1E 应答（二进制；ASCII 由调用方先解码成二进制）。
func ParseResponse1E(raw []byte) ([]byte, error) {
	if len(raw) < 2 {
		return nil, fmt.Errorf("mc 1e: response too short (%d bytes)", len(raw))
	}
	if raw[0] != Subheader1EResponseWord && raw[0] != Subheader1EResponseBit {
		return nil, fmt.Errorf("mc 1e: bad response subheader %#02x", raw[0])
	}
	if raw[1] != 0 {
		err := &Frame1EError{EndCode: raw[1]}
		if len(raw) >= 3 {
			err.ErrorCode = raw[2]
		}
		return nil, err
	}
	return raw[2:], nil
}

// BuildResponse1E 构造 1E 应答（内置从站使用）。ascii 为真时返回十六进制文本。
func BuildResponse1E(ascii bool, endCode, errorCode byte, data []byte) []byte {
	raw := make([]byte, 2, 3+len(data))
	raw[0] = Subheader1EResponseWord
	raw[1] = endCode
	if endCode != 0 {
		raw = append(raw, errorCode)
	} else {
		raw = append(raw, data...)
	}
	if !ascii {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw) * 2)
	for _, v := range raw {
		fmt.Fprintf(&b, "%02X", v)
	}
	return []byte(b.String())
}
