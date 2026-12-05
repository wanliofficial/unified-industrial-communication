// Package xininternalnet 实现信捷（Xinje）InternalNet 私有协议的纯函数编解码。
//
// ============================ 诚实边界 ============================
//
// 本包是 **B 档：逆向实现、未经真机验证**。InternalNet 帧格式来自采集框架 VIP
// 文档 + 官方手册的帧级描述；**DataCode 完整 27 项表（位 13 + 字 14）为 VIP 未
// 公开**，地址 3 字节的字节序、DataCode 具体字节值均未经真机/官方全表核对。
//
// 因此本包只保证：① MBAP 长度域自洽；② Build/Parse 互逆；③ 私有功能码分派正确；
// 回环仅证 codec 契约自洽（sim 镜像本包），**不证明与真机一致**。
//
// ============================ 帧形（逆向假设）============================
//
//		MBAP(7) | PDU
//		MBAP = 事务id(2) 协议id(2,=0) 长度(2,含站号+PDU) 站号(1)
//		PDU  = 功能码(1) 数据...
//
//	  - 私有功能码：`0x1E` 位读 / `0x1F` 位写 / `0x20` 字读 / `0x21` 字写。
//	  - 地址域 3 字节（比标准 Modbus 2 字节大），字节序按 CDAB 惯例假设低字节在前。
//	  - 软元件用 1 字节 DataCode 直达（取代 Modbus 功能码隐含区）。
//
// 逆向假设 PDU 布局：
//
//	字读 0x20: DataCode(1) 地址(3) 数量(2)
//	字写 0x21: DataCode(1) 地址(3) 数量(2) 数据(每字 2 字节)
//	位读 0x1E: DataCode(1) 地址(3) 数量(2)
//	位写 0x1F: DataCode(1) 地址(3) 数量(2) 位数据(8 位/字节)
//
// DataCode 表：本 codec **不透传硬编的未核实字节**——DataCode 由 driver 层的区映射
// 给出，未知区一律拒绝。codec 只把 DataCode 当不透明一字节处理。
package xininternalnet

import (
	"encoding/binary"
	"fmt"
)

// 私有功能码。
const (
	FCBitRead   = 0x1E
	FCBitWrite  = 0x1F
	FCWordRead  = 0x20
	FCWordWrite = 0x21
)

const (
	addrSize = 3                // 地址域字节数
	pduHead  = 2 + addrSize + 2 // fc(1)+DataCode(1)+地址(3)+数量(2)
	maxFrame = 260
)

// MBAP 长度（事务2+协议2+长度2+站号1 = 7）。
const mbapLen = 7

// Request 是一条已解析的请求帧。
type Request struct {
	TXID     uint16
	Station  byte
	FC       byte
	DataCode byte
	Addr     uint32
	Count    int
	Data     []byte // 字写/位写的数据（大端规范化字 / 位打包字节）
	Raw      []byte
}

// Response 是一条已解析的应答帧。
type Response struct {
	TXID      uint16
	Station   byte
	FC        byte
	ByteCount int    // 数据字节数（字读/位读）
	Data      []byte // 数据区块
	Raw       []byte
}

// ErrChecksumLength 表示 MBAP 长度域与实际帧长不一致。
type ErrLength struct{ Declared, Actual int }

func (e *ErrLength) Error() string {
	return fmt.Sprintf("xininternalnet: MBAP length declares %d, frame has %d", e.Declared, e.Actual)
}

// ErrHeader 表示 MBAP 头不合法（协议 id 非 0 或长度过小）。
type ErrHeader struct{}

func (e *ErrHeader) Error() string { return "xininternalnet: bad MBAP header" }

// FrameLen 按 MBAP 长度域定界，返回帧长（整帧含 MBAP）。
func FrameLen(buf []byte) (int, bool) {
	if len(buf) < mbapLen {
		return 0, false
	}
	n := int(binary.BigEndian.Uint16(buf[4:6])) // 长度 = 站号(1)+PDU
	total := 6 + n                              // 前 6 字节 + 长度值（长度含站号，站号在长度字段之后）
	if len(buf) < total {
		return 0, false
	}
	return total, true
}

// BuildReadWords 构造字读请求（fc=0x20）。
func BuildReadWords(txid uint16, station byte, dataCode byte, addr uint32, count uint16) ([]byte, error) {
	if count < 1 {
		return nil, fmt.Errorf("xininternalnet: word read count must be >= 1")
	}
	pdu := make([]byte, 0, pduHead)
	pdu = append(pdu, FCWordRead, dataCode)
	pdu = appendAddr(pdu, addr)
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], count)
	pdu = append(pdu, n[:]...)
	return mbap(txid, station, pdu), nil
}

// BuildWriteWords 构造字写请求（fc=0x21），data 为大端规范化字（每字 2 字节）。
func BuildWriteWords(txid uint16, station byte, dataCode byte, addr uint32, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%2 != 0 {
		return nil, fmt.Errorf("xininternalnet: word write needs a non-empty even byte count, got %d", len(data))
	}
	pdu := make([]byte, 0, pduHead+len(data))
	pdu = append(pdu, FCWordWrite, dataCode)
	pdu = appendAddr(pdu, addr)
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], uint16(len(data)/2))
	pdu = append(pdu, n[:]...)
	pdu = append(pdu, data...)
	return mbap(txid, station, pdu), nil
}

// BuildReadBits 构造位读请求（fc=0x1E）。
func BuildReadBits(txid uint16, station byte, dataCode byte, addr uint32, count uint16) ([]byte, error) {
	if count < 1 {
		return nil, fmt.Errorf("xininternalnet: bit read count must be >= 1")
	}
	pdu := make([]byte, 0, pduHead)
	pdu = append(pdu, FCBitRead, dataCode)
	pdu = appendAddr(pdu, addr)
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], count)
	pdu = append(pdu, n[:]...)
	return mbap(txid, station, pdu), nil
}

// BuildWriteBits 构造位写请求（fc=0x1F），bits 为 8 位/字节打包。
func BuildWriteBits(txid uint16, station byte, dataCode byte, addr uint32, count uint16, bits []byte) ([]byte, error) {
	if count < 1 {
		return nil, fmt.Errorf("xininternalnet: bit write count must be >= 1")
	}
	pdu := make([]byte, 0, pduHead+len(bits))
	pdu = append(pdu, FCBitWrite, dataCode)
	pdu = appendAddr(pdu, addr)
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], count)
	pdu = append(pdu, n[:]...)
	pdu = append(pdu, bits...)
	return mbap(txid, station, pdu), nil
}

// appendAddr 追加 3 字节地址（低字节在前，逆向假设）。
func appendAddr(dst []byte, addr uint32) []byte {
	return append(dst, byte(addr), byte(addr>>8), byte(addr>>16))
}

// readAddr 从 3 字节低字节在前还原地址。
func readAddr(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
}

// mbap 封 MBAP 头 + PDU。长度 = 站号(1) + len(pdu)。
func mbap(txid uint16, station byte, pdu []byte) []byte {
	out := make([]byte, 0, mbapLen+len(pdu))
	out = append(out, byte(txid>>8), byte(txid)) // 事务 id 大端
	out = append(out, 0x00, 0x00)                // 协议 id = 0
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(1+len(pdu))) // 长度 = 站号 + PDU
	out = append(out, l[:]...)
	out = append(out, station)
	out = append(out, pdu...)
	return out
}

// BuildResponse 组一条应答帧：MBAP + fc + 字节数 + 数据。
func BuildResponse(txid uint16, station byte, fc byte, data []byte) ([]byte, error) {
	pdu := make([]byte, 0, 2+len(data))
	pdu = append(pdu, fc, byte(len(data)))
	pdu = append(pdu, data...)
	return mbap(txid, station, pdu), nil
}

// ParseRequest 校验并解析一条完整请求帧。
func ParseRequest(raw []byte) (Request, error) {
	if len(raw) < mbapLen {
		return Request{}, &ErrHeader{}
	}
	if binary.BigEndian.Uint16(raw[2:4]) != 0 {
		return Request{}, &ErrHeader{}
	}
	n := int(binary.BigEndian.Uint16(raw[4:6]))
	total := 6 + n
	if len(raw) < total {
		return Request{}, &ErrLength{Declared: n, Actual: len(raw) - 6}
	}
	pdu := raw[mbapLen:total]
	req := Request{
		TXID:    binary.BigEndian.Uint16(raw[0:2]),
		Station: raw[6],
		Raw:     raw,
	}
	if len(pdu) < 1 {
		return Request{}, fmt.Errorf("xininternalnet: empty PDU")
	}
	req.FC = pdu[0]
	switch req.FC {
	case FCWordRead, FCBitRead:
		if len(pdu) < pduHead {
			return Request{}, fmt.Errorf("xininternalnet: read request too short (%d)", len(pdu))
		}
		req.DataCode = pdu[1]
		req.Addr = readAddr(pdu[2:])
		req.Count = int(binary.BigEndian.Uint16(pdu[2+addrSize:]))
	case FCWordWrite, FCBitWrite:
		if len(pdu) < pduHead {
			return Request{}, fmt.Errorf("xininternalnet: write request too short (%d)", len(pdu))
		}
		req.DataCode = pdu[1]
		req.Addr = readAddr(pdu[2:])
		req.Count = int(binary.BigEndian.Uint16(pdu[2+addrSize:]))
		req.Data = append([]byte(nil), pdu[pduHead:]...)
	default:
		return Request{}, fmt.Errorf("xininternalnet: unsupported function code %02X", req.FC)
	}
	return req, nil
}

// ParseResponse 校验并解析一条完整应答帧。
func ParseResponse(raw []byte) (Response, error) {
	if len(raw) < mbapLen {
		return Response{}, &ErrHeader{}
	}
	if binary.BigEndian.Uint16(raw[2:4]) != 0 {
		return Response{}, &ErrHeader{}
	}
	n := int(binary.BigEndian.Uint16(raw[4:6]))
	total := 6 + n
	if len(raw) < total {
		return Response{}, &ErrLength{Declared: n, Actual: len(raw) - 6}
	}
	pdu := raw[mbapLen:total]
	resp := Response{
		TXID:    binary.BigEndian.Uint16(raw[0:2]),
		Station: raw[6],
		Raw:     raw,
	}
	if len(pdu) < 2 {
		return Response{}, fmt.Errorf("xininternalnet: response PDU too short")
	}
	resp.FC = pdu[0]
	resp.ByteCount = int(pdu[1])
	resp.Data = append([]byte(nil), pdu[2:]...)
	return resp, nil
}
