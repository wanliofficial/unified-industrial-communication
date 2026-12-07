// Package modbusprofile 的驱动主体：把「厂商软元件区 → Modbus 四区」的翻译委托给
// 内层 modbus 栈，本身只做翻译与类型校验。见 area.go 的包注释。
package modbusprofile

import (
	"context"
	"fmt"
	"strings"

	"uic/internal/driver"
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/model"
)

// Driver 是一个「厂商区名 → Modbus」配置式主站驱动的共享实现。
//
// 它不是某个具体厂商：具体厂商（麦格米特、安川 MEMOBUS …）在自己的包里用
// New(Options{...}) 构造一个 Driver，把厂商可识别的区名集合（Aliases）、展示用
// Meta、以及 TCP/串口注入点交给它。厂商专属信息只有这些；真正的编解码、事务、
// 批读、异常分类全部委托 internal/driver/modbus。
//
// 之所以抽这一层：麦格米特与安川 MEMOBUS 的「厂商区→Modbus 四区 + 基准偏移」机制
// 完全同构，复制两份 200 行的翻译/校验代码只会让后续的 bug 修两遍、还容易漂移。
type Driver struct {
	prefix  string             // 区名/错误文案用的厂商名（"megmeet" / "yaskawa"）
	aliases map[string]bool    // 该厂商可被 labels.areas 赋义的区名集合
	meta    driver.Meta        // 厂商自定的对外能力声明
	dial    mbdrv.Dialer       // TCP 内层注入（nil 用真实拨号）
	serial  mbdrv.SerialOpener // 串口内层注入（nil 用真实打开）
}

// Options 构造一个共享 Driver 的可选参数。除 Aliases 外都可省略。
type Options struct {
	// Prefix 厂商名，仅用于错误文案与默认 ID；缺省视为 "modbusprofile"。
	Prefix string
	// Aliases 该厂商可被 labels.areas 赋义的区名集合（四个标准 Modbus 区恒等映射，
	// 不在此列）。必须非空才有厂商区可用。
	Aliases map[string]bool
	// Meta 厂商自定的能力声明（ID/Name/ConfigFields/PointFields 等）。
	Meta driver.Meta
	// Dial TCP 链路注入点（测试用）；nil 表示用真实拨号。
	Dial mbdrv.Dialer
	// Serial 串口打开注入点（测试用）；nil 表示用真实打开。
	Serial mbdrv.SerialOpener
}

// New 返回一个配置式厂商驱动。
func New(opts Options) *Driver {
	if opts.Prefix == "" {
		opts.Prefix = "modbusprofile"
	}
	return &Driver{prefix: opts.Prefix, aliases: opts.Aliases, meta: opts.Meta, dial: opts.Dial, serial: opts.Serial}
}

// Meta 返回厂商自定的能力声明。
func (d *Driver) Meta() driver.Meta { return d.meta }

// Conn 是一个已拨号的厂商配置式连接。Read/Write/Close 全部委托给内层 modbus 连接，
// 只在读写前把厂商区名翻译成 Modbus 区 + base。
type Conn struct {
	inner driver.Conn
	table map[string]AreaSpec // 本连接的厂商区表（Open 时解析）
}

// Open 解析 labels.areas、校验点位，然后委托内层 modbus 驱动拨号并包一层翻译连接。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	// 1. 解析区表（空表合法：只用标准 Modbus 区）。
	table, err := ParseAreaTable(d.prefix, cfg.Device.Labels["areas"], d.aliases)
	if err != nil {
		return nil, err
	}
	// 2. 校验点位（在拨号前做，见 checkPoints 的注释）。
	if err := d.checkPoints(cfg.Device.Points, table); err != nil {
		return nil, err
	}
	// 3. 拨号内层。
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

// openInner 按传输类型与串口编码挑一个内层 Modbus 驱动。传输/编码错误在拨号前给出，
// 与链路不可达区分开。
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
			return nil, fmt.Errorf("%s: 未知串口编码 encoding=%q（支持 rtu|ascii）", d.prefix, enc)
		}
	default:
		return nil, fmt.Errorf("%s: 不支持的传输 %q（支持 tcp|serial）", d.prefix, t.Kind)
	}
}

// Read 把每个 span 的点位区名翻译成 Modbus 区后委托内层读取。翻译失败整轮报错：
// 这类失败是配置/映射错误（不可达时重试无意义），与可恢复的网络错误区分开。
func (c *Conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	translated, err := SpanTranslate(c.table, spans)
	if err != nil {
		return nil, err
	}
	return c.inner.Read(ctx, translated)
}

// Write 同样先翻译再委托。写请求按点翻译，任一失败即整轮失败。
func (c *Conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	translated, err := ReqTranslate(c.table, reqs)
	if err != nil {
		return nil, err
	}
	return c.inner.Write(ctx, translated)
}

// Probe 透传内层。
func (c *Conn) Probe(ctx context.Context) error { return c.inner.Probe(ctx) }

// Close 透传内层。
func (c *Conn) Close() error { return c.inner.Close() }

// checkPoints 在拨号前逐点校验类型与地址形态，给出可操作的装配期错误。
//
// 为什么在拨号前做：把「配置错」和「链路不可达」两类失败彻底分开——前者必须让用户
// 立刻改点表，后者才谈得上重试与超时。若放到第一帧才发现，用户会误以为是网络问题。
//
// 只校验启用点：未启用的点不参与读写，不该阻断装配。区名是否定义 + 区目标与数据类型
// 是否自洽都交给 checkType（与读/写翻译路径共用同一裁决，保证 Open 期与运行期一致）。
func (d *Driver) checkPoints(points []model.Point, table map[string]AreaSpec) error {
	for _, p := range points {
		if !p.Enabled {
			continue
		}
		if p.Address.Kind != model.AddressRegister {
			return driver.E(driver.ErrAddress, "point", p.ID,
				fmt.Sprintf("点表 address kind=%s area=%s 非法：本驱动只接受 register（reg[N]）寻址",
					p.Address.Kind, p.Address.Area), false, nil)
		}
		spec, ok := Lookup(table, p.Address.Area)
		if !ok {
			return driver.E(driver.ErrAddress, "point", p.ID,
				fmt.Sprintf("点表 area=%q 在 labels.areas 未定义：声明该区（见 device.labels.areas）或改用标准 Modbus 区名",
					p.Address.Area), false, nil)
		}
		if err := checkType(spec, p.Address, p.DataType); err != nil {
			return driver.E(driver.ErrAddress, "point", p.ID, err.Error(), false, nil)
		}
	}
	return nil
}

// checkType 校验「区目标」与数据类型是否自洽，供 Open 期校验与读/写翻译共用：
//   - 位区（coil/discrete）只能承载 bool；数值点位会让内层 Modbus 把 1 个线圈当成
//     16 位字，语义不明。位区上的 bool 无论 address.bit 写没写都按点寻址（忽略 bit）。
//   - 字区（holding/input）上的 bool 必须带位号（读整字取位）；不带位号的 bool 会被
//     内层拒绝，但在这里报错能指出是哪个点位。
func checkType(spec AreaSpec, addr model.Address, dt model.DataType) error {
	if spec.IsBits() {
		if dt != model.TypeBool {
			return fmt.Errorf("位区 %s（%s）只能承载布尔量，但 dataType=%s",
				addr.Area, spec.Area, dt)
		}
		return nil
	}
	if dt == model.TypeBool && addr.Bit < 0 {
		return fmt.Errorf("字区 %s 映射到 %s，bool 点位必须给位号（如 %s:%d.0，读整字取位）",
			addr.Area, spec.Area, addr.Area, addr.Offset)
	}
	return nil
}

// SpanTranslate 把一批读点位的厂商区名换成 Modbus 四区名并叠加 base。
// 任一点位出错（未知区、字区 bool 缺位号、位区数值、索引溢出）都返回错误，整批不部分执行。
func SpanTranslate(table map[string]AreaSpec, spans []driver.ReadSpan) ([]driver.ReadSpan, error) {
	out := make([]driver.ReadSpan, len(spans))
	for i, sp := range spans {
		pts := make([]driver.PointRef, len(sp.Points))
		for j, p := range sp.Points {
			np, err := translateRef(table, p)
			if err != nil {
				return nil, err
			}
			pts[j] = np
		}
		out[i] = driver.ReadSpan{ID: sp.ID, Points: pts}
	}
	return out, nil
}

// ReqTranslate 把一批写请求的厂商区名换成 Modbus 四区名并叠加 base。
func ReqTranslate(table map[string]AreaSpec, reqs []driver.WriteRequest) ([]driver.WriteRequest, error) {
	out := make([]driver.WriteRequest, len(reqs))
	for i, r := range reqs {
		np, err := translateRef(table, driver.PointRef{ID: r.PointID, Address: r.Address, DataType: r.DataType})
		if err != nil {
			return nil, err
		}
		out[i] = driver.WriteRequest{PointID: r.PointID, Address: np.Address, DataType: r.DataType, Value: r.Value}
	}
	return out, nil
}

// translateRef 把单个点位的厂商区名换成 Modbus 四区名并叠加 base。
func translateRef(table map[string]AreaSpec, p driver.PointRef) (driver.PointRef, error) {
	// 先解析区名到目标 Modbus 区：厂商区名（d/m/...）能否落到字区/位区只有 labels.areas
	// 知道，所以类型校验必须基于解析后的 spec，而不是原始厂商区名。
	spec, ok := Lookup(table, p.Address.Area)
	if !ok {
		return p, driver.E(driver.ErrAddress, "point", p.ID,
			fmt.Sprintf("区 %q 在 labels.areas 未定义（或该厂商点表未声明此前缀）", p.Address.Area), false, nil)
	}
	if err := checkType(spec, p.Address, p.DataType); err != nil {
		return p, driver.E(driver.ErrAddress, "point", p.ID, err.Error(), false, nil)
	}
	// 索引溢出：Modbus 寄存器/线圈索引是 16 位的，base+offset 必须落在 0..65535。
	idx := spec.Base + p.Address.Offset
	if idx > 65535 {
		return p, driver.E(driver.ErrAddress, "point", p.ID,
			fmt.Sprintf("点表 0x%04x %s 地址越界（Modbus 索引 = base+offset 须 ≤ 65535）",
				idx, p.Address.Area), false, nil)
	}
	// 用 Modbus 规范区名覆盖：内层 modbus 驱动只认四个标准区名。
	np := p
	np.Address = model.Address{
		Kind: p.Address.Kind, Area: string(spec.Area),
		Offset: idx, Length: p.Address.Length, Bit: p.Address.Bit,
	}
	return np, nil
}

// isBitArea 已并入 spec.IsBits()/IsWord()：厂商区名能否落到字区/位区由 labels.areas
// 决定，translateRef 先 Lookup 拿到 spec 再据其目标区种类裁决，故无需对原始区名做静态判断。
