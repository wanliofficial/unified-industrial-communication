package runtime

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"uic/internal/driverpkg"
	"uic/internal/model"
)

// writeSignedManifest 在 dir 写一个最小合法清单 + 签名，返回公钥。
func writeSignedManifest(t *testing.T, dir, driverID string, raw []byte) ed25519.PublicKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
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
	return pub
}

func manifestFor(t *testing.T, driverID string) []byte {
	t.Helper()
	m := &driverpkg.Manifest{
		Schema:          driverpkg.Schema,
		DriverID:        driverID,
		Version:         "1.0.0",
		ProtocolVersion: "1",
		// SkipBinary 时不会被读；填合法 sha 只为 Parse 通过。
		Binary: driverpkg.Artifact{Path: "guest", SHA256: strings.Repeat("a", 64), Size: 1},
	}
	raw, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func hexKey(t *testing.T, pub ed25519.PublicKey) string {
	t.Helper()
	const hexdigits = "0123456789abcdef"
	var b []byte
	for _, c := range pub {
		b = append(b, hexdigits[c>>4], hexdigits[c&0xf])
	}
	return string(b)
}

func manifestChannel(pubHex, dir string) model.Channel {
	return model.Channel{
		ID:        "ch-virt",
		Protocol:  "virtual",
		Transport: model.Transport{Kind: "memory"},
		Ext: &model.ExtDriver{
			Command:  []string{filepath.Join(dir, "guest"), "-driverproc", "-protocol", "virtual"},
			Dir:      dir,
			PubKey:   pubHex,
			Manifest: driverpkg.ManifestName,
		},
	}
}

// CheckDriverBindings 是 `uic -check` 的静态校验入口：清单验签/绑定不应等
// 运行期，否则「部署才发现驱动包被换掉」的往返成本太高。
func TestCheckExtManifestStaticValidation(t *testing.T) {
	dir := t.TempDir()
	pub := writeSignedManifest(t, dir, "virtual", manifestFor(t, "virtual"))

	ch := manifestChannel(hexKey(t, pub), dir)
	if err := CheckDriverBindings([]model.Channel{ch}); err != nil {
		t.Fatalf("valid manifest should pass static check: %v", err)
	}

	t.Run("driver mismatch", func(t *testing.T) {
		bad := ch
		bad.Protocol = "kuka" // 通道声明 kuka，清单仍签的是 virtual
		if err := CheckDriverBindings([]model.Channel{bad}); err == nil {
			t.Fatal("清单 driverId 与通道协议不符应被拒")
		}
	})

	t.Run("tampered manifest", func(t *testing.T) {
		p := filepath.Join(dir, driverpkg.ManifestName)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		// 等长改写 version：JSON 仍合法，失败原因只能是签名不匹配。
		if err := os.WriteFile(p, []byte(`"2.0.0"`), 0o644); err != nil {
			t.Fatal(err)
		}
		defer os.WriteFile(p, b, 0o644)
		if err := CheckDriverBindings([]model.Channel{ch}); err == nil {
			t.Fatal("篡改清单应被拒")
		}
	})

	t.Run("missing manifest file", func(t *testing.T) {
		_ = os.Remove(filepath.Join(dir, driverpkg.ManifestName))
		defer writeSignedManifest(t, dir, "virtual", manifestFor(t, "virtual"))
		if err := CheckDriverBindings([]model.Channel{ch}); err == nil {
			t.Fatal("清单文件缺失应被拒")
		}
	})

	t.Run("manifest without pubkey", func(t *testing.T) {
		_ = writeSignedManifest(t, dir, "virtual", manifestFor(t, "virtual"))
		bad := ch
		bad.Ext.PubKey = ""
		if err := CheckDriverBindings([]model.Channel{bad}); err == nil {
			t.Fatal("清单缺信任根应被拒")
		}
	})
}
