package inovancelink_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	inodrv "uic/internal/driver/inovancelink"
	"uic/internal/model"
	inosim "uic/internal/sim/inovancelink"
)

// TestInovanceLinkRoundTrip 从站预置字设备，主站按 FX-Links 区名读回。
func TestInovanceLinkRoundTrip(t *testing.T) {
	srv, err := inosim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("inovancelink sim: %v", err)
	}
	defer srv.Close()

	srv.SetWord('D', 100, 0x1234)
	srv.SetWord('D', 101, 0x5678)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := inodrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "inovancelink",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 0, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "sd", Points: []driver.PointRef{
			{ID: "d100", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeUint16, Length: 1},
			{ID: "d101", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 101, Length: 1, Bit: -1}, DataType: model.TypeUint16, Length: 1},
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
	if v := byID["d101"].Value.Num; v != 0x5678 {
		t.Fatalf("D101 = %#x, want 0x5678", uint32(v))
	}
}

// TestInovanceLinkWriteRead 写一个字再读回，验证 WW 端到端。
func TestInovanceLinkWriteRead(t *testing.T) {
	srv, err := inosim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("inovancelink sim: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := inodrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "inovancelink",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 0, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0xBEEF)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not OK: %+v", res[0])
	}
	if v := srv.Word('D', 0); v != 0xBEEF {
		t.Fatalf("sim D0 = %#x, want 0xBEEF", v)
	}
}

// TestInovanceLinkRejectsBitDevice 位设备（BR 未实现）必须报不支持，而不是静默。
func TestInovanceLinkRejectsBitDevice(t *testing.T) {
	srv, err := inosim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("inovancelink sim: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := inodrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "inovancelink",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 0, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "sm", Points: []driver.PointRef{
			{ID: "m0", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		}},
	})
	// 整段都是未实现的位设备：Read 在顶层返回 ErrUnsupported（而不是静默
	// 给出假值，也不是逐点伪装成功）。
	if err == nil {
		t.Fatalf("bit-device read should fail, got %+v", got)
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("err kind = %v, want ErrUnsupported (%v)", driver.KindOf(err), err)
	}
}
