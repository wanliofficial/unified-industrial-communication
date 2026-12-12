// 从站侧的 MC 帧解析与应答构造（3E / 4E / 3E-ASCII）。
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
	head   int
	points int
	data   []byte // 位请求为按位打包的字节，字请求为 2 字节小端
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
