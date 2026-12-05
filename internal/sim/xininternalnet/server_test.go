package xininternalnet_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	xindrv "uic/internal/driver/xininternalnet"
	"uic/internal/model"
	"uic/internal/sim/xininternalnet"
)

const (
	codeD = 0x0A
	codeM = 0x0B
)

func openXin(t *testing.T, addr string) driver.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := xindrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xininternalnet",
			Transport: model.Transport{Kind: "tcp", Address: addr}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"dataCodes": "d=0x0A,m=0x0B"}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c
}

func sampleByID(s []driver.RawSample) map[string]driver.RawSample {
	m := make(map[string]driver.RawSample, len(s))
	for _, x := range s {
		m[x.PointID] = x
	}
	return m
}

// TestXinWordReadRoundTrip 预置 D 区字，主站读回（逆向、未经真机验证）。
func TestXinWordReadRoundTrip(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetWord(codeD, 0x100, 0xBEEF)
	srv.SetWord(codeD, 0x101, 0x1234)

	c := openXin(t, srv.Addr())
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
	byID := sampleByID(got)
	if v := byID["w100"].Value.Num; uint32(v) != 0xBEEF {
		t.Fatalf("w100 = %#x, want BEEF", uint32(v))
	}
	if v := byID["w101"].Value.Num; uint32(v) != 0x1234 {
		t.Fatalf("w101 = %#x, want 1234", uint32(v))
	}
}

// TestXinMultiWordRead 一次读两字（uint32），守护 DCBA 字序。
func TestXinMultiWordRead(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	// 低字在前 + 每字小端：0xDEADBEEF → w0=BEEF, w1=DEAD。
	srv.SetWord(codeD, 0x200, 0xBEEF)
	srv.SetWord(codeD, 0x201, 0xDEAD)

	c := openXin(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "rd", Points: []driver.PointRef{
			{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x200, Bit: -1}, DataType: model.TypeUint32},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || uint32(got[0].Value.Num) != 0xDEADBEEF {
		t.Fatalf("d0 = %+v, want DEADBEEF", got)
	}
}

// TestXinWriteWordRead 写一个字再读回。
func TestXinWriteWordRead(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	c := openXin(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "w0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x300, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0xCAFE)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not OK: %+v", res[0])
	}
	if v := srv.Word(codeD, 0x300); v != 0xCAFE {
		t.Fatalf("sim w300 = %#x, want CAFE", v)
	}
}

// TestXinWriteMultiWord 写 uint32（两字），验证线上排布。
func TestXinWriteMultiWord(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	c := openXin(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x400, Bit: -1},
			DataType: model.TypeUint32, Value: model.NumValue(model.TypeUint32, 0xDEADBEEF)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not OK: %+v", res[0])
	}
	if lo, hi := srv.Word(codeD, 0x400), srv.Word(codeD, 0x401); lo != 0xBEEF || hi != 0xDEAD {
		t.Fatalf("sim w400/w401 = %#x/%#x, want BEEF/DEAD", lo, hi)
	}
}

// TestXinBitReadWrite 位读写（M 区）。
func TestXinBitReadWrite(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetBit(codeM, 3, true)
	c := openXin(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "rd", Points: []driver.PointRef{
			{ID: "m0", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: -1}, DataType: model.TypeBool},
			{ID: "m3", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 3, Bit: -1}, DataType: model.TypeBool},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := sampleByID(got)
	if byID["m0"].Value.Bool {
		t.Fatal("m0 = true, want false")
	}
	if !byID["m3"].Value.Bool {
		t.Fatal("m3 = false, want true")
	}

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
	if !srv.Bit(codeM, 5) {
		t.Fatal("sim m5 = false, want true")
	}
}

// TestXinUnsortedPoints 点位乱序时仍按最小偏移取窗口（守护 lo=min 假设）。
func TestXinUnsortedPoints(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetWord(codeD, 0x500, 0x1111)
	srv.SetWord(codeD, 0x501, 0x2222)
	c := openXin(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "rd", Points: []driver.PointRef{
			{ID: "hi", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x501, Bit: -1}, DataType: model.TypeUint16},
			{ID: "lo", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0x500, Bit: -1}, DataType: model.TypeUint16},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := sampleByID(got)
	if uint32(byID["hi"].Value.Num) != 0x2222 || uint32(byID["lo"].Value.Num) != 0x1111 {
		t.Fatalf("unsorted read = %+v / %+v", byID["hi"], byID["lo"])
	}
}

// TestXinUnknownAreaRejected 未配置的区必须报 ErrUnsupported，不猜 DataCode。
func TestXinUnknownAreaRejected(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	c := openXin(t, srv.Addr())
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "rd", Points: []driver.PointRef{
			{ID: "zz", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		}},
	})
	if err == nil {
		t.Fatal("unknown area accepted")
	}
	if len(got) != 1 || driver.KindOf(got[0].Err) != driver.ErrUnsupported {
		t.Fatalf("sample = %+v, want ErrUnsupported", got)
	}
}

// TestXinHexArea 点位 area 直接写十六进制字节，无需 labels 映射。
func TestXinHexArea(t *testing.T) {
	srv, err := xininternalnet.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetWord(0x0C, 7, 0x55AA)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := xindrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xininternalnet",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "rd", Points: []driver.PointRef{
			{ID: "q", Address: model.Address{Kind: model.AddressRegister, Area: "0x0C", Offset: 7, Bit: -1}, DataType: model.TypeUint16},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || uint32(got[0].Value.Num) != 0x55AA {
		t.Fatalf("q = %+v, want 55AA", got)
	}
}
