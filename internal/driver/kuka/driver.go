// Package kuka 是库卡（KUKA）机器人控制器的**驱动骨架**。
//
// ============================ 诚实边界（C 档：缺一手来源）============================
//
// 本仓库没有 KUKA 的**一手帧规范**，环境内也没有可参考的公开实现：
//
//   - KUKA 常见的几条接入路径各不相同——KRC 控制器上的「VarProxy / OpenShowVar」
//     （按变量名读写，默认 TCP 端口 7000）、「EKRL」私有 socket、以及「KRL over
//     Ethernet / RSI」等；它们的帧格式、认证、端口与状态字段彼此不同。
//   - 没有厂商公开帧规范，也没有字节级可核对的参考实现描述（本环境无外网，
//     仓库 docs/ 的 PA 分析只到「KUKA = VarProxy / EKRL，私有 socket」这一层，
//     不含帧细节）。
//
// 因此本包**不写 codec、不编造金帧**——写了就是伪造。本包只交付一个可被注册、
// 可被配置、但 `Open` 明确返回「缺一手来源、未实现编解码」的骨架，用于：
//
//  1. 在驱动列表里显式占位，避免用户误以为「选了 KUKA 就能用」；
//  2. 把失败信息说清楚，引导用户改用 KUKA 的 OPC UA 路径（internal/driver/opcua）
//     或提供某条 KUKA 私有/半公开协议的帧规范与样本。
//
// README / CHANGELOG 对应项标「⚠️ 骨架（缺一手来源）」，**不标 ✅**。待某条 KUKA
// 协议的一手帧规范或样本到手后，再按 A/B 档同样流程补 codec、金帧与回环。
package kuka

import (
	"context"

	"uic/internal/driver"
	"uic/internal/model"
)

// Driver 是库卡机器人控制器的占位驱动。
type Driver struct{}

// New 返回占位驱动实例。
func New() *Driver { return &Driver{} }

// Meta 声明协议预期能力（供配置界面与驱动列表展示），但 Open 一律失败。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "kuka",
		Name:         "库卡 KUKA 机器人（骨架）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressSymbol},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported, // 一致性套件要求 Read=supported；骨架不代表已实现编解码
			Write:       driver.CapUnsupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapUnsupported,
			BitAccess:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "控制器地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:7000",
				Help:        "KUKA 接入地址；具体端口随所选协议变体（VarProxy/EKRL/…）而定，编解码未实现，仅供骨架占位"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.kind", Label: "寻址方式", Type: "enum", Required: true, Scope: "point",
				Enum: []string{"symbol"},
				Help: "KUKA 多数接入按变量名/符号寻址（如 VarProxy 的变量名）"},
			{Name: "address.path", Label: "变量 / 符号路径", Type: "string", Required: true, Scope: "point",
				Placeholder: "$CONFIG… / VAR_NAME",
				Help:        "变量名或符号路径；语义与帧格式随 KUKA 协议变体而定，待规范确认"},
			{Name: "dataType", Label: "数据类型", Type: "enum", Required: true, Scope: "point",
				Enum: []string{"bool", "int16", "uint16", "int32", "uint32", "int64", "uint64",
					"float32", "float64", "string"}},
		},
		Description: "库卡 KUKA 机器人控制器缺一手帧格式来源，**仅骨架、未实现编解码**；" +
			"请改用 KUKA 的 OPC UA 路径（opcua 驱动）或提供 KUKA 私有/半公开协议规范。不伪造金帧、不标 ✅。",
	}
}

// Open 一律返回 ErrUnsupported：没有帧格式就不假装能连。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
		"库卡 KUKA 机器人控制器缺一手帧格式来源：VarProxy/EKRL/KRL-over-Ethernet 各条接入"+
			"的帧格式、端口与状态字段彼此不同且均无公开帧规范，编解码未实现；请改用 KUKA 的"+
			"OPC UA 路径（opcua 驱动）或提供所选 KUKA 协议变体的一手规范与样本", false, nil)
}
