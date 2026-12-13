// Package dlt698 实现 DL/T 698.45-2017 的只读采集主站（TCP，无安全）。
//
// # 来源
//
// 链路帧、A-XDR 标签与登录/建连/读取的 APDU 均依据仓库内标准原文
// `protocol-standards/DLT698.45-2017…pdf`（表 24/25、附录 A、附录 D）。
//
// # 能力边界
//
// 只做 NullSecurity 的 GET-Request-Normal（读单个对象属性）：
//   - 传输只做 TCP（串口的 4 个 FE 前导码与线路时序未实现）；
//   - 不做分帧传输、记录型对象、SET/ACTION、安全层、代理；
//   - 数组/结构体必须用 `[n]` 显式选择元素；不选就报错，绝不静默取第 0 项。
//
// 控制域按附录 D 的金样本取 0x81/0x83（链路/用户数据）；解析只校验低 3 位
// 功能码，因为标准原文中 DIR/PRM 的位序与样本表现不一致，按高位硬校验会把
// 合法应答判死。
package dlt698

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	dl698 "uic/internal/codec/dl698"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// Driver 是 DL/T 698.45 只读主站。
type Driver struct{}

// New 返回默认驱动。
func New() *Driver { return &Driver{} }

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "dlt698",
		Name:         "DL/T 698.45-2017（TCP，NullSecurity，只读 GET）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressSymbol, model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapUnsupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapUnsupported,
			BitAccess: driver.CapUnsupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10:8000", Scope: "channel"},
			{Name: "labels.sa", Label: "服务器地址 SA", Type: "string", Required: true, Scope: "device",
				Placeholder: "201605190907",
				Help:        "十进制地址，驱动按压缩 BCD 编码；长度 1..32 位数字（偶数位）"},
			{Name: "labels.ca", Label: "客户机地址 CA", Type: "int", Default: 0, Scope: "device",
				Help: "0 表示不关注客户机地址"},
			{Name: "labels.login", Label: "先发链路登录", Type: "bool", Default: true, Scope: "device",
				Help: "部分设备可直接 CONNECT；登录失败时可关闭"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.path", Label: "OAD", Type: "string", Required: true, Scope: "point",
				Placeholder: "40010200 或 4001:2:0[0]",
				Help:        "OI(4 hex) + 属性(1B) + 索引(1B)；数组元素用 [n] 选择"},
		},
		Description: "DL/T 698.45 只读采集主站（TCP）。链路帧 68…16 + HCS/FCS（CRC-16/X-25）," +
			"登录 + CONNECT + GET-Request-Normal；A-XDR 标签按表 24 解码。" +
			"不做分帧、记录型对象、SET/ACTION、安全层；数组必须用 [n] 显式选元素。",
	}
}

// Open 建立 TCP 连接；登录与建连延后到首次 Probe/Read。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	timeout := cfg.Channel.EffectiveTimeout()
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	sa, err := dl698.EncodeSA(cfg.Device.Labels["sa"])
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "open", cfg.Device.ID, err.Error(), false, err)
	}
	ca := 0
	if s := strings.TrimSpace(cfg.Device.Labels["ca"]); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 255 {
			return nil, driver.E(driver.ErrAddress, "open", cfg.Device.ID, "labels.ca must be 0..255", false, err)
		}
		ca = n
	}
	login := true
	if s, ok := cfg.Device.Labels["login"]; ok {
		login = !(s == "false" || s == "0" || s == "off")
	}
	stream, err := transport.DialTCP(ctx, cfg.Channel.Transport.Address, timeout)
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "open", cfg.Device.ID, "dial tcp failed", true, err)
	}
	return &conn{cfg: cfg, stream: stream, sa: sa, ca: byte(ca), login: login}, nil
}

// Close 关闭驱动（无全局资源）。
func (d *Driver) Close() error { return nil }

type conn struct {
	cfg    driver.OpenConfig
	stream transport.Stream
	sa     []byte
	ca     byte
	login  bool

	mu     sync.Mutex
	ready  bool
	closed bool
	seq    byte
}

func (c *conn) deviceID() string { return c.cfg.Device.ID }

func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.deviceID(), "connection closed", true, nil)
	}
	return c.ensureAppLocked(ctx, true)
}

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "read", c.deviceID(), "connection closed", true, nil)
	}
	if err := c.ensureAppLocked(ctx, false); err != nil {
		return nil, err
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

// Write 明确不支持：SET-Request 需要安全层与 DAR 处理，本驱动只做只读采集。
func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	err := driver.E(driver.ErrUnsupported, "write", c.deviceID(), "DL/T 698 driver is read-only (GET only)", false, nil)
	out := make([]driver.WriteResult, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: err})
	}
	return out, err
}

// ensureAppLocked 做登录 + 建立应用连接。probeOnly=true 时连接成功即返回。
func (c *conn) ensureAppLocked(ctx context.Context, probeOnly bool) error {
	if c.ready {
		return nil
	}
	if c.login {
		if err := c.loginLocked(ctx); err != nil {
			return err
		}
	}
	if err := c.connectLocked(ctx); err != nil {
		return err
	}
	c.ready = true
	return nil
}

func (c *conn) loginLocked(ctx context.Context) error {
	now := time.Now()
	dt := []byte{
		byte(now.Year() >> 8), byte(now.Year()),
		byte(now.Month()), byte(now.Day()),
		byte(now.Hour()), byte(now.Minute()), byte(now.Second()),
		0, 0, 0,
	}
	apdu, err := dl698.BuildLinkLogin(c.nextSeq(), 180, dt)
	if err != nil {
		return driver.E(driver.ErrInternal, "login", c.deviceID(), err.Error(), false, err)
	}
	rep, err := c.roundTrip(ctx, dl698.ControlLink, apdu)
	if err != nil {
		return err
	}
	if len(rep) < 3 || rep[0] != 0x81 {
		return driver.E(driver.ErrProtocol, "login", c.deviceID(), "unexpected LINK-Response", false, nil)
	}
	if rep[2] != 0x80 {
		return driver.E(driver.ErrProtocol, "login", c.deviceID(),
			fmt.Sprintf("link login rejected (result 0x%02X)", rep[2]), false, nil)
	}
	return nil
}

func (c *conn) connectLocked(ctx context.Context) error {
	apdu := dl698.BuildConnect(c.nextSeq())
	rep, err := c.roundTrip(ctx, dl698.ControlData, apdu)
	if err != nil {
		return err
	}
	if len(rep) < 2 || rep[0] != 0x82 {
		return driver.E(driver.ErrProtocol, "connect", c.deviceID(), "unexpected CONNECT-Response", false, nil)
	}
	return nil
}

func (c *conn) readPointLocked(ctx context.Context, p driver.PointRef) (driver.RawSample, error) {
	oadExpr := strings.TrimSpace(p.Address.Path)
	if oadExpr == "" {
		oadExpr = strings.TrimSpace(p.Address.Area)
	}
	if oadExpr == "" {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), "address.path is required (OAD)", false, nil)
		return failSample(p.ID, e), e
	}
	sel := -1
	if i := strings.IndexByte(oadExpr, '['); i >= 0 {
		if !strings.HasSuffix(oadExpr, "]") {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), "unterminated [index]", false, nil)
			return failSample(p.ID, e), e
		}
		n, err := strconv.Atoi(oadExpr[i+1 : len(oadExpr)-1])
		if err != nil || n < 0 {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), "bad array index", false, err)
			return failSample(p.ID, e), e
		}
		sel = n
		oadExpr = oadExpr[:i]
	}
	oad, err := dl698.ParseOAD(oadExpr)
	if err != nil {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	piid := c.nextSeq()
	apdu := dl698.BuildGETNormal(piid, oad)
	rep, err := c.roundTrip(ctx, dl698.ControlData, apdu)
	if err != nil {
		return failSample(p.ID, err), err
	}
	if len(rep) < 8 || rep[0] != 0x85 || rep[1] != 0x01 {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(), "unexpected GET-Response", false, nil)
		return failSample(p.ID, e), e
	}
	if rep[2]&0x3F != piid&0x3F {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(),
			fmt.Sprintf("PIID %d, want %d", rep[2]&0x3F, piid&0x3F), false, nil)
		return failSample(p.ID, e), e
	}
	got := dl698.OAD{OI: binary.BigEndian.Uint16(rep[3:5]), Attr: rep[5], Index: rep[6]}
	if got != oad {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(),
			fmt.Sprintf("reply OAD %s, want %s", got.String(), oad.String()), false, nil)
		return failSample(p.ID, e), e
	}
	data, _, err := dl698.ParseData(rep[7:], 0)
	if err != nil {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	if sel >= 0 {
		data, err = data.Select(sel)
		if err != nil {
			e := driver.E(driver.ErrAddress, "read", c.deviceID(), err.Error(), false, err)
			return failSample(p.ID, e), e
		}
	} else if data.Tag == dl698.TagArray || data.Tag == dl698.TagStructure {
		e := driver.E(driver.ErrAddress, "read", c.deviceID(),
			fmt.Sprintf("OAD %s returns an %s with %d elements; append [n] to select one",
				oad.String(), kind(data.Tag), len(data.Elems)), false, nil)
		return failSample(p.ID, e), e
	}
	v, err := toModelValue(data, p.DataType)
	if err != nil {
		e := driver.E(driver.ErrProtocol, "read", c.deviceID(), err.Error(), false, err)
		return failSample(p.ID, e), e
	}
	return driver.RawSample{PointID: p.ID, Value: v, Quality: model.QualityGood}, nil
}

// roundTrip 发一条链路帧并读应答。
func (c *conn) roundTrip(ctx context.Context, control byte, apdu []byte) ([]byte, error) {
	// roundTrip 调用方已持锁（或 Probe 持锁）；这里只负责 I/O。
	if ds, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		if dl, ok := ctx.Deadline(); ok {
			_ = ds.SetDeadline(dl)
		}
	}
	frame, err := dl698.BuildFrame(dl698.Frame{Control: control, SA: c.sa, CA: c.ca, APDU: apdu})
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", c.deviceID(), err.Error(), false, err)
	}
	if err := c.stream.Write(frame); err != nil {
		return nil, driver.E(driver.ErrDisconnected, "write", c.deviceID(), "write failed", true, err)
	}
	head, err := c.stream.ReadFull(3)
	if err != nil {
		return nil, classifyNetErr("read", err)
	}
	if head[0] != dl698.Start {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(),
			fmt.Sprintf("bad start byte 0x%02X", head[0]), false, nil)
	}
	l := int(binary.LittleEndian.Uint16(head[1:3]))
	if l < 8 || l > 4096 {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(),
			fmt.Sprintf("implausible length %d", l), false, nil)
	}
	tail, err := c.stream.ReadFull(l - 1)
	if err != nil {
		return nil, classifyNetErr("read", err)
	}
	raw := append(head, tail...)
	f, err := dl698.ParseFrame(raw)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(), err.Error(), false, err)
	}
	wantFC := dl698.FunctionCode(control)
	if dl698.FunctionCode(f.Control) != wantFC {
		return nil, driver.E(driver.ErrProtocol, "decode", c.deviceID(),
			fmt.Sprintf("reply function code %d, want %d", dl698.FunctionCode(f.Control), wantFC), false, nil)
	}
	return f.APDU, nil
}

func (c *conn) nextSeq() byte {
	c.seq = (c.seq + 1) & 0x3F
	return c.seq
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

func toModelValue(d dl698.Data, dt model.DataType) (model.Value, error) {
	switch d.Tag {
	case dl698.TagNull:
		return model.Value{}, fmt.Errorf("dl698: NULL Data")
	case dl698.TagBool:
		return model.BoolValue(d.Bool), nil
	case dl698.TagOctetString, dl698.TagMAC:
		return model.BytesValue(d.Bytes), nil
	case dl698.TagVisibleString, dl698.TagUTF8String:
		return model.TextValue(model.TypeString, d.Text), nil
	case dl698.TagDateTime, dl698.TagDate, dl698.TagTime, dl698.TagDateTimeS:
		return model.BytesValue(d.Bytes), nil
	}
	if dt == "" || !dt.Valid() || dt == model.TypeBool {
		dt = model.TypeFloat64
	}
	if !dt.IsNumeric() {
		return model.Value{}, fmt.Errorf("dl698: Data tag %d cannot be decoded as %s", d.Tag, dt)
	}
	return model.NumValue(dt, d.Num), nil
}

func kind(tag byte) string {
	if tag == dl698.TagArray {
		return "array"
	}
	return "structure"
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
