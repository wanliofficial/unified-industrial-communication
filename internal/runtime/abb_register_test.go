package runtime

import (
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// TestRegisterBuiltinsAbbRWS 注册后能按 ID 取到 abb-rws 驱动，且能力位诚实。
func TestRegisterBuiltinsAbbRWS(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("abb-rws")
	if !ok {
		t.Fatal("driver.Get(\"abb-rws\") 未注册")
	}
	m := d.Meta()
	if m.ID != "abb-rws" {
		t.Fatalf("Meta().ID = %q", m.ID)
	}
	if m.Capabilities.Read != driver.CapSupported || m.Capabilities.Write != driver.CapUnsupported {
		t.Fatalf("read/write = %v/%v", m.Capabilities.Read, m.Capabilities.Write)
	}
	if !m.Accepts(model.AddressSymbol) {
		t.Fatalf("abb-rws must accept symbol addressing: %v", m.AddressKinds)
	}
}
