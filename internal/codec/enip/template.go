package enip

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// 本文件实现 CIP Template Object（class 0x6C）的解析，用于理解结构体（UDT）
// 的成员布局。
//
// 来源分级：C 档「codec 自洽」。模板属性字节序、成员 info/rawType 位布局依据
// 文章描述与 ODVA 通用约定，未经本环境真机逐字节核实；现场以厂商手册为准。
// 不冒充厂商金帧、不标 ✅。
//
// 本轮只用「整块 bytes 读取」路径（点位 dataType=bytes 拿结构原始字节），
// 不展开成员寻址；本文件为后续成员级寻址提供解析基础。

// TemplateObjectClass 是 CIP Template Object 类号。
const TemplateObjectClass = 0x6C

// 结构句柄（Read Tag 应答里 0x02A0 后的 2 字节）的三种语义：
//  1. 预定义/UDT：恰好是 0x6C 模板实例号，可直接 Get_Attributes_All；
//  2. 用户 UDT 的 CRC：不是实例号，需从符号树按标签路径反查类型实例号；
//  3. 已解析模板的 StructureHandle：命中缓存即可。
// 这三态的解析策略由驱动层组合，本包只提供纯解析函数。

// TemplateInfo 是 Get_Attributes_All(0x01) 对模板实例的解析结果。
type TemplateInfo struct {
	StructureHandle uint16 // 结构对外句柄（CRC 或实例号）
	MemberCount     uint16 // 成员数
	StructureSize   uint16 // 结构体字节大小（含对齐填充）
	TemplateDataLen uint16 // 模板数据大小（字）
}

// ParseTemplateAttributes 解析模板 Get_Attributes_All 应答数据。
// 布局（C 档）：[0-1] 句柄 [2-3] 成员数 [4-5] 结构字节大小 [6-7] 模板数据大小(字)。
func ParseTemplateAttributes(data []byte) (TemplateInfo, error) {
	var t TemplateInfo
	if len(data) < 8 {
		return t, fmt.Errorf("enip: template attributes reply shorter than 8 bytes (got %d)", len(data))
	}
	t.StructureHandle = binary.LittleEndian.Uint16(data[0:2])
	t.MemberCount = binary.LittleEndian.Uint16(data[2:4])
	t.StructureSize = binary.LittleEndian.Uint16(data[4:6])
	t.TemplateDataLen = binary.LittleEndian.Uint16(data[6:8])
	return t, nil
}

// StructMember 是模板里的一个成员。
type StructMember struct {
	Name    string
	Info    uint16 // BOOL 成员为位号；数组为元素个数；其它为 0
	RawType uint16 // bit15=是否结构体、bit13-14=数组维数、bit0-11=原子类型或结构实例号
	Offset  uint32 // 成员在结构体内的字节偏移
}

// ParseTemplateData 解析模板数据（0x4C 读取的原始字节）得到成员布局。
// 每成员 8 字节：info(2) + rawType(2) + offset(4)，其后跟成员名字符串（以 NUL
// 结尾或按剩余长度切分）。memberCount 来自 ParseTemplateAttributes。
func ParseTemplateData(data []byte, memberCount uint16) ([]StructMember, error) {
	members := make([]StructMember, 0, memberCount)
	off := 0
	for i := 0; i < int(memberCount); i++ {
		if off+8 > len(data) {
			return nil, fmt.Errorf("enip: template member %d header truncated", i)
		}
		m := StructMember{
			Info:    binary.LittleEndian.Uint16(data[off : off+2]),
			RawType: binary.LittleEndian.Uint16(data[off+2 : off+4]),
			Offset:  binary.LittleEndian.Uint32(data[off+4 : off+8]),
		}
		off += 8
		// 成员名：从 off 起找 NUL；找不到则用剩余字节（最后一个成员）。
		end := off
		for end < len(data) && data[end] != 0 {
			end++
		}
		if end > off {
			m.Name = string(data[off:end])
		}
		if end < len(data) {
			end++ // 跳过 NUL
		}
		off = end
		members = append(members, m)
	}
	return members, nil
}

// IsStructMember 报告 rawType 是否指向另一个结构体（bit15）。
func IsStructMember(rawType uint16) bool { return rawType&0x8000 != 0 }

// MemberArrayDims 返回 rawType 编码的数组维数（bit13-14，0=非数组）。
func MemberArrayDims(rawType uint16) uint16 { return (rawType >> 13) & 0x03 }

// MemberBaseType 返回 rawType 的低 12 位：原子类型码或结构实例号。
func MemberBaseType(rawType uint16) uint16 { return rawType & 0x0FFF }

// ErrNoTemplate 表示设备无法解析结构句柄（冷读用户 UDT 没有 CRC→实例映射）。
var ErrNoTemplate = errors.New("enip: cannot resolve structure template")

// BuildTemplateRequest 构造对某模板实例的 Get_Attributes_All 请求，
// 以及对模板数据的 Read Tag 请求所需路径（由驱动按需组合）。
func BuildTemplateRequest(instance uint16) ([]byte, error) {
	path, err := LogicalPath(TemplateObjectClass, int(instance))
	if err != nil {
		return nil, err
	}
	return BuildRequest(ServiceGetAttrAll, path, nil)
}
