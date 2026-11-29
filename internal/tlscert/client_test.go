package tlscert

import (
	"crypto/tls"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeCertPEM 把证书链写成 PEM 文件，模拟运维把私有 CA/自签证书落盘。
func writeCertPEM(t *testing.T, pair tls.Certificate) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create CA file: %v", err)
	}
	for _, der := range pair.Certificate {
		if err := pem.Encode(f, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			_ = f.Close()
			t.Fatalf("encode cert: %v", err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close CA file: %v", err)
	}
	return path
}

// TestClientConfigDefaults 守护「零值即安全」：不给 CA 时用系统根（RootCAs
// 留 nil），但协议下限必须显式钉到 1.2，且绝不打开 InsecureSkipVerify。
func TestClientConfigDefaults(t *testing.T) {
	cfg, err := ClientConfig(ClientOptions{})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("MinVersion = %#x, want TLS 1.2", cfg.MinVersion)
	}
	if cfg.RootCAs != nil {
		t.Fatal("empty CAFile should leave RootCAs nil (system roots)")
	}
	if cfg.InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify must never be enabled by this package")
	}
	if len(cfg.Certificates) != 0 {
		t.Fatalf("Certificates = %d, want 0", len(cfg.Certificates))
	}
}

// TestClientConfigLoadsCA 守护自签/私有 CA 的信任锚装载。
func TestClientConfigLoadsCA(t *testing.T) {
	pair, err := Generate("broker.example", time.Hour)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	caFile := writeCertPEM(t, pair)

	cfg, err := ClientConfig(ClientOptions{CAFile: caFile, ServerName: "broker.example"})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}
	if cfg.RootCAs == nil {
		t.Fatal("RootCAs nil after loading CA file")
	}
	if cfg.ServerName != "broker.example" {
		t.Fatalf("ServerName = %q", cfg.ServerName)
	}

	// 用同一张证书起服务端，验证这张 CA 真的能完成验链——只检查
	// RootCAs != nil 不能证明 PEM 被正确解析。
	ln, err := tls.Listen("tcp", "127.0.0.1:0", ServerConfig(pair))
	if err != nil {
		t.Fatalf("listen TLS: %v", err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_ = c.(*tls.Conn).Handshake()
		_ = c.Close()
	}()

	conn, err := tls.Dial("tcp", ln.Addr().String(), cfg)
	if err != nil {
		t.Fatalf("dial with loaded CA: %v", err)
	}
	_ = conn.Close()
}

// TestClientConfigRejectsBadCA 守护 fail-closed：路径不存在、内容不是证书，
// 都必须在构造期失败，而不是让客户端带着空信任锚去握手。
func TestClientConfigRejectsBadCA(t *testing.T) {
	if _, err := ClientConfig(ClientOptions{CAFile: filepath.Join(t.TempDir(), "missing.pem")}); err == nil {
		t.Fatal("missing CA file: expected error")
	}

	bad := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ClientConfig(ClientOptions{CAFile: bad}); err == nil {
		t.Fatal("garbage CA file: expected error")
	}
}

// TestClientConfigRequiresPairedCertKey 守护双向 TLS 的成对约束：
// 只给证书或只给私钥都会让握手的客户端认证静默缺失，必须显式拒绝。
func TestClientConfigRequiresPairedCertKey(t *testing.T) {
	if _, err := ClientConfig(ClientOptions{CertFile: "client.pem"}); err == nil {
		t.Fatal("cert without key: expected error")
	}
	if _, err := ClientConfig(ClientOptions{KeyFile: "client.key"}); err == nil {
		t.Fatal("key without cert: expected error")
	}
	err := func() error {
		_, err := ClientConfig(ClientOptions{CertFile: "client.pem", KeyFile: "client.key"})
		return err
	}()
	if err == nil || !strings.Contains(err.Error(), "load client certificate") {
		t.Fatalf("unreadable pair: err = %v, want load failure", err)
	}
}
