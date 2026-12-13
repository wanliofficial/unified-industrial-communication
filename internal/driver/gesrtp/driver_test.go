package gesrtp

import (
	"context"
	"testing"
	"time"

	srtpcodec "uic/internal/codec/srtp"
	"uic/internal/driver"
	"uic/internal/model"
	gesrtpsim "uic/internal/sim/gesrtp"
)

func newTestConn(t *testing.T) (*conn, *gesrtpsim.Store) {
	t.Helper()
	st := gesrtpsim.NewStore()
	gesrtpsim.PopulateDemo(st)
	ln, err := gesrtpsim.ListenAndServe("127.0.0.1:0", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "ge-srtp", Timeout: model.Duration(2 * time.Second),
			Transport: model.Transport{Kind: "tcp", Address: ln.Addr().String()},
		},
		Device: model.Device{ID: "dev", ChannelID: "ch"},
	}
	c, err := New().Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*conn), st
}

func TestReadWordsAndBits(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	spans := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "r1", Address: model.Address{Kind: model.AddressRegister, Area: "R", Offset: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "r2", Address: model.Address{Kind: model.AddressRegister, Area: "R", Offset: 2, Bit: -1}, DataType: model.TypeInt16},
		{ID: "m1", Address: model.Address{Kind: model.AddressRegister, Area: "M", Offset: 1, Bit: -1}, DataType: model.TypeBool},
	}}}
	samples, err := c.Read(ctx, spans)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(samples) != 3 {
		t.Fatalf("got %d samples", len(samples))
	}
	if samples[0].Value.Num != 1234 || samples[0].Quality != model.QualityGood {
		t.Fatalf("r1 = %+v", samples[0])
	}
	if samples[1].Value.Num != 42 {
		t.Fatalf("r2 = %+v", samples[1])
	}
	if !samples[2].Value.Bool {
		t.Fatalf("m1 = %+v", samples[2])
	}
}

func TestWriteThenRead(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req := driver.WriteRequest{
		PointID: "r5", Address: model.Address{Kind: model.AddressRegister, Area: "R", Offset: 5, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 777),
	}
	res, err := c.Write(ctx, []driver.WriteRequest{req})
	if err != nil || len(res) != 1 || !res[0].OK {
		t.Fatalf("Write: %+v %v", res, err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "r5", Address: req.Address, DataType: model.TypeUint16,
	}}}})
	if err != nil || len(samples) != 1 || samples[0].Value.Num != 777 {
		t.Fatalf("Read back: %+v %v", samples, err)
	}
}

func TestProbeAndAddressValidation(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "bad", Address: model.Address{Kind: model.AddressRegister, Area: "R", Offset: 0, Bit: -1}, DataType: model.TypeUint16,
	}}}})
	if err == nil {
		t.Fatal("offset 0 must fail")
	}
	if samples[0].Quality == model.QualityGood {
		t.Fatal("bad point must not be good")
	}
}

func TestUint32AcrossTwoWords(t *testing.T) {
	c, st := newTestConn(t)
	// 低字在前：0x0001_0002 → word0=0x0002, word1=0x0001。
	st.SetWord(srtpcodec.SelR, 9, 0x0002, 0x0001)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "r10", Address: model.Address{Kind: model.AddressRegister, Area: "R", Offset: 10, Bit: -1},
		DataType: model.TypeUint32,
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	if samples[0].Value.Num != 0x00010002 {
		t.Fatalf("uint32 = %v want %d", samples[0].Value.Num, 0x00010002)
	}
}
