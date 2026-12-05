// Package inovancelink 实现汇川 Computer Link（三菱 FX-Links 兼容）主站驱动。
//
// 分层与其它驱动一致：Meta（能力声明）→ conn（事务/错误分类/span 切分）→
// codec/inovancelink（纯函数编解码）→ link（串口或串口服务器 TCP 透传）。
//
// 本实现在「新写 codec」的 A 档里是**收敛范围**的一档：只做**字设备**
// （D/R/T/C 的当前值）的读写，因为帧级细节里只有 WR/WW 被逐字节算术核实。
// 位设备（X/Y/M/S 的触点，走 BR/BW）的数据打包格式在手头一手来源里没有被
// 逐字节核实，故**明确拒绝**而不是猜一个格式——把猜测固化成「已验证」的
// 假象，比不支持危险得多。字设备上的布尔点位可读（读整字再取位），不可写
// （协议没有「字设备第 n 位」的原子写）。
package inovancelink

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"uic/internal/codec/inovancelink"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

// defaultGap 是帧间静默。ASCII 帧在 9600bps 下约 1ms/字符，一条帧几十字符；
// 帧之间给对端留「从发切回收」的时间。取 5ms，够覆盖常见 USB 转 485 适配器。
const defaultGap = 5 * time.Millisecond

// Driver 是汇川 Computer Link 主站驱动。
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
		ID:           "inovancelink",
		Name:         "汇川 Inovance（Computer Link / FX-Links，字设备 WR/WW）",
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
			// 一次 WR 可覆盖连续一段（最多 64 字），规划层合并后的 span 由
			// 驱动再切成合法长度，故为支持。
			MultiRead: driver.CapSupported,
			// 字设备上的布尔点位可读（读整字取位）；位设备（BR/BW）未实现。
			BitAccess:   driver.CapSupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "串口承载时必填；TCP 透传留空"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 9600, Scope: "channel"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 8, Scope: "channel"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "odd", Scope: "channel",
				Enum: []string{"none", "even", "odd"},
				Help: "FX-Links 常见 9600-8-奇-1；以 PLC 工程配置（D8120）为准"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel"},
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:4001",
				Help:        "串口服务器/DTU 透传的 host:port；帧不变"},
			{Name: "unitId", Label: "站号", Type: "int", Default: 0, Scope: "device",
				Help: "FX-Links 站号 0..15（十六进制 00H..0FH，D8121 设定）。单机多为 0"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: inovancelink.Keys(), Scope: "point",
				Help: "字设备 d/r/t/c（WR/WW）；位设备 x/y/m/s 本轮未实现（BR/BW 待核实）"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point",
				Help: "字设备上的布尔点位填 0..15；X/Y 的八进制编号由用户负责"},
		},
		Description: "汇川 Computer Link（FX-Links）主站，仅字设备 D/R/T/C 的成批读（WR）/" +
			"成批写（WW），最多 64 字/帧。位设备 BR/BW 未实现（见文档边界）。",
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
		Proto:  "inovancelink",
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

// stationOf 读取并校验站号。缺省 0（单机最常见）。
func stationOf(dev model.Device) (int, error) {
	n := dev.UnitID
	if n < 0 || n > 0x0F {
		return 0, driver.E(driver.ErrUnsupported, "open", dev.ID,
			fmt.Sprintf("站号 %d 超出 0..15（FX-Links 00H..0FH）", n), false, nil)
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

// Probe 读 D0 一个字验证链路（WR 是最基础的读命令，D0 出厂必在）。
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.devID, "connection closed", false, nil)
	}
	_, err := c.readWords(ctx, 'D', 0, 1, "probe")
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
			// 整段失败时把每个点位标坏，不让它们从结果里消失。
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

// readSpan 读一个同在字设备上的 span。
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
		if d.Letter != dev.Letter {
			return nil, driver.E(driver.ErrInternal, "read", c.devID,
				fmt.Sprintf("span 混用软元件 %q 与 %q", dev.Letter, d.Letter), false, nil)
		}
	}
	if dev.Kind == inovancelink.KindBit {
		return nil, driver.E(driver.ErrUnsupported, "read", c.devID,
			fmt.Sprintf("位设备 %c 需要 BR 帧，本实现未提供（仅字设备 WR）", dev.Letter), false, nil)
	}

	min, max, err := spanWordRange(span, c.devID)
	if err != nil {
		return nil, err
	}
	if max < min {
		return nil, nil
	}

	// 按 MaxWords 切块读，拼进连续缓冲（与 mewtocol 一致：逐帧解码会让
	// 跨帧点位每帧都判定「窗口外」而半坏）。
	total := make([]byte, (max-min+1)*2)
	nChunks := (max - min + inovancelink.MaxWords) / inovancelink.MaxWords
	chunkErr := make([]error, nChunks)
	attempted := make([]bool, nChunks)
	var firstErr error
	for i := 0; i < nChunks; i++ {
		start := min + i*inovancelink.MaxWords
		end := start + inovancelink.MaxWords - 1
		if end > max {
			end = max
		}
		attempted[i] = true
		data, err := c.readWords(ctx, dev.Letter, start, end-start+1, "read")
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
		first := (p.Address.Offset - min) / inovancelink.MaxWords
		last := (p.Address.Offset + w - 1 - min) / inovancelink.MaxWords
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
		s, err := decodePoint(p, (p.Address.Offset-min)*2, total, c.devID)
		if err != nil {
			out = append(out, errSample(p.ID, err))
			continue
		}
		out = append(out, s)
	}
	return out, firstErr
}

// readWords 读 [start, start+count-1] 一段字，返回大端规范化字节（每字 2 字节）。
func (c *conn) readWords(ctx context.Context, device byte, start, count int, op string) ([]byte, error) {
	frame, err := inovancelink.BuildReadWords(c.station, device, start, count)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, op, c.devID, err.Error(), false, err)
	}
	resp, err := c.exchange(ctx, frame, op)
	if err != nil {
		return nil, err
	}
	if resp.Words() != count {
		return nil, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("应答回 %d 字，请求 %d 字（%c %d..%d）", resp.Words(), count, device, start, start+count-1),
			true, nil)
	}
	data, err := inovancelink.DecodeWords(resp.Data)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
	}
	return data, nil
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
	if req.DataType == model.TypeBool {
		// 字设备上的布尔写没有原子路径（协议无「字设备第 n 位」写命令）；
		// 位设备的 BW 本轮未实现。两条都明确拒绝，不悄悄做读-改-写。
		err := driver.E(driver.ErrUnsupported, "write", c.devID,
			fmt.Sprintf("布尔写不受支持：%c 是%s设备，本实现无单点写帧（请按整字写 %c）",
				dev.Letter, kindLabel(dev.Kind), dev.Letter), false, nil)
		return writeFail(req, err), err
	}
	if dev.Kind == inovancelink.KindBit {
		err := driver.E(driver.ErrUnsupported, "write", c.devID,
			fmt.Sprintf("位设备 %c 需要 BW 帧，本实现未提供（仅字设备 WW）", dev.Letter), false, nil)
		return writeFail(req, err), err
	}

	words := reqWords(req)
	if words > inovancelink.MaxWords {
		err := driver.E(driver.ErrAddress, "write", c.devID,
			fmt.Sprintf("%s 占 %d 字，一帧最多 %d 字", req.DataType, words, inovancelink.MaxWords), false, nil)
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
	frame, err := inovancelink.BuildWriteWords(c.station, dev.Letter, req.Address.Offset, data)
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

// exchange 发一帧请求、收一帧应答。全程持总线锁。
func (c *conn) exchange(ctx context.Context, frame []byte, op string) (inovancelink.Response, error) {
	c.link.Lock()
	defer c.link.Unlock()

	select {
	case <-ctx.Done():
		return inovancelink.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
	case <-time.After(defaultGap):
	}
	_ = c.link.Drain()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	} else {
		_ = c.link.SetDeadline(time.Now().Add(c.deadline()))
	}

	if err := c.link.Write(frame); err != nil {
		return inovancelink.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "write failed", true, err)
	}
	rd := inovancelink.NewReader(c.link)
	raw, err := rd.Next()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return inovancelink.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctxErr)
		}
		if isTimeout(err) {
			return inovancelink.Response{}, driver.E(driver.ErrTimeout, op, c.devID,
				"无应答；检查站号、波特率/校验与 PLC 是否在链接模式", true, err)
		}
		return inovancelink.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "read failed", true, err)
	}
	resp, err := inovancelink.ParseResponse(raw)
	if err != nil {
		return inovancelink.Response{}, c.classify(op, err)
	}
	if resp.Station != c.station {
		return inovancelink.Response{}, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("应答站号 %d，请求站号 %d（总线上可能有同号 PLC）", resp.Station, c.station), true, nil)
	}
	return resp, nil
}

func (c *conn) deadline() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return 3 * time.Second
}

// classify 把编解码错误映射成驱动错误分类。
func (c *conn) classify(op string, err error) error {
	var ck *inovancelink.ChecksumError
	if errors.As(err, &ck) {
		// SUM 错说明总线噪声/位错，重发一次有意义。
		return driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
	}
	return driver.E(driver.ErrProtocol, op, c.devID, err.Error(), true, err)
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

func (c *conn) deviceOf(p driver.PointRef, op string) (inovancelink.Device, error) {
	return c.deviceOfName(op, p.Address.Area, p.ID)
}

func (c *conn) deviceOfReq(req driver.WriteRequest, op string) (inovancelink.Device, error) {
	return c.deviceOfName(op, req.Address.Area, req.PointID)
}

func (c *conn) deviceOfName(op, name, pointID string) (inovancelink.Device, error) {
	dev, ok := inovancelink.Lookup(name)
	if !ok {
		msg := fmt.Sprintf("未知区名 %q（支持：%s）", name, strings.Join(inovancelink.Keys(), ", "))
		if pointID != "" {
			msg = fmt.Sprintf("点位 %s: %s", pointID, msg)
		}
		return inovancelink.Device{}, driver.E(driver.ErrAddress, op, c.devID, msg, false, nil)
	}
	return dev, nil
}

// spanWordRange 计算 span 覆盖的字地址闭区间（布尔点位占 1 字）。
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

// decodePoint 从连续字数据里取一个点位。
func decodePoint(p driver.PointRef, byteOff int, data []byte, devID string) (driver.RawSample, error) {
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

// orderFor 返回多字数值的字节序。DecodeWords 已把每字规范成大端；多字默认
// CDAB（32 位）/DCBA（64 位），与平台统一语义一致。用户显式配置为准。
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

func kindLabel(k inovancelink.Kind) string {
	if k == inovancelink.KindBit {
		return "位"
	}
	return "字"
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
