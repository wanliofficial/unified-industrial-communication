package delta

import (
	"context"
	"errors"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	deltasim "uic/internal/sim/delta"
	"uic/internal/transport"
)

// 本文件补 driver_test.go 未覆盖的建链、委托读写、Close/Probe 透传与
// area.go 的展示/枚举分支。真 I/O 走「真 TCP + 内置 sim/delta（底层 Modbus
// TCP 从站）」回环；串口编码选择用注入 Opener 只构造内层驱动。

func newSim(t *testing.T) *deltasim.Server {
	t.Helper()
	srv, err := deltasim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("delta sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func openSim(t *testing.T, srv *deltasim.Server) driver.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "delta",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 1, Enabled: true},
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
// 构造与注入链路被真正使用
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

func TestOpenUsesInjectedDialer(t *testing.T) {
	sentinel := errors.New("dial sentinel")
	dial := func(context.Context, string, time.Duration) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithDialer(dial).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "delta",
			Transport: model.Transport{Kind: "tcp", Address: "192.0.2.1:502"}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true}})
	if err == nil || !contains(err.Error(), "dial sentinel") {
		t.Fatalf("应使用注入 dialer 并回传其错误: %v", err)
	}
}

func TestOpenASCIIUsesInjectedSerial(t *testing.T) {
	sentinel := errors.New("ascii serial sentinel")
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithSerial(op).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "delta",
			Transport: model.Transport{Kind: "serial", Port: "/dev/uic-nonexistent", Baud: 9600, DataBits: 7, Parity: "even", StopBits: 1}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"encoding": "ascii"}}})
	if err == nil || !contains(err.Error(), "ascii serial sentinel") {
		t.Fatalf("应使用注入串口并回传其错误: %v", err)
	}
}

func TestOpenRTUUsesInjectedSerial(t *testing.T) {
	sentinel := errors.New("rtu serial sentinel")
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithSerial(op).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "delta",
			Transport: model.Transport{Kind: "serial", Port: "/dev/uic-nonexistent", Baud: 9600, DataBits: 8, Parity: "none", StopBits: 1}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"encoding": "rtu"}}})
	if err == nil || !contains(err.Error(), "rtu serial sentinel") {
		t.Fatalf("应使用注入串口并回传其错误: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Open：成功与三类错误
// ---------------------------------------------------------------------------

func TestOpenSuccessAndDelegate(t *testing.T) {
	srv := newSim(t)
	srv.SetHolding(0, 0x1234)
	srv.SetCoil(0, true)     // Delta Y0 → coil 0
	srv.SetDiscrete(0, true) // Delta X0 → discrete 0

	c := openSim(t, srv)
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
		{ID: "sx", Points: []driver.PointRef{{ID: "x0",
			Address:  model.Address{Kind: model.AddressRegister, Area: "x", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeBool, Length: 1}}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if uint32(byID["d0"].Value.Num) != 0x1234 || !byID["y0"].Value.Bool || !byID["x0"].Value.Bool {
		t.Fatalf("读回错误: %+v", byID)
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

func TestOpenInnerCaseInsensitiveEncoding(t *testing.T) {
	d := NewWithSerial(dummyOpener())
	inner, err := d.openInner(driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "serial"}},
		Device:  model.Device{Labels: map[string]string{"encoding": "  RTU "}}})
	if err != nil || inner.Meta().ID != "modbus-rtu" {
		t.Fatalf("大小写/空白编码应归一到 rtu: %v %v", inner, err)
	}
}

// ---------------------------------------------------------------------------
// Conn：未知区与写往返
// ---------------------------------------------------------------------------

func TestReadUnknownArea(t *testing.T) {
	srv := newSim(t)
	c := openSim(t, srv)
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
	c := openSim(t, srv)
	got, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "z",
		Address:  model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)}})
	if err == nil || got != nil {
		t.Fatalf("未知区写应报错且不返回结果: %+v %v", got, err)
	}
	if !contains(err.Error(), "未知区名") || !contains(err.Error(), "z") {
		t.Fatalf("错误应命中翻译并带点位 id: %v", err)
	}
}

func TestWriteRoundTrip(t *testing.T) {
	srv := newSim(t)
	c := openSim(t, srv)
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
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "sy", Points: []driver.PointRef{{
		ID: "y0", Address: model.Address{Kind: model.AddressRegister, Area: "y", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeBool, Length: 1}}}})
	if err != nil || len(got) != 1 || !got[0].Value.Bool {
		t.Fatalf("写后读回 Y0 失败: %+v %v", got, err)
	}
}

// ---------------------------------------------------------------------------
// 翻译：空、保留字段、span ID
// ---------------------------------------------------------------------------

func TestSpanTranslateEmpty(t *testing.T) {
	if out, err := spanTranslate(nil); err != nil || len(out) != 0 {
		t.Fatalf("空 span 翻译 = %+v %v", out, err)
	}
	if out, err := reqTranslate(nil); err != nil || len(out) != 0 {
		t.Fatalf("空写翻译 = %+v %v", out, err)
	}
}

func TestSpanTranslatePreservesID(t *testing.T) {
	out, err := spanTranslate([]driver.ReadSpan{{ID: "keepme", Points: []driver.PointRef{{
		ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1}}}}})
	if err != nil || len(out) != 1 {
		t.Fatalf("translate: %+v %v", out, err)
	}
	if out[0].ID != "keepme" {
		t.Fatalf("span ID = %q, want keepme", out[0].ID)
	}
}

func TestReqTranslatePreservesFields(t *testing.T) {
	out, err := reqTranslate([]driver.WriteRequest{{
		PointID:   "w",
		Address:   model.Address{Kind: model.AddressRegister, Area: "d", Offset: 7, Length: 1, Bit: -1},
		DataType:  model.TypeUint32,
		ByteOrder: "word",
		Value:     model.NumValue(model.TypeUint32, 0xDEADBEEF)}})
	if err != nil {
		t.Fatalf("reqTranslate: %v", err)
	}
	got := out[0]
	if got.PointID != "w" || got.DataType != model.TypeUint32 || got.ByteOrder != "word" {
		t.Fatalf("字段应保留: %+v", got)
	}
	if got.Value.Num != 0xDEADBEEF {
		t.Fatalf("Value 应保留: %+v", got.Value)
	}
	if got.Address.Offset != 7 {
		t.Fatalf("offset = %d, want 7", got.Address.Offset)
	}
}

// ---------------------------------------------------------------------------
// 委托可观测（stub）
// ---------------------------------------------------------------------------

func TestCloseDelegates(t *testing.T) {
	sentinel := errors.New("close sentinel")
	stub := &stubConn{closeErr: sentinel}
	c := &Conn{inner: stub}
	if err := c.Close(); !errors.Is(err, sentinel) {
		t.Fatalf("Close 应透传内层错误: %v", err)
	}
	if !stub.closed {
		t.Fatal("Close 必须调用内层 Close")
	}
}

func TestProbeDelegates(t *testing.T) {
	sentinel := errors.New("probe sentinel")
	c := &Conn{inner: &stubConn{probeErr: sentinel}}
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
// area.go：Lookup / Keys / OctalLabel
// ---------------------------------------------------------------------------

func TestLookupTable(t *testing.T) {
	cases := []struct {
		in   string
		want model.MappingArea
		ok   bool
	}{
		{"d", model.MappingHolding, true},
		{" R ", model.MappingHolding, true},
		{"M", model.MappingCoil, true},
		{"s", model.MappingCoil, true},
		{"y", model.MappingCoil, true},
		{"t", model.MappingCoil, true},
		{"c", model.MappingCoil, true},
		{"x", model.MappingDiscrete, true},
		{"td", model.MappingHolding, true},
		{"tc", model.MappingHolding, true},
		{"tn", model.MappingHolding, true},
		{"cn", model.MappingHolding, true},
		{"zzz", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := Lookup(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("Lookup(%q) = (%q,%v), want (%q,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestKeysExactOrder(t *testing.T) {
	want := []string{"c", "cn", "d", "m", "r", "s", "t", "tc", "td", "tn", "x", "y"}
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

func TestOctalLabelMore(t *testing.T) {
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
