package vigor_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	vigdrv "uic/internal/driver/vigor"
	"uic/internal/model"
	vigsim "uic/internal/sim/vigor"
)

func openVigor(t *testing.T, addr string) driver.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := vigdrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "vigor",
			Transport: model.Transport{Kind: "tcp", Address: addr}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 0, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c
}

// TestVigorWordRoundTrip 预置字设备，主站读回。
func TestVigorWordRoundTrip(t *testing.T) {
	srv, err := vigsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("vigor sim: %v", err)
	}
	defer srv.Close()
	srv.SetWord("d", 100, 0x1234)
	srv.SetWord("d", 101, 0x5678)

	c := openVigor(t, srv.Addr())
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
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

// TestVigorWordWriteRead 写一个字再读回。
func TestVigorWordWriteRead(t *testing.T) {
	srv, err := vigsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("vigor sim: %v", err)
	}
	defer srv.Close()

	c := openVigor(t, srv.Addr())
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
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
	if v := srv.Word("d", 0); v != 0xBEEF {
		t.Fatalf("sim D0 = %#x, want 0xBEEF", v)
	}
}

// TestVigorBitRoundTrip 预置位设备，主站读回。
func TestVigorBitRoundTrip(t *testing.T) {
	srv, err := vigsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("vigor sim: %v", err)
	}
	defer srv.Close()
	srv.SetBit("m", 0, true)
	srv.SetBit("m", 1, false)
	srv.SetBit("m", 2, true)

	c := openVigor(t, srv.Addr())
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "sm", Points: []driver.PointRef{
			{ID: "m0", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: -1}, DataType: model.TypeBool},
			{ID: "m1", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 1, Bit: -1}, DataType: model.TypeBool},
			{ID: "m2", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 2, Bit: -1}, DataType: model.TypeBool},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	want := map[string]bool{"m0": true, "m1": false, "m2": true}
	for id, w := range want {
		if byID[id].Value.Bool != w {
			t.Fatalf("%s = %v, want %v", id, byID[id].Value.Bool, w)
		}
	}
}

// TestVigorBitWrite 写一个位设备再读回。
func TestVigorBitWrite(t *testing.T) {
	srv, err := vigsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("vigor sim: %v", err)
	}
	defer srv.Close()

	c := openVigor(t, srv.Addr())
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "m5", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 5, Bit: -1},
			DataType: model.TypeBool, Value: model.BoolValue(true)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not OK: %+v", res[0])
	}
	if !srv.Bit("m", 5) {
		t.Fatal("sim M5 should be true")
	}
}

// TestVigorBitOnRegWrite 原子写 D.b（寄存器第 n 位），随后读字可见该位。
func TestVigorBitOnRegWrite(t *testing.T) {
	srv, err := vigsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("vigor sim: %v", err)
	}
	defer srv.Close()

	c := openVigor(t, srv.Addr())
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "d10.3", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 10, Length: 1, Bit: 3},
			DataType: model.TypeBool, Value: model.BoolValue(true)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not OK: %+v", res[0])
	}
	if v := srv.Word("d", 10); v&(1<<3) == 0 {
		t.Fatalf("sim D10 = %#x, bit3 should be set", v)
	}
}
