package ineasy_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	inedrv "uic/internal/driver/ineasy"
	"uic/internal/model"
	"uic/internal/sim/ineasy"
)

func openEasy(t *testing.T, addr string) driver.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := inedrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "ineasy",
			Transport: model.Transport{Kind: "tcp", Address: addr}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c
}

// TestIneasyReadRoundTrip 预置字设备，主站读回（逆向、未经真机验证）。
func TestIneasyReadRoundTrip(t *testing.T) {
	srv, err := ineasy.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("ineasy sim: %v", err)
	}
	defer srv.Close()
	srv.SetWord(0x100, 0xBEEF)
	srv.SetWord(0x101, 0x1234)

	c := openEasy(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "rd", Points: []driver.PointRef{
			{ID: "w100", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x100, Bit: -1}, DataType: model.TypeUint16},
			{ID: "w101", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x101, Bit: -1}, DataType: model.TypeUint16},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if v := byID["w100"].Value.Num; uint32(v) != 0xBEEF {
		t.Fatalf("w100 = %#x, want 0xBEEF", uint32(v))
	}
	if v := byID["w101"].Value.Num; uint32(v) != 0x1234 {
		t.Fatalf("w101 = %#x, want 0x1234", uint32(v))
	}
}

// TestIneasyWriteRead 写一个字再读回。
func TestIneasyWriteRead(t *testing.T) {
	srv, err := ineasy.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("ineasy sim: %v", err)
	}
	defer srv.Close()
	c := openEasy(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "w0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x200, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0xCAFE)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not OK: %+v", res[0])
	}
	if v := srv.Word(0x200); v != 0xCAFE {
		t.Fatalf("sim w200 = %#x, want 0xCAFE", v)
	}
}

// TestIneasyWriteMultiRead 一次写两个字（uint32）再读回，守护多字字节序
// （逆向、未经真机验证：单字测试掩盖不了逐字小端的排布错误）。
func TestIneasyWriteMultiRead(t *testing.T) {
	srv, err := ineasy.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("ineasy sim: %v", err)
	}
	defer srv.Close()
	c := openEasy(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x300, Bit: -1},
			DataType: model.TypeUint32, Value: model.NumValue(model.TypeUint32, 0xDEADBEEF)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not OK: %+v", res[0])
	}
	// 小端逐字：低字 0xBEEF 在前，高字 0xDEAD 在后。
	if lo, hi := srv.Word(0x300), srv.Word(0x301); lo != 0xBEEF || hi != 0xDEAD {
		t.Fatalf("sim w300/w301 = %#x/%#x, want BEEF/DEAD", lo, hi)
	}
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "rd", Points: []driver.PointRef{
			{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x300, Bit: -1}, DataType: model.TypeUint32},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || uint32(got[0].Value.Num) != 0xDEADBEEF {
		t.Fatalf("read back = %+v, want DEADBEEF", got)
	}
}
