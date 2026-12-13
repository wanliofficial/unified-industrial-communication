package ppi

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	ppisim "uic/internal/sim/ppi"
)

func newTestConn(t *testing.T) *conn {
	t.Helper()
	st := ppisim.NewStore(2)
	ppisim.PopulateDemo(st)
	ln, err := ppisim.ListenAndServe("127.0.0.1:0", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "ppi", Timeout: model.Duration(2 * time.Second),
			Transport: model.Transport{Kind: "tcp", Address: ln.Addr().String()},
		},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 2},
	}
	c, err := New().Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*conn)
}

func TestReadBoolAndWords(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "m0", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: 0}, DataType: model.TypeBool},
		{ID: "v0", Address: model.Address{Kind: model.AddressRegister, Area: "v", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		{ID: "v2", Address: model.Address{Kind: model.AddressRegister, Area: "v", Offset: 2, Bit: -1}, DataType: model.TypeUint16},
	}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !samples[0].Value.Bool {
		t.Fatalf("m0 = %+v", samples[0])
	}
	if samples[1].Value.Num != 1234 || samples[2].Value.Num != 42 {
		t.Fatalf("v0/v2 = %+v / %+v", samples[1], samples[2])
	}
}

func TestWriteWordAndBit(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	reqs := []driver.WriteRequest{
		{PointID: "v4", Address: model.Address{Kind: model.AddressRegister, Area: "v", Offset: 4, Bit: -1}, DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 777)},
		{PointID: "m0.1", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: 1}, DataType: model.TypeBool, Value: model.BoolValue(true)},
	}
	res, err := c.Write(ctx, reqs)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	for _, r := range res {
		if !r.OK {
			t.Fatalf("write %s failed: %+v", r.PointID, r)
		}
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "v4", Address: reqs[0].Address, DataType: model.TypeUint16},
		{ID: "m0.1", Address: reqs[1].Address, DataType: model.TypeBool},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if samples[0].Value.Num != 777 || !samples[1].Value.Bool {
		t.Fatalf("read back %+v / %+v", samples[0], samples[1])
	}
}

func TestBadStationRejected(t *testing.T) {
	cfg := driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "ppi", Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device:  model.Device{ID: "dev", ChannelID: "ch", UnitID: 200},
	}
	if _, err := New().Open(context.Background(), cfg); err == nil {
		t.Fatal("station 200 must be rejected")
	}
}
