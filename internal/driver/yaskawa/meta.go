package yaskawa

import (
	"uic/internal/driver"
	"uic/internal/driver/modbusprofile"
	"uic/internal/model"
)

// yaskawaMeta 返回安川 MEMOBUS 对外的驱动能力声明（配置界面与驱动列表展示）。
//
// 这是安川区别于麦格米特等其它「厂商区→Modbus」配置式驱动的信息：区名集合 + 这份展示
// 用 Meta。编解码、翻译、校验全部走共享包 modbusprofile。
//
// 诚实标注：⚠️ 配置式 profile——承载为标准 Modbus（可靠），但厂商寄存器映射由用户经
// labels.areas 现场给出，未经真机核实，故标 ⚠️、不标 ✅。
func yaskawaMeta() driver.Meta {
	return driver.Meta{
		ID:           "yaskawa",
		Name:         "安川 Yaskawa MEMOBUS（Modbus RTU/ASCII/TCP，配置式 profile）⚠️",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp", "serial"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:  driver.CapSupported,
			Write: driver.CapSupported,
			// Modbus 无订阅/浏览/发现；位访问由字区取位/位区直读支持。
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
			BitAccess: driver.CapSupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:502", Help: "安川控制器 MEMOBUS 网口作 Modbus TCP Server，默认端口 502"},
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "串口参数以现场工程配置为准"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 9600, Scope: "channel"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 8, Scope: "channel"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "none", Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "以现场工程配置为准"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel"},
			{Name: "labels.encoding", Label: "串口编码", Type: "enum", Default: "rtu", Scope: "device",
				Enum: []string{"rtu", "ascii"}, Help: "串口分帧：rtu（默认）或 ascii；TCP 忽略此项"},
			{Name: "labels.areas", Label: "MEMOBUS 寄存器映射", Type: "string", Scope: "device",
				Placeholder: "d=holding:0,m=coil:2048,x=discrete:0:octal",
				Help: "没有确认地址表时的显式映射：name=holding|input|coil|discrete:base[:octal]，逗号分隔。" +
					"四个标准 Modbus 区无需声明；厂商区名（d/r/m/s/x/y/t/c）必须在此声明，否则 Open 报错"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: modbusprofile.Keys(yaskawaAreas), Scope: "point",
				Help: "标准 Modbus 区 holding/input/coil/discrete 直接可用；厂商区名需在设备 labels.areas 中定义"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point",
				Help: "十进制点序；实际 Modbus 索引 = labels.areas 的 base + offset"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "安川 MEMOBUS 配置式 profile（TCP/RTU/ASCII），承载为标准 Modbus；厂商寄存器经 " +
			"labels.areas 显式映射到 Modbus 四区 + 基准偏移，支持 FC1/2/3/4/5/6/15/16。" +
			"⚠️ 承载为标准 Modbus（可靠），但厂商寄存器映射由用户现场给出、未经真机核实，不标 ✅。",
	}
}
