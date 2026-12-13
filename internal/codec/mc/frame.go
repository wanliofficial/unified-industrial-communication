// MC 帧族：3E / 4E / 3E-ASCII / A 兼容 1E（二进制与 ASCII）。
//
// 三者共享同一套「访问路径 + 监视定时器 + 命令 + 子命令 + 软元件」语义，
// 差别只在**封装**：
//
//	3E 二进制（mc.go 里的默认帧）
//	  请求  5000 | net pc io(2) st | len(2) | timer(2) | cmd(2) | sub(2) | 软元件…
//	  响应  D000 | net pc io(2) st | len(2) | end(2) | 数据
//
//	4E 二进制
//	  请求  5400 | serial(2) fixed(2) | net pc io(2) st | len(2) | timer(2) | cmd(2) | sub(2) | 软元件…
//	  响应  D400 | serial(2) fixed(2) | net pc io(2) st | len(2) | end(2) | 数据
//	  多出来的 4 字节是「串行号 + 固定值 0」，用来在多连接/多网络下把应答
//	  与请求配对。**串行号必须原样回显**，否则客户端无法区分两条并发应答。
//
//	3E ASCII
//	  全部字段按十六进制文本发送，宽度固定：
//	  请求  "5000" net(2) pc(2) io(4) st(2) len(4) timer(4) cmd(4) sub(4) 软元件(2+6) 点数(4) [数据]
//	  响应  "D000" net(2) pc(2) io(4) st(2) len(4) end(4) 数据
//	  注意 **len 计的是 ASCII 字符数**（结束码 4 字符 + 数据字符），不是字节数：
//	  照抄二进制口径会把长度写成一半，对端按长度切帧时会吃掉下一帧的开头。
//
// 1E 帧（A 兼容 1E，FX3U-ENET 等）刻意不与 3E 共用「长度字段 + 命令/子命令」
// 结构：它只有 1 字节副头部（读 0x01 / 写 0x03）、1 字节 PC 号、2 字节监视
// 定时器、4 字节起始软元件号、2 字节 ASCII 软元件码、1 字节点数，没有长度
// 字段，应答靠「请求点数 × 2 字节」定长收取；响应头只有 1 字节副头部 +
// 1 字节结束码，异常时再多 1 字节错误码。细节见 frame1e.go。
package mc

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Frame 是 MC 帧类型。
type Frame int

const (
	// Frame3E 是 QnA 兼容 3E 二进制帧（默认）。
	Frame3E Frame = iota
	// Frame4E 是 4E 二进制帧（带串行号，用于多网络/多连接配对）。
	Frame4E
	// FrameASCII 是 3E ASCII 帧（十六进制文本）。
	FrameASCII
	// Frame1E 是 A 兼容 1E 二进制帧（FX 系列以太网模块）。
	Frame1E
	// Frame1EASCII 是 A 兼容 1E ASCII 帧（同一帧结构的十六进制文本）。
	Frame1EASCII
)

// ParseFrame 解析帧名。空串按 3E 处理，便于配置里省略。
func ParseFrame(s string) (Frame, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "3e", "3e-binary", "binary":
		return Frame3E, nil
	case "4e":
		return Frame4E, nil
	case "ascii", "3e-ascii":
		return FrameASCII, nil
	case "1e", "1e-binary", "a1e":
		return Frame1E, nil
	case "1e-ascii", "a1e-ascii":
		return Frame1EASCII, nil
	}
	return 0, fmt.Errorf("mc: 未知帧类型 %q（可用 3e / 4e / ascii / 1e / 1e-ascii）", s)
}

// Name 返回配置里使用的帧名。
func (f Frame) Name() string {
	switch f {
	case Frame4E:
		return "4e"
	case FrameASCII:
		return "ascii"
	case Frame1E:
		return "1e"
	case Frame1EASCII:
		return "1e-ascii"
	}
	return "3e"
}

// 4E 的副头部：0x0054 → 线上 54 00；响应 0x00D4 → D4 00。
const (
	Subheader4ERequest  = 0x0054
	Subheader4EResponse = 0x00D4
)

// BuildReadFrame 按帧类型构造批量读请求。serial 仅 4E 使用。
func BuildReadFrame(f Frame, serial uint16, code byte, head, points int, bit bool) ([]byte, error) {
	return buildFrame(f, serial, CommandRead, code, head, points, bit, nil)
}

// BuildWriteFrame 按帧类型构造批量写请求。data 的口径与 3E 相同：
// 字单位每点 2 字节小端、位单位按位打包（ASCII 帧内部再转文本）。
func BuildWriteFrame(f Frame, serial uint16, code byte, head, points int, bit bool, data []byte) ([]byte, error) {
	if bit {
		want := (points + 7) / 8
		if len(data) != want {
			return nil, fmt.Errorf("mc: bit write needs %d bytes for %d points, got %d", want, points, len(data))
		}
	} else if len(data) != points*2 {
		return nil, fmt.Errorf("mc: word write needs %d bytes for %d points, got %d", points*2, points, len(data))
	}
	return buildFrame(f, serial, CommandWrite, code, head, points, bit, data)
}

func buildFrame(f Frame, serial uint16, command int, code byte, head, points int, bit bool, data []byte) ([]byte, error) {
	if head < 0 || head > maxHeadDevice {
		return nil, fmt.Errorf("mc: head device %d out of range 0..%#x", head, maxHeadDevice)
	}
	limit := maxWordPoints
	sub := SubcommandWord
	if bit {
		limit = maxBitPoints
		sub = SubcommandBit
	}
	if points <= 0 || points > limit {
		return nil, fmt.Errorf("mc: points %d out of range 1..%d", points, limit)
	}
	if f == Frame1E || f == Frame1EASCII {
		return nil, fmt.Errorf("mc: 1E 帧请使用 BuildRead1E/BuildWrite1E")
	}
	if f == FrameASCII {
		return buildASCII(command, code, head, points, bit, data)
	}

	// 二进制帧：3E 与 4E 的差别就是副头部之后多 4 字节。
	extra := 0
	subheader := uint16(SubheaderRequest)
	if f == Frame4E {
		extra = 4
		subheader = Subheader4ERequest
	}
	payload := 2 + 2 + 2 + 1 + 3 + 2 + len(data)
	out := make([]byte, 9+extra+payload)
	binary.LittleEndian.PutUint16(out[0:], subheader)
	if f == Frame4E {
		binary.LittleEndian.PutUint16(out[2:], serial) // 串行号
		binary.LittleEndian.PutUint16(out[4:], 0)      // 固定值
	}
	base := 2 + extra
	out[base] = 0x00   // 网络号
	out[base+1] = 0xFF // PC 号
	out[base+2] = 0xFF // 目标模块 IO 号（低）
	out[base+3] = 0x03 // 目标模块 IO 号（高）
	out[base+4] = 0x00 // 目标站号
	binary.LittleEndian.PutUint16(out[base+5:], uint16(payload))
	binary.LittleEndian.PutUint16(out[base+7:], DefaultTimer)
	binary.LittleEndian.PutUint16(out[base+9:], uint16(command))
	binary.LittleEndian.PutUint16(out[base+11:], uint16(sub))
	out[base+13] = code
	putUint24(out[base+14:], head)
	binary.LittleEndian.PutUint16(out[base+17:], uint16(points))
	copy(out[base+19:], data)
	return out, nil
}

// buildASCII 构造 3E ASCII 请求。
//
// 字段宽度（字符数）：副头部 4、网络号 2、PC 号 2、IO 号 4、站号 2、
// 数据长度 4、监视定时器 4、命令 4、子命令 4、软元件码 2、起始 6、点数 4。
// 数据长度 = 监视定时器之后的字符数（4+4+4+2+6+4 + 数据）。
func buildASCII(command int, code byte, head, points int, bit bool, data []byte) ([]byte, error) {
	sub := SubcommandWord
	if bit {
		sub = SubcommandBit
	}
	// 数据长度覆盖「监视定时器之后到数据末尾」的全部字符，与二进制帧
	// 「长度含监视定时器」的口径一致。漏掉定时器会让长度少 4，对端按长度
	// 切帧时会吃掉下一条报文的前 4 个字符。
	var body strings.Builder
	fmt.Fprintf(&body, "%04X", uint16(DefaultTimer))
	fmt.Fprintf(&body, "%04X", uint16(command))
	fmt.Fprintf(&body, "%04X", uint16(sub))
	fmt.Fprintf(&body, "%02X", code)
	fmt.Fprintf(&body, "%06X", head)
	fmt.Fprintf(&body, "%04X", uint16(points))
	body.WriteString(encodeASCIIData(data, bit))

	var out strings.Builder
	out.WriteString("5000")
	fmt.Fprintf(&out, "%02X", 0x00)   // 网络号
	fmt.Fprintf(&out, "%02X", 0xFF)   // PC 号
	fmt.Fprintf(&out, "%04X", 0x03FF) // 目标模块 IO 号
	fmt.Fprintf(&out, "%02X", 0x00)   // 目标站号
	fmt.Fprintf(&out, "%04X", body.Len())
	out.WriteString(body.String())
	return []byte(out.String()), nil
}

// encodeASCIIData 把二进制数据段转成 ASCII：字按 4 字符大端书写（与线序
// 的「低字节在前」等价，因为 PLC 按字读的是数值），位按 1 字符 0/1。
//
// 这里刻意**不**复用 hex.EncodeToString：字的线上顺序是「低字节先」，
// 直接十六进制转储会得到 "3412" 而 PLC 期待 "1234"。
func encodeASCIIData(data []byte, bit bool) string {
	if bit {
		var b strings.Builder
		for _, by := range data {
			for i := 0; i < 8; i++ {
				if by&(1<<uint(i)) != 0 {
					b.WriteByte('1')
				} else {
					b.WriteByte('0')
				}
			}
		}
		return b.String()
	}
	var b strings.Builder
	for i := 0; i+1 < len(data); i += 2 {
		fmt.Fprintf(&b, "%04X", binary.LittleEndian.Uint16(data[i:]))
	}
	return b.String()
}

// ParseResponseFrame 校验响应帧并返回二进制数据区。
//
// 返回的永远是**二进制**（字 2 字节小端、位 1 字节 0/1），ASCII 帧在这里
// 被还原，上层不必关心帧类型。
//
// bit 只影响 ASCII 帧：ASCII 的字段是 4 字符一个字、位段是 1 字符一点，
// 两者靠长度区分不可靠（8 个点也是 4 的整数倍，会被误判成 2 个字），
// 所以必须由调用方按请求语义显式告知。
func ParseResponseFrame(f Frame, bit bool, raw []byte) ([]byte, error) {
	if f == Frame1E || f == Frame1EASCII {
		return ParseResponse1E(raw)
	}
	if f == FrameASCII {
		return parseASCIIResponse(bit, raw)
	}
	return parseBinaryResponse(f, raw)
}

func parseBinaryResponse(f Frame, raw []byte) ([]byte, error) {
	extra := 0
	want := uint16(SubheaderResponse)
	if f == Frame4E {
		extra = 4
		want = Subheader4EResponse
	}
	headerLen := 9 + extra
	if len(raw) < headerLen+2 {
		return nil, fmt.Errorf("mc: response too short (%d bytes)", len(raw))
	}
	if got := binary.LittleEndian.Uint16(raw[0:]); got != want {
		return nil, fmt.Errorf("mc: bad response subheader % x", raw[0:2])
	}
	dataLen := int(binary.LittleEndian.Uint16(raw[2+extra+5:]))
	if dataLen < 2 {
		return nil, fmt.Errorf("mc: response data length %d < 2", dataLen)
	}
	if wantLen := headerLen + dataLen; len(raw) != wantLen {
		return nil, fmt.Errorf("mc: response length %d, header says %d", len(raw), wantLen)
	}
	code := binary.LittleEndian.Uint16(raw[headerLen:])
	if code != 0 {
		return nil, &EndCodeError{Code: code}
	}
	return raw[headerLen+2:], nil
}

func parseASCIIResponse(bit bool, raw []byte) ([]byte, error) {
	const headerLen = 18
	if len(raw) < headerLen {
		return nil, fmt.Errorf("mc: ascii response too short (%d chars)", len(raw))
	}
	if string(raw[0:4]) != "D000" {
		return nil, fmt.Errorf("mc: bad ascii response subheader %q", raw[0:4])
	}
	dataLen, err := parseHexUint(string(raw[14:18]))
	if err != nil {
		return nil, fmt.Errorf("mc: ascii data length %q: %w", raw[14:18], err)
	}
	body := raw[headerLen:]
	if len(body) != dataLen {
		return nil, fmt.Errorf("mc: ascii response body %d chars, header says %d", len(body), dataLen)
	}
	if len(body) < 4 {
		return nil, fmt.Errorf("mc: ascii response body too short (%d chars)", len(body))
	}
	code, err := parseHexUint(string(body[0:4]))
	if err != nil {
		return nil, fmt.Errorf("mc: ascii end code %q: %w", body[0:4], err)
	}
	if code != 0 {
		return nil, &EndCodeError{Code: uint16(code)}
	}
	return decodeASCIIData(bit, body[4:])
}

// decodeASCIIData 把 ASCII 数据段还原成二进制。
//
// 口径由 bit 决定而不是由长度推断：位段按 1 字符一点、再按位打包成字节，
// 与二进制帧的位数据口径保持一致；字段每 4 字符一个字。
func decodeASCIIData(bit bool, s []byte) ([]byte, error) {
	if !bit {
		out := make([]byte, 0, len(s)/2)
		for i := 0; i < len(s); i += 4 {
			v, err := parseHexUint(string(s[i : i+4]))
			if err != nil {
				return nil, fmt.Errorf("mc: ascii word %q: %w", s[i:i+4], err)
			}
			out = append(out, byte(v), byte(v>>8))
		}
		return out, nil
	}
	bits := make([]bool, len(s))
	for i, c := range s {
		switch c {
		case '0':
		case '1':
			bits[i] = true
		default:
			return nil, fmt.Errorf("mc: ascii bit %q at %d is not 0/1", c, i)
		}
	}
	return PackBits(bits), nil
}

// BuildResponseFrame 构造响应帧（供内置从站使用）。serial 仅 4E 回显。
//
// data 的口径与二进制帧一致（字 2 字节小端、位已按位打包）；bit 为真时
// ASCII 帧会把它展开成 1 字符一点。
func BuildResponseFrame(f Frame, serial uint16, bit bool, endCode uint16, data []byte) []byte {
	if f == FrameASCII {
		var body strings.Builder
		fmt.Fprintf(&body, "%04X", endCode)
		body.WriteString(encodeASCIIData(data, bit))

		var out strings.Builder
		out.WriteString("D000")
		fmt.Fprintf(&out, "%02X", 0x00)
		fmt.Fprintf(&out, "%02X", 0xFF)
		fmt.Fprintf(&out, "%04X", 0x03FF)
		fmt.Fprintf(&out, "%02X", 0x00)
		fmt.Fprintf(&out, "%04X", body.Len())
		out.WriteString(body.String())
		return []byte(out.String())
	}

	extra := 0
	subheader := uint16(SubheaderResponse)
	if f == Frame4E {
		extra = 4
		subheader = Subheader4EResponse
	}
	out := make([]byte, 11+extra+len(data))
	binary.LittleEndian.PutUint16(out[0:], subheader)
	if f == Frame4E {
		binary.LittleEndian.PutUint16(out[2:], serial)
		binary.LittleEndian.PutUint16(out[4:], 0)
	}
	base := 2 + extra
	out[base] = 0x00
	out[base+1] = 0xFF
	out[base+2] = 0xFF
	out[base+3] = 0x03
	out[base+4] = 0x00
	binary.LittleEndian.PutUint16(out[base+5:], uint16(2+len(data)))
	binary.LittleEndian.PutUint16(out[base+7:], endCode)
	copy(out[base+9:], data)
	return out
}

func parseHexUint(s string) (int, error) {
	var v int
	if _, err := fmt.Sscanf(s, "%X", &v); err != nil {
		return 0, err
	}
	return v, nil
}
