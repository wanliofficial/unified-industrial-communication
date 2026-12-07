package modbusprofile

import (
	"context"
	"strings"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	sim "uic/internal/sim/modbus"
)

// TestOpenInnerRejects 串口编码/传输未知时报错（拨号前）。
func TestOpenInnerRejects(t *testing.T) {
	d := New(Options{Prefix: "test", Aliases: testAliases})
	if _, err := d.openInner(driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}},
		Device: model.Device{Labels: map[string]string{"encoding": "utf8"}}}); err == nil {
		t.Fatal("未知 encoding 应报错")
	}
	if _, err := d.openInner(driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "udp"}}}); err == nil {
		t.Fatal("未知 transport 应报错")
	}
}

func testChannel() model.Channel {
	return model.Channel{
		ID: "ch1", Protocol: "test",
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

func newSim(t *testing.T) *sim.Server {
	t.Helper()
	s, err := sim.NewServer("127.0.0.1:0", 512)
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestSharedLoopback 通过共享驱动连到内置从站：字区/线圈/离散输入读写。
// 这是 megmeet 与 yaskawa 共用的机制，测一次即可。
func TestSharedLoopback(t *testing.T) {
	s := newSim(t)
	d := New(Options{Prefix: "test", Aliases: testAliases})

	ch := testChannel()
	ch.Transport.Address = s.Addr()
	c, err := d.Open(context.Background(), driver.OpenConfig{Channel: ch, Device: testDevice("d=holding:4,m=coil:100,x=discrete:20")})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	s.SetHolding(4, 1234)
	s.SetCoil(100, true)
	s.SetDiscrete(20, true)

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
	if v := byID["u16"].Value.Num; v != 1234 {
		t.Fatalf("u16 = %v, want 1234", v)
	}
	if !byID["m"].Value.Bool || !byID["x"].Value.Bool {
		t.Fatalf("m/x 应为 true: %+v", byID)
	}
}

// TestOpenRejectsBoolOnWordViaShared 共享 checkPoints 的字区 bool 缺位号文案含「位号」。
func TestOpenRejectsBoolOnWordViaShared(t *testing.T) {
	d := New(Options{Prefix: "test", Aliases: testAliases})
	dev := testDevice("d=holding:0", model.Point{
		ID: "p1", Enabled: true,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1, Bit: -1},
		DataType: model.TypeBool,
	})
	_, err := d.Open(context.Background(), driver.OpenConfig{Channel: testChannel(), Device: dev})
	if err == nil || !strings.Contains(err.Error(), "位号") {
		t.Fatalf("字区 bool 缺位号应报错且含「位号」: %v", err)
	}
}

// TestOpenRejectsNumericOnBitViaShared 位区数值点位文案含「位区」。
func TestOpenRejectsNumericOnBitViaShared(t *testing.T) {
	d := New(Options{Prefix: "test", Aliases: testAliases})
	dev := testDevice("m=coil:0", model.Point{
		ID: "p1", Enabled: true,
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 100, Length: 1, Bit: -1},
		DataType: model.TypeUint16,
	})
	_, err := d.Open(context.Background(), driver.OpenConfig{Channel: testChannel(), Device: dev})
	if err == nil || !strings.Contains(err.Error(), "位区") {
		t.Fatalf("位区数值点位应报错且含「位区」: %v", err)
	}
}
