// Package yaskawa 实现安川（Yaskawa）MEMOBUS 的 Modbus 配置式 profile。
//
// ============================ 诚实边界（⚠️ 配置式，非真机验证）============================
//
// 安川 MEMOBUS（Yaskawa Memobus）**在协议层就是标准 Modbus**（RTU/ASCII/TCP）：它与
// 麦格米特走的是同一套「承载用标准 Modbus 栈、差异只在厂商寄存器映射」的机制。因此本
// 包不新写任何帧编解码，而是复用 internal/driver/modbus（承载）与
// internal/driver/modbusprofile（厂商区→Modbus 四区翻译），自己只声明两件厂商专属信息：
//
//  1. 区名集合 yaskawaAreas——MEMOBUS 常见寄存器/位元件前缀（d/r/m/s/x/y/t/c）；
//  2. 展示用 Meta（能力声明 + 配置项）。
//
// # 仍然没有「确认的地址表」——所以标 ⚠️，不标 ✅
//
// 本仓库**没有一份经确认的安川 MEMOBUS 寄存器→Modbus 区映射表**（区→区、base、是否
// 八进制都缺一手依据）。按 ADR-0010 §3.3「没有地址表就不猜」，本包**不内置任何默认
// base**，而是由设备配置显式给出：
//
//	labels.areas = "d=holding:0,m=coil:2048,x=discrete:0:octal"
//
// 四个标准 Modbus 区（holding/input/coil/discrete）恒等映射、无需声明，可先直连跑已知
// 寄存器；厂商区名必须声明，否则 Open 报错。
//
// 结论：本驱动能让用户在**现场提供地址表后**真正跑通 MEMOBUS 读写（配置式 profile），
// 但「某型号控制器某寄存器的确切映射」未经真机核实，故标 ⚠️、**不标 ✅**。
package yaskawa

import (
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/driver/modbusprofile"
)

// yaskawaAreas 是安川 MEMOBUS 配置式 profile 能识别、因而可被 labels.areas 赋义的
// 厂商区名前缀（四个标准 Modbus 区之外）。
//
// 这些是 MEMOBUS 常见寄存器/位元件的通用前缀，便于点表书写；它们**落到哪个 Modbus 区、
// 基准多少一律由 labels.areas 现场给出**——本包不内置任何未经确认的具体映射。
var yaskawaAreas = map[string]bool{
	"d": true, // D 数据寄存器
	"r": true, // R 扩展寄存器
	"m": true, // M 辅助继电器
	"s": true, // S 特殊继电器
	"x": true, // X 输入继电器
	"y": true, // Y 输出继电器
	"t": true, // T 定时器
	"c": true, // C 计数器
}

// New 返回使用真实 TCP 与真实串口的安川 MEMOBUS 驱动。
func New() *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "yaskawa", Aliases: yaskawaAreas, Meta: yaskawaMeta()})
}

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "yaskawa", Aliases: yaskawaAreas, Meta: yaskawaMeta(), Dial: d})
}

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "yaskawa", Aliases: yaskawaAreas, Meta: yaskawaMeta(), Serial: o})
}
