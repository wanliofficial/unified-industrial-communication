// Package ppi 实现 Siemens S7-200 PPI 主站。
//
// 传输：串口（RS-485，出厂 9600-8-E-1）或串口服务器 TCP 透传。
// 事务：SD2(S7-Job) → E5；SD1(Poll) → SD2(S7-AckData)。
//
// 依据：blmz/s7-200-simulator（从站）与 humbertogamez23/open-ppi-bridge
// （主站）两份独立实现的帧格式与 S7 PDU 一致。只做基础区域 I/Q/M/V/SM/S/
// AI/AQ 的字节/位读写；不做上载/下载、RUN/STOP、时钟与多主站仲裁。
package ppi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	ppicodec "uic/internal/codec/ppi"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

const (
	defaultTCPPort  = "5000"
	defaultBaud     = 9600
	defaultDataBits = 8
	defaultParity   = "even"
	defaultStopBits = 1
	maxBytes        = 200
)

// Driver 是 S7-200 PPI 主站。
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
		ID:           "ppi",
		Name:         "Siemens S7-200 PPI（串口 / 串口服务器）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"serial", "tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
			BitAccess: driver.CapSupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "RS-485 适配器串口路径"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: defaultBaud, Scope: "channel",
				Help: "S7-200 出厂 9600；须与 PLC 系统块一致"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: defaultDataBits, Scope: "channel",
				Help: "出厂 8 位"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: defaultParity, Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "出厂偶校验"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: defaultStopBits, Scope: "channel"},
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:5000", Help: "串口服务器/PPI 网关的 host:port"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: []string{"i", "q", "m", "v", "sm", "s", "ai", "aq"}, Scope: "point",
				Help: "I/Q/M/V/SM/S 的 offset 是字节偏移；AI/AQ 每字 2 字节。bool 点位需要 bit"},
			{Name: "address.offset", Label: "字节偏移", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位号", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "Siemens S7-200 PPI 主站（SD2 S7-Job → E5 → SD1 Poll → SD2 AckData）。" +
			"支持 I/Q/M/V/SM/S/AI/AQ 字节与位读写；不做上载/下载、RUN/STOP、时钟。",
	}
}

// Open 建链。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	da, err := stationOf(cfg.Device)
	if err != nil {
		return nil, err
	}
	l, err := link.Open(ctx, link.Options{
		Proto:       "ppi",
		DefaultPort: defaultTCPPort,
		Opener:      d.serial,
	}, serialDefaults(cfg.Channel.Transport), cfg.Channel.EffectiveTimeout(), cfg.Device.ID)
	if err != nil {
		return nil, err
	}
	return &conn{cfg: cfg, link: l, da: da}, nil
}

// Close 关闭驱动（无全局资源）。
func (d *Driver) Close() error { return nil }

type conn struct {
	cfg  driver.OpenConfig
	link link.Link
	da   byte
	sa   byte
	mu   sync.Mutex
	seq  uint16
}

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.readLocked(ctx, ppicodec.AreaM, 0, 1, true)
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
	area, err := areaOf(p.Address.Area)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	if p.Address.Offset < 0 || p.Address.Offset > 0xFFFF {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), "offset out of 16 bits", false, nil)
		return failSample(p.ID, e), e
	}
	if p.DataType == model.TypeBool {
		bit := p.Address.Bit
		if bit < 0 || bit > 7 {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), "bool point needs address.bit 0..7", false, nil)
			return failSample(p.ID, e), e
		}
		data, err := c.readLocked(ctx, area, p.Address.Offset*8+bit, 1, true)
		if err != nil {
			return failSample(p.ID, err), err
		}
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(len(data) > 0 && data[0] != 0), Quality: model.QualityGood}, nil
	}
	n := p.DataType.Bytes()
	if n <= 0 {
		n = 1
	}
	raw, err := c.readLocked(ctx, area, p.Address.Offset*8, n, false)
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

func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	results := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for _, req := range reqs {
		res, err := c.writeOneLocked(ctx, req)
		results = append(results, res)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return results, firstErr
}

func (c *conn) writeOneLocked(ctx context.Context, req driver.WriteRequest) (driver.WriteResult, error) {
	area, err := areaOf(req.Address.Area)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if req.DataType == model.TypeBool {
		bit := req.Address.Bit
		if bit < 0 || bit > 7 {
			e := driver.E(driver.ErrAddress, "write", c.deviceID(), "bool point needs address.bit 0..7", false, nil)
			return failWrite(req.PointID, e), e
		}
		v := byte(0)
		if req.Value.Bool {
			v = 1
		}
		if err := c.writeLocked(ctx, area, req.Address.Offset*8+bit, 1, true, []byte{v}); err != nil {
			return failWrite(req.PointID, err), err
		}
		return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
	}
	data, err := value.Encode(req.Value, req.DataType, effectiveOrder(req.DataType, req.ByteOrder))
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if err := c.writeLocked(ctx, area, req.Address.Offset*8, len(data), false, data); err != nil {
		return failWrite(req.PointID, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

func (c *conn) readLocked(ctx context.Context, area byte, bitOffset, count int, bit bool) ([]byte, error) {
	var out []byte
	for off := 0; off < count; off += maxBytes {
		n := count - off
		if n > maxBytes {
			n = maxBytes
		}
		pdu, err := ppicodec.BuildRead(area, bitOffset+off*(map[bool]int{true: 1, false: 8}[bit]), n, c.nextSeq(), bit)
		if err != nil {
			return nil, driver.E(driver.ErrAddress, "encode", c.deviceID(), err.Error(), false, err)
		}
		rep, err := c.transact(ctx, pdu)
		if err != nil {
			return nil, err
		}
		data, err := ppicodec.ParseReadData(rep)
		if err != nil {
			return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
		}
		out = append(out, data...)
	}
	return out, nil
}

func (c *conn) writeLocked(ctx context.Context, area byte, bitOffset, count int, bit bool, data []byte) error {
	pdu, err := ppicodec.BuildWrite(area, bitOffset, count, c.nextSeq(), bit, data)
	if err != nil {
		return driver.E(driver.ErrAddress, "encode", c.deviceID(), err.Error(), false, err)
	}
	rep, err := c.transact(ctx, pdu)
	if err != nil {
		return err
	}
	if err := ppicodec.ParseWriteResult(rep); err != nil {
		return driver.E(driver.ErrProtocol, "write", c.deviceID(), err.Error(), false, err)
	}
	return nil
}

// transact 走一次两步式事务：SD2(Job) → E5 → SD1(Poll) → SD2(AckData)。
func (c *conn) transact(ctx context.Context, pdu []byte) ([]byte, error) {
	c.link.Lock()
	defer c.link.Unlock()
	if err := c.link.Drain(); err != nil {
		return nil, driver.E(driver.ErrDisconnected, "drain", c.deviceID(), "drain failed", true, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	}
	frame, err := ppicodec.BuildSD2(c.da, c.sa, ppicodec.FCJob, pdu)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", c.deviceID(), err.Error(), false, err)
	}
	if err := c.link.Write(frame); err != nil {
		return nil, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "write failed", true, err)
	}
	first, err := c.readOne()
	if err != nil {
		return nil, classifyNetErr("read", err)
	}
	if first == ppicodec.ACK {
		if err := c.link.Write(ppicodec.BuildSD1(c.da, c.sa, ppicodec.FCPoll)); err != nil {
			return nil, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "poll failed", true, err)
		}
		first, err = c.readOne()
		if err != nil {
			return nil, classifyNetErr("read", err)
		}
	}
	raw, err := c.readFrameFrom(first)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	rep, err := ppicodec.ParseSD2(raw)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	if rep.DA != c.sa || rep.SA != c.da {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(),
			fmt.Sprintf("reply DA/SA %d/%d, want %d/%d", rep.DA, rep.SA, c.sa, c.da), false, nil)
	}
	return rep.PDU, nil
}

func (c *conn) readOne() (byte, error) {
	b, err := c.link.ReadFull(1)
	if err != nil || len(b) == 0 {
		return 0, err
	}
	return b[0], nil
}

func (c *conn) readFrameFrom(first byte) ([]byte, error) {
	buf := []byte{first}
	for {
		n, ok := ppicodec.FrameLen(buf)
		if ok {
			if n == 1 && first == ppicodec.ACK {
				return nil, fmt.Errorf("ppi: got E5 where SD2 expected")
			}
			if len(buf) < n {
				rest, err := c.link.ReadFull(n - len(buf))
				if err != nil {
					return nil, err
				}
				buf = append(buf, rest...)
			}
			return buf[:n], nil
		}
		if first != ppicodec.SD2 {
			return nil, fmt.Errorf("ppi: unexpected response byte 0x%02X", first)
		}
		more, err := c.link.ReadFull(1)
		if err != nil {
			return nil, err
		}
		buf = append(buf, more[0])
	}
}

func (c *conn) nextSeq() uint16 {
	c.seq++
	return c.seq
}

func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.link.Close()
}

func areaOf(s string) (byte, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "i":
		return ppicodec.AreaI, nil
	case "q":
		return ppicodec.AreaQ, nil
	case "m":
		return ppicodec.AreaM, nil
	case "v":
		return ppicodec.AreaV, nil
	case "sm":
		return ppicodec.AreaSM, nil
	case "s":
		return ppicodec.AreaS, nil
	case "ai", "aiw":
		return ppicodec.AreaAI, nil
	case "aq", "aqw":
		return ppicodec.AreaAQ, nil
	}
	return 0, fmt.Errorf("ppi: unknown area %q (i/q/m/v/sm/s/ai/aq)", s)
}

func stationOf(dev model.Device) (byte, error) {
	if dev.UnitID < 0 || dev.UnitID > 126 {
		return 0, driver.E(driver.ErrAddress, "open", dev.ID, "unitId must be 0..126", false, nil)
	}
	return byte(dev.UnitID), nil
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

func failWrite(id string, err error) driver.WriteResult {
	return driver.WriteResult{PointID: id, Quality: model.QualityBad, Err: err}
}
