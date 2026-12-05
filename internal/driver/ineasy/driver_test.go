package ineasy

import (
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// TestMeta 声明汇川 EasyNet 是主站，支持读写/批读，位访问明确不支持（逆向无数值位语义）。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "ineasy" {
		t.Fatalf("Meta.ID = %q, want ineasy", m.ID)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("SDKVersion = %q, want %q", m.SDKVersion, driver.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v, want [master]", m.Roles)
	}
	for _, tr := range m.Transports {
		if tr != "tcp" {
			t.Fatalf("Transports 含非 tcp: %v", m.Transports)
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
	if c.BitAccess != driver.CapUnsupported {
		t.Fatalf("BitAccess = %v, want unsupported（逆向无数值位语义）", c.BitAccess)
	}
}
