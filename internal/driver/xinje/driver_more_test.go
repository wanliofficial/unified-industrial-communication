package xinje

import (
	"context"
	"errors"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	xinjessim "uic/internal/sim/xinje"
	"uic/internal/transport"
)

// 本文件补 driver_test.go 未覆盖的传输选择、建链、委托读写与区表分支。
// 真 I/O 走「真 TCP + 内置 sim/xinje（底层 Modbus TCP 从站）」回环；串口分帧
// 选择用注入的 Opener 只构造内层驱动（不实际打开串口）。

func newSim(t *testing.T) *xinjessim.Server {
	t.Helper()
	srv, err := xinjessim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("xinje sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func openSim(t *testing.T, srv *xinjessim.Server, series string) driver.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xinje",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 1, Enabled: true,
			Labels: map[string]string{"series": series}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func dummyOpener() func(transport.SerialConfig) (transport.Stream, error) {
	return func(transport.SerialConfig) (transport.Stream, error) { return nil, nil }
}

// ---------------------------------------------------------------------------
// 传输选择：openInner
// ---------------------------------------------------------------------------

func TestNewWithDialerAndSerial(t *testing.T) {
	dial := func(context.Context, string, time.Duration) (transport.Stream, error) { return nil, nil }
	if d := NewWithDialer(dial); d == nil || d.dial == nil {
		t.Fatal("NewWithDialer 应保留注入的 dialer")
	}
	if d := NewWithSerial(dummyOpener()); d == nil || d.serial == nil {
		t.Fatal("NewWithSerial 应保留注入的串口打开器")
	}
}

func TestOpenInnerTCP(t *testing.T) {
	// 无注入 → 真实 dialer 的 Modbus 驱动。
	if d, err := (&Driver{}).openInner(driver.OpenConfig{Channel: model.Channel{
		Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:502"}}}); err != nil || d == nil {
		t.Fatalf("tcp 默认: %v %v", d, err)
	}
	// 注入 dialer → 使用注入链路的 Modbus 驱动。
	dial := func(context.Context, string, time.Duration) (transport.Stream, error) { return nil, nil }
	if d, err := NewWithDialer(dial).openInner(driver.OpenConfig{Channel: model.Channel{
		Transport: model.Transport{Kind: "tcp"}}}); err != nil || d == nil {
		t.Fatalf("tcp 注入: %v %v", d, err)
	}
}

func TestOpenInnerSerial(t *testing.T) {
	cases := []struct {
		name     string
		encoding string
		inject   bool
	}{
		{"rtu-default", "", false},
		{"rtu-explicit", "rtu", false},
		{"rtu-injected", "rtu", true},
		{"ascii", "ascii", false},
		{"ascii-injected", "ascii", true},
		{"case-space", "  ASCII ", false},
	}
	for _, tc := range cases {
		d := &Driver{}
		if tc.inject {
			d = NewWithSerial(dummyOpener())
		}
		cfg := driver.OpenConfig{
			Channel: model.Channel{Transport: model.Transport{Kind: "serial", Port: "/dev/null"}},
			Device:  model.Device{Labels: map[string]string{"encoding": tc.encoding}},
		}
		if drv, err := d.openInner(cfg); err != nil || drv == nil {
			t.Fatalf("%s: %v %v", tc.name, drv, err)
		}
	}
}

func TestOpenInnerBadEncoding(t *testing.T) {
	_, err := (&Driver{}).openInner(driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "serial"}},
		Device:  model.Device{Labels: map[string]string{"encoding": "weird"}},
	})
	if err == nil {
		t.Fatal("未知串口编码应报错")
	}
}

func TestOpenInnerBadTransport(t *testing.T) {
	_, err := (&Driver{}).openInner(driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "udp"}},
	})
	if err == nil {
		t.Fatal("不支持的传输应报错")
	}
}

// ---------------------------------------------------------------------------
// Open：成功、传输/编码/链路错误
// ---------------------------------------------------------------------------

func TestOpenSuccessAndDelegate(t *testing.T) {
	srv := newSim(t)
	srv.SetHolding(0, 0x1234)
	srv.SetCoil(24576, true)     // XD Y0
	srv.SetDiscrete(20480, true) // XD X0

	c := openSim(t, srv, "xd")
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}

	got, err := c.Read(context.Background(), []driver.ReadSpan{
		{ID: "sd", Points: []driver.PointRef{{ID: "d0",
			Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16, Length: 1}}},
		{ID: "sy", Points: []driver.PointRef{{ID: "y0",
			Address:  model.Address{Kind: model.AddressRegister, Area: "y", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeBool, Length: 1}}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if uint32(byID["d0"].Value.Num) != 0x1234 || !byID["y0"].Value.Bool {
		t.Fatalf("读回错误: %+v", byID)
	}
}

func TestOpenSeriesSelection(t *testing.T) {
	srv := newSim(t)
	cases := []struct {
		in   string
		want string
	}{
		{"", "xd"},
		{"xd", "xd"},
		{"XC", "xc"},
		{"  xc ", "xc"},
		{"zzz", "xd"},
	}
	for _, tc := range cases {
		c := openSim(t, srv, tc.in)
		cc, ok := c.(*Conn)
		if !ok {
			t.Fatalf("连接类型错误: %T", c)
		}
		if cc.series != tc.want {
			t.Fatalf("series(%q) = %q, want %q", tc.in, cc.series, tc.want)
		}
	}
}

func TestOpenErrors(t *testing.T) {
	// 不支持的传输。
	if _, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "udp"}}}); err == nil {
		t.Fatal("不支持传输的 Open 应报错")
	}
	// 未知串口编码。
	if _, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "serial"}},
		Device:  model.Device{Labels: map[string]string{"encoding": "weird"}}}); err == nil {
		t.Fatal("未知编码的 Open 应报错")
	}
	// 不可达 TCP。
	if _, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}}}); err == nil {
		t.Fatal("不可达 TCP 的 Open 应报错")
	}
}

// ---------------------------------------------------------------------------
// Conn：翻译错误与写委托
// ---------------------------------------------------------------------------

func TestReadUnknownArea(t *testing.T) {
	srv := newSim(t)
	c := openSim(t, srv, "xd")
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "z", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1},
		DataType: model.TypeUint16}}}})
	if err == nil || got != nil {
		t.Fatalf("未知区读应报错且不返回样本: %+v %v", got, err)
	}
	if !contains(err.Error(), "未知区名") {
		t.Fatalf("应命中驱动层未知区翻译: %v", err)
	}
}

func TestWriteUnknownArea(t *testing.T) {
	srv := newSim(t)
	c := openSim(t, srv, "xd")
	got, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "z",
		Address:  model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)}})
	if err == nil || got != nil {
		t.Fatalf("未知区写应报错且不返回结果: %+v %v", got, err)
	}
	if !contains(err.Error(), "z") {
		t.Fatalf("错误应带点位 id: %v", err)
	}
	if !contains(err.Error(), "未知区名") {
		t.Fatalf("应命中驱动层未知区翻译: %v", err)
	}
}

func TestWriteRoundTrip(t *testing.T) {
	srv := newSim(t)
	c := openSim(t, srv, "xd")
	res, err := c.Write(context.Background(), []driver.WriteRequest{
		{PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0x0063)},
		{PointID: "y0", Address: model.Address{Kind: model.AddressRegister, Area: "y", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeBool, Value: model.BoolValue(true)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(res) != 2 || !res[0].OK || !res[1].OK {
		t.Fatalf("写结果错误: %+v", res)
	}
	if srv.Holding(0) != 0x0063 {
		t.Fatalf("D0 = %#x, want 0x0063", srv.Holding(0))
	}
	// 写后按线圈区读回 Y0（XD base 24576）。
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "sy", Points: []driver.PointRef{{
		ID: "y0", Address: model.Address{Kind: model.AddressRegister, Area: "y", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeBool, Length: 1}}}})
	if err != nil || len(got) != 1 || !got[0].Value.Bool {
		t.Fatalf("写后读回 Y0 失败: %+v %v", got, err)
	}
}

func TestSpanTranslateEmpty(t *testing.T) {
	if out, err := spanTranslate("xd", nil); err != nil || len(out) != 0 {
		t.Fatalf("空 span 翻译 = %+v %v", out, err)
	}
	if out, err := reqTranslate("xd", nil); err != nil || len(out) != 0 {
		t.Fatalf("空写翻译 = %+v %v", out, err)
	}
}

func TestSpanTranslateError(t *testing.T) {
	_, err := spanTranslate("xd", []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "z", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}}}}})
	if err == nil {
		t.Fatal("未知区 span 翻译应报错")
	}
}

// ---------------------------------------------------------------------------
// area.go：Lookup / IsBits / OctalLabel
// ---------------------------------------------------------------------------

func TestLookupSeriesDefaulting(t *testing.T) {
	// 空/未知系列按 xd；大小写与空白归一。
	for _, series := range []string{"", "xd", "XD", "zzz"} {
		spec, ok := Lookup("x", series)
		if !ok || spec.base != 20480 {
			t.Fatalf("Lookup(x,%q) = {%v,%d}, want xd base 20480", series, ok, spec.base)
		}
	}
	if spec, ok := Lookup(" X ", " XC "); !ok || spec.base != 16384 {
		t.Fatalf("Lookup(X,xc) = {%v,%d}, want 16384", ok, spec.base)
	}
	if _, ok := Lookup("zzz", "xd"); ok {
		t.Fatal("未知区应 ok=false")
	}
}

func TestIsBits(t *testing.T) {
	if !(areaSpec{area: model.MappingCoil}).IsBits() {
		t.Fatal("coil 应判为位区")
	}
	if !(areaSpec{area: model.MappingDiscrete}).IsBits() {
		t.Fatal("discrete 应判为位区")
	}
	if (areaSpec{area: model.MappingHolding}).IsBits() {
		t.Fatal("holding 不应判为位区")
	}
}

func TestOctalLabel(t *testing.T) {
	cases := []struct {
		area   string
		offset int
		want   string
	}{
		{"x", 0, "X0"},
		{"X", 8, "X10"},
		{"y", 9, "Y11"},
		{" Y ", 16, "Y20"},
		{"d", 8, ""},
		{"x", -1, ""},
	}
	for _, c := range cases {
		if got := OctalLabel(c.area, c.offset); got != c.want {
			t.Errorf("OctalLabel(%q,%d) = %q, want %q", c.area, c.offset, got, c.want)
		}
	}
}

// contains 是小字符串包含工具，避免引入 strings 依赖。
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 注入链路确认被真正使用（否则纯「非 nil」断言无法区分是否忽略注入）
// ---------------------------------------------------------------------------

func TestOpenUsesInjectedDialer(t *testing.T) {
	sentinel := errors.New("dial sentinel")
	dial := func(context.Context, string, time.Duration) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithDialer(dial).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xinje",
			Transport: model.Transport{Kind: "tcp", Address: "192.0.2.1:502"}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true}})
	if err == nil || !contains(err.Error(), "dial sentinel") {
		t.Fatalf("应使用注入 dialer 并回传其错误: %v", err)
	}
}

func TestOpenRTUUsesInjectedSerial(t *testing.T) {
	sentinel := errors.New("serial sentinel")
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithSerial(op).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xinje",
			Transport: model.Transport{Kind: "serial", Port: "/dev/uic-nonexistent", Baud: 9600, DataBits: 8, Parity: "none", StopBits: 1}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"encoding": "rtu"}}})
	if err == nil || !contains(err.Error(), "serial sentinel") {
		t.Fatalf("应使用注入串口并回传其错误: %v", err)
	}
}

func TestOpenASCIIUsesInjectedSerial(t *testing.T) {
	sentinel := errors.New("ascii serial sentinel")
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithSerial(op).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xinje",
			Transport: model.Transport{Kind: "serial", Port: "/dev/uic-nonexistent", Baud: 9600, DataBits: 8, Parity: "none", StopBits: 1}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"encoding": "ascii"}}})
	if err == nil || !contains(err.Error(), "ascii serial sentinel") {
		t.Fatalf("应使用注入串口并回传其错误: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Conn Close / Probe 委托可观测
// ---------------------------------------------------------------------------

func TestCloseDelegates(t *testing.T) {
	sentinel := errors.New("close sentinel")
	stub := &stubConn{closeErr: sentinel}
	c := &Conn{inner: stub, series: "xd"}
	if err := c.Close(); !errors.Is(err, sentinel) {
		t.Fatalf("Close 应透传内层错误: %v", err)
	}
	if !stub.closed {
		t.Fatal("Close 必须调用内层 Close")
	}
}

func TestProbeDelegates(t *testing.T) {
	sentinel := errors.New("probe sentinel")
	c := &Conn{inner: &stubConn{probeErr: sentinel}, series: "xd"}
	if err := c.Probe(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("Probe 应透传内层错误: %v", err)
	}
}

// stubConn 是可注入的内层连接，用于直测委托而不触达真实 I/O。
type stubConn struct {
	probeErr error
	closeErr error
	closed   bool
}

func (s *stubConn) Probe(context.Context) error { return s.probeErr }
func (s *stubConn) Read(context.Context, []driver.ReadSpan) ([]driver.RawSample, error) {
	return nil, nil
}
func (s *stubConn) Write(context.Context, []driver.WriteRequest) ([]driver.WriteResult, error) {
	return nil, nil
}
func (s *stubConn) Close() error { s.closed = true; return s.closeErr }

// ---------------------------------------------------------------------------
// spanTranslate 保留 span ID
// ---------------------------------------------------------------------------

func TestSpanTranslatePreservesID(t *testing.T) {
	out, err := spanTranslate("xd", []driver.ReadSpan{{ID: "keepme", Points: []driver.PointRef{{
		ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1}}}}})
	if err != nil || len(out) != 1 {
		t.Fatalf("translate: %+v %v", out, err)
	}
	if out[0].ID != "keepme" {
		t.Fatalf("span ID = %q, want keepme", out[0].ID)
	}
}

// ---------------------------------------------------------------------------
// Keys 顺序
// ---------------------------------------------------------------------------

func TestKeys(t *testing.T) {
	want := []string{"d", "m", "s", "x", "y"}
	got := Keys()
	if len(got) != len(want) {
		t.Fatalf("Keys = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Keys = %v, want %v", got, want)
		}
	}
}
