// Package keyence 实现基恩士（KEYENCE）KV 系列**上位链路**（Host Link /
// 上位リンク）的主站驱动。
//
// 分层与其它驱动一致：Meta（能力声明）→ conn（事务/错误分类）→
// codec/keyence（纯函数编解码）→ link（串口或串口服务器 TCP 透传）。
//
// 几条刻意的边界：
//
//  1. **值一律以「原始位模式」读写，再由点位类型解释。** 上位链路的数据
//     格式（.U/.S/.H/.D/.L/位）决定的是**线上字符串怎么写**，不是点位的
//     语义。驱动统一按「16 位读 .H、32 位读 .D、64 位读 2 个 .D」取原始位
//     模式，再按点位类型（uint16/int16/uint32/int32/float32/…）解释。这样
//     「同一个 DM 字，有人当 int16、有人当 uint16」不会因为格式选错而死
//     死钉在一种解释上；.H/.D 也避免了有符号十进制在小数点/边界上的歧义。
//     32 位 `.D` 由 PLC 内部完成两个字的高低拼装，驱动不再自己拼字，从
//     根上绕开了「字序 ABCD/CDAB」的争议；64 位读 2 个 .D（低地址为低
//     32 位，这是 KV 的原生序）再拼 8 字节，标注为「codec 自洽」。
//
//  2. **继电器只做布尔量，字区只做数值。** R/MR/LR/CR/B/VB 是位元件：布尔
//     量按位读写（单点 RD 或强制置位/复位 ST/RS）。DM/W/EM… 是字元件：数
//     值量按字读写。位元件上的数值、字元件上的布尔写都明确拒绝——前者
//     不在已核实的命令文法里，后者没有原子位写（读字改位再写回是一次非
//     原子写，会让邻位被覆盖）。字元件上的布尔读是允许的（读字取位）。
//
//  3. **不做多落点（RS-485 多站）站号寻址。** 上位链路帧内不带站号，一台
//     PLC 一条链路。同一根 485 上挂多台 KV 时，靠物理口分开，不靠帧内地址。
//
// 地址约定：`kind=register`，`area` 是区名（`dm`/`r`/`mr`/`t`/`c`/…），
// `offset`：继电器区是**通道号**、其余区是**编号**；`bit` 仅字区上的布尔
// 点位（以及继电器区按位访问）使用（0..15）。
package keyence

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"uic/internal/codec/keyence"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

// defaultTCPPort 是上位链路 TCP 透传端口。手册与厂商资料一致给出 **8501**
// （不是 8500）；8500 是旧型号的另一套协议，选错族命令全错。
const defaultTCPPort = "8501"

// defaultGap 是帧间静默。ASCII 帧在 9600bps 下一个字符约 1.1ms；一条 30
// 字符的命令约 33ms。帧之间留 10ms 覆盖 USB 转 485 适配器的收发切换。
const defaultGap = 10 * time.Millisecond

// defaultBaud 是 KV 编程口/上位链路口出厂常见的 9600。
const defaultBaud = 9600

// Driver 是 KV 上位链路主站驱动。
type Driver struct {
	serial serialport.Opener
}

// New 返回使用真实串口的驱动。
func New() *Driver { return &Driver{} }

// NewWithSerial 返回注入串口实现的驱动（测试用）。
func NewWithSerial(o serialport.Opener) *Driver { return &Driver{serial: o} }

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "keyence",
		Name:         "基恩士 KV 系列（上位链路）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"serial", "tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:      driver.CapSupported,
			Write:     driver.CapSupported,
			Subscribe: driver.CapUnsupported,
			Browse:    driver.CapUnsupported,
			Discovery: driver.CapUnsupported,
			// 一次请求可覆盖连续的一段（16 位 256 点、32 位 128 点），规划层
			// 合并后的 span 会被驱动再切到合法长度，因此是「支持」。
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapSupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "串口承载时必填；TCP 承载留空"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: defaultBaud, Scope: "channel",
				Help: "必须与 PLC 的上位链路通讯设置一致"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 8, Scope: "channel",
				Help: "上位链路通常 8 数据位"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "none", Scope: "channel",
				Enum: []string{"none", "even", "odd"},
				Help: "上位链路通常无校验；须与 PLC 设置一致"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel",
				Help: "上位链路通常 1 停止位"},
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:8501",
				Help:        "串口服务器/以太网单元的 host:port；省略端口时用 8501"},
			{Name: "labels.options", Label: "扩展选项", Type: "string", Scope: "device",
				Placeholder: "gap=10ms,handshake=true",
				Help:        "逗号分隔：gap=<时长> 覆盖帧间静默；handshake=true/false 控制是否发握手 CR"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address", Label: "地址", Type: "string", Required: true, Scope: "point",
				Placeholder: "dm:200 或 r:1.0",
				Help:        "区名:偏移[.位号]。继电器区 r/mr/lr/cr 的偏移是通道、位号 0..15；字区 dm/w/em/t/c 的偏移是编号。字区布尔量写 dm:200.3"},
		},
		Description: "基恩士 KV 系列 PLC 的上位链路主站。" +
			"ASCII 文本：命令尾 CR、应答尾 CR LF；RDS/WRS 连续读写，" +
			"ST/RS 强制置位复位；数据格式 .U/.S/.H/.D/.L 定宽。",
	}
}

// Options 是设备级可调参数。
type Options struct {
	// Gap 覆盖帧间静默。
	Gap time.Duration
	// Handshake 控制在 Open 后是否发握手 CR（→ CC）。
	//
	// 上位链路要求「先握手再发业务命令」，未握手时 PLC 回 E1。但有的透传
	// 网关/旧固件对握手帧不回应，此时把 Handshake 关掉、直接发业务命令。
	Handshake bool
}

// Open 建链、可选握手。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	devID := cfg.Device.ID
	opt, err := parseOptions(cfg.Device)
	if err != nil {
		return nil, err
	}
	l, err := link.Open(ctx, link.Options{
		Proto:       "keyence",
		DefaultPort: defaultTCPPort,
		Opener:      d.serial,
	}, cfg.Channel.Transport, cfg.Channel.EffectiveTimeout(), devID)
	if err != nil {
		return nil, err
	}
	c := &conn{
		cfg:     cfg,
		link:    l,
		opt:     opt,
		devID:   devID,
		timeout: cfg.Device.Timeout.Duration(),
	}
	if opt.Handshake {
		if err := c.handshake(ctx); err != nil {
			_ = l.Close()
			return nil, err
		}
	}
	return c, nil
}

// parseOptions 解析 device.labels["options"]。非法值/缺值/未知项都报错。
func parseOptions(dev model.Device) (Options, error) {
	opt := Options{Gap: defaultGap, Handshake: true}
	raw := dev.Labels["options"]
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, val, hasVal := strings.Cut(part, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		switch key {
		case "gap":
			if !hasVal {
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
					"options.gap 需要 =时长（如 10ms）", false, nil)
			}
			d, err := time.ParseDuration(val)
			if err != nil || d < 0 || d > time.Second {
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
					fmt.Sprintf("options.gap %q 必须是 0..1s 的时长", val), false, nil)
			}
			opt.Gap = d
		case "handshake":
			if !hasVal {
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
					"options.handshake 需要 =true/false", false, nil)
			}
			opt.Handshake = strings.EqualFold(val, "true") || val == "1"
		default:
			return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
				fmt.Sprintf("未知的 options 项 %q（支持 gap、handshake）", key), false, nil)
		}
	}
	return opt, nil
}

// ---------------------------------------------------------------------------
// 连接
// ---------------------------------------------------------------------------

type conn struct {
	cfg     driver.OpenConfig
	link    link.Link
	opt     Options
	devID   string
	timeout time.Duration

	mu     sync.Mutex
	closed bool
}

func (c *conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	return c.link.Close()
}

// handshake 发 `CR`，校验应答为 `CC`。
func (c *conn) handshake(ctx context.Context) error {
	resp, err := c.exchange(ctx, keyence.BuildConnect(), "connect")
	if err != nil {
		return err
	}
	if strings.TrimSpace(resp.Data) != keyence.ConnectOK {
		return driver.E(driver.ErrProtocol, "connect", c.devID,
			fmt.Sprintf("handshake reply %q, want %q", strings.TrimSpace(resp.Data), keyence.ConnectOK), false, nil)
	}
	return nil
}

// Probe 读一个数据寄存器，验证链路。
//
// 用 DM0：DM 是最基础的字区，出厂配置里一定存在；用位区会把「继电器编号
// 从 0 还是从 1 开始」这类型号差异混进探活结果。
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.devID, "connection closed", false, nil)
	}
	area, ok := keyence.Lookup("dm")
	if !ok {
		return driver.E(driver.ErrInternal, "probe", c.devID, "area dm missing", false, nil)
	}
	_, err := c.readValues(ctx, area, 0, -1, keyence.FormatU, 1, "probe")
	return err
}

// ---------------------------------------------------------------------------
// 读
// ---------------------------------------------------------------------------

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	if len(spans) == 0 {
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "read", c.devID, "connection closed", false, nil)
	}

	var out []driver.RawSample
	var firstErr error
	goodSamples := 0
	var firstSampleErr error
	countGood := func(samples []driver.RawSample) {
		for _, s := range samples {
			if s.Err == nil && (s.Quality == model.QualityGood || s.Quality == "") {
				goodSamples++
				continue
			}
			if firstSampleErr != nil {
				continue
			}
			firstSampleErr = s.Err
			if firstSampleErr == nil {
				firstSampleErr = driver.E(driver.ErrProtocol, "read", c.devID,
					fmt.Sprintf("point %s came back with quality %q but no error", s.PointID, s.Quality),
					false, nil)
			}
		}
	}
	markFailed := func(span driver.ReadSpan, err error) {
		seen := make(map[string]bool, len(out))
		for _, s := range out {
			seen[s.PointID] = true
		}
		for _, p := range span.Points {
			if seen[p.ID] {
				continue
			}
			out = append(out, driver.RawSample{PointID: p.ID, Quality: qualityOf(err), Err: err})
			if firstSampleErr == nil {
				firstSampleErr = err
			}
		}
	}
	markRemaining := func(i int, err error) {
		for _, span := range spans[i:] {
			markFailed(span, err)
		}
	}
	for i, span := range spans {
		if err := ctx.Err(); err != nil {
			linkErr := driver.E(driver.ErrTimeout, "read", c.devID, "context done", true, err)
			if firstErr == nil {
				firstErr = linkErr
			}
			markRemaining(i, linkErr)
			break
		}
		samples, err := c.readSpan(ctx, span)
		countGood(samples)
		out = append(out, samples...)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			markFailed(span, err)
			if driver.IsLinkFailure(err) {
				markRemaining(i+1, err)
				break
			}
			continue
		}
	}
	if goodSamples == 0 && firstSampleErr == nil {
		firstSampleErr = firstErr
	}
	return out, driver.PartialReadError(goodSamples, firstSampleErr)
}

// readSpan 读取一个 span。继电器区的布尔量走位格式，其余走字格式。
func (c *conn) readSpan(ctx context.Context, span driver.ReadSpan) ([]driver.RawSample, error) {
	if len(span.Points) == 0 {
		return nil, nil
	}
	area, err := c.areaOf(span.Points[0])
	if err != nil {
		return nil, err
	}
	for _, p := range span.Points {
		a, err := c.areaOf(p)
		if err != nil {
			return nil, err
		}
		if a.Key != area.Key {
			return nil, driver.E(driver.ErrInternal, "read", c.devID,
				fmt.Sprintf("span mixes areas %q and %q", area.Key, a.Key), false, nil)
		}
	}

	if area.Kind == keyence.KindBit {
		return c.readRelaySpan(ctx, area, span.Points)
	}
	return c.readWordSpan(ctx, area, span.Points)
}

// readRelaySpan 读继电器区的布尔量（位格式）。
//
// 继电器区是「通道×100+位号」的平面编号：R100 = 通道 1 位 0、R1015 = 通道
// 10 位 15。因此位号 0..15 在平面编号上并非连续整数（R1015 之后的平面编号
// 1100 是通道 11 位 0），连续段必须按平面编号切分。位元件上的数值点位明确
// 拒绝（不在已核实的命令文法里）。
func (c *conn) readRelaySpan(ctx context.Context, area keyence.Area, points []driver.PointRef) ([]driver.RawSample, error) {
	out := make([]driver.RawSample, 0, len(points))
	valid := make([]driver.PointRef, 0, len(points))
	for _, p := range points {
		if p.DataType != model.TypeBool {
			out = append(out, errSample(p.ID, driver.E(driver.ErrUnsupported, "read", c.devID,
				fmt.Sprintf("point %s: %s is a relay (bit) area; only bool points are supported "+
					"(use a word area for numeric values)", p.ID, area.Key), false, nil)))
			continue
		}
		if p.Address.Bit < 0 || p.Address.Bit > 15 {
			out = append(out, errSample(p.ID, driver.E(driver.ErrAddress, "read", c.devID,
				fmt.Sprintf("point %s: relay %s needs address.bit 0..15, got %d",
					p.ID, area.Key, p.Address.Bit), false, nil)))
			continue
		}
		valid = append(valid, p)
	}
	sort.SliceStable(valid, func(i, j int) bool {
		return relayFlat(valid[i]) < relayFlat(valid[j])
	})

	var firstErr error
	for i := 0; i < len(valid); {
		j := i + 1
		for j < len(valid) && relayFlat(valid[j]) == relayFlat(valid[j-1])+1 {
			j++
		}
		run := valid[i:j]
		i = j
		for k := 0; k < len(run); k += keyence.MaxBits {
			end := k + keyence.MaxBits
			if end > len(run) {
				end = len(run)
			}
			chunk := run[k:end]
			startFlat := relayFlat(chunk[0])
			count := len(chunk)
			startCh, startBit := startFlat/100, startFlat%100
			vals, err := c.readValues(ctx, area, startCh, startBit, keyence.FormatNone, count, "read")
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				for _, p := range chunk {
					out = append(out, errSample(p.ID, err))
				}
				if driver.IsLinkFailure(err) {
					return out, firstErr
				}
				continue
			}
			for _, p := range chunk {
				idx := relayFlat(p) - startFlat
				out = append(out, driver.RawSample{
					PointID: p.ID,
					Value:   model.BoolValue(vals[idx] != 0),
					Quality: model.QualityGood,
				})
			}
		}
	}
	return out, firstErr
}

// readWordSpan 读字元件的数值点位与布尔点位。
//
// 数值按宽度分三档：16 位读 .H、32 位读 .D、64 位读 2 个 .D。布尔点位读
// .H 后取位。同档内按「连续字地址」切成若干段，每段不超过格式上限。
func (c *conn) readWordSpan(ctx context.Context, area keyence.Area, points []driver.PointRef) ([]driver.RawSample, error) {
	var out []driver.RawSample
	var boolPts []driver.PointRef
	var wide [3][]wordItem // 0:16 位 1:32 位 2:64 位

	for _, p := range points {
		if p.Address.Offset < 0 {
			out = append(out, errSample(p.ID, driver.E(driver.ErrAddress, "read", c.devID,
				fmt.Sprintf("point %s: negative address %d", p.ID, p.Address.Offset), false, nil)))
			continue
		}
		if p.DataType == model.TypeBool {
			if p.Address.Bit < 0 || p.Address.Bit > 15 {
				out = append(out, errSample(p.ID, driver.E(driver.ErrAddress, "read", c.devID,
					fmt.Sprintf("point %s: bool point on %s needs address.bit 0..15, got %d",
						p.ID, area.Key, p.Address.Bit), false, nil)))
				continue
			}
			boolPts = append(boolPts, p)
			continue
		}
		class, ok := widthClass(p.DataType)
		if !ok {
			out = append(out, errSample(p.ID, driver.E(driver.ErrUnsupported, "read", c.devID,
				fmt.Sprintf("point %s: data type %q has no host-link mapping", p.ID, p.DataType), false, nil)))
			continue
		}
		wide[class] = append(wide[class], wordItem{p: p, off: p.Address.Offset})
	}

	var firstErr error
	record := func(s driver.RawSample, err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
		out = append(out, s)
	}
	if len(boolPts) > 0 {
		s, err := c.readBoolWords(ctx, area, boolPts)
		for _, x := range s {
			record(x, nil)
		}
		if err != nil {
			record(driver.RawSample{}, err)
			if driver.IsLinkFailure(err) {
				return out, firstErr
			}
		}
	}
	for class, items := range wide {
		if len(items) == 0 {
			continue
		}
		s, err := c.readNumeric(ctx, area, items, class)
		for _, x := range s {
			record(x, nil)
		}
		if err != nil {
			record(driver.RawSample{}, err)
			if driver.IsLinkFailure(err) {
				return out, firstErr
			}
		}
	}
	return out, firstErr
}

// readBoolWords 读字区上的布尔点位（读 .H 后取位）。
func (c *conn) readBoolWords(ctx context.Context, area keyence.Area, points []driver.PointRef) ([]driver.RawSample, error) {
	out := make([]driver.RawSample, 0, len(points))
	// 按字地址去重：同一个字上的多个布尔点共读一次。
	byWord := map[int][]driver.PointRef{}
	for _, p := range points {
		byWord[p.Address.Offset] = append(byWord[p.Address.Offset], p)
	}
	offs := make([]int, 0, len(byWord))
	for off := range byWord {
		offs = append(offs, off)
	}
	sort.Ints(offs)

	var firstErr error
	for i := 0; i < len(offs); {
		j := i + 1
		for j < len(offs) && offs[j] == offs[j-1]+1 {
			j++
		}
		run := offs[i:j]
		i = j
		for k := 0; k < len(run); k += 256 {
			end := k + 256
			if end > len(run) {
				end = len(run)
			}
			chunk := run[k:end]
			start := chunk[0]
			vals, err := c.readValues(ctx, area, start, -1, keyence.FormatH, len(chunk), "read")
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				for _, off := range chunk {
					for _, p := range byWord[off] {
						out = append(out, errSample(p.ID, err))
					}
				}
				if driver.IsLinkFailure(err) {
					return out, firstErr
				}
				continue
			}
			for _, off := range chunk {
				w := uint16(vals[off-start])
				for _, p := range byWord[off] {
					out = append(out, driver.RawSample{
						PointID: p.ID,
						Value:   model.BoolValue(w&(1<<uint(p.Address.Bit)) != 0),
						Quality: model.QualityGood,
					})
				}
			}
		}
	}
	return out, firstErr
}

// readNumeric 读一档宽度的数值点位。class：0=16 位(.H)、1=32 位(.D)、2=64 位(2×.D)。
func (c *conn) readNumeric(ctx context.Context, area keyence.Area, items []wordItem, class int) ([]driver.RawSample, error) {
	step := 1 << uint(class) // 每个值占的字数：1/2/4
	sort.SliceStable(items, func(i, j int) bool { return items[i].off < items[j].off })

	out := make([]driver.RawSample, 0, len(items))
	var firstErr error
	for i := 0; i < len(items); {
		j := i + 1
		for j < len(items) && items[j].off == items[j-1].off+step {
			j++
		}
		run := items[i:j]
		i = j
		// 一次最多读 128 个值（32 位格式上限）；16 位可更多，但按 128 统一切。
		for k := 0; k < len(run); k += 128 {
			end := k + 128
			if end > len(run) {
				end = len(run)
			}
			chunk := run[k:end]
			s, err := c.readNumericChunk(ctx, area, chunk, class)
			out = append(out, s...)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				if driver.IsLinkFailure(err) {
					return out, firstErr
				}
			}
		}
	}
	return out, firstErr
}

// readNumericChunk 读一段连续同档点位。chunk 内相邻点位地址差恰好 step，
// 因此可以用一次连续读覆盖全部点位。
func (c *conn) readNumericChunk(ctx context.Context, area keyence.Area, chunk []wordItem, class int) ([]driver.RawSample, error) {
	start := chunk[0].off
	step := 1 << uint(class)
	// 32/64 位用 .D：一个 .D = 一个 32 位值；64 位需要 2 倍。
	f := keyence.FormatH
	count := len(chunk)
	if class >= 1 {
		f = keyence.FormatD
		if class == 2 {
			count = len(chunk) * 2
		}
	}
	vals, err := c.readValues(ctx, area, start, -1, f, count, "read")
	if err != nil {
		s := make([]driver.RawSample, len(chunk))
		for i, it := range chunk {
			s[i] = errSample(it.p.ID, err)
		}
		return s, err
	}
	out := make([]driver.RawSample, 0, len(chunk))
	for _, it := range chunk {
		off := (it.off - start) / step
		var raw []byte
		switch class {
		case 0:
			raw = []byte{byte(uint16(vals[off]) >> 8), byte(uint16(vals[off]))}
		case 1:
			u := uint32(vals[off])
			raw = []byte{byte(u >> 24), byte(u >> 16), byte(u >> 8), byte(u)}
		case 2:
			// 低地址为低 32 位（KV 原生序）：先 lo 再 hi，拼成大端 8 字节。
			lo := uint32(vals[2*off])
			hi := uint32(vals[2*off+1])
			raw = []byte{
				byte(hi >> 24), byte(hi >> 16), byte(hi >> 8), byte(hi),
				byte(lo >> 24), byte(lo >> 16), byte(lo >> 8), byte(lo),
			}
		}
		v, derr := value.Decode(raw, it.p.DataType, it.p.ByteOrder)
		if derr != nil {
			out = append(out, errSample(it.p.ID, driver.E(driver.ErrProtocol, "decode", it.p.ID, derr.Error(), false, derr)))
			continue
		}
		out = append(out, driver.RawSample{PointID: it.p.ID, Value: v, Quality: model.QualityGood})
	}
	return out, nil
}

// readValues 读 count 个值（单次连续读），返回按地址顺序的解码整数值。
func (c *conn) readValues(ctx context.Context, area keyence.Area, off, bit int, f keyence.Format, count int, op string) ([]int64, error) {
	frame, err := keyence.BuildReadSeries(area, off, bit, f, count)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, op, c.devID, err.Error(), false, err)
	}
	resp, err := c.exchange(ctx, frame, op)
	if err != nil {
		return nil, err
	}
	vals, derr := keyence.DecodeValues(f, resp.Data)
	if derr != nil {
		return nil, driver.E(driver.ErrProtocol, op, c.devID, derr.Error(), true, derr)
	}
	if len(vals) != count {
		return nil, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("response carries %d values, request asked for %d（format %q）",
				len(vals), count, string(f)), true, nil)
	}
	return vals, nil
}

// ---------------------------------------------------------------------------
// 写
// ---------------------------------------------------------------------------

func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "write", c.devID, "connection closed", false, nil)
	}

	results := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for _, req := range reqs {
		if err := ctx.Err(); err != nil {
			err = driver.E(driver.ErrTimeout, "write", c.devID, "context done", true, err)
			results = append(results, writeFail(req, err))
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		res, err := c.writeOne(ctx, req)
		results = append(results, res)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return results, firstErr
}

func (c *conn) writeOne(ctx context.Context, req driver.WriteRequest) (driver.WriteResult, error) {
	area, err := c.areaOfRef(req)
	if err != nil {
		return writeFail(req, err), err
	}
	if req.DataType == model.TypeBool {
		return c.writeBit(ctx, req, area)
	}
	if area.Kind == keyence.KindBit {
		err := driver.E(driver.ErrUnsupported, "write", c.devID,
			fmt.Sprintf("%s is a relay (bit) area; numeric writes are not supported "+
				"(declare the point as bool, or use a word area)", area.Key), false, nil)
		return writeFail(req, err), err
	}
	return c.writeWords(ctx, req, area)
}

// writeBit 写一个继电器布尔量。
//
// 继电器区：单点用 ST/RS 强制置位/复位（协议原生的原子位写）。字区上的
// 布尔点位明确拒绝（无原子位写）。
func (c *conn) writeBit(ctx context.Context, req driver.WriteRequest, area keyence.Area) (driver.WriteResult, error) {
	if area.Kind != keyence.KindBit {
		err := driver.E(driver.ErrUnsupported, "write", c.devID,
			fmt.Sprintf("%s is not a relay area: a bool point on a word area has no atomic write "+
				"in this protocol (declare the point as uint16 and write the whole word)", area.Key),
			false, nil)
		return writeFail(req, err), err
	}
	if req.Address.Bit < 0 || req.Address.Bit > 15 {
		err := driver.E(driver.ErrAddress, "write", c.devID,
			fmt.Sprintf("relay %s needs address.bit 0..15, got %d", area.Key, req.Address.Bit), false, nil)
		return writeFail(req, err), err
	}
	var frame []byte
	var err error
	if req.Value.Bool {
		frame, err = keyence.BuildForceSet(area, req.Address.Offset, req.Address.Bit)
	} else {
		frame, err = keyence.BuildForceReset(area, req.Address.Offset, req.Address.Bit)
	}
	if err != nil {
		err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}
	if _, err := c.exchange(ctx, frame, "write"); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// writeWords 写字元件的数值点位。
func (c *conn) writeWords(ctx context.Context, req driver.WriteRequest, area keyence.Area) (driver.WriteResult, error) {
	class, ok := widthClass(req.DataType)
	if !ok {
		err := driver.E(driver.ErrUnsupported, "write", c.devID,
			fmt.Sprintf("data type %q has no host-link mapping", req.DataType), false, nil)
		return writeFail(req, err), err
	}
	raw, err := value.Encode(req.Value, req.DataType, req.ByteOrder)
	if err != nil {
		if errors.Is(err, value.ErrRange) {
			err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
			return writeFail(req, err), err
		}
		err = driver.E(driver.ErrUnsupported, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}

	var frame []byte
	var berr error
	switch class {
	case 0:
		u := uint16(raw[0])<<8 | uint16(raw[1])
		frame, berr = keyence.BuildWrite(area, req.Address.Offset, -1, keyence.FormatU, int64(u))
	case 1:
		u := uint32(raw[0])<<24 | uint32(raw[1])<<16 | uint32(raw[2])<<8 | uint32(raw[3])
		frame, berr = keyence.BuildWrite(area, req.Address.Offset, -1, keyence.FormatD, int64(u))
	case 2:
		u := uint64(raw[0])<<56 | uint64(raw[1])<<48 | uint64(raw[2])<<40 | uint64(raw[3])<<32 |
			uint64(raw[4])<<24 | uint64(raw[5])<<16 | uint64(raw[6])<<8 | uint64(raw[7])
		lo := int64(uint32(u))
		hi := int64(uint32(u >> 32))
		frame, berr = keyence.BuildWriteSeries(area, req.Address.Offset, -1, keyence.FormatD, []int64{lo, hi})
	}
	if berr != nil {
		berr = driver.E(driver.ErrAddress, "write", c.devID, berr.Error(), false, berr)
		return writeFail(req, berr), berr
	}
	if _, err := c.exchange(ctx, frame, "write"); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// ---------------------------------------------------------------------------
// 事务
// ---------------------------------------------------------------------------

// exchange 发一帧并收一帧，返回已校验的应答。
func (c *conn) exchange(ctx context.Context, frame []byte, op string) (keyence.Response, error) {
	c.link.Lock()
	defer c.link.Unlock()

	if c.opt.Gap > 0 {
		select {
		case <-ctx.Done():
			return keyence.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
		case <-time.After(c.opt.Gap):
		}
	}
	// 顺序：Drain 会把截止时间压到「现在 + 1ms」，必须在它之后再设本次事务
	// 的截止时间，否则会被覆盖成过去时刻。
	_ = c.link.Drain()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	} else {
		_ = c.link.SetDeadline(time.Now().Add(c.deadline()))
	}

	if err := c.link.Write(frame); err != nil {
		return keyence.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "write failed", true, err)
	}

	rd := keyence.NewReader(c.link)
	raw, err := rd.Next()
	if err != nil {
		return keyence.Response{}, c.readError(op, err, ctx)
	}
	resp, err := keyence.ParseResponse(raw)
	if err != nil {
		return keyence.Response{}, c.classify(op, err)
	}
	if !resp.OK {
		return keyence.Response{}, c.classify(op, resp.Err)
	}
	return resp, nil
}

func (c *conn) deadline() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return 3 * time.Second
}

func (c *conn) readError(op string, err error, ctx context.Context) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctxErr)
	}
	if isTimeout(err) {
		return driver.E(driver.ErrTimeout, op, c.devID,
			"no response; check baud/data bits/parity, port number 8501, and whether the PLC is in host-link mode",
			true, err)
	}
	return driver.E(driver.ErrDisconnected, op, c.devID, "read failed", true, err)
}

// classify 把编解码层的错误映射成驱动错误分类。
func (c *conn) classify(op string, err error) error {
	var ec keyence.ErrCode
	if errors.As(err, &ec) {
		switch ec {
		case keyence.ErrDeviceRange, keyence.ErrCommand:
			// 地址越界 / 命令格式错：点表配置问题，重试无用。
			return driver.E(driver.ErrAddress, op, c.devID, ec.Error(), false, err)
		case keyence.ErrWriteProt, keyence.ErrNoProgram, keyence.ErrBody:
			// 写保护 / 程序未登录 / 本体错误：需现场处理，重试无用。
			return driver.E(driver.ErrPermission, op, c.devID, ec.Error(), false, err)
		case keyence.ErrNoComment:
			return driver.E(driver.ErrUnsupported, op, c.devID, ec.Error(), false, err)
		}
		return driver.E(driver.ErrProtocol, op, c.devID, ec.Error(), false, err)
	}
	return driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

func (c *conn) areaOf(p driver.PointRef) (keyence.Area, error) {
	return c.areaOfName("read", p.Address.Area, p.ID)
}

func (c *conn) areaOfRef(req driver.WriteRequest) (keyence.Area, error) {
	return c.areaOfName("write", req.Address.Area, req.PointID)
}

func (c *conn) areaOfName(op, name, pointID string) (keyence.Area, error) {
	area, ok := keyence.Lookup(name)
	if !ok {
		msg := fmt.Sprintf("unknown area %q (supported: %s)",
			name, strings.Join(keyence.Keys(), ", "))
		if pointID != "" {
			msg = fmt.Sprintf("point %s: %s", pointID, msg)
		}
		return keyence.Area{}, driver.E(driver.ErrAddress, op, c.devID, msg, false, nil)
	}
	return area, nil
}

// widthClass 返回数据类型的读写宽度档：0=16 位（.H）、1=32 位（.D）、2=64 位
// （2×.D）。第二个返回值为 false 表示该类型无上位链路映射。
func widthClass(dt model.DataType) (int, bool) {
	switch dt {
	case model.TypeInt16, model.TypeUint16, model.TypeBCD16:
		return 0, true
	case model.TypeInt32, model.TypeUint32, model.TypeFloat32, model.TypeBCD32:
		return 1, true
	case model.TypeInt64, model.TypeUint64, model.TypeFloat64:
		return 2, true
	}
	return 0, false
}

// relayFlat 返回继电器点位的平面编号（通道*100+位）。
func relayFlat(p driver.PointRef) int {
	return p.Address.Offset*100 + p.Address.Bit
}

// wordItem 是一个待读的数值点位及其起始字地址。
type wordItem struct {
	p   driver.PointRef
	off int
}

func errSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: qualityOf(err), Err: err}
}

func writeFail(req driver.WriteRequest, err error) driver.WriteResult {
	return driver.WriteResult{PointID: req.PointID, Quality: qualityOf(err), Err: err}
}

func qualityOf(err error) model.Quality {
	var ec keyence.ErrCode
	if errors.As(err, &ec) {
		switch ec {
		case keyence.ErrDeviceRange, keyence.ErrCommand:
			return model.QualityAddressError
		}
		return model.QualityBad
	}
	switch driver.KindOf(err) {
	case driver.ErrTimeout:
		return model.QualityTimeout
	case driver.ErrAddress, driver.ErrUnsupported:
		return model.QualityAddressError
	case driver.ErrDisconnected:
		return model.QualityCommError
	case driver.ErrPermission:
		return model.QualityBad
	}
	return model.QualityBad
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var t interface{ Timeout() bool }
	if errors.As(err, &t) {
		return t.Timeout()
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout")
}
