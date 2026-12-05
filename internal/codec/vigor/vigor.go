// Package vigor 实现丰炜（Vigor）VS 系列 PLC 通信协议的纯函数编解码。
//
// 丰炜 VS 系列走厂商自有串口协议（非 Modbus）。帧形态是「ASCII 头尾 + 二进制
// 命令区 + DLE 转义 + SUM(BCC)」的混合编码，三件事最容易写错，都在包注释里点明，
// 并有金帧逐字节复算守护：
//
//  1. **命令区是原始二进制，站号/长度/数量/地址都是二进制字节。** 这跟
//     Mewtocol（全 ASCII）不同，用串口助手看命令区是乱码属正常。
//
//  2. **DLE 转义只作用于命令区。** 命令区里任意位置出现 0x10（含站号、地址、
//     数量、数据），线上双写为 10 10，收侧折叠回单字节。帧头那一个 DLE 与帧尾
//     DLE+ETX 是结构字节，**不转义**。
//
//  3. **地址是 4 字节元件码 + 倒序 BCD 号码。** 号码格式成 6 位数字串后按 BCD
//     解释成 3 字节，再低字节在前（倒序）入帧。D100 → BCD 000100 → 00 01 00。
//     号码里若含 0x10（十进制不会出现，但数据/站号可能），再叠一层 DLE 转义。
//
// 帧形态（请求 code=0x02，应答 code=0x06）：
//
//	DLE code 命令区(转义后) DLE ETX BCC(2 位大写 hex)
//
// SUM(BCC) = 命令区**转义前**字节和 mod 256，转 2 位大写 hex ASCII，位于 ETX
// 之后（帧头尾与 DLE 不计入）。
package vigor

import (
	"fmt"
)

// 结构字节与命令码。
const (
	DLE = 0x10 // 数据链路转义 / 帧起始
	STX = 0x02 // 请求头第二字节
	ACK = 0x06 // 应答头第二字节
	ETX = 0x03 // 帧结束（前跟 DLE）

	CmdReadWord  = 0x20 // 读字（D/SD/R/T/C），最多 64 字
	CmdReadBit   = 0x21 // 读位（X/Y/M/SM/S/T 的触点、C 的线圈），最多 1024 位
	CmdWriteWord = 0x28 // 写字
	CmdWriteBit  = 0x29 // 写位
)

// 读命令区里长度字段恒为 07 00（2 字节：07 + 00），这是厂商手册的固定值，
// 与本次读几个无关（读几个由末尾的数量字段表达）。
const readLenLo, readLenHi = 0x07, 0x00

// 元件码（4 字节：第 1 字节类型 + 第 2..4 字节号码 BCD 倒序）。
// 来源：丰炜官方《VS 系列通讯协议》元件编码表 + 厂商手册示例 D1234→A0H 34H 12H 00H。
//
// 号码是「6 位数字串 → 3 字节 BCD → 低字节在前」：D1234 → "001234" → BCD
// 00 12 34 → 倒序 34 12 00。位元件额外在最前插一个 nibble 的位号（占第 1 字节
// 低 4 位，如 D100.B → 95H 0BH 10H 00H）。
type deviceCode struct {
	// name 是区名（小写，供配置）。
	name string
	// code 是 4 字节元件码，地址位已被填入。
	code [4]byte
	// isWord 表示字设备（可整字读写、不可位访问）。
	isWord bool
}

// wordDevice 返回字设备 D/SD/R/T/C 的元件码（号码已按倒序 BCD 填入）。
//
// C≥200 是 32 位计数器当前值，元件码改用 ADH（见元件编码表），本函数按此切换。
func wordDevice(name string, addr int) (deviceCode, bool) {
	switch name {
	case "d":
		if addr >= 9000 { // D≥9000 归 SD，地址减 9000
			return deviceCode{name: "sd", code: code4(0xA1, addr-9000, 0), isWord: true}, true
		}
		return deviceCode{name: "d", code: code4(0xA0, addr, 0), isWord: true}, true
	case "sd":
		return deviceCode{name: "sd", code: code4(0xA1, addr, 0), isWord: true}, true
	case "r":
		return deviceCode{name: "r", code: code4(0xA2, addr, 0), isWord: true}, true
	case "t":
		return deviceCode{name: "t", code: code4(0xA8, addr, 0), isWord: true}, true
	case "c":
		if addr >= 200 { // 32 位计数器当前值
			return deviceCode{name: "c", code: code4(0xAD, addr, 0), isWord: true}, true
		}
		return deviceCode{name: "c", code: code4(0xAC, addr, 0), isWord: true}, true
	}
	return deviceCode{}, false
}

// bitDevice 返回位设备 X/Y/M/SM/S 的线圈/触点元件码（整点即一位，无位内 nibble）。
//
// X/Y 是八进制编号：addr 是**八进制**点序，直接按十进制数字展开成 BCD（X15 →
// "000015" → 15 00 00；X17 → "000017" → 17 00 00，与厂商示例一致）。八进制语义
// 由用户在配置里负责，driver 原样格式化。
//
// 「字寄存器第 n 位」（D.b / R.b）是另一套编码（独立 device 字节 0x95/0x97 与
// 不同的字节布局），见 bitOnRegDevice，不走本函数。
func bitDevice(name string, addr, bit int) (deviceCode, bool) {
	var typeByte byte
	switch name {
	case "x":
		typeByte = 0x90
	case "y":
		typeByte = 0x91
	case "m":
		if addr >= 9000 { // M≥9000 归 SM，地址归 0（厂商手册的不对称规则）
			return deviceCode{name: "sm", code: code4(0x94, 0, 0), isWord: false}, true
		}
		typeByte = 0x92
	case "s":
		typeByte = 0x93
	case "sm":
		typeByte = 0x94
	default:
		return deviceCode{}, false
	}
	_ = bit
	return deviceCode{name: name, code: code4(typeByte, addr, 0), isWord: false}, true
}

// bitOnRegDevice 返回「字寄存器第 n 位」D.b / R.b 的元件码。
//
// 这是与整点位设备不同的一条编码路径，字节布局按厂商手册「暫存器位元元件」表：
//
//	byte1 = 0x95（D.b）/ 0x97（R.b）
//	byte2 = addr_个位<<4 | bit_nibble
//	byte3 = addr_百位<<4 | addr_十位
//	byte4 = addr_万位<<4 | addr_千位
//
// 金帧对照：D100.B → 95 0B 10 00（个位0|B=0B、百十=10、万千=00）；
// D123.F → 95 3F 12 00（个位3|F=3F、百十=12、万千=00）。addr 范围 D0..8999 /
// R0..25999，bit 0..15。
func bitOnRegDevice(name string, addr, bit int) (deviceCode, bool) {
	var typeByte byte
	switch name {
	case "d":
		typeByte = 0x95
	case "r":
		typeByte = 0x97
	default:
		return deviceCode{}, false
	}
	if addr < 0 || addr > 25999 || bit < 0 || bit > 15 {
		return deviceCode{}, false
	}
	ones := addr % 10
	tens := (addr / 10) % 10
	hundreds := (addr / 100) % 10
	thousands := (addr / 1000) % 10
	tenThousands := (addr / 10000) % 10
	return deviceCode{
		name:   name,
		isWord: false,
		code: [4]byte{
			typeByte,
			byte(ones)<<4 | byte(bit&0x0F),
			byte(hundreds)<<4 | byte(tens),
			byte(tenThousands)<<4 | byte(thousands),
		},
	}, true
}

// code4 组标准 4 字节元件码：typeByte + 倒序 BCD 号码(3 字节)。
//
// 号码格式成 6 位十进制串后按 BCD 解释、低字节在前：D1234 → "001234" → BCD
// 00 12 34 → 倒序 34 12 00。位号对标准元件码无意义（整点位设备的「位」就是整个
// 触点），始终 0。
func code4(typeByte byte, addr, bit int) [4]byte {
	_ = bit
	c := bcd0(addr)
	return [4]byte{typeByte, c[0], c[1], c[2]}
}

// bcd0 把 [0,999999] 的地址编成「低字节在前的 3 字节倒序 BCD」。
//
// 步骤：地址 → 6 位十进制串 → 按 hex 解释成 3 字节 BCD（高字节在前）→ 逆序。
// D100 → "000100" → 00 01 00 → 逆序 00 01 00（palindrome）；D1234 → "001234" →
// 00 12 34 → 逆序 34 12 00。号码恒 < 0x100000，故 6 位足够。
func bcd0(addr int) [3]byte {
	if addr < 0 || addr > 999999 {
		// 越界返回全 0；调用方应先做范围检查，此处兜底不 panic。
		return [3]byte{}
	}
	s := fmt.Sprintf("%06d", addr)
	// 高字节在前的 BCD。
	hi := hexNibble(s[0])<<4 | hexNibble(s[1])
	mid := hexNibble(s[2])<<4 | hexNibble(s[3])
	lo := hexNibble(s[4])<<4 | hexNibble(s[5])
	// 逆序：低字节在前入帧。
	return [3]byte{lo, mid, hi}
}

// hexNibble 把 '0'..'9' 转成 0..9（BCD 只涉及数字）。
func hexNibble(c byte) byte {
	if c >= '0' && c <= '9' {
		return c - '0'
	}
	return 0
}

// ---------------------------------------------------------------------------
// 转义 / 校验和
// ---------------------------------------------------------------------------

// escape 把命令区里的 0x10 双写为 10 10（只作用于命令区，帧头尾的 DLE 不转义）。
func escape(cmdArea []byte) []byte {
	out := make([]byte, 0, len(cmdArea)+2)
	for _, b := range cmdArea {
		if b == DLE {
			out = append(out, DLE, DLE)
		} else {
			out = append(out, b)
		}
	}
	return out
}

// unescape 把命令区里的 10 10 折叠回单字节 0x10（收侧）。
func unescape(wire []byte) ([]byte, error) {
	out := make([]byte, 0, len(wire))
	for i := 0; i < len(wire); i++ {
		if wire[i] == DLE {
			if i+1 >= len(wire) || wire[i+1] != DLE {
				return nil, fmt.Errorf("vigor: dangling DLE in command area")
			}
			out = append(out, DLE)
			i++ // 跳过被吞掉的第二个 DLE
			continue
		}
		out = append(out, wire[i])
	}
	return out, nil
}

// sum 计算命令区（转义前）字节和 mod 256，即 BCC 的原始字节值。
func sum(cmdArea []byte) byte {
	var s byte
	for _, b := range cmdArea {
		s += b
	}
	return s
}

// appendBCC 把 SUM 的 2 位大写 hex ASCII 追加到 dst。
func appendBCC(dst []byte, s byte) []byte {
	const hex = "0123456789ABCDEF"
	return append(dst, hex[s>>4], hex[s&0x0f])
}

// parseBCC 解析 ETX 之后的 2 位 hex ASCII 校验码。
func parseBCC(bcc []byte) (byte, error) {
	if len(bcc) < 2 {
		return 0, fmt.Errorf("vigor: BCC too short")
	}
	hi, ok1 := hexVal(bcc[0])
	lo, ok2 := hexVal(bcc[1])
	if !ok1 || !ok2 {
		return 0, fmt.Errorf("vigor: bad BCC %q", bcc[:2])
	}
	return hi<<4 | lo, nil
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// 请求构造
// ---------------------------------------------------------------------------

// BuildReadWords 构造读字请求（命令字 0x20），从 addr 起读 count 个字（1..64）。
//
// 返回线上字节：DLE STX + 转义后的命令区 + DLE ETX + BCC。命令区定长 10 字节：
//
//	站号 + 07 00 + 20 + 元件码(4) + 数量(2)
func BuildReadWords(station int, area string, addr, count int) ([]byte, error) {
	if count < 1 || count > 64 {
		return nil, fmt.Errorf("vigor: word read count %d out of range 1..64", count)
	}
	dev, ok := wordDevice(area, addr)
	if !ok {
		return nil, fmt.Errorf("vigor: %q is not a readable word area", area)
	}
	cmd := make([]byte, 0, 10)
	cmd = append(cmd, byte(station&0xFF), readLenLo, readLenHi, CmdReadWord)
	cmd = append(cmd, dev.code[:]...)
	cmd = append(cmd, byte(count&0xFF), byte(count>>8)) // 数量低字节在前
	return frame(0x02, cmd), nil
}

// BuildReadBits 构造读位请求（命令字 0x21），从 addr 起读 count 位（1..1024）。
func BuildReadBits(station int, area string, addr, count int) ([]byte, error) {
	if count < 1 || count > 1024 {
		return nil, fmt.Errorf("vigor: bit read count %d out of range 1..1024", count)
	}
	dev, ok := bitDevice(area, addr, 0)
	if !ok {
		return nil, fmt.Errorf("vigor: %q is not a readable bit area", area)
	}
	cmd := make([]byte, 0, 10)
	cmd = append(cmd, byte(station&0xFF), readLenLo, readLenHi, CmdReadBit)
	cmd = append(cmd, dev.code[:]...)
	cmd = append(cmd, byte(count&0xFF), byte(count>>8))
	return frame(0x02, cmd), nil
}

// BuildWriteWords 构造写字请求（命令字 0x28），从 addr 起写 words（每字 2 字节）。
//
// 命令区定长头部 10 字节（站号 + 数据字节数 + 命令字 + 元件码(4) + 数量(2)），
// 数据字节数 = 7 + 2n（命令字+元件码+数量 + 值的 2n 字节）。数据区块每字 2 字节、
// 高字节在前（与读应答同一口径）。
//
// 注：写字请求的数据区块精确排布在厂商手册表格里未逐字节示例，本实现按「7+2n、
// 每字高前」自洽建模，内置从站镜像一致；标注「codec 自洽、未经真机字节断言」。
func BuildWriteWords(station int, area string, addr int, words []byte) ([]byte, error) {
	if len(words) == 0 || len(words)%2 != 0 {
		return nil, fmt.Errorf("vigor: word write needs a non-empty even byte count, got %d", len(words))
	}
	n := len(words) / 2
	if n > 64 {
		return nil, fmt.Errorf("vigor: %d words in one frame, at most 64", n)
	}
	dev, ok := wordDevice(area, addr)
	if !ok {
		return nil, fmt.Errorf("vigor: %q is not a writable word area", area)
	}
	num := 7 + 2*n
	cmd := make([]byte, 0, 10+2*n)
	cmd = append(cmd, byte(station&0xFF), byte(num&0xFF), byte(num>>8), CmdWriteWord)
	cmd = append(cmd, dev.code[:]...)
	cmd = append(cmd, byte(n&0xFF), byte(n>>8))
	cmd = append(cmd, words...) // 高字节在前（调用方保证大端规范化）
	return frame(0x02, cmd), nil
}

// BuildWriteBits 构造整点写位请求（命令字 0x29），从 addr 起写 count 位。
//
// bits 是 8 位/字节打包的原始位数据（每位一个 bit，低字节低位在前）。命令区定长
// 头部 10 字节 + 数据。数据字节数 = 7 + len(bits)。
func BuildWriteBits(station int, area string, addr, count int, bits []byte) ([]byte, error) {
	if count < 1 || count > MaxBits {
		return nil, fmt.Errorf("vigor: bit write count %d out of range 1..%d", count, MaxBits)
	}
	dev, ok := bitDevice(area, addr, 0)
	if !ok {
		return nil, fmt.Errorf("vigor: %q is not a writable bit area", area)
	}
	num := 7 + len(bits)
	cmd := make([]byte, 0, 10+len(bits))
	cmd = append(cmd, byte(station&0xFF), byte(num&0xFF), byte(num>>8), CmdWriteBit)
	cmd = append(cmd, dev.code[:]...)
	cmd = append(cmd, byte(count&0xFF), byte(count>>8))
	cmd = append(cmd, bits...)
	return frame(0x02, cmd), nil
}

// BuildWriteBitOnReg 构造「寄存器第 n 位」原子写请求（命令字 0x29 + D.b/R.b 元件码）。
//
// D.b/R.b 走独立元件码（0x95/0x97），一次写 1 位。on 非 0 表示置位。这是丰炜协议
// 里无可替代的原子位写路径，避免主站做「读字-改位-写字」。
func BuildWriteBitOnReg(station int, area string, addr, bit int, on byte) ([]byte, error) {
	dev, ok := bitOnRegDevice(area, addr, bit)
	if !ok {
		return nil, fmt.Errorf("vigor: %q.%d is not a writable register-bit (area must be d/r)", area, addr)
	}
	var payload byte
	if on != 0 {
		payload = 0x01
	}
	num := 7 + 1 // 命令字+元件码+数量 + 1 字节位值
	cmd := make([]byte, 0, 11)
	cmd = append(cmd, byte(station&0xFF), byte(num&0xFF), byte(num>>8), CmdWriteBit)
	cmd = append(cmd, dev.code[:]...)
	cmd = append(cmd, 0x01, 0x00) // 数量 1 位
	cmd = append(cmd, payload)
	return frame(0x02, cmd), nil
}

// frame 组一条完整线上帧：DLE + code + 转义后的命令区 + DLE + ETX + BCC。
func frame(code byte, cmdArea []byte) []byte {
	out := make([]byte, 0, 1+1+len(cmdArea)+2+2+2)
	out = append(out, DLE, code)
	out = append(out, escape(cmdArea)...)
	out = append(out, DLE, ETX)
	out = appendBCC(out, sum(cmdArea))
	return out
}

// ---------------------------------------------------------------------------
// 应答解析
// ---------------------------------------------------------------------------

// Response 是一条已解析的应答帧（完整应答，含数据）。
type Response struct {
	Station int    // 站号
	ErrCode byte   // 错误码（0 = 正常）
	Number  int    // 数据字节数（含错误码字节）
	Words   []Word // 解析出的字（读字应答）
	Data    []byte // 命令区转义折叠后的原始字节（诊断用）
	Raw     []byte // 收到的原始帧
}

// Word 是一个读出的字设备值。
type Word struct {
	Addr int  // 首地址
	Hi   byte // 高字节（数据里紧跟 00 00 后的第 1 个数据字节）
	Lo   byte // 低字节
}

// BitData 返回读位应答的数据区块原始字节（8 位/字节打包）。
//
// 读字应答走 Words；读位应答的 Data 是位打包字节，本方法把它从命令区数据区块
// （cmdArea[4:]）取出。
func (r Response) BitData() []byte {
	if len(r.Data) <= 4 {
		return nil
	}
	return append([]byte(nil), r.Data[4:]...)
}

// ErrChecksum 表示 SUM(BCC) 不匹配。
type ErrChecksum struct {
	Got  byte
	Want byte
}

func (e *ErrChecksum) Error() string {
	return fmt.Sprintf("vigor: SUM mismatch: frame carries %02XH, computed %02XH", e.Want, e.Got)
}

// ErrCommand 表示命令/功能码不存在（错误码 0x31）。
type ErrCommand struct{ Code byte }

func (e *ErrCommand) Error() string {
	return fmt.Sprintf("vigor: command not supported (code %02XH)", e.Code)
}

// ErrAddress 表示地址越界（错误码 0x06）。
type ErrAddress struct{ Code byte }

func (e *ErrAddress) Error() string {
	return fmt.Sprintf("vigor: address out of range (code %02XH)", e.Code)
}

// ErrChecksumComm 表示通讯 SUM 错（错误码 0x02）。
type ErrChecksumComm struct{ Code byte }

func (e *ErrChecksumComm) Error() string {
	return fmt.Sprintf("vigor: communication SUM error (code %02XH)", e.Code)
}

// ErrCount 表示数据字节数或元件数为 0（错误码 0x04）。
type ErrCount struct{ Code byte }

func (e *ErrCount) Error() string {
	return fmt.Sprintf("vigor: zero data bytes or components (code %02XH)", e.Code)
}

// errFromCode 把应答里的错误码映射成具体错误类型。
func errFromCode(code byte) error {
	switch code {
	case 0x00:
		return nil
	case 0x02:
		return &ErrChecksumComm{code}
	case 0x04:
		return &ErrCount{code}
	case 0x06:
		return &ErrAddress{code}
	case 0x31:
		return &ErrCommand{code}
	}
	return fmt.Errorf("vigor: unknown error code %02XH", code)
}

// ParseResponse 校验并解析一条完整应答帧（DLE ACK … DLE ETX BCC）。
//
// 命令区结构：站号 + 数据字节数(L) + 数据字节数(H) + 错误码 + 数据区块。数据字节
// 数**包含错误码字节本身**（故数据区块 = Number-1 字节）。错误码非 0 时直接返回
// 对应错误。
//
// 读字应答的数据区块：本 codec 按「每字 2 字节、高字节在前」解析（`Hi, Lo`），与
// 内置从站镜像一致、回环自洽。**多字应答在真机数据区块内的精确排布（是否存在前导
// 计数字节）在厂商手册表格里被换行截断、未能逐字节钉死**，故多字值仅标「codec 自洽、
// 未经真机断言」；单字信封 + 转义 + BCC 已逐字节复算（见金帧）。
func ParseResponse(raw []byte) (Response, error) {
	if len(raw) < 6 || raw[0] != DLE || raw[1] != ACK {
		return Response{}, fmt.Errorf("vigor: bad response header % X", first(raw, 2))
	}
	// 末尾应是 DLE ETX + 2 字节 BCC。
	if len(raw) < 6 || raw[len(raw)-4] != DLE || raw[len(raw)-3] != ETX {
		return Response{}, fmt.Errorf("vigor: response lacks DLE ETX terminator")
	}
	cmdArea, err := unescape(raw[2 : len(raw)-4])
	if err != nil {
		return Response{}, err
	}
	want, err := parseBCC(raw[len(raw)-2:])
	if err != nil {
		return Response{}, err
	}
	if got := sum(cmdArea); got != want {
		return Response{}, &ErrChecksum{Got: got, Want: want}
	}
	if len(cmdArea) < 4 {
		return Response{}, fmt.Errorf("vigor: command area too short (%d bytes)", len(cmdArea))
	}
	resp := Response{
		Station: int(cmdArea[0]),
		ErrCode: cmdArea[3],
		Number:  int(cmdArea[1]) | int(cmdArea[2])<<8,
		Data:    cmdArea,
		Raw:     raw,
	}
	if resp.ErrCode != 0x00 {
		return resp, errFromCode(resp.ErrCode)
	}
	// 数据区块 = cmdArea[4:]（Number 含错误码 1 字节）。按每字 2 字节、高字节在前解析。
	// 读位应答的数据区块是按位打包的字节（长度不一定是 2 的倍数），此时 Word 解析
	// 不适用，Words 留空、由调用方走 BitData()。故此处不因奇数长度报错。
	body := cmdArea[4:]
	for i := 0; i+1 < len(body); i += 2 {
		resp.Words = append(resp.Words, Word{Hi: body[i], Lo: body[i+1]})
	}
	return resp, nil
}

func first(b []byte, n int) []byte {
	if len(b) < n {
		return b
	}
	return b[:n]
}

// FrameLen 判断缓冲区开头这一帧应答是否已完整，返回帧长（含 BCC）。
//
// 丰炜应答没有长度字段，只能靠结构定界：从 DLE ACK 起，扫到 **DLE ETX**（其后
// 没有第二个 DLE，即不是转义）且其后恰剩 2 字节 BCC。命令区里的 DLE 都以 10 10
// 出现，故「单个 DLE 后跟 ETX」就是帧尾。
func FrameLen(buf []byte) (int, bool) {
	if len(buf) < 2 || buf[0] != DLE || buf[1] != ACK {
		return 0, false
	}
	for i := 2; i < len(buf); i++ {
		if buf[i] != DLE {
			continue
		}
		// 命令区里的 DLE 必为 10 10（转义）；单个 DLE 才可能接 ETX。
		if i+1 < len(buf) && buf[i+1] == DLE {
			i++ // 跳过转义的第二个 DLE
			continue
		}
		// 单个 DLE：看是否接 ETX 且其后恰 2 字节 BCC。
		if i+1 < len(buf) && buf[i+1] == ETX {
			if len(buf) >= i+4 {
				return i + 4, true
			}
			return 0, false
		}
	}
	return 0, false
}

// RequestLen 判断缓冲区开头这一帧请求是否已完整，返回帧长。
//
// 请求同样无长度字段，靠 DLE STX … DLE ETX + 2 字节 BCC 定界，逻辑与 FrameLen
// 相同（请求 code=0x02、应答 code=0x06）。
func RequestLen(buf []byte) (int, bool) {
	if len(buf) < 2 || buf[0] != DLE || buf[1] != STX {
		return 0, false
	}
	for i := 2; i < len(buf); i++ {
		if buf[i] != DLE {
			continue
		}
		if i+1 < len(buf) && buf[i+1] == DLE {
			i++
			continue
		}
		if i+1 < len(buf) && buf[i+1] == ETX {
			if len(buf) >= i+4 {
				return i + 4, true
			}
			return 0, false
		}
	}
	return 0, false
}
