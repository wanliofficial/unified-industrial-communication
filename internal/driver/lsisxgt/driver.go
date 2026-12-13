// Package lsisxgt 实现 LS Electric（LS 产电）XGT 系列 PLC 的以太网采集主站。
//
// 传输：XGT dedicated protocol，TCP 2004（UDP 2005 未实现）。
// 地址：直接变量名（%DW100、%MX2764、%MB0），由区字母 + 数据类型推导。
//
// 能力边界：
//   - 单块、单元素读写；不做连续块（TypeContinue）批量读；
//   - 不做 ASCII（Cnet）变体、不做 XGB FEnet 旧协议；
//   - 不做多块请求与写多块。
//
// 单元素而不是批量，是因为「连续读」的应答数据长度字段在不同 CPU 上按字节
// 还是按元素计数并没有二手资料能同时印证；单元素请求的应答长度由数据类型
// 唯一确定，不存在这个歧义。慢一点，但不会把 2 个字当成 1 个字解。
package lsisxgt

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"uic/internal/codec/value"
	xgtcodec "uic/internal/codec/xgt"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// Driver 是 LS XGT 主站驱动。
type Driver struct{}

// New 返回默认驱动。
func New() *Driver { return &Driver{} }

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "lsis-xgt",
		Name:         "LS 产电 XGT（XGK/XGI/XGR/XGB，TCP 2004）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapUnsupported,
			BitAccess: driver.CapSupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10:2004", Scope: "channel"},
			{Name: "labels.cpu", Label: "CPU 型号", Type: "enum", Default: "xgk", Scope: "device",
				Enum: []string{"xgk", "xgi", "xgr", "xgb"},
				Help: "只影响请求头 CPU Info（XGK=0xA0/XGI=0xA4/XGR=0xA8/XGB=0xB0）；PLC 不校验该字段"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "内存", Type: "enum", Required: true,
				Enum: []string{"P", "M", "L", "K", "F", "T", "C", "D", "N", "R"}, Scope: "point",
				Help: "P=IO、M=辅助继电器、L=链接继电器、K=保持、F=特殊、T=定时器、C=计数器、D=数据、N=通信数据、R=文件寄存器"},
			{Name: "address.offset", Label: "地址", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位号", Type: "int", Default: -1, Scope: "point",
				Help: "字设备上的 bool 点位填 0..15；驱动换算为 %MX<字*16+位>"},
		},
		Description: "LS 产电 XGT dedicated protocol 采集主站（TCP 2004，20 字节 Company Header，读 0x54/写 0x58）。" +
			"支持 %P/%M/%L/%K/%F/%T/%C/%D/%N/%R，单块单元素读写。",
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
	return &conn{cfg: cfg, stream: stream, cpu: cpuFromLabel(cfg.Device.Labels["cpu"])}, nil
}

// Close 关闭驱动（无全局资源）。
func (d *Driver) Close() error { return nil }

type conn struct {
	cfg    driver.OpenConfig
	stream transport.Stream
	cpu    byte
	mu     sync.Mutex
	seq    uint16
	closed bool
}

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) Probe(ctx context.Context) error {
	_, err := c.readPoint(ctx, driver.PointRef{
		ID: "probe", Address: model.Address{Kind: model.AddressRegister, Area: "D", Offset: 0, Bit: -1},
		DataType: model.TypeUint16,
	})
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

func (c *conn) readPoint(ctx context.Context, p driver.PointRef) (driver.RawSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		e := driver.E(driver.ErrDisconnected, "read", c.deviceID(), "connection closed", true, nil)
		return failSample(p.ID, e), e
	}
	return c.readPointLocked(ctx, p)
}

func (c *conn) readPointLocked(ctx context.Context, p driver.PointRef) (driver.RawSample, error) {
	addr, dtCode, n, err := c.pointAddress(p.Address, p.DataType)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	payload, err := c.roundTrip(ctx, func(invoke uint16) ([]byte, error) {
		return xgtcodec.BuildRead(invoke, dtCode, addr, 0)
	})
	if err != nil {
		return failSample(p.ID, err), err
	}
	if len(payload.Data) < n {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(),
			fmt.Sprintf("reply %d bytes, want %d", len(payload.Data), n), false, nil)
		return failSample(p.ID, e), e
	}
	if p.DataType == model.TypeBool {
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(payload.Data[0] != 0), Quality: model.QualityGood}, nil
	}
	v, err := value.Decode(payload.Data[:n], p.DataType, effectiveOrder(p.DataType, p.ByteOrder))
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
	addr, dtCode, n, err := c.pointAddress(req.Address, req.DataType)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	var data []byte
	if req.DataType == model.TypeBool {
		b := byte(0)
		if req.Value.Bool {
			b = 1
		}
		data = []byte{b}
	} else {
		data, err = value.Encode(req.Value, req.DataType, effectiveOrder(req.DataType, req.ByteOrder))
		if err != nil {
			e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
			return failWrite(req.PointID, e), e
		}
		if len(data) != n {
			e := driver.E(driver.ErrAddress, "write", c.deviceID(),
				fmt.Sprintf("value %d bytes, address wants %d", len(data), n), false, nil)
			return failWrite(req.PointID, e), e
		}
	}
	if _, err := c.roundTrip(ctx, func(invoke uint16) ([]byte, error) {
		return xgtcodec.BuildWrite(invoke, dtCode, addr, data)
	}); err != nil {
		return failWrite(req.PointID, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// pointAddress 把模型地址转成 XGT 变量名、数据类型码与元素字节数。
func (c *conn) pointAddress(a model.Address, dt model.DataType) (string, uint16, int, error) {
	area := strings.ToUpper(strings.TrimSpace(a.Area))
	if area == "" {
		return "", 0, 0, fmt.Errorf("xgt: address.area is required")
	}
	// 允许用户直接填完整的 %DW100，此时忽略 offset/bit。
	if strings.HasPrefix(area, "%") {
		addr, err := xgtcodec.NormalizeAddress(area)
		if err != nil {
			return "", 0, 0, err
		}
		typ := addr[2]
		code := codeForLetter(typ)
		n := sizeForLetter(typ)
		if dt == model.TypeBool {
			n = 1
		}
		return addr, code, n, nil
	}
	if len(area) != 1 {
		return "", 0, 0, fmt.Errorf("xgt: area %q must be one memory letter", a.Area)
	}
	mem := area[0]
	if dt == model.TypeBool {
		if a.Bit < 0 {
			// 位设备（P/M/L/K/F）可以直接按位号；字设备必须给位号。
			switch mem {
			case 'P', 'M', 'L', 'K', 'F':
				addr, err := xgtcodec.BuildAddress(mem, 'X', a.Offset)
				return addr, xgtcodec.TypeBit, 1, err
			}
			return "", 0, 0, fmt.Errorf("xgt: %s is a word device; bool point needs address.bit", area)
		}
		addr, err := xgtcodec.BitAddress(mem, a.Offset, a.Bit)
		return addr, xgtcodec.TypeBit, 1, err
	}
	code, letter, err := xgtcodec.TypeFor(string(dt), false)
	if err != nil {
		return "", 0, 0, err
	}
	addr, err := xgtcodec.BuildAddress(mem, letter, a.Offset)
	if err != nil {
		return "", 0, 0, err
	}
	return addr, code, dt.Bytes(), nil
}

// roundTrip 发一条请求并读取应答。
func (c *conn) roundTrip(ctx context.Context, build func(invoke uint16) ([]byte, error)) (xgtcodec.Reply, error) {
	if c.closed {
		return xgtcodec.Reply{}, driver.E(driver.ErrDisconnected, "io", c.deviceID(), "connection closed", true, nil)
	}
	if ds, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		if dl, ok := ctx.Deadline(); ok {
			_ = ds.SetDeadline(dl)
		}
	}
	c.seq++
	invoke := c.seq
	frame, err := build(invoke)
	if err != nil {
		return xgtcodec.Reply{}, driver.E(driver.ErrProtocol, "encode", c.deviceID(), err.Error(), false, err)
	}
	// build 固定用 0xA0；按设备标签覆盖 CPU Info。
	frame[12] = c.cpu
	if err := c.stream.Write(frame); err != nil {
		return xgtcodec.Reply{}, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "write failed", true, err)
	}
	head, err := c.stream.ReadFull(xgtcodec.HeaderLen)
	if err != nil {
		return xgtcodec.Reply{}, classifyNetErr("read", err)
	}
	total, err := xgtcodec.FrameLen(head)
	if err != nil {
		return xgtcodec.Reply{}, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	raw := head
	if total > xgtcodec.HeaderLen {
		tail, err := c.stream.ReadFull(total - xgtcodec.HeaderLen)
		if err != nil {
			return xgtcodec.Reply{}, classifyNetErr("read", err)
		}
		raw = append(raw, tail...)
	}
	reply, err := xgtcodec.ParseReply(raw)
	if err != nil {
		return xgtcodec.Reply{}, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	if reply.Invoke != invoke {
		return xgtcodec.Reply{}, driver.E(driver.ErrProtocol, "decode", c.deviceID(),
			fmt.Sprintf("reply invoke %d, want %d", reply.Invoke, invoke), false, nil)
	}
	if reply.Error != 0 {
		return xgtcodec.Reply{}, driver.E(driver.ErrProtocol, "reply", c.deviceID(), xgtcodec.ErrorText(reply.Error), false, nil)
	}
	return reply, nil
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

// effectiveOrder 给出 XGT 的默认字节序：16 位字内小端，32/64 位按整段小端。
func effectiveOrder(t model.DataType, o model.ByteOrder) model.ByteOrder {
	if o != "" && o.Valid() {
		return o
	}
	if t.Bytes() <= 2 {
		return model.OrderBADC
	}
	return model.OrderDCBA
}

func cpuFromLabel(s string) byte {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "xgi":
		return xgtcodec.CPUXGI
	case "xgr":
		return xgtcodec.CPUXGR
	case "xgb":
		return xgtcodec.CPUXGB
	}
	return xgtcodec.CPUXGK
}

func codeForLetter(t byte) uint16 {
	switch t {
	case 'X':
		return xgtcodec.TypeBit
	case 'B':
		return xgtcodec.TypeByte
	case 'W':
		return xgtcodec.TypeWord
	case 'D':
		return xgtcodec.TypeDWord
	case 'L':
		return xgtcodec.TypeLWord
	}
	return xgtcodec.TypeWord
}

func sizeForLetter(t byte) int {
	switch t {
	case 'X', 'B':
		return 1
	case 'W':
		return 2
	case 'D':
		return 4
	case 'L':
		return 8
	}
	return 2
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
