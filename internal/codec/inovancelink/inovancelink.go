// Package inovancelink 实现汇川 Computer Link 的纯函数编解码。
//
// 汇川 H2U/H3U 的「计算机链接协议」是三菱 FX-Links 多站计算机链接的兼容
// 实现（HSL 里叫 InovanceComputerLink，映射到 MelsecFxLinks）。本包只做
// 「字节 ↔ 结构」：不建连接、不读时钟、不持有状态，主站与内置从站共用这
// 一份帧构造与解析，避免两边对同一条帧的理解漂移。
//
// 一条 FX-Links 消息在线上是全 ASCII 的。请求与应答是两种不同的定界：
//
//	请求  ENQ 站号 FF 命令 延时 首软元件 数量 SUM
//	应答  STX 站号 FF 数据 ETX SUM
//
// 逐段（以「读 D106 一个字」为例）：
//
//	ENQ          0x05，请求起始控制码
//	"00"         站号，**两位十六进制大写**（00H..0FH，D8121 设定）
//	"FF"         PLC 标识，固定 "FF"（即两个 ASCII 'F'，0x46 0x46）
//	"WR"         命令字母：BR 读位 / WR 读字 / BW 写位 / WW 写字
//	"0"          报文等待，1 位十六进制（0..F，单位 10ms）
//	"D0106"      首软元件：「字母 + 4 位数字」（D 寄存器 106）
//	"01"         数量，两位十六进制（这里 1 个字）
//	SUM          累加和，两位十六进制大写
//
// 应答：
//
//	STX          0x02，应答起始控制码
//	"00" "FF"    站号 / PLC 标识（回显）
//	"D431"       数据，每字 4 个十六进制字符，**高位在前**
//	ETX          0x03，应答结束控制码
//	SUM          累加和，两位十六进制大写
//
// 四个最容易写错的地方，都在这里说清楚：
//
//  1. **SUM 从帧头之后算起，不含帧头控制码。** 这跟 Mewtocol（BCC 含头部
//     `%`）正好相反。请求的 SUM 覆盖「站号 .. 数量」（ENQ 之后到数量含），
//     应答的 SUM 覆盖「站号 .. ETX」（STX 之后到 ETX 含）。两个都不含帧头
//     控制码本身，也不含 SUM 自身。例：请求 `… 01` 求和得 0x331，取低字节
//     0x31 → 线上写 "31"；应答 `… ETX` 求和得 0x1CB，取低字节 0xCB → "CB"。
//     （这两个数已逐字节复算，见测试。）
//
//  2. **首软元件是「字母 + 数字」文本，不是纯十六进制地址。** `D0106` 是
//     D 寄存器第 106 号，不是地址 0x0106。这与三菱编程口协议（`addr*2 +
//     1000H` 那种纯 hex 地址）是两套体系，不能混。
//
//  3. **应答数据每字 4 个十六进制字符、高位在前。** 值 0xD431 线上写
//     "D431"。这与 Mewtocol 的「字内低字节在前」相反。
//
//  4. **本包只实现字设备（WR/WW）。** 位设备的成批读/写（BR/BW）其「位
//     在数据区的打包方式」在手头一手来源里没有被逐字节核实（点单位与字
//     单位两种口径并存），故**本轮不实现位帧**——写了也只是把猜测固化成
//     「已验证」的假象。位点位由驱动层明确拒绝并说明，留给拿到官方逐字节
//     手册后再补。这条边界是有意为之，不是遗漏。
package inovancelink

import (
	"fmt"
	"strings"
)

// 控制码与固定字段。
const (
	ENQ   = 0x05 // 请求起始
	STX   = 0x02 // 应答起始
	ETX   = 0x03 // 应答结束
	PLCID = "FF" // PLC 标识，固定两个 ASCII 'F'
	// Delay 是报文等待字段的取值（1 位十六进制）。0 表示不等。
	// 手册单位 10ms，0..F；取 0 是保守值（大多数单机连接不需要等待）。
	Delay = "0"
)

// 命令字母。本包只用到读/写字两条；BR/BW 见包注释「只实现字设备」。
const (
	CmdReadBits   = "BR" // 成批读位（本轮不实现，见包注释）
	CmdReadWords  = "WR" // 成批读字
	CmdWriteBits  = "BW" // 成批写位（本轮不实现，见包注释）
	CmdWriteWords = "WW" // 成批写字
)

// 帧长限制。手册给读字一次最多 64 个字；写字同样受此限。
const (
	MaxWords = 64
	// maxFrame 是收帧上限，防止对端一直不回 ETX 时无限吞字节。
	maxFrame = 512
)

// hexDigits 是大写十六进制字符表（SUM、数量、数据都用大写）。
const hexDigits = "0123456789ABCDEF"

// ---------------------------------------------------------------------------
// 帧构造（请求）
// ---------------------------------------------------------------------------

// BuildReadWords 构造「成批读字」（WR）请求，读 [addr, addr+count-1]。
//
// device 是软元件字母（'D'/'T'/'C' 等字设备），addr 是十进制点序（线上
// 写成 4 位数字文本），count 是要读的字数（1..MaxWords）。
//
// 注意 addr 按**十进制**格式化为 4 位数字串（D106 → "D0106"）。X/Y 这类
// 八进制编号的位设备不在本函数的字读写范围内（见 Build*Bits 的边界说明）。
func BuildReadWords(station int, device byte, addr, count int) ([]byte, error) {
	head, err := headDevice(device, addr)
	if err != nil {
		return nil, err
	}
	if count < 1 || count > MaxWords {
		return nil, fmt.Errorf("inovancelink: read count %d out of range 1..%d", count, MaxWords)
	}
	body, err := requestBody(station, CmdReadWords, head, count)
	if err != nil {
		return nil, err
	}
	return finishRequest(body), nil
}

// BuildWriteWords 构造「成批写字」（WW）请求，从 addr 起写 data（大端原始
// 字节，每字 2 字节）。
//
// 线上数据每字 4 个十六进制字符、高位在前：data {0xD4,0x31} 写 "D431"。
func BuildWriteWords(station int, device byte, addr int, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%2 != 0 {
		return nil, fmt.Errorf("inovancelink: word write needs a non-empty even byte count, got %d", len(data))
	}
	words := len(data) / 2
	if words > MaxWords {
		return nil, fmt.Errorf("inovancelink: %d words in one frame, at most %d", words, MaxWords)
	}
	head, err := headDevice(device, addr)
	if err != nil {
		return nil, err
	}
	body, err := requestBody(station, CmdWriteWords, head, words)
	if err != nil {
		return nil, err
	}
	enc, err := EncodeWords(data)
	if err != nil {
		return nil, err
	}
	body += enc
	return finishRequest(body), nil
}

// headDevice 把「软元件字母 + 十进制点序」格式化成线上首软元件文本（如 D0106）。
func headDevice(device byte, addr int) (string, error) {
	if !isDeviceLetter(device) {
		return "", fmt.Errorf("inovancelink: device byte %q is not a known soft-element letter", device)
	}
	if addr < 0 || addr > 9999 {
		return "", fmt.Errorf("inovancelink: device address %d out of range 0..9999", addr)
	}
	return fmt.Sprintf("%c%04d", device, addr), nil
}

// requestBody 组「ENQ 之后、SUM 之前」的正文：站号 + FF + 命令 + 延时 +
// 首软元件 + 数量，其中数量是 count 的两位十六进制大写。
func requestBody(station int, cmd, head string, count int) (string, error) {
	st, err := formatStation(station)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%s%s%s%s%02X", st, PLCID, cmd, Delay, head, count), nil
}

// finishRequest 把正文加上 ENQ 头与 SUM：ENQ + 正文 + SUM(正文累加和)。
func finishRequest(body string) []byte {
	frame := make([]byte, 0, 1+len(body)+2)
	frame = append(frame, ENQ)
	frame = append(frame, body...)
	frame = appendHexByte(frame, Sum([]byte(body)))
	return frame
}

// ---------------------------------------------------------------------------
// 求和 / 站号 / 十六进制
// ---------------------------------------------------------------------------

// Sum 计算一段字节的累加和，取低字节（mod 256）。
//
// 调用方必须只把 **帧头控制码之后、SUM 之前** 的字节传进来：请求传
// 「站号..数量」，应答传「站号..ETX」。帧头（ENQ/STX）与 SUM 自身都不参与。
func Sum(b []byte) byte {
	var s byte
	for _, c := range b {
		s += c
	}
	return s
}

// formatStation 把站号格式化成两位十六进制大写（00..0F）。
//
// FX-Links 站号由 D8121 设定，范围 00H..0FH；写成十六进制而非十进制——
// 站号 10 是 "0A" 而不是 "10"。这与 Mewtocol 站号用十进制相反。
func formatStation(station int) (string, error) {
	if station < 0 || station > 0x0F {
		return "", fmt.Errorf("inovancelink: station %d out of range 0..15 (00H..0FH)", station)
	}
	return fmt.Sprintf("%02X", station), nil
}

// ParseStation 解析两位十六进制站号文本。
func ParseStation(text string) (int, error) {
	if len(text) != 2 {
		return 0, fmt.Errorf("inovancelink: station field %q must be 2 characters", text)
	}
	v, err := parseHexByte(text)
	if err != nil {
		return 0, fmt.Errorf("inovancelink: bad station %q: %w", text, err)
	}
	if int(v) > 0x0F {
		return 0, fmt.Errorf("inovancelink: station %q out of range 00H..0FH", text)
	}
	return int(v), nil
}

func appendHexByte(dst []byte, b byte) []byte {
	return append(dst, hexDigits[b>>4], hexDigits[b&0x0f])
}

func parseHexByte(s string) (byte, error) {
	if len(s) != 2 {
		return 0, fmt.Errorf("want 2 hex digits, got %d", len(s))
	}
	v, err := parseHex2(s)
	if err != nil {
		return 0, err
	}
	return byte(v), nil
}

func parseHex2(s string) (uint8, error) {
	var v uint8
	for i := 0; i < len(s); i++ {
		c := s[i]
		var d uint8
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'A' && c <= 'F':
			d = c - 'A' + 10
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		default:
			return 0, fmt.Errorf("%q is not a hex digit", string(c))
		}
		v = v<<4 | d
	}
	return v, nil
}

// ---------------------------------------------------------------------------
// 软元件字母表
// ---------------------------------------------------------------------------

// 本包支持的字设备字母（WR/WW）。位设备（X/Y/M/S/T/C 触点）见包注释边界。
var wordDevices = map[byte]string{
	'D': "数据寄存器 D",
	'T': "定时器当前值 T",
	'C': "计数器当前值 C",
	'R': "文件寄存器 R",
}

var bitDevices = map[byte]string{
	'X': "输入继电器 X（八进制编号）",
	'Y': "输出继电器 Y（八进制编号）",
	'M': "内部继电器 M",
	'S': "状态继电器 S",
	'T': "定时器触点 T",
	'C': "计数器触点 C",
}

func isDeviceLetter(b byte) bool {
	b = toUpper(b)
	_, w := wordDevices[b]
	_, x := bitDevices[b]
	return w || x
}

func toUpper(b byte) byte {
	if b >= 'a' && b <= 'z' {
		return b - 'a' + 'A'
	}
	return b
}

// ---------------------------------------------------------------------------
// 应答解析
// ---------------------------------------------------------------------------

// Response 是一条已解析的应答帧。
type Response struct {
	// Station 是回显的站号（十六进制值的十进制表示）。
	Station int
	// Data 是数据区正文字符串（每字 4 个十六进制字符，不含 STX/ETX/SUM）。
	Data string
	// Raw 是收到的原始帧，供诊断与 CLI 的 -raw 使用。
	Raw []byte
}

// Words 返回应答数据声明的字数（每字 4 个 hex 字符）。
func (r Response) Words() int { return len(r.Data) / 4 }

// ChecksumError 表示 SUM 不匹配。
type ChecksumError struct {
	Got  byte // 从帧里算出来的
	Want byte // 帧里携带的
}

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("inovancelink: SUM mismatch: frame carries %02XH, computed %02XH", e.Want, e.Got)
}

// ParseResponse 校验并解析一条完整应答帧（含 STX、ETX 与 SUM）。
//
// 帧结构：STX + 站号(2) + FF(2) + 数据(n) + ETX(1) + SUM(2)，共 8+n 字节。
// SUM 覆盖「站号 .. ETX」（STX 之后、含 ETX）。
func ParseResponse(raw []byte) (Response, error) {
	if len(raw) < 8 {
		return Response{}, fmt.Errorf("inovancelink: response too short (%d bytes)", len(raw))
	}
	if raw[0] != STX {
		return Response{}, fmt.Errorf("inovancelink: bad response header %#x (want STX 0x02)", raw[0])
	}
	if raw[len(raw)-3] != ETX {
		return Response{}, fmt.Errorf("inovancelink: response does not carry ETX before SUM (got %#x)", raw[len(raw)-3])
	}
	station, err := ParseStation(string(raw[1:3]))
	if err != nil {
		return Response{}, err
	}
	if string(raw[3:5]) != PLCID {
		return Response{}, fmt.Errorf("inovancelink: PLC id %q is not %q", raw[3:5], PLCID)
	}
	// SUM 覆盖 raw[1:len-2]（站号..ETX），携带值在最后 2 字节。
	want, err := parseHexByte(string(raw[len(raw)-2:]))
	if err != nil {
		return Response{}, fmt.Errorf("inovancelink: bad SUM %q: %w", raw[len(raw)-2:], err)
	}
	if got := Sum(raw[1 : len(raw)-2]); got != want {
		return Response{}, &ChecksumError{Got: got, Want: want}
	}
	return Response{
		Station: station,
		Data:    string(raw[5 : len(raw)-3]),
		Raw:     raw,
	}, nil
}

// FrameLen 判断缓冲区开头这一帧应答是否已完整，返回帧长（含 SUM）。
//
// 应答的数据区全是十六进制 ASCII（'0'-'9'/'A'-'F'），不会出现 0x03，因此
// ETX 是唯一的结束标记：扫到第一个 0x03，若其后至少有 2 字节 SUM 即整帧。
// 返回 false 表示「还没读到 ETX + SUM」（或超上限）。
func FrameLen(buf []byte) (int, bool) {
	for i, c := range buf {
		if c == ETX {
			if len(buf) >= i+3 {
				return i + 3, true
			}
			return 0, false
		}
		if i >= maxFrame {
			return 0, false
		}
	}
	return 0, false
}

// RequestLen 判断缓冲区开头这一帧请求是否已完整，返回帧长。
//
// 请求没有 ETX，只能按结构推导长度：ENQ + 站号2 + FF2 + 命令2 + 延时1 +
// 首软元件5 + 数量2 + [数据] + SUM2。数据长度：WR 为 0，WW 为 4×数量。
// 首软元件恒为「字母+4 位数字」共 5 字符（本包的 headDevice 保证）。
func RequestLen(buf []byte) (int, bool) {
	const headerLen = 1 + 2 + 2 + 2 + 1 + 5 + 2 // ENQ..数量 的字节数 = 15
	if len(buf) < headerLen {
		return 0, false
	}
	if buf[0] != ENQ {
		return 0, false
	}
	cmd := string(buf[5:7])
	countHex := string(buf[13:15])
	count, err := parseHex2(countHex)
	if err != nil {
		return 0, false
	}
	dataLen := 0
	switch cmd {
	case CmdWriteWords:
		dataLen = int(count) * 4
	case CmdReadWords:
		dataLen = 0
	default:
		// BR/BW 等本轮不实现的命令：长度无法按本包规则推导。
		return 0, false
	}
	frameLen := headerLen + dataLen + 2 // + SUM(2)
	if len(buf) < frameLen {
		return 0, false
	}
	return frameLen, true
}

// ---------------------------------------------------------------------------
// 数据编解码
// ---------------------------------------------------------------------------

// DecodeWords 把应答数据区（每字 4 个十六进制字符、高位在前）解成大端规范化
// 的字节。值 "D431" → 0xD4, 0x31。
func DecodeWords(data string) ([]byte, error) {
	if len(data)%4 != 0 {
		return nil, fmt.Errorf("inovancelink: word data length %d is not a multiple of 4", len(data))
	}
	out := make([]byte, 0, len(data)/2)
	for i := 0; i < len(data); i += 4 {
		w, err := parseHex2(data[i : i+2])
		if err != nil {
			return nil, fmt.Errorf("inovancelink: bad word data %q at offset %d", data[i:i+4], i)
		}
		l, err := parseHex2(data[i+2 : i+4])
		if err != nil {
			return nil, fmt.Errorf("inovancelink: bad word data %q at offset %d", data[i:i+4], i)
		}
		out = append(out, w, l)
	}
	return out, nil
}

// EncodeWords 是 DecodeWords 的逆操作：把大端字节写成每字 4 hex、高位在前。
func EncodeWords(b []byte) (string, error) {
	if len(b)%2 != 0 {
		return "", fmt.Errorf("inovancelink: word encode needs an even byte count, got %d", len(b))
	}
	var sb strings.Builder
	sb.Grow(len(b) * 2)
	for i := 0; i < len(b); i += 2 {
		sb.WriteByte(hexDigits[b[i]>>4])
		sb.WriteByte(hexDigits[b[i]&0x0f])
		sb.WriteByte(hexDigits[b[i+1]>>4])
		sb.WriteByte(hexDigits[b[i+1]&0x0f])
	}
	return sb.String(), nil
}
