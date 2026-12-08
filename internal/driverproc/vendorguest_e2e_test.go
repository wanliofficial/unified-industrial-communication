package driverproc_test

// R5-5d-ref：参考 vendor guest 的端到端验证。
//
// 把 testdata/vendorguest（一个仿真的寄存器/符号内存 guest）编译成子进程，
// 分别以 protocol=focas 与 protocol=euromap 拉起，走 ADR-0006 的 ext 全链路
// （Host 拉起 → 握手 → Adapter.Open → Read/Write/Close）。
//
// 这证明的是「ext 接入面对 FOCAS/Euromap 形态成立」——即一条 protocol 为
// focas/euromap 的通道能承载一个任意实现 RPC 契约的 guest 进程。它**不**证明
// 任一真实 FOCAS/Euromap 设备可采：guest 里的读写是仿真内存，不是厂商 SDK。
// vendor codec 本体（Fwlib32.dll 封装 / Euromap 63 文件处理器）由持授权 SDK 的
// 合作方在他们那一侧实现，见 ADR-0014 与 docs/03-product/09-vendor-driver-guest.md。

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"uic/internal/driver"
	"uic/internal/driverproc"
	"uic/internal/model"
)

var (
	vendorBuildOnce sync.Once
	vendorBin       string
	vendorBuildErr  error
)

// vendorGuestBinary 把 testdata/vendorguest 编到临时文件并缓存（整场只编一次）。
func vendorGuestBinary(t *testing.T) string {
	t.Helper()
	vendorBuildOnce.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		dir, err := os.MkdirTemp("", "uic-vendorguest-testbin")
		if err != nil {
			vendorBuildErr = err
			return
		}
		bin := filepath.Join(dir, "vendorguest")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		cmd := exec.Command(goBin(), "build", "-o", bin, "./internal/driverproc/testdata/vendorguest")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			vendorBuildErr = err
			t.Logf("build output:\n%s", out)
			return
		}
		vendorBin = bin
	})
	if vendorBuildErr != nil {
		t.Fatalf("编译 vendorguest 失败: %v", vendorBuildErr)
	}
	return vendorBin
}

// newVendorHost 以 protocol=proto 拉起参考 guest（env VENDORGUEST_PROTO=proto），
// 返回已就绪的 Host。用 "focas"/"euromap" 证明 ext 通道能承载这两个协议名。
func newVendorHost(t *testing.T, proto string) *driverproc.Host {
	t.Helper()
	host := driverproc.NewHost(driverproc.Options{
		Command: []string{vendorGuestBinary(t)},
		Env:     []string{"VENDORGUEST_PROTO=" + proto},
	}, proto)
	if err := host.EnsureUpForTest(); err != nil {
		t.Fatalf("ensureUp(%s): %v", proto, err)
	}
	t.Cleanup(func() { _ = host.StopForTest() })
	return host
}

func vendorMeta(proto string) driver.Meta {
	return driver.Meta{
		ID:           proto,
		Name:         "参考 vendor guest（FOCAS/Euromap 形态，仿真）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister, model.AddressSymbol},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported, MultiRead: driver.CapSupported,
		},
	}
}

// TestVendorGuestExtFocas 以 protocol=focas 走 ext 全链路，用**寄存器**寻址
// （FOCAS 的参数/寄存器形态）：Open → Probe → 默认读 → Write → 读回。
func TestVendorGuestExtFocas(t *testing.T) {
	host := newVendorHost(t, "focas")
	ad := driverproc.NewAdapter(host, "focas", vendorMeta("focas"))

	p0 := model.Point{ID: "p0", DataType: model.TypeFloat32, Enabled: true,
		Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 2}}
	p1 := model.Point{ID: "p1", DataType: model.TypeUint16, Enabled: true,
		Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1}}
	dev := model.Device{ID: "dev-focas", UnitID: 1, Enabled: true, Points: []model.Point{p0, p1}}

	ctx := context.Background()
	conn, err := ad.Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch-focas", Protocol: "focas", Transport: model.Transport{Kind: "tcp"}},
		Device:  dev,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	if err := conn.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	refs := []driver.PointRef{
		{ID: "p0", Address: p0.Address, DataType: model.TypeFloat32, Length: 2},
		{ID: "p1", Address: p1.Address, DataType: model.TypeUint16, Length: 1},
	}
	// 默认读：从未写过时，仿真 guest 返回 offset 派生值（p0=0, p1=100）。
	samples, err := conn.Read(ctx, []driver.ReadSpan{{ID: "s0", Points: refs}})
	if err != nil {
		t.Fatalf("Read(default): %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("default samples = %d, want 2", len(samples))
	}
	if samples[0].Quality != model.QualityGood || samples[1].Quality != model.QualityGood {
		t.Fatalf("default quality = %q/%q, want good", samples[0].Quality, samples[1].Quality)
	}

	// Write：写 p0=12.5、p1=42，再读回确认落值（guest 维护 written 表）。
	wres, err := conn.Write(ctx, []driver.WriteRequest{
		{PointID: "p0", Address: p0.Address, DataType: model.TypeFloat32, Value: model.NumValue(model.TypeFloat32, 12.5)},
		{PointID: "p1", Address: p1.Address, DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 42)},
	})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(wres) != 2 || !wres[0].OK || !wres[1].OK {
		t.Fatalf("write result = %+v", wres)
	}

	back, err := conn.Read(ctx, []driver.ReadSpan{{ID: "s1", Points: refs}})
	if err != nil {
		t.Fatalf("Read(back): %v", err)
	}
	if back[0].Value.Num != 12.5 {
		t.Fatalf("p0 read-back = %v, want 12.5", back[0].Value.Num)
	}
	if back[1].Value.Num != 42 {
		t.Fatalf("p1 read-back = %v, want 42", back[1].Value.Num)
	}
}

// TestVendorGuestExtEuromap 以 protocol=euromap 走 ext 全链路，用**符号**寻址
// （Euromap 63 的键/字段形态）：Open → Probe → Write → 读回。
func TestVendorGuestExtEuromap(t *testing.T) {
	host := newVendorHost(t, "euromap")
	ad := driverproc.NewAdapter(host, "euromap", vendorMeta("euromap"))

	p := model.Point{ID: "weight", DataType: model.TypeFloat32, Enabled: true,
		Address: model.Address{Kind: model.AddressSymbol, Path: "MAIN.value"}}
	dev := model.Device{ID: "dev-euromap", UnitID: 1, Enabled: true, Points: []model.Point{p}}

	ctx := context.Background()
	conn, err := ad.Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch-euromap", Protocol: "euromap", Transport: model.Transport{Kind: "tcp"}},
		Device:  dev,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	if err := conn.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	ref := driver.PointRef{ID: "weight", Address: p.Address, DataType: model.TypeFloat32}
	if _, err := conn.Write(ctx, []driver.WriteRequest{{
		PointID: "weight", Address: p.Address, DataType: model.TypeFloat32,
		Value: model.NumValue(model.TypeFloat32, 3.5),
	}}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	back, err := conn.Read(ctx, []driver.ReadSpan{{ID: "s0", Points: []driver.PointRef{ref}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(back) != 1 || back[0].PointID != "weight" {
		t.Fatalf("samples = %+v", back)
	}
	if back[0].Value.Num != 3.5 {
		t.Fatalf("weight read-back = %v, want 3.5", back[0].Value.Num)
	}
}
