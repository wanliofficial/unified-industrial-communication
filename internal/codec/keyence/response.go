// 本文件把应答字节流解析成 Response，并构造从站应答。
//
// 与 Mewtocol 不同，KV 应答**不回显命令**：读应答只有数据、写应答只有 OK、
// 异常应答只有两位错误码。因此「这条应答属于哪条请求」完全靠一问一答的
// 顺序，ParseResponse 不校验命令回显——收帧层保证「一帧对一帧」。
package keyence

import (
	"fmt"
	"strings"
)

// ParseResponse 校验并解析一条完整应答帧（以 CR LF 结束）。
func ParseResponse(raw []byte) (Response, error) {
	body := strings.TrimRight(string(raw), "\r\n")
	resp := Response{Raw: raw}
	if body == "" {
		return resp, fmt.Errorf("keyence: empty response")
	}
	// 异常应答：恰好两位、以 E 开头、后跟 0..6。定长判定——读应答的值恒是
	// 定宽的（.U 5 位、.S 6 位……），两位只可能是错误码。
	if len(body) == 2 && body[0] == 'E' && body[1] >= '0' && body[1] <= '6' {
		resp.OK = false
		resp.Err = ErrCode(body)
		return resp, nil
	}
	resp.OK = true
	resp.Data = body
	return resp, nil
}

// ---------------------------------------------------------------------------
// 构造应答（内置从站用）
// ---------------------------------------------------------------------------

// BuildData 构造读数据应答：`<data>` + CR LF。
func BuildData(data string) []byte {
	return []byte(data + RespEnd)
}

// BuildOK 构造写/控制命令的正常应答：`OK` + CR LF。
func BuildOK() []byte { return []byte(OKText + RespEnd) }

// BuildConnectOK 构造握手应答：`CC` + CR LF。
func BuildConnectOK() []byte { return []byte(ConnectOK + RespEnd) }

// BuildConnectEnd 构造断开应答：`CF` + CR LF。
func BuildConnectEnd() []byte { return []byte(ConnectEnd + RespEnd) }

// BuildError 构造异常应答：`<E码>` + CR LF。
func BuildError(code ErrCode) []byte {
	if !code.Defined() {
		code = ErrCommand
	}
	return []byte(string(code) + RespEnd)
}

// EncodeValues 把一组整数值按格式格式化并以空格连接（读数据应答的 data 段）。
//
// 位格式每个值一位（0/1）；其余按格式定宽。定时器/计数器（T/C 三值）由
// 调用方用 EncodeTimerCounter 单独构造。
func EncodeValues(f Format, vals []int64) (string, error) {
	parts := make([]string, len(vals))
	for i, v := range vals {
		s, err := FormatValue(f, v)
		if err != nil {
			return "", fmt.Errorf("value %d: %w", v, err)
		}
		parts[i] = s
	}
	return strings.Join(parts, " "), nil
}

// DecodeValues 把读数据应答拆成一组整数值。
//
// 位格式按单个字符 0/1；其余按空格分词后逐个按格式解析。返回的值个数即
// 点数（32 位格式下一个值占 2 字，但个数仍按「值」算）。
func DecodeValues(f Format, data string) ([]int64, error) {
	toks := splitValues(data)
	out := make([]int64, 0, len(toks))
	for i, t := range toks {
		v, err := ParseValue(f, t)
		if err != nil {
			return nil, fmt.Errorf("value %d: %w", i, err)
		}
		out = append(out, v)
	}
	return out, nil
}

// EncodeTimerCounter 构造定时器/计数器 T/C 的三值应答数据段：
// `接点,当前值,设定值`（逗号分隔）。接点是 0/1，当前值与设定值按 .D 的
// 10 位无符号定宽。
//
// 这是一处**只能标 codec 自洽**的实现：手册以图示给出「T/C 读一个点返回
// 接点、当前值、设定值三个值、逗号分隔」，但本仓库没有可逐字节核实的真机
// 帧；驱动侧也不走这条路（驱动按 TC/TS 或 .D 单独读当前值/设定值），此处
// 仅供内置从站与单元测试演示该语义。
func EncodeTimerCounter(contact bool, current, setpoint int64) (string, error) {
	c := "0"
	if contact {
		c = "1"
	}
	cur, err := FormatValue(FormatD, current)
	if err != nil {
		return "", fmt.Errorf("current: %w", err)
	}
	sp, err := FormatValue(FormatD, setpoint)
	if err != nil {
		return "", fmt.Errorf("setpoint: %w", err)
	}
	return c + "," + cur + "," + sp, nil
}

// DecodeTimerCounter 解析 T/C 的三值应答段（与 EncodeTimerCounter 对称）。
func DecodeTimerCounter(data string) (contact bool, current, setpoint int64, err error) {
	parts := strings.Split(strings.TrimSpace(data), ",")
	if len(parts) != 3 {
		return false, 0, 0, fmt.Errorf("keyence: T/C reply %q must be <contact>,<current>,<setpoint>", data)
	}
	switch parts[0] {
	case "0":
		contact = false
	case "1":
		contact = true
	default:
		return false, 0, 0, fmt.Errorf("keyence: T/C contact %q must be 0 or 1", parts[0])
	}
	current, err = ParseValue(FormatD, parts[1])
	if err != nil {
		return false, 0, 0, fmt.Errorf("current: %w", err)
	}
	setpoint, err = ParseValue(FormatD, parts[2])
	if err != nil {
		return false, 0, 0, fmt.Errorf("setpoint: %w", err)
	}
	return contact, current, setpoint, nil
}
