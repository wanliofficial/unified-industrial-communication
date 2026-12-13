// Package dam3601 实现DAM3601的 Modbus 配置式 profile。
//
// 设备以标准 Modbus（RTU/ASCII/TCP）承载；本包不新写帧编解码，只做
// 「厂商软元件/寄存器区名 → Modbus 四区 + 地址基准」的翻译，然后委托
// internal/driver/modbus。
//
// 本仓库没有一份经确认的DAM3601寄存器表。按 ADR-0010 §3.3「没有地址表就不猜」，
// 驱动不内置任何默认 base，由设备配置显式给出：
//
//	labels.areas = "d=holding:0,m=coil:0"
//
// 四个标准 Modbus 区（holding/input/coil/discrete）始终可用；厂商区名必须在
// labels.areas 中声明，否则 Open 时报错。
package dam3601

import (
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/driver/modbusprofile"
)

// dam3601Areas 是可被 labels.areas 赋义的厂商区名。
//
// 必须与 pointtable 的 modbusProfileAreas 白名单一致。
var dam3601Areas = map[string]bool{
	"d": true, "r": true, "m": true, "s": true,
	"x": true, "y": true, "t": true, "c": true,
}

// New 返回使用真实 TCP 与真实串口的驱动。
func New() *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "dam3601", Aliases: dam3601Areas, Meta: dam3601Meta()})
}

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "dam3601", Aliases: dam3601Areas, Meta: dam3601Meta(), Dial: d})
}

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "dam3601", Aliases: dam3601Areas, Meta: dam3601Meta(), Serial: o})
}
