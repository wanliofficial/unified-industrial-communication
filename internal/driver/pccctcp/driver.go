package pccctcp

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// Driver 是 PCCC over SLC Ethernet 驱动。
type Driver struct{}

// New 返回默认驱动。
func New() *Driver { return &Driver{} }

// Meta 声明 PCCC over SLC Ethernet 能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "pccc-tcp",
		Name:         "Allen-Bradley PCCC / SLC Ethernet (TCP 44818)",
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
				Placeholder: "192.168.1.10:44818", Scope: "channel"},
			{Name: "labels.options", Label: "扩展选项", Type: "string", Scope: "device",
				Placeholder: "station=0",
				Help:        "逗号分隔：station=从站号（默认 0）。TCP 不做 DF1 链路层，BCC/CRC 不适用。"},
		},
		Description: "罗克韦尔 SLC 500/5 以太网模块 PCCC 采集，TCP 44818，复用 EtherNet/IP SendRRData 封装头",
	}
}

// Open 建立 TCP 连接并构造 conn。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	addr := cfg.Channel.Transport.Address
	timeout := time.Duration(0)
	if dl, ok := ctx.Deadline(); ok {
		timeout = time.Until(dl)
	} else {
		timeout = cfg.Channel.EffectiveTimeout()
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	stream, err := transport.DialTCP(ctx, addr, timeout)
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "open", cfg.Device.ID, "dial tcp failed", true, err)
	}
	return &conn{cfg: cfg, stream: stream}, nil
}

func (d *Driver) Close() error { return nil }

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) Probe(ctx context.Context) error {
	pdu, err := encodeReadPDU(pccccodec.LogicalAddr{File: 7, FileType: 0x89, Bit: -1}, 1)
	if err != nil {
		return driver.E(driver.ErrInternal, "probe", c.deviceID(), err.Error(), false, err)
	}
	_, err = c.roundTrip(ctx, pdu)
	return err
}

func (c *conn) checkOpen(op string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, op, c.deviceID(), "connection closed", true, nil)
	}
	return nil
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
	la, err := pccccodec.LogicalAddrFromModel(p.Address)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	boolPoint := p.DataType == model.TypeBool || p.Address.Bit >= 0
	count := p.Length
	if boolPoint || count < 1 {
		count = 1
	}
	pdu, err := encodeReadPDU(la, byte(count))
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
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
	val, err := pccccodec.DecodeWords(payload[:need], p.DataType, p.ByteOrder)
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
	if req.DataType == model.TypeBool || req.Address.Bit >= 0 {
		e := driver.E(driver.ErrUnsupported, "write", c.deviceID(),
			"PCCC 位写需读-改-写，暂未实现；请改配整字地址", false, nil)
		return failWrite(req.PointID, e), e
	}
	la, err := pccccodec.LogicalAddrFromModel(req.Address)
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
	dataLE, err := pccccodec.EncodeWords(req.Value, req.DataType)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if len(dataLE) != count*2 {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(),
			fmt.Sprintf("值 %d 字节与地址 %d 字不匹配", len(dataLE), count), false, nil)
		return failWrite(req.PointID, e), e
	}
	pdu, err := encodeWritePDU(la, byte(count), dataLE)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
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
	return c.stream.Close()
}

func failSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: model.QualityBad, Err: err}
}

func failWrite(id string, err error) driver.WriteResult {
	return driver.WriteResult{PointID: id, Quality: model.QualityBad, Err: err}
}
