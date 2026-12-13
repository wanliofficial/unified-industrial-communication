// Package ppi 实现 Siemens S7-200 PPI（Profibus-FDL / S7 PDU）的读写编解码。
//
// # 来源
//
// 帧格式与 PDU 在两份独立实现上一致：
//   - blmz/s7-200-simulator 的 ppi_slave.py（S7-200 从站）；
//   - humbertogamez23/open-ppi-bridge 的 ppi_protocol.dart（主站）。
//
// 帧：
//
//	SD1（短帧）：10 DA SA FC FCS 16
//	SD2（长帧）：68 LE LE 68 DA SA FC PDU FCS 16
//
// FCS 是 DA..payload 的字节和（低 8 位）。PPI 的两步式事务：
//
//	主站 → SD2(FC=0x4C, S7-Job)   从站 → E5
//	主站 → SD1(FC=0x5C)           从站 → SD2(FC=0x08, S7-AckData)
//
// 站号 DA 默认 2，主站 SA 默认 0。S7-200 区域码：I=0x81、Q=0x82、M=0x83、
// V=0x84（DB1）、SM=0x05、S=0x04、AI=0x06、AQ=0x07。
package ppi

import (
	"encoding/binary"
	"fmt"
)

// 帧控制字符。
const (
	SD1     byte = 0x10
	SD2     byte = 0x68
	ED      byte = 0x16
	ACK     byte = 0xE5
	FCJob   byte = 0x4C
	FCReply byte = 0x08
	FCPoll  byte = 0x5C
	FCProbe byte = 0x49
)

// 区域码。
const (
	AreaS  byte = 0x04
	AreaSM byte = 0x05
	AreaAI byte = 0x06
	AreaAQ byte = 0x07
	AreaI  byte = 0x81
	AreaQ  byte = 0x82
	AreaM  byte = 0x83
	AreaV  byte = 0x84
)

// FCS 返回字节和（低 8 位）。
func FCS(data []byte) byte {
	var sum byte
	for _, b := range data {
		sum += b
	}
	return sum
}

// BuildSD1 组一条 SD1 帧。
func BuildSD1(da, sa, fc byte) []byte {
	fcs := FCS([]byte{da, sa, fc})
	return []byte{SD1, da, sa, fc, fcs, ED}
}

// BuildSD2 组一条 SD2 帧。
func BuildSD2(da, sa, fc byte, pdu []byte) ([]byte, error) {
	body := append([]byte{da, sa, fc}, pdu...)
	if len(body) > 255 {
		return nil, fmt.Errorf("ppi: SD2 body %d bytes exceeds 255", len(body))
	}
	frame := []byte{SD2, byte(len(body)), byte(len(body)), SD2}
	frame = append(frame, body...)
	frame = append(frame, FCS(body), ED)
	return frame, nil
}

// FrameLen 返回缓冲区开头一条完整帧的长度，ok=false 表示还不完整。
func FrameLen(buf []byte) (int, bool) {
	if len(buf) == 0 {
		return 0, false
	}
	switch buf[0] {
	case SD1:
		if len(buf) < 6 {
			return 0, false
		}
		return 6, true
	case SD2:
		if len(buf) < 4 {
			return 0, false
		}
		n := int(buf[1]) + 6
		if len(buf) < n {
			return 0, false
		}
		return n, true
	case ACK:
		return 1, true
	}
	return 0, false
}

// Frame 是一条 SD2 帧的解码结果。
type Frame struct {
	DA, SA, FC byte
	PDU        []byte
	Raw        []byte
}

// ParseSD2 校验并解析一条 SD2 帧。
func ParseSD2(raw []byte) (Frame, error) {
	if len(raw) < 7 || raw[0] != SD2 || raw[3] != SD2 || raw[len(raw)-1] != ED {
		return Frame{}, fmt.Errorf("ppi: bad SD2 frame")
	}
	n := int(raw[1])
	if n != int(raw[2]) || len(raw) != n+6 {
		return Frame{}, fmt.Errorf("ppi: SD2 length %d/%d, frame %d", raw[1], raw[2], len(raw))
	}
	body := raw[4 : 4+n]
	if FCS(body) != raw[len(raw)-2] {
		return Frame{}, fmt.Errorf("ppi: FCS mismatch")
	}
	return Frame{DA: body[0], SA: body[1], FC: body[2], PDU: append([]byte(nil), body[3:]...), Raw: raw}, nil
}

// BuildRead 组一条读请求 PDU。
//
// area 是区域码；offset 是字节偏移；count 是元素个数；bit=true 时按位读，
// offsetBits = offset*8 + bitIndex。
func BuildRead(area byte, bitOffset, count int, seq uint16, bit bool) ([]byte, error) {
	if bitOffset < 0 || bitOffset > 0xFFFFFF {
		return nil, fmt.Errorf("ppi: bit offset %d out of 24 bits", bitOffset)
	}
	if count < 1 || count > 0xFFFF {
		return nil, fmt.Errorf("ppi: count %d out of range", count)
	}
	transport := byte(0x02) // BYTE
	if bit {
		transport = 0x01 // BIT
	}
	db := byte(0)
	if area == AreaV {
		db = 1
	}
	pdu := []byte{
		0x32, 0x01, 0x00, 0x00, byte(seq >> 8), byte(seq),
		0x00, 0x0E, 0x00, 0x00,
		0x04, 0x01,
		0x12, 0x0A, 0x10, transport,
		byte(count >> 8), byte(count),
		db, 0x00,
		area,
		byte(bitOffset >> 16), byte(bitOffset >> 8), byte(bitOffset),
	}
	return pdu, nil
}

// BuildWrite 组一条写请求 PDU。data 为已按元素类型编码的字节。
func BuildWrite(area byte, bitOffset, count int, seq uint16, bit bool, data []byte) ([]byte, error) {
	if count < 1 || count > 0xFFFF {
		return nil, fmt.Errorf("ppi: count %d out of range", count)
	}
	db := byte(0)
	if area == AreaV {
		db = 1
	}
	transport := byte(0x04) // BYTE/WORD/DWORD
	bits := count * 8
	if bit {
		transport = 0x03 // BIT
		bits = count
	}
	paramLen := 0x000E
	dataLen := 4 + len(data)
	if len(data)%2 != 0 {
		data = append(data, 0)
		dataLen++
	}
	pdu := []byte{
		0x32, 0x01, 0x00, 0x00, byte(seq >> 8), byte(seq),
		byte(paramLen >> 8), byte(paramLen),
		byte(dataLen >> 8), byte(dataLen),
		0x05, 0x01,
		0x12, 0x0A, 0x10, transport,
		byte(count >> 8), byte(count),
		db, 0x00,
		area,
		byte(bitOffset >> 16), byte(bitOffset >> 8), byte(bitOffset),
		0x00, transport, byte(bits >> 8), byte(bits),
	}
	pdu = append(pdu, data...)
	return pdu, nil
}

// ParseReadData 从 AckData PDU 中取出数据区。
func ParseReadData(pdu []byte) ([]byte, error) {
	if len(pdu) < 12 || pdu[0] != 0x32 {
		return nil, fmt.Errorf("ppi: bad AckData PDU")
	}
	paramLen := int(binary.BigEndian.Uint16(pdu[6:8]))
	dataLen := int(binary.BigEndian.Uint16(pdu[8:10]))
	start := 10 + paramLen
	if dataLen < 4 || len(pdu) < start+dataLen {
		return nil, fmt.Errorf("ppi: truncated data item")
	}
	item := pdu[start : start+dataLen]
	if item[0] != 0xFF {
		return nil, fmt.Errorf("ppi: data item return code 0x%02X", item[0])
	}
	bits := int(binary.BigEndian.Uint16(item[2:4]))
	n := (bits + 7) / 8
	if n < 0 || 4+n > len(item) {
		return nil, fmt.Errorf("ppi: data length %d exceeds item %d", n, len(item))
	}
	return append([]byte(nil), item[4:4+n]...), nil
}

// ParseWriteResult 校验写应答的返回码。
func ParseWriteResult(pdu []byte) error {
	if len(pdu) < 12 || pdu[0] != 0x32 {
		return fmt.Errorf("ppi: bad write AckData PDU")
	}
	paramLen := int(binary.BigEndian.Uint16(pdu[6:8]))
	start := 10 + paramLen
	if len(pdu) < start+1 {
		return fmt.Errorf("ppi: truncated write result")
	}
	if pdu[start] != 0xFF {
		return fmt.Errorf("ppi: write return code 0x%02X", pdu[start])
	}
	return nil
}
