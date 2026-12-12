package pccc

import (
	"fmt"
	"strings"

	"uic/internal/codec/value"
	"uic/internal/model"
)

// LogicalAddrFromModel 把统一的 register 地址映射为 PCCC 逻辑地址。
//
// Area 存「文件字母+文件号」，可带结构子元素：N7 / T4 / T4.ACC / C5.PRE。
// Offset=元素号；Address.Bit>=0 表示读取该字的第 Bit 位。
//
// 两个驱动（pccc-serial / pccc-tcp）共用这一份映射，避免对同一份地址
// 产生两种解释。
func LogicalAddrFromModel(a model.Address) (LogicalAddr, error) {
	if a.Kind != model.AddressRegister {
		return LogicalAddr{}, fmt.Errorf("PCCC 仅支持 register 地址，得到 %q", a.Kind)
	}
	area := strings.TrimSpace(a.Area)
	if area == "" {
		return LogicalAddr{}, fmt.Errorf("PCCC 地址缺少 area（如 N7、T4）")
	}
	file, sub := area, ""
	if i := strings.IndexByte(area, '.'); i >= 0 {
		file, sub = area[:i], area[i+1:]
	}
	var s string
	switch {
	case sub != "":
		s = fmt.Sprintf("%s:%d.%s", file, a.Offset, sub)
	case a.Bit >= 0:
		s = fmt.Sprintf("%s:%d/%d", file, a.Offset, a.Bit)
	default:
		s = fmt.Sprintf("%s:%d", file, a.Offset)
	}
	return ParseFileAddr(s)
}

// DecodeWords 把 SLC 小端字序列解释为模型值。
//
// PCCC 数据按小端字序在线上传输，因此反转字节后交给协议无关的
// value.Decode（按大端解释）；order 描述 32/64 位值在字之间的排列。
func DecodeWords(b []byte, t model.DataType, order model.ByteOrder) (model.Value, error) {
	return value.Decode(Reverse(b), t, order)
}

// EncodeWords 把模型值编码为 SLC 小端字序列。
func EncodeWords(v model.Value, t model.DataType) ([]byte, error) {
	b, err := value.Encode(v, t, model.OrderABCD)
	if err != nil {
		return nil, err
	}
	return Reverse(b), nil
}

// Reverse 返回字节逆序副本（小端 ⇄ 大端）。
func Reverse(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[len(b)-1-i] = b[i]
	}
	return out
}
