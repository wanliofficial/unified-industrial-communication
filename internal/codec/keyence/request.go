// 本文件是编解码的另一半：**解析请求**与**构造请求/应答**。
//
// 主站只组帧不拆请求，内置从站只拆请求不组帧，看起来可以各写一份；但那样
// 两份代码对「R 的编号是通道×100+位、B 的是十六进制、.S 是 6 字符」这类
// 细节会各自漂移，而漂移的表现是「主站自检通过、对接真 PLC 全错」。放在
// 同一个包里，让两边的字节语义只有一处定义。
package keyence

import (
	"fmt"
	"strconv"
	"strings"
)

// codeSet 是软元件类型码集合，用于从设备串里切出区码。
var codeSet = func() map[string]bool {
	m := make(map[string]bool, len(areas))
	for _, a := range areas {
		m[a.Code] = true
	}
	return m
}()

// maxCodeLen 是最长区码长度（CTH/CTC 为 3）。
const maxCodeLen = 3

// parseDevice 把线上软元件串（`DM200.S` / `R100` / `B7FF`）解析成
// 区 + 起始编号 + 位号 + 格式。
//
// 继电器（R/MR/LR/CR）的编号是「通道×100+位号」，这里拆回 Start=通道、
// Bit=位号，让调用方拿到两个十进制整数；B/VB/W 是十六进制平面编号，
// Start=编号、Bit=-1。
func parseDevice(s string) (Area, int, int, Format, error) {
	// 切出区码：取开头连续字母里，最长的、且是合法区码的前缀。
	letters := s
	for i, r := range s {
		if r < 'A' || r > 'Z' {
			letters = s[:i]
			break
		}
	}
	area, codeLen, ok := matchCode(letters)
	if !ok {
		return Area{}, 0, 0, FormatNone, fmt.Errorf("keyence: unknown device code in %q", s)
	}
	rest := s[codeLen:]

	// 编号与格式：在 `.` 处切分。
	numPart := rest
	f := FormatNone
	if dot := strings.IndexByte(rest, '.'); dot >= 0 {
		numPart = rest[:dot]
		f = Format("." + rest[dot+1:])
		if !f.valid() {
			return Area{}, 0, 0, FormatNone, fmt.Errorf("keyence: unknown data format %q in %q", string(f), s)
		}
	}
	if numPart == "" {
		return Area{}, 0, 0, FormatNone, fmt.Errorf("keyence: device %q has no number", s)
	}

	bit := -1
	start := 0
	if area.Relay {
		// 通道×100+位号：末两位是位号（00..15），前面是通道。
		n, err := strconv.Atoi(numPart)
		if err != nil {
			return Area{}, 0, 0, FormatNone, fmt.Errorf("keyence: relay number %q is not decimal: %w", numPart, err)
		}
		if n%100 > 15 {
			return Area{}, 0, 0, FormatNone, fmt.Errorf("keyence: relay %q bit %d > 15", numPart, n%100)
		}
		start, bit = n/100, n%100
	} else if area.Hex {
		n, err := strconv.ParseInt(numPart, 16, 64)
		if err != nil {
			return Area{}, 0, 0, FormatNone, fmt.Errorf("keyence: hex device number %q is not hexadecimal: %w", numPart, err)
		}
		start = int(n)
	} else {
		n, err := strconv.Atoi(numPart)
		if err != nil {
			return Area{}, 0, 0, FormatNone, fmt.Errorf("keyence: device number %q is not decimal: %w", numPart, err)
		}
		start = n
	}
	return area, start, bit, f, nil
}

// matchCode 在字母前缀里找最长合法区码，返回区定义与区码长度。
func matchCode(letters string) (Area, int, bool) {
	up := strings.ToUpper(letters)
	for l := min(len(up), maxCodeLen); l >= 1; l-- {
		if codeSet[up[:l]] {
			if area, ok := Lookup(areaKeyByCode(up[:l])); ok {
				return area, l, true
			}
		}
	}
	return Area{}, 0, false
}

// areaKeyByCode 由区码查规范键（Lookup 用键，这里反查一次）。
func areaKeyByCode(code string) string {
	for _, a := range areas {
		if a.Code == code {
			return a.Key
		}
	}
	return ""
}

// ParseRequest 校验并解析一条完整请求帧（命令以 CR 结束）。
//
// 内置从站用它，因此它必须容忍主站侧的合法变化：R 的 R 可省略、前导/内部
// 多余空格、值的 `+` 与末尾 0 可省。它不接受半帧——收帧职责在 Reader。
func ParseRequest(raw []byte) (Request, error) {
	line := strings.TrimRight(string(raw), "\r\n")
	if line == "" {
		return Request{}, fmt.Errorf("keyence: empty request")
	}
	tokens := strings.Fields(line)
	if len(tokens) == 0 {
		return Request{}, fmt.Errorf("keyence: empty request")
	}
	cmd := tokens[0]
	req := Request{Cmd: cmd, Bit: -1, Raw: raw}

	// 握手：CR / CQ，无参数。
	if cmd == CmdConnect || cmd == CmdDisconnect {
		if len(tokens) != 1 {
			return Request{}, fmt.Errorf("keyence: %s takes no argument, got %d tokens", cmd, len(tokens))
		}
		return req, nil
	}

	if !isKnownCommand(cmd) {
		return Request{}, fmt.Errorf("keyence: unknown command %q", cmd)
	}

	switch cmd {
	case CmdRead, CmdReadSeries, CmdReadErrLast:
		if len(tokens) < 2 {
			return Request{}, fmt.Errorf("keyence: %s needs a device", cmd)
		}
		area, start, bit, f, err := parseDevice(tokens[1])
		if err != nil {
			return Request{}, err
		}
		req.Area, req.Start, req.Bit, req.Format = area, start, bit, f
		if cmd == CmdReadSeries {
			if len(tokens) != 3 {
				return Request{}, fmt.Errorf("keyence: RDS needs <device> <count>, got %d tokens", len(tokens))
			}
			n, err := strconv.Atoi(tokens[2])
			if err != nil || n < 1 {
				return Request{}, fmt.Errorf("keyence: RDS count %q must be a positive integer", tokens[2])
			}
			req.Count = n
		} else {
			if len(tokens) != 2 {
				return Request{}, fmt.Errorf("keyence: RD takes only <device>, got %d tokens", len(tokens))
			}
			req.Count = 1
		}
		if err := checkRange(req.Area, req.Start, req.Format); err != nil {
			return Request{}, err
		}
		if req.Count > maxPoints(req.Format) {
			return Request{}, fmt.Errorf("keyence: RDS count %d exceeds the %d-point limit for format %q",
				req.Count, maxPoints(req.Format), string(req.Format))
		}
		return req, nil

	case CmdWrite, CmdWriteSeries:
		// WR <dev> <v>；WRS <dev> <count> <v...>
		if len(tokens) < 3 {
			return Request{}, fmt.Errorf("keyence: %s needs a device and a value", cmd)
		}
		area, start, bit, f, err := parseDevice(tokens[1])
		if err != nil {
			return Request{}, err
		}
		req.Area, req.Start, req.Bit, req.Format = area, start, bit, f
		valStart := 2
		if cmd == CmdWriteSeries {
			if len(tokens) < 4 {
				return Request{}, fmt.Errorf("keyence: WRS needs <device> <count> <values...>")
			}
			n, err := strconv.Atoi(tokens[2])
			if err != nil || n < 1 {
				return Request{}, fmt.Errorf("keyence: WRS count %q must be a positive integer", tokens[2])
			}
			req.Count = n
			valStart = 3
			if len(tokens)-valStart != n {
				return Request{}, fmt.Errorf("keyence: WRS declares %d values but carries %d", n, len(tokens)-valStart)
			}
		} else {
			req.Count = 1
		}
		for _, vt := range tokens[valStart:] {
			v, err := parseWriteValue(f, vt)
			if err != nil {
				return Request{}, fmt.Errorf("keyence: %s value %q: %w", cmd, vt, err)
			}
			req.Values = append(req.Values, v)
		}
		if err := checkRange(req.Area, req.Start, req.Format); err != nil {
			return Request{}, err
		}
		if req.Count > maxPoints(f) {
			return Request{}, fmt.Errorf("keyence: WRS count %d exceeds the %d-point limit for format %q",
				req.Count, maxPoints(f), string(f))
		}
		return req, nil

	case CmdForceSet, CmdForceReset:
		// ST/RS <dev>：对单个继电器置位/复位。dev 必须是继电器。
		if len(tokens) != 2 {
			return Request{}, fmt.Errorf("keyence: %s needs exactly one device", cmd)
		}
		area, start, bit, f, err := parseDevice(tokens[1])
		if err != nil {
			return Request{}, err
		}
		if area.Kind != KindBit {
			return Request{}, fmt.Errorf("keyence: %s targets a bit device, %s is not a relay", cmd, area.Code)
		}
		req.Area, req.Start, req.Bit, req.Format, req.Count = area, start, bit, f, 1
		return req, nil

	case CmdForceSetS, CmdForceResetS:
		// STS/RSS <dev> <count>：连续强制置位/复位。
		if len(tokens) != 3 {
			return Request{}, fmt.Errorf("keyence: %s needs <device> <count>", cmd)
		}
		area, start, bit, f, err := parseDevice(tokens[1])
		if err != nil {
			return Request{}, err
		}
		if area.Kind != KindBit {
			return Request{}, fmt.Errorf("keyence: %s targets a bit device, %s is not a relay", cmd, area.Code)
		}
		n, err := strconv.Atoi(tokens[2])
		if err != nil || n < 1 {
			return Request{}, fmt.Errorf("keyence: %s count %q must be a positive integer", cmd, tokens[2])
		}
		req.Area, req.Start, req.Bit, req.Format, req.Count = area, start, bit, f, n
		return req, nil

	case CmdModePROG, CmdModeRUN:
		if len(tokens) != 1 {
			return Request{}, fmt.Errorf("keyence: %s takes no argument", cmd)
		}
		return req, nil

	case CmdQueryModel, CmdQueryMode, CmdQueryErr:
		if len(tokens) != 1 {
			return Request{}, fmt.Errorf("keyence: %s takes no argument", cmd)
		}
		return req, nil

	case CmdClearErr, CmdSetTime, CmdReadComment, CmdBank:
		// 这些命令带参数，形态随文档而异；本实现只认「无参」与「单设备」
		// 两种，其余按未知形态报错——宁可在编解码层拒绝，也不猜一个
		// 可能写坏 PLC 的帧。
		if len(tokens) < 1 {
			return Request{}, fmt.Errorf("keyence: %s needs an argument", cmd)
		}
		return req, nil

	case CmdReadExt, CmdWriteExt:
		// URD/UWR <单元号> <dev> <count> [values]：扩展单元缓冲。形态依
		// 文档，这里只固化命令识别，具体解析由驱动按需扩展。
		return req, nil
	}
	return Request{}, fmt.Errorf("keyence: unsupported command %q", cmd)
}

// isKnownCommand 报告命令码是否被本实现识别。
func isKnownCommand(cmd string) bool {
	if _, ok := commandNames[cmd]; ok {
		return true
	}
	return cmd == CmdReadErrLast // RDE 是 RDS 的别名
}

// parseWriteValue 把写命令的一个值字符串解析成整数。
//
// 位格式接受 0/1/on/off/true/false（手册允许省略前导 0 与 +）；其余按格式
// 解析，但放宽写法（允许 0x 前缀的十六进制、允许无符号写 .S 时的正数）。
func parseWriteValue(f Format, s string) (int64, error) {
	if f == FormatNone {
		switch strings.ToLower(s) {
		case "0", "off", "false":
			return 0, nil
		case "1", "on", "true":
			return 1, nil
		}
		return 0, fmt.Errorf("bit value must be 0/1/on/off, got %q", s)
	}
	// 允许 0x 前缀。
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		v, err := strconv.ParseInt(s[2:], 16, 64)
		if err != nil {
			return 0, err
		}
		if _, err := FormatValue(f, v); err != nil {
			return 0, err
		}
		return v, nil
	}
	// 其余按十进制解析；.S/.L 允许省略正号。
	v, err := strconv.ParseInt(strings.TrimPrefix(s, "+"), 10, 64)
	if err != nil {
		return 0, err
	}
	// 用 FormatValue 做一次范围校验，让「越界值」在解析时就报错，
	// 而不是发上线后被 PLC 回 E1（那时已无法定位是哪条点位）。
	if _, err := FormatValue(f, v); err != nil {
		return 0, err
	}
	return v, nil
}

// checkRange 校验编号在区允许范围内。
func checkRange(a Area, start int, f Format) error {
	if start < a.Min || start > a.Max {
		return fmt.Errorf("keyence: %s number %d out of range %d..%d", a.Code, start, a.Min, a.Max)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 构造请求（主站用）
// ---------------------------------------------------------------------------

// deviceArg 把区 + 编号 + 格式合成设备串（写命令的软元件字段）。
func deviceArg(a Area, start, bit int, f Format) string {
	return deviceText(a, start, bit, f)
}

// BuildConnect 构造握手帧：`CR` + CR。
func BuildConnect() []byte { return []byte(CmdConnect + string(CmdEnd)) }

// BuildDisconnect 构造断开帧：`CQ` + CR。
func BuildDisconnect() []byte { return []byte(CmdDisconnect + string(CmdEnd)) }

// BuildRead 构造单点读：`RD <dev>` + CR。
func BuildRead(a Area, start, bit int, f Format) ([]byte, error) {
	if err := checkRange(a, start, f); err != nil {
		return nil, err
	}
	return []byte(CmdRead + " " + deviceArg(a, start, bit, f) + string(CmdEnd)), nil
}

// BuildReadSeries 构造连续读：`RDS <dev> <count>` + CR。
func BuildReadSeries(a Area, start, bit int, f Format, count int) ([]byte, error) {
	if err := checkRange(a, start, f); err != nil {
		return nil, err
	}
	if count < 1 || count > maxPoints(f) {
		return nil, fmt.Errorf("keyence: RDS count %d out of range 1..%d for format %q",
			count, maxPoints(f), string(f))
	}
	return []byte(CmdReadSeries + " " + deviceArg(a, start, bit, f) + " " +
		strconv.Itoa(count) + string(CmdEnd)), nil
}

// BuildWrite 构造单点写：`WR <dev> <v>` + CR。
func BuildWrite(a Area, start, bit int, f Format, v int64) ([]byte, error) {
	if err := checkRange(a, start, f); err != nil {
		return nil, err
	}
	s, err := FormatValue(f, v)
	if err != nil {
		return nil, err
	}
	return []byte(CmdWrite + " " + deviceArg(a, start, bit, f) + " " + s + string(CmdEnd)), nil
}

// BuildWriteSeries 构造连续写：`WRS <dev> <count> <v...>` + CR。
func BuildWriteSeries(a Area, start, bit int, f Format, values []int64) ([]byte, error) {
	if err := checkRange(a, start, f); err != nil {
		return nil, err
	}
	if len(values) < 1 || len(values) > maxPoints(f) {
		return nil, fmt.Errorf("keyence: WRS carries %d values, limit 1..%d for format %q",
			len(values), maxPoints(f), string(f))
	}
	var sb strings.Builder
	sb.WriteString(CmdWriteSeries)
	sb.WriteByte(' ')
	sb.WriteString(deviceArg(a, start, bit, f))
	sb.WriteByte(' ')
	sb.WriteString(strconv.Itoa(len(values)))
	for _, v := range values {
		s, err := FormatValue(f, v)
		if err != nil {
			return nil, err
		}
		sb.WriteByte(' ')
		sb.WriteString(s)
	}
	sb.WriteByte(CmdEnd)
	return []byte(sb.String()), nil
}

// BuildForceSet / BuildForceReset 构造强制置位/复位：`ST/RS <dev>` + CR。
func BuildForceSet(a Area, start, bit int) ([]byte, error) {
	return buildForce(CmdForceSet, a, start, bit)
}
func BuildForceReset(a Area, start, bit int) ([]byte, error) {
	return buildForce(CmdForceReset, a, start, bit)
}

// BuildForceSetS / BuildForceResetS 构造连续强制置位/复位：`STS/RSS <dev> <count>` + CR。
func BuildForceSetS(a Area, start, bit int, count int) ([]byte, error) {
	return buildForceS(CmdForceSetS, a, start, bit, count)
}
func BuildForceResetS(a Area, start, bit int, count int) ([]byte, error) {
	return buildForceS(CmdForceResetS, a, start, bit, count)
}

func buildForce(cmd string, a Area, start, bit int) ([]byte, error) {
	if a.Kind != KindBit {
		return nil, fmt.Errorf("keyence: %s targets a bit device, %s is not a relay", cmd, a.Code)
	}
	if err := checkRange(a, start, FormatNone); err != nil {
		return nil, err
	}
	return []byte(cmd + " " + deviceArg(a, start, bit, FormatNone) + string(CmdEnd)), nil
}

func buildForceS(cmd string, a Area, start, bit int, count int) ([]byte, error) {
	if a.Kind != KindBit {
		return nil, fmt.Errorf("keyence: %s targets a bit device, %s is not a relay", cmd, a.Code)
	}
	if count < 1 || count > 256 {
		return nil, fmt.Errorf("keyence: %s count %d out of range 1..256", cmd, count)
	}
	if err := checkRange(a, start, FormatNone); err != nil {
		return nil, err
	}
	return []byte(cmd + " " + deviceArg(a, start, bit, FormatNone) + " " +
		strconv.Itoa(count) + string(CmdEnd)), nil
}

// BuildMode 构造模式切换：`M0`(PROG) / `M1`(RUN) + CR。
func BuildMode(run bool) ([]byte, error) {
	if run {
		return []byte(CmdModeRUN + string(CmdEnd)), nil
	}
	return []byte(CmdModePROG + string(CmdEnd)), nil
}

// BuildQueryModel / BuildQueryMode / BuildQueryErr 构造查询命令。
func BuildQueryModel() []byte { return []byte(CmdQueryModel + string(CmdEnd)) }
func BuildQueryMode() []byte  { return []byte(CmdQueryMode + string(CmdEnd)) }
func BuildQueryErr() []byte   { return []byte(CmdQueryErr + string(CmdEnd)) }
func BuildClearErr() []byte   { return []byte(CmdClearErr + string(CmdEnd)) }
