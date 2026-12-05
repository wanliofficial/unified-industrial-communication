// xinje 驱动：信捷 Modbus 主站 profile。见包注释（area.go）。
package xinje

import (
	"context"
	"fmt"
	"strings"

	"uic/internal/driver"
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/model"
)

// Driver 是信捷 XC/XD/XL Modbus 主站驱动。
//
// 它本身不做 I/O，只按传输挑一个内层 Modbus 驱动（tcp/rtu/ascii），并在
// 委托前翻译地址区名与基准偏移（随 Device.Labels["series"] 选表）。
type Driver struct {
	dial   mbdrv.Dialer
	serial mbdrv.SerialOpener
}

// New 返回使用真实 TCP 与真实串口的信捷驱动。
func New() *Driver { return &Driver{} }

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *Driver { return &Driver{dial: d} }

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *Driver { return &Driver{serial: o} }

// Meta 声明能力。信捷与 Modbus 一样不支持订阅、浏览与设备发现。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "xinje",
		Name:         "信捷 Xinje（XC/XD/XL，Modbus RTU/ASCII/TCP）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp", "serial"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapSupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:502", Help: "信捷网口作 Modbus TCP Server，默认端口 502"},
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "信捷串口作 Modbus RTU/ASCII"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 9600, Scope: "channel"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 8, Scope: "channel"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "none", Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "常见 8-N-1；RTU 视设备可调"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel"},
			{Name: "labels.encoding", Label: "串口编码", Type: "enum", Default: "rtu", Scope: "device",
				Enum: []string{"ascii", "rtu"}, Help: "串口分帧：rtu（默认）或 ascii；TCP 忽略此项"},
			{Name: "labels.series", Label: "机器系列", Type: "enum", Default: "xd", Scope: "device",
				Enum: []string{"xc", "xd"}, Help: "XC 系列与 XD/XL 系列的 X/Y/S 基准偏移不同，必须显式选择；" +
					"不填按 XD/XL 处理（XC 机器务必显式设为 xc）"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: Keys(), Scope: "point",
				Help: "信捷软元件区（d/m/s/x/y）；X/Y 用八进制命名，offset 仍按十进制点序填写"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "信捷 Xinje Modbus 主站（TCP/RTU/ASCII），按系列（XC/XD-XL）把软元件区翻译到 Modbus 四区 + 基准偏移，支持 FC1/2/3/4/5/6/15/16",
	}
}

// openInner 按传输类型与串口编码挑一个内层 Modbus 驱动。
func (d *Driver) openInner(cfg driver.OpenConfig) (driver.Driver, error) {
	t := cfg.Channel.Transport
	switch t.Kind {
	case "tcp":
		if d.dial != nil {
			return mbdrv.NewWithDialer(d.dial), nil
		}
		return mbdrv.New(), nil
	case "serial":
		enc := strings.ToLower(strings.TrimSpace(cfg.Device.Labels["encoding"]))
		switch enc {
		case "", "rtu":
			if d.serial != nil {
				return mbdrv.NewRTUWithSerial(d.serial), nil
			}
			return mbdrv.NewRTU(), nil
		case "ascii":
			if d.serial != nil {
				return mbdrv.NewASCIIWithSerial(d.serial), nil
			}
			return mbdrv.NewASCII(), nil
		default:
			return nil, fmt.Errorf("xinje: 未知串口编码 encoding=%q（支持 ascii|rtu）", enc)
		}
	default:
		return nil, fmt.Errorf("xinje: 不支持的传输 %q（支持 tcp|serial）", t.Kind)
	}
}

// Open 挑内层驱动并建立连接。系列在 Open 时从 Device.Labels["series"] 读取。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	inner, err := d.openInner(cfg)
	if err != nil {
		return nil, err
	}
	c, err := inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	series := strings.ToLower(strings.TrimSpace(cfg.Device.Labels["series"]))
	if series != "xc" {
		series = "xd" // 默认
	}
	return &Conn{inner: c, series: series}, nil
}

// Conn 包装一个内层 Modbus 连接，在读/写前按系列翻译信捷区名 + 基准偏移。
type Conn struct {
	inner  driver.Conn
	series string
}

// Probe 透传。
func (c *Conn) Probe(ctx context.Context) error { return c.inner.Probe(ctx) }

// Read 翻译地址后委托。
func (c *Conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	translated, err := spanTranslate(c.series, spans)
	if err != nil {
		return nil, err
	}
	return c.inner.Read(ctx, translated)
}

// Write 翻译地址后委托。
func (c *Conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	translated, err := reqTranslate(c.series, reqs)
	if err != nil {
		return nil, err
	}
	return c.inner.Write(ctx, translated)
}

// Close 透传。
func (c *Conn) Close() error { return c.inner.Close() }

// spanTranslate 把一批 span 里每个点位的信捷区名换成 Modbus 区名并加基准偏移。
func spanTranslate(series string, spans []driver.ReadSpan) ([]driver.ReadSpan, error) {
	out := make([]driver.ReadSpan, len(spans))
	for i, s := range spans {
		pts := make([]driver.PointRef, len(s.Points))
		for j, p := range s.Points {
			np, err := translateRef(series, p)
			if err != nil {
				return nil, err
			}
			pts[j] = np
		}
		out[i] = driver.ReadSpan{ID: s.ID, Points: pts}
	}
	return out, nil
}

// reqTranslate 把写入请求的信捷区名换成 Modbus 区名并加基准偏移；未知区报错。
func reqTranslate(series string, reqs []driver.WriteRequest) ([]driver.WriteRequest, error) {
	out := make([]driver.WriteRequest, len(reqs))
	for i, r := range reqs {
		np, err := translateRef(series, driver.PointRef{ID: r.PointID, Address: r.Address})
		if err != nil {
			return nil, fmt.Errorf("%w（点位 %s）", err, r.PointID)
		}
		out[i] = driver.WriteRequest{PointID: r.PointID, Address: np.Address, DataType: r.DataType, ByteOrder: r.ByteOrder, Value: r.Value}
	}
	return out, nil
}

// translateRef 按系列把一个信捷点位翻译到 Modbus 区名 + (base + 点序)。
func translateRef(series string, p driver.PointRef) (driver.PointRef, error) {
	spec, ok := Lookup(p.Address.Area, series)
	if !ok {
		return p, fmt.Errorf("xinje: 未知区名 %q（点位 %s）", p.Address.Area, p.ID)
	}
	np := p
	np.Address.Area = string(spec.area)
	np.Address.Offset = spec.base + p.Address.Offset
	return np, nil
}
