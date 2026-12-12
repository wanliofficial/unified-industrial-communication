package enip

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// 本文件实现在线符号浏览（Symbol Object class 0x6B / Get_Attribute_List 0x55）。
//
// 来源分级：C 档「codec 自洽」。CIP Symbol Object 的属性号与分页语义依据
// 文章描述与通用约定，未经本环境真机逐字节核实；现场以 RSLogix/Studio 5000
// 为准。帧由 Build/Parse 同源生成，只证明自洽，不冒充厂商金帧、不标 ✅。

// SymbolObjectClass 是 CIP Symbol Object 的类号。
const SymbolObjectClass = 0x6B

// BrowseEntry 是一条在线符号。
type BrowseEntry struct {
	InstanceID     uint32
	Name           string
	TypeCode       uint16 // CIP 数据类型码（0x00C4=DINT 等）
	ExternalAccess byte   // 0=ReadWrite 2=ReadOnly 3=None 255=Unknown
}

// ExternalAccessText 把 CIP 外部访问码转成可读文本。
// None 的语义是「标签被 Rockwell 对外隐藏」，这里选择列出并标注，
// 而不是静默过滤——避免调用方误以为标签不存在。
func ExternalAccessText(code byte) string {
	switch code {
	case 0:
		return "Read/Write"
	case 2:
		return "ReadOnly"
	case 3:
		return "None"
	case 255:
		return "Unknown"
	default:
		return fmt.Sprintf("0x%02X", code)
	}
}

// BuildGetSymbolList 构造对 Symbol Object 的分页列举请求。
// startInstance 是游标（0 = 从头）；max 是本页上限；program 为空表示控制器域，
// 非空时为程序域标签（编码进请求数据，由从站按前缀过滤）。
func BuildGetSymbolList(startInstance uint32, max uint16, program string) ([]byte, error) {
	path, err := LogicalPath(SymbolObjectClass, 0)
	if err != nil {
		return nil, err
	}
	data := make([]byte, 0, 6+1+len(program))
	tmp := make([]byte, 4)
	binary.LittleEndian.PutUint32(tmp, startInstance)
	data = append(data, tmp...)
	binary.LittleEndian.PutUint16(tmp[:2], max)
	data = append(data, tmp[:2]...)
	if len(program) > 255 {
		return nil, errors.New("enip: program name too long")
	}
	data = append(data, byte(len(program)))
	data = append(data, program...)
	return BuildRequest(ServiceGetAttrList, path, data)
}

// ParseGetSymbolListReply 解析一页符号列举应答。
// 应答数据布局（自洽定义）：count(1) + 每条(instanceID 4 + nameLen 1 + name +
// typeCode 2 + externalAccess 1) + nextInstance(4) + total(4)。
func ParseGetSymbolListReply(data []byte) (entries []BrowseEntry, next uint32, total uint32, err error) {
	if len(data) < 1 {
		return nil, 0, 0, errors.New("enip: symbol list reply too short")
	}
	count := int(data[0])
	off := 1
	for i := 0; i < count; i++ {
		if off+4+1 > len(data) {
			return nil, 0, 0, fmt.Errorf("enip: symbol %d header truncated", i)
		}
		var e BrowseEntry
		e.InstanceID = binary.LittleEndian.Uint32(data[off : off+4])
		off += 4
		n := int(data[off])
		off++
		if off+n+2+1 > len(data) {
			return nil, 0, 0, fmt.Errorf("enip: symbol %d body truncated", i)
		}
		e.Name = string(data[off : off+n])
		off += n
		e.TypeCode = binary.LittleEndian.Uint16(data[off : off+2])
		off += 2
		e.ExternalAccess = data[off]
		off++
		entries = append(entries, e)
	}
	if off+8 > len(data) {
		return nil, 0, 0, errors.New("enip: symbol list footer truncated")
	}
	next = binary.LittleEndian.Uint32(data[off : off+4])
	total = binary.LittleEndian.Uint32(data[off+4 : off+8])
	return entries, next, total, nil
}

// BuildSymbolListReplyData 生成一页符号列举应答数据，供虚拟从站与金报文同源使用。
func BuildSymbolListReplyData(entries []BrowseEntry, next, total uint32) []byte {
	data := []byte{byte(len(entries))}
	tmp := make([]byte, 4)
	for _, e := range entries {
		binary.LittleEndian.PutUint32(tmp, e.InstanceID)
		data = append(data, tmp...)
		name := e.Name
		if len(name) > 255 {
			name = name[:255]
		}
		data = append(data, byte(len(name)))
		data = append(data, name...)
		binary.LittleEndian.PutUint16(tmp[:2], e.TypeCode)
		data = append(data, tmp[:2]...)
		data = append(data, e.ExternalAccess)
	}
	binary.LittleEndian.PutUint32(tmp, next)
	data = append(data, tmp...)
	binary.LittleEndian.PutUint32(tmp, total)
	data = append(data, tmp...)
	return data
}

// ParseGetSymbolListRequest 解析请求数据（虚拟从站用），返回游标、上限与程序过滤。
func ParseGetSymbolListRequest(data []byte) (start uint32, max uint16, program string, err error) {
	if len(data) < 7 {
		return 0, 0, "", errors.New("enip: symbol list request too short")
	}
	start = binary.LittleEndian.Uint32(data[0:4])
	max = binary.LittleEndian.Uint16(data[4:6])
	n := int(data[6])
	if 7+n > len(data) {
		return 0, 0, "", errors.New("enip: symbol list request program truncated")
	}
	program = string(data[7 : 7+n])
	return start, max, program, nil
}
