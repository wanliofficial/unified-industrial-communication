package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- 测试夹具 ---

type testKeys struct{ priv, pub string }

func newTestKeys(t *testing.T) testKeys {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return testKeys{priv: hex.EncodeToString(priv), pub: hex.EncodeToString(pub)}
}

// writeFiles 在 dir 下写若干文件并返回路径列表。
func writeFiles(t *testing.T, dir string, names ...string) []string {
	t.Helper()
	paths := make([]string, 0, len(names))
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("content-of-"+n), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", n, err)
		}
		paths = append(paths, p)
	}
	return paths
}

// buildSigned 构建清单、签名并落盘，返回目录。
func buildSigned(t *testing.T, keys testKeys, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	paths := writeFiles(t, dir, names...)
	_, raw, err := BuildManifest("1.5.0", "abc123", paths, time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("BuildManifest: %v", err)
	}
	sig, err := Sign(raw, keys.priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := Write(dir, raw, sig); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return dir
}

// unsignedBundle 构造一份未签名但内容合法的 Bundle，用于只测完整性分支。
func unsignedBundle(t *testing.T, name string, content []byte, size int64) *Bundle {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	m := Manifest{
		Schema:    Schema,
		Version:   "1.5.0",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Artifacts: []Artifact{{Path: name, SHA256: sha256Hex(content), Size: size}},
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return &Bundle{Manifest: m, Raw: append(raw, '\n'), Dir: dir}
}

// --- 正常路径 ---

func TestRoundTripSignVerify(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64", "uic-linux-arm64", "sbom.cdx.json")

	b, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !b.Signed {
		t.Fatalf("Open: want Signed=true, got false")
	}
	rep, err := Verify(b, VerifyOptions{PublicKeyHex: keys.pub})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !rep.OK {
		t.Fatalf("Verify: want OK=true")
	}
	if rep.Artifacts != 3 {
		t.Fatalf("Artifacts: want 3, got %d", rep.Artifacts)
	}
	if rep.Version != "1.5.0" || rep.Commit != "abc123" {
		t.Fatalf("version/commit: got %q/%q", rep.Version, rep.Commit)
	}
}

func TestManifestJSONIsStableSorted(t *testing.T) {
	dir := t.TempDir()
	// 故意乱序传入。
	paths := writeFiles(t, dir, "zeta", "alpha", "mike")
	_, raw1, err := BuildManifest("1.0", "", paths, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, raw2, err := BuildManifest("1.0", "", []string{paths[2], paths[0], paths[1]}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw1) != string(raw2) {
		t.Fatalf("manifest bytes differ for same set:\n%s\n---\n%s", raw1, raw2)
	}
	var m Manifest
	if err := json.Unmarshal(raw1, &m); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(m.Artifacts); i++ {
		if m.Artifacts[i-1].Path > m.Artifacts[i].Path {
			t.Fatalf("artifacts not sorted: %v", m.Artifacts)
		}
	}
}

func TestDiscoverArtifactsSkipsManifestAndSignature(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64")
	paths, err := DiscoverArtifacts(dir)
	if err != nil {
		t.Fatalf("DiscoverArtifacts: %v", err)
	}
	if len(paths) != 1 || filepath.Base(paths[0]) != "uic-linux-amd64" {
		t.Fatalf("DiscoverArtifacts: want only uic-linux-amd64, got %v", paths)
	}
}

// --- 未签名语义 ---

func TestUnsignedRejectedByDefault(t *testing.T) {
	dir := t.TempDir()
	paths := writeFiles(t, dir, "uic-linux-amd64")
	_, raw, err := BuildManifest("1.0", "", paths, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, raw, nil); err != nil {
		t.Fatal(err)
	}
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.Signed {
		t.Fatalf("want Signed=false")
	}
	_, err = Verify(b, VerifyOptions{})
	if !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unsigned default: want ErrUnsigned, got %v", err)
	}
}

func TestUnsignedAllowedWithOptIn(t *testing.T) {
	dir := t.TempDir()
	paths := writeFiles(t, dir, "uic-linux-amd64")
	_, raw, err := BuildManifest("1.0", "", paths, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, raw, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := Open(dir)
	rep, err := Verify(b, VerifyOptions{AllowUnsigned: true})
	if err != nil {
		t.Fatalf("allow-unsigned: %v", err)
	}
	if !rep.OK || !hasWarning(rep.Warnings, "未签名清单") {
		t.Fatalf("want OK + unsigned warning, got %+v", rep)
	}
}

func TestPubkeyOnUnsignedRejected(t *testing.T) {
	keys := newTestKeys(t)
	dir := t.TempDir()
	paths := writeFiles(t, dir, "uic-linux-amd64")
	_, raw, _ := BuildManifest("1.0", "", paths, time.Now())
	if err := Write(dir, raw, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := Open(dir)
	_, err := Verify(b, VerifyOptions{PublicKeyHex: keys.pub, AllowUnsigned: true})
	if !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("pubkey + unsigned: want ErrKeyMismatch, got %v", err)
	}
}

func TestSignedWithoutPubkeyRejected(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64")
	b, _ := Open(dir)
	_, err := Verify(b, VerifyOptions{})
	if !errors.Is(err, ErrPubkeyRequired) {
		t.Fatalf("signed without pubkey: want ErrPubkeyRequired, got %v", err)
	}
}

// --- 来源校验 ---

func TestTamperedManifestRejected(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64")
	b, _ := Open(dir)
	// 改一个字节（把 Version 里的 5 改成 6）。
	tampered := strings.Replace(string(b.Raw), `"1.5.0"`, `"1.6.0"`, 1)
	if tampered == string(b.Raw) {
		t.Fatalf("tamper setup failed: version not found")
	}
	b.Raw = []byte(tampered)
	_, err := Verify(b, VerifyOptions{PublicKeyHex: keys.pub})
	if err == nil || !strings.Contains(err.Error(), "签名验证失败") {
		t.Fatalf("tampered manifest: want signature failure, got %v", err)
	}
}

func TestWrongPublicKeyRejected(t *testing.T) {
	keys := newTestKeys(t)
	other := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64")
	b, _ := Open(dir)
	_, err := Verify(b, VerifyOptions{PublicKeyHex: other.pub})
	if err == nil || !strings.Contains(err.Error(), "签名验证失败") {
		t.Fatalf("wrong key: want signature failure, got %v", err)
	}
}

func TestSchemaMismatchRejected(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64")
	b, _ := Open(dir)
	b.Manifest.Schema = "uic-release/v2"
	_, err := Verify(b, VerifyOptions{PublicKeyHex: keys.pub})
	if err == nil || !strings.Contains(err.Error(), "schema 不匹配") {
		t.Fatalf("schema mismatch: want schema error, got %v", err)
	}
}

// --- 完整性校验 ---

func TestTamperedArtifactRejected(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64", "uic-linux-arm64")
	// 篡改产物内容（长度不变，只有哈希变——排除大小检查的干扰，专测 sha256）。
	artPath := filepath.Join(dir, "uic-linux-arm64")
	orig, err := os.ReadFile(artPath)
	if err != nil {
		t.Fatal(err)
	}
	orig[len(orig)/2] ^= 0xFF
	if err := os.WriteFile(artPath, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := Open(dir)
	_, err = Verify(b, VerifyOptions{PublicKeyHex: keys.pub})
	if err == nil || !strings.Contains(err.Error(), "完整性校验失败") {
		t.Fatalf("tampered artifact: want integrity failure, got %v", err)
	}
}

func TestMissingArtifactRejected(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64", "sbom.cdx.json")
	if err := os.Remove(filepath.Join(dir, "sbom.cdx.json")); err != nil {
		t.Fatal(err)
	}
	b, _ := Open(dir)
	_, err := Verify(b, VerifyOptions{PublicKeyHex: keys.pub})
	if err == nil || !strings.Contains(err.Error(), "打开产物") {
		t.Fatalf("missing artifact: want open error, got %v", err)
	}
}

func TestSizeMismatchRejected(t *testing.T) {
	// 哈希正确、大小被改大：只比哈希会漏掉，必须靠 Size 拦住。
	content := []byte("exact-content")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "uic-linux-amd64"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	m := Manifest{
		Schema:    Schema,
		Version:   "1.0",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Artifacts: []Artifact{{Path: "uic-linux-amd64", SHA256: sha256Hex(content), Size: int64(len(content)) + 1}},
	}
	raw, _ := json.MarshalIndent(m, "", "  ")
	b := &Bundle{Manifest: m, Raw: append(raw, '\n'), Dir: dir}
	_, err := Verify(b, VerifyOptions{AllowUnsigned: true})
	if err == nil || !strings.Contains(err.Error(), "大小不符") {
		t.Fatalf("size mismatch: want size error, got %v", err)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	// 清单声明 "../evil"：即使内容可读，也必须拒绝（防目录遍历）。
	b := unsignedBundle(t, "uic-linux-amd64", []byte("x"), 1)
	b.Manifest.Artifacts = append(b.Manifest.Artifacts, Artifact{Path: "../evil", SHA256: sha256Hex(nil), Size: 0})
	raw, _ := json.MarshalIndent(b.Manifest, "", "  ")
	b.Raw = append(raw, '\n')
	_, err := Verify(b, VerifyOptions{AllowUnsigned: true})
	if err == nil || !strings.Contains(err.Error(), "目录分隔符") {
		t.Fatalf("path traversal: want separator error, got %v", err)
	}
}

func TestEmptyArtifactsRejected(t *testing.T) {
	b := &Bundle{
		Manifest: Manifest{Schema: Schema, Version: "1.0", CreatedAt: time.Now().UTC().Format(time.RFC3339)},
		Raw:      []byte(`{"schema":"uic-release/v1","version":"1.0"}`),
		Dir:      t.TempDir(),
	}
	_, err := Verify(b, VerifyOptions{AllowUnsigned: true})
	if err == nil || !strings.Contains(err.Error(), "未声明任何产物") {
		t.Fatalf("empty artifacts: want error, got %v", err)
	}
}

// --- 未声明文件 ---

func TestExtraFilesWarnVsStrict(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64")
	if err := os.WriteFile(filepath.Join(dir, "leftover.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := Open(dir)
	rep, err := Verify(b, VerifyOptions{PublicKeyHex: keys.pub})
	if err != nil {
		t.Fatalf("non-strict extra: %v", err)
	}
	if len(rep.Extra) != 1 || rep.Extra[0] != "leftover.tmp" {
		t.Fatalf("Extra: want [leftover.tmp], got %v", rep.Extra)
	}
	if !hasWarning(rep.Warnings, "未声明的文件") {
		t.Fatalf("want undeclared warning, got %v", rep.Warnings)
	}
	_, err = Verify(b, VerifyOptions{PublicKeyHex: keys.pub, Strict: true})
	if err == nil || !strings.Contains(err.Error(), "未声明的文件") {
		t.Fatalf("strict extra: want error, got %v", err)
	}
}

// --- 构建期输入校验 ---

func TestBuildManifestDuplicateBaseName(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	p1 := filepath.Join(d1, "same")
	p2 := filepath.Join(d2, "same")
	os.WriteFile(p1, []byte("a"), 0o644)
	os.WriteFile(p2, []byte("b"), 0o644)
	_, _, err := BuildManifest("1.0", "", []string{p1, p2}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate base name: want error, got %v", err)
	}
}

func TestBuildManifestEmptyInputs(t *testing.T) {
	if _, _, err := BuildManifest("", "", nil, time.Now()); err == nil {
		t.Fatalf("empty version+paths: want error")
	}
	if _, _, err := BuildManifest("1.0", "", nil, time.Now()); err == nil {
		t.Fatalf("empty paths: want error")
	}
}

func TestBuildManifestMissingFile(t *testing.T) {
	_, _, err := BuildManifest("1.0", "", []string{filepath.Join(t.TempDir(), "nope")}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "打开产物") {
		t.Fatalf("missing file: want open error, got %v", err)
	}
}

// --- 密钥长度严格校验 ---

func TestSignRejectsPublicKeyLength(t *testing.T) {
	keys := newTestKeys(t)
	_, err := Sign([]byte("data"), keys.pub) // 32 字节公钥传给 Sign
	if err == nil || !strings.Contains(err.Error(), "私钥长度") {
		t.Fatalf("Sign with public key: want private-length error, got %v", err)
	}
}

func TestVerifySignatureRejectsPrivateKeyLength(t *testing.T) {
	keys := newTestKeys(t)
	err := VerifySignature([]byte("data"), []byte("sig"), keys.priv) // 64 字节私钥传给 Verify
	if err == nil || !strings.Contains(err.Error(), "公钥长度") {
		t.Fatalf("Verify with private key: want public-length error, got %v", err)
	}
}

func TestKeyHexInvalid(t *testing.T) {
	if _, err := Sign([]byte("d"), "zz"); err == nil {
		t.Fatalf("bad hex priv: want error")
	}
	if err := VerifySignature([]byte("d"), []byte("s"), "zz"); err == nil {
		t.Fatalf("bad hex pub: want error")
	}
}

// --- 落盘与读取 ---

func TestOpenMissingManifest(t *testing.T) {
	_, err := Open(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "读取清单") {
		t.Fatalf("missing manifest: want read error, got %v", err)
	}
}

func TestWriteUnsignedRemovesStaleSignature(t *testing.T) {
	keys := newTestKeys(t)
	dir := buildSigned(t, keys, "uic-linux-amd64")
	b, _ := Open(dir)
	if !b.Signed {
		t.Fatalf("setup: want signed")
	}
	// 用同一份清单原文以「未签名」方式重写：旧签名必须被清掉，不能残留。
	if err := Write(dir, b.Raw, nil); err != nil {
		t.Fatalf("Write unsigned: %v", err)
	}
	b2, _ := Open(dir)
	if b2.Signed {
		t.Fatalf("stale signature survived unsigned write")
	}
}

func TestVerifyNilBundle(t *testing.T) {
	if _, err := Verify(nil, VerifyOptions{}); err == nil {
		t.Fatalf("nil bundle: want error")
	}
}

// --- 小工具 ---

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func hasWarning(ws []string, sub string) bool {
	for _, w := range ws {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}
