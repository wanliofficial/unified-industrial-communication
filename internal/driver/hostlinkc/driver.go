// Package hostlinkc 实现 Omron Host Link **C-mode**（RR/RD/WD… 命令集）主站。
//
// 与 hostlink（FINS 帧）是两套命令集，共用的只有 `@ … * CR` 信封与 FCS：
// C-mode 的地址/数量是 4 位十进制，写命令没有数量字段，读应答的结束码在
// 头码之后。两者做成两个驱动，避免每个字段都要先判断「现在走哪套」。
//
// 依据：OMRON W342-E1-14 第 2-2 节（帧格式、FCS）与第 4-3 节（命令格式）。
//
// 能力边界：
//   - 读：CIO/LR/HR/DM/AR 字区（RR/RL/RH/RD/RJ）与定时器/计数器 PV（RC）、
//     完成标志（RG）；
//   - 写：CIO/LR/HR/DM/AR（WR/WL/WH/WD/WJ）与 T/C PV（WC）；
//   - EM 区（RE/WE）未做：命令里 bank 字段的位序在手册图里与文本描述不一致，
//     不猜；布尔写入未做（C-mode 没有位写命令，读改写会覆盖同字邻位）。
package hostlinkc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	hlcodec "uic/internal/codec/hostlink"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

const (
	defaultTCPPort  = "2000"
	defaultBaud     = 9600
	defaultDataBits = 7
	defaultParity   = "even"
	defaultStopBits = 2
	maxFrame        = 131
)

// Driver 是 Host Link C-mode 主站。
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
		ID:           "hostlink-cmode",
		Name:         "Omron Host Link C-mode（RR/RD/WD…）",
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
				Placeholder: "/dev/ttyUSB0", Help: "串口承载时必填；TCP 承载留空"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: defaultBaud, Scope: "channel",
				Help: "出厂 9600；必须与 PLC 上位链接端口设置一致"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: defaultDataBits, Scope: "channel",
				Help: "6/7 位均可（整帧可打印 ASCII）；出厂 7 位"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: defaultParity, Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "出厂偶校验；改错会「能发不能收」"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: defaultStopBits, Scope: "channel"},
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:2000", Help: "串口服务器/以太网单元的 host:port"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: []string{"cio", "lr", "hr", "dm", "ar", "tc", "status"}, Scope: "point",
				Help: "cio=RR/WR、lr=RL/WL、hr=RH/WH、dm=RD/WD、ar=RJ/WJ；tc=定时器/计数器 PV（RC/WC）；status=完成标志（RG，只读）"},
			{Name: "address.offset", Label: "地址", Type: "int", Required: true, Scope: "point",
				Help: "4 位十进制；tc 区填定时器/计数器号（计数器 = 实际号 + 2048）"},
			{Name: "address.bit", Label: "位号", Type: "int", Default: -1, Scope: "point",
				Help: "字区上的 bool 点位填 0..15（读整字取位）；写位不支持"},
		},
		Description: "Omron Host Link C-mode 主站（串口 / 串口服务器 TCP 透传）。" +
			"读 RR/RL/RH/RD/RJ/RC/RG，写 WR/WL/WH/WD/WJ/WC；地址与数量为 4 位十进制。" +
			"EM 区、位写、多帧命令未做。",
	}
}

// Open 建链。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	unit, err := unitOf(cfg.Device)
	if err != nil {
		return nil, err
	}
	l, err := link.Open(ctx, link.Options{
		Proto:       "hostlink-cmode",
		DefaultPort: defaultTCPPort,
		Opener:      d.serial,
	}, serialDefaults(cfg.Channel.Transport), cfg.Channel.EffectiveTimeout(), cfg.Device.ID)
	if err != nil {
		return nil, err
	}
	return &conn{cfg: cfg, link: l, unit: unit}, nil
}

// Close 关闭驱动（无全局资源）。
func (d *Driver) Close() error { return nil }

type conn struct {
	cfg  driver.OpenConfig
	link link.Link
	unit byte
	mu   sync.Mutex
}

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _, err := c.exchange(ctx, "RD", 0, 1, nil)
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
	area, err := lookupArea(p.Address.Area)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	if p.Address.Offset < 0 || p.Address.Offset > 9999 {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), "offset out of 0000..9999", false, nil)
		return failSample(p.ID, e), e
	}
	if area.readCode == "" {
		e := driver.E(driver.ErrUnsupported, "read", c.deviceID(), "area is write-only", false, nil)
		return failSample(p.ID, e), e
	}
	elemBytes := p.DataType.Bytes()
	if p.DataType == model.TypeBool || area.status {
		elemBytes = 2
	}
	if elemBytes <= 0 {
		elemBytes = 2
	}
	words := (elemBytes + 1) / 2
	if words < 1 {
		words = 1
	}
	var raw []byte
	for off := 0; off < words; off += hlcodec.CMaxWords {
		n := words - off
		if n > hlcodec.CMaxWords {
			n = hlcodec.CMaxWords
		}
		data, end, err := c.exchange(ctx, area.readCode, p.Address.Offset+off, n, nil)
		if err != nil {
			return failSample(p.ID, err), err
		}
		if end != 0 {
			e := driver.E(driver.ErrProtocol, "read", c.deviceID(),
				fmt.Sprintf("%s: end code 0x%02X (%s)", area.readCode, end, hlcodec.CEndText(end)), false, nil)
			return failSample(p.ID, e), e
		}
		raw = append(raw, data...)
	}
	if p.DataType == model.TypeBool {
		word := uint16(raw[0]) | uint16(raw[1])<<8
		bit := p.Address.Bit
		if area.status && bit < 0 {
			bit = 0
		}
		if bit < 0 || bit > 15 {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), "bool point on a word area needs address.bit 0..15", false, nil)
			return failSample(p.ID, e), e
		}
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(word&(1<<uint(bit)) != 0), Quality: model.QualityGood}, nil
	}
	if len(raw) < elemBytes {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(),
			fmt.Sprintf("reply %d bytes, want %d", len(raw), elemBytes), false, nil)
		return failSample(p.ID, e), e
	}
	v, err := value.Decode(raw[:elemBytes], p.DataType, effectiveOrder(p.DataType, p.ByteOrder))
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
	area, err := lookupArea(req.Address.Area)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID(), err.Error(), false, err)
		return failWrite(req.PointID, e), e
	}
	if req.DataType == model.TypeBool || req.Address.Bit >= 0 {
		e := driver.E(driver.ErrUnsupported, "write", c.deviceID(),
			"C-mode has no bit write; write the whole word)", false, nil)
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
	_, end, err := c.exchange(ctx, area.writeCode, req.Address.Offset, 0, data)
	if err != nil {
		return failWrite(req.PointID, err), err
	}
	if end != 0 {
		e := driver.E(driver.ErrProtocol, "write", c.deviceID(),
			fmt.Sprintf("%s: end code 0x%02X (%s)", area.writeCode, end, hlcodec.CEndText(end)), false, nil)
		return failWrite(req.PointID, e), e
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// Close 关闭链路。
func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.link.Close()
}

// exchange 走一次「排空 → 发送 → 收帧」。
func (c *conn) exchange(ctx context.Context, code string, begin, count int, writeData []byte) ([]byte, byte, error) {
	c.link.Lock()
	defer c.link.Unlock()
	if err := c.link.Drain(); err != nil {
		return nil, 0, driver.E(driver.ErrDisconnected, "drain", c.deviceID(), "drain failed", true, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	}
	var frame []byte
	var err error
	if writeData != nil {
		frame, err = hlcodec.BuildCWrite(c.unit, code, begin, writeData)
	} else {
		frame, err = hlcodec.BuildCRead(c.unit, code, begin, count)
	}
	if err != nil {
		return nil, 0, driver.E(driver.ErrProtocol, "encode", c.deviceID(), err.Error(), false, err)
	}
	if err := c.link.Write(frame); err != nil {
		return nil, 0, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "write failed", true, err)
	}
	raw, err := c.readFrame()
	if err != nil {
		return nil, 0, classifyNetErr("read", err)
	}
	resp, err := hlcodec.ParseCResponse(raw)
	if err != nil {
		return nil, 0, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	if resp.Unit != c.unit {
		return nil, 0, driver.E(driver.ErrProtocol, "decode", c.deviceID(),
			fmt.Sprintf("reply from unit %d, want %d", resp.Unit, c.unit), false, nil)
	}
	return resp.Data, resp.End, nil
}

// readFrame 逐字节收帧，直到 `*` 后跟 CR。
func (c *conn) readFrame() ([]byte, error) {
	buf := make([]byte, 0, 32)
	prevStar := false
	for len(buf) < maxFrame {
		b, err := c.link.ReadFull(1)
		if err != nil {
			return nil, err
		}
		buf = append(buf, b[0])
		if b[0] == '\r' && prevStar {
			return buf, nil
		}
		prevStar = b[0] == '*'
	}
	return nil, fmt.Errorf("hostlink cmode: frame exceeds %d bytes", maxFrame)
}

type areaSpec struct {
	readCode  string
	writeCode string
	status    bool // RG：一个点一个字，bit0 是 ON/OFF
}

func lookupArea(s string) (areaSpec, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "cio", "rr":
		return areaSpec{readCode: "RR", writeCode: "WR"}, nil
	case "lr", "rl":
		return areaSpec{readCode: "RL", writeCode: "WL"}, nil
	case "hr", "rh":
		return areaSpec{readCode: "RH", writeCode: "WH"}, nil
	case "dm", "rd":
		return areaSpec{readCode: "RD", writeCode: "WD"}, nil
	case "ar", "rj":
		return areaSpec{readCode: "RJ", writeCode: "WJ"}, nil
	case "tc", "pv", "rc":
		return areaSpec{readCode: "RC", writeCode: "WC"}, nil
	case "status", "rg":
		return areaSpec{readCode: "RG", status: true}, nil
	}
	return areaSpec{}, fmt.Errorf("hostlink cmode: unknown area %q (cio/lr/hr/dm/ar/tc/status)", s)
}

func unitOf(dev model.Device) (byte, error) {
	if dev.UnitID < 0 || dev.UnitID > hlcodec.MaxUnit {
		return 0, driver.E(driver.ErrAddress, "open", dev.ID, "unitId must be 0..31", false, nil)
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
