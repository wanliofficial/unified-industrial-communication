// Package toyopuc 实现 TOYOPUC Computer Link 的以太网主站。
//
// 只做基础区读写：
//   - 字区 D/R/S/N（0x1C/0x1D）；
//   - 位区 M/X/Y/L/K/V/P/T/C（0x20/0x21）。
//
// 扩展区（EP/EK/EV/…、EB/FR）与多点/中继命令未做。地址编码取自
// fa-yoshinobu/plc-comm-computerlink-dotnet 的 WordBase/BitBase 表，帧格式与
// Hanker-13/toyopuc 的 Go 实现交叉一致。
package toyopuc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	tpcodec "uic/internal/codec/toyopuc"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// Driver 是 TOYOPUC Computer Link 主站。
type Driver struct{}

// New 返回默认驱动。
func New() *Driver { return &Driver{} }

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "toyopuc",
		Name:         "TOYOPUC（捷太格特 / 丰田工机，Computer Link TCP）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
			BitAccess: driver.CapSupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10:5000", Scope: "channel",
				Help: "TOYOPUC 以太网 Computer Link 的 host:port（以 PLC 侧设置为准）"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: []string{"d", "r", "s", "n", "m", "x", "y", "l", "k", "v", "p", "t", "c"}, Scope: "point",
				Help: "字区 d/r/s/n；位区 m/x/y/l/k/v/p/t/c。字区上的 bool 需给位号（读整字取位），写位不支持"},
			{Name: "address.offset", Label: "序号", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位号", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "TOYOPUC Computer Link 主站（TCP）。帧 FT/RC/Length/CMD；" +
			"字区 0x1C/0x1D、位区 0x20/0x21；D/R/S/N 与 M/X/Y/L/K/V/P/T/C。" +
			"扩展区、多点/中继命令未实现。",
	}
}

// Open 建立 TCP 连接。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	timeout := cfg.Channel.EffectiveTimeout()
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	stream, err := transport.DialTCP(ctx, cfg.Channel.Transport.Address, timeout)
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "open", cfg.Device.ID, "dial tcp failed", true, err)
	}
	return &conn{cfg: cfg, stream: stream}, nil
}

// Close 关闭驱动（无全局资源）。
func (d *Driver) Close() error { return nil }

type conn struct {
	cfg    driver.OpenConfig
	stream transport.Stream
	mu     sync.Mutex
	closed bool
}

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.readWordsLocked(ctx, areaWord["d"], 0, 1)
	return err
}

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "read", c.deviceID(), "connection closed", true, nil)
	}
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
	if base, ok := areaBit[area]; ok {
		if p.DataType != model.TypeBool {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), "bit area needs a bool point", false, nil)
			return failSample(p.ID, e), e
		}
		if p.Address.Offset < 0 || p.Address.Offset > 0xFFFF {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), "bit index out of 16 bits", false, nil)
			return failSample(p.ID, e), e
		}
		addr, err := tpcodec.BuildBitRead(base + p.Address.Offset)
		if err != nil {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
			return failSample(p.ID, e), e
		}
		rep, err := c.roundTrip(ctx, addr)
		if err != nil {
			return failSample(p.ID, err), err
		}
		if len(rep.Data) < 1 {
			e := driver.E(driver.ErrProtocol, "read", c.deviceID(), "empty bit reply", false, nil)
			return failSample(p.ID, e), e
		}
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(rep.Data[0] != 0), Quality: model.QualityGood}, nil
	}

	base, ok := areaWord[area]
	if !ok {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(),
			fmt.Sprintf("unknown area %q", p.Address.Area), false, nil)
		return failSample(p.ID, e), e
	}
	if p.Address.Offset < 0 || p.Address.Offset > 0xFFFF {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), "word index out of 16 bits", false, nil)
		return failSample(p.ID, e), e
	}
	n := p.DataType.Bytes()
	if p.DataType == model.TypeBool || n <= 0 {
		n = 2
	}
	words := (n + 1) / 2
	raw, err := c.readWordsLocked(ctx, base, p.Address.Offset, words)
	if err != nil {
		return failSample(p.ID, err), err
	}
	if p.DataType == model.TypeBool {
		bit := p.Address.Bit
		if bit < 0 || bit > 15 {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), "bool point on a word area needs address.bit 0..15", false, nil)
			return failSample(p.ID, e), e
		}
		word := uint16(raw[0]) | uint16(raw[1])<<8
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(word&(1<<uint(bit)) != 0), Quality: model.QualityGood}, nil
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
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "connection closed", true, nil)
	}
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
	area := strings.ToLower(strings.TrimSpace(req.Address.Area))
	if base, ok := areaBit[area]; ok {
		if req.DataType != model.TypeBool {
			e := driver.E(driver.ErrAddress, "write", c.deviceID(), "bit area needs a bool value", false, nil)
			return failWrite(req.PointID, e), e
		}
		frame, err := tpcodec.BuildBitWrite(base+req.Address.Offset, req.Value.Bool)
		if err != nil {
			e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
			return failWrite(req.PointID, e), e
		}
		if _, err := c.roundTrip(ctx, frame); err != nil {
			return failWrite(req.PointID, err), err
		}
		return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
	}
	base, ok := areaWord[area]
	if !ok {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(),
			fmt.Sprintf("unknown area %q", req.Address.Area), false, nil)
		return failWrite(req.PointID, e), e
	}
	if req.DataType == model.TypeBool || req.Address.Bit >= 0 {
		e := driver.E(driver.ErrUnsupported, "write", c.deviceID(),
			"bit write on a word area needs read-modify-write; use a bit area or write the whole word", false, nil)
		return failWrite(req.PointID, e), e
	}
	data, err := value.Encode(req.Value, req.DataType, effectiveOrder(req.DataType, req.ByteOrder))
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if len(data)%2 != 0 {
		data = append(data, 0)
	}
	frame, err := tpcodec.BuildWriteWord(base+req.Address.Offset, data)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if _, err := c.roundTrip(ctx, frame); err != nil {
		return failWrite(req.PointID, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

func (c *conn) readWordsLocked(ctx context.Context, base, offset, words int) ([]byte, error) {
	var out []byte
	for off := 0; off < words; off += tpcodec.MaxWords {
		n := words - off
		if n > tpcodec.MaxWords {
			n = tpcodec.MaxWords
		}
		frame, err := tpcodec.BuildReadWord(base+offset+off, n)
		if err != nil {
			return nil, driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		}
		rep, err := c.roundTrip(ctx, frame)
		if err != nil {
			return nil, err
		}
		out = append(out, rep.Data...)
	}
	return out, nil
}

func (c *conn) roundTrip(ctx context.Context, request []byte) (tpcodec.Response, error) {
	if ds, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		if dl, ok := ctx.Deadline(); ok {
			_ = ds.SetDeadline(dl)
		}
	}
	if err := c.stream.Write(request); err != nil {
		return tpcodec.Response{}, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "write failed", true, err)
	}
	head, err := c.stream.ReadFull(4)
	if err != nil {
		return tpcodec.Response{}, classifyNetErr("read", err)
	}
	length := int(head[2]) | int(head[3])<<8
	if length < 1 || length > 0xFFFF {
		return tpcodec.Response{}, driver.E(driver.ErrProtocol, "decode", c.deviceID(), "bad length field", false, nil)
	}
	tail, err := c.stream.ReadFull(length)
	if err != nil {
		return tpcodec.Response{}, classifyNetErr("read", err)
	}
	rep, err := tpcodec.Parse(append(head, tail...))
	if err != nil {
		return tpcodec.Response{}, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	if rep.RC != 0 {
		return tpcodec.Response{}, driver.E(driver.ErrProtocol, "reply", c.deviceID(),
			fmt.Sprintf("RC 0x%02X: %s", rep.RC, tpcodec.ErrorText(rep.RC)), false, nil)
	}
	return rep, nil
}

func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.stream.Close()
}

// 区基址（来自 C# 实现的 WordBase/BitBase）。
var (
	areaWord = map[string]int{"d": 0x1000, "r": 0x0800, "s": 0x0200, "n": 0x0600}
	areaBit  = map[string]int{
		"m": 0x1800, "x": 0x1000, "y": 0x1000, "l": 0x0800,
		"k": 0x0200, "v": 0x0500, "p": 0x0000, "t": 0x0600, "c": 0x0600,
	}
)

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
	return driver.E(driver.ErrDisconnected, op, "", "network error", true, err)
}

func failSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: model.QualityBad, Err: err}
}

func failWrite(id string, err error) driver.WriteResult {
	return driver.WriteResult{PointID: id, Quality: model.QualityBad, Err: err}
}
