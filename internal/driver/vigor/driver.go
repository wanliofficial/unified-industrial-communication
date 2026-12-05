// Package vigor 实现丰炜（Vigor）VS 系列 PLC 主站驱动。
//
// 分层与其它驱动一致：Meta（能力声明）→ conn（事务/错误分类/span 切分）→
// codec/vigor（纯函数编解码）→ link（串口或串口服务器 TCP 透传）。
//
// 能力与边界：
//   - 字设备 D/SD/R/T/C：整字读写（0x20/0x28），一帧最多 64 字；
//   - 位设备 X/Y/M/S/SM：整点读写（0x21/0x29），一帧最多 1024 位，位按 8 位/字节
//     打包；
//   - 字设备上的布尔点位（address.bit）：读整字取位；**写**走 D.b/R.b 的原子
//     位编码路径（0x95/0x97），一次事务写一位，不做「读字-改位-写字」。
//
// 第 3 条是丰炜协议比 Mewtocol 强的地方：它有「寄存器第 n 位」的独立编码，可原子
// 写。驱动据此避免非原子读-改-写。
//
// 地址约定：`kind=register`，`area` 是区名（`d`/`sd`/`r`/`t`/`c`/`x`/`y`/`m`/
// `s`/`sm`），`offset` 是**点序**（字设备是字号，位设备是位号），`bit` 是字设备
// 上的位号（0..15，仅字设备布尔点位）。
package vigor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"uic/internal/codec/value"
	"uic/internal/codec/vigor"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

// defaultGap 是帧间静默。
const defaultGap = 5 * time.Millisecond

// Driver 是丰炜 Vigor 主站驱动。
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
		ID:           "vigor",
		Name:         "丰炜 Vigor（VS 系列，串口协议）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"serial", "tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapSupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "串口承载时必填；TCP 透传留空"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 19200, Scope: "channel"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 8, Scope: "channel"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "none", Scope: "channel",
				Enum: []string{"none", "even", "odd"}},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel"},
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:4001", Help: "串口服务器/DTU 透传的 host:port"},
			{Name: "unitId", Label: "站号", Type: "int", Default: 0, Scope: "device",
				Help: "丰炜站号 0..254（255 广播）；默认 0"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: vigor.Keys(), Scope: "point",
				Help: "字设备 d/sd/r/t/c（读字写字）；位设备 x/y/m/s/sm（读位写位）"},
			{Name: "address.offset", Label: "点序", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point",
				Help: "字设备上的布尔点位填 0..15（走原子位写）；X/Y 八进制编号由用户负责"},
		},
		Description: "丰炜 Vigor VS 系列串口协议主站：字设备 D/SD/R/T/C 整字读写，" +
			"位设备 X/Y/M/S/SM 整点读写，字设备布尔点位原子位写（D.b/R.b）。",
	}
}

// Open 建链并校验站号。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	devID := cfg.Device.ID
	station, err := stationOf(cfg.Device)
	if err != nil {
		return nil, err
	}
	l, err := link.Open(ctx, link.Options{
		Proto:  "vigor",
		Opener: d.serial,
	}, cfg.Channel.Transport, cfg.Channel.EffectiveTimeout(), devID)
	if err != nil {
		return nil, err
	}
	return &conn{
		link:    l,
		station: station,
		devID:   devID,
		timeout: cfg.Channel.EffectiveTimeout(),
	}, nil
}

// stationOf 读取并校验站号（0..254）。
func stationOf(dev model.Device) (int, error) {
	n := dev.UnitID
	if n < 0 || n > 254 {
		return 0, driver.E(driver.ErrUnsupported, "open", dev.ID,
			fmt.Sprintf("站号 %d 超出 0..254", n), false, nil)
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// 连接
// ---------------------------------------------------------------------------

type conn struct {
	link    link.Link
	station int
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

// Probe 读 D0 一个字。
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.devID, "connection closed", false, nil)
	}
	_, err := c.readWords(ctx, "d", 0, 1, "probe")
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
	good := 0
	var firstSampleErr error
	for i, span := range spans {
		if err := ctx.Err(); err != nil {
			linkErr := driver.E(driver.ErrTimeout, "read", c.devID, "context done", true, err)
			if firstErr == nil {
				firstErr = linkErr
			}
			for _, s := range spans[i:] {
				for _, p := range s.Points {
					out = append(out, errSample(p.ID, linkErr))
				}
			}
			break
		}
		samples, err := c.readSpan(ctx, span)
		for _, s := range samples {
			if s.Err == nil {
				good++
			} else if firstSampleErr == nil {
				firstSampleErr = s.Err
			}
		}
		out = append(out, samples...)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if driver.IsLinkFailure(err) {
				for _, s := range spans[i+1:] {
					for _, p := range s.Points {
						out = append(out, errSample(p.ID, err))
					}
				}
				break
			}
		}
	}
	if good == 0 && firstSampleErr == nil {
		firstSampleErr = firstErr
	}
	return out, driver.PartialReadError(good, firstSampleErr)
}

// readSpan 读一个 span。span 内点位必须同区、同字/位种类。字设备整字读、位设备
// 整点读；字设备上的布尔点位读整字后取位。
func (c *conn) readSpan(ctx context.Context, span driver.ReadSpan) ([]driver.RawSample, error) {
	if len(span.Points) == 0 {
		return nil, nil
	}
	dev, err := c.deviceOf(span.Points[0], "read")
	if err != nil {
		return nil, err
	}
	for _, p := range span.Points {
		d, err := c.deviceOf(p, "read")
		if err != nil {
			return nil, err
		}
		if d.Area != dev.Area {
			return nil, driver.E(driver.ErrInternal, "read", c.devID,
				fmt.Sprintf("span 混用区 %q 与 %q", dev.Area, d.Area), false, nil)
		}
	}
	if dev.Kind == vigor.KindWord {
		return c.readWordSpan(ctx, span, dev)
	}
	return c.readBitSpan(ctx, span, dev)
}

// readWordSpan 读字设备 span（整字，最多 64/帧），字设备布尔点位读整字取位。
func (c *conn) readWordSpan(ctx context.Context, span driver.ReadSpan, dev vigor.Device) ([]driver.RawSample, error) {
	min, max, err := spanWordRange(span, c.devID)
	if err != nil {
		return nil, err
	}
	if max < min {
		return nil, nil
	}
	total := make([]byte, (max-min+1)*2)
	nChunks := (max - min + vigor.MaxWords) / vigor.MaxWords
	chunkErr := make([]error, nChunks)
	attempted := make([]bool, nChunks)
	var firstErr error
	for i := 0; i < nChunks; i++ {
		start := min + i*vigor.MaxWords
		end := start + vigor.MaxWords - 1
		if end > max {
			end = max
		}
		attempted[i] = true
		data, err := c.readWords(ctx, dev.Area, start, end-start+1, "read")
		if err != nil {
			chunkErr[i] = err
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

	out := make([]driver.RawSample, 0, len(span.Points))
	for _, p := range span.Points {
		w := pointWords(p)
		first := (p.Address.Offset - min) / vigor.MaxWords
		last := (p.Address.Offset + w - 1 - min) / vigor.MaxWords
		var frameFailure error
		for f := first; f <= last; f++ {
			if !attempted[f] {
				frameFailure = firstErr
				break
			}
			if chunkErr[f] != nil {
				frameFailure = chunkErr[f]
				break
			}
		}
		if frameFailure != nil {
			out = append(out, errSample(p.ID, frameFailure))
			continue
		}
		s, err := decodeWordPoint(p, (p.Address.Offset-min)*2, total, c.devID)
		if err != nil {
			out = append(out, errSample(p.ID, err))
			continue
		}
		out = append(out, s)
	}
	return out, firstErr
}

// readBitSpan 读位设备 span（整点，最多 1024/帧，8 位/字节打包）。
func (c *conn) readBitSpan(ctx context.Context, span driver.ReadSpan, dev vigor.Device) ([]driver.RawSample, error) {
	min, max, err := spanBitRange(span, c.devID)
	if err != nil {
		return nil, err
	}
	if max < min {
		return nil, nil
	}
	nBits := max - min + 1
	nBytes := (nBits + 7) / 8
	total := make([]byte, nBytes)
	nChunks := (nBits + vigor.MaxBits - 1) / vigor.MaxBits
	chunkErr := make([]error, nChunks)
	attempted := make([]bool, nChunks)
	var firstErr error
	for i := 0; i < nChunks; i++ {
		startBit := min + i*vigor.MaxBits
		endBit := startBit + vigor.MaxBits - 1
		if endBit > max {
			endBit = max
		}
		count := endBit - startBit + 1
		attempted[i] = true
		data, err := c.readBits(ctx, dev.Area, startBit, count, "read")
		if err != nil {
			chunkErr[i] = err
			if firstErr == nil {
				firstErr = err
			}
			if driver.IsLinkFailure(err) {
				break
			}
			continue
		}
		// 位字节按位对齐存入 total（每帧从 bit 0 起）。
		byteOff := (startBit - min) / 8
		copy(total[byteOff:], data)
	}
	out := make([]driver.RawSample, 0, len(span.Points))
	for _, p := range span.Points {
		f := (p.Address.Offset - min) / vigor.MaxBits
		if !attempted[f] {
			out = append(out, errSample(p.ID, firstErr))
			continue
		}
		if chunkErr[f] != nil {
			out = append(out, errSample(p.ID, chunkErr[f]))
			continue
		}
		idx := p.Address.Offset - min
		byteIdx := idx / 8
		bitIdx := uint(idx % 8)
		if byteIdx >= len(total) {
			out = append(out, errSample(p.ID, driver.E(driver.ErrInternal, "decode", p.ID, "位窗口越界", false, nil)))
			continue
		}
		v := total[byteIdx]&(1<<bitIdx) != 0
		out = append(out, driver.RawSample{PointID: p.ID, Value: model.BoolValue(v), Quality: model.QualityGood})
	}
	return out, firstErr
}

// readWords 读 [start, start+count-1] 一段字，返回大端规范化字节（每字 2 字节）。
func (c *conn) readWords(ctx context.Context, area string, start, count int, op string) ([]byte, error) {
	frame, err := vigor.BuildReadWords(c.station, area, start, count)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, op, c.devID, err.Error(), false, err)
	}
	resp, err := c.exchange(ctx, frame, op)
	if err != nil {
		return nil, err
	}
	if len(resp.Words) != count {
		return nil, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("应答回 %d 字，请求 %d 字", len(resp.Words), count), true, nil)
	}
	data := make([]byte, 0, count*2)
	for _, w := range resp.Words {
		data = append(data, w.Hi, w.Lo)
	}
	return data, nil
}

// readBits 读 [start, start+count-1] 一段位，返回 8 位/字节打包的原始字节。
func (c *conn) readBits(ctx context.Context, area string, start, count int, op string) ([]byte, error) {
	frame, err := vigor.BuildReadBits(c.station, area, start, count)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, op, c.devID, err.Error(), false, err)
	}
	resp, err := c.exchange(ctx, frame, op)
	if err != nil {
		return nil, err
	}
	// 读位应答：按 8 位/字节返回 len = (count+7)/8 字节。ParseResponse 的 Words
	// 解码不适合位区，这里用 resp.Data 的原始数据区块。
	return resp.BitData(), nil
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
	dev, err := c.deviceOfReq(req, "write")
	if err != nil {
		return writeFail(req, err), err
	}

	// 位设备：整点写（0x29），DataType 必须是 bool。
	if dev.Kind == vigor.KindBit {
		if req.DataType != model.TypeBool {
			err := driver.E(driver.ErrUnsupported, "write", c.devID,
				fmt.Sprintf("位设备 %s 需要布尔值，got %s", dev.Area, req.DataType), false, nil)
			return writeFail(req, err), err
		}
		return c.writeBits(ctx, req, dev)
	}

	// 字设备 + bool → 走 D.b/R.b 原子位写（0x29 用 0x95/0x97 元件码）。
	if req.DataType == model.TypeBool {
		bit := req.Address.Bit
		if bit < 0 || bit > 15 {
			err := driver.E(driver.ErrAddress, "write", c.devID,
				fmt.Sprintf("字设备布尔写需 address.bit 0..15，got %d", bit), false, nil)
			return writeFail(req, err), err
		}
		return c.writeBitOnReg(ctx, req, dev, bit)
	}

	// 字设备整字写（0x28）。
	words := reqWords(req)
	if words > vigor.MaxWords {
		err := driver.E(driver.ErrAddress, "write", c.devID,
			fmt.Sprintf("%s 占 %d 字，一帧最多 %d", req.DataType, words, vigor.MaxWords), false, nil)
		return writeFail(req, err), err
	}
	data, err := value.Encode(req.Value, req.DataType, orderFor(words*2, req.ByteOrder))
	if err != nil {
		if errors.Is(err, value.ErrRange) {
			err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		} else {
			err = driver.E(driver.ErrUnsupported, "write", c.devID, err.Error(), false, err)
		}
		return writeFail(req, err), err
	}
	frame, err := vigor.BuildWriteWords(c.station, dev.Area, req.Address.Offset, data)
	if err != nil {
		err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}
	if _, err := c.exchange(ctx, frame, "write"); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// writeBits 整点写位（0x29），把单个 bool 写成 1 位（8 位打包 1 字节）。
func (c *conn) writeBits(ctx context.Context, req driver.WriteRequest, dev vigor.Device) (driver.WriteResult, error) {
	on := req.Value.Bool
	var b byte
	if on {
		b = 1
	}
	frame, err := vigor.BuildWriteBits(c.station, dev.Area, req.Address.Offset, 1, []byte{b})
	if err != nil {
		err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}
	if _, err := c.exchange(ctx, frame, "write"); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// writeBitOnReg 原子写「寄存器第 n 位」（0x29 + D.b/R.b 元件码，单位）。
func (c *conn) writeBitOnReg(ctx context.Context, req driver.WriteRequest, dev vigor.Device, bit int) (driver.WriteResult, error) {
	on := req.Value.Bool
	var b byte
	if on {
		b = 1
	}
	frame, err := vigor.BuildWriteBitOnReg(c.station, dev.Area, req.Address.Offset, bit, b)
	if err != nil {
		err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		return writeFail(req, err), err
	}
	if _, err := c.exchange(ctx, frame, "write"); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// ---------------------------------------------------------------------------
// 事务
// ---------------------------------------------------------------------------

func (c *conn) exchange(ctx context.Context, frame []byte, op string) (vigor.Response, error) {
	c.link.Lock()
	defer c.link.Unlock()

	select {
	case <-ctx.Done():
		return vigor.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
	case <-time.After(defaultGap):
	}
	_ = c.link.Drain()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	} else {
		_ = c.link.SetDeadline(time.Now().Add(c.deadline()))
	}

	if err := c.link.Write(frame); err != nil {
		return vigor.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "write failed", true, err)
	}
	rd := vigor.NewReader(c.link)
	raw, err := rd.Next()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return vigor.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctxErr)
		}
		if isTimeout(err) {
			return vigor.Response{}, driver.E(driver.ErrTimeout, op, c.devID,
				"无应答；检查站号、波特率与 PLC 是否在链接模式", true, err)
		}
		return vigor.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "read failed", true, err)
	}
	resp, err := vigor.ParseResponse(raw)
	if err != nil {
		return vigor.Response{}, c.classify(op, err)
	}
	if resp.Station != c.station {
		return vigor.Response{}, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("应答站号 %d，请求站号 %d", resp.Station, c.station), true, nil)
	}
	return resp, nil
}

func (c *conn) deadline() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return 3 * time.Second
}

func (c *conn) classify(op string, err error) error {
	// Vigor 错误码已在 ParseResponse 里转成具体类型；这里统一归为协议错（可重试）。
	return driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

func (c *conn) deviceOf(p driver.PointRef, op string) (vigor.Device, error) {
	return c.deviceOfName(op, p.Address.Area, p.ID)
}

func (c *conn) deviceOfReq(req driver.WriteRequest, op string) (vigor.Device, error) {
	return c.deviceOfName(op, req.Address.Area, req.PointID)
}

func (c *conn) deviceOfName(op, name, pointID string) (vigor.Device, error) {
	dev, ok := vigor.Lookup(name)
	if !ok {
		msg := fmt.Sprintf("未知区名 %q（支持：%s）", name, strings.Join(vigor.Keys(), ", "))
		if pointID != "" {
			msg = fmt.Sprintf("点位 %s: %s", pointID, msg)
		}
		return vigor.Device{}, driver.E(driver.ErrAddress, op, c.devID, msg, false, nil)
	}
	return dev, nil
}

// spanWordRange 计算字设备 span 覆盖的字地址闭区间（布尔点位占 1 字）。
func spanWordRange(span driver.ReadSpan, devID string) (int, int, error) {
	min := -1
	max := 0
	for _, p := range span.Points {
		if p.Address.Offset < 0 {
			return 0, 0, driver.E(driver.ErrAddress, "read", devID,
				fmt.Sprintf("点位 %s: 负字地址 %d", p.ID, p.Address.Offset), false, nil)
		}
		w := pointWords(p)
		if min < 0 || p.Address.Offset < min {
			min = p.Address.Offset
		}
		if e := p.Address.Offset + w - 1; e > max {
			max = e
		}
	}
	if min < 0 {
		return 0, -1, nil
	}
	return min, max, nil
}

// spanBitRange 计算位设备 span 覆盖的位地址闭区间。
func spanBitRange(span driver.ReadSpan, devID string) (int, int, error) {
	min := -1
	max := 0
	for _, p := range span.Points {
		if p.Address.Offset < 0 {
			return 0, 0, driver.E(driver.ErrAddress, "read", devID,
				fmt.Sprintf("点位 %s: 负位地址 %d", p.ID, p.Address.Offset), false, nil)
		}
		if min < 0 || p.Address.Offset < min {
			min = p.Address.Offset
		}
		if p.Address.Offset > max {
			max = p.Address.Offset
		}
	}
	if min < 0 {
		return 0, -1, nil
	}
	return min, max, nil
}

// decodeWordPoint 从连续字数据里取一个点位（字设备布尔点位取位）。
func decodeWordPoint(p driver.PointRef, byteOff int, data []byte, devID string) (driver.RawSample, error) {
	width := pointWords(p)
	if byteOff < 0 || byteOff+width*2 > len(data) {
		return driver.RawSample{}, driver.E(driver.ErrInternal, "decode", devID,
			fmt.Sprintf("点位 %s 窗口越界", p.ID), false, nil)
	}
	raw := data[byteOff : byteOff+width*2]

	if p.DataType == model.TypeBool {
		bit := p.Address.Bit
		if bit < 0 || bit > 15 {
			return driver.RawSample{}, driver.E(driver.ErrAddress, "decode", devID,
				fmt.Sprintf("点位 %s: 字设备布尔点位需 address.bit 0..15，got %d", p.ID, bit), false, nil)
		}
		word := uint16(raw[0])<<8 | uint16(raw[1])
		return driver.RawSample{
			PointID: p.ID,
			Value:   model.BoolValue(word&(1<<uint(bit)) != 0),
			Quality: model.QualityGood,
		}, nil
	}
	v, err := value.Decode(raw, p.DataType, orderFor(width*2, p.ByteOrder))
	if err != nil {
		return driver.RawSample{}, driver.E(driver.ErrProtocol, "decode", p.ID, err.Error(), false, err)
	}
	return driver.RawSample{PointID: p.ID, Value: v, Quality: model.QualityGood}, nil
}

func orderFor(n int, order model.ByteOrder) model.ByteOrder {
	if order != "" {
		return order
	}
	if n >= 8 {
		return model.OrderDCBA
	}
	return model.OrderCDAB
}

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

func reqWords(req driver.WriteRequest) int {
	if req.Address.Length > 0 {
		return req.Address.Length
	}
	if n := req.DataType.Registers(); n > 0 {
		return n
	}
	return 1
}

func errSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: qualityOf(err), Err: err}
}

func writeFail(req driver.WriteRequest, err error) driver.WriteResult {
	return driver.WriteResult{PointID: req.PointID, Quality: qualityOf(err), Err: err}
}

func qualityOf(err error) model.Quality {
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
