package inovancelink

import (
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// TestMeta 声明汇川 Computer Link 是主站，支持读写/批读/位访问，支持 serial+tcp。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "inovancelink" {
		t.Fatalf("Meta.ID = %q, want inovancelink", m.ID)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("SDKVersion = %q, want %q", m.SDKVersion, driver.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v, want [master]", m.Roles)
	}
	wantTr := map[string]bool{"serial": false, "tcp": false}
	for _, tr := range m.Transports {
		if _, ok := wantTr[tr]; ok {
			wantTr[tr] = true
		}
	}
	for tr, seen := range wantTr {
		if !seen {
			t.Fatalf("Transports 缺 %q: %v", tr, m.Transports)
		}
	}
	if !m.Accepts(model.AddressRegister) {
		t.Fatal("AddressKinds 必须含 register")
	}
	c := m.Capabilities
	if c.Read != driver.CapSupported || c.Write != driver.CapSupported ||
		c.MultiRead != driver.CapSupported {
		t.Fatalf("Capabilities = %+v, want Read/Write/MultiRead supported", c)
	}
}

// TestStationOf 站号缺省 0，越界拒绝。
func TestStationOf(t *testing.T) {
	if st, err := stationOf(model.Device{ID: "d"}); err != nil || st != 0 {
		t.Fatalf("stationOf(default) = (%d,%v), want (0,nil)", st, err)
	}
	if _, err := stationOf(model.Device{ID: "d", UnitID: 16}); err == nil {
		t.Fatal("station 16 accepted, want error")
	}
}
