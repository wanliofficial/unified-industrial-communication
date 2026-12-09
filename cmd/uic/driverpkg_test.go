package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// makeDriverPkgDir 造一个驱动包目录：一个假 guest 可执行文件。
func makeDriverPkgDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "guest"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func signDriverPkg(t *testing.T, dir, priv string, extra ...string) (int, string) {
	t.Helper()
	args := []string{"driverpkg", "sign", "-dir", dir, "-binary", "guest",
		"-driver", "focas", "-version", "1.2.3", "-privkey", priv}
	return run(t, append(args, extra...)...)
}

// 平台白名单必须包含「本机」：verify 用 runtime.GOOS 表示主机平台，若只列
// linux,windows，这条用例一旦在 macOS（或任何未列平台）上跑就会被 CheckCompat
// 正确拒绝——是测试不可移植，不是产品缺陷。这里显式用当前平台，仍保留「清单
// 声明了 OS 白名单」这条正向路径。
func TestDriverPkgSignVerifyEndToEnd(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDriverPkgDir(t)

	osList := runtime.GOOS

	code, out := signDriverPkg(t, dir, keys.priv, "-min-host", "1.0.0", "-os", osList)
	if code != 0 {
		t.Fatalf("sign 退出码 = %d, 期望 0\n%s", code, out)
	}
	if !strings.Contains(out, keys.pub) {
		t.Fatalf("sign 应打印派生公钥:\n%s", out)
	}
	for _, f := range []string{"driver-package.json", "driver-package.json.sig"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("缺少 %s: %v", f, err)
		}
	}

	code, out = run(t, "driverpkg", "verify", "-dir", dir, "-pubkey", keys.pub,
		"-driver", "focas", "-host-version", "1.5.0")
	if code != 0 {
		t.Fatalf("verify 退出码 = %d, 期望 0\n%s", code, out)
	}
	if !strings.Contains(out, "签名：通过") || !strings.Contains(out, "摘要与大小通过") {
		t.Fatalf("verify 输出不符合预期:\n%s", out)
	}
}

func TestDriverPkgVerifyRejects(t *testing.T) {
	keys := genUpgradeKeys(t)
	other := genUpgradeKeys(t)

	t.Run("wrong key", func(t *testing.T) {
		dir := makeDriverPkgDir(t)
		if code, out := signDriverPkg(t, dir, keys.priv); code != 0 {
			t.Fatalf("sign: %d\n%s", code, out)
		}
		if code, out := run(t, "driverpkg", "verify", "-dir", dir, "-pubkey", other.pub); code != 2 {
			t.Fatalf("错误公钥应退出码 2，got %d\n%s", code, out)
		}
	})
	t.Run("driver mismatch", func(t *testing.T) {
		dir := makeDriverPkgDir(t)
		if code, out := signDriverPkg(t, dir, keys.priv); code != 0 {
			t.Fatalf("sign: %d\n%s", code, out)
		}
		if code, out := run(t, "driverpkg", "verify", "-dir", dir, "-pubkey", keys.pub, "-driver", "kuka"); code != 2 {
			t.Fatalf("驱动 ID 不符应退出码 2，got %d\n%s", code, out)
		}
	})
	t.Run("host too old", func(t *testing.T) {
		dir := makeDriverPkgDir(t)
		if code, out := signDriverPkg(t, dir, keys.priv, "-min-host", "2.0.0"); code != 0 {
			t.Fatalf("sign: %d\n%s", code, out)
		}
		if code, out := run(t, "driverpkg", "verify", "-dir", dir, "-pubkey", keys.pub,
			"-host-version", "1.0.0"); code != 2 {
			t.Fatalf("主机版本过低应退出码 2，got %d\n%s", code, out)
		}
	})
	t.Run("tampered binary", func(t *testing.T) {
		dir := makeDriverPkgDir(t)
		if code, out := signDriverPkg(t, dir, keys.priv); code != 0 {
			t.Fatalf("sign: %d\n%s", code, out)
		}
		if err := os.WriteFile(filepath.Join(dir, "guest"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		code, out := run(t, "driverpkg", "verify", "-dir", dir, "-pubkey", keys.pub)
		if code != 2 || !strings.Contains(out, "sha256") {
			t.Fatalf("篡改二进制应因摘要失败退出 2，got %d\n%s", code, out)
		}
	})
}

func TestDriverPkgUnsignedPolicy(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDriverPkgDir(t)
	if code, out := signDriverPkg(t, dir, keys.priv); code != 0 {
		t.Fatalf("sign: %d\n%s", code, out)
	}
	// 不给公钥又不显式允许未签名：这是参数错误，退出码 1。
	if code, out := run(t, "driverpkg", "verify", "-dir", dir); code != 1 {
		t.Fatalf("缺公钥应退出码 1，got %d\n%s", code, out)
	}
	// 删除签名后，-allow-unsigned 才放行。
	if err := os.Remove(filepath.Join(dir, "driver-package.json.sig")); err != nil {
		t.Fatal(err)
	}
	if code, out := run(t, "driverpkg", "verify", "-dir", dir, "-allow-unsigned"); code != 0 {
		t.Fatalf("allow-unsigned 应放行，got %d\n%s", code, out)
	} else if !strings.Contains(out, "未签名") {
		t.Fatalf("应显式提示未签名:\n%s", out)
	}
}

func TestDriverPkgSignRejectsBinaryOutsideDir(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDriverPkgDir(t)
	outside := filepath.Join(t.TempDir(), "guest")
	if err := os.WriteFile(outside, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out := run(t, "driverpkg", "sign", "-dir", dir, "-binary", outside,
		"-driver", "focas", "-version", "1.0.0", "-privkey", keys.priv)
	if code != 1 || !strings.Contains(out, "不在包目录") {
		t.Fatalf("包外二进制应被拒，got %d\n%s", code, out)
	}
}

func TestDriverPkgSignRejectsBadVersion(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDriverPkgDir(t)
	code, out := run(t, "driverpkg", "sign", "-dir", dir, "-binary", "guest",
		"-driver", "focas", "-version", "1.0", "-privkey", keys.priv)
	if code != 1 || !strings.Contains(out, "清单字段不合法") {
		t.Fatalf("非法版本应被拒，got %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "driver-package.json")); err == nil {
		t.Fatal("校验失败不应写出清单文件")
	}
}
