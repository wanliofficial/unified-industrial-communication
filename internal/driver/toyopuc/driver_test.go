package toyopuc

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	tpsim "uic/internal/sim/toyopuc"
)

func newTestConn(t *testing.T) *conn {
	t.Helper()
	st := tpsim.NewStore()
	tpsim.PopulateDemo(st)
	ln, err := tpsim.ListenAndServe("127.0.0.1:0", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "toyopuc", Timeout: model.Duration(2 * time.Second),
			Transport: model.Transport{Kind: "tcp", Address: ln.Addr().String()},
		},
		Device: model.Device{ID: "dev", ChannelID: "ch"},
	}
	c, err := New().Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*conn)
}

func TestReadWordAndBit(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		{ID: "d1", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "m0", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: -1}, DataType: model.TypeBool},
	}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if samples[0].Value.Num != 1234 || samples[1].Value.Num != 42 {
		t.Fatalf("d0/d1 = %+v / %+v", samples[0], samples[1])
	}
	if !samples[2].Value.Bool {
		t.Fatalf("m0 = %+v", samples[2])
	}
}

func TestWriteWordAndBit(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	reqs := []driver.WriteRequest{
		{PointID: "d2", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 2, Bit: -1}, DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 777)},
		{PointID: "m1", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 1, Bit: -1}, DataType: model.TypeBool, Value: model.BoolValue(true)},
	}
	res, err := c.Write(ctx, reqs)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	for _, r := range res {
		if !r.OK {
			t.Fatalf("write %s not ok: %+v", r.PointID, r)
		}
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "d2", Address: reqs[0].Address, DataType: model.TypeUint16},
		{ID: "m1", Address: reqs[1].Address, DataType: model.TypeBool},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if samples[0].Value.Num != 777 || !samples[1].Value.Bool {
		t.Fatalf("read back %+v / %+v", samples[0], samples[1])
	}
}

func TestBoolOnWordWithoutBitRejected(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "bad", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1}, DataType: model.TypeBool,
	}}}})
	if err == nil || samples[0].Quality == model.QualityGood {
		t.Fatal("bool without bit must fail")
	}
}
