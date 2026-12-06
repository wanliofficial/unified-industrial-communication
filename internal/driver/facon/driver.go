// Package facon 实现永宏（FATEK）FBs 系列 FACON 协议的主站驱动。
//
// 分层与其它驱动一致：Meta（能力声明）→ conn（事务/错误分类）→
// codec/facon（纯函数编解码）→ link（串口或串口服务器 TCP 透传）。
//
// 三条刻意的边界：
//
//  1. **位区按「点号」寻址，字区按「字地址」寻址。** FACON 的 X/Y/M/S/T/C
//     是「一个点号一个接点」，命令 44/45 直接按点读写；D/R/RT/RC/F 是 16 位
//     寄存器，命令 46/47 按字地址读写。因此同一个 `offset` 字段在位区是点号、
//     在字区是字号——这不是模糊，而是协议本身的两套地址空间。位区若被声明为
//     数值类型，则 offset 视为「字号」（W 前缀，一个字号 = 16 个连续接点）。
//
//  2. **字区上的布尔点位可读不可写。** 协议没有「数据寄存器第 n 位」的写命令；
//     写它只能读字改位再写回，那是一次非原子写。与其悄悄做，不如让人把点位
//     改成 uint16 并按整字写。
//
//  3. **不做 32 位寄存器（DW/DD/DRT…）的专用文法。** 一个 32 位点位由两个
//     连续的 16 位寄存器承载，宽度由数据类型（float32/uint32）推导。字内
//     字节序经厂商手册 §46 示例核实为**高字节在前**（R12=10A5H 收 "10A5"），
//     多字值默认按大端（ABCD）解释；需要交换的现场显式配置 byteOrder。
//
// 地址约定：`kind=register`，`area` 是区名（`x`/`y`/`m`/`s`/`t`/`c`/
// `d`/`r`/`rt`/`rc`/`f`），`offset` 位区是点号、字区是字号，`bit` 仅字区上的
// 布尔点位使用（0..15）。
package facon

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"uic/internal/codec/facon"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

// defaultTCPPort 是 FACON over TCP（串口服务器透传）的占位端口。
//
// 这不是协议规定：FACON 走 TCP 时只是把同一串字节透传，端口由串口服务器
// 决定，常见 4001/5000/8899。取 5000 只是为了让「host 不带端口」能连上，
// 现场必须按实际配置。
const defaultTCPPort = "5000"

// defaultGap 是帧间静默。ASCII 帧在 9600bps 下一个字符约 1.1ms；80 字符的帧
// 约 90ms。帧**之间**只需给对端留出「发送切回接收」的时间（RS-485 收发器
// 通常 1ms 内完成），取 10ms 覆盖大多数 USB 转 485 适配器，又不会明显拖慢。
const defaultGap = 10 * time.Millisecond

// Driver 是 FACON 主站驱动。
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
		ID:           "facon",
		Name:         "永宏 FBs 系列（FACON）",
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
			// 一次请求可覆盖连续的一段（最多 256 位 / 64 字），规划层合并后
			// 的 span 会被驱动再切到合法长度，因此是「支持」。
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapSupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "串口承载时必填；TCP 承载留空"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 9600, Scope: "channel",
				Help: "FBs 出厂多为 9600；必须与 PLC 的通讯设置一致"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 7, Scope: "channel",
				Help: "FACON 编程口出厂为 7 数据位"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "even", Scope: "channel",
				Enum: []string{"none", "even", "odd"},
				Help: "FACON 编程口出厂为偶校验；改成无校验会「能发不能收」"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 2, Scope: "channel",
				Help: "FACON 编程口出厂为 2 停止位"},
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:5000",
				Help:        "串口服务器透传的 host:port；省略端口时用 5000"},
			{Name: "unitId", Label: "站号", Type: "int", Default: 1, Scope: "device",
				Help: "PLC 站号 1..254，进帧编两位十六进制。同一根线上必须唯一"},
			{Name: "labels.options", Label: "扩展选项", Type: "string", Scope: "device",
				Placeholder: "gap=10ms",
				Help:        "逗号分隔：gap=<时长> 覆盖帧间静默"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address", Label: "地址", Type: "string", Required: true, Scope: "point",
				Placeholder: "m:100 或 d:12",
				Help:        "区名:偏移。位区 x/y/m/s/t/c 的偏移是点号；字区 d/r/rt/rc/f 的偏移是字地址。字区布尔量写 d:12.3"},
		},
		Description: "永宏 FBs 系列 PLC 的 FACON 主站。" +
			"位区走 44/45 按点读写，字区走 46/47 按字读写；STX/ETX 定界，" +
			"侦误值是从 STX 起逐字节累加 mod 256 的 LRC。",
	}
}

// Options 是设备级可调参数。
type Options struct {
	// Gap 覆盖帧间静默。
	Gap time.Duration
}

// Open 建链并校验站号。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	devID := cfg.Device.ID
	st, err := stationOf(cfg.Device)
	if err != nil {
		return nil, err
	}
	opt, err := parseOptions(cfg.Device)
	if err != nil {
		return nil, err
	}
	l, err := link.Open(ctx, link.Options{
		Proto:       "facon",
		DefaultPort: defaultTCPPort,
		Opener:      d.serial,
	}, cfg.Channel.Transport, cfg.Channel.EffectiveTimeout(), devID)
	if err != nil {
		return nil, err
	}
	return &conn{
		cfg:     cfg,
		link:    l,
		station: st,
		opt:     opt,
		devID:   devID,
		timeout: cfg.Device.Timeout.Duration(),
	}, nil
}

// stationOf 读取并校验站号。缺省 1。
func stationOf(dev model.Device) (facon.Station, error) {
	n := dev.UnitID
	if n == 0 {
		n = 1
	}
	st := facon.Station(n)
	if err := st.Validate(); err != nil {
		return 0, driver.E(driver.ErrUnsupported, "open", dev.ID, err.Error(), false, err)
	}
	return st, nil
}

// parseOptions 解析 device.labels["options"]。非法值/缺值/未知项都报错。
func parseOptions(dev model.Device) (Options, error) {
	opt := Options{Gap: defaultGap}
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
		default:
			return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
				fmt.Sprintf("未知的 options 项 %q（支持 gap）", key), false, nil)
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
	station facon.Station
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

// Probe 读一个数据寄存器，验证链路。
//
// 用 D0 而不是别的：46 是最基础的字读命令，D0 在出厂配置里一定存在；用位区
// 会把「接点编号从 0 还是从 1 开始」这类型号差异混进探活结果里。
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.devID, "connection closed", false, nil)
	}
	area, ok := facon.Lookup("d")
	if !ok {
		return driver.E(driver.ErrInternal, "probe", c.devID, "area d missing", false, nil)
	}
	_, err := c.readWords(ctx, area, 0, 1, "probe")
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
	// goodSamples 而不是 goodSpans：一个 span 成功返回不等于其中有点位成功。
	// readSpan 在解码阶段逐点失败时会返回样本兼错误，若只看 span 级 error，
	// 「全员失败」可能被当成成功，熔断与告警永不触发。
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

// readSpan 读取一个 span。位区的布尔点位走 44（按点号），其余走 46（按字号）。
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

	var bitPoints, wordPoints []driver.PointRef
	for _, p := range span.Points {
		if p.DataType == model.TypeBool && area.Kind == facon.KindBit {
			bitPoints = append(bitPoints, p)
		} else {
			wordPoints = append(wordPoints, p)
		}
	}

	var out []driver.RawSample
	var firstErr error
	if len(bitPoints) > 0 {
		s, err := c.readBitSpan(ctx, area, bitPoints)
		out = append(out, s...)
		if err != nil {
			firstErr = err
		}
	}
	if len(wordPoints) > 0 {
		s, err := c.readWordSpan(ctx, area, wordPoints)
		out = append(out, s...)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return out, firstErr
}

// readBitSpan 按点号读位区布尔量（命令 44）。
//
// 先把点位按点号排序，再切成「连续点号」的段，每段最多 MaxBits 点。不连续
// 的点位各自成段，宁可多几次事务也不发一个跨界请求——协议没有「随机点读」，
// 只有连续区间，跨界的空档会把别处的接点一起读回来。
func (c *conn) readBitSpan(ctx context.Context, area facon.Area, points []driver.PointRef) ([]driver.RawSample, error) {
	out := make([]driver.RawSample, 0, len(points))
	valid := make([]driver.PointRef, 0, len(points))
	for _, p := range points {
		if p.Address.Bit >= 0 {
			out = append(out, errSample(p.ID, driver.E(driver.ErrAddress, "read", c.devID,
				fmt.Sprintf("point %s: %s is a point-addressed bit area; use %s:%d, not a bit suffix",
					p.ID, area.Key, area.Key, p.Address.Offset), false, nil)))
			continue
		}
		valid = append(valid, p)
	}
	sort.SliceStable(valid, func(i, j int) bool {
		return valid[i].Address.Offset < valid[j].Address.Offset
	})

	var firstErr error
	for i := 0; i < len(valid); {
		j := i + 1
		for j < len(valid) && valid[j].Address.Offset == valid[j-1].Address.Offset+1 {
			j++
		}
		run := valid[i:j]
		i = j
		for k := 0; k < len(run); k += facon.MaxBits {
			end := k + facon.MaxBits
			if end > len(run) {
				end = len(run)
			}
			chunk := run[k:end]
			start := chunk[0].Address.Offset
			count := len(chunk)
			frame, err := facon.BuildReadBits(c.station, area, start, count)
			if err != nil {
				err = driver.E(driver.ErrAddress, "read", c.devID, err.Error(), false, err)
				if firstErr == nil {
					firstErr = err
				}
				for _, p := range chunk {
					out = append(out, errSample(p.ID, err))
				}
				continue
			}
			resp, err := c.exchange(ctx, frame, "read")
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
			bits, derr := facon.DecodeBits(resp.Data)
			if derr != nil {
				err = driver.E(driver.ErrProtocol, "read", c.devID, derr.Error(), true, derr)
				if firstErr == nil {
					firstErr = err
				}
				for _, p := range chunk {
					out = append(out, errSample(p.ID, err))
				}
				continue
			}
			if len(bits) < count {
				err = driver.E(driver.ErrProtocol, "read", c.devID,
					fmt.Sprintf("response carries %d bits, request asked for %d（%s %d..%d）",
						len(bits), count, area.Key, start, start+count-1), true, nil)
				if firstErr == nil {
					firstErr = err
				}
				for _, p := range chunk {
					out = append(out, errSample(p.ID, err))
				}
				continue
			}
			for _, p := range chunk {
				idx := p.Address.Offset - start
				out = append(out, driver.RawSample{
					PointID: p.ID,
					Value:   model.BoolValue(bits[idx]),
					Quality: model.QualityGood,
				})
			}
		}
	}
	return out, firstErr
}

// readWordSpan 按字地址读连续寄存器（命令 46），再逐点位解码。
//
// 位区的数值点位（命令 46 的 W 前缀）与字区一样按字号处理：一个字号 = 16 个
// 连续接点。字区上的布尔点位读整字后取位。
func (c *conn) readWordSpan(ctx context.Context, area facon.Area, points []driver.PointRef) ([]driver.RawSample, error) {
	type wp struct {
		p     driver.PointRef
		words int
	}
	min := -1
	max := 0
	valid := make([]wp, 0, len(points))
	var out []driver.RawSample
	for _, p := range points {
		if p.Address.Offset < 0 {
			out = append(out, errSample(p.ID, driver.E(driver.ErrAddress, "read", c.devID,
				fmt.Sprintf("point %s: negative word address %d", p.ID, p.Address.Offset), false, nil)))
			continue
		}
		w := pointWords(p)
		valid = append(valid, wp{p: p, words: w})
		if min < 0 || p.Address.Offset < min {
			min = p.Address.Offset
		}
		if e := p.Address.Offset + w - 1; e > max {
			max = e
		}
	}
	if min < 0 {
		return out, nil
	}

	total := make([]byte, (max-min+1)*2)
	nFrames := (max - min + facon.MaxWords) / facon.MaxWords
	frameErr := make([]error, nFrames)
	attempted := make([]bool, nFrames)
	var firstErr error
	for i := 0; i < nFrames; i++ {
		start := min + i*facon.MaxWords
		count := facon.MaxWords
		if start+count-1 > max {
			count = max - start + 1
		}
		attempted[i] = true
		data, err := c.readWords(ctx, area, start, count, "read")
		if err != nil {
			frameErr[i] = err
			if firstErr == nil {
				firstErr = err
			}
			if driver.IsLinkFailure(err) {
				break
			}
			continue
		}
		copy(total[(start-min)*2:], data)
	}

	for _, item := range valid {
		p := item.p
		w := item.words
		first := (p.Address.Offset - min) / facon.MaxWords
		last := (p.Address.Offset + w - 1 - min) / facon.MaxWords
		var frameFailure error
		for f := first; f <= last; f++ {
			if !attempted[f] {
				frameFailure = firstErr
				if frameFailure == nil {
					frameFailure = driver.E(driver.ErrInternal, "read", c.devID,
						"frame was neither read nor failed", false, nil)
				}
				break
			}
			if frameErr[f] != nil {
				frameFailure = frameErr[f]
				break
			}
		}
		if frameFailure != nil {
			out = append(out, errSample(p.ID, frameFailure))
			continue
		}
		s, err := decodePoint(area, p, (p.Address.Offset-min)*2, total)
		if err != nil {
			out = append(out, errSample(p.ID, err))
			continue
		}
		out = append(out, s)
	}
	return out, firstErr
}

// readWords 读 [start, start+count-1] 闭区间，返回大端规范化的字节（每字 2 字节）。
func (c *conn) readWords(ctx context.Context, area facon.Area, start, count int, op string) ([]byte, error) {
	frame, err := facon.BuildReadWords(c.station, area, start, count)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, op, c.devID, err.Error(), false, err)
	}
	resp, err := c.exchange(ctx, frame, op)
	if err != nil {
		return nil, err
	}
	if got := facon.Words(resp.Data); got != count {
		return nil, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("response carries %d words, request asked for %d（%s %d..%d）",
				got, count, area.Key, start, start+count-1), true, nil)
	}
	data, err := facon.DecodeWords(resp.Data)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
	}
	return data, nil
}

// decodePoint 从一段连续的字数据里取出一个点位的值。
func decodePoint(area facon.Area, p driver.PointRef, byteOff int, data []byte) (driver.RawSample, error) {
	width := pointWords(p)
	if byteOff < 0 || byteOff+width*2 > len(data) {
		return driver.RawSample{}, driver.E(driver.ErrInternal, "decode", "",
			fmt.Sprintf("point %s: window %d..%d bytes outside the %d-byte response",
				p.ID, byteOff, byteOff+width*2, len(data)), false, nil)
	}
	raw := data[byteOff : byteOff+width*2]

	if p.DataType == model.TypeBool {
		bit := p.Address.Bit
		if bit < 0 || bit > 15 {
			return driver.RawSample{}, driver.E(driver.ErrAddress, "decode", "",
				fmt.Sprintf("point %s: bool point on %s needs address.bit 0..15, got %d",
					p.ID, area.Key, bit), false, nil)
		}
		word := uint16(raw[0])<<8 | uint16(raw[1])
		return driver.RawSample{
			PointID: p.ID,
			Value:   model.BoolValue(word&(1<<uint(bit)) != 0),
			Quality: model.QualityGood,
		}, nil
	}

	// FACON 字内高字节在前、寄存器按地址顺序，多字值默认大端（ABCD）。
	// 需要字序交换的现场显式配置 byteOrder。
	v, err := value.Decode(raw, p.DataType, p.ByteOrder)
	if err != nil {
		return driver.RawSample{}, driver.E(driver.ErrProtocol, "decode", p.ID, err.Error(), false, err)
	}
	return driver.RawSample{PointID: p.ID, Value: v, Quality: model.QualityGood}, nil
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
	// 逐项返回：成功的条目不能因为同批另一条失败而被回填错误，否则调用方
	// 会把一条已经写下去的点位当成失败去重发——对计数类点位就是重复累加。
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
	return c.writeWords(ctx, req, area)
}

// writeBit 写一个位区布尔量（命令 45）。字区上的布尔点位被明确拒绝。
func (c *conn) writeBit(ctx context.Context, req driver.WriteRequest, area facon.Area) (driver.WriteResult, error) {
	if area.Kind != facon.KindBit {
		err := driver.E(driver.ErrUnsupported, "write", c.devID,
			fmt.Sprintf("%s is not a bit area: a bool point on a word area has no atomic write "+
				"in this protocol (declare the point as uint16 and write the whole word)", area.Key),
			false, nil)
		return writeFail(req, err), err
	}
	if req.Address.Bit >= 0 {
		err := driver.E(driver.ErrAddress, "write", c.devID,
			fmt.Sprintf("%s is a point-addressed bit area; use %s:%d, not a bit suffix",
				area.Key, area.Key, req.Address.Offset), false, nil)
		return writeFail(req, err), err
	}
	frame, err := facon.BuildWriteBits(c.station, area, req.Address.Offset, []bool{req.Value.Bool})
	if err != nil {
		err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}
	if _, err := c.exchange(ctx, frame, "write"); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

func (c *conn) writeWords(ctx context.Context, req driver.WriteRequest, area facon.Area) (driver.WriteResult, error) {
	words := reqWords(req)
	if words <= 0 {
		words = 1
	}
	if words > facon.MaxWords {
		err := driver.E(driver.ErrAddress, "write", c.devID,
			fmt.Sprintf("%s hold %d words, one frame carries at most %d",
				req.DataType, words, facon.MaxWords), false, nil)
		return writeFail(req, err), err
	}

	data, err := value.Encode(req.Value, req.DataType, req.ByteOrder)
	if err != nil {
		if errors.Is(err, value.ErrRange) {
			err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
			return writeFail(req, err), err
		}
		err = driver.E(driver.ErrUnsupported, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}

	frame, err := facon.BuildWriteWords(c.station, area, req.Address.Offset, data)
	if err != nil {
		err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}
	if _, err := c.exchange(ctx, frame, "write"); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// reqWords 计算一次写入占的字数。
func reqWords(req driver.WriteRequest) int {
	if req.Address.Length > 0 {
		return req.Address.Length
	}
	if n := req.DataType.Registers(); n > 0 {
		return n
	}
	return 1
}

// pointWords 计算一个读点位占的字数。布尔量占 1 个字。
func pointWords(p driver.PointRef) int {
	if p.DataType == model.TypeBool {
		return 1
	}
	if p.Length > 0 {
		return p.Length
	}
	if n := p.DataType.Registers(); n > 0 {
		return n
	}
	return 1
}

// ---------------------------------------------------------------------------
// 事务
// ---------------------------------------------------------------------------

// exchange 发一帧并收一帧，返回已校验的应答。
func (c *conn) exchange(ctx context.Context, frame []byte, op string) (facon.Response, error) {
	c.link.Lock()
	defer c.link.Unlock()

	if c.opt.Gap > 0 {
		select {
		case <-ctx.Done():
			return facon.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
		case <-time.After(c.opt.Gap):
		}
	}
	// 顺序很关键：Drain 会把读截止时间压到「现在 + 1ms」，必须在它之后
	// 再设本次事务的截止时间。反过来会让截止时间被覆盖成过去时刻。
	_ = c.link.Drain()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	} else {
		_ = c.link.SetDeadline(time.Now().Add(c.deadline()))
	}

	if err := c.link.Write(frame); err != nil {
		return facon.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "write failed", true, err)
	}

	rd := facon.NewReader(c.link)
	raw, err := rd.Next()
	if err != nil {
		return facon.Response{}, c.readError(op, err, ctx)
	}
	resp, err := facon.ParseResponse(raw)
	if err != nil {
		return facon.Response{}, c.classify(op, err)
	}
	if err := c.checkStation(resp, op); err != nil {
		return facon.Response{}, err
	}
	if err := c.checkEcho(frame, resp, op); err != nil {
		return facon.Response{}, err
	}
	if err := resp.Err(); err != nil {
		return facon.Response{}, c.classify(op, err)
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
			"no response; check station number, baud rate/parity, and whether the PLC is in link mode", true, err)
	}
	return driver.E(driver.ErrDisconnected, op, c.devID, "read failed", true, err)
}

// checkStation 校验应答站号。总线上若有两台 PLC 同站号，两台的应答都会发出来。
func (c *conn) checkStation(resp facon.Response, op string) error {
	if c.station == facon.Broadcast {
		return driver.E(driver.ErrProtocol, op, c.devID, "broadcast request received a response", true, nil)
	}
	if resp.Station == c.station {
		return nil
	}
	return driver.E(driver.ErrProtocol, op, c.devID,
		fmt.Sprintf("response from station %s, request addressed station %s "+
			"(another PLC on the line probably shares the same station number)",
			resp.Station.Format(), c.station.Format()), true, nil)
}

// checkEcho 校验应答回显的命令码。帧结构 STX + 站号2 + 命令2，命令码在 3..5 字节。
func (c *conn) checkEcho(frame []byte, resp facon.Response, op string) error {
	if len(frame) < 5 {
		return nil
	}
	cmd := string(frame[3:5])
	if resp.Cmd != "" && resp.Cmd != cmd {
		return driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("response echoes %q, request was %q", resp.Cmd, cmd), true, nil)
	}
	return nil
}

// classify 把编解码层的错误映射成驱动错误分类。
func (c *conn) classify(op string, err error) error {
	var ec *facon.ErrorCode
	if errors.As(err, &ec) {
		switch ec.Code {
		case 'A', '2':
			// 非法地址 / 非法值：点表配置问题，重试无用。
			return driver.E(driver.ErrAddress, op, c.devID, ec.Error(), false, err)
		case '4':
			// 非法格式或命令不能执行：协议/能力问题，重试无用。
			return driver.E(driver.ErrUnsupported, op, c.devID, ec.Error(), false, err)
		case '5', '6', '7', '9':
			// PLC 无法运行（梯形图校验/ID/语法/功能不支持）：需要现场处理。
			return driver.E(driver.ErrPermission, op, c.devID, ec.Error(), false, err)
		}
		return driver.E(driver.ErrProtocol, op, c.devID, ec.Error(), false, err)
	}
	var ck *facon.ChecksumError
	if errors.As(err, &ck) {
		// LRC 错说明总线上有噪声或位错，重发一次有意义。
		return driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
	}
	return driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

func (c *conn) areaOf(p driver.PointRef) (facon.Area, error) {
	return c.areaOfName("read", p.Address.Area, p.ID)
}

func (c *conn) areaOfRef(req driver.WriteRequest) (facon.Area, error) {
	return c.areaOfName("write", req.Address.Area, req.PointID)
}

func (c *conn) areaOfName(op, name, pointID string) (facon.Area, error) {
	area, ok := facon.Lookup(name)
	if !ok {
		msg := fmt.Sprintf("unknown area %q (supported: %s)",
			name, strings.Join(facon.Keys(), ", "))
		if pointID != "" {
			msg = fmt.Sprintf("point %s: %s", pointID, msg)
		}
		return facon.Area{}, driver.E(driver.ErrAddress, op, c.devID, msg, false, nil)
	}
	return area, nil
}

func errSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: qualityOf(err), Err: err}
}

func writeFail(req driver.WriteRequest, err error) driver.WriteResult {
	return driver.WriteResult{PointID: req.PointID, Quality: qualityOf(err), Err: err}
}

func qualityOf(err error) model.Quality {
	var ec *facon.ErrorCode
	if errors.As(err, &ec) {
		switch ec.Code {
		case 'A', '2', '4':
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
