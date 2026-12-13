// Package fxserial 实现三菱 FX 系列编程口串行协议的**只读 D 寄存器**主站。
//
// 帧/校验/地址依据两份独立实现（KrystianD/fxplc、blueskit/MitsubishiPlcProtocol）
// 的一致部分；X/Y/M/S/T/C 的位映像地址两份实现互相矛盾，写命令的字数语义也
// 不一致，因此本驱动只读 D 寄存器，其余明确拒绝。
package fxserial

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	fxcodec "uic/internal/codec/fxserial"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

const (
	defaultTCPPort  = "5000"
	defaultBaud     = 9600
	defaultDataBits = 7
	defaultParity   = "even"
	defaultStopBits = 1
	maxFrame        = 256
)

// Driver 是 FX 编程口只读主站。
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
		ID:           "fxserial",
		Name:         "三菱 FX 编程口串行（只读 D 寄存器）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"serial", "tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapUnsupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
			BitAccess: driver.CapUnsupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "FX 编程口（RS-422/485）串口路径"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: defaultBaud, Scope: "channel",
				Help: "FX 编程口出厂 9600；须与 PLC 的 D8120 设置一致"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: defaultDataBits, Scope: "channel",
				Help: "出厂 7 位"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: defaultParity, Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "出厂偶校验"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: defaultStopBits, Scope: "channel"},
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:5000", Help: "串口服务器/编程口网关的 host:port"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true, Enum: []string{"d"}, Scope: "point",
				Help: "仅支持 D 数据寄存器；X/Y/M/S/T/C 的地址映射两份实现互相矛盾，未实现"},
			{Name: "address.offset", Label: "D 号", Type: "int", Required: true, Scope: "point"},
		},
		Description: "三菱 FX 编程口串行协议只读主站（STX + '0' + 地址 + 字节数 + ETX + 校验）。" +
			"仅支持 D 寄存器；X/Y/M/S/T/C、写命令、位访问未实现（两份独立实现的地址/字数语义不一致）。",
	}
}

// Open 建链。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	l, err := link.Open(ctx, link.Options{
		Proto:       "fxserial",
		DefaultPort: defaultTCPPort,
		Opener:      d.serial,
	}, serialDefaults(cfg.Channel.Transport), cfg.Channel.EffectiveTimeout(), cfg.Device.ID)
	if err != nil {
		return nil, err
	}
	return &conn{cfg: cfg, link: l}, nil
}

// Close 关闭驱动（无全局资源）。
func (d *Driver) Close() error { return nil }

type conn struct {
	cfg  driver.OpenConfig
	link link.Link
	mu   sync.Mutex
}

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.readBytes(ctx, 0, 2)
	return err
}

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []driver.RawSample
	var firstErr error
	ok := 0
	for _, span := range spans {
		for _, p := range span.Points {
			s, err := c.readPointLocked(ctx, p)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				out = append(out, s)
				continue
			}
			ok++
			out = append(out, s)
		}
	}
	return out, driver.PartialReadError(ok, firstErr)
}

func (c *conn) readPointLocked(ctx context.Context, p driver.PointRef) (driver.RawSample, error) {
	area := strings.ToLower(strings.TrimSpace(p.Address.Area))
	if area != "d" {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(),
			fmt.Sprintf("area %q is not supported (only d)", p.Address.Area), false, nil)
		return failSample(p.ID, e), e
	}
	if p.Address.Offset < 0 || p.Address.Offset > 0x1FFF {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), "D number out of range", false, nil)
		return failSample(p.ID, e), e
	}
	n := p.DataType.Bytes()
	if n <= 0 {
		n = 2
	}
	raw, err := c.readBytes(ctx, p.Address.Offset, n)
	if err != nil {
		return failSample(p.ID, err), err
	}
	if len(raw) < n {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(),
			fmt.Sprintf("reply %d bytes, want %d", len(raw), n), false, nil)
		return failSample(p.ID, e), e
	}
	v, err := value.Decode(raw[:n], p.DataType, effectiveOrder(p.DataType, p.ByteOrder))
	if err != nil {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	return driver.RawSample{PointID: p.ID, Value: v, Quality: model.QualityGood}, nil
}

// Write 明确不支持：写命令的字数语义在两份实现里不一致。
func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	err := driver.E(driver.ErrUnsupported, "write", c.deviceID(),
		"fxserial is read-only (write word-count semantics differ across implementations)", false, nil)
	out := make([]driver.WriteResult, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: err})
	}
	return out, err
}

func (c *conn) readBytes(ctx context.Context, register, n int) ([]byte, error) {
	var out []byte
	for off := 0; off < n; off += fxcodec.MaxBytes {
		m := n - off
		if m > fxcodec.MaxBytes {
			m = fxcodec.MaxBytes
		}
		data, err := c.exchange(ctx, register+off/2, m)
		if err != nil {
			return nil, err
		}
		out = append(out, data...)
	}
	return out, nil
}

func (c *conn) exchange(ctx context.Context, register, bytes int) ([]byte, error) {
	c.link.Lock()
	defer c.link.Unlock()
	if err := c.link.Drain(); err != nil {
		return nil, driver.E(driver.ErrDisconnected, "drain", c.deviceID(), "drain failed", true, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	}
	frame, err := fxcodec.BuildRead(register, bytes)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "encode", c.deviceID(), err.Error(), false, err)
	}
	if err := c.link.Write(frame); err != nil {
		return nil, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "write failed", true, err)
	}
	raw, err := c.readFrame()
	if err != nil {
		return nil, classifyNetErr("read", err)
	}
	data, err := fxcodec.Parse(raw)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	return data, nil
}

func (c *conn) readFrame() ([]byte, error) {
	buf := make([]byte, 0, 32)
	for len(buf) < maxFrame {
		b, err := c.link.ReadFull(1)
		if err != nil {
			return nil, err
		}
		buf = append(buf, b[0])
		if len(buf) == 1 && b[0] == fxcodec.NAK {
			return buf, nil
		}
		if b[0] == fxcodec.ETX && len(buf) >= 4 {
			// ETX 之后再读 2 个校验字符。
			tail, err := c.link.ReadFull(2)
			if err != nil {
				return nil, err
			}
			return append(buf, tail...), nil
		}
	}
	return nil, fmt.Errorf("fxserial: frame exceeds %d bytes", maxFrame)
}

func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.link.Close()
}

func serialDefaults(t model.Transport) model.Transport {
	if t.Kind != "serial" {
		return t
	}
	if t.Baud != 0 || t.DataBits != 0 || t.Parity != "" || t.StopBits != 0 {
		return t
	}
	t.Baud = defaultBaud
	t.DataBits = defaultDataBits
	t.Parity = defaultParity
	t.StopBits = defaultStopBits
	return t
}

func effectiveOrder(t model.DataType, o model.ByteOrder) model.ByteOrder {
	if o != "" && o.Valid() {
		return o
	}
	if t.Bytes() <= 2 {
		return model.OrderBADC
	}
	return model.OrderDCBA
}

func classifyNetErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return driver.E(driver.ErrTimeout, op, "", "network timeout", true, err)
	}
	var te interface{ Timeout() bool }
	if errors.As(err, &te) && te.Timeout() {
		return driver.E(driver.ErrTimeout, op, "", "network timeout", true, err)
	}
	return driver.E(driver.ErrDisconnected, op, "", "link error", true, err)
}

func failSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: model.QualityBad, Err: err}
}
