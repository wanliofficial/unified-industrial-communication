package driverpkg

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture 是一个已签名驱动包目录 + 密钥对，供各用例复用。
type fixture struct {
	dir  string
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	bin  string
	m    *Manifest
	raw  []byte
	sig  []byte
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	pub, priv := newKey(t)
	bin := filepath.Join(dir, "guest")
	content := []byte("#!/bin/sh\nexit 0\n")
	if err := os.WriteFile(bin, content, 0o755); err != nil {
		t.Fatal(err)
	}
	sha, size, err := Digest(bin)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manifest{
		Schema:          Schema,
		Name:            "vendor guest",
		DriverID:        "focas",
		Version:         "1.2.3",
		ProtocolVersion: "1",
		SDKVersion:      "1.5",
		MinHost:         "1.0.0",
		MaxHost:         "2.0.0",
		OS:              []string{"linux", "windows"},
		Arch:            []string{"amd64", "arm64"},
		Binary:          Artifact{Path: "guest", SHA256: sha, Size: size},
		CreatedAt:       "2026-12-08T00:00:00Z",
	}
	raw, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := Sign(raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName+".sig"), sig, 0o644); err != nil {
		t.Fatal(err)
	}
	return &fixture{dir: dir, priv: priv, pub: pub, bin: bin, m: m, raw: raw, sig: sig}
}

func (f *fixture) load(t *testing.T, mutate func(*VerifyOptions)) (*Package, error) {
	t.Helper()
	opt := VerifyOptions{
		Dir:              f.dir,
		PublicKey:        f.pub,
		ExpectedDriverID: "focas",
		Host:             HostInfo{Version: "1.5.0", OS: "linux", Arch: "amd64", ProtocolVersion: "1"},
	}
	if mutate != nil {
		mutate(&opt)
	}
	return Load(opt)
}

func TestSignVerifyLoadRoundTrip(t *testing.T) {
	f := newFixture(t)
	pkg, err := f.load(t, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if pkg.Manifest.DriverID != "focas" || pkg.Manifest.Version != "1.2.3" {
		t.Fatalf("unexpected manifest: %+v", pkg.Manifest)
	}
	if err := pkg.BindsTo(f.bin, f.dir); err != nil {
		t.Fatalf("binds: %v", err)
	}
}

func TestLoadRejectsTamperedManifest(t *testing.T) {
	f := newFixture(t)
	raw := append([]byte(nil), f.raw...)
	raw = []byte(strings.Replace(string(raw), `"driverId": "focas"`, `"driverId": "evil"`, 1))
	if err := os.WriteFile(filepath.Join(f.dir, ManifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.load(t, nil)
	if err == nil {
		t.Fatal("tampered manifest was accepted")
	}
	if !strings.Contains(err.Error(), "signature") {
		t.Fatalf("want signature failure, got %v", err)
	}
}

func TestLoadRejectsTamperedBinary(t *testing.T) {
	f := newFixture(t)
	// 同长度替换：只靠「大小对」会漏，必须比摘要。
	if err := os.WriteFile(f.bin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := f.load(t, nil)
	if !errors.Is(err, ErrDigest) {
		t.Fatalf("want ErrDigest, got %v", err)
	}
}

func TestLoadRejectsTruncatedBinary(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.bin, []byte("short"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := f.load(t, nil)
	if !errors.Is(err, ErrDigest) {
		t.Fatalf("want ErrDigest, got %v", err)
	}
}

func TestLoadRejectsWrongPublicKey(t *testing.T) {
	f := newFixture(t)
	other, _ := newKey(t)
	_, err := f.load(t, func(o *VerifyOptions) { o.PublicKey = other })
	if err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("want signature failure, got %v", err)
	}
}

func TestLoadUnsignedDefaultReject(t *testing.T) {
	f := newFixture(t)
	_, err := f.load(t, func(o *VerifyOptions) { o.PublicKey = nil })
	if !errors.Is(err, ErrUnsigned) {
		t.Fatalf("want ErrUnsigned, got %v", err)
	}
	if _, err := f.load(t, func(o *VerifyOptions) {
		o.PublicKey = nil
		o.AllowUnsigned = true
	}); err != nil {
		t.Fatalf("allow-unsigned should pass: %v", err)
	}
}

func TestLoadRejectsOtherDriverID(t *testing.T) {
	f := newFixture(t)
	_, err := f.load(t, func(o *VerifyOptions) { o.ExpectedDriverID = "kuka" })
	if !errors.Is(err, ErrBinding) {
		t.Fatalf("want ErrBinding, got %v", err)
	}
}

func TestLoadSkipBinary(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.bin, []byte("changed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(t, func(o *VerifyOptions) { o.SkipBinary = true }); err != nil {
		t.Fatalf("skip binary should pass: %v", err)
	}
}

func TestLoadMissingFiles(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.dir, ManifestName+".sig")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(t, nil); err == nil {
		t.Fatal("missing signature accepted")
	}
	if err := os.Remove(filepath.Join(f.dir, ManifestName)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(t, nil); err == nil {
		t.Fatal("missing manifest accepted")
	}
}

func TestParseRejectsInvalidFields(t *testing.T) {
	base := Manifest{
		Schema:          Schema,
		DriverID:        "focas",
		Version:         "1.0.0",
		ProtocolVersion: "1",
		Binary:          Artifact{Path: "guest", SHA256: strings.Repeat("ab", 32), Size: 1},
	}
	cases := []struct {
		name string
		edit func(*Manifest)
		want error
	}{
		{"schema", func(m *Manifest) { m.Schema = "uic-driverpkg/v2" }, ErrSchema},
		{"driver id", func(m *Manifest) { m.DriverID = "" }, ErrManifest},
		{"version", func(m *Manifest) { m.Version = "1.0" }, ErrManifest},
		{"protocol version", func(m *Manifest) { m.ProtocolVersion = "" }, ErrManifest},
		{"min host", func(m *Manifest) { m.MinHost = "x" }, ErrManifest},
		{"range inverted", func(m *Manifest) { m.MinHost, m.MaxHost = "2.0.0", "1.0.0" }, ErrManifest},
		{"binary path dir", func(m *Manifest) { m.Binary.Path = "bin/guest" }, ErrManifest},
		{"binary path traversal", func(m *Manifest) { m.Binary.Path = "../guest" }, ErrManifest},
		{"binary sha", func(m *Manifest) { m.Binary.SHA256 = "zz" }, ErrManifest},
		{"binary size", func(m *Manifest) { m.Binary.Size = 0 }, ErrManifest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := base
			c.edit(&m)
			raw, err := m.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Parse(raw); !errors.Is(err, c.want) {
				t.Fatalf("want %v, got %v", c.want, err)
			}
		})
	}
}

func TestParseRejectsUnknownFieldAndTrailingData(t *testing.T) {
	f := newFixture(t)
	withUnknown := []byte(strings.Replace(string(f.raw), `"driverId"`, `"unexpected": 1,
  "driverId"`, 1))
	if _, err := Parse(withUnknown); !errors.Is(err, ErrManifest) {
		t.Fatalf("unknown field: want ErrManifest, got %v", err)
	}
	trailing := append(append([]byte(nil), f.raw...), []byte(`{"schema":"x"}`)...)
	if _, err := Parse(trailing); !errors.Is(err, ErrManifest) {
		t.Fatalf("trailing data: want ErrManifest, got %v", err)
	}
}

func TestCheckCompat(t *testing.T) {
	f := newFixture(t)
	ok := HostInfo{Version: "1.0.0", OS: "linux", Arch: "amd64", ProtocolVersion: "1"}
	if err := f.m.CheckCompat(ok); err != nil {
		t.Fatalf("boundary minHost inclusive: %v", err)
	}
	if err := f.m.CheckCompat(HostInfo{Version: "2.0.0", OS: "windows", Arch: "arm64", ProtocolVersion: "1"}); err != nil {
		t.Fatalf("boundary maxHost inclusive: %v", err)
	}
	cases := []struct {
		name string
		h    HostInfo
	}{
		{"protocol", HostInfo{ProtocolVersion: "2"}},
		{"too old", HostInfo{Version: "0.9.9"}},
		{"too new", HostInfo{Version: "2.0.1"}},
		{"os", HostInfo{Version: "1.5.0", OS: "darwin"}},
		{"arch", HostInfo{Version: "1.5.0", Arch: "386"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := f.m.CheckCompat(c.h); !errors.Is(err, ErrCompat) {
				t.Fatalf("want ErrCompat, got %v", err)
			}
		})
	}
	// 未知主机版本/平台不阻断（dev 构建）；协议版本为空表示不检查。
	if err := f.m.CheckCompat(HostInfo{Version: "dev"}); err != nil {
		t.Fatalf("unknown host version: %v", err)
	}
}

func TestBindsToRejectsLookalikeFile(t *testing.T) {
	f := newFixture(t)
	// 内容完全相同的副本：摘要能过，但 inode 不同，必须被 BindsTo 拦下。
	copyPath := filepath.Join(f.dir, "guest-copy")
	b, err := os.ReadFile(f.bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, b, 0o755); err != nil {
		t.Fatal(err)
	}
	pkg, err := f.load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pkg.BindsTo(copyPath, f.dir); !errors.Is(err, ErrBinding) {
		t.Fatalf("want ErrBinding, got %v", err)
	}
	// 符号链接指向同一文件应通过（同一 inode）。
	link := filepath.Join(f.dir, "guest-link")
	if err := os.Symlink(f.bin, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := pkg.BindsTo(link, f.dir); err != nil {
		t.Fatalf("symlink to same file should pass: %v", err)
	}
}

func TestBindsToErrorPaths(t *testing.T) {
	f := newFixture(t)
	pkg, err := f.load(t, nil)
	if err != nil {
		t.Fatal(err)
	}

	// dir 传空：回退到 pkg.Dir（校验时解析出的包目录绝对路径），应绑定成功。
	t.Run("empty dir defaults to package dir", func(t *testing.T) {
		if err := pkg.BindsTo(f.bin, ""); err != nil {
			t.Fatalf("empty dir should default to pkg.Dir and bind: %v", err)
		}
	})

	// dir 传相对名：应被解析为绝对路径再拼出声明文件。指向一个不含 guest 的
	// 相对目录，stat 声明文件必然失败——覆盖「相对 dir → filepath.Abs」与
	// 「stat declared 失败」两条分支。
	t.Run("relative dir resolves then stat declared fails", func(t *testing.T) {
		rel := "some-relative-dir"
		err := pkg.BindsTo(f.bin, rel)
		if err == nil {
			t.Fatal("relative dir without declared binary should fail to bind")
		}
		if !strings.Contains(err.Error(), "stat declared binary") {
			t.Fatalf("want stat declared failure, got %v", err)
		}
	})

	// exec 路径指向不存在文件：stat exec 失败，应被拒（不是静默通过）。
	t.Run("missing exec binary", func(t *testing.T) {
		missing := filepath.Join(f.dir, "does-not-exist")
		err := pkg.BindsTo(missing, f.dir)
		if err == nil {
			t.Fatal("missing exec binary should fail to bind")
		}
		if !strings.Contains(err.Error(), "stat exec binary") {
			t.Fatalf("want stat exec failure, got %v", err)
		}
	})

	// 声明文件缺失（清单声明的 binary.path 在包目录里不存在）：stat declared
	// 失败。把 declared 指向一个空目录触发。
	t.Run("missing declared binary", func(t *testing.T) {
		empty := t.TempDir()
		err := pkg.BindsTo(filepath.Join(empty, "guest"), empty)
		if err == nil {
			t.Fatal("missing declared binary should fail to bind")
		}
		if !strings.Contains(err.Error(), "stat declared binary") {
			t.Fatalf("want stat declared failure, got %v", err)
		}
	})
}

func TestParseVersion(t *testing.T) {
	good := map[string]Version{
		"1.2.3":       {1, 2, 3},
		"v1.2.3":      {1, 2, 3},
		"1.2.3-rc1":   {1, 2, 3},
		"1.2.3+build": {1, 2, 3},
		" 1.2.3 ":     {1, 2, 3},
	}
	for s, want := range good {
		got, err := ParseVersion(s)
		if err != nil || got != want {
			t.Fatalf("%q: got %v, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "1", "1.2", "1.2.3.4", "a.b.c", "1.2.-3", "dev"} {
		if _, err := ParseVersion(s); err == nil {
			t.Fatalf("%q: expected error", s)
		}
	}
}

func TestSignRejectsBadKey(t *testing.T) {
	_, err := Sign([]byte("x"), ed25519.PrivateKey(make([]byte, 3)))
	if err == nil {
		t.Fatal("short private key accepted")
	}
	if err := VerifySignature([]byte("x"), nil, make(ed25519.PublicKey, 3)); err == nil {
		t.Fatal("short public key accepted")
	}
}

func TestDigestRejectsDirectory(t *testing.T) {
	if _, _, err := Digest(t.TempDir()); err == nil {
		t.Fatal("directory accepted as driver binary")
	}
	sum, size, err := Digest(fixtureBinary(t))
	if err != nil || len(sum) != 64 || size == 0 {
		t.Fatalf("digest: %q %d %v", sum, size, err)
	}
}

func TestDigestRejectsMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-binary")
	if _, _, err := Digest(missing); err == nil {
		t.Fatal("missing file accepted as driver binary")
	}
}

func TestVerifyFileErrorPaths(t *testing.T) {
	f := newFixture(t)
	// 指向不存在的文件：stat 失败。
	if err := f.m.VerifyFile(filepath.Join(f.dir, "no-such-binary")); err == nil {
		t.Fatal("missing file passed VerifyFile")
	}
	// 指向目录（非 regular 文件）：stat 成功但 IsRegular 为假，应被拒。断言
	// 错误确实来自「非 regular 文件」检查，而非恰好在大小检查上跌倒——这样
	// 将来有人删掉 IsRegular 判定，目录会改走大小分支报 ErrDigest，本用例即变红。
	if err := f.m.VerifyFile(f.dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("directory should be rejected as not a regular file, got %v", err)
	}
	// 大小不符：stat 成功、regular、但 size 与声明不一致，应报 ErrDigest。
	wrongSize := filepath.Join(f.dir, "wrong-size")
	if err := os.WriteFile(wrongSize, []byte("too short"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.m.VerifyFile(wrongSize); !errors.Is(err, ErrDigest) {
		t.Fatalf("size mismatch: want ErrDigest, got %v", err)
	}
}

func fixtureBinary(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(p, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestManifestDigestHexRoundTrip(t *testing.T) {
	f := newFixture(t)
	sum, _ := hex.DecodeString(f.m.Binary.SHA256)
	if len(sum) != 32 {
		t.Fatalf("digest length %d", len(sum))
	}
}

func TestDecodePublicKeyHex(t *testing.T) {
	pub, _ := newKey(t)
	valid := hex.EncodeToString(pub)

	got, err := DecodePublicKeyHex(valid)
	if err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	if len(got) != ed25519.PublicKeySize || string(got) != string(pub) {
		t.Fatalf("decoded key mismatch: got %d bytes", len(got))
	}
	// 首尾空白应被修剪（配置里手工粘贴常见）。
	if _, err := DecodePublicKeyHex("  " + valid + "  "); err != nil {
		t.Fatalf("surrounding whitespace should be trimmed: %v", err)
	}

	if _, err := DecodePublicKeyHex("zz"); err == nil {
		t.Fatal("non-hex key accepted")
	}
	if _, err := DecodePublicKeyHex("abcd"); err == nil {
		t.Fatal("wrong-length key accepted")
	}
}
