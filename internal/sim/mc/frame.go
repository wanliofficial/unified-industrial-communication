// 从站侧的 MC 帧解析与应答构造（3E / 4E / 3E-ASCII / A 兼容 1E）。
//
// 从站必须按**同一帧**应答：3E 请求回 3E 应答、4E 请求回 4E 应答并原样回显
// 串行号、ASCII 请求回 ASCII 应答。混帧的后果不是报错而是主站按错误的头长
// 去切流，之后整条连接错位。
//
// 帧类型由每个连接的第一条报文**自动识别**，不写进配置：
//   - 首字节 0x35（'5'）→ ASCII（"5000" 开头）；
//   - 首字节 0x50 → 3E 二进制；
//   - 首字节 0x54 → 4E 二进制。
//
// 三者的首字节互不相同，识别是确定的，不需要试探。
package mc

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"

	mccodec "uic/internal/codec/mc"
)

// request 是从站视角的一条请求（已归一成二进制字段）。
type request struct {
	frame  mccodec.Frame
	serial uint16
	cmd    uint16
	sub    uint16
	code   byte
	code1E uint16
	head   int
	points int
	data   []byte // 位请求为按位打包的字节，字请求为 2 字节小端
}

func (r request) is1E() bool {
	return r.frame == mccodec.Frame1E || r.frame == mccodec.Frame1EASCII
}

// readRequest 读一条请求：先读 2 字节判帧，再按该帧的头长读完。
func readRequest(conn net.Conn) (request, error) {
	lead := make([]byte, 2)
	if _, err := io.ReadFull(conn, lead); err != nil {
		return request{}, err
	}
	switch {
	case lead[0] == '5' && lead[1] == '0':
		return readASCII(conn)
	case lead[0] == '0' && (lead[1] == '1' || lead[1] == '2' || lead[1] == '3'):
		return read1EASCII(conn, lead)
	case (lead[0] == mccodec.Subheader1ERead || lead[0] == mccodec.Subheader1EWrite || lead[0] == 0x02) && lead[1] == 0xFF:
		return read1E(conn, lead)
	case lead[0] == byte(mccodec.Subheader4ERequest&0xFF) && lead[1] == byte(mccodec.Subheader4ERequest>>8):
		return readBinary(conn, mccodec.Frame4E, lead)
	case lead[0] == byte(mccodec.SubheaderRequest&0xFF) && lead[1] == byte(mccodec.SubheaderRequest>>8):
		return readBinary(conn, mccodec.Frame3E, lead)
	}
	return request{}, fmt.Errorf("mc sim: unknown subheader % x", lead)
}

func readBinary(conn net.Conn, frame mccodec.Frame, lead []byte) (request, error) {
	extra := 0
	if frame == mccodec.Frame4E {
		extra = 4
	}
	head := make([]byte, 9+extra)
	copy(head, lead)
	if _, err := io.ReadFull(conn, head[2:]); err != nil {
		return request{}, err
	}
	lenAt := 7 + extra
	dataLen := int(binary.LittleEndian.Uint16(head[lenAt:]))
	if dataLen < 2 || dataLen > 4096 {
		return request{}, fmt.Errorf("mc sim: invalid data length %d", dataLen)
	}
	body := make([]byte, dataLen)
	if _, err := io.ReadFull(conn, body); err != nil {
		return request{}, err
	}
	raw := append(head, body...)
	base := 2 + extra // 副头部之后的位置
	r := request{
		frame:  frame,
		cmd:    binary.LittleEndian.Uint16(raw[base+9:]),
		sub:    binary.LittleEndian.Uint16(raw[base+11:]),
		code:   raw[base+13],
		head:   mccodec.Uint24(raw[base+14:]),
		points: int(binary.LittleEndian.Uint16(raw[base+17:])),
	}
	if frame == mccodec.Frame4E {
		r.serial = binary.LittleEndian.Uint16(raw[2:4])
	}
	if len(raw) > base+19 {
		r.data = raw[base+19:]
	}
	return r, nil
}

// read1E 读一条 1E 二进制请求。1E 没有长度字段：写请求的数据长度由点数
// 推断（points × 2 字节）；读请求没有数据段。
func read1E(conn net.Conn, lead []byte) (request, error) {
	head := make([]byte, 12)
	copy(head, lead)
	if _, err := io.ReadFull(conn, head[2:]); err != nil {
		return request{}, err
	}
	r := request{
		frame:  mccodec.Frame1E,
		code1E: binary.LittleEndian.Uint16(head[8:10]),
		head:   int(binary.LittleEndian.Uint32(head[4:8])),
		points: int(head[10]),
	}
	switch head[0] {
	case mccodec.Subheader1ERead:
		r.cmd = mccodec.CommandRead
		r.sub = mccodec.SubcommandWord
	case mccodec.Subheader1EWrite:
		r.cmd = mccodec.CommandWrite
		r.sub = mccodec.SubcommandWord
	case 0x02:
		return request{}, fmt.Errorf("mc sim: 1E bit write is not supported")
	default:
		return request{}, fmt.Errorf("mc sim: unknown 1E subheader %#02x", head[0])
	}
	if r.cmd == mccodec.CommandWrite && r.sub == mccodec.SubcommandWord {
		n := r.points * 2
		if n < 0 || n > 4096 {
			return request{}, fmt.Errorf("mc sim: invalid 1E write length %d", n)
		}
		r.data = make([]byte, n)
		if _, err := io.ReadFull(conn, r.data); err != nil {
			return request{}, err
		}
	}
	return r, nil
}

// read1EASCII 读一条 1E ASCII 请求：24 字符头 + 写数据（每字节 2 字符）。
func read1EASCII(conn net.Conn, lead []byte) (request, error) {
	text := make([]byte, 24)
	copy(text, lead)
	if _, err := io.ReadFull(conn, text[2:]); err != nil {
		return request{}, err
	}
	raw, err := decodeHexBytes(text)
	if err != nil {
		return request{}, fmt.Errorf("mc sim: 1E ASCII header %q: %w", text, err)
	}
	r := request{
		frame:  mccodec.Frame1EASCII,
		code1E: binary.BigEndian.Uint16(raw[8:10]),
		head:   int(binary.BigEndian.Uint32(raw[4:8])),
		points: int(raw[10]),
	}
	switch raw[0] {
	case mccodec.Subheader1ERead:
		r.cmd = mccodec.CommandRead
		r.sub = mccodec.SubcommandWord
	case mccodec.Subheader1EWrite:
		r.cmd = mccodec.CommandWrite
		r.sub = mccodec.SubcommandWord
	default:
		return request{}, fmt.Errorf("mc sim: unknown 1E ASCII subheader %#02x", raw[0])
	}
	if r.cmd == mccodec.CommandWrite {
		n := r.points * 2
		if n < 0 || n > 4096 {
			return request{}, fmt.Errorf("mc sim: invalid 1E ASCII write length %d", n)
		}
		dataText := make([]byte, n*2)
		if _, err := io.ReadFull(conn, dataText); err != nil {
			return request{}, err
		}
		r.data, err = decodeHexBytes(dataText)
		if err != nil {
			return request{}, fmt.Errorf("mc sim: 1E ASCII write data: %w", err)
		}
	}
	return r, nil
}

// decodeHexBytes 把十六进制文本每 2 字符还原成 1 字节。
func decodeHexBytes(s []byte) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("odd hex length %d", len(s))
	}
	out := make([]byte, 0, len(s)/2)
	for i := 0; i < len(s); i += 2 {
		v, err := hexUint(s[i : i+2])
		if err != nil {
			return nil, err
		}
		out = append(out, byte(v))
	}
	return out, nil
}

// readASCII 读一条 ASCII 请求并还原成二进制字段。
func readASCII(conn net.Conn) (request, error) {
	head := make([]byte, 18)
	head[0], head[1] = '5', '0'
	if _, err := io.ReadFull(conn, head[2:]); err != nil {
		return request{}, err
	}
	bodyLen, err := hexUint(head[14:18])
	if err != nil {
		return request{}, fmt.Errorf("mc sim: ascii length %q: %w", head[14:18], err)
	}
	if bodyLen < 24 || bodyLen > 8192 {
		return request{}, fmt.Errorf("mc sim: invalid ascii length %d", bodyLen)
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(conn, body); err != nil {
		return request{}, err
	}
	// body 从监视定时器开始（数据长度覆盖它），因此命令从第 4 个字符起。
	cmd, err := hexUint(body[4:8])
	if err != nil {
		return request{}, fmt.Errorf("mc sim: ascii command %q: %w", body[4:8], err)
	}
	sub, err := hexUint(body[8:12])
	if err != nil {
		return request{}, fmt.Errorf("mc sim: ascii subcommand %q: %w", body[8:12], err)
	}
	code, err := hexUint(body[12:14])
	if err != nil {
		return request{}, fmt.Errorf("mc sim: ascii device code %q: %w", body[12:14], err)
	}
	devNo, err := hexUint(body[14:20])
	if err != nil {
		return request{}, fmt.Errorf("mc sim: ascii device number %q: %w", body[14:20], err)
	}
	points, err := hexUint(body[20:24])
	if err != nil {
		return request{}, fmt.Errorf("mc sim: ascii points %q: %w", body[20:24], err)
	}
	r := request{
		frame:  mccodec.FrameASCII,
		cmd:    uint16(cmd),
		sub:    uint16(sub),
		code:   byte(code),
		head:   devNo,
		points: points,
	}
	tail := body[24:]
	if uint16(sub) == mccodec.SubcommandBit {
		r.data = asciiBitsToPacked(tail)
	} else {
		r.data = asciiWordsToBinary(tail)
	}
	return r, nil
}

// asciiWordsToBinary 把 "1234ABCD" 这类文本还原成 2 字节小端字序列。
func asciiWordsToBinary(s []byte) []byte {
	out := make([]byte, 0, len(s)/2)
	for i := 0; i+4 <= len(s); i += 4 {
		v, err := hexUint(s[i : i+4])
		if err != nil {
			continue
		}
		out = append(out, byte(v), byte(v>>8))
	}
	return out
}

// asciiBitsToPacked 把 "1011…" 还原成按位打包的字节（首点 = bit0）。
func asciiBitsToPacked(s []byte) []byte {
	bits := make([]bool, len(s))
	for i, c := range s {
		bits[i] = c == '1'
	}
	return mccodec.PackBits(bits)
}

// buildResponse 按请求的帧构造应答。
func buildResponse(r request, endCode uint16, data []byte) []byte {
	if r.is1E() {
		var code, detail byte
		if endCode != 0 {
			code = byte(endCode)
			detail = byte(endCode >> 8)
			if code == 0 {
				code = 0x50
			}
		}
		return mccodec.BuildResponse1E(r.frame == mccodec.Frame1EASCII, code, detail, data)
	}
	bit := r.sub == mccodec.SubcommandBit
	return mccodec.BuildResponseFrame(r.frame, r.serial, bit, endCode, data)
}

func hexUint(b []byte) (int, error) {
	v := 0
	if len(b) == 0 {
		return 0, fmt.Errorf("empty")
	}
	for _, c := range b {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v += int(c - '0')
		case c >= 'a' && c <= 'f':
			v += int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v += int(c-'A') + 10
		default:
			return 0, fmt.Errorf("not hex: %q", c)
		}
	}
	return v, nil
}
