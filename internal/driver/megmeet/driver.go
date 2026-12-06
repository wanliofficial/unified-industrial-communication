// megmeet 驱动：麦格米特 Modbus 配置式 profile。见包注释（area.go）。
package megmeet

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"uic/internal/driver"
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/model"
)

// Driver 是麦格米特 Modbus 主站驱动。
//
// 它本身不做 I/O，只按传输挑一个内层 Modbus 驱动（tcp/rtu/ascii），并在委托
// 前按设备 labels.areas 把厂商区名翻译成 Modbus 区 + 基准偏移。
type Driver struct {
	dial   mbdrv.Dialer
	serial mbdrv.SerialOpener
}

// New 返回使用真实 TCP 与真实串口的麦格米特驱动。
func New() *Driver { return &Driver{} }

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *Driver { return &Driver{dial: d} }

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *Driver { return &Driver{serial: o} }

// Meta 声明能力。麦格米特与 Modbus 一样不支持订阅、浏览与设备发现。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "megmeet",
		Name:         "麦格米特 Megmeet（Modbus RTU/ASCII/TCP，配置式 profile）",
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
				Placeholder: "192.168.1.10:502", Help: "麦格米特网口作 Modbus TCP Server，默认端口 502"},
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "串口参数以现场工程配置为准"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 9600, Scope: "channel"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 8, Scope: "channel"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "none", Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "以现场工程配置为准"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel"},
			{Name: "labels.encoding", Label: "串口编码", Type: "enum", Default: "rtu", Scope: "device",
				Enum: []string{"rtu", "ascii"}, Help: "串口分帧：rtu（默认）或 ascii；TCP 忽略此项"},
			{Name: "labels.areas", Label: "软元件区映射", Type: "string", Scope: "device",
				Placeholder: "d=holding:0,m=coil:2048,x=discrete:0:octal,y=coil:2048:octal",
				Help: "没有厂商地址表时的显式映射：name=holding|input|coil|discrete:base[:octal]，逗号分隔。" +
					"四个标准 Modbus 区无需声明；厂商区名（d/r/m/s/x/y/t/c）必须在此声明，否则 Open 报错"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: Keys(), Scope: "point",
				Help: "标准 Modbus 区 holding/input/coil/discrete 直接可用；厂商区名需在设备 labels.areas 中定义"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point",
				Help: "十进制点序；实际 Modbus 索引 = labels.areas 的 base + offset"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "麦格米特 Modbus 配置式 profile（TCP/RTU/ASCII），厂商区名经 labels.areas 显式映射到 Modbus 四区 + 基准偏移，支持 FC1/2/3/4/5/6/15/16",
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
			return nil, fmt.Errorf("megmeet: 未知串口编码 encoding=%q（支持 rtu|ascii）", enc)
		}
	default:
		return nil, fmt.Errorf("megmeet: 不支持的传输 %q（支持 tcp|serial）", t.Kind)
	}
}

// Open 解析 labels.areas、校验点位区名，再挑内层驱动建立连接。
//
// 区名校验放在拨号之前：配置里少写一个 labels.areas 项，应当在启动时立刻
// 报出来，而不是让设备连上以后每个周期都返回 address_error。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	table, err := ParseAreaTable(cfg.Device.Labels["areas"])
	if err != nil {
		return nil, err
	}
	if err := validatePoints(table, cfg.Device.Points); err != nil {
		return nil, err
	}
	inner, err := d.openInner(cfg)
	if err != nil {
		return nil, err
	}
	c, err := inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Conn{inner: c, table: table}, nil
}

// validatePoints 在装配期检查设备点位用到的区是否都已定义，以及区目标与
// 数据类型是否自洽。
//
// 这些检查为什么不能交给点表层：区名到 Modbus 区的目标是**设备级**配置
// （labels.areas），点表导入时看不到它；点表层只能静态放行可能的写法。
func validatePoints(table map[string]areaSpec, pts []model.Point) error {
	var unknown []string
	seen := map[string]bool{}
	for _, p := range pts {
		if p.Address.Kind != model.AddressRegister {
			continue
		}
		spec, ok := Lookup(table, p.Address.Area)
		if !ok {
			a := strings.ToLower(strings.TrimSpace(p.Address.Area))
			if !seen[a] {
				seen[a] = true
				unknown = append(unknown, a)
			}
			continue
		}
		if err := checkType(spec, p.Address, p.DataType); err != nil {
			return fmt.Errorf("megmeet: 点位 %q: %w", p.ID, err)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("megmeet: 点位用到了未定义的区 %s；请在设备 labels.areas 中声明，例如 "+
			"\"d=holding:0,m=coil:2048\"（语法 name=holding|input|coil|discrete:base[:octal]）",
			strings.Join(unknown, ", "))
	}
	return nil
}

// checkType 校验「区目标」与数据类型是否自洽：
//   - 位区（coil/discrete）只能承载 bool；数值点位会让内层 Modbus 把 1 个
//     线圈当成 16 位字，语义不明。
//   - 字区（holding/input）上的 bool 必须带位号（读整字取位）；不带位号的
//     bool 会被内层拒绝，但在这里报错能指出是哪个点位。
func checkType(spec areaSpec, addr model.Address, dt model.DataType) error {
	if spec.IsBits() {
		if dt != model.TypeBool {
			return fmt.Errorf("区 %q 映射到位区 %s，只能用于 bool 点位（当前 dataType=%s）",
				addr.Area, spec.Area, dt)
		}
		return nil
	}
	if dt == model.TypeBool && addr.Bit < 0 {
		return fmt.Errorf("区 %q 映射到字区 %s，bool 点位必须给位号（如 %s:%d.0）",
			addr.Area, spec.Area, addr.Area, addr.Offset)
	}
	return nil
}

// Conn 包装一个内层 Modbus 连接，在读/写前翻译厂商区名 + 基准偏移。
type Conn struct {
	inner driver.Conn
	table map[string]areaSpec
}

// Probe 透传。
func (c *Conn) Probe(ctx context.Context) error { return c.inner.Probe(ctx) }

// Read 翻译地址后委托。
func (c *Conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	translated, err := spanTranslate(c.table, spans)
	if err != nil {
		return nil, err
	}
	return c.inner.Read(ctx, translated)
}

// Write 翻译地址后委托。
func (c *Conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	translated, err := reqTranslate(c.table, reqs)
	if err != nil {
		return nil, err
	}
	return c.inner.Write(ctx, translated)
}

// Close 透传。
func (c *Conn) Close() error { return c.inner.Close() }

// spanTranslate 把一批 span 里每个点位的区名换成 Modbus 区名并叠加基准偏移。
func spanTranslate(table map[string]areaSpec, spans []driver.ReadSpan) ([]driver.ReadSpan, error) {
	out := make([]driver.ReadSpan, len(spans))
	for i, s := range spans {
		pts := make([]driver.PointRef, len(s.Points))
		for j, p := range s.Points {
			np, err := translateRef(table, p)
			if err != nil {
				return nil, err
			}
			pts[j] = np
		}
		out[i] = driver.ReadSpan{ID: s.ID, Points: pts}
	}
	return out, nil
}

// reqTranslate 把写入请求的区名换成 Modbus 区名并叠加基准偏移。
func reqTranslate(table map[string]areaSpec, reqs []driver.WriteRequest) ([]driver.WriteRequest, error) {
	out := make([]driver.WriteRequest, len(reqs))
	for i, r := range reqs {
		np, err := translateRef(table, driver.PointRef{
			ID: r.PointID, Address: r.Address, DataType: r.DataType, ByteOrder: r.ByteOrder,
		})
		if err != nil {
			return nil, err
		}
		out[i] = driver.WriteRequest{
			PointID: r.PointID, Address: np.Address, DataType: r.DataType,
			ByteOrder: r.ByteOrder, Value: r.Value,
		}
	}
	return out, nil
}

// translateRef 把一个点位翻译到 Modbus 区名 + (base + 点序)，并做区域/类型
// 自洽检查。运行期再查一次，是因为 Conn 可能被直接用不同点位调用（测试、
// 未来的动态点表），不能只依赖 Open 时的那次校验。
func translateRef(table map[string]areaSpec, p driver.PointRef) (driver.PointRef, error) {
	spec, ok := Lookup(table, p.Address.Area)
	if !ok {
		return p, fmt.Errorf("megmeet: 未定义的区 %q（点位 %s）；请在设备 labels.areas 中声明 "+
			"（name=holding|input|coil|discrete:base[:octal]）", p.Address.Area, p.ID)
	}
	if err := checkType(spec, p.Address, p.DataType); err != nil {
		return p, fmt.Errorf("megmeet: 点位 %s: %w", p.ID, err)
	}
	off := spec.Base + p.Address.Offset
	if off > 65535 {
		return p, fmt.Errorf("megmeet: 点位 %s 的 Modbus 索引溢出（base %d + offset %d > 65535）",
			p.ID, spec.Base, p.Address.Offset)
	}
	np := p
	np.Address.Area = string(spec.Area)
	np.Address.Offset = off
	return np, nil
}
