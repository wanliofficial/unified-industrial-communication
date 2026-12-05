package runtime

import (
	"testing"

	"uic/internal/driver"
)

// TestRegisterBuiltinsInovancelink 注册后能按 ID 取到 inovancelink 驱动。
func TestRegisterBuiltinsInovancelink(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("inovancelink")
	if !ok {
		t.Fatal("driver.Get(\"inovancelink\") 未注册")
	}
	if d.Meta().ID != "inovancelink" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}

// TestRegisterBuiltinsVigor 注册后能按 ID 取到 vigor 驱动。
func TestRegisterBuiltinsVigor(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("vigor")
	if !ok {
		t.Fatal("driver.Get(\"vigor\") 未注册")
	}
	if d.Meta().ID != "vigor" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}
