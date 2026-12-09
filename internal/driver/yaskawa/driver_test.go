package yaskawa

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	sim "uic/internal/sim/modbus"
	"uic/internal/transport"
)

// TestMeta 声明安川 MEMOBUS 是 Modbus 主站，支持读写/批读/位访问，不支持订阅/
// 浏览/发现，且把 labels.areas 作为对外配置项暴露；名称标 ⚠️ 诚实边界。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "yaskawa" {
		t.Fatalf("Meta.ID = %q, want yaskawa", m.ID)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("SDKVersion = %q, want %q", m.SDKVersion, driver.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v, want [master]", m.Roles)
	}
	wantTr := map[string]bool{"tcp": false, "serial": false}
	for _, tr := range m.Transports {
		if _, ok := wantTr[tr]; ok {
			wantTr[tr] = true
		}
	}
	for tr, seen := range wantTr {
		if !seen {
			t.Fatalf("Transports 缺 %q: %v", tr, m.Transports)
		}
	}
	if !m.Accepts(model.AddressRegister) {
		t.Fatal("AddressKinds 必须含 register")
	}
	c := m.Capabilities
	if c.Read != driver.CapSupported || c.Write != driver.CapSupported ||
		c.MultiRead != driver.CapSupported || c.BitAccess != driver.CapSupported {
		t.Fatalf("capabilities = %+v", c)
	}
	if c.Subscribe != driver.CapUnsupported || c.Browse != driver.CapUnsupported ||
		c.Discovery != driver.CapUnsupported {
		t.Fatalf("capabilities = %+v", c)
	}
	if !strings.Contains(m.Name, "⚠️") {
		t.Fatalf("Meta.Name 应标诚实边界 ⚠️: %q", m.Name)
	}
	hasAreas := false
	for _, f := range m.ConfigFields {
		if f.Name == "labels.areas" {
			hasAreas = true
		}
	}
	if !hasAreas {
		t.Fatal("ConfigFields 必须暴露 labels.areas")
	}
	if len(m.PointFields) == 0 || len(m.PointFields[0].Enum) == 0 {
		t.Fatalf("PointFields 缺 address.area 枚举: %+v", m.PointFields)
	}
}

func testChannel() model.Channel {
	return model.Channel{
		ID: "ch1", Protocol: "yaskawa",
		Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"},
		Timeout:   model.Duration(time.Second),
	}
}

func testDevice(areas string, pts ...model.Point) model.Device {
	d := model.Device{
		ID: "dev1", ChannelID: "ch1", UnitID: 1,
		Interval: model.Duration(time.Second), Enabled: true,
		Points: pts,
	}
	if areas != "" {
		d.Labels = map[string]string{"areas": areas}
	}
	return d
}

func regPoint(id, area string, off int, dt model.DataType, length int) model.Point {
	return model.Point{
		ID: id,
		Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: off,
			Length: length, Bit: -1},
		DataType: dt, Enabled: true,
	}
}

// TestOpenRejectsUnknownArea 未声明的厂商区名必须在拨号前报错，含 labels.areas 与区名。
func TestOpenRejectsUnknownArea(t *testing.T) {
	dev := testDevice("", regPoint("p1", "d", 0, model.TypeUint16, 1))
	_, err := New().Open(context.Background(), driver.OpenConfig{Channel: testChannel(), Device: dev})
	if err == nil {
		t.Fatal("未声明的区应报错")
	}
	if !strings.Contains(err.Error(), "labels.areas") || !strings.Contains(err.Error(), "d") {
		t.Fatalf("错误信息不可操作: %v", err)
	}
}

// TestOpenRejectsBoolOnWord 字区 bool 缺位号报错，含「位号」。
func TestOpenRejectsBoolOnWord(t *testing.T) {
	dev := testDevice("d=holding:0", regPoint("p1", "d", 100, model.TypeBool, 1))
	_, err := New().Open(context.Background(), driver.OpenConfig{Channel: testChannel(), Device: dev})
	if err == nil || !strings.Contains(err.Error(), "位号") {
		t.Fatalf("字区 bool 缺位号应报错: %v", err)
	}
}

// TestOpenRejectsNumericOnBit 位区数值点位报错，含「位区」。
func TestOpenRejectsNumericOnBit(t *testing.T) {
	dev := testDevice("m=coil:0", regPoint("p1", "m", 100, model.TypeUint16, 1))
	_, err := New().Open(context.Background(), driver.OpenConfig{Channel: testChannel(), Device: dev})
	if err == nil || !strings.Contains(err.Error(), "位区") {
		t.Fatalf("位区数值点位应报错: %v", err)
	}
}

func newSim(t *testing.T) *sim.Server {
	t.Helper()
	s, err := sim.NewServer("127.0.0.1:0", 512)
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestLoopbackRead 显式映射做真实 TCP 回环：字区/线圈/离散输入读取。
func TestLoopbackRead(t *testing.T) {
	s := newSim(t)
	s.SetHolding(4, 4321)
	s.SetCoil(100, true)
	s.SetDiscrete(20, true)
	ch := testChannel()
	ch.Transport.Address = s.Addr()
	c, err := New().Open(context.Background(), driver.OpenConfig{Channel: ch,
		Device: testDevice("d=holding:4,m=coil:100,x=discrete:20")})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	got, err := c.Read(context.Background(), []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{
			{ID: "u16", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeUint16, Length: 1},
		}},
		{ID: "s2", Points: []driver.PointRef{
			{ID: "m", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
		{ID: "s3", Points: []driver.PointRef{
			{ID: "x", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, sm := range got {
		byID[sm.PointID] = sm
	}
	if v := byID["u16"].Value.Num; v != 4321 {
		t.Fatalf("u16 = %v, want 4321", v)
	}
	if !byID["m"].Value.Bool || !byID["x"].Value.Bool {
		t.Fatalf("m/x 应为 true: %+v", byID)
	}
}

// TestLoopbackWrite 字区/线圈写入后经从站读回。
func TestLoopbackWrite(t *testing.T) {
	s := newSim(t)
	ch := testChannel()
	ch.Transport.Address = s.Addr()
	c, err := New().Open(context.Background(), driver.OpenConfig{Channel: ch,
		Device: testDevice("d=holding:4,m=coil:100")})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	if _, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "w1", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 77),
	}}); err != nil {
		t.Fatalf("write holding: %v", err)
	}
	if v := s.Holding(5); v != 77 {
		t.Fatalf("holding[5] = %d, want 77", v)
	}

	if _, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "w2", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 1, Length: 1, Bit: -1},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}}); err != nil {
		t.Fatalf("write coil: %v", err)
	}
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "m1", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 1, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
	}}})
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if len(got) != 1 || !got[0].Value.Bool {
		t.Fatalf("coil 写回读 = %+v, want true", got)
	}
}

// TestNewWithDialerUsesDial 注入 dialer 必须真正用于建链（而非仅构造非 nil）。
func TestNewWithDialerUsesDial(t *testing.T) {
	sentinel := errors.New("dial sentinel")
	dial := func(context.Context, string, time.Duration) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithDialer(dial).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "yaskawa",
			Transport: model.Transport{Kind: "tcp", Address: "192.0.2.1:502"}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true},
	})
	if err == nil || !strings.Contains(err.Error(), "dial sentinel") {
		t.Fatalf("应使用注入 dialer 并回传其错误: %v", err)
	}
}

// TestNewWithSerialUsesSerial 注入串口打开器必须真正用于建链。
func TestNewWithSerialUsesSerial(t *testing.T) {
	sentinel := errors.New("serial sentinel")
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithSerial(op).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "yaskawa",
			Transport: model.Transport{Kind: "serial", Port: "/dev/uic-nonexistent", Baud: 9600, DataBits: 8, Parity: "none", StopBits: 1}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"encoding": "rtu"}},
	})
	if err == nil || !strings.Contains(err.Error(), "serial sentinel") {
		t.Fatalf("应使用注入串口并回传其错误: %v", err)
	}
}
