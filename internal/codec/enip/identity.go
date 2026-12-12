package enip

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// IdentityInfo 是 CIP Identity Object（class 0x01 / instance 0x01）的解析结果。
// 字段取自 ODVA Identity Object 的标准属性 1/2/3/4/5/6/7。
//
// 来源分级：C 档（codec 自洽）。属性顺序依据 ODVA Identity Object 通用约定
// 与文章描述，未经本环境真机逐字节核实；现场以厂商手册/RSLinx 为准。
type IdentityInfo struct {
	VendorID     uint16
	ProductType  uint16
	ProductCode  uint16
	MajorRev     uint8
	MinorRev     uint8
	Status       uint16
	SerialNumber uint32
	ProductName  string
}

// ErrIdentityShort 表示 Identity 应答数据不足标准属性长度。
var ErrIdentityShort = errors.New("enip: identity reply shorter than required attributes")

// identityBaseLen 是属性 1..6 的固定字节数：
// VendorID(2)+ProductType(2)+ProductCode(2)+Revision(2)+Status(2)+Serial(4)。
const identityBaseLen = 14

// BuildIdentityReplyData 生成一份 Identity 应答数据（属性 1..7），供虚拟从站
// 与金报文夹具使用。与 ParseIdentityReply 同源，保证回环自洽（C 档）。
func BuildIdentityReplyData(i IdentityInfo) []byte {
	b := make([]byte, identityBaseLen)
	binary.LittleEndian.PutUint16(b[0:2], i.VendorID)
	binary.LittleEndian.PutUint16(b[2:4], i.ProductType)
	binary.LittleEndian.PutUint16(b[4:6], i.ProductCode)
	b[6] = i.MajorRev
	b[7] = i.MinorRev
	binary.LittleEndian.PutUint16(b[8:10], i.Status)
	binary.LittleEndian.PutUint32(b[10:14], i.SerialNumber)
	if name := i.ProductName; name != "" {
		if len(name) > 255 {
			name = name[:255]
		}
		b = append(b, byte(len(name)))
		b = append(b, name...)
	}
	return b
}

// ParseIdentityReply 解析 Get_Attributes_All(0x01) 对 Identity Object 的应答数据。
// 属性按 CIP 约定顺序排列（Get_Attributes_All 不带属性 ID）：
//
//	1 VendorID UINT | 2 ProductType UINT | 3 ProductCode UINT
//	4 Revision (major,minor) | 5 Status WORD | 6 SerialNumber UDINT
//	7 ProductName SHORT_STRING（可选：缺失时留空，不报错）
//
// 前 6 个属性不足则显式报错；产品名长度越界按错误处理（不静默截断）。
func ParseIdentityReply(data []byte) (IdentityInfo, error) {
	var info IdentityInfo
	if len(data) < identityBaseLen {
		return info, fmt.Errorf("%w: got %d bytes, need %d", ErrIdentityShort, len(data), identityBaseLen)
	}
	info.VendorID = binary.LittleEndian.Uint16(data[0:2])
	info.ProductType = binary.LittleEndian.Uint16(data[2:4])
	info.ProductCode = binary.LittleEndian.Uint16(data[4:6])
	info.MajorRev = data[6]
	info.MinorRev = data[7]
	info.Status = binary.LittleEndian.Uint16(data[8:10])
	info.SerialNumber = binary.LittleEndian.Uint32(data[10:14])
	// 属性 7：SHORT_STRING = 1 字节长度 + N 字节 ASCII。
	if len(data) > identityBaseLen {
		n := int(data[identityBaseLen])
		rest := data[identityBaseLen+1:]
		if n > len(rest) {
			return info, fmt.Errorf("enip: identity product name length %d exceeds %d available bytes", n, len(rest))
		}
		info.ProductName = string(rest[:n])
	}
	return info, nil
}
