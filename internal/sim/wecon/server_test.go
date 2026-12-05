package wecon_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	wecondrv "uic/internal/driver/wecon"
	"uic/internal/model"
	weconsim "uic/internal/sim/wecon"
)

// TestWeConRoundTrip 从站预置高位段软元件，维控主站按维控区名读回。
// 地址 = base + 十进制点序：D100→4196、M100→4196、X10(八进制)→57344+8=57352。
func TestWeConRoundTrip(t *testing.T) {
	srv, err := weconsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("wecon sim: %v", err)
	}
	defer srv.Close()

	srv.SetHolding(4196, 0x1234) // D100 → holding 4096+100
	srv.SetCoil(4196, true)      // M100 → coil 4096+100
	srv.SetDiscrete(57352, true) // X10（八进制，点序 8）→ discrete 57344+8

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := wecondrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "wecon",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 1, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	// 维控各软元件区落在不同 Modbus 区（d→holding、m→coil、x→discrete），
	// modbus 驱动不允许一个 span 混用多区，故按区分 span。
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "sd", Points: []driver.PointRef{
			{ID: "d100", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeUint16, Length: 1},
		}},
		{ID: "sm", Points: []driver.PointRef{
			{ID: "m100", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
		{ID: "sx", Points: []driver.PointRef{
			{ID: "x8", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 8, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if v := byID["d100"].Value.Num; v != 0x1234 {
		t.Fatalf("D100 = %#x, want 0x1234", uint32(v))
	}
	if !byID["m100"].Value.Bool {
		t.Fatal("M100 = false, want true")
	}
	if !byID["x8"].Value.Bool {
		t.Fatal("X10(offset 8) = false, want true")
	}
}
