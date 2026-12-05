package delta_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	deltadrv "uic/internal/driver/delta"
	"uic/internal/model"
	deltasim "uic/internal/sim/delta"
)

// TestDeltaRoundTrip 从站预置，Delta 主站按 Delta 区名读回各 Modbus 区。
func TestDeltaRoundTrip(t *testing.T) {
	srv, err := deltasim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("delta sim: %v", err)
	}
	defer srv.Close()

	srv.SetHolding(0, 0x1234) // D0
	srv.SetCoil(3, true)      // M3
	srv.SetDiscrete(8, true)  // X10（八进制）→ 十进制 offset 8

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := deltadrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "delta",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 1, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	// Delta 各软元件区落在不同 Modbus 区（d→holding、m→coil、x→discrete），
	// modbus 驱动不允许一个 span 混用多区，故按区分 span。
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "sd", Points: []driver.PointRef{
			{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeUint16, Length: 1},
		}},
		{ID: "sm", Points: []driver.PointRef{
			{ID: "m3", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 3, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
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
	if v := byID["d0"].Value.Num; v != 0x1234 {
		t.Fatalf("D0 = %#x, want 0x1234", uint32(v))
	}
	if !byID["m3"].Value.Bool {
		t.Fatal("M3 = false, want true")
	}
	if !byID["x8"].Value.Bool {
		t.Fatal("X10(offset 8) = false, want true")
	}
}
