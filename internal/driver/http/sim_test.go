package http

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	httpsim "uic/internal/sim/http"
)

// TestSimRoundTrip 是主站与内置演示服务的回环自检。
//
// 它证明的是「驱动与演示服务端的形状对得上」，让 examples/http.json 在没有
// 真实对端时能跑起来；它**不构成任何真实系统接口形状的证据**——对接真实
// 系统时以对方的接口文档为准。
func TestSimRoundTrip(t *testing.T) {
	srv, err := httpsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()

	ch := model.Channel{
		ID: "ch", Protocol: "http",
		Transport: model.Transport{Kind: "tcp", Address: srv.URL()},
		Timeout:   model.Duration(3 * time.Second),
	}

	// JSON 形状
	jsonDev := model.Device{
		ID: "gw", ChannelID: "ch", Interval: model.Duration(time.Second), Enabled: true,
		Labels: map[string]string{"path": "/api/v1/status", "format": "json"},
		Points: []model.Point{
			{ID: "temp", Address: model.Address{Kind: model.AddressSymbol, Path: "data.env.temp"},
				DataType: model.TypeFloat32, Enabled: true},
			{ID: "run", Address: model.Address{Kind: model.AddressSymbol, Path: "data.running"},
				DataType: model.TypeBool, Enabled: true},
			{ID: "cnt", Address: model.Address{Kind: model.AddressSymbol, Path: "data.lines[0].count"},
				DataType: model.TypeUint32, Enabled: true},
		},
	}
	c, err := New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: jsonDev})
	if err != nil {
		t.Fatalf("open json: %v", err)
	}
	defer c.Close()
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "temp"}, {ID: "run"}, {ID: "cnt"},
	}}})
	if err != nil {
		t.Fatalf("read json: %v", err)
	}
	for _, s := range samples {
		if s.Err != nil {
			t.Fatalf("%s: %v", s.PointID, s.Err)
		}
	}
	if !samples[1].Value.Bool {
		t.Fatalf("running = %v, want true", samples[1].Value)
	}

	// 老式 CGI 形状
	cgiDev := model.Device{
		ID: "meter", ChannelID: "ch", Interval: model.Duration(time.Second), Enabled: true,
		Labels: map[string]string{"path": "/cgi-bin/read.cgi?dev=1", "format": "form"},
		Points: []model.Point{
			{ID: "u", Address: model.Address{Kind: model.AddressSymbol, Path: "U"},
				DataType: model.TypeFloat32, Enabled: true},
			{ID: "ep", Address: model.Address{Kind: model.AddressSymbol, Path: "Ep"},
				DataType: model.TypeFloat64, Enabled: true},
		},
	}
	c2, err := New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: cgiDev})
	if err != nil {
		t.Fatalf("open form: %v", err)
	}
	defer c2.Close()
	samples, err = c2.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "u"}, {ID: "ep"},
	}}})
	if err != nil {
		t.Fatalf("read form: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v < 200 || v > 240 {
		t.Fatalf("U = %v, want ~220", samples[0].Value)
	}
	if v, _ := samples[1].Value.AsFloat(); v < 12345 {
		t.Fatalf("Ep = %v, want ~12345", samples[1].Value)
	}
}
