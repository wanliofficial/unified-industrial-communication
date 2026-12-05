// delta 驱动：Delta Modbus 主站 profile。见包注释（area.go）。
package delta

import (
	"context"
	"fmt"
	"strings"

	"uic/internal/driver"
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/model"
)

// Driver 是台达 Delta Modbus 主站驱动。
//
// 它本身不做 I/O，只按传输挑一个内层 Modbus 驱动（tcp/rtu/ascii），并在
// 委托前翻译地址区名。
type Driver struct {
	dial   mbdrv.Dialer
	serial mbdrv.SerialOpener
}

// New 返回使用真实 TCP 与真实串口的 Delta 驱动。
func New() *Driver { return &Driver{} }

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *Driver { return &Driver{dial: d} }

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *Driver { return &Driver{serial: o} }

// Meta 声明能力。Delta 与 Modbus 一样不支持订阅、浏览与设备发现。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "delta",
		Name:         "台达 Delta（DVP/AS/AH，Modbus RTU/ASCII/TCP）",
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
				Placeholder: "192.168.1.10:502", Help: "Delta 网口作 Modbus TCP Server，默认端口 502"},
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "Delta 串口出厂为 Modbus ASCII，7 数据位、偶校验"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 9600, Scope: "channel"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 7, Scope: "channel",
				Help: "Delta DVP 串口出厂 7 数据位；RTU 视设备可调 8"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "even", Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "Delta 串口出厂偶校验"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel"},
			{Name: "labels.encoding", Label: "串口编码", Type: "enum", Default: "ascii", Scope: "device",
				Enum: []string{"ascii", "rtu"}, Help: "串口分帧：ascii（出厂默认）或 rtu；TCP 忽略此项"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: []string{"d", "r", "m", "s", "y", "t", "c", "x", "td", "tc", "tn", "cn"}, Scope: "point",
				Help: "Delta 软元件区；X/Y 用八进制命名，offset 仍按十进制点序填写"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "台达 Delta Modbus 主站（TCP/RTU/ASCII），软元件区映射到 Modbus 四区，支持 FC1/2/3/4/5/6/15/16",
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
		case "", "ascii":
			if d.serial != nil {
				return mbdrv.NewASCIIWithSerial(d.serial), nil
			}
			return mbdrv.NewASCII(), nil
		case "rtu":
			if d.serial != nil {
				return mbdrv.NewRTUWithSerial(d.serial), nil
			}
			return mbdrv.NewRTU(), nil
		default:
			return nil, fmt.Errorf("delta: 未知串口编码 encoding=%q（支持 ascii|rtu）", enc)
		}
	default:
		return nil, fmt.Errorf("delta: 不支持的传输 %q（支持 tcp|serial）", t.Kind)
	}
}

// Open 挑内层驱动并建立连接。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	inner, err := d.openInner(cfg)
	if err != nil {
		return nil, err
	}
	c, err := inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Conn{inner: c}, nil
}

// Conn 包装一个内层 Modbus 连接，在读/写前翻译 Delta 区名。
type Conn struct {
	inner driver.Conn
}

// Probe 透传。
func (c *Conn) Probe(ctx context.Context) error { return c.inner.Probe(ctx) }

// Read 翻译地址后委托。
func (c *Conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	translated, err := spanTranslate(spans)
	if err != nil {
		return nil, err
	}
	return c.inner.Read(ctx, translated)
}

// Write 翻译地址后委托。
func (c *Conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	translated, err := reqTranslate(reqs)
	if err != nil {
		return nil, err
	}
	return c.inner.Write(ctx, translated)
}

// Close 透传。
func (c *Conn) Close() error { return c.inner.Close() }

// spanTranslate 把一批 span 里每个点位的 Delta 区名换成 Modbus 区名；未知区报错。
func spanTranslate(spans []driver.ReadSpan) ([]driver.ReadSpan, error) {
	out := make([]driver.ReadSpan, len(spans))
	for i, s := range spans {
		pts := make([]driver.PointRef, len(s.Points))
		for j, p := range s.Points {
			m, ok := Lookup(p.Address.Area)
			if !ok {
				return nil, fmt.Errorf("delta: 未知区名 %q（点位 %s）", p.Address.Area, p.ID)
			}
			np := p
			np.Address.Area = string(m)
			pts[j] = np
		}
		out[i] = driver.ReadSpan{ID: s.ID, Points: pts}
	}
	return out, nil
}

// reqTranslate 把写入请求的 Delta 区名换成 Modbus 区名；未知区报错。
func reqTranslate(reqs []driver.WriteRequest) ([]driver.WriteRequest, error) {
	out := make([]driver.WriteRequest, len(reqs))
	for i, r := range reqs {
		m, ok := Lookup(r.Address.Area)
		if !ok {
			return nil, fmt.Errorf("delta: 未知区名 %q（点位 %s）", r.Address.Area, r.PointID)
		}
		nr := r
		nr.Address.Area = string(m)
		out[i] = nr
	}
	return out, nil
}
