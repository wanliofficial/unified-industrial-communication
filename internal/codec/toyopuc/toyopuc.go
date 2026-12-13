// Package toyopuc 实现 TOYOPUC（捷太格特 / 丰田工机）Computer Link 协议的
// 基础读写编解码。
//
// # 来源
//
// 帧格式与基础命令在两份独立实现上一致：
//   - fa-yoshinobu/plc-comm-computerlink-dotnet（C#，含设备地址表与文档）；
//   - Hanker-13/toyopuc（Go）。
//
// 帧：FT(0x00) + RC(0x00) + Length(LE) + CMD + Data；应答 FT=0x80，
// RC 非 0 表示异常。Length = 1(CMD) + len(Data)。
//
// 基础命令：
//
//	0x1C 字读（地址 + 数量）      0x1D 字写（地址 + 数据）
//	0x20 位读（地址）             0x21 位写（地址 + 0/1）
//
// 地址是「区基址 + 序号」，区基址取自 C# 实现的 WordBase/BitBase 表；两份
// 实现对 D=0x1000、M 位=0x1800、X/Y 位=0x1000 等基础区一致。扩展区
// （EB/FR/EP…）的 No 编码未纳入本包。
package toyopuc

import (
	"encoding/binary"
	"fmt"
)

// 帧类型。
const (
	FTRequest  byte = 0x00
	FTResponse byte = 0x80
)

// 命令码。
const (
	CmdWordRead  byte = 0x1C
	CmdWordWrite byte = 0x1D
	CmdBitRead   byte = 0x20
	CmdBitWrite  byte = 0x21
)

// MaxWords 是单次字读写的上限。
const MaxWords = 0x0200

// Build 组一条请求帧。
func Build(cmd byte, data []byte) []byte {
	frame := make([]byte, 4+1+len(data))
	frame[0] = FTRequest
	frame[1] = 0x00
	binary.LittleEndian.PutUint16(frame[2:4], uint16(1+len(data)))
	frame[4] = cmd
	copy(frame[5:], data)
	return frame
}

// BuildReadWord 组字读命令。
func BuildReadWord(address, count int) ([]byte, error) {
	if address < 0 || address > 0xFFFF {
		return nil, fmt.Errorf("toyopuc: address %d out of 16 bits", address)
	}
	if count < 1 || count > MaxWords {
		return nil, fmt.Errorf("toyopuc: count %d out of 1..%d", count, MaxWords)
	}
	data := []byte{byte(address), byte(address >> 8), byte(count), byte(count >> 8)}
	return Build(CmdWordRead, data), nil
}

// BuildWriteWord 组字写命令。data 为小端字节（每字 2 字节）。
func BuildWriteWord(address int, data []byte) ([]byte, error) {
	if address < 0 || address > 0xFFFF {
		return nil, fmt.Errorf("toyopuc: address %d out of 16 bits", address)
	}
	if len(data) == 0 || len(data)%2 != 0 {
		return nil, fmt.Errorf("toyopuc: write data must be a whole number of words")
	}
	if len(data)/2 > MaxWords {
		return nil, fmt.Errorf("toyopuc: write %d words exceeds %d", len(data)/2, MaxWords)
	}
	body := []byte{byte(address), byte(address >> 8)}
	body = append(body, data...)
	return Build(CmdWordWrite, body), nil
}

// BuildBitRead 组位读命令。
func BuildBitRead(address int) ([]byte, error) {
	if address < 0 || address > 0xFFFF {
		return nil, fmt.Errorf("toyopuc: bit address %d out of 16 bits", address)
	}
	return Build(CmdBitRead, []byte{byte(address), byte(address >> 8)}), nil
}

// BuildBitWrite 组位写命令。
func BuildBitWrite(address int, value bool) ([]byte, error) {
	if address < 0 || address > 0xFFFF {
		return nil, fmt.Errorf("toyopuc: bit address %d out of 16 bits", address)
	}
	v := byte(0)
	if value {
		v = 1
	}
	return Build(CmdBitWrite, []byte{byte(address), byte(address >> 8), v}), nil
}

// BuildResponse 组一条应答（内置从站用）。
func BuildResponse(rc, cmd byte, data []byte) []byte {
	frame := make([]byte, 4+1+len(data))
	frame[0] = FTResponse
	frame[1] = rc
	binary.LittleEndian.PutUint16(frame[2:4], uint16(1+len(data)))
	frame[4] = cmd
	copy(frame[5:], data)
	return frame
}

// Response 是一条应答。
type Response struct {
	RC   byte
	Cmd  byte
	Data []byte
}

// Parse 解析一条应答。RC 非 0 不在此报错，由调用方映射成错误。
func Parse(raw []byte) (Response, error) {
	if len(raw) < 5 {
		return Response{}, fmt.Errorf("toyopuc: response too short (%d)", len(raw))
	}
	if raw[0] != FTResponse {
		return Response{}, fmt.Errorf("toyopuc: response FT 0x%02X, want 0x80", raw[0])
	}
	length := int(binary.LittleEndian.Uint16(raw[2:4]))
	if length < 1 || len(raw) != 4+length {
		return Response{}, fmt.Errorf("toyopuc: length field %d, frame body %d", length, len(raw)-4)
	}
	return Response{RC: raw[1], Cmd: raw[4], Data: append([]byte(nil), raw[5:]...)}, nil
}

// ErrorText 返回常见异常码说明（摘自两份实现共有的错误码表）。
func ErrorText(code byte) string {
	switch code {
	case 0x00:
		return "ok"
	case 0x11:
		return "hardware abnormality of CPU"
	case 0x20:
		return "illegal ENQ"
	case 0x21:
		return "abnormal transmission quantity"
	case 0x23:
		return "illegal command code"
	case 0x40:
		return "address not in range"
	case 0x41:
		return "count out of range"
	case 0x42:
		return "data other than specified"
	case 0x66:
		return "no answer"
	case 0x70:
		return "command not used"
	}
	return fmt.Sprintf("exception 0x%02X", code)
}
