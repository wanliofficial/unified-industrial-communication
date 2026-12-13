// Package srtp 实现 GE SRTP（Service Request Transfer Protocol）的纯函数编解码。
//
// # 来源与合规
//
// GE 官方字节级规范（GFK-2224/1856/2225）为 NDA-only，本实现依据**事实标准**：
//   - CISA ICSNPP-GE-SRTP 的 Spicy 解析器（Apache-2.0，字段偏移与字节序）；
//   - 公开论文《Leveraging the SRTP protocol for over-the-network memory
//     acquisition of a GE Fanuc Series 90-30》的表 1/表 4；
//   - Wireshark 解析器 packet-ge-srtp 的报文布局。
//
// 因此驱动描述里必须注明「一手规范为 GE NDA 手册，帧结构依据 CISA 解析器与
// 公开论文还原」，不得声称有公开官方手册。
//
// # 帧结构（固定 56 字节头）
//
//	0     type            0x02 请求 / 0x03 应答
//	2     seq             序号（应答回带）
//	4-5   text length     LE，扩展正文长度；短帧为 0
//	9                     = 0x01
//	17                    = 0x01
//	26-28 秒/分/时        本机时间（短帧可全 0）
//	30    seq             序号重复
//	31    message type    0xC0 请求短帧 / 0xD4 应答短帧
//	36-39 mailbox dst     0x10 0x0E 0x00 0x00
//	40-41 packet/total    = 0x01 0x01
//	42    service request 0x04 读 / 0x07 写
//	43    selector        寄存器类型（%R=0x08、%AI=0x0A…）
//	44-45 index           0 基地址 LE
//	46-47 count           元素个数 LE
//	48-53 inline payload  不超过 6 字节的数据
//	54-55 status          应答状态字
//
// 短帧的数据区只有 6 字节，因此一次最多 3 个 16 位字。超过 6 字节的读写由
// 驱动拆成多条短帧，而不是启用扩展帧——扩展帧的 42..51 字段布局与短帧不同，
// 用同一套偏移去解会把 packet number 当成服务码；拆帧换来的只是多几次往返，
// 拆错字段换来的是一份「合法但错误」的数据。
package srtp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// 帧长与字段常量。
const (
	// HeaderLen 是固定头长度。
	HeaderLen = 56
	// InlinePayload 是短帧内联数据区长度（48..53）。
	InlinePayload = 6

	// TypeRequest / TypeReply 是帧首字节。
	TypeRequest byte = 0x02
	TypeReply   byte = 0x03
	// TypeInitAck 是 56 字节全零握手帧的应答首字节。
	TypeInitAck byte = 0x01

	// MsgShort 是请求短帧；MsgShortAck 是应答短帧。
	MsgShort    byte = 0xC0
	MsgShortAck byte = 0xD4

	// ServiceRead / ServiceWrite 是读写系统内存的服务码。
	ServiceRead  byte = 0x04
	ServiceWrite byte = 0x07
	// ServiceStatus 是读 PLC 状态（探活用）。
	ServiceStatus byte = 0x00
)

// 寄存器类型码（selector，对应偏移 43）。
//
// 同一物理区有「字 / 字节 / 位」三种访问：%R 只有字；%I/%Q/%M/%T/%S/%G 既有
// 字节也有位。选错不会报错，只会把一组位当成字节读出来。
const (
	SelR  byte = 0x08 // %R  16 位寄存器
	SelAI byte = 0x0A // %AI 模拟量输入
	SelAQ byte = 0x0C // %AQ 模拟量输出

	SelByteI byte = 0x10
	SelByteQ byte = 0x12
	SelByteT byte = 0x14
	SelByteM byte = 0x16
	SelByteG byte = 0x38

	SelBitI byte = 0x46
	SelBitQ byte = 0x48
	SelBitT byte = 0x4A
	SelBitM byte = 0x4C
	SelBitS byte = 0x54
	SelBitG byte = 0x56
)

// ErrShortFrame 表示帧不足 56 字节。
var ErrShortFrame = errors.New("srtp: frame shorter than 56 bytes")

// Request 是一次短帧请求。
type Request struct {
	Seq      byte
	Service  byte
	Selector byte
	Index    uint16
	Count    uint16
	Payload  []byte
}

// BuildRequest 组一条 56 字节请求短帧。
func BuildRequest(r Request) ([]byte, error) {
	if len(r.Payload) > InlinePayload {
		return nil, fmt.Errorf("srtp: inline payload %d exceeds %d bytes", len(r.Payload), InlinePayload)
	}
	b := make([]byte, HeaderLen)
	b[0] = TypeRequest
	b[2] = r.Seq
	binary.LittleEndian.PutUint16(b[4:6], 0)
	b[9] = 0x01
	b[17] = 0x01
	b[30] = r.Seq
	b[31] = MsgShort
	b[36], b[37] = 0x10, 0x0e
	b[40], b[41] = 0x01, 0x01
	b[42] = r.Service
	b[43] = r.Selector
	binary.LittleEndian.PutUint16(b[44:46], r.Index)
	binary.LittleEndian.PutUint16(b[46:48], r.Count)
	copy(b[48:54], r.Payload)
	return b, nil
}

// ParseRequest 解析一条请求短帧（内置从站用）。
func ParseRequest(raw []byte) (Request, error) {
	if len(raw) < HeaderLen {
		return Request{}, ErrShortFrame
	}
	if raw[0] != TypeRequest {
		return Request{}, fmt.Errorf("srtp: not a request frame (type 0x%02X)", raw[0])
	}
	textLen := binary.LittleEndian.Uint16(raw[4:6])
	if textLen != 0 {
		return Request{}, fmt.Errorf("srtp: extended request (text length %d) is not supported", textLen)
	}
	r := Request{
		Seq:      raw[30],
		Service:  raw[42],
		Selector: raw[43],
		Index:    binary.LittleEndian.Uint16(raw[44:46]),
		Count:    binary.LittleEndian.Uint16(raw[46:48]),
	}
	if raw[31] == MsgShort {
		r.Payload = append([]byte(nil), raw[48:54]...)
	}
	return r, nil
}

// Reply 是一条应答短帧的解码结果。
type Reply struct {
	Seq     byte
	Status  byte
	Minor   byte
	Payload []byte // 内联数据区 44..49，最多 6 字节
}

// BuildReply 组一条 56 字节应答短帧。
func BuildReply(seq, status, minor byte, payload []byte) ([]byte, error) {
	if len(payload) > InlinePayload {
		return nil, fmt.Errorf("srtp: inline reply payload %d exceeds %d bytes", len(payload), InlinePayload)
	}
	b := make([]byte, HeaderLen)
	b[0] = TypeReply
	b[2] = seq
	b[9] = 0x01
	b[17] = 0x01
	b[30] = seq
	b[31] = MsgShortAck
	b[36], b[37] = 0x10, 0x0e
	b[40], b[41] = 0x01, 0x01
	b[42] = status
	b[43] = minor
	copy(b[44:50], payload)
	return b, nil
}

// ParseReply 解析一条应答短帧（主站用）。
//
// 状态字非 0 不在本函数报错：状态是业务信息，由驱动映射成 error/quality。
func ParseReply(raw []byte) (Reply, error) {
	if len(raw) < HeaderLen {
		return Reply{}, ErrShortFrame
	}
	if raw[0] != TypeReply {
		return Reply{}, fmt.Errorf("srtp: not a reply frame (type 0x%02X)", raw[0])
	}
	return Reply{
		Seq:     raw[30],
		Status:  raw[42],
		Minor:   raw[43],
		Payload: append([]byte(nil), raw[44:50]...),
	}, nil
}

// InitFrame 返回 56 字节全零握手帧。
func InitFrame() []byte { return make([]byte, HeaderLen) }

// IsInitFrame 判断一帧是否全零握手帧。
func IsInitFrame(raw []byte) bool {
	if len(raw) < HeaderLen {
		return false
	}
	for _, b := range raw[:HeaderLen] {
		if b != 0 {
			return false
		}
	}
	return true
}

// InitReply 返回握手应答（首字节 0x01）。
func InitReply() []byte {
	b := make([]byte, HeaderLen)
	b[0] = TypeInitAck
	return b
}

// FrameLen 按 text length 计算一条帧的线长（至少 56）。
func FrameLen(raw []byte) (int, error) {
	if len(raw) < 6 {
		return 0, ErrShortFrame
	}
	n := HeaderLen + int(binary.LittleEndian.Uint16(raw[4:6]))
	if n < HeaderLen {
		return 0, fmt.Errorf("srtp: bad text length")
	}
	return n, nil
}

// Area 描述一个可访问的寄存器区。
type Area struct {
	// Name 是区名（R/AI/AQ/I/Q/M/T/S/G）。
	Name string
	// Selector 是该区按「当前数据类型」使用的 selector。
	Selector byte
	// Word 表示该区只能按 16 位字访问。
	Word bool
	// Bit 表示该区只能按位访问。
	Bit bool
}

// LookupArea 解析区名并按数据类型选择 selector。
//
// word=true 表示点数据类型需要 16 位字访问（非布尔）；false 表示布尔量。
// %R/%AI/%AQ 只有字；%I/%Q/%M/%T/%S/%G 布尔走位 selector，非布尔走字节
// selector。把 %R 上的布尔量当位读会失败——GE 没有「%R 位」这种选择器，
// 必须由用户改用 %M 或读整字后取位。
func LookupArea(name string, word bool) (Area, error) {
	n := strings.ToUpper(strings.TrimSpace(name))
	n = strings.TrimPrefix(n, "%")
	switch n {
	case "R":
		if !word {
			return Area{}, fmt.Errorf("srtp: %%R is word-only; use a word data type or read the word and use bit")
		}
		return Area{Name: n, Selector: SelR, Word: true}, nil
	case "AI":
		if !word {
			return Area{}, fmt.Errorf("srtp: %%AI is word-only")
		}
		return Area{Name: n, Selector: SelAI, Word: true}, nil
	case "AQ":
		if !word {
			return Area{}, fmt.Errorf("srtp: %%AQ is word-only")
		}
		return Area{Name: n, Selector: SelAQ, Word: true}, nil
	case "I":
		if word {
			return Area{Name: n, Selector: SelByteI}, nil
		}
		return Area{Name: n, Selector: SelBitI, Bit: true}, nil
	case "Q":
		if word {
			return Area{Name: n, Selector: SelByteQ}, nil
		}
		return Area{Name: n, Selector: SelBitQ, Bit: true}, nil
	case "M":
		if word {
			return Area{Name: n, Selector: SelByteM}, nil
		}
		return Area{Name: n, Selector: SelBitM, Bit: true}, nil
	case "T":
		if word {
			return Area{Name: n, Selector: SelByteT}, nil
		}
		return Area{Name: n, Selector: SelBitT, Bit: true}, nil
	case "S":
		if word {
			return Area{}, fmt.Errorf("srtp: %%S has no byte selector; use a bool point")
		}
		return Area{Name: n, Selector: SelBitS, Bit: true}, nil
	case "G":
		if word {
			return Area{Name: n, Selector: SelByteG}, nil
		}
		return Area{Name: n, Selector: SelBitG, Bit: true}, nil
	}
	return Area{}, fmt.Errorf("srtp: unknown area %q (want R/AI/AQ/I/Q/M/T/S/G)", name)
}

// SelectorOf 是 LookupArea 的便捷包装，只返回 selector。
func SelectorOf(name string, word bool) (byte, error) {
	a, err := LookupArea(name, word)
	if err != nil {
		return 0, err
	}
	return a.Selector, nil
}

// StatusText 返回常见状态码的文字说明。
//
// 具体码表在 NDA 手册里，这里只覆盖 CISA 解析器与论文公开的 0x00/0x01/0x02/
// 0x03；其余按数值输出，不做猜测。
func StatusText(code byte) string {
	switch code {
	case 0x00:
		return "ok"
	case 0x01:
		return "error"
	case 0x02:
		return "privilege violation"
	case 0x03:
		return "protocol error"
	}
	return fmt.Sprintf("status 0x%02X", code)
}
