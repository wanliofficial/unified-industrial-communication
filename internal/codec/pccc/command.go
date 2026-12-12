package pccc

import (
	"errors"
	"fmt"
)

// PCCC 功能码（位于 PCCC 数据区首字节，即 DF1 的 APP DATA）。
const (
	FncTypedRead  byte = 0xA2 // Protected Typed Logical Read（三地址字段）
	FncTypedWrite byte = 0xAA // Protected Typed Logical Write（三地址字段）
)

var (
	// errFileTooLarge：SLC 文件号 0-9 用单字节；>=10 需 0x0F 扩展前缀，
	// 首批不编码，命中显式报错而非静默给错地址。
	errFileTooLarge = errors.New("pccc: file number >= 10 needs extended addressing (not yet supported)")
	errWriteLen     = errors.New("pccc: write data length must be 2*count bytes")
	errShortReply   = errors.New("pccc: reply shorter than status word")
)

// BuildTypedRead 构造 FNC 0xA2 读请求体（不含 FNC 与 DF1 命令字节）。
//
// 布局：[byteCount=5][file#][fileType][element#][subElem#][count]
// byteCount = 其后地址字段字节数（固定 5）。
func BuildTypedRead(addr LogicalAddr, count byte) ([]byte, error) {
	if addr.File >= 10 {
		return nil, errFileTooLarge
	}
	return []byte{
		5,
		byte(addr.File),
		addr.FileType,
		byte(addr.Element),
		byte(addr.SubElement),
		count,
	}, nil
}

// BuildTypedWrite 构造 FNC 0xAA 写请求体（不含 FNC 与 DF1 命令字节）。
//
// 布局：[byteCount][file#][fileType][element#][subElem#][count][data...]
// byteCount = 5 + len(data)（地址字段 5 字节 + 数据）。data 为整字小端序列。
func BuildTypedWrite(addr LogicalAddr, count byte, data []byte) ([]byte, error) {
	if addr.File >= 10 {
		return nil, errFileTooLarge
	}
	if len(data) != int(count)*2 {
		return nil, errWriteLen
	}
	if len(data) > 250-6 { // 单帧上限约 250 字节
		return nil, fmt.Errorf("pccc: write data %d bytes exceeds single-frame limit", len(data))
	}
	body := []byte{
		byte(5 + len(data)),
		byte(addr.File),
		addr.FileType,
		byte(addr.Element),
		byte(addr.SubElement),
		count,
	}
	return append(body, data...), nil
}

// ParseTypedResponse 拆分 FNC 0xA2/0xAA 应答。
//
// 约定：应答数据区前 2 字节为状态字 [STS, EXT_STS]；0x0000 表示成功，
// 非零视为整帧失败（PCCC 无「部分成功」）。状态字之后的字节为数据。
//
// ⚠️ 该「2 字节状态字前置」是本项目的简化约定，尚未用真实 PLC 应答帧
// 逐字节核对（DF1 也可能把 STS 放在链路层帧头而非 APP DATA）。首次现场
// 接入时请抓一条真实应答，若布局不符在此调整。
func ParseTypedResponse(resp []byte) (data []byte, status uint16, err error) {
	if len(resp) < 2 {
		return nil, 0, errShortReply
	}
	status = uint16(resp[0])<<8 | uint16(resp[1])
	if status != 0x0000 {
		return nil, status, fmt.Errorf("pccc: device returned status 0x%04x", status)
	}
	return resp[2:], status, nil
}
