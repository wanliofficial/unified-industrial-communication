package xinje_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	xinjedrv "uic/internal/driver/xinje"
	"uic/internal/model"
	xinjessim "uic/internal/sim/xinje"
)

// TestXinjeRoundTrip 从站预置 XD 系列高位段软元件，信捷主站按信捷区名读回。
// XD base：D→0、X→20480、Y→24576。X0/Y0 落高位段，需 size 覆盖。
func TestXinjeRoundTrip(t *testing.T) {
	srv, err := xinjessim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("xinje sim: %v", err)
	}
	defer srv.Close()

	srv.SetHolding(0, 0x1234)    // D0 → holding 0
	srv.SetCoil(24576, true)     // Y0 → coil 24576
	srv.SetDiscrete(20480, true) // X0 → discrete 20480

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := xinjedrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xinje",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 1, Enabled: true,
			Labels: map[string]string{"series": "xd"}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	// 信捷各软元件区落在不同 Modbus 区（d→holding、y→coil、x→discrete），
	// modbus 驱动不允许一个 span 混用多区，故按区分 span。
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "sd", Points: []driver.PointRef{
			{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeUint16, Length: 1},
		}},
		{ID: "sy", Points: []driver.PointRef{
			{ID: "y0", Address: model.Address{Kind: model.AddressRegister, Area: "y", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
		{ID: "sx", Points: []driver.PointRef{
			{ID: "x0", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if v := byID["d0"].Value.Num; v != 0x1234 {
		t.Fatalf("D0 = %#x, want 0x1234", uint32(v))
	}
	if !byID["y0"].Value.Bool {
		t.Fatal("Y0 = false, want true")
	}
	if !byID["x0"].Value.Bool {
		t.Fatal("X0 = false, want true")
	}
}

// TestXinjeSeriesXC XC 系列 base 不同：X→16384、Y→18432。
func TestXinjeSeriesXC(t *testing.T) {
	srv, err := xinjessim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("xinje sim: %v", err)
	}
	defer srv.Close()

	srv.SetDiscrete(16384, true) // XC X0 → discrete 16384
	srv.SetCoil(18432, true)     // XC Y0 → coil 18432

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := xinjedrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xinje",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 1, Enabled: true,
			Labels: map[string]string{"series": "xc"}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "sy", Points: []driver.PointRef{
			{ID: "y0", Address: model.Address{Kind: model.AddressRegister, Area: "y", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
		{ID: "sx", Points: []driver.PointRef{
			{ID: "x0", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if !byID["x0"].Value.Bool {
		t.Fatal("XC X0 = false, want true")
	}
	if !byID["y0"].Value.Bool {
		t.Fatal("XC Y0 = false, want true")
	}
}
