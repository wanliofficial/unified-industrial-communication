package lsisxgt

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	xgtsim "uic/internal/sim/lsisxgt"
)

func newTestConn(t *testing.T) (*conn, *xgtsim.Store) {
	t.Helper()
	st := xgtsim.NewStore()
	xgtsim.PopulateDemo(st)
	ln, err := xgtsim.ListenAndServe("127.0.0.1:0", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "lsis-xgt", Timeout: model.Duration(2 * time.Second),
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

func TestReadWordAndBit(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "D", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		{ID: "d1", Address: model.Address{Kind: model.AddressRegister, Area: "D", Offset: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "m0", Address: model.Address{Kind: model.AddressRegister, Area: "M", Offset: 0, Bit: 0}, DataType: model.TypeBool},
	}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if samples[0].Value.Num != 1234 {
		t.Fatalf("d0 = %+v", samples[0])
	}
	if samples[1].Value.Num != 42 {
		t.Fatalf("d1 = %+v", samples[1])
	}
	if !samples[2].Value.Bool {
		t.Fatalf("m0 = %+v", samples[2])
	}
}

func TestWriteThenRead(t *testing.T) {
	c, st := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req := driver.WriteRequest{
		PointID: "d2", Address: model.Address{Kind: model.AddressRegister, Area: "D", Offset: 2, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 777),
	}
	res, err := c.Write(ctx, []driver.WriteRequest{req})
	if err != nil || len(res) != 1 || !res[0].OK {
		t.Fatalf("Write: %+v %v", res, err)
	}
	if got := st.Get("%DW2"); len(got) != 2 || got[0] != 0x09 || got[1] != 0x03 {
		t.Fatalf("sim store % X", got)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "d2", Address: req.Address, DataType: model.TypeUint16,
	}}}})
	if err != nil || samples[0].Value.Num != 777 {
		t.Fatalf("Read back: %+v %v", samples, err)
	}
}

func TestBoolRequiresBitOnWordDevice(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "bad", Address: model.Address{Kind: model.AddressRegister, Area: "D", Offset: 0, Bit: -1}, DataType: model.TypeBool,
	}}}})
	if err == nil {
		t.Fatal("bool on D without bit must fail")
	}
	if samples[0].Quality == model.QualityGood {
		t.Fatal("bad point must be bad quality")
	}
}

func TestProbeAndUint32(t *testing.T) {
	c, st := newTestConn(t)
	st.SetBytes("%DD9", 0x02, 0x00, 0x01, 0x00) // 0x00010002, word 9
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "d9", Address: model.Address{Kind: model.AddressRegister, Area: "D", Offset: 9, Bit: -1}, DataType: model.TypeUint32,
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	if samples[0].Value.Num != 0x00010002 {
		t.Fatalf("uint32 = %v", samples[0].Value.Num)
	}
}
