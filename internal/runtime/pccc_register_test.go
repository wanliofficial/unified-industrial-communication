package runtime

import (
	"testing"

	"uic/internal/driver"
)

// TestRegisterBuiltinsPCCC 注册后能按 ID 取到 pccc-serial / pccc-tcp 驱动。
func TestRegisterBuiltinsPCCC(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	for _, id := range []string{"pccc-serial", "pccc-tcp"} {
		d, ok := driver.Get(id)
		if !ok {
			t.Fatalf("driver.Get(%q) 未注册", id)
		}
		if d.Meta().ID != id {
			t.Fatalf("driver.Get(%q).Meta().ID = %q", id, d.Meta().ID)
		}
	}
}
