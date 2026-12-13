// Package xgt 实现 LS Electric XGT dedicated protocol 的纯函数编解码。
//
// # 来源
//
// 帧结构来自 LSIS 官方 XGT Ethernet 手册（多条 EN 版本）与两份独立实现交叉
// 印证：poohhw/XGTLib_LSPLC（C#）、nakeeun/lsxgt_tcp_communication（JS），
// 以及 ciaoly/PLC-XGT-protocol-for-Wireshark 的字段偏移。
//
// # 帧结构（20 字节 Company Header + 命令区）
//
//	0-9   "LSIS-XGT\0\0"   Company ID
//	10-11 PLC Info         请求填 0
//	12    CPU Info         XGK=0xA0、XGI=0xA4、XGR=0xA8、XGB=0xB0
//	13    Source of Frame  请求 0x33、应答 0x11
//	14-15 Invoke ID        LE，应答回带
//	16-17 Length           LE，命令区字节数（不含 20 字节头）
//	18    Ethernet Position（槽号/基座号）
//	19    Reserved         0
//
// 命令区：
//
//	20-21 Command          LE：0x54 读 / 0x55 读应答 / 0x58 写 / 0x59 写应答
//	22-23 Data Type        LE：0=Bit 1=Byte 2=Word 3=DWord 4=LWord 0x14=连续
//	24-25 Reserved         0
//	26-27 Block Count      请求/读应答
//	28-29 Variable Length  LE，变量名字节数
//	30…   变量名            ASCII，如 "%DW100" / "%MX2764"
//	…     数据个数/数据
//
// 读请求（非连续类型）在变量名之后即可；连续类型（0x14）追加 2 字节个数。
// 写请求每个块在变量名之后追加「数据长度 2 + 数据」。
//
// 读应答：26-27 Error Status、28-29 Block Number、30-31 数据长度（字节）、
// 32… 数据。写应答：26-27 Error Status。
//
// # 地址
//
// 变量名 = `%` + 内存字母 + 类型字母 + 十进制地址：
//
//	内存：P(IO) M(辅助继电器) L(链接继电器) K(保持) F(特殊) T(定时器)
//	      C(计数器) D(数据寄存器) N(通信数据寄存器) R(文件寄存器)
//	类型：X(位) B(字节) W(字) D(双字) L(长字)
//
// 位地址在字设备上要换算成「字 * 16 + 位」：%MW0 的 bit3 是 %MX3；
// %MW172 的 bit C 是 %MX2764。直接把位号拼在字地址后面（%MX172C）PLC 会
// 回错误码，而不是给你一个近似值。
package xgt

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// HeaderLen 是 Company Header 长度。
const HeaderLen = 20

// Company ID 固定为 10 字节（8 字符 + 2 个 0）。
const companyID = "LSIS-XGT\x00\x00"

// 命令码。
const (
	CmdRead       uint16 = 0x54
	CmdReadReply  uint16 = 0x55
	CmdWrite      uint16 = 0x58
	CmdWriteReply uint16 = 0x59
)

// 数据类型。
const (
	TypeBit      uint16 = 0x0000
	TypeByte     uint16 = 0x0001
	TypeWord     uint16 = 0x0002
	TypeDWord    uint16 = 0x0003
	TypeLWord    uint16 = 0x0004
	TypeContinue uint16 = 0x0014
)

// 帧方向。
const (
	DirRequest  byte = 0x33
	DirResponse byte = 0x11
)

// CPU 型号（只用于请求头展示；PLC 不校验客户端填的值）。
const (
	CPUXGK byte = 0xA0
	CPUXGI byte = 0xA4
	CPUXGR byte = 0xA8
	CPUXGB byte = 0xB0
)

// ErrorText 返回常见错误码说明。
//
// 错误码表随 CPU 型号略有差异；这里只列手册与两份实现共同确认的几项，
// 其余按数值输出，不猜语义。
func ErrorText(code uint16) string {
	switch code {
	case 0x0000:
		return "ok"
	case 0x0001:
		return "invalid data type"
	case 0x0002:
		return "invalid address"
	case 0x0003:
		return "data size mismatch"
	case 0x0004:
		return "device not supported"
	}
	return fmt.Sprintf("error 0x%04X", code)
}

// Request 是一条 XGT 请求的语义形式。
type Request struct {
	Invoke   uint16
	CPU      byte
	Command  uint16
	DataType uint16
	Address  string
	Count    uint16 // 只对 TypeContinue 写请求/读请求有效
	Data     []byte // 写请求的数据
}

// BuildRead 组一条读请求（单块、单元素；DataType 不是 Continue 时 Count 被忽略）。
func BuildRead(invoke uint16, dataType uint16, address string, count uint16) ([]byte, error) {
	return build(Request{Invoke: invoke, CPU: CPUXGK, Command: CmdRead, DataType: dataType, Address: address, Count: count})
}

// BuildWrite 组一条写请求（单块）。
func BuildWrite(invoke uint16, dataType uint16, address string, data []byte) ([]byte, error) {
	return build(Request{Invoke: invoke, CPU: CPUXGK, Command: CmdWrite, DataType: dataType, Address: address, Data: data})
}

func build(r Request) ([]byte, error) {
	addr, err := NormalizeAddress(r.Address)
	if err != nil {
		return nil, err
	}
	body := make([]byte, 0, 16+len(addr))
	body = appendU16(body, r.Command)
	body = appendU16(body, r.DataType)
	body = appendU16(body, 0) // reserved
	body = appendU16(body, 1) // one block
	body = appendU16(body, uint16(len(addr)))
	body = append(body, addr...)
	switch r.Command {
	case CmdRead:
		if r.DataType == TypeContinue {
			body = appendU16(body, r.Count)
		}
	case CmdWrite:
		if len(r.Data) == 0 {
			return nil, fmt.Errorf("xgt: write with empty data")
		}
		body = appendU16(body, uint16(len(r.Data)))
		body = append(body, r.Data...)
	default:
		return nil, fmt.Errorf("xgt: unsupported request command 0x%04X", r.Command)
	}

	head := make([]byte, HeaderLen)
	copy(head[0:10], []byte(companyID))
	head[12] = r.CPU
	if head[12] == 0 {
		head[12] = CPUXGK
	}
	head[13] = DirRequest
	binary.LittleEndian.PutUint16(head[14:16], r.Invoke)
	binary.LittleEndian.PutUint16(head[16:18], uint16(len(body)))
	head[18] = 0
	return append(head, body...), nil
}

// ParseRequest 解析一条请求（内置从站用）。
func ParseRequest(raw []byte) (Request, error) {
	if len(raw) < HeaderLen {
		return Request{}, fmt.Errorf("xgt: frame too short (%d)", len(raw))
	}
	if string(raw[0:8]) != "LSIS-XGT" {
		return Request{}, fmt.Errorf("xgt: bad company id %q", raw[0:8])
	}
	if raw[13] != DirRequest {
		return Request{}, fmt.Errorf("xgt: not a request frame (dir 0x%02X)", raw[13])
	}
	length := int(binary.LittleEndian.Uint16(raw[16:18]))
	if len(raw) < HeaderLen+length {
		return Request{}, fmt.Errorf("xgt: truncated frame (%d < %d)", len(raw), HeaderLen+length)
	}
	body := raw[HeaderLen : HeaderLen+length]
	if len(body) < 10 {
		return Request{}, fmt.Errorf("xgt: command body too short")
	}
	r := Request{
		Invoke:   binary.LittleEndian.Uint16(raw[14:16]),
		CPU:      raw[12],
		Command:  binary.LittleEndian.Uint16(body[0:2]),
		DataType: binary.LittleEndian.Uint16(body[2:4]),
	}
	blocks := int(binary.LittleEndian.Uint16(body[4+2 : 6+2])) // 4=reserved,6=block count
	if blocks != 1 {
		return Request{}, fmt.Errorf("xgt: %d blocks not supported", blocks)
	}
	addrLen := int(binary.LittleEndian.Uint16(body[8:10]))
	if len(body) < 10+addrLen {
		return Request{}, fmt.Errorf("xgt: truncated address")
	}
	r.Address = string(body[10 : 10+addrLen])
	rest := body[10+addrLen:]
	switch r.Command {
	case CmdRead:
		if r.DataType == TypeContinue {
			if len(rest) < 2 {
				return Request{}, fmt.Errorf("xgt: continue read missing count")
			}
			r.Count = binary.LittleEndian.Uint16(rest[0:2])
		}
	case CmdWrite:
		if len(rest) < 2 {
			return Request{}, fmt.Errorf("xgt: write missing data length")
		}
		n := int(binary.LittleEndian.Uint16(rest[0:2]))
		if len(rest) < 2+n {
			return Request{}, fmt.Errorf("xgt: write data truncated")
		}
		r.Data = append([]byte(nil), rest[2:2+n]...)
	default:
		return Request{}, fmt.Errorf("xgt: unsupported command 0x%04X", r.Command)
	}
	return r, nil
}

// Reply 是一条 XGT 应答。
type Reply struct {
	Invoke   uint16
	Command  uint16
	DataType uint16
	Error    uint16
	Count    uint16 // 读应答：数据字节数
	Data     []byte
}

// BuildReply 组一条应答（内置从站用）。写应答不携带数据。
func BuildReply(invoke uint16, command uint16, dataType uint16, errCode uint16, data []byte) ([]byte, error) {
	body := make([]byte, 0, 8+len(data))
	switch command {
	case CmdReadReply:
		body = appendU16(body, command)
		body = appendU16(body, dataType)
		body = appendU16(body, 0) // reserved
		body = appendU16(body, errCode)
		body = appendU16(body, 1) // one block
		body = appendU16(body, uint16(len(data)))
		body = append(body, data...)
	case CmdWriteReply:
		body = appendU16(body, command)
		body = appendU16(body, dataType)
		body = appendU16(body, 0)
		body = appendU16(body, errCode)
	default:
		return nil, fmt.Errorf("xgt: unsupported reply command 0x%04X", command)
	}
	head := make([]byte, HeaderLen)
	copy(head[0:10], []byte(companyID))
	head[12] = CPUXGK
	head[13] = DirResponse
	binary.LittleEndian.PutUint16(head[14:16], invoke)
	binary.LittleEndian.PutUint16(head[16:18], uint16(len(body)))
	return append(head, body...), nil
}

// ParseReply 解析一条应答（主站用）。错误码非 0 不在此报错。
func ParseReply(raw []byte) (Reply, error) {
	if len(raw) < HeaderLen {
		return Reply{}, fmt.Errorf("xgt: frame too short (%d)", len(raw))
	}
	if string(raw[0:8]) != "LSIS-XGT" {
		return Reply{}, fmt.Errorf("xgt: bad company id %q", raw[0:8])
	}
	if raw[13] != DirResponse {
		return Reply{}, fmt.Errorf("xgt: not a response frame (dir 0x%02X)", raw[13])
	}
	length := int(binary.LittleEndian.Uint16(raw[16:18]))
	if len(raw) < HeaderLen+length {
		return Reply{}, fmt.Errorf("xgt: truncated frame (%d < %d)", len(raw), HeaderLen+length)
	}
	body := raw[HeaderLen : HeaderLen+length]
	if len(body) < 8 {
		return Reply{}, fmt.Errorf("xgt: reply body too short")
	}
	r := Reply{
		Invoke:   binary.LittleEndian.Uint16(raw[14:16]),
		Command:  binary.LittleEndian.Uint16(body[0:2]),
		DataType: binary.LittleEndian.Uint16(body[2:4]),
		Error:    binary.LittleEndian.Uint16(body[6:8]),
	}
	switch r.Command {
	case CmdReadReply:
		if len(body) < 12 {
			return Reply{}, fmt.Errorf("xgt: read reply too short")
		}
		r.Count = binary.LittleEndian.Uint16(body[10:12])
		if len(body) < 12+int(r.Count) {
			return Reply{}, fmt.Errorf("xgt: read data truncated (%d < %d)", len(body)-12, r.Count)
		}
		r.Data = append([]byte(nil), body[12:12+r.Count]...)
	case CmdWriteReply:
		// 写应答没有数据区。
	default:
		return Reply{}, fmt.Errorf("xgt: unexpected reply command 0x%04X", r.Command)
	}
	return r, nil
}

// FrameLen 返回整帧长度（20 + Length 字段）。
func FrameLen(head []byte) (int, error) {
	if len(head) < HeaderLen {
		return 0, fmt.Errorf("xgt: header too short")
	}
	n := HeaderLen + int(binary.LittleEndian.Uint16(head[16:18]))
	if n < HeaderLen {
		return 0, fmt.Errorf("xgt: bad length field")
	}
	return n, nil
}

// NormalizeAddress 校验并规范化变量名（大写）。
func NormalizeAddress(s string) (string, error) {
	a := strings.ToUpper(strings.TrimSpace(s))
	if !strings.HasPrefix(a, "%") {
		a = "%" + a
	}
	if len(a) < 4 {
		return "", fmt.Errorf("xgt: bad variable %q (want %%<memory><type><address>)", s)
	}
	mem := a[1]
	typ := a[2]
	if !validMemory(mem) {
		return "", fmt.Errorf("xgt: unknown memory %q in %q", string(mem), s)
	}
	if !validType(typ) {
		return "", fmt.Errorf("xgt: unknown data type %q in %q", string(typ), s)
	}
	num := a[3:]
	if num == "" {
		return "", fmt.Errorf("xgt: missing address in %q", s)
	}
	if _, err := strconv.ParseUint(num, 10, 32); err != nil {
		return "", fmt.Errorf("xgt: bad address %q in %q", num, s)
	}
	return a, nil
}

// BuildAddress 由区/偏移/类型拼出变量名。
//
// mem 是内存字母（D/M/P…），typ 是类型字母（X/B/W/D/L），offset 是十进制
// 地址。位访问字内存时由调用方把 offset 换算成「字*16+位」。
func BuildAddress(mem byte, typ byte, offset int) (string, error) {
	if offset < 0 {
		return "", fmt.Errorf("xgt: negative offset %d", offset)
	}
	m := byte(strings.ToUpper(string(mem))[0])
	t := byte(strings.ToUpper(string(typ))[0])
	if !validMemory(m) {
		return "", fmt.Errorf("xgt: unknown memory %q", string(m))
	}
	if !validType(t) {
		return "", fmt.Errorf("xgt: unknown data type %q", string(t))
	}
	return fmt.Sprintf("%%%c%c%d", m, t, offset), nil
}

// BitAddress 把字设备上的 (word, bit) 换算成 XGT 位变量地址。
func BitAddress(mem byte, word, bit int) (string, error) {
	if word < 0 || bit < 0 || bit > 15 {
		return "", fmt.Errorf("xgt: bad bit position word=%d bit=%d", word, bit)
	}
	return BuildAddress(mem, 'X', word*16+bit)
}

// TypeFor 把模型数据类型映射到 XGT 数据类型码与类型字母。
func TypeFor(dataType string, boolPoint bool) (uint16, byte, error) {
	if boolPoint {
		return TypeBit, 'X', nil
	}
	switch strings.ToLower(dataType) {
	case "int16", "uint16":
		return TypeWord, 'W', nil
	case "int32", "uint32", "float32":
		return TypeDWord, 'D', nil
	case "int64", "uint64", "float64":
		return TypeLWord, 'L', nil
	case "byte", "bytes", "string":
		return TypeByte, 'B', nil
	}
	return 0, 0, fmt.Errorf("xgt: unsupported data type %q", dataType)
}

func validMemory(m byte) bool {
	switch m {
	case 'P', 'M', 'L', 'K', 'F', 'T', 'C', 'D', 'N', 'R':
		return true
	}
	return false
}

func validType(t byte) bool {
	switch t {
	case 'X', 'B', 'W', 'D', 'L':
		return true
	}
	return false
}

func appendU16(dst []byte, v uint16) []byte {
	return append(dst, byte(v), byte(v>>8))
}
