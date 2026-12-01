package tlscert

// tlscert_wipe_test.go 覆盖等保 2.1.6 c)「剩余信息保护」在证书装载路径上的落地：
// 私钥 PEM 与它解出的 DER 在解析进 tls.Certificate 之后必须被清零，而不是留在
// 堆上等 GC。
//
// 为什么这两处值得单独收口：
//   - server.tls.auto 每次启动都会在内存里生成一张自签证书的私钥，拼成 PEM 再
//     交给 tls.X509KeyPair；PEM 缓冲是明文私钥，泄露即等于这张证书被冒用。
//   - 出站 mTLS 原先用 tls.LoadX509KeyPair，它在库内部读文件、解析完就交给 GC，
//     调用方拿不到任何句柄去清零——这是「剩余信息保护」最典型的漏点。改为显式
//     读取后才有清零的机会。
//
// 清零本身不可观察，用包内 wipe 接缝做白盒断言：记录「清之前」的快照（证明清的
// 是真正的私钥缓冲）、并检查同一块内存在返回后已全零（证明清零真的发生）。

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uic/internal/secret"
)

// wipeCall 是一次 wipe 调用的观察记录。
type wipeCall struct {
	buf    []byte
	before []byte
}

// spyWipe 替换包级 wipe，记录调用后再真正清零。
func spyWipe(t *testing.T) *[]wipeCall {
	t.Helper()
	var calls []wipeCall
	orig := wipe
	wipe = func(b []byte) {
		calls = append(calls, wipeCall{buf: b, before: append([]byte(nil), b...)})
		secret.Wipe(b)
	}
	t.Cleanup(func() { wipe = orig })
	return &calls
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// looksLikePrivateKeyPEM 判断一份缓冲是不是私钥 PEM（清之前的快照里应有
// "BEGIN EC PRIVATE KEY"）。
func looksLikePrivateKeyPEM(b []byte) bool {
	return bytes.Contains(b, []byte("BEGIN EC PRIVATE KEY"))
}

// TestGenerateWipesKeyMaterial 断言 Generate 清零了私钥 PEM 与 DER，且产出的
// 证书仍然可用（清零没有伤到 tls.Certificate 内部已解析的私钥）。
func TestGenerateWipesKeyMaterial(t *testing.T) {
	calls := spyWipe(t)
	pair, err := Generate("localhost", time.Hour)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	sawPEM, sawDER := false, false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		if !looksLikePrivateKeyPEM(c.before) {
			continue
		}
		sawPEM = true
		// PEM 里必须真的含私钥 DER，确认清的是那张证书的私钥而不是别的同形缓冲。
		block, _ := pem.Decode(c.before)
		if block == nil || block.Type != "EC PRIVATE KEY" {
			t.Fatalf("被清的 PEM 不是 EC PRIVATE KEY: %q", c.before)
		}
		// DER 是 PEM 里那段字节的独立副本：应另有一次 wipe。
		for _, d := range *calls {
			if len(d.before) > 0 && !bytes.Contains(d.before, []byte("-----")) &&
				bytes.Equal(d.before, block.Bytes) {
				sawDER = true
				if !allZero(d.buf) {
					t.Fatal("私钥 DER 缓冲清后仍非零")
				}
			}
		}
	}
	if !sawPEM {
		t.Fatalf("私钥 PEM 缓冲没有被清零: %+v", *calls)
	}
	if !sawDER {
		t.Fatal("私钥 DER 缓冲没有被清零（只清了 PEM）")
	}

	// 证书本身必须完好：能用它跑一次真实握手。
	if len(pair.Certificate) == 0 || pair.PrivateKey == nil {
		t.Fatal("清零后 tls.Certificate 不完整")
	}
	runHandshake(t, pair)
}

// runHandshake 用给定证书起一次内存 TLS 握手，证明私钥仍可正常签名。
func runHandshake(t *testing.T, pair tls.Certificate) {
	t.Helper()
	srvCfg := ServerConfig(pair)
	cliCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // 只验证握手与签名可用，不验证身份
	}
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()
	// 服务端只握手、不 Close：close_notify 是一次写，而 net.Pipe 的写要等对端
	// 读，握手成功后直接 Close 会卡满 deadline（5s）。
	go func() { _ = tls.Server(srv, srvCfg).Handshake() }()
	c := tls.Client(cli, cliCfg)
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if err := c.Handshake(); err != nil {
		t.Fatalf("handshake after wipe: %v", err)
	}
}

// writeKeyPairFiles 把一对客户端证书/私钥写盘，模拟 mTLS 现场配置。
func writeKeyPairFiles(t *testing.T, pair tls.Certificate) (certPath, keyPath string) {
	t.Helper()
	dir := t.TempDir()
	priv, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		t.Fatalf("unexpected private key type %T", pair.PrivateKey)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	certPath = filepath.Join(dir, "client.pem")
	keyPath = filepath.Join(dir, "client.key")
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// TestClientConfigWipesKeyPEM 断言出站 mTLS 的客户端私钥 PEM 缓冲被清零，
// 且装进 cfg 的证书仍可用。这条用例是「把 tls.LoadX509KeyPair 换成显式读取」
// 的直接动因。
func TestClientConfigWipesKeyPEM(t *testing.T) {
	pair, err := Generate("127.0.0.1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := writeKeyPairFiles(t, pair)

	calls := spyWipe(t)
	cfg, err := ClientConfig(ClientOptions{CertFile: certPath, KeyFile: keyPath})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}
	if len(cfg.Certificates) != 1 {
		t.Fatalf("Certificates = %d, want 1", len(cfg.Certificates))
	}

	sawPEM := false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		if looksLikePrivateKeyPEM(c.before) {
			sawPEM = true
		}
	}
	if !sawPEM {
		t.Fatalf("客户端私钥 PEM 缓冲没有被清零: %+v", *calls)
	}

	// 清零不能伤到已装载的证书：用它跑一次双向 TLS 握手。
	runMutualHandshake(t, cfg, pair)
}

// runMutualHandshake 用客户端配置与服务端证书做一次真实握手，证明客户端证书
// 在私钥 PEM 被清零后仍能完成签名。
func runMutualHandshake(t *testing.T, cliCfg *tls.Config, serverPair tls.Certificate) {
	t.Helper()
	srvCfg := ServerConfig(serverPair)
	srvCfg.ClientAuth = tls.RequireAnyClientCert

	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()
	// 服务端只握手、不 Close：close_notify 是一次写，而 net.Pipe 的写要等对端
	// 读，握手成功后直接 Close 会卡满 deadline（5s）。
	go func() { _ = tls.Server(srv, srvCfg).Handshake() }()
	cliCfg.InsecureSkipVerify = true
	c := tls.Client(cli, cliCfg)
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if err := c.Handshake(); err != nil {
		t.Fatalf("mutual handshake after wipe: %v", err)
	}
}

// TestClientConfigWipesCAPEM 断言 CA PEM 缓冲在解析进 CertPool 之后被清零。
// CA 是公开材料，但它所在文件由运维任意配置，按同一姿势处理更不容易漏。
func TestClientConfigWipesCAPEM(t *testing.T) {
	pair, err := Generate("broker.example", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	caFile := writeCertPEM(t, pair)

	calls := spyWipe(t)
	cfg, err := ClientConfig(ClientOptions{CAFile: caFile, ServerName: "broker.example"})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}
	if cfg.RootCAs == nil {
		t.Fatal("RootCAs nil after loading CA file")
	}

	sawCA := false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		if bytes.Contains(c.before, []byte("BEGIN CERTIFICATE")) {
			sawCA = true
		}
	}
	if !sawCA {
		t.Fatalf("CA PEM 缓冲没有被清零: %+v", *calls)
	}
}

// TestClientConfigBadKeyStillWipes 钉住失败路径：私钥文件内容不是合法 PEM 时，
// 仍然要清零读进来的缓冲——错误分支不会更安全。
func TestClientConfigBadKeyStillWipes(t *testing.T) {
	pair, err := Generate("127.0.0.1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	certPath, _ := writeKeyPairFiles(t, pair)
	badKey := filepath.Join(t.TempDir(), "bad.key")
	if err := os.WriteFile(badKey, []byte("-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	calls := spyWipe(t)
	if _, err := ClientConfig(ClientOptions{CertFile: certPath, KeyFile: badKey}); err == nil {
		t.Fatal("非法私钥必须报错")
	}
	if len(*calls) == 0 {
		t.Fatal("失败路径没有清零私钥缓冲")
	}
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("失败路径上被清的缓冲清后仍非零: %q", c.buf)
		}
	}
	// 顺带钉住错误信息仍指向「装载客户端证书」，且不把私钥内容带进错误文本
	// （错误会进日志/HTTP 响应）。
	_, err = ClientConfig(ClientOptions{CertFile: certPath, KeyFile: badKey})
	if err == nil || !strings.Contains(err.Error(), "load client certificate") {
		t.Fatalf("err = %v, want 指向 load client certificate", err)
	}
	if strings.Contains(err.Error(), "AAAA") {
		t.Fatalf("错误文本泄露了私钥内容: %v", err)
	}
}
