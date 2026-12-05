// Package ineasy 实现汇川（Inovance）EasyNet 私有以太网协议主站驱动。
//
// ============================ 诚实边界 ============================
//
// B 档：逆向实现、未经真机验证。帧格式来自单一逆向博客 + HSL 闭源类名，回环仅证
// codec 契约自洽（sim 镜像），不证明与真机一致。详见 internal/codec/ineasy 包注释。
//
// 分层与其它驱动一致：Meta → conn（事务/错误分类/span 切分）→ codec/ineasy（纯函数
// 编解码）→ link（TCP 透传）。
//
// 地址约定：`kind=register`，`area` 目前仅作点位标识（EasyNet 用扁平地址空间，
// 无分区），`offset` 是设备地址（codec 内 3 字节小端），`length` 决定读字数/写字数。
package ineasy

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"uic/internal/codec/ineasy"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

const defaultGap = 5 * time.Millisecond

// Driver 是 EasyNet 主站驱动。
type Driver struct {
	serial serialport.Opener
}

// New 返回使用真实串口的驱动（EasyNet 通常走 TCP，serial 仅为占位）。
func New() *Driver { return &Driver{} }

// NewWithSerial 返回注入串口实现的驱动（测试用）。
func NewWithSerial(o serialport.Opener) *Driver { return &Driver{serial: o} }

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "ineasy",
		Name:         "汇川 EasyNet（私有以太网协议，逆向）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapUnsupported, // 逆向来源无数值位语义，明确不做
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "PLC 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:6000", Help: "汇川 PLC 的 host:port（省略端口补默认）"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.offset", Label: "设备地址", Type: "int", Required: true, Scope: "point"},
			{Name: "dataType", Label: "数据类型", Type: "enum", Required: true, Scope: "point",
				Enum: []string{"uint16", "uint32", "int32", "float32"}, Help: "决定每点占几个字"},
		},
		Description: "汇川 EasyNet 私有以太网协议主站（逆向、未经真机验证）：扁平地址空间，" +
			"fc=0x01 读 / 0x02 写单 / 0x03 批写，帧头 0xAA 0xBB + len + CRC16-Modbus。",
	}
}

// Open 建链（TCP）。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	l, err := link.Open(ctx, link.Options{
		Proto:  "ineasy",
		Opener: d.serial,
	}, cfg.Channel.Transport, cfg.Channel.EffectiveTimeout(), cfg.Device.ID)
	if err != nil {
		return nil, err
	}
	return &conn{
		link:    l,
		devID:   cfg.Device.ID,
		timeout: cfg.Channel.EffectiveTimeout(),
	}, nil
}

type conn struct {
	link    link.Link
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

// Probe 读地址 0 一个字。
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.devID, "connection closed", false, nil)
	}
	_, err := c.readWords(ctx, 0, 1, "probe")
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
			out = append(out, s)
		}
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

// readSpan 读一个 span。所有点共用起始地址与连续窗口（EasyNet 扁平地址连续读最省）。
func (c *conn) readSpan(ctx context.Context, span driver.ReadSpan) ([]driver.RawSample, error) {
	if len(span.Points) == 0 {
		return nil, nil
	}
	base := span.Points[0].Address.Offset
	// 计算覆盖到的末地址。
	maxEnd := base
	for _, p := range span.Points {
		w := pointWords(p)
		if e := p.Address.Offset + w; e > maxEnd {
			maxEnd = e
		}
	}
	count := maxEnd - base
	if count < 1 {
		return nil, nil
	}
	if count > 120 { // 逆向假设的读上限（单帧 ≤255 字节约束）
		count = 120
	}
	data, err := c.readWords(ctx, uint32(base), count, "read")
	if err != nil {
		// 整段失败：每个点都标错。
		out := make([]driver.RawSample, 0, len(span.Points))
		for _, p := range span.Points {
			out = append(out, errSample(p.ID, err))
		}
		return out, err
	}
	out := make([]driver.RawSample, 0, len(span.Points))
	for _, p := range span.Points {
		byteOff := (p.Address.Offset - base) * 2
		width := pointWords(p) * 2
		if byteOff < 0 || byteOff+width > len(data) {
			out = append(out, errSample(p.ID, driver.E(driver.ErrInternal, "decode", p.ID, "窗口越界", false, nil)))
			continue
		}
		raw := data[byteOff : byteOff+width]
		v, err := value.Decode(raw, p.DataType, easyOrder(width, p.ByteOrder))
		if err != nil {
			out = append(out, errSample(p.ID, driver.E(driver.ErrProtocol, "decode", p.ID, err.Error(), false, err)))
			continue
		}
		out = append(out, driver.RawSample{PointID: p.ID, Value: v, Quality: model.QualityGood})
	}
	return out, nil
}

// readWords 读 [addr, addr+count-1] 一段字，返回小端规范化字节（每字 2 字节）。
func (c *conn) readWords(ctx context.Context, addr uint32, count int, op string) ([]byte, error) {
	frame, err := ineasy.BuildRead(addr, uint16(count))
	if err != nil {
		return nil, driver.E(driver.ErrAddress, op, c.devID, err.Error(), false, err)
	}
	resp, err := c.exchange(ctx, frame, op)
	if err != nil {
		return nil, err
	}
	words := resp.Words()
	if len(words) != count {
		return nil, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("应答回 %d 字，请求 %d 字", len(words), count), true, nil)
	}
	data := make([]byte, 0, count*2)
	for _, w := range words {
		data = append(data, byte(w), byte(w>>8)) // 小端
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
	words := reqWords(req)
	if words > 120 {
		err := driver.E(driver.ErrAddress, "write", c.devID,
			fmt.Sprintf("%s 占 %d 字，一帧最多 120", req.DataType, words), false, nil)
		return writeFail(req, err), err
	}
	data, err := value.Encode(req.Value, req.DataType, easyOrder(words*2, req.ByteOrder))
	if err != nil {
		if errors.Is(err, value.ErrRange) {
			err = driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
		} else {
			err = driver.E(driver.ErrUnsupported, "write", c.devID, err.Error(), false, err)
		}
		return writeFail(req, err), err
	}
	addr := uint32(req.Address.Offset)
	var frame []byte
	if words == 1 {
		// data 已是线上小端字节，取回数值交给 BuildWriteSingle（其内部再写小端）。
		frame, err = ineasy.BuildWriteSingle(addr, le16(data))
	} else {
		// data 已是线上小端字节（Encode 配 BADC），直接作为批写数据。
		frame, err = ineasy.BuildWriteMulti(addr, data)
	}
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

func (c *conn) exchange(ctx context.Context, frame []byte, op string) (ineasy.Response, error) {
	c.link.Lock()
	defer c.link.Unlock()

	select {
	case <-ctx.Done():
		return ineasy.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
	case <-time.After(defaultGap):
	}
	_ = c.link.Drain()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	} else {
		_ = c.link.SetDeadline(time.Now().Add(c.deadline()))
	}

	if err := c.link.Write(frame); err != nil {
		return ineasy.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "write failed", true, err)
	}
	// 按 len 域读全帧：先读头部 4 字节拿 len，再读剩余。
	head, err := c.link.ReadFull(headerLen)
	if err != nil {
		return ineasy.Response{}, classify(op, c.devID, err)
	}
	n := int(head[2]) | int(head[3])<<8
	rest, err := c.link.ReadFull(n + crcLen)
	if err != nil {
		return ineasy.Response{}, classify(op, c.devID, err)
	}
	raw := append(head, rest...)
	resp, err := ineasy.ParseResponse(raw)
	if err != nil {
		return ineasy.Response{}, classify(op, c.devID, err)
	}
	return resp, nil
}

// headerLen / crcLen 是 EasyNet 帧头与 CRC 字节数。
const (
	headerLen = 4
	crcLen    = 2
)

func (c *conn) deadline() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return 3 * time.Second
}

func classify(op, devID string, err error) error {
	if isTimeout(err) {
		return driver.E(driver.ErrTimeout, op, devID,
			"无应答；检查 PLC 是否在链接模式、地址与端口", true, err)
	}
	return driver.E(driver.ErrDisconnected, op, devID, "read failed", true, err)
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

func orderFor(n int, order model.ByteOrder) model.ByteOrder {
	if order != "" {
		return order
	}
	if n >= 8 {
		return model.OrderDCBA
	}
	return model.OrderCDAB
}

// easyOrder EasyNet 字序：ADR 记「16 位低字节在前」，多字按低字在前（CDAB 字序），
// 二者合成即相对大端 ABCD 的完全反序 DCBA。value 编解码按大端解释，故用 DCBA
// 才既对单个 uint16（两字节反转 = 小端），也对多字（低字在前、每字小端）。
// 若用户显式指定字节序则尊重。**此字序为逆向假设，未经真机验证。**
func easyOrder(n int, order model.ByteOrder) model.ByteOrder {
	if order != "" {
		return order
	}
	return model.OrderDCBA
}

// le16 把线上小端字节（data 已是 Encode 配 BADC 的结果）还原成数值。
func le16(data []byte) uint16 {
	return uint16(data[1])<<8 | uint16(data[0])
}

func pointWords(p driver.PointRef) int {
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
	return false
}
