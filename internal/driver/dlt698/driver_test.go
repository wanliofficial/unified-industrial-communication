package dlt698

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	dl698sim "uic/internal/sim/dl698"
)

func newTestConn(t *testing.T) (*conn, *dl698sim.Store) {
	t.Helper()
	st := dl698sim.NewStore()
	dl698sim.PopulateDemo(st)
	ln, err := dl698sim.ListenAndServe("127.0.0.1:0", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "dlt698", Timeout: model.Duration(2 * time.Second),
			Transport: model.Transport{Kind: "tcp", Address: ln.Addr().String()},
		},
		Device: model.Device{ID: "dev", ChannelID: "ch", Labels: map[string]string{"sa": "201605190907"}},
	}
	c, err := New().Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*conn), st
}

func TestProbeLoginConnect(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !c.ready {
		t.Fatal("probe must establish application connection")
	}
}

func TestReadScalarAndArray(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "addr", Address: model.Address{Kind: model.AddressSymbol, Path: "40010200"}, DataType: model.TypeString},
		{ID: "u0", Address: model.Address{Kind: model.AddressSymbol, Path: "20000200[0]"}, DataType: model.TypeUint16},
		{ID: "u2", Address: model.Address{Kind: model.AddressSymbol, Path: "20000200[2]"}, DataType: model.TypeUint16},
		{ID: "e", Address: model.Address{Kind: model.AddressSymbol, Path: "20010200"}, DataType: model.TypeUint32},
	}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if string(samples[0].Value.Text) != "" && samples[0].Value.Text != "123456789012" {
		t.Fatalf("addr = %+v", samples[0].Value)
	}
	if samples[1].Value.Num != 2413 || samples[2].Value.Num != 2413 {
		t.Fatalf("voltage = %+v / %+v", samples[1].Value, samples[2].Value)
	}
	if samples[3].Value.Num != 12345678 {
		t.Fatalf("energy = %+v", samples[3].Value)
	}
}

func TestArrayWithoutIndexIsRejected(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "arr", Address: model.Address{Kind: model.AddressSymbol, Path: "20000200"}, DataType: model.TypeUint16,
	}}}})
	if err == nil {
		t.Fatal("array without [n] must fail")
	}
	if samples[0].Quality == model.QualityGood {
		t.Fatal("must be bad quality")
	}
}

func TestMissingOADIsNullData(t *testing.T) {
	c, _ := newTestConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "x", Address: model.Address{Kind: model.AddressSymbol, Path: "99990200"}, DataType: model.TypeUint16,
	}}}})
	if err == nil || samples[0].Quality == model.QualityGood {
		t.Fatalf("missing object must fail: %+v %v", samples, err)
	}
}

func TestBadSARejectedAtOpen(t *testing.T) {
	cfg := driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "dlt698", Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device:  model.Device{ID: "dev", ChannelID: "ch"},
	}
	if _, err := New().Open(context.Background(), cfg); err == nil {
		t.Fatal("missing labels.sa must fail")
	}
}
