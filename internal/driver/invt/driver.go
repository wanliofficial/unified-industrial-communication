// Package invt 实现英威腾（INVT）PLC 的 Modbus 配置式 profile。
//
// 英威腾 IVC 系列 PLC 的以太网/串口采集以标准 Modbus（TCP/RTU/ASCII）承载；
// 本包不新写任何帧编解码，只做「厂商软元件区名 → Modbus 四区 + 地址基准」的
// 翻译，然后委托 internal/driver/modbus。
//
// # 为什么是配置式
//
// 本仓库没有一份经确认的英威腾软元件地址表（不同 IVC 型号的 M/S/X/Y/T/C
// 起始地址与是否支持位访问并不一致）。按 ADR-0010 §3.3「没有地址表就不猜」，
// 驱动不内置任何厂商区默认 base，由设备配置显式给出：
//
//	labels.areas = "m=coil:0,s=coil:2048,x=discrete:0:octal,y=coil:0:octal,d=holding:0"
//
// 四个标准 Modbus 区（holding/input/coil/discrete）始终可用；厂商区名必须在
// labels.areas 中声明，否则 Open 时报错。
package invt

import (
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/driver/modbusprofile"
)

// invtAreas 是可被 labels.areas 赋义的厂商区名。
//
// 必须与 pointtable 的 modbusProfileAreas 白名单一致。
var invtAreas = map[string]bool{
	"d": true, // 数据寄存器
	"r": true, // 扩展/文件寄存器
	"m": true, // 辅助继电器
	"s": true, // 特殊继电器
	"x": true, // 输入
	"y": true, // 输出
	"t": true, // 定时器
	"c": true, // 计数器
}

// New 返回使用真实 TCP 与真实串口的英威腾驱动。
func New() *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "invt", Aliases: invtAreas, Meta: invtMeta()})
}

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "invt", Aliases: invtAreas, Meta: invtMeta(), Dial: d})
}

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "invt", Aliases: invtAreas, Meta: invtMeta(), Serial: o})
}
