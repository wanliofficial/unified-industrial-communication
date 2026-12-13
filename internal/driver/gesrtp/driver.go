// Package gesrtp 实现 GE（GE Fanuc / Emerson）SRTP 采集主站。
//
// SRTP 是 SNP 的 TCP 承载：端口 18245，固定 56 字节头，无帧内 CRC（完整性由
// TCP 保证）。建连后先发 56 字节全零帧，PLC 回一条首字节 0x01 的握手应答，
// 之后才能收发读写请求。
//
// # 来源与合规
//
// GE 的字节级规范（GFK-2224/1856/2225）是 NDA-only。本驱动的帧结构依据 CISA
// ICSNPP-GE-SRTP 解析器、公开论文与 Wireshark 解析器还原，属「事实标准」实现；
// 不得在文档或界面上声称它是「GE 公开官方规范」。详见 internal/codec/srtp。
//
// # 能力边界
//
// 只做短帧（56 字节、内联数据 6 字节）的读写：
//   - %R / %AI / %AQ 为 16 位字区；%I/%Q/%M/%T/%S/%G 位区（bool）或字节区；
//   - 一次最多 3 个 16 位字，超过由驱动拆成多条请求；
//   - 不做扩展帧、不做多包应答、不做故障表/时间同步/强制表。
package gesrtp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	srtpcodec "uic/internal/codec/srtp"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

const defaultPort = "18245"

// Driver 是 GE SRTP 主站驱动。
type Driver struct{}

// New 返回默认驱动。
func New() *Driver { return &Driver{} }

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "ge-srtp",
		Name:         "GE SRTP（Series 90 / PACSystems，TCP 18245）",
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
				Placeholder: "192.168.1.10:18245", Scope: "channel"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: []string{"R", "AI", "AQ", "I", "Q", "M", "T", "S", "G"}, Scope: "point",
				Help: "%R/%AI/%AQ 为字区；%I/%Q/%M/%T/%S/%G 的 bool 点位按位访问，非 bool 按字节访问"},
			{Name: "address.offset", Label: "地址（1 起）", Type: "int", Required: true, Scope: "point",
				Help: "现场手册地址是 1 起（%R1 是第一个寄存器），线上为 0 基"},
		},
		Description: "GE SRTP 采集主站（TCP 18245，56 字节短帧，READ/WRITE_SMEM）。" +
			"一手规范为 GE NDA 手册；帧结构依据 CISA ICSNPP-GE-SRTP 解析器与公开论文还原。" +
			"只做 %R/%AI/%AQ 字区与 %I/%Q/%M/%T/%S/%G 位/字节区，单次最多 3 个 16 位字。",
	}
}

// Open 建立 TCP 连接并完成全零帧握手。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	addr := cfg.Channel.Transport.Address
	timeout := cfg.Channel.EffectiveTimeout()
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	stream, err := transport.DialTCP(ctx, addr, timeout)
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "open", cfg.Device.ID, "dial tcp failed", true, err)
	}
	c := &conn{cfg: cfg, stream: stream}
	if err := c.handshake(ctx); err != nil {
		_ = stream.Close()
		return nil, err
	}
	return c, nil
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
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.deviceID(), "connection closed", true, nil)
	}
	_, err := c.readPointLocked(ctx, driver.PointRef{
		ID: "probe", Address: model.Address{Kind: model.AddressRegister, Area: "R", Offset: 1, Bit: -1},
		DataType: model.TypeUint16, ByteOrder: model.OrderBADC,
	})
	return err
}

// handshake 发 56 字节全零帧并校验首字节为 0x01。
func (c *conn) handshake(ctx context.Context) error {
	if err := c.setDeadline(ctx); err != nil {
		return err
	}
	if err := c.stream.Write(srtpcodec.InitFrame()); err != nil {
		return driver.E(driver.ErrDisconnected, "handshake", c.deviceID(), "write init frame failed", true, err)
	}
	buf, err := c.stream.ReadFull(srtpcodec.HeaderLen)
	if err != nil {
		return driver.E(driver.ErrTimeout, "handshake", c.deviceID(), "read init reply failed", true, err)
	}
	if buf[0] != srtpcodec.TypeInitAck {
		return driver.E(driver.ErrProtocol, "handshake", c.deviceID(),
			fmt.Sprintf("unexpected init reply 0x%02X", buf[0]), false, nil)
	}
	return nil
}

func (c *conn) setDeadline(ctx context.Context) error {
	if ds, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		if dl, ok := ctx.Deadline(); ok {
			return ds.SetDeadline(dl)
		}
	}
	return nil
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
			sample, err := c.readPointLocked(ctx, p)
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
	return out, driver.PartialReadError(ok, firstErr)
}

func (c *conn) readPointLocked(ctx context.Context, p driver.PointRef) (driver.RawSample, error) {
	word := p.DataType != model.TypeBool
	area, err := srtpcodec.LookupArea(p.Address.Area, word)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	index, err := addressIndex(p.Address)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}

	if p.DataType == model.TypeBool {
		payload, err := c.roundTrip(ctx, srtpcodec.Request{
			Service: srtpcodec.ServiceRead, Selector: area.Selector, Index: index, Count: 1,
		})
		if err != nil {
			return failSample(p.ID, err), err
		}
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(payload[0] != 0), Quality: model.QualityGood}, nil
	}

	elemBytes := p.DataType.Bytes()
	if elemBytes <= 0 {
		elemBytes = 2
	}
	// 短帧一次最多 3 个 16 位字；字节区按最大 6 字节切。
	chunk := elemBytes
	if word {
		chunk = 6
	}
	if chunk > 6 {
		chunk = 6
	}
	var raw []byte
	for off := 0; off < elemBytes; off += chunk {
		n := elemBytes - off
		if n > chunk {
			n = chunk
		}
		count := uint16(n)
		if word {
			count = uint16((n + 1) / 2)
		}
		payload, err := c.roundTrip(ctx, srtpcodec.Request{
			Service: srtpcodec.ServiceRead, Selector: area.Selector, Index: index + uint16(off), Count: count,
		})
		if err != nil {
			return failSample(p.ID, err), err
		}
		raw = append(raw, payload[:n]...)
	}
	order := effectiveOrder(p.DataType, p.ByteOrder)
	v, err := value.Decode(raw, p.DataType, order)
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
	word := req.DataType != model.TypeBool
	area, err := srtpcodec.LookupArea(req.Address.Area, word)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	index, err := addressIndex(req.Address)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if req.DataType == model.TypeBool {
		payload := byte(0)
		if req.Value.Bool {
			payload = 1
		}
		if err := c.writePayload(ctx, area.Selector, index, 1, []byte{payload}); err != nil {
			return failWrite(req.PointID, err), err
		}
		return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
	}
	order := effectiveOrder(req.DataType, req.ByteOrder)
	data, err := value.Encode(req.Value, req.DataType, order)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	for off := 0; off < len(data); off += 6 {
		n := len(data) - off
		if n > 6 {
			n = 6
		}
		count := uint16(n)
		if word {
			count = uint16((n + 1) / 2)
		}
		if err := c.writePayload(ctx, area.Selector, index+uint16(off), count, data[off:off+n]); err != nil {
			return failWrite(req.PointID, err), err
		}
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

func (c *conn) writePayload(ctx context.Context, selector byte, index, count uint16, data []byte) error {
	_, err := c.roundTrip(ctx, srtpcodec.Request{
		Service: srtpcodec.ServiceWrite, Selector: selector, Index: index, Count: count, Payload: data,
	})
	return err
}

// roundTrip 发一条短帧并读回应答。
func (c *conn) roundTrip(ctx context.Context, req srtpcodec.Request) ([]byte, error) {
	if err := c.setDeadline(ctx); err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", c.deviceID(), err.Error(), false, err)
	}
	seq := c.nextSeq()
	req.Seq = seq
	frame, err := srtpcodec.BuildRequest(req)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", c.deviceID(), err.Error(), false, err)
	}
	if err := c.stream.Write(frame); err != nil {
		return nil, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "write failed", true, err)
	}
	replyRaw, err := c.readFrame()
	if err != nil {
		return nil, classifyNetErr("read", err)
	}
	reply, err := srtpcodec.ParseReply(replyRaw)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	if reply.Seq != seq {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(),
			fmt.Sprintf("reply seq %d, want %d", reply.Seq, seq), false, nil)
	}
	if reply.Status != 0 {
		return nil, driver.E(driver.ErrProtocol, "reply", c.deviceID(),
			fmt.Sprintf("%s (minor 0x%02X)", srtpcodec.StatusText(reply.Status), reply.Minor), false, nil)
	}
	return reply.Payload, nil
}

var seqCounter byte

func (c *conn) nextSeq() byte {
	// 单连接串行事务；序号回绕对 PLC 无影响（短帧不重组）。
	seqCounter++
	return seqCounter
}

func (c *conn) readFrame() ([]byte, error) {
	head, err := c.stream.ReadFull(srtpcodec.HeaderLen)
	if err != nil {
		return nil, err
	}
	n, err := srtpcodec.FrameLen(head)
	if err != nil {
		return nil, err
	}
	if n == srtpcodec.HeaderLen {
		return head, nil
	}
	tail, err := c.stream.ReadFull(n - srtpcodec.HeaderLen)
	if err != nil {
		return nil, err
	}
	return append(head, tail...), nil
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

// addressIndex 把 1 起地址换成 0 基线上索引。
func addressIndex(a model.Address) (uint16, error) {
	if a.Offset < 1 {
		return 0, fmt.Errorf("address %s%d: GE 地址从 1 开始", a.Area, a.Offset)
	}
	if a.Offset > 65536 {
		return 0, fmt.Errorf("address %s%d: 超出 16 位索引", a.Area, a.Offset)
	}
	return uint16(a.Offset - 1), nil
}

// effectiveOrder 给出 GE 的默认字节序：16 位字内小端（BADC），32/64 位按整段
// 小端（DCBA，等价于「低字在前 + 字内小端」）。
func effectiveOrder(t model.DataType, o model.ByteOrder) model.ByteOrder {
	if o != "" && o.Valid() {
		return o
	}
	if t.Bytes() <= 2 {
		return model.OrderBADC
	}
	return model.OrderDCBA
}

func failSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: model.QualityBad, Err: err}
}

func failWrite(id string, err error) driver.WriteResult {
	return driver.WriteResult{PointID: id, Quality: model.QualityBad, Err: err}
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
