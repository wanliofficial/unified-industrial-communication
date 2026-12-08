package driverproc_test

// 端到端验证「驱动包清单在 fork/exec 前生效」：清单验签/绑定/摘要都通过时
// 真实子进程能拉起；二进制被替换后同一份清单拒绝拉起，且不留下半开进程。
// 这是清单校验从「纯函数」走到「进程边界」的那一跳。

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"uic/internal/driverpkg"
	"uic/internal/driverproc"
)

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// signGuestManifest 为 dir 内的二进制生成并签名 driver-package.json。
func signGuestManifest(t *testing.T, dir, binName, driverID string, priv ed25519.PrivateKey) {
	t.Helper()
	sha, size, err := driverpkg.Digest(filepath.Join(dir, binName))
	if err != nil {
		t.Fatal(err)
	}
	m := &driverpkg.Manifest{
		Schema:          driverpkg.Schema,
		DriverID:        driverID,
		Version:         "1.0.0",
		ProtocolVersion: driverproc.ProtocolVersion,
		Binary:          driverpkg.Artifact{Path: binName, SHA256: sha, Size: size},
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
}

func TestManifestGatedSpawn(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	binName := filepath.Base(uicBinary(t))
	packageFor := func() (string, string) {
		dir := t.TempDir()
		guest := filepath.Join(dir, binName)
		copyFile(t, uicBinary(t), guest)
		signGuestManifest(t, dir, binName, "virtual", priv)
		return dir, guest
	}

	// 正例：清单与二进制一致，真实子进程应能拉起。
	dir, guest := packageFor()
	opt := driverproc.Options{
		Command:     []string{guest, "-driverproc", "-protocol", "virtual"},
		Dir:         dir,
		ProtocolID:  "virtual",
		PubKey:      hex.EncodeToString(pub),
		Manifest:    driverpkg.ManifestName,
		HostVersion: "dev", // 非语义版本：跳过主机区间，签名/摘要仍强制
	}
	host := driverproc.NewHost(opt, "virtual")
	if err := host.EnsureUpForTest(); err != nil {
		t.Fatalf("清单有效时应拉起子进程: %v", err)
	}
	_ = host.StopForTest()

	// 反例：先签清单、再替换二进制（另一个目录，避免对运行中的可执行文件
	// 写入触发 ETXTBSY）。启动前校验必须拒绝，且不产生半开监督状态。
	dirBad, guestBad := packageFor()
	if err := os.WriteFile(guestBad, []byte("not the signed binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	optBad := opt
	optBad.Command = []string{guestBad, "-driverproc", "-protocol", "virtual"}
	optBad.Dir = dirBad
	host2 := driverproc.NewHost(optBad, "virtual")
	err = host2.EnsureUpForTest()
	if err == nil {
		_ = host2.StopForTest()
		t.Fatal("被替换的二进制不应通过清单校验")
	}
	if _, statErr := os.Stat(guestBad); statErr != nil {
		t.Fatalf("原二进制应仍在（校验失败不应删除文件）: %v", statErr)
	}
}

// TestManifestDerivesProtocolIDFromHost 钉住一个运行期安全不变量：清单模式的
// driverId 绑定必须由宿主从「通道 protocol（NewHost 的 protocolID 参数）」推导，
// 而不是依赖调用方在 Options 里填 ProtocolID。
//
// 生产路径 internal/runtime.extDriverOptions 从不设置 Options.ProtocolID；若
// NewHost 不推导，verifyByManifest 拿到的 ExpectedDriverID 就是空串，
// driverpkg.Load 会静默跳过 driverId 绑定——一份为 kuka 签名的清单即可被配到
// virtual 通道上拉起运行，清单模式的核心防护（签名文件配错通道即拒绝）形同虚设。
func TestManifestDerivesProtocolIDFromHost(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	binName := filepath.Base(uicBinary(t))
	dir := t.TempDir()
	guest := filepath.Join(dir, binName)
	copyFile(t, uicBinary(t), guest)
	// 清单为 kuka 签名，但通道/宿主声明的协议是 virtual：二者不符必须拒绝。
	signGuestManifest(t, dir, binName, "kuka", priv)

	opt := driverproc.Options{
		Command: []string{guest, "-driverproc", "-protocol", "virtual"},
		Dir:     dir,
		// 刻意不设 ProtocolID：复刻 extDriverOptions 的真实行为。
		PubKey:      hex.EncodeToString(pub),
		Manifest:    driverpkg.ManifestName,
		HostVersion: "dev", // 非语义版本：跳过主机区间，签名/摘要/绑定仍强制
	}
	host := driverproc.NewHost(opt, "virtual")
	err = host.EnsureUpForTest()
	if err == nil {
		_ = host.StopForTest()
		t.Fatal("清单为 kuka、通道为 virtual：driverId 绑定必须拒绝拉起，而不是静默放行")
	}
	if !errors.Is(err, driverpkg.ErrBinding) {
		t.Fatalf("want driverId binding rejection (ErrBinding), got %v", err)
	}
}
