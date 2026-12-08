package abb

import (
	"context"
	"testing"

	"uic/internal/driver"
	abbdrv "uic/internal/driver/abb"
	"uic/internal/model"
)

// 回环：用 sim 起一个虚拟 RWS 控制器，让**真实 abb-rws 驱动**连上它读全部 4 个资源。
// 这证明 sim 复刻的 Digest + HAL JSON 与驱动的解析口径一致——是「无真机验收」的实证，
// 但仍只证驱动↔sim 自洽，不代表真实控制器行为。

func simDevice(points ...model.Point) model.Device {
	return model.Device{
		ID: "sim-dev", ChannelID: "ch", Enabled: true,
		Labels: map[string]string{"username": DefaultUser, "password": DefaultPass},
		Points: points,
	}
}

func simPoint(id, path, dt string) model.Point {
	return model.Point{ID: id, Enabled: true, DataType: model.DataType(dt),
		Address: model.Address{Kind: model.AddressSymbol, Path: path, Index: -1}}
}

func openDriver(t *testing.T, addr string, dev model.Device) driver.Conn {
	t.Helper()
	ch := model.Channel{ID: "ch", Protocol: "abb-rws",
		Transport: model.Transport{Kind: "tcp", Address: addr}}
	c, err := abbdrv.New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestSimLoopbackReadsAllResources(t *testing.T) {
	srv, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	pts := []model.Point{
		simPoint("ctrlstate", "rw/panel/ctrlstate", "string"),
		simPoint("speedratio", "rw/panel/speedratio", "uint16"),
		simPoint("opmode", "rw/panel/opmode", "string"),
		simPoint("ctrlexecstate", "rw/rapid/execution", "string"),
	}
	dev := simDevice(pts...)
	c := openDriver(t, srv.Addr(), dev)

	refs := make([]driver.PointRef, 0, len(pts))
	for _, p := range pts {
		refs = append(refs, driver.PointRefOf(dev, p))
	}
	out, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: refs}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(out) != len(pts) {
		t.Fatalf("samples = %d, want %d", len(out), len(pts))
	}
	m := make(map[string]driver.RawSample, len(out))
	for _, s := range out {
		m[s.PointID] = s
		if s.Quality != model.QualityGood {
			t.Fatalf("%s quality = %q, want good", s.PointID, s.Quality)
		}
	}
	if got := m["ctrlstate"].Value.Text; got != "motoron" {
		t.Fatalf("ctrlstate = %q, want motoron", got)
	}
	if got := m["speedratio"].Value.Num; got != 100 {
		t.Fatalf("speedratio = %v, want 100", got)
	}
	if got := m["opmode"].Value.Text; got != "AUTO" {
		t.Fatalf("opmode = %q, want AUTO", got)
	}
	if got := m["ctrlexecstate"].Value.Text; got != "stopped" {
		t.Fatalf("ctrlexecstate = %q, want stopped", got)
	}
}

// sim 的读数变化应反映到下一次读取（模拟设备侧状态改变）。
func TestSimSetReflectedOnNextRead(t *testing.T) {
	srv, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	if err := srv.Set("rw/panel/speedratio", 75); err != nil {
		t.Fatalf("set: %v", err)
	}
	dev := simDevice(simPoint("speedratio", "rw/panel/speedratio", "uint16"))
	c := openDriver(t, srv.Addr(), dev)

	out, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{driver.PointRefOf(dev, dev.Points[0])}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out[0].Value.Num != 75 {
		t.Fatalf("speedratio = %v, want 75", out[0].Value.Num)
	}
}

// Set 对未知资源必须报错（与驱动「表外路径 Open 期报错」同口径）。
func TestSimSetRejectsUnknownResource(t *testing.T) {
	srv, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.Set("rw/motionsupervision/state", "x"); err == nil {
		t.Fatal("Set on unknown resource should error")
	}
}
