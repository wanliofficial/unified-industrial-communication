// Package fxserial 实现三菱 FX 系列**编程口串行协议**的只读编解码。
//
// # 来源与边界
//
// 帧格式与校验在两份独立实现上一致：
//   - KrystianD/fxplc（Python）；
//   - blueskit/MitsubishiPlcProtocol（C#，PLC/FX）。
//
// 两份都给出：`STX + '0' + 地址(4 hex) + 字节数(2 hex) + ETX + 校验(2 hex)`，
// 校验是从命令字到 ETX 的字节和（**不含 STX**）。
//
// 地址映射两份实现只在 **D 寄存器**上一致（字节地址 = 0x1000 + 寄存器号×2）。
// X/Y/M/S/T/C 的位映像地址（0x0080/0x00A0/0x0100… 与 0x0400/0x0500/0x0800…）
// 两份实现互相矛盾，因此本包**只做 D 寄存器的字节读**，不猜其余区的地址。
// 写命令的字数语义在两份实现里也不一致（字节数 vs 字数），同样不做。
package fxserial

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// 控制字符。
const (
	STX byte = 0x02
	ETX byte = 0x03
	ACK byte = 0x06
	NAK byte = 0x15
)

// MaxBytes 是单次读取的字节上限（FX 编程口一帧的经验上限）。
const MaxBytes = 64

// DBase 是 D 寄存器的字节地址基址（两份实现一致）。
const DBase = 0x1000

// Checksum 返回从命令字到 ETX 的字节和（不含 STX）。
func Checksum(payload []byte) byte {
	var sum byte
	for _, b := range payload {
		sum += b
	}
	return sum
}

// BuildRead 组一条 D 寄存器读命令。
//
// register 是 D 号（0 起），bytes 是要读的字节数（1..64）。
func BuildRead(register, bytes int) ([]byte, error) {
	if register < 0 || register > 0x1FFF {
		return nil, fmt.Errorf("fxserial: D register %d out of range", register)
	}
	if bytes < 1 || bytes > MaxBytes {
		return nil, fmt.Errorf("fxserial: read %d bytes out of 1..%d", bytes, MaxBytes)
	}
	addr := DBase + register*2
	if addr > 0xFFFF {
		return nil, fmt.Errorf("fxserial: byte address 0x%04X exceeds 16 bits", addr)
	}
	payload := fmt.Sprintf("0%04X%02X", addr, bytes)
	frame := []byte{STX}
	frame = append(frame, payload...)
	frame = append(frame, ETX)
	sum := Checksum(frame[1:])
	frame = append(frame, []byte(fmt.Sprintf("%02X", sum))...)
	return frame, nil
}

// Parse 解析一条应答，返回数据字节（已从十六进制文本解码）。
//
// 响应：`STX + 数据(每字节 2 hex) + ETX + 校验(2 hex)`；NAK 表示 PLC 拒绝。
func Parse(raw []byte) ([]byte, error) {
	n := len(raw)
	if n < 3 {
		return nil, fmt.Errorf("fxserial: response too short (%d)", n)
	}
	if raw[0] == NAK {
		return nil, fmt.Errorf("fxserial: PLC replied NAK")
	}
	if raw[0] != STX {
		return nil, fmt.Errorf("fxserial: response does not start with STX (0x%02X)", raw[0])
	}
	// 找 ETX，校验在其后 2 字符。
	etx := -1
	for i := 1; i < n; i++ {
		if raw[i] == ETX {
			etx = i
			break
		}
	}
	if etx < 0 || etx+3 > n {
		return nil, fmt.Errorf("fxserial: missing ETX/checksum")
	}
	want := Checksum(raw[1 : etx+1])
	got, err := hex.DecodeString(string(raw[etx+1 : etx+3]))
	if err != nil || len(got) != 1 {
		return nil, fmt.Errorf("fxserial: bad checksum text %q", raw[etx+1:etx+3])
	}
	if got[0] != want {
		return nil, fmt.Errorf("fxserial: checksum mismatch (computed %02X, frame carries %02X)", want, got[0])
	}
	dataHex := string(raw[1:etx])
	if len(dataHex)%2 != 0 {
		return nil, fmt.Errorf("fxserial: data text has odd length")
	}
	data, err := hex.DecodeString(dataHex)
	if err != nil {
		return nil, fmt.Errorf("fxserial: bad data hex: %w", err)
	}
	return data, nil
}

// Request 是一条读请求（内置从站用）。
type Request struct {
	Address uint16
	Bytes   int
}

// ParseRequest 解析一条读请求。
func ParseRequest(raw []byte) (Request, error) {
	if len(raw) < 10 || raw[0] != STX || raw[1] != '0' {
		return Request{}, fmt.Errorf("fxserial: not a read request")
	}
	if raw[len(raw)-3] != ETX {
		return Request{}, fmt.Errorf("fxserial: request missing ETX")
	}
	want := Checksum(raw[1 : len(raw)-2])
	got, err := hex.DecodeString(string(raw[len(raw)-2:]))
	if err != nil || len(got) != 1 || got[0] != want {
		return Request{}, fmt.Errorf("fxserial: request checksum mismatch")
	}
	var addr uint16
	if _, err := fmt.Sscanf(strings.ToUpper(string(raw[2:6])), "%04X", &addr); err != nil {
		return Request{}, fmt.Errorf("fxserial: bad address %q", raw[2:6])
	}
	var n int
	if _, err := fmt.Sscanf(strings.ToUpper(string(raw[6:8])), "%02X", &n); err != nil || n < 1 || n > MaxBytes {
		return Request{}, fmt.Errorf("fxserial: bad byte count %q", raw[6:8])
	}
	return Request{Address: addr, Bytes: n}, nil
}

// BuildResponse 组一条读应答（内置从站用）。
func BuildResponse(data []byte) []byte {
	payload := strings.ToUpper(hex.EncodeToString(data))
	frame := []byte{STX}
	frame = append(frame, payload...)
	frame = append(frame, ETX)
	sum := Checksum(frame[1:])
	frame = append(frame, []byte(fmt.Sprintf("%02X", sum))...)
	return frame
}
