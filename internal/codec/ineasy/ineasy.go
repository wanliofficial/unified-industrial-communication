// Package ineasy 实现汇川（Inovance）EasyNet 私有以太网协议的纯函数编解码。
//
// ============================ 诚实边界 ============================
//
// 本包是 **B 档：逆向实现、未经真机验证**。EasyNet 的帧格式仅来自单一逆向
// 博客 + HSL 闭源类名；该来源自述抓包两日、示例代码自带 bug、HSL 不开放字节。
// **没有任何一条金帧能对照厂商一手手册逐字节复算**——这与 A 档（汇川
// Computer Link / 丰炜 Vigor 有一手手册）本质不同。
//
// 因此本包只保证：① Build/Parse 互逆；② len 域与 CRC16-Modbus 算对；③ FrameLen
// 按 len 域正确定界。**回环仅证 codec 契约自洽（sim 镜像本包），不证明与真机
// 一致。** 所有注释、测试名、README/CHANGELOG/ADR 均显式标「逆向、未经真机验证」。
//
// ============================ 帧形（逆向假设）============================
//
//		0xAA 0xBB len(2 小端) fc data CRC16-Modbus(2 小端，低字节在前)
//
//	  - `len`：功能码 + 数据域长度（逆向假设含 fc 字节，示例 `06 00` = 6）。
//	  - `fc`：0x01 读 / 0x02 写单 / 0x03 批写。
//	  - CRC16-Modbus 覆盖 `fc..data`（不含帧头 0xAA 0xBB、不含 len、不含 CRC），
//	    低字节在前。
//	  - 读 PDU：`fc(1) 地址(3 小端) 数量(2 小端)`；写单 PDU：`fc(1) 地址(3) 值(2)`；
//	    批写 PDU：`fc(1) 地址(3) 数量(2) 数据(每字 2 字节小端)`。地址字节序按博客
//	    示例假设低字节在前。
package ineasy

import (
	"encoding/binary"
	"fmt"

	modbus "uic/internal/codec/modbus"
)

// 帧头 / 功能码。
const (
	Head0 = 0xAA
	Head1 = 0xBB

	FcRead        = 0x01 // 读
	FcWriteSingle = 0x02 // 写单个字
	FcWriteMulti  = 0x03 // 批量写

	maxFrame = 260 // 帧头(2)+len(2)+功能+数据+CRC(2) 的保守上限
)

// addrSize 是地址域字节数（比标准 Modbus 的 2 字节大）。
const addrSize = 3

// 帧头长度（0xAA 0xBB len(2)）与 CRC 长度。
const (
	headerLen = 4 // 2 帧头 + 2 len
	crcLen    = 2
)

// BuildRead 构造读请求（fc=0x01），从 addr 起读 count 个字。
//
// PDU = fc(1) + 地址(3 小端) + 数量(2 小端)。
func BuildRead(addr uint32, count uint16) ([]byte, error) {
	if count < 1 {
		return nil, fmt.Errorf("ineasy: read count must be >= 1")
	}
	pdu := make([]byte, 0, 1+addrSize+2)
	pdu = append(pdu, FcRead)
	pdu = appendAddr(pdu, addr)
	var n [2]byte
	binary.LittleEndian.PutUint16(n[:], count)
	pdu = append(pdu, n[:]...)
	return wrap(pdu), nil
}

// BuildWriteSingle 构造写单个字请求（fc=0x02），addr := value。
func BuildWriteSingle(addr uint32, value uint16) ([]byte, error) {
	pdu := make([]byte, 0, 1+addrSize+2)
	pdu = append(pdu, FcWriteSingle)
	pdu = appendAddr(pdu, addr)
	var v [2]byte
	binary.LittleEndian.PutUint16(v[:], value)
	pdu = append(pdu, v[:]...)
	return wrap(pdu), nil
}

// BuildWriteMulti 构造批量写请求（fc=0x03），从 addr 起写 words（每字 2 字节小端）。
func BuildWriteMulti(addr uint32, words []byte) ([]byte, error) {
	if len(words) == 0 || len(words)%2 != 0 {
		return nil, fmt.Errorf("ineasy: word write needs a non-empty even byte count, got %d", len(words))
	}
	pdu := make([]byte, 0, 1+addrSize+2+len(words))
	pdu = append(pdu, FcWriteMulti)
	pdu = appendAddr(pdu, addr)
	var n [2]byte
	binary.LittleEndian.PutUint16(n[:], uint16(len(words)/2))
	pdu = append(pdu, n[:]...)
	pdu = append(pdu, words...) // 每字 2 字节小端
	return wrap(pdu), nil
}

// appendAddr 追加 3 字节小端地址。
func appendAddr(dst []byte, addr uint32) []byte {
	return append(dst, byte(addr), byte(addr>>8), byte(addr>>16))
}

// wrap 把 PDU 封成完整帧：帧头 + len(小端) + PDU + CRC16-Modbus(小端)。
//
// len = 功能码 + 数据域长度（= len(pdu)），逆向假设含功能码字节。
func wrap(pdu []byte) []byte {
	out := make([]byte, 0, headerLen+len(pdu)+crcLen)
	out = append(out, Head0, Head1)
	var l [2]byte
	binary.LittleEndian.PutUint16(l[:], uint16(len(pdu)))
	out = append(out, l[:]...)
	out = append(out, pdu...)
	crc := modbus.CRC16(pdu)
	out = append(out, byte(crc), byte(crc>>8))
	return out
}

// ---------------------------------------------------------------------------
// 应答解析
// ---------------------------------------------------------------------------

// Response 是一条已解析的应答帧。
type Response struct {
	FC      byte   // 功能码（应答与请求同）
	Payload []byte // 功能码之后的数据（读应答=每字 2 字节小端；写应答=空）
	Raw     []byte // 收到的原始帧
}

// ErrChecksum 表示 CRC16-Modbus 不匹配。
type ErrChecksum struct{ Got, Want uint16 }

func (e *ErrChecksum) Error() string {
	return fmt.Sprintf("ineasy: CRC mismatch: frame carries %04X, computed %04X", e.Want, e.Got)
}

// ErrHeader 表示帧头不是 0xAA 0xBB。
type ErrHeader struct{}

func (e *ErrHeader) Error() string { return "ineasy: bad frame header (want AA BB)" }

// ErrLength 表示 len 域与实际帧长不一致。
type ErrLength struct{ Declared, Actual int }

func (e *ErrLength) Error() string {
	return fmt.Sprintf("ineasy: len declares %d, frame has %d bytes", e.Declared, e.Actual)
}

// FrameLen 判断缓冲区开头这一帧是否已完整，返回帧长（含 CRC）。
//
// 定界靠 len 域：帧头(4) + len + CRC(2)。len 逆向假设含功能码字节。
func FrameLen(buf []byte) (int, bool) {
	if len(buf) < headerLen || buf[0] != Head0 || buf[1] != Head1 {
		return 0, false
	}
	n := int(binary.LittleEndian.Uint16(buf[2:4]))
	total := headerLen + n + crcLen
	if len(buf) < total {
		return 0, false
	}
	return total, true
}

// ParseResponse 校验并解析一条完整应答帧（帧头 + len + fc + data + CRC）。
func ParseResponse(raw []byte) (Response, error) {
	if len(raw) < headerLen || raw[0] != Head0 || raw[1] != Head1 {
		return Response{}, &ErrHeader{}
	}
	n := int(binary.LittleEndian.Uint16(raw[2:4]))
	total := headerLen + n + crcLen
	if len(raw) < total {
		return Response{}, &ErrLength{Declared: n, Actual: len(raw) - headerLen - crcLen}
	}
	body := raw[headerLen : headerLen+n] // fc + data
	want := binary.LittleEndian.Uint16(raw[headerLen+n:])
	if got := modbus.CRC16(body); got != want {
		return Response{}, &ErrChecksum{Got: got, Want: want}
	}
	return Response{
		FC:      body[0],
		Payload: append([]byte(nil), body[1:]...),
		Raw:     raw,
	}, nil
}

// Words 把读应答的 Payload（每字 2 字节小端）拆成 uint16 列表。
func (r Response) Words() []uint16 {
	out := make([]uint16, 0, len(r.Payload)/2)
	for i := 0; i+1 < len(r.Payload); i += 2 {
		out = append(out, binary.LittleEndian.Uint16(r.Payload[i:]))
	}
	return out
}

// ParseRequest 校验并解析一条完整请求帧（供内置从站使用）。
func ParseRequest(raw []byte) (Request, error) {
	if len(raw) < headerLen || raw[0] != Head0 || raw[1] != Head1 {
		return Request{}, &ErrHeader{}
	}
	n := int(binary.LittleEndian.Uint16(raw[2:4]))
	total := headerLen + n + crcLen
	if len(raw) < total {
		return Request{}, &ErrLength{Declared: n, Actual: len(raw) - headerLen - crcLen}
	}
	body := raw[headerLen : headerLen+n]
	want := binary.LittleEndian.Uint16(raw[headerLen+n:])
	if got := modbus.CRC16(body); got != want {
		return Request{}, &ErrChecksum{Got: got, Want: want}
	}
	req := Request{FC: body[0], Raw: raw}
	switch req.FC {
	case FcRead:
		if len(body) < 1+addrSize+2 {
			return Request{}, fmt.Errorf("ineasy: read request too short (%d)", len(body))
		}
		req.Addr = readAddr(body[1:])
		req.Count = int(binary.LittleEndian.Uint16(body[1+addrSize:]))
	case FcWriteSingle:
		if len(body) < 1+addrSize+2 {
			return Request{}, fmt.Errorf("ineasy: write-single request too short (%d)", len(body))
		}
		req.Addr = readAddr(body[1:])
		req.Value = binary.LittleEndian.Uint16(body[1+addrSize:])
	case FcWriteMulti:
		if len(body) < 1+addrSize+2 {
			return Request{}, fmt.Errorf("ineasy: write-multi request too short (%d)", len(body))
		}
		req.Addr = readAddr(body[1:])
		req.Count = int(binary.LittleEndian.Uint16(body[1+addrSize:]))
		req.Data = append([]byte(nil), body[1+addrSize+2:]...)
	default:
		return Request{}, fmt.Errorf("ineasy: unsupported function code %02X", req.FC)
	}
	return req, nil
}

// readAddr 从 3 字节小端还原地址。
func readAddr(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
}

// Request 是一条已解析的请求帧。
type Request struct {
	FC    byte
	Addr  uint32
	Count int
	Value uint16
	Data  []byte // 批写数据（每字 2 字节小端）
	Raw   []byte
}

// BuildResponse 组一条应答帧：帧头 + len + fc + payload + CRC。
func BuildResponse(fc byte, payload []byte) ([]byte, error) {
	body := make([]byte, 0, 1+len(payload))
	body = append(body, fc)
	body = append(body, payload...)
	return wrap(body), nil
}
