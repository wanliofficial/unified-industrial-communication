package runtime

import (
	"testing"

	"uic/internal/driver"
)

// TestRegisterBuiltinsDelta 注册后能按 ID 取到 delta 驱动。
func TestRegisterBuiltinsDelta(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("delta")
	if !ok {
		t.Fatal("driver.Get(\"delta\") 未注册")
	}
	if d.Meta().ID != "delta" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}
