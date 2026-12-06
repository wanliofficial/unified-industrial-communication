// 本文件定义帧定界符、命令码与错误码，以及请求/应答的公共类型。
package keyence

import "fmt"

// 帧定界符。
const (
	// CmdEnd 是命令结束符 CR（0x0D）。
	CmdEnd = '\r'
	// RespEnd 是应答结束符 CR LF。应答恒以这两个字节结尾。
	RespEnd = "\r\n"
	// Space 是字段分隔符（0x20）。
	Space = ' '
)

// MaxFrame 是单帧上限。手册没有给硬性上限；ASCII 命令即使连续读 128 个
// 32 位值也就百来字节，取 2048 足够宽容（含噪声与迟到字节）。
const MaxFrame = 2048

// 应答里的特殊正文。
const (
	// OKText 是写/控制命令的正常应答正文。
	OKText = "OK"
	// ConnectOK 是握手 CR 的应答。
	ConnectOK = "CC"
	// ConnectEnd 是断开握手 CQ 的应答。
	ConnectEnd = "CF"
)

// 命令码。收录驱动与内置从站实际用到的命令。
const (
	// --- 握手 ---
	CmdConnect    = "CR" // 通信开始 → CC
	CmdDisconnect = "CQ" // 通信结束 → CF

	// --- 读 ---
	CmdRead        = "RD"  // 读 1 点
	CmdReadSeries  = "RDS" // 连续读（也认 RDE）
	CmdReadErrLast = "RDE" // RDS 的等价别名，收帧时归一成 RDS

	// --- 写 ---
	CmdWrite       = "WR"  // 写 1 点
	CmdWriteSeries = "WRS" // 连续写

	// --- 强制置位/复位（继电器）---
	CmdForceSet    = "ST"  // 强制置位 1 点
	CmdForceReset  = "RS"  // 强制复位 1 点
	CmdForceSetS   = "STS" // 连续强制置位
	CmdForceResetS = "RSS" // 连续强制复位

	// --- 模式 ---
	CmdModePROG = "M0" // 切到 PROGRAM
	CmdModeRUN  = "M1" // 切到 RUN

	// --- 查询/维护 ---
	CmdQueryModel  = "?K"  // 查询机型 → 返回机型字符串
	CmdQueryMode   = "?M"  // 查询运行模式 → 返回模式
	CmdQueryErr    = "?E"  // 查询错误编号
	CmdClearErr    = "ER"  // 清除错误
	CmdSetTime     = "WRT" // 设置时间
	CmdReadComment = "RDC" // 读取注释
	CmdBank        = "BE"  // 切换存储体

	// --- 扩展单元缓冲存储器 ---
	CmdReadExt  = "URD" // 读扩展单元缓冲
	CmdWriteExt = "UWR" // 写扩展单元缓冲
)

// 命令码表（文档/校验用）。
var commandNames = map[string]string{
	CmdConnect: "通信开始", CmdDisconnect: "通信结束",
	CmdRead: "读", CmdReadSeries: "连续读",
	CmdWrite: "写", CmdWriteSeries: "连续写",
	CmdForceSet: "强制置位", CmdForceReset: "强制复位",
	CmdForceSetS: "连续强制置位", CmdForceResetS: "连续强制复位",
	CmdModePROG: "切到 PROGRAM", CmdModeRUN: "切到 RUN",
	CmdQueryModel: "查询机型", CmdQueryMode: "查询模式", CmdQueryErr: "查询错误编号",
	CmdClearErr: "清除错误", CmdSetTime: "设置时间", CmdReadComment: "读取注释",
	CmdBank: "切换存储体", CmdReadExt: "读扩展单元缓冲", CmdWriteExt: "写扩展单元缓冲",
}

// CommandName 返回命令码的中文名（错误信息用）。
func CommandName(cmd string) string {
	if n, ok := commandNames[cmd]; ok {
		return n
	}
	return cmd
}

// ErrCode 是异常应答的单字符错误码（E0..E6）。
type ErrCode string

const (
	ErrDeviceRange ErrCode = "E0" // 软元件编号异常
	ErrCommand     ErrCode = "E1" // 命令异常/格式错
	ErrNoProgram   ErrCode = "E2" // 程序未登录（M1 切 RUN 时）
	ErrWriteProt   ErrCode = "E4" // 禁止写入（写保护的 T/C 设定值）
	ErrBody        ErrCode = "E5" // 本体错误（CPU 错误未解除）
	ErrNoComment   ErrCode = "E6" // 无注释（RDC 未登录）
)

// errorCodeText 是错误码含义（E3 未定义）。
var errorCodeText = map[ErrCode]string{
	ErrDeviceRange: "软元件编号异常（超出范围，或用了未登录的 T/C/CTH/CTC）",
	ErrCommand:     "命令异常（不支持的命令或格式错误）",
	ErrNoProgram:   "程序未登录（未登录程序或 PROG 状态下发 M1）",
	ErrWriteProt:   "禁止写入（试图改写写保护的 T/C/CTC 设定值）",
	ErrBody:        "本体错误（未解除 CPU 错误就发 M1）",
	ErrNoComment:   "无注释（RDC 未登录注释，或高负载无法读取）",
}

// Error 把错误码渲染成可读错误。
func (e ErrCode) Error() string {
	if t, ok := errorCodeText[e]; ok {
		return fmt.Sprintf("keyence: PLC 错误 %s：%s", string(e), t)
	}
	return fmt.Sprintf("keyence: PLC 错误 %s（未定义）", string(e))
}

// Defined 报告该错误码是否在 E0..E6 之内（E3 未定义）。
func (e ErrCode) Defined() bool {
	_, ok := errorCodeText[e]
	return ok
}

// ---------------------------------------------------------------------------
// 请求 / 应答
// ---------------------------------------------------------------------------

// Request 是一条已解析的请求帧。
type Request struct {
	Cmd string
	// Area 是主访问区。
	Area Area
	// Format 是该次访问的数据格式（空表示不带尾码，按默认）。
	Format Format
	// Start 是起始编号（继电器是通道号，其余是编号）。
	Start int
	// Bit 是继电器位号（0..15），非继电器为 -1。
	Bit int
	// Count 是连续读/写的点数；单点命令为 0（表示 1）。
	Count int
	// Values 是写命令的数据，已按 Format 规范化成整数值。
	Values []int64
	// Raw 是原始帧字节。
	Raw []byte
}

// IsSeries 报告是否为连续（多值）命令。
func (r Request) IsSeries() bool {
	return r.Cmd == CmdReadSeries || r.Cmd == CmdWriteSeries ||
		r.Cmd == CmdForceSetS || r.Cmd == CmdForceResetS
}

// Response 是一条已解析的应答帧。
type Response struct {
	// OK 为 true 表示正常应答（数据或 OK/CC/CF/机型串）。
	// OK 为 false 表示异常应答（Err 非空）。
	OK bool
	// Cmd 是请求命令码（应答本身不回显，这里由收帧/驱动回填）。
	Cmd string
	// Data 是正常应答的数据段（不含结束符）。读命令是空格分隔的值，
	// 写/控制命令是 OK，握手是 CC/CF。
	Data string
	// Err 是异常应答的错误码（OK=false 时有效）。
	Err ErrCode
	// Raw 是原始帧字节。
	Raw []byte
}
