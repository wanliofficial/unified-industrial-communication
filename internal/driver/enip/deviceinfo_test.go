package enip

import (
	"context"
	"testing"

	"uic/internal/codec/enip"
	"uic/internal/driver"
	"uic/internal/model"
	enipsim "uic/internal/sim/enip"
)

func deviceInfoConfig(addr string) driver.OpenConfig {
	return driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "enip",
			Transport: model.Transport{Kind: "tcp", Address: addr}},
		Device: model.Device{ID: "plc", ChannelID: "ch"},
	}
}

// TestDeviceInfoParse 锁定：sim 配了 identity 后，包级 DeviceInfo 能读到解析结果。
func TestDeviceInfoParse(t *testing.T) {
	srv := newSim(t)
	srv.SetIdentity(enip.IdentityInfo{
		VendorID: 1, ProductType: 12, ProductCode: 0x1234,
		MajorRev: 12, MinorRev: 1, SerialNumber: 0x01020304, ProductName: "CTRL",
	})
	info, err := DeviceInfo(context.Background(), deviceInfoConfig(srv.Addr()))
	if err != nil {
		t.Fatalf("DeviceInfo: %v", err)
	}
	if info.VendorID != 1 || info.ProductType != 12 || info.ProductName != "CTRL" ||
		info.MajorRev != 12 || info.MinorRev != 1 || info.SerialNumber != 0x01020304 {
		t.Fatalf("unexpected identity: %+v", info)
	}
	if d := enip.ShortDescription(info); d == "" {
		t.Fatal("expected non-empty short description")
	}
}

// TestDeviceInfoUnsupported 锁定：设备不支持 Identity（回 0x08）时 DeviceInfo
// 报清晰错误，而 Probe（容忍 0x08）仍判链路通。两者语义不同。
func TestDeviceInfoUnsupported(t *testing.T) {
	srv := newSim(t) // 默认 identity=nil → GetAttrAll 回 0x08
	_, err := DeviceInfo(context.Background(), deviceInfoConfig(srv.Addr()))
	if err == nil {
		t.Fatal("expected DeviceInfo to fail when Identity unsupported")
	}
	// Probe 仍成功。
	c := openSim(t, srv)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("Probe should tolerate unsupported Identity: %v", err)
	}
}

var _ = enipsim.NewServer
