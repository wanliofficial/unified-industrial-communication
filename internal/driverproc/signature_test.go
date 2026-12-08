package driverproc

// signature_test.go 覆盖执行前二进制校验：摘要匹配/不匹配、ed25519 正负验签、
// 以及「PubKey 无 SigFile」等配置期已拦、运行期仍需稳健的边界。

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// writeFile 在 t.TempDir() 下写一个文件，返回其绝对路径。
func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func TestVerifyByDigestOK(t *testing.T) {
	bin := []byte("fake driver binary payload")
	sum := sha256.Sum256(bin)
	path := writeFile(t, "uic", bin)

	opt := Options{SHA256: hex.EncodeToString(sum[:])}
	if err := verifyBinary(path, opt); err != nil {
		t.Fatalf("matching digest should pass, got %v", err)
	}
}

func TestVerifyByDigestMismatch(t *testing.T) {
	path := writeFile(t, "uic", []byte("real binary"))
	// 声明一个绝不匹配的摘要。
	opt := Options{SHA256: hex.EncodeToString(make([]byte, sha256.Size))}
	err := verifyBinary(path, opt)
	if err == nil {
		t.Fatal("mismatched digest must be rejected")
	}
}

func TestVerifyByDigestBadHex(t *testing.T) {
	path := writeFile(t, "uic", []byte("x"))
	if err := verifyBinary(path, Options{SHA256: "not-hex"}); err == nil {
		t.Fatal("invalid hex digest must error")
	}
}

func TestVerifyByDigestWrongLength(t *testing.T) {
	path := writeFile(t, "uic", []byte("x"))
	short := hex.EncodeToString(make([]byte, sha256.Size-1))
	if err := verifyBinary(path, Options{SHA256: short}); err == nil {
		t.Fatal("wrong-length digest must error")
	}
}

func TestVerifyMissingBinary(t *testing.T) {
	opt := Options{SHA256: hex.EncodeToString(make([]byte, sha256.Size))}
	if err := verifyBinary(filepath.Join(t.TempDir(), "nope"), opt); err == nil {
		t.Fatal("missing binary must error")
	}
}

func TestVerifyBySignatureOK(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bin := []byte("signed driver binary")
	sig := ed25519.Sign(priv, bin)

	dir := t.TempDir()
	binPath := filepath.Join(dir, "uic")
	sigPath := filepath.Join(dir, "uic.sig")
	if err := os.WriteFile(binPath, bin, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, sig, 0o600); err != nil {
		t.Fatal(err)
	}

	opt := Options{
		PubKey:  hex.EncodeToString(pub),
		SigFile: "uic.sig",
		Dir:     dir,
	}
	if err := verifyBinary(binPath, opt); err != nil {
		t.Fatalf("valid signature should pass, got %v", err)
	}
}

func TestVerifyBySignatureTamperedBinary(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	bin := []byte("signed driver binary")
	sig := ed25519.Sign(priv, bin)

	dir := t.TempDir()
	binPath := filepath.Join(dir, "uic")
	sigPath := filepath.Join(dir, "uic.sig")
	_ = os.WriteFile(binPath, []byte("signed driver binary TAMPERED"), 0o600)
	_ = os.WriteFile(sigPath, sig, 0o600)

	opt := Options{PubKey: hex.EncodeToString(pub), SigFile: "uic.sig", Dir: dir}
	if err := verifyBinary(binPath, opt); err == nil {
		t.Fatal("tampered binary with stale signature must be rejected")
	}
}

func TestVerifyBySignatureWrongKey(t *testing.T) {
	_, realPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)

	bin := []byte("signed by someone else")
	sig := ed25519.Sign(realPriv, bin)
	dir := t.TempDir()
	binPath := filepath.Join(dir, "uic")
	sigPath := filepath.Join(dir, "uic.sig")
	_ = os.WriteFile(binPath, bin, 0o600)
	_ = os.WriteFile(sigPath, sig, 0o600)

	opt := Options{PubKey: hex.EncodeToString(otherPub), SigFile: "uic.sig", Dir: dir}
	if err := verifyBinary(binPath, opt); err == nil {
		t.Fatal("signature from a different key must be rejected")
	}
}

func TestVerifyBySignatureMissingSigFile(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	dir := t.TempDir()
	binPath := filepath.Join(dir, "uic")
	_ = os.WriteFile(binPath, []byte("x"), 0o600)

	// SigFile 指向不存在的文件。配置期应已拦（pubkey/sigfile 成对且文件应存在），
	// 但运行期也不该 panic，应返回错误。
	opt := Options{PubKey: hex.EncodeToString(pub), SigFile: "absent.sig", Dir: dir}
	if err := verifyBinary(binPath, opt); err == nil {
		t.Fatal("missing signature file must error")
	}
}

func TestVerifyUnconfiguredWarnsAndPasses(t *testing.T) {
	path := writeFile(t, "uic", []byte("anything"))
	// 既不配 SHA256 也不配 PubKey：不校验，应放行（仅告警）。
	if err := verifyBinary(path, Options{}); err != nil {
		t.Fatalf("unconfigured binary should pass through, got %v", err)
	}
}

func TestManagerKeyDistinguishesChecksums(t *testing.T) {
	// 同一协议+命令，仅校验材料不同 → 必须是不同的键（否则热更新改了摘要却复用旧子进程）。
	base := Options{Command: []string{"uic", "-driverproc"}, ProtocolID: "ext:x"}
	a := base
	a.SHA256 = "aa"
	b := base
	b.SHA256 = "bb"
	c := base
	c.PubKey = "cc"
	if managerKey("ext:x", a) == managerKey("ext:x", b) {
		t.Error("different SHA256 must yield different key")
	}
	if managerKey("ext:x", a) == managerKey("ext:x", c) {
		t.Error("SHA256 vs PubKey must yield different key")
	}
	if managerKey("ext:x", a) != managerKey("ext:x", a) {
		t.Error("key must be stable for identical options")
	}
	// 传输网络不同 → 不同的键（unix 与 tcp 是两个不同的宿主，不能混用）。
	unixOpt := base
	unixOpt.Network = NetworkUnix
	tcpOpt := base
	tcpOpt.Network = NetworkTCP
	if managerKey("ext:x", unixOpt) == managerKey("ext:x", tcpOpt) {
		t.Error("different Network must yield different key")
	}
	// 驱动包清单不同 → 不同的键：两份清单可能指向不同驱动包/版本，
	// 复用同一宿主会让「换清单」变成空操作。
	m1 := base
	m1.Manifest = "a.json"
	m2 := base
	m2.Manifest = "b.json"
	if managerKey("ext:x", m1) == managerKey("ext:x", m2) {
		t.Error("different Manifest must yield different key")
	}
	if managerKey("ext:x", m1) != managerKey("ext:x", m1) {
		t.Error("manifest key must be stable")
	}
	if managerKey("ext:x", m1) == managerKey("ext:x", base) {
		t.Error("manifest vs no-manifest must yield different key")
	}
}
