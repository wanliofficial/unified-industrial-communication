package runtime

import (
	"testing"

	"uic/internal/driver"
)

// TestRegisterBuiltinsXinje 注册后能按 ID 取到 xinje 驱动。
func TestRegisterBuiltinsXinje(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("xinje")
	if !ok {
		t.Fatal("driver.Get(\"xinje\") 未注册")
	}
	if d.Meta().ID != "xinje" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}
