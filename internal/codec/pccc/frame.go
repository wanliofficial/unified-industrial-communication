// Package pccc 实现罗克韦尔 PCCC 命令集与 DF1 数据链路帧编解码。
//
// 纯函数、无 I/O：BuildFrame/ParseFrame 等只做字节进字节出，金帧可逐字节断言。
// 两个驱动（pccc-serial / pccc-tcp）共享本包。
//
// 金帧来源：Rockwell 1770-6.5.16（DF1 链路层）与 1770-RM516（PCCC 命令集）。
//
// 关键事实（均取自 1770-6.5.16，勿改）：
//   - BCC = 帧内数据字节的 8 位和的二进制补码（two's complement），不是 XOR。
//     收端校验方式是 sum(bytes)+BCC == 0 (mod 256)。
//   - 一个 DLE DLE 代表数据值 0x10，且只按一个字节计入 BCC/CRC。
//   - 控制字符：DLE=0x10 STX=0x02 ETX=0x03 SOH=0x01 EOT=0x04 ENQ=0x05
//     ACK=0x06 NAK=0x0F。注意 NAK 是 0x0F，不是 0x15（那是 Modbus）。
package pccc

import (
	"errors"
	"fmt"
)

// Checksum 选择 DF1 帧的校验方式。
type Checksum int

const (
	// ChecksumBCC：单字节二进制补码和（DF1 默认，多数 SLC 500）。
	ChecksumBCC Checksum = iota
	// ChecksumCRC16：双字节 CRC-16（部分设备/PLC-5）。
	ChecksumCRC16
)

// DF1 控制字符（1770-6.5.16 Table 2.A/2.B）。
const (
	dle byte = 0x10
	stx byte = 0x02
	etx byte = 0x03
	soh byte = 0x01
	eot byte = 0x04
	enq byte = 0x05
	ack byte = 0x06
	nak byte = 0x0F
)

var (
	errLoneDLE = errors.New("pccc: lone DLE in stuffed data")
	errNoETX   = errors.New("pccc: missing DLE ETX terminator")
	errTrunc   = errors.New("pccc: truncated frame")
)

// Stuff 对数据做 DLE 填充：每个 0x10 写成 0x10 0x10。
func Stuff(data []byte) []byte {
	out := make([]byte, 0, len(data)+2)
	for _, b := range data {
		if b == dle {
			out = append(out, dle, dle)
		} else {
			out = append(out, b)
		}
	}
	return out
}

// Unstuff 去掉 DLE 填充。孤立的 0x10（无配对）报错——收端漏检去填充会让
// 含 0x10 的载荷 BCC 必失败，是高频 bug 点。
//
// 注意：本函数只处理「正文区间」内的 DLE，不含终止符 DLE ETX；终止符由
// ParseFrame 用 scanBody 处理。
func Unstuff(data []byte) ([]byte, error) {
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != dle {
			out = append(out, data[i])
			continue
		}
		if i+1 >= len(data) || data[i+1] != dle {
			return nil, errLoneDLE
		}
		out = append(out, dle)
		i++
	}
	return out, nil
}

// bcc 返回数据的二进制补码和（DF1 BCC）。
//
// 1770-6.5.16 §5-4：收端把数据字节与 BCC 一起累加，结果应为 0。因此
// 发端 BCC = (0 - sum(data)) & 0xFF。金帧：sum(08 09 06 00 02 04 03)=0x20 →
// BCC=0xE0；含一个 0x10（只计一次）sum=0x2E → BCC=0xD2。
func bcc(data []byte) byte {
	var sum byte
	for _, b := range data {
		sum += b
	}
	return -sum
}

// BCCFor 是 bcc 的导出包装，供上层在两个场景复用同一算法：
//   - 半双工轮询帧 DLE ENQ STN BCC（BCC 覆盖 STN）
//   - 驱动层需要单独算校验而不整帧封包时
//
// 语义与内部 bcc 完全一致（数据字节 8 位和的二进制补码），金帧见 TestBCCGolden。
func BCCFor(data []byte) byte { return bcc(data) }

// crc16 计算 DF1 CRC-16。
//
// 1770-6.5.16 §5-6 给出的多项式为 X^16 + X^15 + X^2 + X^0（0x8005），
// LSB 先出，即反射实现用 0xA001、初值 0x0000（CRC-16/ARC 同族）。
//
// ⚠️ 未经字节序金帧验证：本函数返回 (高字节, 低字节)。若现场 CRC 不匹配，
// 优先怀疑两字节在线路上的先后顺序（先低后高 vs 先高后低），按实际抓包
// 调整 BuildFrame/ParseFrame 的两字节写入顺序，并补 TestCRC16GoldenFrame。
func crc16(data []byte) (hi, lo byte) {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return byte(crc >> 8), byte(crc)
}

// checksumBytes 返回给定校验方式下要附加到帧尾的字节。
func checksumBytes(data []byte, cs Checksum) ([]byte, error) {
	switch cs {
	case ChecksumBCC:
		return []byte{bcc(data)}, nil
	case ChecksumCRC16:
		h, l := crc16(data)
		return []byte{h, l}, nil
	default:
		return nil, fmt.Errorf("pccc: unknown checksum %d", cs)
	}
}

// verifyChecksum 校验 frameTail（校验字节）是否匹配 data。
func verifyChecksum(data, tail []byte, cs Checksum) error {
	switch cs {
	case ChecksumBCC:
		if len(tail) != 1 {
			return fmt.Errorf("pccc: BCC frame needs 1 check byte, got %d", len(tail))
		}
		if tail[0] != bcc(data) {
			return fmt.Errorf("pccc: BCC mismatch: got %02x want %02x", tail[0], bcc(data))
		}
	case ChecksumCRC16:
		if len(tail) != 2 {
			return fmt.Errorf("pccc: CRC frame needs 2 check bytes, got %d", len(tail))
		}
		h, l := crc16(data)
		if tail[0] != h || tail[1] != l {
			return fmt.Errorf("pccc: CRC mismatch")
		}
	default:
		return fmt.Errorf("pccc: unknown checksum %d", cs)
	}
	return nil
}

// BuildFrame 把 PCCC 数据区封成完整 DF1 帧。
//
// 两种封帧共享同一份「逻辑链路数据」：
//
//	linkData = DST SRC CMD STS(=0) TNSHi TNSLo PCCC-data
//
// 区别只在线上头尾：
//   - fullDuplex=true（点对点/全双工）：DLE STX + Stuff(linkData) + DLE ETX + 校验
//   - fullDuplex=false（多站/半双工）：DLE SOH DST + DLE STX + Stuff(SRC CMD STS TNS data)
//   - DLE ETX + 校验；此时 DST 就是从站 STN，且计入 BCC。
//
// BCC/CRC 始终覆盖 linkData（未填充的逻辑字节）。DST 在半双工里既在 SOH
// 头出现，也计入 linkData 的 BCC，符合 1770-6.5.16「STN 计入 BCC」的示例。
func BuildFrame(dst, src, cmd byte, tns uint16, pcccData []byte, cs Checksum, fullDuplex bool) ([]byte, error) {
	linkData := []byte{dst, src, cmd, 0x00, byte(tns >> 8), byte(tns)}
	linkData = append(linkData, pcccData...)

	ck, err := checksumBytes(linkData, cs)
	if err != nil {
		return nil, err
	}

	var wire []byte
	if fullDuplex {
		wire = append(wire, dle, stx)
		wire = append(wire, Stuff(linkData)...)
	} else {
		// 半双工：SOH 后紧跟 STN，再 DLE STX 接其余链路数据。
		wire = append(wire, dle, soh)
		wire = append(wire, Stuff([]byte{dst})...)
		wire = append(wire, dle, stx)
		wire = append(wire, Stuff(linkData[1:])...)
	}
	wire = append(wire, dle, etx)
	wire = append(wire, ck...)
	return wire, nil
}

// ParseFrame 解析一条完整 DF1 帧（去填充、校验、拆字段）。
func ParseFrame(raw []byte, cs Checksum, fullDuplex bool) (dst, src, cmd byte, tns uint16, pcccData []byte, err error) {
	if len(raw) < 4 || raw[0] != dle {
		return 0, 0, 0, 0, nil, errTrunc
	}

	var body []byte
	var tailStart int
	if fullDuplex {
		if raw[1] != stx {
			return 0, 0, 0, 0, nil, errors.New("pccc: full-duplex frame must start DLE STX")
		}
		body, tailStart, err = scanBody(raw, 2)
		if err != nil {
			return 0, 0, 0, 0, nil, err
		}
	} else {
		if raw[1] != soh {
			return 0, 0, 0, 0, nil, errors.New("pccc: half-duplex frame must start DLE SOH")
		}
		stn, n, e := scanOne(raw, 2)
		if e != nil {
			return 0, 0, 0, 0, nil, e
		}
		if n+1 >= len(raw) || raw[n] != dle || raw[n+1] != stx {
			return 0, 0, 0, 0, nil, errors.New("pccc: half-duplex header needs DLE STX after STN")
		}
		rest, ts, e := scanBody(raw, n+2)
		if e != nil {
			return 0, 0, 0, 0, nil, e
		}
		body = append([]byte{stn}, rest...)
		tailStart = ts
	}

	if err := verifyChecksum(body, raw[tailStart:], cs); err != nil {
		return 0, 0, 0, 0, nil, err
	}
	if len(body) < 6 {
		return 0, 0, 0, 0, nil, fmt.Errorf("pccc: link data %d < 6 bytes", len(body))
	}
	dst, src, cmd = body[0], body[1], body[2]
	tns = uint16(body[4])<<8 | uint16(body[5])
	return dst, src, cmd, tns, body[6:], nil
}

// scanBody 从 start 起按 DF1 数据符号规则累积，直到 DLE ETX。
// 返回去填充后的 body 与 DLE ETX 之后的下标。
func scanBody(raw []byte, start int) (body []byte, next int, err error) {
	i := start
	for i < len(raw) {
		if raw[i] != dle {
			body = append(body, raw[i])
			i++
			continue
		}
		if i+1 >= len(raw) {
			return nil, 0, errTrunc
		}
		switch raw[i+1] {
		case dle:
			body = append(body, dle)
			i += 2
		case etx:
			return body, i + 2, nil
		default:
			return nil, 0, fmt.Errorf("pccc: control 0x%02x after DLE inside message", raw[i+1])
		}
	}
	return nil, 0, errNoETX
}

// scanOne 读取一个数据符号（可能是 DLE DLE），返回其值与下一位置。
func scanOne(raw []byte, at int) (byte, int, error) {
	if at >= len(raw) {
		return 0, 0, errTrunc
	}
	if raw[at] != dle {
		return raw[at], at + 1, nil
	}
	if at+1 >= len(raw) {
		return 0, 0, errTrunc
	}
	if raw[at+1] == dle {
		return dle, at + 2, nil
	}
	return 0, 0, fmt.Errorf("pccc: control 0x%02x after DLE in header", raw[at+1])
}
