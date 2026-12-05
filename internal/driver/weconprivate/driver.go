// Package weconprivate 是维控（WECON）私有协议（D8126=01h）的**驱动骨架**。
//
// ============================ 诚实边界（C 档：缺一手来源）============================
//
// 维控 LX 系列走其原生 Modbus 时由 internal/driver/wecon 接入（R2，已验证）。
// 但当 D8126=01h 选的是**私有 WECON 协议**时，其帧格式**零公开细节**：
// 没有官方帧规范，也没有参考实现的字节级描述（只有 Modbus 路径分区表）。
//
// 因此本包**不写 codec、不编造金帧**——写了就是伪造。本包只交付一个可被注册、
// 可被配置、但 `Open` 明确返回「缺一手来源、未实现编解码」的骨架，用于：
//
//  1. 在驱动列表里显式占位，避免用户误以为「选了私有协议就能用」；
//  2. 把失败信息说清楚，引导用户改用 Modbus 路径或提供厂商帧文档。
//
// README / CHANGELOG 对应项标「⚠️ 骨架（缺一手来源）」，**不标 ✅**。待厂商帧规范
// 到手后，再按 A/B 档同样流程补 codec、金帧与回环。
package weconprivate

import (
	"context"

	"uic/internal/driver"
	"uic/internal/model"
)

// Driver 是维控私有协议的占位驱动。
type Driver struct{}

// New 返回占位驱动实例。
func New() *Driver { return &Driver{} }

// Meta 声明协议预期能力（供配置界面与驱动列表展示），但 Open 一律失败。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "weconprivate",
		Name:         "维控 WECON 私有协议（缺一手来源，骨架）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"serial", "tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapUnsupported,
			BitAccess:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "设备地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:502 或 /dev/ttyUSB0",
				Help:        "私有 WECON 的串口/TCP 承载参数（编解码未实现，仅供骨架占位）"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "软元件区", Type: "string", Required: true, Scope: "point",
				Help: "私有协议的区语义待厂商文档确认"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point"},
			{Name: "dataType", Label: "数据类型", Type: "enum", Required: true, Scope: "point",
				Enum: []string{"uint16", "int16", "uint32", "int32", "float32"}},
		},
		Description: "维控 WECON 私有协议（D8126=01h）缺一手帧格式来源，**仅骨架、未实现编解码**；" +
			"请改用 Modbus 路径（wecon 驱动）或提供厂商帧规范。不伪造金帧、不标 ✅。",
	}
}

// Open 一律返回 ErrUnsupported：没有帧格式就不假装能连。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
		"维控 WECON 私有协议（D8126=01h）缺一手帧格式来源，编解码未实现；"+
			"请改用 Modbus 路径（wecon 驱动）或提供厂商帧规范", false, nil)
}
