// C-mode（Host Link 命令集）编解码。与同包的 FINS 信封共用 `@…*CR` 与 FCS，
// 但命令集与参数完全不同：C-mode 用两个大写字母（RR/RD/WD…）+ 4 位十进制
// 地址，FINS 用 `FA` 头 + 十六进制正文。
//
// 依据：OMRON W342-E1-14《SYSMAC CS/CJ/CP Series Communications Commands》
// 第 2-2 节（帧格式/FCS）与第 4-3 节（各命令的 Command/Response Format）。
//
// 关键差异（勿混用）：
//   - 地址与数量是 4 位**十进制**（手册写作 BCD，取值只含 0..9），不是十六进制；
//   - 写命令没有“数量”字段，字数由数据长度推出；
//   - 读应答的结束码在 head code 之后，2 位十六进制；
//   - 单帧上限 131 字符，读一次最多 30 字（应答 = 7 + 4N + 4）。
package hostlink

import (
	"fmt"
	"strconv"
	"strings"
)

// C-mode 单帧最多读取的字数（131 字符上限）。
const CMaxWords = 30

// CRequest 是一次 C-mode 请求。
type CRequest struct {
	Unit  byte
	Code  string // RR/RL/RH/RD/RJ/RC/RG/WR/WL/WH/WD/WJ/WC
	Begin int
	Count int
	Data  []byte // 写命令的数据（每字 2 字节，小端）
}

// CResponse 是一次 C-mode 应答。
type CResponse struct {
	Unit byte
	Code string
	End  byte
	Data []byte // 读数据（每字 2 字节，小端）
	Raw  string
}

var cReadCodes = map[string]bool{
	"RR": true, "RL": true, "RH": true, "RD": true, "RJ": true,
	"RC": true, "RG": true,
}

var cWriteCodes = map[string]bool{
	"WR": true, "WL": true, "WH": true, "WD": true, "WJ": true, "WC": true,
}

// BuildCRead 组一条读命令。
func BuildCRead(unit byte, code string, begin, count int) ([]byte, error) {
	code = strings.ToUpper(code)
	if !cReadCodes[code] {
		return nil, fmt.Errorf("hostlink cmode: %q is not a read command", code)
	}
	if unit > MaxUnit {
		return nil, fmt.Errorf("hostlink cmode: unit %d out of 0..31", unit)
	}
	if begin < 0 || begin > 9999 {
		return nil, fmt.Errorf("hostlink cmode: begin %d out of 0000..9999", begin)
	}
	if count < 1 || count > CMaxWords {
		return nil, fmt.Errorf("hostlink cmode: count %d out of 1..%d", count, CMaxWords)
	}
	body := fmt.Sprintf("@%02d%s%04d%04d", unit, code, begin, count)
	return appendCFrame(body)
}

// BuildCWrite 组一条写命令。Data 必须按字对齐（2 字节/字）。
func BuildCWrite(unit byte, code string, begin int, data []byte) ([]byte, error) {
	code = strings.ToUpper(code)
	if !cWriteCodes[code] {
		return nil, fmt.Errorf("hostlink cmode: %q is not a write command", code)
	}
	if unit > MaxUnit {
		return nil, fmt.Errorf("hostlink cmode: unit %d out of 0..31", unit)
	}
	if begin < 0 || begin > 9999 {
		return nil, fmt.Errorf("hostlink cmode: begin %d out of 0000..9999", begin)
	}
	if len(data) == 0 || len(data)%2 != 0 {
		return nil, fmt.Errorf("hostlink cmode: write data must be a non-empty whole number of words")
	}
	body := fmt.Sprintf("@%02d%s%04d", unit, code, begin)
	body += formatCWords(data)
	return appendCFrame(body)
}

func appendCFrame(body string) ([]byte, error) {
	if len(body)+5 > 131 {
		return nil, fmt.Errorf("hostlink cmode: frame %d chars exceeds 131", len(body)+5)
	}
	f := FCS([]byte(body))
	out := body + fmt.Sprintf("%02X", f) + "*\r"
	return []byte(out), nil
}

// ParseCRequest 解析一条 C-mode 请求（内置从站用）。
func ParseCRequest(raw []byte) (CRequest, error) {
	body, err := splitCFrame(raw)
	if err != nil {
		return CRequest{}, err
	}
	if len(body) < 5 {
		return CRequest{}, fmt.Errorf("hostlink cmode: request too short")
	}
	unit, err := strconv.Atoi(body[1:3])
	if err != nil || unit < 0 || unit > MaxUnit {
		return CRequest{}, fmt.Errorf("hostlink cmode: bad unit %q", body[1:3])
	}
	code := strings.ToUpper(body[3:5])
	req := CRequest{Unit: byte(unit), Code: code}
	switch {
	case cReadCodes[code]:
		if len(body) != 13 {
			return CRequest{}, fmt.Errorf("hostlink cmode: read request text %q must be 8 digits", body[5:])
		}
		begin, err1 := strconv.Atoi(body[5:9])
		count, err2 := strconv.Atoi(body[9:13])
		if err1 != nil || err2 != nil {
			return CRequest{}, fmt.Errorf("hostlink cmode: bad read parameters %q", body[5:])
		}
		req.Begin, req.Count = begin, count
		return req, nil
	case cWriteCodes[code]:
		if len(body) < 9 || (len(body)-9)%4 != 0 {
			return CRequest{}, fmt.Errorf("hostlink cmode: write request text %q is not word-aligned", body[5:])
		}
		begin, err := strconv.Atoi(body[5:9])
		if err != nil {
			return CRequest{}, fmt.Errorf("hostlink cmode: bad write begin %q", body[5:9])
		}
		req.Begin = begin
		for i := 9; i+3 < len(body); i += 4 {
			v, err := strconv.ParseUint(body[i:i+4], 16, 16)
			if err != nil {
				return CRequest{}, fmt.Errorf("hostlink cmode: bad write data %q", body[i:i+4])
			}
			req.Data = append(req.Data, byte(v), byte(v>>8))
		}
		return req, nil
	}
	return CRequest{}, fmt.Errorf("hostlink cmode: unsupported command %q", code)
}

// ParseCResponse 解析一条 C-mode 应答（主站用）。
func ParseCResponse(raw []byte) (CResponse, error) {
	body, err := splitCFrame(raw)
	if err != nil {
		return CResponse{}, err
	}
	if len(body) < 7 {
		return CResponse{}, fmt.Errorf("hostlink cmode: response too short")
	}
	unit, err := strconv.Atoi(body[1:3])
	if err != nil || unit < 0 || unit > MaxUnit {
		return CResponse{}, fmt.Errorf("hostlink cmode: bad unit %q", body[1:3])
	}
	end, err := strconv.ParseUint(body[5:7], 16, 8)
	if err != nil {
		return CResponse{}, fmt.Errorf("hostlink cmode: bad end code %q", body[5:7])
	}
	dataHex := body[7:]
	if len(dataHex)%4 != 0 {
		return CResponse{}, fmt.Errorf("hostlink cmode: read data %q is not word-aligned", dataHex)
	}
	resp := CResponse{Unit: byte(unit), Code: strings.ToUpper(body[3:5]), End: byte(end), Raw: string(raw)}
	for i := 0; i+3 < len(dataHex); i += 4 {
		v, err := strconv.ParseUint(dataHex[i:i+4], 16, 16)
		if err != nil {
			return CResponse{}, fmt.Errorf("hostlink cmode: bad read data %q", dataHex[i:i+4])
		}
		resp.Data = append(resp.Data, byte(v), byte(v>>8))
	}
	return resp, nil
}

// BuildCResponse 组一条应答（内置从站用）。
func BuildCResponse(unit byte, code string, end byte, data []byte) ([]byte, error) {
	body := fmt.Sprintf("@%02d%s%02X", unit, strings.ToUpper(code), end)
	body += formatCWords(data)
	return appendCFrame(body)
}

// formatCWords 把「小端字节」格式化成线上 4 位十六进制字。
//
// 线上一个字的 4 个字符是**数值**的十六进制（高位在前），而驱动内部按小端
// 字节保存。逐字节格式化会把 0x0309 写成 "0903"，PLC 存进去就是 2307——
// 一个合法但错误的值。这里必须按字重排。
func formatCWords(data []byte) string {
	var sb strings.Builder
	for i := 0; i+1 < len(data); i += 2 {
		v := uint16(data[i]) | uint16(data[i+1])<<8
		sb.WriteString(fmt.Sprintf("%04X", v))
	}
	return sb.String()
}

// splitCFrame 校验 `@…*CR` 与 FCS，返回 FCS 之前的正文。
func splitCFrame(raw []byte) (string, error) {
	n := len(raw)
	if n < 6 || raw[0] != Start {
		return "", fmt.Errorf("hostlink cmode: frame does not start with @")
	}
	if raw[n-1] != CR || raw[n-2] != Terminator {
		return "", fmt.Errorf("hostlink cmode: frame is missing *CR")
	}
	body := string(raw[:n-4])
	want, err := strconv.ParseUint(string(raw[n-4:n-2]), 16, 8)
	if err != nil {
		return "", fmt.Errorf("hostlink cmode: bad FCS %q", raw[n-4:n-2])
	}
	if got := FCS([]byte(body)); got != byte(want) {
		return "", fmt.Errorf("hostlink cmode: FCS mismatch (computed %02X, frame carries %02X)", got, want)
	}
	return body, nil
}

// CEndText 返回 C-mode 结束码说明（W342 4-2）。
func CEndText(code byte) string {
	switch code {
	case 0x00:
		return "normal completion"
	case 0x01:
		return "not executable in RUN mode"
	case 0x02:
		return "not executable in MONITOR mode"
	case 0x03:
		return "UM write-protected"
	case 0x04:
		return "address over"
	case 0x0B:
		return "not executable in PROGRAM mode"
	case 0x13:
		return "FCS error"
	case 0x14:
		return "format error"
	case 0x15:
		return "entry number data error"
	case 0x16:
		return "command not supported"
	case 0x18:
		return "frame length error"
	case 0x19:
		return "not executable"
	case 0x20:
		return "could not create I/O table"
	case 0x21:
		return "not executable due to CPU error"
	case 0x23:
		return "user memory protected"
	}
	return "unknown end code"
}
