package hostlinkc

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	hlcsim "uic/internal/sim/hostlinkc"
)

func newTestConn(t *testing.T) (*conn, *hlcsim.Store) {
	t.Helper()
	st := hlcsim.NewStore()
	hlcsim.PopulateDemo(st)
	ln, err := hlcsim.ListenAndServe("127.0.0.1:0", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "hostlink-cmode", Timeout: model.Duration(2 * time.Second),
			Transport: model.Transport{Kind: "tcp", Address: ln.Addr().String()},
		},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 0},
	}
	c, err := New().Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*conn), st
}

func TestReadWordBitAndProbe(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "dm0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		{ID: "dm1b2", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 1, Bit: 2}, DataType: model.TypeBool},
		{ID: "ar0", Address: model.Address{Kind: model.AddressRegister, Area: "ar", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
	}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if samples[0].Value.Num != 1234 {
		t.Fatalf("dm0 = %+v", samples[0])
	}
	if !samples[1].Value.Bool {
		t.Fatalf("dm1.2 = %+v", samples[1])
	}
	if samples[2].Value.Num != 7 {
		t.Fatalf("ar0 = %+v", samples[2])
	}
}

func TestWriteThenRead(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := driver.WriteRequest{
		PointID: "dm2", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 2, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 777),
	}
	res, err := c.Write(ctx, []driver.WriteRequest{req})
	if err != nil || len(res) != 1 || !res[0].OK {
		t.Fatalf("Write: %+v %v", res, err)
	}
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "dm2", Address: req.Address, DataType: model.TypeUint16,
	}}}})
	if err != nil || samples[0].Value.Num != 777 {
		t.Fatalf("read back: %+v %v", samples, err)
	}
}

func TestBoolWriteRejected(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{{
		PointID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 1, Bit: 2},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	if err == nil || res[0].OK {
		t.Fatal("bit write must be rejected")
	}
}
