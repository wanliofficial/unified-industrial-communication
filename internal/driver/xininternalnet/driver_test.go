package xininternalnet

import (
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// TestMeta 声明信捷 InternalNet 是主站，支持字/位读写与批读。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "xininternalnet" {
		t.Fatalf("Meta.ID = %q, want xininternalnet", m.ID)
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
	if c.BitAccess != driver.CapSupported {
		t.Fatalf("BitAccess = %v, want supported（FC 0x1E/0x1F）", c.BitAccess)
	}
}

// TestParseDataCodes 校验 labels.dataCodes 解析与错误输入。
func TestParseDataCodes(t *testing.T) {
	m, err := parseDataCodes("d=0x00, m=1 , x=020")
	if err != nil {
		t.Fatalf("parseDataCodes: %v", err)
	}
	if m["d"] != 0x00 || m["m"] != 1 || m["x"] != 020 {
		t.Fatalf("map = %v", m)
	}
	if _, err := parseDataCodes("d"); err == nil {
		t.Fatal("缺 = 被接受")
	}
	if _, err := parseDataCodes("d=0x1FF"); err == nil {
		t.Fatal("超范围字节被接受")
	}
}

// TestCodeFor 区名解析：映射优先、数字直读、未知拒绝。
func TestCodeFor(t *testing.T) {
	c := &conn{codes: map[string]byte{"d": 0x0A}}
	if v, err := c.codeFor("D"); err != nil || v != 0x0A {
		t.Fatalf("codeFor(D) = %#x, %v; want 0x0A", v, err)
	}
	if v, err := c.codeFor("0x0C"); err != nil || v != 0x0C {
		t.Fatalf("codeFor(0x0C) = %#x, %v; want 0x0C", v, err)
	}
	if v, err := c.codeFor("12"); err != nil || v != 12 {
		t.Fatalf("codeFor(12) = %#x, %v; want 12", v, err)
	}
	if _, err := c.codeFor("zzz"); err == nil {
		t.Fatal("未知区被接受")
	}
}
