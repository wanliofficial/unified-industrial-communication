// Package megmeet 实现麦格米特（Megmeet）PLC 的 Modbus 配置式 profile。
//
// 麦格米特的 Modbus 承载（RTU/ASCII/TCP）是标准 Modbus——本包不新写任何帧编解码，
// 也不复制 Modbus 的事务/批读/异常分类。它只做一件通用 modbus 栈做不了的事：把厂商
// 软元件区名（D/M/X/Y/...）翻译到 Modbus 四区并叠加地址基准，然后委托
// internal/driver/modbus。
//
// # 为什么是「配置式」而不是写死区表
//
// 与台达（ADR-0007）、维控/信捷（ADR-0008）不同，本仓库没有一份经确认的麦格米特
// 软元件地址表：区 → Modbus 区、地址基准、X/Y 是否八进制都缺一手依据。按 ADR-0010
// §3.3 的约定「没有地址表就不猜」，本包**不内置任何厂商区默认 base**，而是由设备
// 配置显式给出：
//
//	labels.areas = "d=holding:0,m=coil:2048,x=discrete:0:octal,y=coil:2048:octal"
//
// 四个标准 Modbus 区（holding/input/coil/discrete）始终恒等映射，无需配置：即便没有
// 厂商地址表，也可以先用标准区名直连，把已知的寄存器映射跑起来。厂商区名（d/r/m/
// s/x/y/t/c）则**必须**在 labels.areas 里声明，否则驱动在 Open 时报错。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus 的 tcp/rtu/ascii
// 三个驱动。厂商专属信息只有「区名集合 + 展示用 Meta」两项，其余机制由共享包
// internal/driver/modbusprofile 承载（与安川 MEMOBUS 复用同一套），避免复制 200 行。
package megmeet

import (
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/driver/modbusprofile"
)

// megmeetAreas 是麦格米特配置式 profile 能识别、因而可被 labels.areas 赋义的厂商区名
// 前缀（四个标准 Modbus 区之外）。
//
// 必须与 pointtable 的 modbusProfile 白名单一致：点表在导入期用固定前缀白名单切分
// `area:offset`，写一个不在其中的名字（例如 `sd:0`）根本不会被当成寄存器地址。这里
// 只放常见单字母区名；目标区是否存在由驱动在 Open 时按 labels.areas 校验。
var megmeetAreas = map[string]bool{
	"d": true, // 数据寄存器
	"r": true, // 文件/扩展寄存器
	"m": true, // 内部继电器/辅助继电器
	"s": true, // 状态/特殊继电器
	"x": true, // 输入
	"y": true, // 输出
	"t": true, // 定时器
	"c": true, // 计数器
}

// New 返回使用真实 TCP 与真实串口的麦格米特驱动。
func New() *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "megmeet", Aliases: megmeetAreas, Meta: megmeetMeta()})
}

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "megmeet", Aliases: megmeetAreas, Meta: megmeetMeta(), Dial: d})
}

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *modbusprofile.Driver {
	return modbusprofile.New(modbusprofile.Options{Prefix: "megmeet", Aliases: megmeetAreas, Meta: megmeetMeta(), Serial: o})
}
