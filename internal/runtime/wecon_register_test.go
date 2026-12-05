package runtime

import (
	"testing"

	"uic/internal/driver"
)

// TestRegisterBuiltinsWeCon 注册后能按 ID 取到 wecon 驱动。
func TestRegisterBuiltinsWeCon(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("wecon")
	if !ok {
		t.Fatal("driver.Get(\"wecon\") 未注册")
	}
	if d.Meta().ID != "wecon" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}
