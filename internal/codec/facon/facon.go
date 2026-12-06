// Package facon 实现永宏（FATEK）FBs 系列 FACON 协议的纯函数编解码。
//
// 只做「字节 ↔ 结构」：不建连接、不读时钟、不持有状态。主站驱动与内置从站
// 共用这里的区域表、地址文法与 LRC 校验，避免两边对同一帧的理解漂移。
//
// ============================ 帧格式（厂商手册逐字节核实）============================
//
// 一条命令或应答帧是 6 个区段的 ASCII 文本：
//
//	STX(02H) | 站号(2 HEX) | 命令码(2) | 本文(0~500) | 侦误值(2 HEX) | ETX(03H)
//
// 逐段（依据 FATEK 官方手册《附錄一 FATEK 通訊協定》§1.2/§1.4，示例帧已复算）：
//
//   - **STX / ETX**：0x02 / 0x03。判帧：长度 ≥5 且末字节 0x03。
//   - **站号**：两位 HEX ASCII（站 1 → "01"，站 16 → "10"），1..0xFE；0 为广播。
//   - **命令码**：两位 HEX ASCII（"44"/"45"/"46"/"47"）。应答原样回显收到的命令码。
//   - **本文**：命令的正文（地址 / 数值）；应答正文首字符是错误码（'0' 为无错，
//     其后才是状态或数据；有错则本文仅这一个错误码字符）。
//   - **侦误值（LRC）**：把 STX 起至本文末的**全部 ASCII 码值**依次相加、忽略进位
//     取低 8 位，编成两位大写 HEX ASCII，位于 ETX 之前。**含 STX 与站号**——这是
//     从其它 STX/ETX 协议迁移时最易算错的一点。
//
// 手册 §命令40 示例复算（验证「含 STX」的算法）：
//
//	命令  STX+"01"+"40" = 02 30 31 34 30 → 和 = 0x02+0x30+0x31+0x34+0x30 = 0xC7
//	整帧  02 30 31 34 30 43 37 03，侦误值 "C7" 与手册一致 ✓
//
// ============================ 地址文法 ====================================
//
//	位区（X/Y/M/S/T/C）：单点地址 = 区码 + 4 位十进制（X0050）。
//	字区（D/R/RT/RC）  ：字地址   = 区码 + 5 位十进制（D00000 / R00000 / RT0000）。
//	位区按字访问       ：命令 46/47 读位区时须在区码前加 'W'（WX0000），
//	                     且多帧分包时地址按每字 16 位（×16）推进，字区按 ×1。
//
// 数值一律十进制（上限 65535）。位状态在本文里用 '1'(ON)/'0'(OFF) 单字符表示。
package facon

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// 帧定界符。
const (
	STX = 0x02
	ETX = 0x03
)

// hexDigits 是大写十六进制字符表，LRC 与地址都用它。
const hexDigits = "0123456789ABCDEF"

// 命令码。只收录采集主路径用到的四条 + 探活/控制各一条。
const (
	// CmdStatus   读 PLC 概略系统状态（40H）。探活用，无正文。
	CmdStatus = "40"
	// CmdRunStop  RUN/STOP 控制（41H）。
	CmdRunStop = "41"
	// CmdReadBits    连续多个单点状态读取（44H），1~256 点。
	CmdReadBits = "44"
	// CmdWriteBits   连续多个单点状态写入（45H），1~256 点。
	CmdWriteBits = "45"
	// CmdReadWords   连续多个缓存器数据读取（46H），1~64 字。
	CmdReadWords = "46"
	// CmdWriteWords  连续多个缓存器数据写入（47H），1~64 字。
	CmdWriteWords = "47"
)

// 帧长限制。
const (
	// MaxData 是本文上限（手册 §1.2：0~500 ASCII 字符）。
	MaxData = 500
	// MaxFrame 是整帧上限：STX(1)+站号(2)+命令(2)+本文(500)+侦误值(2)+ETX(1)。
	MaxFrame = MaxData + 8
	// MinFrame 是最短合法帧：STX+站号2+命令2+侦误值2+ETX = 8。
	MinFrame = 8
	// MaxBits 是一次位读写（44/45）能带的点数上限（手册：1~256，00H 表示 256）。
	MaxBits = 256
	// MaxWords 是一次字读写（46/47）能带字数上限（手册：1~64）。
	MaxWords = 64
)

// ---------------------------------------------------------------------------
// LRC 侦误值
// ---------------------------------------------------------------------------

// LRC 把 STX 起至 body 末的全部码值相加、忽略进位取低 8 位。
//
// body 必须已含 STX、站号、命令码与本文，**不含**侦误值与 ETX。
func LRC(body []byte) byte {
	var sum byte
	for _, c := range body {
		sum += c
	}
	return sum
}

// AppendLRC 计算并追加侦误值与 ETX。body 含义同 LRC。
func AppendLRC(body []byte) []byte {
	sum := LRC(body)
	out := make([]byte, 0, len(body)+3)
	out = append(out, body...)
	out = append(out, hexDigits[sum>>4], hexDigits[sum&0x0f], ETX)
	return out
}

// ---------------------------------------------------------------------------
// 站号
// ---------------------------------------------------------------------------

// Broadcast 是广播站号（线上 "00"）。
const Broadcast = 0x00

// Station 是目标站号（1..0xFE）。
type Station int

// Validate 校验站号。0 是广播（合法但采集不用，见 mewtocol 同说明）。
func (s Station) Validate() error {
	if s == Broadcast {
		return nil
	}
	if s < 1 || s > 0xFE {
		return fmt.Errorf("facon: station number %d out of range 1..254", int(s))
	}
	return nil
}

// Format 返回两位 HEX ASCII。
func (s Station) Format() string {
	return fmt.Sprintf("%02X", int(s))
}

// ParseStation 解析两位 HEX ASCII 站号。
func ParseStation(text string) (Station, error) {
	if len(text) != 2 {
		return 0, fmt.Errorf("facon: station field %q must be 2 hex digits", text)
	}
	v, err := strconv.ParseUint(text, 16, 8)
	if err != nil {
		return 0, fmt.Errorf("facon: station field %q is not two hex digits", text)
	}
	return Station(v), nil
}

// ---------------------------------------------------------------------------
// 区域表
// ---------------------------------------------------------------------------

// Kind 是区域种类。
type Kind int

const (
	// KindBit 是位区：X/Y/M/S/T/C。可按点读写，也可加 W 前缀按字读写。
	KindBit Kind = iota
	// KindWord 是纯字区：D/R/RT/RC。只能按字读写。
	KindWord
)

// Area 描述一个可寻址区域。
type Area struct {
	// Code 是线上区码（1~2 个大写字母，如 "X"、"D"、"RT"）。
	Code string
	// Key 是配置里用的规范短名（小写）。
	Key  string
	Kind Kind
	Name string
	// Wordable 表示该位区可加 'W' 前缀按字访问（X/Y/M/S/T/C 为真；纯字区为假，
	// 因为它们本身就没有位语义）。
	Wordable bool
}

// areas 是区域表。顺序按「接点区 → 字区」展示，与点表书写习惯一致。
var areas = []Area{
	{Code: "X", Key: "x", Kind: KindBit, Name: "输入继电器 X", Wordable: true},
	{Code: "Y", Key: "y", Kind: KindBit, Name: "输出继电器 Y", Wordable: true},
	{Code: "M", Key: "m", Kind: KindBit, Name: "内部继电器 M", Wordable: true},
	{Code: "S", Key: "s", Kind: KindBit, Name: "步进继电器 S", Wordable: true},
	{Code: "T", Key: "t", Kind: KindBit, Name: "定时器接点 T", Wordable: true},
	{Code: "C", Key: "c", Kind: KindBit, Name: "计数器接点 C", Wordable: true},

	{Code: "D", Key: "d", Kind: KindWord, Name: "数据寄存器 D"},
	{Code: "R", Key: "r", Kind: KindWord, Name: "暂存寄存器 R"},
	{Code: "RT", Key: "rt", Kind: KindWord, Name: "定时器寄存器 RT"},
	{Code: "RC", Key: "rc", Kind: KindWord, Name: "计数器寄存器 RC"},
	{Code: "F", Key: "f", Kind: KindWord, Name: "文件寄存器 F"},
}

// aliases 把现场常见写法映射到规范键。
var aliases = map[string]string{
	"d": "d", "dr": "d", "hr": "r",
	"r": "r", "rt": "rt", "rc": "rc", "f": "f",
	"t": "t", "c": "c",
	"x": "x", "y": "y", "m": "m", "s": "s",
}

// Lookup 按区名查区域定义。大小写不敏感，接受别名，也直接接受区码。
func Lookup(name string) (Area, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if a, ok := aliases[key]; ok {
		key = a
	}
	for _, a := range areas {
		if a.Key == key {
			return a, true
		}
		if strings.EqualFold(a.Code, name) {
			return a, true
		}
	}
	return Area{}, false
}

// Areas 返回全部区域定义（固定顺序）。
func Areas() []Area { return append([]Area(nil), areas...) }

// Keys 返回全部规范区名（固定顺序）。
func Keys() []string {
	out := make([]string, 0, len(areas))
	for _, a := range areas {
		out = append(out, a.Key)
	}
	return out
}

// ---------------------------------------------------------------------------
// 地址编码
// ---------------------------------------------------------------------------

// bitAddress 把「区 + 点号」编成 5 字符单点地址（区码 + 4 位十进制）。
func bitAddress(area Area, num int) (string, error) {
	if num < 0 || num > 9999 {
		return "", fmt.Errorf("facon: %s%d out of range 0..9999", area.Code, num)
	}
	return fmt.Sprintf("%s%04d", area.Code, num), nil
}

// wordAddress 把「区 + 字偏移」编成字地址文本。
//
//   - 纯字区（D/R/RT/RC/F）：手册规定 16 位寄存器地址定长 **6 字符**，即
//     「区码 + (6-区码长度) 位十进制」。D/R/F 是 1 字母 + 5 位（D00000），
//     RT/RC 是 2 字母 + 4 位（RT0000）——两者都是 6 字符，PLC 按定长字段解析。
//   - 位区按字访问：'W' + 区码 + 4 位十进制（WX0000 / WM0000），同样 6 字符。
func wordAddress(area Area, offset int) (string, error) {
	if area.Kind == KindWord {
		width := 6 - len(area.Code)
		if width < 1 {
			return "", fmt.Errorf("facon: %s register code too long", area.Code)
		}
		limit := 1
		for i := 0; i < width; i++ {
			limit *= 10
		}
		if offset < 0 || offset >= limit {
			return "", fmt.Errorf("facon: %s%d out of range 0..%d", area.Code, offset, limit-1)
		}
		return fmt.Sprintf("%s%0*d", area.Code, width, offset), nil
	}
	// 位区按字：W 前缀 + 4 位十进制（WX0000，6 字符）。
	if !area.Wordable {
		return "", fmt.Errorf("facon: %s cannot be addressed as a word", area.Code)
	}
	if offset < 0 || offset > 9999 {
		return "", fmt.Errorf("facon: W%s%d out of range 0..9999", area.Code, offset)
	}
	return fmt.Sprintf("W%s%04d", area.Code, offset), nil
}

// FormatBitAddress 返回位区点在线上帧里的地址编码（如 "M0100"）。
//
// 与 bitAddress 相同，只是导出给 CLI 的 -raw 对照用：把点表写的 offset 与
// 实际发上线的字符并排显示，是排查「点号 vs 字号」混淆最直接的手段。
func FormatBitAddress(area Area, num int) (string, error) { return bitAddress(area, num) }

// FormatWordAddress 返回字地址在线上帧里的编码（如 "D00012"、"WY0008"）。
func FormatWordAddress(area Area, offset int) (string, error) { return wordAddress(area, offset) }

// hexCount 把点数/字数编成两位 HEX（256 与 64 用 00 表示 256；字 64 = 40H）。
//
// 手册规则：N=00H 表示 256（位命令）。字命令上限 64=0x40，直接编 "40"。
func hexCount(n, max int) (string, error) {
	if n < 1 || n > max {
		return "", fmt.Errorf("facon: count %d out of range 1..%d", n, max)
	}
	if n == 256 {
		return "00", nil
	}
	return fmt.Sprintf("%02X", n), nil
}

// ---------------------------------------------------------------------------
// 请求帧
// ---------------------------------------------------------------------------

// request 组一条请求帧：STX + 站号 + 命令码 + 本文 + LRC + ETX。
func request(st Station, cmd, data string) ([]byte, error) {
	if err := st.Validate(); err != nil {
		return nil, err
	}
	if len(data) > MaxData {
		return nil, fmt.Errorf("facon: %s data is %d chars, over the %d-char limit", cmd, len(data), MaxData)
	}
	frame := make([]byte, 0, 8+len(cmd)+len(data))
	frame = append(frame, STX)
	frame = append(frame, st.Format()...)
	frame = append(frame, cmd...)
	frame = append(frame, data...)
	return AppendLRC(frame), nil
}

// BuildReadBits 构造连续多点状态读（44H）。num 从 start 起连续 count 个点。
func BuildReadBits(st Station, area Area, start, count int) ([]byte, error) {
	if area.Kind != KindBit {
		return nil, fmt.Errorf("facon: %s is not a bit area", area.Code)
	}
	cnt, err := hexCount(count, MaxBits)
	if err != nil {
		return nil, err
	}
	addr, err := bitAddress(area, start)
	if err != nil {
		return nil, err
	}
	return request(st, CmdReadBits, cnt+addr)
}

// BuildWriteBits 构造连续多点状态写（45H）。从 start 起写 count 个点。
func BuildWriteBits(st Station, area Area, start int, values []bool) ([]byte, error) {
	if area.Kind != KindBit {
		return nil, fmt.Errorf("facon: %s is not a bit area", area.Code)
	}
	cnt, err := hexCount(len(values), MaxBits)
	if err != nil {
		return nil, err
	}
	addr, err := bitAddress(area, start)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	sb.Grow(len(values))
	for _, v := range values {
		if v {
			sb.WriteByte('1')
		} else {
			sb.WriteByte('0')
		}
	}
	return request(st, CmdWriteBits, cnt+addr+sb.String())
}

// BuildReadWords 构造连续多字读（46H）。从 offset 起读 count 个字。
//
// 位区（Wordable）按字访问会自动加 W 前缀；纯字区直接区码 + 5 位。
func BuildReadWords(st Station, area Area, offset, count int) ([]byte, error) {
	cnt, err := hexCount(count, MaxWords)
	if err != nil {
		return nil, err
	}
	addr, err := wordAddress(area, offset)
	if err != nil {
		return nil, err
	}
	return request(st, CmdReadWords, cnt+addr)
}

// BuildWriteWords 构造连续多字写（47H）。从 offset 起写 count 个字。
//
// data 是大端规范化的原始字节，每字 2 字节；本函数负责换成线上的 4 个 HEX
// 字符。字内字节序经厂商手册 §46 示例核实为**高字节在前**：R12=10A5H 在线上
// 即 "10A5"。与 value.Encode 的大端规范化一致。
func BuildWriteWords(st Station, area Area, offset int, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%2 != 0 {
		return nil, fmt.Errorf("facon: word write needs a non-empty even byte count, got %d", len(data))
	}
	words := len(data) / 2
	cnt, err := hexCount(words, MaxWords)
	if err != nil {
		return nil, err
	}
	addr, err := wordAddress(area, offset)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	sb.Grow(words * 4)
	for i := 0; i < len(data); i += 2 {
		// 大端：高字节在前。
		sb.WriteByte(hexDigits[data[i]>>4])
		sb.WriteByte(hexDigits[data[i]&0x0f])
		sb.WriteByte(hexDigits[data[i+1]>>4])
		sb.WriteByte(hexDigits[data[i+1]&0x0f])
	}
	return request(st, CmdWriteWords, cnt+addr+sb.String())
}

// BuildStatus 构造读 PLC 概略系统状态（40H）。无正文。
func BuildStatus(st Station) ([]byte, error) {
	return request(st, CmdStatus, "")
}

// BuildRunStop 构造 RUN/STOP 控制（41H）。run=true 时正文为 '1'（RUN），
// false 为 '0'（STOP）。
func BuildRunStop(st Station, run bool) ([]byte, error) {
	if run {
		return request(st, CmdRunStop, "1")
	}
	return request(st, CmdRunStop, "0")
}

// ParseCount 解析两位十六进制计数。位命令里 "00" 表示 256。
func ParseCount(text string) (int, error) {
	if len(text) != 2 {
		return 0, fmt.Errorf("facon: count field %q must be 2 hex digits", text)
	}
	v, err := strconv.ParseUint(text, 16, 8)
	if err != nil {
		return 0, fmt.Errorf("facon: count field %q is not two hex digits", text)
	}
	return int(v), nil
}

// ParseBitAddress 解析 5 字符单点地址（区码 + 4 位十进制，如 M0100）。
func ParseBitAddress(text string) (Area, int, error) {
	for _, a := range areas {
		if a.Kind != KindBit {
			continue
		}
		if rest, ok := strings.CutPrefix(text, a.Code); ok {
			n, err := parseDecDigits(rest)
			if err != nil {
				return Area{}, 0, fmt.Errorf("facon: bit address %q: %w", text, err)
			}
			return a, n, nil
		}
	}
	return Area{}, 0, fmt.Errorf("facon: unknown bit address %q", text)
}

// ParseWordAddress 解析 6 字符字地址：纯字区（D00000/RT0000）或位区按字
// （WX0000）。区码长短不一，按最长前缀匹配，避免 "R" 抢走 "RT"。
func ParseWordAddress(text string) (Area, int, error) {
	sorted := append([]Area(nil), areas...)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i].Code) > len(sorted[j].Code) })

	if strings.HasPrefix(text, "W") {
		body := text[1:]
		for _, a := range sorted {
			if a.Kind != KindBit || !a.Wordable {
				continue
			}
			if rest, ok := strings.CutPrefix(body, a.Code); ok {
				n, err := parseDecDigits(rest)
				if err != nil {
					return Area{}, 0, fmt.Errorf("facon: word address %q: %w", text, err)
				}
				return a, n, nil
			}
		}
		return Area{}, 0, fmt.Errorf("facon: unknown word address %q", text)
	}
	for _, a := range sorted {
		if a.Kind != KindWord {
			continue
		}
		if rest, ok := strings.CutPrefix(text, a.Code); ok {
			n, err := parseDecDigits(rest)
			if err != nil {
				return Area{}, 0, fmt.Errorf("facon: word address %q: %w", text, err)
			}
			return a, n, nil
		}
	}
	return Area{}, 0, fmt.Errorf("facon: unknown word address %q", text)
}

func parseDecDigits(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("missing decimal digits")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("non-decimal digit %q", string(c))
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("bad decimal %q", s)
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// 应答
// ---------------------------------------------------------------------------

// Response 是一条已解析的应答帧。
type Response struct {
	Station Station
	// Cmd 是回显的命令码（两位）。
	Cmd string
	// ErrCode 是错误码字符：'0' 表示无错。非 '0' 时 Err 非 nil。
	ErrCode byte
	// Data 是无错时的正文（位状态串或字的 HEX），不含错误码与 LRC。
	Data string
	Raw  []byte
}

// OK 表示这条应答无错。
func (r Response) OK() bool { return r.ErrCode == '0' }

// Err 返回错误码对应的人话错误；无错返回 nil。
func (r Response) Err() error {
	if r.ErrCode == '0' {
		return nil
	}
	return &ErrorCode{Code: r.ErrCode}
}

// ErrorCode 是 FACON 应答错误码（§1.3）。
type ErrorCode struct {
	Code byte
}

func (e *ErrorCode) Error() string {
	return fmt.Sprintf("facon: error %cH: %s", e.Code, e.Text())
}

// Text 给出错误码说明。
func (e *ErrorCode) Text() string {
	if s, ok := errText[e.Code]; ok {
		return s
	}
	return "unknown error code"
}

var errText = map[byte]string{
	'0': "no error",
	'2': "illegal value",
	'4': "illegal format, or communication command cannot be executed",
	'5': "cannot run (ladder checksum error)",
	'6': "cannot run (PLC ID != ladder ID)",
	'7': "cannot run (syntax check error)",
	'9': "cannot run (function not supported)",
	'A': "illegal address",
}

// FrameLen 判断缓冲区开头这一帧是否已完整，返回帧长（含 ETX）。
//
// FACON 帧没有长度字段，唯一的边界是 ETX(0x03)：从缓冲区里第一个 ETX 起
// 截断即一帧。超过 MaxFrame 仍未见到 ETX，按噪声处理、返回未成帧。
func FrameLen(buf []byte) (int, bool) {
	for i, c := range buf {
		if c == ETX {
			return i + 1, true
		}
		if i+1 > MaxFrame {
			return 0, false
		}
	}
	return 0, false
}

// ParseResponse 校验并解析一条完整应答帧（含 LRC 与 ETX）。
func ParseResponse(raw []byte) (Response, error) {
	covered, err := validateFrame(raw)
	if err != nil {
		return Response{}, err
	}
	st, err := ParseStation(string(covered[1:3]))
	if err != nil {
		return Response{}, err
	}
	cmd := string(covered[3:5])
	// 本文（去站号、命令码与 LRC）首字符是错误码。
	data := string(covered[5:])
	if len(data) < 1 {
		return Response{}, fmt.Errorf("facon: response carries no error code")
	}
	return Response{Station: st, Cmd: cmd, ErrCode: data[0], Data: data[1:], Raw: raw}, nil
}

// Request 是一条已解析的请求帧（主站 → PLC）。
type Request struct {
	Station Station
	// Cmd 是命令码（两位）。
	Cmd string
	// Data 是命令正文（不含站号、命令码、LRC 与 ETX）。
	Data string
	Raw  []byte
}

// ParseRequest 校验并解析一条完整请求帧（含 LRC 与 ETX）。
//
// 与 ParseResponse 的区别：请求的正文**没有**错误码前缀，因此不能复用
// 应答解析；从站必须用本函数，否则会把正文首字符当成错误码吞掉。
func ParseRequest(raw []byte) (Request, error) {
	covered, err := validateFrame(raw)
	if err != nil {
		return Request{}, err
	}
	st, err := ParseStation(string(covered[1:3]))
	if err != nil {
		return Request{}, err
	}
	return Request{
		Station: st,
		Cmd:     string(covered[3:5]),
		Data:    string(covered[5:]),
		Raw:     raw,
	}, nil
}

// BuildResponse 构造一条成功应答：本文以错误码 '0' 起头，其后接数据。
func BuildResponse(st Station, cmd string, data string) ([]byte, error) {
	return request(st, cmd, "0"+data)
}

// BuildErrorResponse 构造一条错误应答：本文只有一个错误码字符，命令码
// 原样回显。
func BuildErrorResponse(st Station, cmd string, code byte) ([]byte, error) {
	return request(st, cmd, string(code))
}

// validateFrame 校验 STX/ETX/LRC 并返回被 LRC 覆盖的字节（STX..本文末）。
func validateFrame(raw []byte) ([]byte, error) {
	if len(raw) < MinFrame {
		return nil, fmt.Errorf("facon: frame too short (%d bytes)", len(raw))
	}
	if raw[0] != STX {
		return nil, fmt.Errorf("facon: bad STX %#x", raw[0])
	}
	if raw[len(raw)-1] != ETX {
		return nil, fmt.Errorf("facon: frame does not end with ETX")
	}
	covered := raw[:len(raw)-3]
	if len(covered) < MinFrame-3 {
		return nil, fmt.Errorf("facon: frame body too short (%d bytes)", len(covered))
	}
	want := LRC(covered)
	gotHi, gotLo := raw[len(raw)-3], raw[len(raw)-2]
	if hexDigits[want>>4] != gotHi || hexDigits[want&0x0f] != gotLo {
		return nil, &ChecksumError{Want: want, Frame: raw}
	}
	return covered, nil
}

// ChecksumError 表示 LRC 不匹配。
type ChecksumError struct {
	Want  byte
	Frame []byte
}

func (e *ChecksumError) Error() string {
	var got byte
	if len(e.Frame) >= 2 {
		got, _ = parseHexByte(string(e.Frame[len(e.Frame)-3 : len(e.Frame)-1]))
	}
	return fmt.Sprintf("facon: LRC mismatch: frame carries %02XH, computed %02XH", got, e.Want)
}

// ---------------------------------------------------------------------------
// 应答数据解码
// ---------------------------------------------------------------------------

// DecodeBits 把多点状态读应答正文（'0'/'1' 串）解成 []bool。
func DecodeBits(data string) ([]bool, error) {
	out := make([]bool, 0, len(data))
	for i, c := range data {
		switch c {
		case '1':
			out = append(out, true)
		case '0':
			out = append(out, false)
		default:
			return nil, fmt.Errorf("facon: bad bit datum %q at %d", string(c), i)
		}
	}
	return out, nil
}

// DecodeWords 把多字读应答正文（每字 4 个 HEX 字符）解成大端规范化字节。
//
// 与 BuildWriteWords 对称：高字节在前（手册 §46：R12=10A5H 收 "10A5"）。
func DecodeWords(data string) ([]byte, error) {
	if len(data)%4 != 0 {
		return nil, fmt.Errorf("facon: word data length %d is not a multiple of 4", len(data))
	}
	out := make([]byte, 0, len(data)/2)
	for i := 0; i < len(data); i += 4 {
		hi, err1 := parseHexByte(data[i : i+2])
		lo, err2 := parseHexByte(data[i+2 : i+4])
		if err1 != nil {
			return nil, fmt.Errorf("facon: bad word data %q at %d", data[i:i+4], i)
		}
		if err2 != nil {
			return nil, fmt.Errorf("facon: bad word data %q at %d", data[i:i+4], i)
		}
		out = append(out, hi, lo)
	}
	return out, nil
}

// Words 返回一段字正文声明的字数。
func Words(data string) int { return len(data) / 4 }

func parseHexByte(s string) (byte, error) {
	if len(s) != 2 {
		return 0, fmt.Errorf("want 2 hex digits, got %d", len(s))
	}
	v, err := strconv.ParseUint(s, 16, 8)
	if err != nil {
		return 0, err
	}
	return byte(v), nil
}
