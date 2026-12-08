package driverproc

// signature_paths_test.go 补齐 verifyByManifest / verifyBySignature / decodePublicKey
// 的安全错误路径：非法公钥、缺失二进制、相对清单/相对可执行路径的解析、以及成功
// 校验时的审计日志分支。它们只在运行期被触发（逐包覆盖率统计不到），但都是
// 「信任根落在执行前」这条链上必须 fail-closed 的点。

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"uic/internal/driverpkg"
)

// writeSignedPackage 在 dir 里落一个可执行文件 + 与之匹配的已签名 driver-package.json，
// 返回公钥 hex。用于在进程内驱动 verifyByManifest 的成功路径，无需真拉子进程。
func writeSignedPackage(t *testing.T, dir, binName, driverID string) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bin := []byte("signed driver binary for " + driverID)
	if err := os.WriteFile(filepath.Join(dir, binName), bin, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(bin)
	m := &driverpkg.Manifest{
		Schema:          driverpkg.Schema,
		DriverID:        driverID,
		Version:         "1.0.0",
		ProtocolVersion: ProtocolVersion,
		Binary:          driverpkg.Artifact{Path: binName, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(bin))},
	}
	raw, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := driverpkg.Sign(raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, driverpkg.ManifestName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, driverpkg.ManifestName+".sig"), sig, 0o600); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(pub)
}

func TestDecodePublicKeyErrorPaths(t *testing.T) {
	if _, err := decodePublicKey("zz", "ext.pubkey"); err == nil || !strings.Contains(err.Error(), "not valid hex") {
		t.Fatalf("non-hex pubkey should fail with 'not valid hex', got %v", err)
	}
	short := hex.EncodeToString(make([]byte, ed25519.PublicKeySize-1))
	if _, err := decodePublicKey(short, "ext.pubkey"); err == nil || !strings.Contains(err.Error(), "must be") {
		t.Fatalf("wrong-length pubkey should fail, got %v", err)
	}
	good, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := decodePublicKey(hex.EncodeToString(good), "ext.pubkey"); err != nil {
		t.Fatalf("valid pubkey should decode: %v", err)
	}
}

func TestVerifyBySignatureInvalidPubKey(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "uic")
	if err := os.WriteFile(binPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "uic.sig"), []byte("sig"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 公钥非法：应在读签名/二进制之前就失败（fail-closed，不静默放行）。
	err := verifyBinary(binPath, Options{PubKey: "zz", SigFile: "uic.sig", Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "not valid hex") {
		t.Fatalf("invalid pubkey should fail before reading sig, got %v", err)
	}
}

func TestVerifyBySignatureMissingBinary(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	dir := t.TempDir()
	// 签名文件存在，但可执行文件不存在：验签读取二进制失败。
	if err := os.WriteFile(filepath.Join(dir, "uic.sig"), []byte("sig"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := verifyBinary(filepath.Join(dir, "missing-bin"),
		Options{PubKey: hex.EncodeToString(pub), SigFile: "uic.sig", Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "read binary for verify") {
		t.Fatalf("missing binary should fail at read, got %v", err)
	}
}

func TestVerifyByManifestInvalidPubKey(t *testing.T) {
	// 清单模式的第一道闸：没有合法信任根就不往下走（连清单都不读）。
	err := verifyBinary("guest", Options{Manifest: "driver-package.json", PubKey: "zz"})
	if err == nil || !strings.Contains(err.Error(), "not valid hex") {
		t.Fatalf("manifest mode with invalid pubkey should fail, got %v", err)
	}
}

func TestVerifyByManifestRelativeManifestDefaultsDir(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	// Dir 为空 + 相对清单：应回退到 "." 再加载，并在缺文件时失败（而不是 panic
	// 或跳过校验）。
	err := verifyBinary("guest", Options{
		Manifest: "does-not-exist-driver-package.json",
		PubKey:   hex.EncodeToString(pub),
		Dir:      "",
	})
	if err == nil || !strings.Contains(err.Error(), "driver package check") {
		t.Fatalf("missing relative manifest in cwd should fail at load, got %v", err)
	}
}

// TestVerifyByManifestRelativeExecResolvedAndLogged 覆盖两处只在运行期走到的分支：
//   - 可执行路径是相对路径且 ext.dir 为空 → 用 filepath.Abs 还原（与 exec 的相对
//     路径规则一致），而不是把相对名直接丢给 BindsTo 比错文件；
//   - 校验成功且配置了日志 → 打一条 driverproc_package_verified 审计记录。
func TestVerifyByManifestRelativeExecResolvedAndLogged(t *testing.T) {
	dir := t.TempDir()
	pubHex := writeSignedPackage(t, dir, "guest", "virtual")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relExec, err := filepath.Rel(cwd, filepath.Join(dir, "guest"))
	if err != nil {
		t.Fatalf("compute relative exec path: %v", err)
	}

	var logBuf bytes.Buffer
	opt := Options{
		Manifest:    filepath.Join(dir, driverpkg.ManifestName), // 绝对清单：包目录由它推得
		Dir:         "",                                         // 触发 filepath.Abs(exec) 分支
		PubKey:      pubHex,
		ProtocolID:  "virtual",
		HostVersion: "dev", // 非语义版本：跳过主机区间，签名/摘要/绑定仍强制
		Log:         slog.New(slog.NewTextHandler(&logBuf, nil)),
	}
	if err := verifyBinary(relExec, opt); err != nil {
		t.Fatalf("valid package with relative exec + empty dir should verify: %v", err)
	}
	// 校验成功必须留下可审计记录（driver ID / 版本 / 清单路径），否则「信任根
	// 落点」在日志里无从追溯。
	if got := logBuf.String(); !strings.Contains(got, "driverproc_package_verified") || !strings.Contains(got, "virtual") {
		t.Fatalf("successful manifest verification should emit audit log, got %q", got)
	}
}
