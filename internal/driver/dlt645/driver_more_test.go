package dlt645

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	dlt "uic/internal/codec/dlt645"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// 本文件补 driver_test.go / follow_test.go 未覆盖的建链、串口承载、后续帧
// 异常路径、写编码、日期还原与分类辅助。
//
// 策略与其它驱动一致：真实「发帧→收帧」走真字节流（这里用 net.Pipe 跑
// sim/dlt645 的 ServeStream，与真串口/TCP 透传同一套分帧）；内置从站不会
// 产生的应答（异地址、短数据域、异常应答、空应答）才用 scriptedLink 注入。

// ---------------------------------------------------------------------------
// Meta / Open / 选项
// ---------------------------------------------------------------------------

func TestMetaDeclaresCapabilities(t *testing.T) {
	m := New().Meta()
	if m.ID != "dlt645" || m.SDKVersion != driver.SDKVersion {
		t.Fatalf("meta = %+v", m)
	}
	if len(m.Roles) != 2 || m.Roles[0] != driver.RoleMaster || m.Roles[1] != driver.RoleSlave {
		t.Fatalf("roles = %v", m.Roles)
	}
	if len(m.Transports) != 2 {
		t.Fatalf("transports = %v（必须同时声明 serial 与 tcp）", m.Transports)
	}
	// DI 型寻址一次只能要一个数据标识：声明支持 MultiRead 会让调度器把
	// 多个点位合批，然后得到一帧只含第一个 DI 的应答。
	if m.Capabilities.MultiRead != driver.CapUnsupported {
		t.Fatalf("MultiRead = %v，DI 寻址无法合批", m.Capabilities.MultiRead)
	}
	if m.Capabilities.Read != driver.CapSupported || m.Capabilities.Write != driver.CapSupported {
		t.Fatalf("capabilities = %+v", m.Capabilities)
	}
	if m.Description == "" {
		t.Fatal("Description 不能为空")
	}
}

// pipeStream 把一个 net.Conn 适配成 transport.Stream（ReadFull 而非 Read）。
type pipeStream struct{ c net.Conn }

func (p pipeStream) Write(b []byte) error { _, err := p.c.Write(b); return err }
func (p pipeStream) ReadFull(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(p.c, b)
	return b, err
}
func (p pipeStream) Close() error                  { return p.c.Close() }
func (p pipeStream) SetDeadline(t time.Time) error { return p.c.SetDeadline(t) }

// TestOpenSerialLoopback 串口承载：NewWithSerial 注入的 opener 必须被调用，
// 且整条链路（前导 + 分帧 + 地址校验）与 TCP 完全一致。
func TestOpenSerialLoopback(t *testing.T) {
	srv := startSim(t)
	up, down := net.Pipe()
	t.Cleanup(func() { _ = up.Close(); _ = down.Close() })
	go func() { _ = srv.ServeStream(pipeStream{c: up}) }()

	opens := 0
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) {
		opens++
		return pipeStream{c: down}, nil
	})
	port := "/dev/fake-dlt645-" + strings.ReplaceAll(t.Name(), "/", "-")
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "dlt645",
			Transport: model.Transport{Kind: "serial", Port: port, Baud: 2400, Parity: "even"},
			Timeout:   model.Duration(2 * time.Second)},
		Device: model.Device{ID: "meter", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"address": "000000000042"}},
	})
	if err != nil {
		t.Fatalf("open serial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if opens != 1 {
		t.Fatalf("opener 调用 %d 次，want 1", opens)
	}
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe over serial: %v", err)
	}
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "v", Address: model.Address{Kind: model.AddressRegister, Area: "02010100", Bit: -1},
		DataType: model.TypeFloat64,
	}}}})
	if err != nil || len(got) != 1 || got[0].Err != nil || got[0].Value.Num != 220.0 {
		t.Fatalf("serial read = %+v %v", got, err)
	}
}

// TestOpenUnknownTransportRejected 既不是 serial 也不是 tcp 的承载必须在
// 建链阶段判「不支持」，而不是带着它去拨号。
func TestOpenUnknownTransportRejected(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "dlt645",
			Transport: model.Transport{Kind: "udp", Address: "127.0.0.1:1"}},
		Device: model.Device{ID: "meter", ChannelID: "ch",
			Labels: map[string]string{"address": "000000000042"}},
	})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("udp 承载应报不支持: %v", err)
	}
	if !strings.Contains(err.Error(), "requires serial or tcp") {
		t.Fatalf("错误应点明可用承载: %v", err)
	}
}

// TestOpenSerialOpenerFailure 打开串口失败属于可重试的建链失败（拔线/权限）。
func TestOpenSerialOpenerFailure(t *testing.T) {
	sentinel := errors.New("serial sentinel")
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) {
		return nil, sentinel
	})
	port := "/dev/fake-dlt645-" + strings.ReplaceAll(t.Name(), "/", "-")
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "dlt645",
			Transport: model.Transport{Kind: "serial", Port: port, Baud: 9600}},
		Device: model.Device{ID: "meter", ChannelID: "ch",
			Labels: map[string]string{"address": "000000000042"}},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("应回传 opener 的错误: %v", err)
	}
	if driver.KindOf(err) != driver.ErrDisconnected || !driver.IsRetryable(err) {
		t.Fatalf("串口打开失败应是可重试断链: kind=%v err=%v", driver.KindOf(err), err)
	}
}

func TestAddressOfRejectsInvalidLabel(t *testing.T) {
	_, err := addressOf(model.Device{ID: "meter", Labels: map[string]string{"address": "zzzz"}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("非法地址应报配置错: %v", err)
	}
	if !strings.Contains(err.Error(), "地址") {
		t.Fatalf("错误应点名地址: %v", err)
	}
}

// TestParseOptionsDefaultsAndOverrides 默认值、nil 标签、每个开关的正常与
// 非法取值都要被钉住——写权限闸门一旦读错，后面对电表的写就全错了。
func TestParseOptionsDefaultsAndOverrides(t *testing.T) {
	def := parseOptions(model.Device{})
	if def.Password != 0x02 || def.Gap != defaultGap || def.Preamble != dlt.PreambleLen {
		t.Fatalf("默认选项 = %+v", def)
	}
	if def.AllowWrite || def.AllowControl {
		t.Fatalf("默认不得打开写/控制: %+v", def)
	}

	opt := parseOptions(model.Device{Labels: map[string]string{
		"options": " allow-write=false , preamble=2 , gap=10ms , password=01 02 03 , allow-control=no ",
	}})
	if opt.AllowWrite || opt.AllowControl {
		t.Fatalf("false/no 必须关掉开关: %+v", opt)
	}
	if opt.Preamble != 2 {
		t.Fatalf("preamble = %d, want 2", opt.Preamble)
	}
	if opt.Gap != 10*time.Millisecond {
		t.Fatalf("gap = %v, want 10ms", opt.Gap)
	}
	if opt.PasswordB != [3]byte{1, 2, 3} {
		t.Fatalf("password = % x, want 01 02 03", opt.PasswordB)
	}

	// 无值等于打开；越界/解析失败的值必须被忽略而保留默认。
	opt = parseOptions(model.Device{Labels: map[string]string{
		"options": "allow-write,allow-control,preamble=99,preamble=abc,gap=bogus,password=0102",
	}})
	if !opt.AllowWrite || !opt.AllowControl {
		t.Fatalf("无值开关必须视为打开: %+v", opt)
	}
	if opt.Preamble != dlt.PreambleLen {
		t.Fatalf("非法 preamble 覆盖了默认值: %d", opt.Preamble)
	}
	if opt.Gap != defaultGap {
		t.Fatalf("非法 gap 覆盖了默认值: %v", opt.Gap)
	}
	if opt.PasswordB != [3]byte{} {
		t.Fatalf("长度不为 3 的密码被接受: % x", opt.PasswordB)
	}
}

func TestTruthy(t *testing.T) {
	for _, s := range []string{"false", "FALSE", "0", "no", "NO", "off"} {
		if truthy(s) {
			t.Fatalf("truthy(%q) = true，want false", s)
		}
	}
	for _, s := range []string{"", "true", "1", "yes", "on", "anything"} {
		if !truthy(s) {
			t.Fatalf("truthy(%q) = false，want true", s)
		}
	}
}

func TestParseInt(t *testing.T) {
	if n, err := parseInt(" 42 "); err != nil || n != 42 {
		t.Fatalf("parseInt = %d, %v", n, err)
	}
	if _, err := parseInt("abc"); err == nil {
		t.Fatal("非数字必须报错")
	}
}

func TestParseHexBytes(t *testing.T) {
	got, err := parseHexBytes("01 02 03")
	if err != nil || len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("parseHexBytes = % x, %v", got, err)
	}
	if _, err := parseHexBytes("01020"); err == nil {
		t.Fatal("奇数长度必须报错")
	}
	if _, err := parseHexBytes("zz"); err == nil {
		t.Fatal("非法十六进制必须报错")
	}
}

// ---------------------------------------------------------------------------
// scriptedLink 上的事务
// ---------------------------------------------------------------------------

func mustAddr(t *testing.T, s string) [dlt.AddrLen]byte {
	t.Helper()
	a, err := dlt.ParseAddr(s)
	if err != nil {
		t.Fatalf("ParseAddr(%q): %v", s, err)
	}
	return a
}

// scriptedConn 返回一个用脚本应答的 conn。resp 收到的已是解帧后的请求；
// 返回 nil 表示对端不应答（ReadFull 会拿到 EOF）。
func scriptedConn(t *testing.T, resp func(fr dlt.Frame) []byte) *conn {
	t.Helper()
	return &conn{
		link: &scriptedLink{resp: func(req []byte) []byte {
			fr, _, perr := dlt.Parse(req)
			if perr != nil {
				return nil
			}
			return resp(fr)
		}},
		addr:    mustAddr(t, "000000000042"),
		devID:   "meter",
		timeout: time.Second,
		opt:     Options{Preamble: dlt.PreambleLen},
	}
}

func buildFrame(t *testing.T, addrHex string, ctrl byte, data []byte) []byte {
	t.Helper()
	frame, err := dlt.Build(mustAddr(t, addrHex), ctrl, data)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return frame
}

func diBytes(di dlt.DI) []byte {
	b := di.Bytes()
	return b[:]
}

func mustDI(t *testing.T, s string) dlt.DI {
	t.Helper()
	di, err := dlt.ParseDI(s)
	if err != nil {
		t.Fatalf("ParseDI(%q): %v", s, err)
	}
	return di
}

func mustItem(t *testing.T, s string) dlt.Item {
	t.Helper()
	item, ok := dlt.Lookup(mustDI(t, s))
	if !ok {
		t.Fatalf("DI %q 未收录", s)
	}
	return item
}

func onePoint(t *testing.T, area string, dt model.DataType) []driver.ReadSpan {
	t.Helper()
	return []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID:       "p",
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Bit: -1},
		DataType: dt,
	}}}}
}

func TestCloseIsIdempotent(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte { return nil })
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if !c.closed {
		t.Fatal("Close 未置 closed")
	}
}

func TestProbeOnClosedConn(t *testing.T) {
	sent := 0
	c := scriptedConn(t, func(dlt.Frame) []byte {
		sent++
		return nil
	})
	c.closed = true
	err := c.Probe(context.Background())
	if err == nil || driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("关闭后 Probe 应报断链: %v", err)
	}
	// 关键区别：关闭后的报错必须来自本地状态检查，不能靠「发一帧然后读失败」——
	// 后者在真实链路上会把已关闭的端口再写一次，也可能误报成设备没应答。
	if sent != 0 {
		t.Fatalf("关闭后仍向链路发了 %d 帧", sent)
	}
}

func TestProbeExchangeFailure(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte { return nil })
	err := c.Probe(context.Background())
	if err == nil || driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("无应答应报断链: %v", err)
	}
}

// TestProbeMalformedReplyIsRetryable 帧结构错（短数据域）可能只是线路噪声，
// 与「表拒绝执行」的异常应答不同，必须标可重试。
func TestProbeMalformedReplyIsRetryable(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte {
		return buildFrame(t, "000000000042", dlt.CtrlReadAddr|dlt.BitReply, []byte{0x01, 0x02})
	})
	err := c.Probe(context.Background())
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("短地址应答应报协议错: %v", err)
	}
	if !driver.IsRetryable(err) {
		t.Fatalf("帧结构错应可重试: %v", err)
	}
}

func TestReadEmptySpansReturnsNil(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte {
		t.Error("空 spans 不应发帧")
		return nil
	})
	got, err := c.Read(context.Background(), nil)
	if err != nil || got != nil {
		t.Fatalf("空 spans = %+v, %v；want nil, nil", got, err)
	}
}

func TestReadOnClosedConn(t *testing.T) {
	sent := 0
	c := scriptedConn(t, func(dlt.Frame) []byte {
		sent++
		return nil
	})
	c.closed = true
	_, err := c.Read(context.Background(), onePoint(t, "02010100", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("关闭后 Read 应报断链: %v", err)
	}
	if sent != 0 {
		t.Fatalf("关闭后仍向链路发了 %d 帧", sent)
	}
}

// TestReadHonoursStickyLinkErr 上一轮留下的链路错必须让本轮直接收尾：
// 逐点重发只会把「点数 × 超时」放大，而且样本不能少给。
func TestReadHonoursStickyLinkErr(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte {
		t.Error("已知链路故障时不应再发帧")
		return nil
	})
	sticky := driver.E(driver.ErrDisconnected, "read", "meter", "前一轮已断链", true, nil)
	c.linkErr = sticky

	spans := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "a", Address: model.Address{Kind: model.AddressRegister, Area: "02010100", Bit: -1}, DataType: model.TypeFloat64},
		{ID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "02020100", Bit: -1}, DataType: model.TypeFloat64},
	}}}
	got, err := c.Read(context.Background(), spans)
	if err != sticky {
		t.Fatalf("应原样回传链路错误: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("两个点位都必须显式标坏，got %d", len(got))
	}
	for _, s := range got {
		if s.Err == nil || s.Quality != model.QualityCommError {
			t.Fatalf("%s 未标通信错: %+v", s.PointID, s)
		}
	}
}

// TestReadRejectsForeignAddress 多表总线上收到另一块表的应答必须拒绝：
// 否则值会记到错误的设备头上，且完全看不出异常。
func TestReadRejectsForeignAddress(t *testing.T) {
	di := mustDI(t, "02010100")
	c := scriptedConn(t, func(fr dlt.Frame) []byte {
		return buildFrame(t, "000000000099", dlt.CtrlRead|dlt.BitReply,
			append(diBytes(di), 0xDC, 0x25))
	})
	got, err := c.Read(context.Background(), onePoint(t, "02010100", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("异地址应答应报协议错: %v", err)
	}
	if !strings.Contains(err.Error(), "不匹配") {
		t.Fatalf("错误应说明地址不匹配: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("坏样本缺失: %+v", got)
	}
}

func TestReadInvalidDI(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte {
		t.Error("非法 DI 不应发帧")
		return nil
	})
	_, err := c.Read(context.Background(), onePoint(t, "12", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("非法 DI 应报地址错: %v", err)
	}
}

// TestReadFollowNextFailure 首帧声明后续、但读后续帧失败时，整点必须失败
// （半包数据比没有数据更危险）。
func TestReadFollowNextFailure(t *testing.T) {
	di := mustDI(t, "02010100")
	c := scriptedConn(t, func(fr dlt.Frame) []byte {
		switch fr.Func() {
		case dlt.CtrlRead:
			return buildFrame(t, "000000000042", dlt.CtrlRead|dlt.BitReply|dlt.BitFollow,
				append(diBytes(di), 0x01))
		default:
			return nil // 读后续无应答
		}
	})
	got, err := c.Read(context.Background(), onePoint(t, "02010100", model.TypeFloat64))
	if err == nil {
		t.Fatal("读后续失败必须上抛")
	}
	if len(got) != 1 || got[0].Err == nil || got[0].Quality == model.QualityGood {
		t.Fatalf("样本应为坏: %+v", got)
	}
}

// TestReadFollowNextException 读后续的异常应答必须走 classify（地址/权限/
// 协议），而不是一律当通信错。
func TestReadFollowNextException(t *testing.T) {
	di := mustDI(t, "02010100")
	c := scriptedConn(t, func(fr dlt.Frame) []byte {
		switch fr.Func() {
		case dlt.CtrlRead:
			return buildFrame(t, "000000000042", dlt.CtrlRead|dlt.BitReply|dlt.BitFollow,
				append(diBytes(di), 0x01))
		default:
			return buildFrame(t, "000000000042", dlt.CtrlReadNext|dlt.BitReply|dlt.BitError,
				[]byte{dlt.ErrOther})
		}
	})
	_, err := c.Read(context.Background(), onePoint(t, "02010100", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("后续帧异常应答应报协议错: %v", err)
	}
}

// TestReadFollowNextForeignAddress 后续帧同样要校验地址。
func TestReadFollowNextForeignAddress(t *testing.T) {
	di := mustDI(t, "02010100")
	c := scriptedConn(t, func(fr dlt.Frame) []byte {
		switch fr.Func() {
		case dlt.CtrlRead:
			return buildFrame(t, "000000000042", dlt.CtrlRead|dlt.BitReply|dlt.BitFollow,
				append(diBytes(di), 0x01))
		default:
			return buildFrame(t, "000000000099", dlt.CtrlReadNext|dlt.BitReply,
				append(diBytes(di), 0x00, 0x01))
		}
	})
	_, err := c.Read(context.Background(), onePoint(t, "02010100", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("后续帧异地址应报协议错: %v", err)
	}
	if !strings.Contains(err.Error(), "read-next") {
		t.Fatalf("错误应标明读后续事务: %v", err)
	}
}

func TestSampleEmptyDataRejected(t *testing.T) {
	di := mustDI(t, "02010100")
	c := scriptedConn(t, func(dlt.Frame) []byte {
		return buildFrame(t, "000000000042", dlt.CtrlRead|dlt.BitReply, diBytes(di))
	})
	_, err := c.Read(context.Background(), onePoint(t, "02010100", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("空数据域应报协议错: %v", err)
	}
	if !strings.Contains(err.Error(), "应答没有数据") {
		t.Fatalf("错误应点明没有数据: %v", err)
	}
}

// TestSampleBlockRequiresBytes 数据块没有单一数值含义，用 float64 接收必须
// 在驱动本地拒绝，而不是把前 8 字节当成一个「读数」。
func TestSampleBlockRequiresBytes(t *testing.T) {
	di := mustDI(t, "0201FF00")
	c := scriptedConn(t, func(dlt.Frame) []byte {
		return buildFrame(t, "000000000042", dlt.CtrlRead|dlt.BitReply,
			append(diBytes(di), 0x01, 0x02, 0x03))
	})
	_, err := c.Read(context.Background(), onePoint(t, "0201FF00", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("数据块用 float64 应被拒: %v", err)
	}
	if !strings.Contains(err.Error(), "dataType 必须是 bytes") {
		t.Fatalf("错误应给出正确类型: %v", err)
	}
}

// TestSampleWidthMismatch 非数据块的应答长度与 DI 表不符时说明对端回的不
// 是这个数据项，必须报错而不是按错位字节解释。
func TestSampleWidthMismatch(t *testing.T) {
	di := mustDI(t, "02010100") // 标准宽度 2
	c := scriptedConn(t, func(dlt.Frame) []byte {
		return buildFrame(t, "000000000042", dlt.CtrlRead|dlt.BitReply,
			append(diBytes(di), 0x01, 0x02, 0x03))
	})
	_, err := c.Read(context.Background(), onePoint(t, "02010100", model.TypeFloat64))
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("宽度不符应报协议错: %v", err)
	}
	if !strings.Contains(err.Error(), "应返回 2 字节") {
		t.Fatalf("错误应给出期望宽度: %v", err)
	}
}

func TestNumericTypeMapping(t *testing.T) {
	// 所有「不是单一数值」的编码方式都必须退化成 float64：时间/日期/地址/
	// 需量是 BCD 复合项，位宽由 DI 表决定；把它们当整数原样上报，北向会看到
	// 一个量纲完全错的值（例如把 20261107120000 当成「整数时间戳」）。
	kinds := []struct {
		name string
		item dlt.Item
	}{
		{"time", mustItem(t, "04000101")},
		{"date", mustItem(t, "04000B01")},
		{"addr", mustItem(t, "04000102")},
		{"demand", mustItem(t, "01010000")},
		// KindBCD 在静态表里没有条目（宽度由点表给），但编码方式同样是
		// 「BCD 特征字」，不能按整数解释。
		{"bcd", dlt.Item{Kind: dlt.KindBCD, Width: 3}},
	}
	for _, tc := range kinds {
		if got := numericType(model.TypeUint16, tc.item); got != model.TypeFloat64 {
			t.Fatalf("%s: numericType = %v, want float64", tc.name, got)
		}
	}
	numberItem, _ := dlt.Lookup(mustDI(t, "02010100"))
	for _, dt := range []model.DataType{
		model.TypeBool, model.TypeString, model.TypeBytes, model.TypeBCD16, model.TypeBCD32,
		model.DataType("bogus"),
	} {
		if got := numericType(dt, numberItem); got != model.TypeFloat64 {
			t.Fatalf("numericType(%q) = %v, want float64", dt, got)
		}
	}
	if got := numericType(model.TypeUint16, numberItem); got != model.TypeUint16 {
		t.Fatalf("合法数值类型被改写为 %v", got)
	}
}

// ---------------------------------------------------------------------------
// Write
// ---------------------------------------------------------------------------

func TestWriteOnClosedConn(t *testing.T) {
	sent := 0
	c := scriptedConn(t, func(dlt.Frame) []byte {
		sent++
		return nil
	})
	c.closed = true
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "clock",
		Address: model.Address{Kind: model.AddressRegister, Area: "04000101", Bit: -1},
		Value:   model.NumValue(model.TypeFloat64, 20261107120000),
	}})
	if err == nil || driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("关闭后 Write 应报断链: %v", err)
	}
	if sent != 0 {
		t.Fatalf("关闭后仍向链路发了 %d 帧——写是危险操作，关闭后绝不能再上线", sent)
	}
}

func TestWriteCanceledMarksAll(t *testing.T) {
	sent := 0
	c := scriptedConn(t, func(dlt.Frame) []byte {
		sent++
		return nil
	})
	c.opt.AllowWrite = true
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "a", Address: model.Address{Kind: model.AddressRegister, Area: "04000101", Bit: -1},
			Value: model.NumValue(model.TypeFloat64, 20261107120000)},
		{PointID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "04000B01", Bit: -1},
			Value: model.NumValue(model.TypeFloat64, 11071200)},
	})
	if err == nil || driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("取消应报超时: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("两条结果都必须出现，got %d", len(res))
	}
	for _, r := range res {
		if r.OK || r.Err == nil || r.Quality != model.QualityTimeout {
			t.Fatalf("%s 未标超时: %+v", r.PointID, r)
		}
	}
	if sent != 0 {
		t.Fatalf("取消后不应发帧，got %d", sent)
	}
}

// TestWriteLinkFailureAtFirstMarksRest 首条就断链时，后面的每一条都必须
// 显式标坏并经批级错误上抛（此前只在「第一条成功」的路径上被覆盖）。
func TestWriteLinkFailureAtFirstMarksRest(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte { return nil })
	c.opt.AllowWrite = true
	res, err := c.Write(context.Background(), []driver.WriteRequest{
		{PointID: "a", Address: model.Address{Kind: model.AddressRegister, Area: "04000101", Bit: -1},
			Value: model.NumValue(model.TypeFloat64, 20261107120000)},
		{PointID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "04000B01", Bit: -1},
			Value: model.NumValue(model.TypeFloat64, 11071200)},
	})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("断链必须上抛: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("got %d results, want 2", len(res))
	}
	for _, r := range res {
		if r.OK || r.Err == nil || r.Quality != model.QualityCommError {
			t.Fatalf("%s 未标通信错: %+v", r.PointID, r)
		}
	}
}

func TestWriteRejectsForeignAddress(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte {
		return buildFrame(t, "000000000099", dlt.CtrlWrite|dlt.BitReply, nil)
	})
	c.opt.AllowWrite = true
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "clock",
		Address: model.Address{Kind: model.AddressRegister, Area: "04000101", Bit: -1},
		Value:   model.NumValue(model.TypeFloat64, 20261107120000),
	}})
	// 非链路级失败只体现在逐条结果里（写路径的批级错误只用于链路故障）。
	if err != nil {
		t.Fatalf("非链路失败不应上抛批级错误: %v", err)
	}
	if len(res) != 1 || res[0].OK || res[0].Err == nil {
		t.Fatalf("写结果应标坏: %+v", res)
	}
	if driver.KindOf(res[0].Err) != driver.ErrProtocol {
		t.Fatalf("异地址写回执应报协议错: %v", res[0].Err)
	}
}

// TestWritePermissionException 密码错/未授权是权限类，不是通信故障：
// 运维要改配置，而不是去查线。
func TestWritePermissionException(t *testing.T) {
	c := scriptedConn(t, func(dlt.Frame) []byte {
		return buildFrame(t, "000000000042", dlt.CtrlWrite|dlt.BitReply|dlt.BitError,
			[]byte{dlt.ErrPassword})
	})
	c.opt.AllowWrite = true
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "clock",
		Address: model.Address{Kind: model.AddressRegister, Area: "04000101", Bit: -1},
		Value:   model.NumValue(model.TypeFloat64, 20261107120000),
	}})
	if err != nil {
		t.Fatalf("非链路失败不应上抛批级错误: %v", err)
	}
	if len(res) != 1 || res[0].OK || res[0].Quality != model.QualityBad {
		t.Fatalf("写结果应为 bad: %+v", res)
	}
	if driver.KindOf(res[0].Err) != driver.ErrPermission {
		t.Fatalf("密码错应报权限错: %v", res[0].Err)
	}
	if !strings.Contains(res[0].Err.Error(), "密码") {
		t.Fatalf("错误应说明密码问题: %v", res[0].Err)
	}
}

// TestWriteBitsGenericPath 位域数据项走通用数值编码（不是 BCD），写成功且
// 线上参数必须是对称的二进制字节。
func TestWriteBitsGenericPath(t *testing.T) {
	var seen dlt.Frame
	c := scriptedConn(t, func(fr dlt.Frame) []byte {
		seen = fr
		return buildFrame(t, "000000000042", dlt.CtrlWrite|dlt.BitReply, nil)
	})
	c.opt.AllowWrite = true
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "weekend",
		Address: model.Address{Kind: model.AddressRegister, Area: "04000701", Bit: -1},
		Value:   model.NumValue(model.TypeUint16, 1),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("write: %+v %v", res, err)
	}
	// 数据域 = DI(4) + PA/P0P1P2(4) + C0..C3(4) + 1 字节位域参数。
	if len(seen.Data) != 13 {
		t.Fatalf("写数据域 = % x（%d 字节），want 13", seen.Data, len(seen.Data))
	}
	if got := seen.Data[12]; got != 0x01 {
		t.Fatalf("位域参数 = %#x, want 0x01（二进制，不是 BCD）", got)
	}
}

func TestEncodeWriteValueBranches(t *testing.T) {
	clock, _ := dlt.Lookup(mustDI(t, "04000101"))
	date, _ := dlt.Lookup(mustDI(t, "04000B01"))
	addrItem, _ := dlt.Lookup(mustDI(t, "04000401"))
	weekend, _ := dlt.Lookup(mustDI(t, "04000701"))
	voltage, _ := dlt.Lookup(mustDI(t, "02010100"))

	okCases := []struct {
		name string
		item dlt.Item
		val  model.Value
		want int
	}{
		{"clock", clock, model.NumValue(model.TypeFloat64, 20261107120000), 6},
		{"date", date, model.NumValue(model.TypeFloat64, 12312359), 4},
		{"addr", addrItem, model.TextValue(model.TypeString, "000000000099"), 6},
		{"bits", weekend, model.NumValue(model.TypeUint16, 1), 1},
		{"voltage", voltage, model.NumValue(model.TypeFloat64, 220.0), 2},
	}
	for _, tc := range okCases {
		b, err := encodeWriteValue(tc.item, driver.WriteRequest{Value: tc.val})
		if err != nil || len(b) != tc.want {
			t.Fatalf("%s: encode = % x (%d), err=%v；want %d 字节", tc.name, b, len(b), err, tc.want)
		}
	}

	errCases := []struct {
		name string
		item dlt.Item
		val  model.Value
		want string
	}{
		{"clock non-number", clock, model.TextValue(model.TypeString, "now"), "时间类"},
		{"clock invalid", clock, model.NumValue(model.TypeFloat64, 20261307120000), "月份"},
		{"date non-number", date, model.TextValue(model.TypeString, "today"), "日期类"},
		{"date invalid", date, model.NumValue(model.TypeFloat64, 11320000), "日"},
		{"addr non-string", addrItem, model.NumValue(model.TypeUint64, 42), "字符串"},
		{"addr malformed", addrItem, model.TextValue(model.TypeString, "12345"), "地址"},
		{"bits non-number", weekend, model.TextValue(model.TypeString, "x"), "需要数值"},
		{"voltage overflow", voltage, model.NumValue(model.TypeFloat64, 99999), "超出"},
	}
	for _, tc := range errCases {
		_, err := encodeWriteValue(tc.item, driver.WriteRequest{Value: tc.val})
		if err == nil {
			t.Fatalf("%s: 应报错", tc.name)
		}
		if driver.KindOf(err) != driver.ErrUnsupported {
			t.Fatalf("%s: kind = %v", tc.name, driver.KindOf(err))
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: 错误应含 %q: %v", tc.name, tc.want, err)
		}
	}
}

func TestFromDateCompact(t *testing.T) {
	got, err := fromDateCompact(11071200)
	if err != nil {
		t.Fatalf("11071200: %v", err)
	}
	if got.Month() != 11 || got.Day() != 7 || got.Hour() != 12 || got.Minute() != 0 {
		t.Fatalf("11071200 = %v", got)
	}
	// 14 位完整时间仍然接受。
	if _, err := fromDateCompact(20261231235900); err != nil {
		t.Fatalf("完整时间被拒: %v", err)
	}
	for _, v := range []float64{13990000, 2301200, 4310000, 42, 1e12 + 1} {
		if _, err := fromDateCompact(v); err == nil {
			t.Fatalf("%v 应被拒", v)
		}
	}
}

func TestFromCompact(t *testing.T) {
	got, err := fromCompact(261107120000)
	if err != nil {
		t.Fatalf("261107120000: %v", err)
	}
	if got.Year() != 2026 || got.Month() != 11 || got.Day() != 7 || got.Hour() != 12 {
		t.Fatalf("261107120000 = %v", got)
	}
	for _, v := range []float64{
		30001107120000, // 年份 3000
		19991231235959, // 年份 1999
		20261307120000, // 13 月
		20260230120000, // 2 月 30 日
	} {
		if _, err := fromCompact(v); err == nil {
			t.Fatalf("%v 应被拒", v)
		}
	}
}

// ---------------------------------------------------------------------------
// reply / exchange
// ---------------------------------------------------------------------------

func TestReplyFrameRejectsEmpty(t *testing.T) {
	if _, err := (reply{}).Frame(); err == nil {
		t.Fatal("空应答必须报错")
	}
	r := reply{fr: dlt.Frame{Ctrl: dlt.CtrlRead | dlt.BitReply}}
	if _, err := r.Frame(); err != nil {
		t.Fatalf("非空应答: %v", err)
	}
}

// countingLink 在 scriptedLink 之上统计**真正写到链路上的帧数**。
//
// 不能用应答回调计数：scriptedConn 的回调只在请求能解成一帧时才被调用，
// 而「取消后根本不该发」恰恰要求发一帧就能被看见——两者混用会让断言
// 永远成立（把一字节的假请求喂进去，回调根本不会被触发）。
type countingLink struct {
	*scriptedLink
	writes int
}

func (l *countingLink) Write(p []byte) error {
	l.writes++
	return l.scriptedLink.Write(p)
}

// TestExchangeGapHonoursContext 帧间静默期间 ctx 到期必须立即返回超时，
// 而不是等满 gap 再发一帧。
func TestExchangeGapHonoursContext(t *testing.T) {
	cl := &countingLink{scriptedLink: &scriptedLink{resp: func([]byte) []byte { return nil }}}
	c := &conn{
		link:    cl,
		addr:    mustAddr(t, "000000000042"),
		devID:   "meter",
		timeout: time.Second,
		opt:     Options{Preamble: dlt.PreambleLen, Gap: time.Hour},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.exchange(ctx, []byte{0x68}, "read")
	if err == nil || driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("gap 期间取消应报超时: %v", err)
	}
	if cl.writes != 0 {
		t.Fatalf("取消后不应写帧，got %d", cl.writes)
	}
}

// deadlineRecorder 在 scriptedLink 之上记录 SetDeadline。
type deadlineRecorder struct {
	*scriptedLink
	dl  time.Time
	set bool
}

func (d *deadlineRecorder) SetDeadline(t time.Time) error {
	d.dl = t
	d.set = true
	return nil
}

func TestExchangeUsesContextDeadline(t *testing.T) {
	rec := &deadlineRecorder{scriptedLink: &scriptedLink{resp: func([]byte) []byte {
		return buildFrame(t, "000000000042", dlt.CtrlWrite|dlt.BitReply, nil)
	}}}
	c := scriptedConn(t, func(dlt.Frame) []byte { return nil })
	c.link = rec

	want := time.Now().Add(2 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	if _, err := c.exchange(ctx, []byte{0x68}, "write"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if !rec.set {
		t.Fatal("ctx 带截止时间时必须传给链路")
	}
	if d := rec.dl.Sub(want); d > time.Millisecond || d < -time.Millisecond {
		t.Fatalf("deadline = %v, want %v", rec.dl, want)
	}
}

func TestExchangeFallsBackToConnTimeout(t *testing.T) {
	rec := &deadlineRecorder{scriptedLink: &scriptedLink{resp: func([]byte) []byte {
		return buildFrame(t, "000000000042", dlt.CtrlWrite|dlt.BitReply, nil)
	}}}
	c := scriptedConn(t, func(dlt.Frame) []byte { return nil })
	c.link = rec
	c.timeout = 500 * time.Millisecond

	start := time.Now()
	if _, err := c.exchange(context.Background(), []byte{0x68}, "write"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if !rec.set {
		t.Fatal("无 ctx 截止时间时必须用连接超时兜底")
	}
	if d := rec.dl.Sub(start.Add(c.timeout)); d > 100*time.Millisecond || d < -100*time.Millisecond {
		t.Fatalf("deadline = %v, want ≈ %v", rec.dl, start.Add(c.timeout))
	}
}

// writeFailLink 让 Write 失败，其余方法最小实现。
type writeFailLink struct{ err error }

func (w *writeFailLink) Write([]byte) error           { return w.err }
func (w *writeFailLink) ReadFull(int) ([]byte, error) { return nil, io.EOF }
func (w *writeFailLink) Close() error                 { return nil }
func (w *writeFailLink) SetDeadline(time.Time) error  { return nil }
func (w *writeFailLink) Drain() error                 { return nil }
func (w *writeFailLink) Lock()                        {}
func (w *writeFailLink) Unlock()                      {}

func TestExchangeWriteFailureIsLinkError(t *testing.T) {
	sentinel := errors.New("broken pipe")
	c := scriptedConn(t, func(dlt.Frame) []byte { return nil })
	c.link = &writeFailLink{err: sentinel}
	_, err := c.exchange(context.Background(), []byte{0x68}, "read")
	if !errors.Is(err, sentinel) {
		t.Fatalf("应保留写错误: %v", err)
	}
	if driver.KindOf(err) != driver.ErrDisconnected || !driver.IsRetryable(err) {
		t.Fatalf("写失败应是可重试断链: kind=%v err=%v", driver.KindOf(err), err)
	}
	if c.linkErr == nil {
		t.Fatal("写失败必须记进 linkErr，后续点不再发帧")
	}
}

func TestDeadlineFallback(t *testing.T) {
	if got := (&conn{}).deadline(); got != 3*time.Second {
		t.Fatalf("零超时兜底 = %v, want 3s", got)
	}
	if got := (&conn{timeout: 750 * time.Millisecond}).deadline(); got != 750*time.Millisecond {
		t.Fatalf("显式超时被改写 = %v", got)
	}
}

// timeoutError 实现 Timeout()==true；slowError 实现 Timeout()==false——
// 后者必须被当成普通读错，否则「对端已断开」会被误报成「设备慢」。
type timeoutError struct{}

func (timeoutError) Error() string { return "i/o timeout" }
func (timeoutError) Timeout() bool { return true }

type slowError struct{}

func (slowError) Error() string { return "connection reset" }
func (slowError) Timeout() bool { return false }

func TestReadErrorClassification(t *testing.T) {
	c := &conn{devID: "meter"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.readError("read", io.EOF, ctx); driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("ctx 到期优先判超时: %v", err)
	}
	if err := c.readError("read", timeoutError{}, context.Background()); driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("Timeout()==true 应判超时: %v", err)
	}
	if err := c.readError("read", slowError{}, context.Background()); driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("Timeout()==false 应判断链: %v", err)
	}
	if err := c.readError("read", io.EOF, context.Background()); driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("非超时读错应判断链: %v", err)
	}
}

// ---------------------------------------------------------------------------
// classify / resolve / 便利函数
// ---------------------------------------------------------------------------

func TestClassifyKinds(t *testing.T) {
	c := &conn{devID: "meter"}
	cases := []struct {
		name string
		err  error
		want driver.ErrorKind
		// 只有异常应答的分类信息里必须带 DI；校验和/普通错误的原文已含
		// 地址与控制码，再硬塞 DI 只会重复。
		wantDI bool
	}{
		{"no data", &dlt.Exception{Code: dlt.ErrNoData}, driver.ErrAddress, true},
		{"password", &dlt.Exception{Code: dlt.ErrPassword}, driver.ErrPermission, true},
		{"other", &dlt.Exception{Code: dlt.ErrOther}, driver.ErrProtocol, true},
		{"baud", &dlt.Exception{Code: dlt.ErrBaud}, driver.ErrProtocol, true},
		{"checksum", &dlt.ChecksumError{Addr: mustAddr(t, "000000000042"), Ctrl: 0x91, Got: 1, Want: 2}, driver.ErrProtocol, false},
		{"plain", errors.New("boom"), driver.ErrProtocol, false},
	}
	for _, tc := range cases {
		err := c.classify(mustDI(t, "02010100"), "read", tc.err)
		if driver.KindOf(err) != tc.want {
			t.Fatalf("%s: kind = %v, want %v (%v)", tc.name, driver.KindOf(err), tc.want, err)
		}
		if tc.wantDI && !strings.Contains(err.Error(), "02010100") {
			t.Fatalf("%s: 错误应带 DI: %v", tc.name, err)
		}
	}
	// 地址类不可重试：改 DI 才能解决。
	if driver.IsRetryable(c.classify(mustDI(t, "02010100"), "read", &dlt.Exception{Code: dlt.ErrNoData})) {
		t.Fatal("地址类异常被标成可重试")
	}
}

func TestResolveErrorsAndBlockWidth(t *testing.T) {
	c := &conn{devID: "meter"}
	if _, _, err := c.resolve(driver.PointRef{Address: model.Address{Area: "zz"}}); err == nil ||
		driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("非法 DI: %v", err)
	}
	if _, _, err := c.resolve(driver.PointRef{Address: model.Address{Area: "03010000"}}); err == nil ||
		!strings.Contains(err.Error(), "未收录") {
		t.Fatalf("未收录 DI: %v", err)
	}
	di, item, err := c.resolve(driver.PointRef{Address: model.Address{Area: "0201FF00", Length: 6}})
	if err != nil {
		t.Fatalf("数据块: %v", err)
	}
	if di.String() != "0201FF00" || item.Width != 6 {
		t.Fatalf("数据块解析 = %s width=%d", di, item.Width)
	}

	if _, _, err := c.resolveWrite(driver.WriteRequest{Address: model.Address{Area: "zz"}}); err == nil ||
		driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("写非法 DI: %v", err)
	}
	if _, _, err := c.resolveWrite(driver.WriteRequest{Address: model.Address{Area: "03010000"}}); err == nil ||
		!strings.Contains(err.Error(), "未收录") {
		t.Fatalf("写未收录 DI: %v", err)
	}
	_, item, err = c.resolveWrite(driver.WriteRequest{Address: model.Address{Area: "0201FF00", Length: 8}})
	if err != nil || item.Width != 8 {
		t.Fatalf("写数据块宽 = %d, err=%v", item.Width, err)
	}
}

func TestParseDIFailureIsAddressError(t *testing.T) {
	c := &conn{devID: "meter"}
	_, err := c.parseDI("read", "not-hex")
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("parseDI: %v", err)
	}
	if driver.IsRetryable(err) {
		t.Fatalf("DI 拼错不应可重试: %v", err)
	}
}

func TestIsTimeoutNil(t *testing.T) {
	if isTimeout(nil) {
		t.Fatal("nil 不是超时")
	}
}

func TestWithPreamble(t *testing.T) {
	frame := []byte{dlt.Preamble, dlt.Preamble, 0x68, 0x01, 0x02}
	got := withPreamble(frame, 0)
	if len(got) != 3 || got[0] != 0x68 {
		t.Fatalf("n=0 = % x，应剥掉全部前导", got)
	}
	got = withPreamble(frame, 4)
	if len(got) != 7 {
		t.Fatalf("n=4 长度 = %d, want 7", len(got))
	}
	for i := 0; i < 4; i++ {
		if got[i] != dlt.Preamble {
			t.Fatalf("前导[%d] = %#x", i, got[i])
		}
	}
	if got[4] != 0x68 {
		t.Fatalf("帧首 = %#x", got[4])
	}
	if got := withPreamble([]byte{0x68}, 4); len(got) != 5 || got[0] != dlt.Preamble {
		t.Fatalf("无前导输入 = % x", got)
	}
}
