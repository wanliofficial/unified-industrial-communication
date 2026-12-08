package driverproc

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"uic/internal/driverpkg"
)

// manifestFixture 造一个「清单 + 签名 + 二进制」的完整包目录。
func manifestFixture(t *testing.T, driverID string) (dir string, pub ed25519.PublicKey, priv ed25519.PrivateKey, opt Options) {
	t.Helper()
	dir = t.TempDir()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "guest")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sha, size, err := driverpkg.Digest(bin)
	if err != nil {
		t.Fatal(err)
	}
	m := &driverpkg.Manifest{
		Schema:          driverpkg.Schema,
		DriverID:        driverID,
		Version:         "1.0.0",
		ProtocolVersion: ProtocolVersion,
		Binary:          driverpkg.Artifact{Path: "guest", SHA256: sha, Size: size},
	}
	raw, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := driverpkg.Sign(raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, driverpkg.ManifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, driverpkg.ManifestName+".sig"), sig, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, pub, priv, Options{
		Command:     []string{bin},
		Dir:         dir,
		ProtocolID:  driverID,
		PubKey:      hexKey(pub),
		Manifest:    driverpkg.ManifestName,
		HostVersion: "1.5.0",
	}
}

func hexKey(pub ed25519.PublicKey) string {
	const hexdigits = "0123456789abcdef"
	var b strings.Builder
	for _, c := range pub {
		b.WriteByte(hexdigits[c>>4])
		b.WriteByte(hexdigits[c&0xf])
	}
	return b.String()
}

func TestVerifyManifestAcceptsWellFormedPackage(t *testing.T) {
	_, _, _, opt := manifestFixture(t, "focas")
	if err := verifyBinary(opt.Command[0], opt); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyManifestRejectsWrongDriverBinding(t *testing.T) {
	_, _, _, opt := manifestFixture(t, "focas")
	opt.ProtocolID = "kuka" // 通道/握手声明的协议与清单不符
	err := verifyBinary(opt.Command[0], opt)
	if !errors.Is(err, driverpkg.ErrBinding) {
		t.Fatalf("want ErrBinding, got %v", err)
	}
}

func TestVerifyManifestRejectsTamperedBinary(t *testing.T) {
	_, _, _, opt := manifestFixture(t, "focas")
	if err := os.WriteFile(opt.Command[0], []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := verifyBinary(opt.Command[0], opt)
	if !errors.Is(err, driverpkg.ErrDigest) {
		t.Fatalf("want ErrDigest, got %v", err)
	}
}

func TestVerifyManifestRejectsIncompatibleProtocolVersion(t *testing.T) {
	dir, _, priv, opt := manifestFixture(t, "focas")
	// 重新签一份「协议版本 = 2」的合法清单：签名有效，但主机只讲 "1"。
	raw, err := os.ReadFile(filepath.Join(dir, driverpkg.ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	m, err := driverpkg.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	m.ProtocolVersion = "2"
	raw, err = m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := driverpkg.Sign(raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, driverpkg.ManifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, driverpkg.ManifestName+".sig"), sig, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyBinary(opt.Command[0], opt); !errors.Is(err, driverpkg.ErrCompat) {
		t.Fatalf("want ErrCompat, got %v", err)
	}
}

func TestVerifyManifestRequiresTrustAnchor(t *testing.T) {
	_, _, _, opt := manifestFixture(t, "focas")
	opt.PubKey = ""
	if err := verifyBinary(opt.Command[0], opt); err == nil {
		t.Fatal("manifest without pubkey accepted")
	}
}

func TestVerifyManifestRejectsLookalikeExecutable(t *testing.T) {
	_, _, _, opt := manifestFixture(t, "focas")
	// 内容相同、inode 不同的副本：摘要一致，但不是清单声明的那个文件。
	copyPath := filepath.Join(opt.Dir, "guest-copy")
	b, err := os.ReadFile(opt.Command[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := verifyBinary(copyPath, opt); !errors.Is(err, driverpkg.ErrBinding) {
		t.Fatalf("want ErrBinding, got %v", err)
	}
}

func TestVerifyManifestAbsolutePathWithoutDir(t *testing.T) {
	dir, _, _, opt := manifestFixture(t, "focas")
	// ext.dir 未配置时，绝对清单路径应隐含包目录（清单与二进制同目录）。
	opt.Dir = ""
	opt.Manifest = filepath.Join(dir, driverpkg.ManifestName)
	if err := verifyBinary(opt.Command[0], opt); err != nil {
		t.Fatalf("absolute manifest without dir should pass: %v", err)
	}
}

func TestVerifyManifestRejectsRelativeExecOutsidePackage(t *testing.T) {
	_, _, _, opt := manifestFixture(t, "focas")
	// command 用相对路径 "guest"（相对 Dir 解析）应能绑定。
	opt.Command = []string{"guest"}
	if err := verifyBinary("guest", opt); err != nil {
		t.Fatalf("relative exec inside package should pass: %v", err)
	}
	// 相对路径指到包外（../guest）不可能是清单声明的 base name，必须拒绝。
	if err := verifyBinary("../guest", opt); err == nil {
		t.Fatal("relative exec outside package accepted")
	}
}
