package runtime

import (
	"testing"

	"uic/internal/driver"
)

// TestRegisterBuiltinsIneasy 注册后能按 ID 取到 ineasy（汇川 EasyNet，逆向）驱动。
func TestRegisterBuiltinsIneasy(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("ineasy")
	if !ok {
		t.Fatal("driver.Get(\"ineasy\") 未注册")
	}
	if d.Meta().ID != "ineasy" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}

// TestRegisterBuiltinsXinInternalNet 注册后能按 ID 取到 xininternalnet（信捷
// InternalNet，逆向）驱动。
func TestRegisterBuiltinsXinInternalNet(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("xininternalnet")
	if !ok {
		t.Fatal("driver.Get(\"xininternalnet\") 未注册")
	}
	if d.Meta().ID != "xininternalnet" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}

// TestRegisterBuiltinsWeconPrivate 注册后能按 ID 取到 weconprivate（维控私有
// 协议骨架，缺一手来源）驱动。
func TestRegisterBuiltinsWeconPrivate(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("weconprivate")
	if !ok {
		t.Fatal("driver.Get(\"weconprivate\") 未注册")
	}
	if d.Meta().ID != "weconprivate" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}

// TestRegisterBuiltinsFacon 注册后能按 ID 取到 facon（永宏 FBs，厂商手册
// 核实）驱动。
func TestRegisterBuiltinsFacon(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("facon")
	if !ok {
		t.Fatal("driver.Get(\"facon\") 未注册")
	}
	if d.Meta().ID != "facon" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}

// TestRegisterBuiltinsKeyence 注册后能按 ID 取到 keyence（基恩士 KV 上位链路）
// 驱动。
func TestRegisterBuiltinsKeyence(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("keyence")
	if !ok {
		t.Fatal("driver.Get(\"keyence\") 未注册")
	}
	if d.Meta().ID != "keyence" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
	if d.Meta().Capabilities.Read != driver.CapSupported || d.Meta().Capabilities.Write != driver.CapSupported {
		t.Fatalf("capabilities = %+v", d.Meta().Capabilities)
	}
}

// TestRegisterBuiltinsMegmeet 注册后能按 ID 取到 megmeet（麦格米特 Modbus
// 配置式 profile）驱动。
func TestRegisterBuiltinsMegmeet(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("megmeet")
	if !ok {
		t.Fatal("driver.Get(\"megmeet\") 未注册")
	}
	if d.Meta().ID != "megmeet" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
	if d.Meta().Capabilities.Read != driver.CapSupported || d.Meta().Capabilities.Write != driver.CapSupported {
		t.Fatalf("capabilities = %+v", d.Meta().Capabilities)
	}
}

// TestRegisterBuiltinsYaskawa 注册后能按 ID 取到 yaskawa（安川 MEMOBUS 配置式
// profile，⚠️ 非真机验证）驱动。
func TestRegisterBuiltinsYaskawa(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("yaskawa")
	if !ok {
		t.Fatal("driver.Get(\"yaskawa\") 未注册")
	}
	if d.Meta().ID != "yaskawa" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
	if d.Meta().Capabilities.Read != driver.CapSupported || d.Meta().Capabilities.Write != driver.CapSupported {
		t.Fatalf("capabilities = %+v", d.Meta().Capabilities)
	}
}

// TestRegisterBuiltinsKuka 注册后能按 ID 取到 kuka（库卡 KUKA 骨架，缺一手来源）。
func TestRegisterBuiltinsKuka(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("kuka")
	if !ok {
		t.Fatal("driver.Get(\"kuka\") 未注册")
	}
	if d.Meta().ID != "kuka" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}
