package fxserial

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	fxsim "uic/internal/sim/fxserial"
)

func newTestConn(t *testing.T) *conn {
	t.Helper()
	st := fxsim.NewStore()
	fxsim.PopulateDemo(st)
	ln, err := fxsim.ListenAndServe("127.0.0.1:0", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "fxserial", Timeout: model.Duration(2 * time.Second),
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

func TestReadWordsAndFloat(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		{ID: "d1", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "d2f", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 2, Bit: -1}, DataType: model.TypeFloat32},
	}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if samples[0].Value.Num != 1234 || samples[1].Value.Num != 42 {
		t.Fatalf("d0/d1 = %+v / %+v", samples[0], samples[1])
	}
	if samples[2].Value.Num != 25.5 {
		t.Fatalf("d2 float = %v", samples[2].Value.Num)
	}
}

func TestNonDAreaRejected(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "m0", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: -1}, DataType: model.TypeBool,
	}}}})
	if err == nil || samples[0].Quality == model.QualityGood {
		t.Fatal("non-D area must fail")
	}
}

func TestWriteUnsupported(t *testing.T) {
	c := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{{
		PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil || res[0].OK {
		t.Fatal("write must be rejected")
	}
}
