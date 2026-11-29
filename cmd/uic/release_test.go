package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeDist 造一个发布目录：两个假二进制 + 一个假 SBOM。
func makeDist(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range []string{"uic-linux-amd64", "uic-linux-arm64", "sbom.cdx.json"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("artifact-"+n), 0o755); err != nil {
			t.Fatalf("WriteFile %s: %v", n, err)
		}
	}
	return dir
}

// TestReleaseSignVerifyEndToEnd 走真实二进制：sign → verify 必须退出 0，
// 且 sign 打印的公钥就是 verify 用的那把。
func TestReleaseSignVerifyEndToEnd(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDist(t)

	code, out := run(t, "release", "sign", "-dir", dir, "-version", "1.5.0", "-commit", "abc123", "-privkey", keys.priv)
	if code != 0 {
		t.Fatalf("sign 退出码 = %d, 期望 0\n%s", code, out)
	}
	if !strings.Contains(out, "产物 3 个") {
		t.Fatalf("sign 输出未列出 3 个产物:\n%s", out)
	}
	if !strings.Contains(out, keys.pub) {
		t.Fatalf("sign 输出应打印派生出的公钥:\n%s", out)
	}
	for _, f := range []string{"release-manifest.json", "release-manifest.sig"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("缺少 %s: %v", f, err)
		}
	}

	code, out = run(t, "release", "verify", "-dir", dir, "-pubkey", keys.pub)
	if code != 0 {
		t.Fatalf("verify 退出码 = %d, 期望 0\n%s", code, out)
	}
	if !strings.Contains(out, "签名：通过") || !strings.Contains(out, "完整性通过") {
		t.Fatalf("verify 输出不符合预期:\n%s", out)
	}
}

// TestReleaseWrongKeyRejected 错误公钥：校验失败退出码 2（不是 1）。
func TestReleaseWrongKeyRejected(t *testing.T) {
	keys := genUpgradeKeys(t)
	other := genUpgradeKeys(t)
	dir := makeDist(t)
	if code, out := run(t, "release", "sign", "-dir", dir, "-version", "1.5.0", "-privkey", keys.priv); code != 0 {
		t.Fatalf("sign 失败: %d\n%s", code, out)
	}
	code, out := run(t, "release", "verify", "-dir", dir, "-pubkey", other.pub)
	if code != 2 {
		t.Fatalf("错误公钥应退出码 2，got %d\n%s", code, out)
	}
	if !strings.Contains(out, "签名验证失败") {
		t.Fatalf("输出应指出签名验证失败:\n%s", out)
	}
}

// TestReleaseTamperedArtifactRejected 篡改产物内容：退出码 2。
func TestReleaseTamperedArtifactRejected(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDist(t)
	if code, out := run(t, "release", "sign", "-dir", dir, "-version", "1.5.0", "-privkey", keys.priv); code != 0 {
		t.Fatalf("sign 失败: %d\n%s", code, out)
	}
	// 等长篡改一个字节，确保失败原因只能是 sha256 而不是大小。
	p := filepath.Join(dir, "uic-linux-arm64")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0xFF
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out := run(t, "release", "verify", "-dir", dir, "-pubkey", keys.pub)
	if code != 2 {
		t.Fatalf("篡改产物应退出码 2，got %d\n%s", code, out)
	}
	if !strings.Contains(out, "完整性校验失败") {
		t.Fatalf("输出应指出完整性失败:\n%s", out)
	}
}

// TestReleaseUnsignedRejectedByDefault 删掉签名后默认拒绝，且退出码 2。
func TestReleaseUnsignedRejectedByDefault(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDist(t)
	if code, out := run(t, "release", "sign", "-dir", dir, "-version", "1.5.0", "-privkey", keys.priv); code != 0 {
		t.Fatalf("sign 失败: %d\n%s", code, out)
	}
	if err := os.Remove(filepath.Join(dir, "release-manifest.sig")); err != nil {
		t.Fatal(err)
	}
	code, out := run(t, "release", "verify", "-dir", dir)
	if code != 2 {
		t.Fatalf("未签名默认应退出码 2，got %d\n%s", code, out)
	}
	if !strings.Contains(out, "清单未签名") {
		t.Fatalf("输出应说明未签名:\n%s", out)
	}
}

// TestReleaseAllowUnsigned 显式放行未签名清单：退出 0 且打印警告。
func TestReleaseAllowUnsigned(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDist(t)
	if code, out := run(t, "release", "sign", "-dir", dir, "-version", "1.5.0", "-privkey", keys.priv); code != 0 {
		t.Fatalf("sign 失败: %d\n%s", code, out)
	}
	if err := os.Remove(filepath.Join(dir, "release-manifest.sig")); err != nil {
		t.Fatal(err)
	}
	code, out := run(t, "release", "verify", "-dir", dir, "-allow-unsigned")
	if code != 0 {
		t.Fatalf("allow-unsigned 应退出 0，got %d\n%s", code, out)
	}
	if !strings.Contains(out, "警告") {
		t.Fatalf("allow-unsigned 必须打印警告:\n%s", out)
	}
}

// TestReleaseSignRequiresKey 没有私钥时 sign 必须拒绝（不能悄悄产出未签名清单）。
func TestReleaseSignRequiresKey(t *testing.T) {
	dir := makeDist(t)
	code, out := run(t, "release", "sign", "-dir", dir, "-version", "1.5.0")
	if code != 1 {
		t.Fatalf("缺私钥应退出码 1，got %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "release-manifest.json")); !os.IsNotExist(err) {
		t.Fatalf("缺私钥时不应写出清单")
	}
}

// TestReleaseVerifyMissingManifest 目录里没有清单：运行时错误退出码 1。
func TestReleaseVerifyMissingManifest(t *testing.T) {
	dir := t.TempDir()
	if code, _ := run(t, "release", "verify", "-dir", dir); code != 1 {
		t.Fatalf("缺清单应退出码 1，got %d", code)
	}
}

// TestReleaseVerifyStrictExtra 目录里多出未声明文件：-strict 下退出码 2。
func TestReleaseVerifyStrictExtra(t *testing.T) {
	keys := genUpgradeKeys(t)
	dir := makeDist(t)
	if code, out := run(t, "release", "sign", "-dir", dir, "-version", "1.5.0", "-privkey", keys.priv); code != 0 {
		t.Fatalf("sign 失败: %d\n%s", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "leftover.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 默认仅警告、退出 0。
	if code, out := run(t, "release", "verify", "-dir", dir, "-pubkey", keys.pub); code != 0 {
		t.Fatalf("默认应退出 0，got %d\n%s", code, out)
	}
	if code, out := run(t, "release", "verify", "-dir", dir, "-pubkey", keys.pub, "-strict"); code != 2 {
		t.Fatalf("-strict 应退出 2，got %d\n%s", code, out)
	}
}
