package enip

import "fmt"

// 本表只收公开 ODVA 文档中常见的 CIP Vendor ID / Product Type 值。
// 来源分级：公开规范常量，但未经本环境真机逐项核对；未知 code 一律 hex 回退，
// 不猜测、不把猜测伪装成"已验证"。

var vendorNames = map[uint16]string{
	1:   "Rockwell Automation/Allen-Bradley",
	2:   "Rockwell Software",
	42:  "Control Technology Inc.",
	76:  "Danfoss",
	86:  "Schneider Electric",
	115: "Siemens AG",
	122: "Festo",
	137: "Bosch Rexroth",
	187: "Yokogawa Electric",
	226: "Mitsubishi Electric",
	235: "Omron",
	282: "ABB",
	326: "Honeywell",
	498: "Koyo Electronics",
	563: "Panasonic",
	645: "Beckhoff Automation",
}

var productTypeNames = map[uint16]string{
	0:  "Generic Device",
	2:  "AC Drive",
	3:  "Motor Overload",
	4:  "Limit Switch",
	5:  "Inductive Proximity",
	6:  "Photoelectric",
	7:  "General Purpose Discrete I/O",
	8:  "Resolver",
	9:  "Communications Adapter",
	12: "Programmable Logic Controller",
	13: "Communications Module",
	14: "Position Controller",
	16: "Operator Interface",
	20: "Pneumatic Valve",
	26: "Generic Position Sensor",
	27: "DC Drive",
	28: "Contactor",
	31: "Encoder",
}

func vendorName(id uint16) string {
	if n, ok := vendorNames[id]; ok {
		return n
	}
	return fmt.Sprintf("vendor 0x%04X", id)
}

func productTypeName(id uint16) string {
	if n, ok := productTypeNames[id]; ok {
		return n
	}
	return fmt.Sprintf("product type 0x%04X", id)
}

// ShortDescription 生成 RSLinx 风格的短描述，如
//
//	Rockwell Automation/Allen-Bradley / Programmable Logic Controller, Rev 12.01
//
// 未知 code 用 hex 回退，保证任何输入都有非空可读输出，不 panic。
func ShortDescription(i IdentityInfo) string {
	return fmt.Sprintf("%s / %s, Rev %d.%02d",
		vendorName(i.VendorID), productTypeName(i.ProductType), i.MajorRev, i.MinorRev)
}
