package weconprivate

import (
	"context"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// TestMeta 骨架声明为主站、串口/TCP 双承载、register 寻址；读必须 supported
// 才能通过一致性套件。这是 C 档骨架，不代表已实现编解码。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "weconprivate" {
		t.Fatalf("Meta.ID = %q, want weconprivate", m.ID)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("SDKVersion = %q, want %q", m.SDKVersion, driver.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v, want [master]", m.Roles)
	}
	if !m.Accepts(model.AddressRegister) {
		t.Fatal("AddressKinds 必须含 register")
	}
	if m.Capabilities.Read != driver.CapSupported {
		t.Fatalf("Read = %v, want supported（一致性套件要求）", m.Capabilities.Read)
	}
}

// TestOpenUnimplemented Open 必须明确返回 ErrUnsupported，而不是假装连上。
func TestOpenUnimplemented(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "weconprivate",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:502"}},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true},
	})
	if err == nil {
		t.Fatal("Open 未返回错误（C 档骨架不应假装可用）")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("KindOf = %v, want ErrUnsupported", driver.KindOf(err))
	}
}
