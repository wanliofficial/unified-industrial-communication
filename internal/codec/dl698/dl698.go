// Package dl698 实现 DL/T 698.45-2017 的链路层与 A-XDR 数据类型编解码。
//
// # 来源
//
// 本包依据仓库内标准原文 `protocol-standards/DLT698.45-2017…pdf`：
//   - 表 24/表 25：通用数据类型标记（tag）；
//   - 附录 A：CRC-16/X-25 查表算法（初值 0xFFFF、结果取反、低字节在前）；
//   - 附录 D：登录 / 建立应用连接 / 读取对象属性的金样本 APDU。
//
// # 链路帧
//
//	68 | L(2, LE) | C | A | HCS(2) | APDU | FCS(2) | 16
//
// L 是「除起始符 68 与结束符 16 之外的帧长度」，含 L 自身；HCS 覆盖
// L+C+A，FCS 覆盖 L+C+A+HCS+APDU，两者都是 CRC-16/X-25、低字节在前。
//
// 地址域 A = SA(1 字节头 + N 字节压缩 BCD，低字节在前) + CA(1 字节)。
//
// # 能力边界
//
// 只做无安全（NullSecurity）的 GET-Request-Normal；不做分帧传输、不做
// SET/ACTION、不做安全层、不做记录型对象与代理。数组/结构体按 A-XDR 递归
// 解码，但驱动只取标量或显式下标的数组元素——把「总及费率」当成一个数
// 静默取第 0 项，是这套协议最典型的假绿。
package dl698

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// 链路常量。
const (
	Start byte = 0x68
	End   byte = 0x16

	// ControlLink 是链路管理（功能码 1）；ControlData 是用户数据（功能码 3）。
	// 高位是 DIR/PRM/分帧/扰码，这里只按金样本取 0x81/0x83；解析时只校验
	// 低 3 位功能码，避免把「DIR/PRM 位定义与样本不一致」变成硬失败。
	ControlLink byte = 0x81
	ControlData byte = 0x83
)

// A-XDR 通用数据类型标记（表 24）。
const (
	TagNull           byte = 0
	TagArray          byte = 1
	TagStructure      byte = 2
	TagBool           byte = 3
	TagBitString      byte = 4
	TagDoubleLong     byte = 5
	TagDoubleLongU    byte = 6
	TagOctetString    byte = 9
	TagVisibleString  byte = 10
	TagUTF8String     byte = 12
	TagInteger        byte = 15
	TagLong           byte = 16
	TagUnsigned       byte = 17
	TagLongUnsigned   byte = 18
	TagLong64         byte = 20
	TagLong64Unsigned byte = 21
	TagEnum           byte = 22
	TagFloat32        byte = 23
	TagFloat64        byte = 24
	TagDateTime       byte = 25
	TagDate           byte = 26
	TagTime           byte = 27
	TagDateTimeS      byte = 28
	TagOI             byte = 80
	TagOAD            byte = 81
	TagROAD           byte = 82
	TagOMD            byte = 83
	TagTSA            byte = 85
	TagMAC            byte = 86
)

// crcTable 由附录 A.2 的生成算法在 init 时算出（多项式 0x8408）。
var crcTable [256]uint16

func init() {
	for b := 0; b < 256; b++ {
		v := uint16(b)
		for i := 0; i < 8; i++ {
			if v&1 != 0 {
				v = (v >> 1) ^ 0x8408
			} else {
				v >>= 1
			}
		}
		crcTable[b] = v
	}
}

// CRC 计算 CRC-16/X-25（附录 A.1）：初值 0xFFFF，结果取反。
func CRC(data []byte) uint16 {
	fcs := uint16(0xFFFF)
	for _, b := range data {
		fcs = (fcs >> 8) ^ crcTable[(fcs^uint16(b))&0xFF]
	}
	return fcs ^ 0xFFFF
}

// AppendCRC 追加低字节在前的 2 字节校验。
func AppendCRC(dst, data []byte) []byte {
	f := CRC(data)
	return append(dst, byte(f), byte(f>>8))
}

// VerifyCRC 校验 data 末尾两字节是否为前段的 CRC（低字节在前）。
func VerifyCRC(data []byte) error {
	if len(data) < 3 {
		return errors.New("dl698: data too short for CRC")
	}
	body, tail := data[:len(data)-2], data[len(data)-2:]
	want := uint16(tail[0]) | uint16(tail[1])<<8
	if got := CRC(body); got != want {
		return fmt.Errorf("dl698: CRC mismatch (got %04X want %04X)", got, want)
	}
	return nil
}

// Frame 是一条链路帧的语义形式。
type Frame struct {
	Control  byte
	SA       []byte // SA 地址字节（不含长度/类型头）
	AddrType byte   // 0 单地址、1 通配、2 组、3 广播
	CA       byte
	APDU     []byte
}

// BuildFrame 组一条完整链路帧。
func BuildFrame(f Frame) ([]byte, error) {
	if len(f.SA) == 0 || len(f.SA) > 16 {
		return nil, fmt.Errorf("dl698: SA length %d out of 1..16", len(f.SA))
	}
	header := byte(len(f.SA)-1) | (f.AddrType&0x03)<<6
	addr := []byte{header}
	// 线上低字节在前：SA 的压缩 BCD 是高位在前，整体反序后发。
	for i := len(f.SA) - 1; i >= 0; i-- {
		addr = append(addr, f.SA[i])
	}
	addr = append(addr, f.CA)

	// L = L(2) + C(1) + A + HCS(2) + APDU + FCS(2)。
	l := 2 + 1 + len(addr) + 2 + len(f.APDU) + 2
	if l > 0x3FFF {
		return nil, fmt.Errorf("dl698: frame length %d exceeds 14-bit length field", l)
	}
	head := make([]byte, 2)
	binary.LittleEndian.PutUint16(head, uint16(l))
	head = append(head, f.Control)
	head = append(head, addr...)
	head = AppendCRC(head, head)

	body := append(head, f.APDU...)
	body = AppendCRC(body, body)
	out := append([]byte{Start}, body...)
	out = append(out, End)
	return out, nil
}

// ParseFrame 解析一条完整链路帧。
func ParseFrame(raw []byte) (Frame, error) {
	if len(raw) < 1+2+1+2+2+2+1 || raw[0] != Start || raw[len(raw)-1] != End {
		return Frame{}, fmt.Errorf("dl698: bad frame delimiters (len %d)", len(raw))
	}
	l := int(binary.LittleEndian.Uint16(raw[1:3]))
	if l != len(raw)-2 {
		return Frame{}, fmt.Errorf("dl698: length field %d, frame body %d", l, len(raw)-2)
	}
	// FCS 覆盖 L..APDU（不含 68、FCS、16）。
	fcsAt := len(raw) - 3
	if err := VerifyCRC(raw[1 : fcsAt+2]); err != nil {
		return Frame{}, err
	}
	body := raw[1:fcsAt]
	if len(body) < 1+1+1+2 {
		return Frame{}, fmt.Errorf("dl698: frame body too short")
	}
	c := body[2]
	addrStart := 3
	header := body[addrStart]
	n := int(header&0x0f) + 1
	if len(body) < addrStart+1+n+1+2 {
		return Frame{}, fmt.Errorf("dl698: truncated address")
	}
	// HCS 覆盖 L+C+A。
	hcsAt := addrStart + 1 + n + 1
	if err := VerifyCRC(body[:hcsAt+2]); err != nil {
		return Frame{}, err
	}
	saWire := body[addrStart+1 : addrStart+1+n]
	sa := make([]byte, n)
	for i := range saWire {
		sa[i] = saWire[n-1-i] // 线上低字节在前 → 还原高位在前
	}
	ca := body[addrStart+1+n]
	apdu := body[hcsAt+2:]
	return Frame{Control: c, AddrType: header >> 6, SA: sa, CA: ca, APDU: apdu}, nil
}

// FunctionCode 返回控制域低 3 位。
func FunctionCode(c byte) byte { return c & 0x07 }

// EncodeSA 把十进制地址编码成压缩 BCD（高位在前，字节内部高半字节是高位数字）。
func EncodeSA(addr string) ([]byte, error) {
	d := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, addr)
	if d == "" {
		return nil, fmt.Errorf("dl698: empty server address")
	}
	if len(d)%2 != 0 {
		d = "0" + d
	}
	if len(d)/2 > 16 {
		return nil, fmt.Errorf("dl698: server address longer than 16 bytes")
	}
	out := make([]byte, len(d)/2)
	for i := 0; i < len(out); i++ {
		out[i] = (d[i*2]-'0')<<4 | (d[i*2+1] - '0')
	}
	return out, nil
}

// FormatSA 把压缩 BCD 还原成十进制字符串。
func FormatSA(b []byte) string {
	var sb strings.Builder
	for _, v := range b {
		sb.WriteByte('0' + (v>>4)&0x0f)
		sb.WriteByte('0' + v&0x0f)
	}
	return strings.TrimLeft(sb.String(), "0")
}

// OAD 是对象属性描述符（OI 2 字节 + 属性 1 字节 + 索引 1 字节）。
type OAD struct {
	OI    uint16
	Attr  byte
	Index byte
}

// ParseOAD 接受 `40010200`、`4001:2:0` 或 `4001-02-00` 三种写法。
func ParseOAD(s string) (OAD, error) {
	t := strings.TrimSpace(s)
	if len(t) == 8 && !strings.ContainsAny(t, ":-") {
		v, err := strconv.ParseUint(t, 16, 32)
		if err != nil {
			return OAD{}, fmt.Errorf("dl698: bad OAD %q: %w", s, err)
		}
		return OAD{OI: uint16(v >> 16), Attr: byte(v >> 8), Index: byte(v)}, nil
	}
	parts := strings.FieldsFunc(t, func(r rune) bool { return r == ':' || r == '-' })
	if len(parts) != 3 {
		return OAD{}, fmt.Errorf("dl698: bad OAD %q (want 8 hex chars or OI:attr:index)", s)
	}
	oi, err := strconv.ParseUint(parts[0], 16, 16)
	if err != nil {
		return OAD{}, fmt.Errorf("dl698: bad OI %q", parts[0])
	}
	attr, err := strconv.ParseUint(parts[1], 16, 8)
	if err != nil {
		return OAD{}, fmt.Errorf("dl698: bad attribute %q", parts[1])
	}
	idx, err := strconv.ParseUint(parts[2], 16, 8)
	if err != nil {
		return OAD{}, fmt.Errorf("dl698: bad index %q", parts[2])
	}
	return OAD{OI: uint16(oi), Attr: byte(attr), Index: byte(idx)}, nil
}

// Bytes 返回 OAD 的 4 字节线上形式。
func (o OAD) Bytes() []byte {
	return []byte{byte(o.OI >> 8), byte(o.OI), o.Attr, o.Index}
}

// String 返回 8 位十六进制。
func (o OAD) String() string { return fmt.Sprintf("%04X%02X%02X", o.OI, o.Attr, o.Index) }

// BuildGETNormal 组 GET-Request-Normal（附录 D.3.1）。
func BuildGETNormal(piid byte, oad OAD) []byte {
	return append([]byte{0x05, 0x01, piid}, append(oad.Bytes(), 0x00)...)
}

// BuildLinkLogin 组 LINK-Request 登录（附录 D.1.1）。
//
// dateTime 必须是 10 字节 date_time；heartbeat 单位秒。
func BuildLinkLogin(piid byte, heartbeat uint16, dateTime []byte) ([]byte, error) {
	if len(dateTime) != 10 {
		return nil, fmt.Errorf("dl698: date_time must be 10 bytes, got %d", len(dateTime))
	}
	apdu := []byte{0x01, piid, 0x00}
	apdu = binary.BigEndian.AppendUint16(apdu, heartbeat)
	apdu = append(apdu, dateTime...)
	return apdu, nil
}

// BuildConnect 组 CONNECT-Request（附录 D.2）。
func BuildConnect(piid byte) []byte {
	apdu := []byte{0x02, piid}
	apdu = append(apdu, 0x00, 0x10) // 期望应用层协议版本
	apdu = append(apdu, repeat(0xFF, 8)...)
	apdu = append(apdu, repeat(0xFF, 16)...)
	apdu = append(apdu, 0x04, 0x00) // 客户机发送帧最大尺寸
	apdu = append(apdu, 0x04, 0x00) // 客户机接收帧最大尺寸
	apdu = append(apdu, 0x01)       // 接收窗口
	apdu = append(apdu, 0x04, 0x00) // 最大 APDU
	apdu = append(apdu, 0x00, 0x00, 0x00, 0x64)
	apdu = append(apdu, 0x00) // NullSecurity
	apdu = append(apdu, 0x00) // 无时间标签
	return apdu
}

func repeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

// Data 是 A-XDR Data 的解码结果。
type Data struct {
	Tag   byte
	Bool  bool
	Num   float64
	Text  string
	Bytes []byte
	Elems []Data
}

// ParseData 解一个 Data，返回值与占用字节数。
func ParseData(b []byte, depth int) (Data, int, error) {
	if depth > 8 {
		return Data{}, 0, fmt.Errorf("dl698: nesting deeper than 8")
	}
	if len(b) < 1 {
		return Data{}, 0, fmt.Errorf("dl698: empty Data")
	}
	tag := b[0]
	rest := b[1:]
	switch tag {
	case TagNull:
		return Data{Tag: tag}, 1, nil
	case TagArray, TagStructure:
		if len(rest) < 1 {
			return Data{}, 0, fmt.Errorf("dl698: truncated %s", kindName(tag))
		}
		n := int(rest[0])
		rest = rest[1:]
		elems := make([]Data, 0, n)
		used := 0
		for i := 0; i < n; i++ {
			d, w, err := ParseData(rest, depth+1)
			if err != nil {
				return Data{}, 0, err
			}
			elems = append(elems, d)
			rest = rest[w:]
			used += w
		}
		return Data{Tag: tag, Elems: elems}, used + 2, nil
	case TagBool:
		if len(rest) < 1 {
			return Data{}, 0, fmt.Errorf("dl698: truncated bool")
		}
		return Data{Tag: tag, Bool: rest[0] != 0}, 2, nil
	case TagDoubleLong:
		v, w, err := readUint(rest, 4)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: float64(int32(v))}, w + 1, nil
	case TagDoubleLongU:
		v, w, err := readUint(rest, 4)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: float64(uint32(v))}, w + 1, nil
	case TagOctetString:
		return readBytes(tag, rest)
	case TagVisibleString, TagUTF8String:
		d, w, err := readBytes(tag, rest)
		if err != nil {
			return Data{}, 0, err
		}
		d.Text = string(d.Bytes)
		return d, w, nil
	case TagInteger:
		if len(rest) < 1 {
			return Data{}, 0, fmt.Errorf("dl698: truncated integer")
		}
		return Data{Tag: tag, Num: float64(int8(rest[0]))}, 2, nil
	case TagLong:
		v, w, err := readUint(rest, 2)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: float64(int16(v))}, w + 1, nil
	case TagUnsigned:
		if len(rest) < 1 {
			return Data{}, 0, fmt.Errorf("dl698: truncated unsigned")
		}
		return Data{Tag: tag, Num: float64(rest[0])}, 2, nil
	case TagLongUnsigned:
		v, w, err := readUint(rest, 2)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: float64(uint16(v))}, w + 1, nil
	case TagLong64:
		v, w, err := readUint(rest, 8)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: float64(int64(v))}, w + 1, nil
	case TagLong64Unsigned:
		v, w, err := readUint(rest, 8)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: float64(v)}, w + 1, nil
	case TagEnum:
		if len(rest) < 1 {
			return Data{}, 0, fmt.Errorf("dl698: truncated enum")
		}
		return Data{Tag: tag, Num: float64(rest[0])}, 2, nil
	case TagFloat32:
		v, w, err := readUint(rest, 4)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: float64(math.Float32frombits(uint32(v)))}, w + 1, nil
	case TagFloat64:
		v, w, err := readUint(rest, 8)
		if err != nil {
			return Data{}, 0, err
		}
		return Data{Tag: tag, Num: math.Float64frombits(v)}, w + 1, nil
	case TagDateTime, TagDate, TagTime, TagDateTimeS:
		size := 10
		switch tag {
		case TagDate:
			size = 5
		case TagTime:
			size = 3
		case TagDateTimeS:
			size = 7
		}
		if len(rest) < size {
			return Data{}, 0, fmt.Errorf("dl698: truncated %s", kindName(tag))
		}
		return Data{Tag: tag, Bytes: append([]byte(nil), rest[:size]...)}, size + 1, nil
	}
	return Data{}, 0, fmt.Errorf("dl698: unsupported Data tag %d (%s)", tag, kindName(tag))
}

func readUint(b []byte, n int) (uint64, int, error) {
	if len(b) < n {
		return 0, 0, fmt.Errorf("dl698: need %d bytes, got %d", n, len(b))
	}
	var v uint64
	for i := 0; i < n; i++ {
		v = v<<8 | uint64(b[i])
	}
	return v, n, nil
}

func readBytes(tag byte, b []byte) (Data, int, error) {
	if len(b) < 1 {
		return Data{}, 0, fmt.Errorf("dl698: truncated %s size", kindName(tag))
	}
	n := int(b[0])
	if len(b) < 1+n {
		return Data{}, 0, fmt.Errorf("dl698: %s length %d exceeds body %d", kindName(tag), n, len(b)-1)
	}
	return Data{Tag: tag, Bytes: append([]byte(nil), b[1:1+n]...)}, 2 + n, nil
}

// kindName 返回标记的中文/英文说明，用于错误文案。
func kindName(tag byte) string {
	switch tag {
	case TagNull:
		return "null"
	case TagArray:
		return "array"
	case TagStructure:
		return "structure"
	case TagBool:
		return "bool"
	case TagDoubleLong:
		return "double-long"
	case TagDoubleLongU:
		return "double-long-unsigned"
	case TagOctetString:
		return "octet-string"
	case TagVisibleString:
		return "visible-string"
	case TagUTF8String:
		return "UTF8-string"
	case TagInteger:
		return "integer"
	case TagLong:
		return "long"
	case TagUnsigned:
		return "unsigned"
	case TagLongUnsigned:
		return "long-unsigned"
	case TagLong64:
		return "long64"
	case TagLong64Unsigned:
		return "long64-unsigned"
	case TagEnum:
		return "enum"
	case TagFloat32:
		return "float32"
	case TagFloat64:
		return "float64"
	case TagDateTime:
		return "date_time"
	case TagDate:
		return "date"
	case TagTime:
		return "time"
	case TagDateTimeS:
		return "date_time_s"
	}
	return "tag " + strconv.Itoa(int(tag))
}

// Select 取出数组下标 i；非数组返回自身。
func (d Data) Select(i int) (Data, error) {
	if d.Tag != TagArray && d.Tag != TagStructure {
		if i != 0 {
			return Data{}, fmt.Errorf("dl698: not an array, cannot select [%d]", i)
		}
		return d, nil
	}
	if i < 0 || i >= len(d.Elems) {
		return Data{}, fmt.Errorf("dl698: index %d out of range 0..%d", i, len(d.Elems)-1)
	}
	return d.Elems[i], nil
}
