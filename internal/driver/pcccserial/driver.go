// Package pcccserial 实现罗克韦尔 PCCC / DF1 串口主站驱动。
//
// 支持全双工（点对点）与半双工（多站轮询）两种 DF1 链路，BCC/CRC-16 可配，
// RS-485 方向控制可配（rtscts/adapter/none）。分帧状态机在 framing.go。
package pcccserial

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
	"uic/internal/transport/serialport"
)

// Driver 是 PCCC/DF1 串口主站驱动。
type Driver struct {
	serialOpener serialport.Opener
}

// New 返回默认驱动（串口用 transport.OpenSerial）。
func New() *Driver { return &Driver{} }

// newWithOpener 供测试注入串口替身。
func newWithOpener(o serialport.Opener) *Driver { return &Driver{serialOpener: o} }

// Meta 声明 PCCC 能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "pccc-serial",
		Name:         "Allen-Bradley PCCC / DF1 (serial)",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"serial"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
			BitAccess: driver.CapSupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "串口", Type: "string", Required: true,
				Placeholder: "/dev/ttyUSB0", Scope: "channel"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 19200, Scope: "channel"},
			{Name: "transport.parity", Label: "校验位", Type: "enum", Default: "none",
				Enum: []string{"none", "even", "odd"}, Scope: "channel"},
			{Name: "labels.options", Label: "扩展选项", Type: "string", Scope: "device",
				Placeholder: "checksum=bcc,flowcontrol=rtscts,duplex=half,dst=1,src=0",
				Help: "逗号分隔：checksum=bcc|crc16；flowcontrol=rtscts|adapter|none；" +
					"duplex=half|full；dst=站号；src=源地址。station 默认取 device.unitId。"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "文件", Type: "string", Required: true,
				Placeholder: "N7 / T4 / T4.ACC", Scope: "point",
				Help: "文件类型字母+文件号，可带结构子元素（.ACC/.PRE/.DN）"},
			{Name: "address.offset", Label: "元素号", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "罗克韦尔 SLC 500/MicroLogix/PLC-5 PCCC 主站，DF1 全/半双工串口，BCC/CRC-16 可选，含多站 modem 方向控制",
	}
}

// options 是驱动私有选项（来自 dev.Labels["options"]，逗号分隔 key=val）。
type options struct {
	cs          pccccodec.Checksum
	flowControl string
	fullDuplex  bool
	dst, src    byte
}

// Open 建立串口链路并构造 conn。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	dev := cfg.Device
	opt, err := parseOptions(dev)
	if err != nil {
		return nil, err
	}
	serialCfg := transport.SerialConfig{
		Port:        cfg.Channel.Transport.Address,
		Baud:        cfg.Channel.Transport.Baud,
		Parity:      cfg.Channel.Transport.Parity,
		FlowControl: opt.flowControl,
	}
	if serialCfg.Baud == 0 {
		serialCfg.Baud = 19200
	}
	ref, err := serialport.Acquire("pccc-serial", serialCfg, d.serialOpener)
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "open", dev.ID, "open serial failed", true, err)
	}
	fr := newFramer(ref, opt.dst, opt.src, opt.cs, opt.fullDuplex)
	if opt.flowControl == "rtscts" {
		// 方向控制：发送时拉高 RTS，发完拉低。底层不具备 modem 线时
		// SetRTS 会返回 ErrNoModemControl，在首次发送时显式失败——
		// 而不是静默不翻转方向导致总线冲突。
		fr.setRTS = ref.SetRTS
	}
	c := &conn{cfg: cfg, ref: ref, fr: fr}
	if dl, ok := ctx.Deadline(); ok {
		if err := ref.SetDeadline(dl); err != nil {
			_ = ref.Close()
			return nil, driver.E(driver.ErrDisconnected, "open", dev.ID, "set deadline failed", true, err)
		}
	}
	return c, nil
}

func (d *Driver) Close() error { return nil }

// parseOptions 解析 dev.Labels["options"]。未知键显式报错，避免静默忽略。
func parseOptions(dev model.Device) (options, error) {
	opt := options{cs: pccccodec.ChecksumBCC, flowControl: "rtscts", fullDuplex: false}
	if dev.UnitID >= 0 && dev.UnitID <= 255 {
		opt.dst = byte(dev.UnitID)
	}
	for _, part := range strings.Split(dev.Labels["options"], ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, val, hasVal := strings.Cut(part, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		switch key {
		case "checksum":
			switch strings.ToLower(val) {
			case "bcc":
				opt.cs = pccccodec.ChecksumBCC
			case "crc16":
				opt.cs = pccccodec.ChecksumCRC16
			default:
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
					"options.checksum 必须是 bcc|crc16", false, nil)
			}
		case "flowcontrol":
			switch strings.ToLower(val) {
			case "rtscts", "adapter", "none":
				opt.flowControl = strings.ToLower(val)
			default:
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
					"options.flowcontrol 必须是 rtscts|adapter|none", false, nil)
			}
		case "duplex":
			switch strings.ToLower(val) {
			case "half":
				opt.fullDuplex = false
			case "full":
				opt.fullDuplex = true
			default:
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
					"options.duplex 必须是 half|full", false, nil)
			}
		case "dst":
			n, err := parseByte(val)
			if err != nil {
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID, "options.dst 必须是 0..255", false, err)
			}
			opt.dst = n
		case "src":
			n, err := parseByte(val)
			if err != nil {
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID, "options.src 必须是 0..255", false, err)
			}
			opt.src = n
		default:
			if !hasVal {
				return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
					fmt.Sprintf("options.%s 需要 =值", key), false, nil)
			}
			return opt, driver.E(driver.ErrUnsupported, "open", dev.ID,
				fmt.Sprintf("未知的 options 项 %q（支持 checksum/flowcontrol/duplex/dst/src）", key), false, nil)
		}
	}
	return opt, nil
}

func parseByte(s string) (byte, error) {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return 0, err
	}
	if n < 0 || n > 255 {
		return 0, fmt.Errorf("out of range: %d", n)
	}
	return byte(n), nil
}

// conn 是一次串口会话。总线锁由 serialport.Ref 提供，跨共享同一串口的多个
// 设备串行化事务。
type conn struct {
	mu     sync.Mutex
	cfg    driver.OpenConfig
	ref    *serialport.Ref
	fr     *framer
	closed bool
}

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) checkOpen(op string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, op, c.deviceID(), "connection closed", true, nil)
	}
	return nil
}

// roundTrip 在持有总线锁的前提下做一次 PCCC 往返。
func (c *conn) roundTrip(ctx context.Context, pdu []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "roundtrip", c.deviceID(), "connection closed", true, nil)
	}
	c.ref.Lock()
	defer c.ref.Unlock()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.ref.SetDeadline(dl)
	}
	return c.fr.RoundTrip(ctx, pdu)
}

func (c *conn) Probe(ctx context.Context) error {
	la := pccccodec.LogicalAddr{File: 7, FileType: 0x89, Element: 0, Bit: -1}
	operands, err := pccccodec.BuildTypedRead(la, 1)
	if err != nil {
		return driver.E(driver.ErrInternal, "probe", c.deviceID(), err.Error(), false, err)
	}
	pdu := append([]byte{pccccodec.FncTypedRead}, operands...)
	// 只要链路层有应答即视为可达；即使设备回状态错误（地址不存在），
	// 也证明串口与站号是对的。
	_, err = c.roundTrip(ctx, pdu)
	return err
}

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	if err := c.checkOpen("read"); err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, nil
	}
	var out []driver.RawSample
	var firstErr error
	ok := 0
	for _, span := range spans {
		if err := ctx.Err(); err != nil {
			return out, driver.E(driver.ErrTimeout, "read", c.deviceID(), "context done", true, err)
		}
		for _, p := range span.Points {
			sample, err := c.readPoint(ctx, p)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				out = append(out, sample)
				continue
			}
			ok++
			out = append(out, sample)
		}
	}
	if ok == 0 && firstErr != nil {
		return out, firstErr
	}
	return out, nil
}

func (c *conn) readPoint(ctx context.Context, p driver.PointRef) (driver.RawSample, error) {
	la, err := logicalAddr(p.Address)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	boolPoint := p.DataType == model.TypeBool || p.Address.Bit >= 0
	count := p.Length
	if boolPoint || count < 1 {
		count = 1
	}
	operands, err := pccccodec.BuildTypedRead(la, byte(count))
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	pdu := append([]byte{pccccodec.FncTypedRead}, operands...)
	data, err := c.roundTrip(ctx, pdu)
	if err != nil {
		return failSample(p.ID, err), err
	}
	payload, _, err := pccccodec.ParseTypedResponse(data)
	if err != nil {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	need := count * 2
	if len(payload) < need {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(),
			fmt.Sprintf("reply %d bytes, need %d", len(payload), need), false, nil)
		return failSample(p.ID, e), e
	}
	if boolPoint {
		word := binary.LittleEndian.Uint16(payload[0:2])
		var v bool
		if p.Address.Bit >= 0 && p.Address.Bit <= 15 {
			v = word&(1<<uint(p.Address.Bit)) != 0
		} else {
			v = word != 0
		}
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(v), Quality: model.QualityGood}, nil
	}
	val, err := decodeWords(payload[:need], p.DataType, p.ByteOrder)
	if err != nil {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	return driver.RawSample{PointID: p.ID, Value: val, Quality: model.QualityGood}, nil
}

func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	if err := c.checkOpen("write"); err != nil {
		return nil, err
	}
	results := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for _, req := range reqs {
		res, err := c.writeOne(ctx, req)
		results = append(results, res)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return results, firstErr
}

func (c *conn) writeOne(ctx context.Context, req driver.WriteRequest) (driver.WriteResult, error) {
	// 位写需要读-改-写；首批显式报不支持，而不是把整字写下去覆盖其它位。
	if req.DataType == model.TypeBool || req.Address.Bit >= 0 {
		e := driver.E(driver.ErrUnsupported, "write", c.deviceID(),
			"PCCC 位写需读-改-写，暂未实现；请改配整字地址", false, nil)
		return failWrite(req.PointID, e), e
	}
	la, err := logicalAddr(req.Address)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	count := req.Address.Length
	if count < 1 {
		count = req.DataType.Registers()
	}
	if count < 1 {
		count = 1
	}
	dataLE, err := encodeWords(req.Value, req.DataType)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if len(dataLE) != count*2 {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(),
			fmt.Sprintf("值 %d 字节与地址 %d 字不匹配", len(dataLE), count), false, nil)
		return failWrite(req.PointID, e), e
	}
	operands, err := pccccodec.BuildTypedWrite(la, byte(count), dataLE)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	pdu := append([]byte{pccccodec.FncTypedWrite}, operands...)
	data, err := c.roundTrip(ctx, pdu)
	if err != nil {
		return failWrite(req.PointID, err), err
	}
	if _, _, err := pccccodec.ParseTypedResponse(data); err != nil {
		e := driver.E(driver.ErrProtocol, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.ref.Close()
}

// logicalAddr 把 model.Address 映射为 PCCC 逻辑地址。
//
// Area 存「文件字母+文件号」，可带结构子元素：N7 / T4 / T4.ACC / C5.PRE。
// Offset=元素号；Address.Bit>=0 表示读取该字的第 Bit 位。
func logicalAddr(a model.Address) (pccccodec.LogicalAddr, error) {
	if a.Kind != model.AddressRegister {
		return pccccodec.LogicalAddr{}, fmt.Errorf("PCCC 仅支持 register 地址，得到 %q", a.Kind)
	}
	area := strings.TrimSpace(a.Area)
	if area == "" {
		return pccccodec.LogicalAddr{}, fmt.Errorf("PCCC 地址缺少 area（如 N7、T4）")
	}
	file, sub := area, ""
	if i := strings.IndexByte(area, '.'); i >= 0 {
		file, sub = area[:i], area[i+1:]
	}
	var s string
	switch {
	case sub != "":
		s = fmt.Sprintf("%s:%d.%s", file, a.Offset, sub)
	case a.Bit >= 0:
		s = fmt.Sprintf("%s:%d/%d", file, a.Offset, a.Bit)
	default:
		s = fmt.Sprintf("%s:%d", file, a.Offset)
	}
	return pccccodec.ParseFileAddr(s)
}

// decodeWords 把 SLC 小端字序列解释为模型值。PCCC 数据按小端字序在线上
// 传输，因此反转字节后交给协议无关的 value.Decode（按大端解释）。
func decodeWords(b []byte, t model.DataType, order model.ByteOrder) (model.Value, error) {
	return value.Decode(reverse(b), t, order)
}

// encodeWords 把模型值编码为 SLC 小端字序列。
func encodeWords(v model.Value, t model.DataType) ([]byte, error) {
	b, err := value.Encode(v, t, model.OrderABCD)
	if err != nil {
		return nil, err
	}
	return reverse(b), nil
}

func reverse(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[len(b)-1-i] = b[i]
	}
	return out
}

func failSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: model.QualityBad, Err: err}
}

func failWrite(id string, err error) driver.WriteResult {
	return driver.WriteResult{PointID: id, Quality: model.QualityBad, Err: err}
}
