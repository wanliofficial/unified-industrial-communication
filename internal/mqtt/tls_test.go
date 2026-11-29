package mqtt_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uic/internal/mqtt"
	"uic/internal/mqtt/mqtttest"
	"uic/internal/tlscert"
)

// TestTLSConnectAndPublish 守护 TLS 链路的端到端可用性：握手成功、CONNECT
// 被接受、PUBLISH 到达 Broker。只断言「配置构造成功」无法发现握手参数错误。
func TestTLSConnectAndPublish(t *testing.T) {
	pair, err := tlscert.Generate("broker.example", time.Hour)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	b := mqtttest.NewTLS(t, pair, nil)

	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, mqtttest.CertPEM(t, pair), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	tlsCfg, err := tlscert.ClientConfig(tlscert.ClientOptions{CAFile: ca, ServerName: "broker.example"})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	c := mqtt.New(mqtt.Options{
		Addr:     b.Addr(),
		ClientID: "tls-pub",
		TLS:      tlsCfg,
		// KeepAlive 是 0 时客户端不发 PING，正好避免测试里多一条控制报文。
		AckTimeout: 2 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = c.Close() }()

	if err := c.Publish(ctx, mqtt.Message{Topic: "plant/a", Payload: []byte("42"), QoS: 1}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	msgs := b.WaitMessages(t, 1)
	if msgs[0].Topic != "plant/a" || string(msgs[0].Payload) != "42" {
		t.Fatalf("broker got %+v", msgs[0])
	}
}

// TestTLSServerNameDefaultsToHost 守护「ServerName 缺省按连接地址补齐」：
// 证书签给 IP 127.0.0.1，客户端不填 ServerName，仍应握手成功。这要求实现
// 从 host:port 里剥掉端口——直接拿 RemoteAddr 全文去校验证书会失败。
func TestTLSServerNameDefaultsToHost(t *testing.T) {
	pair, err := tlscert.Generate("127.0.0.1", time.Hour)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	b := mqtttest.NewTLS(t, pair, nil)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, mqtttest.CertPEM(t, pair), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	tlsCfg, err := tlscert.ClientConfig(tlscert.ClientOptions{CAFile: ca})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	c := mqtt.New(mqtt.Options{Addr: b.Addr(), ClientID: "tls-ip", TLS: tlsCfg, AckTimeout: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect to IP-named cert: %v", err)
	}
	_ = c.Close()
}

// TestTLSWithoutServerNameFailsHostnameCheck 守护「验链之外还要验身份」：
// 证书签给 broker.example，客户端却用 IP 连接且没配 ServerName。crypto/tls
// 在 ServerName 为空时不做主机名校验，若实现漏了补齐这一步，本例会误通过。
func TestTLSWithoutServerNameFailsHostnameCheck(t *testing.T) {
	pair, err := tlscert.Generate("broker.example", time.Hour)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	b := mqtttest.NewTLS(t, pair, nil)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, mqtttest.CertPEM(t, pair), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	tlsCfg, err := tlscert.ClientConfig(tlscert.ClientOptions{CAFile: ca})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	c := mqtt.New(mqtt.Options{Addr: b.Addr(), ClientID: "tls-noname", TLS: tlsCfg, AckTimeout: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = c.Connect(ctx)
	if err == nil {
		_ = c.Close()
		t.Fatal("connect with mismatched hostname succeeded; hostname verification is missing")
	}
	if !strings.Contains(err.Error(), "tls handshake") && !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("Connect err = %v, want TLS/hostname failure", err)
	}
}

// TestTLSWrongCARejected 守护证书链校验：信任了错误的 CA 必须握手失败，
// 而不是「连上了就当作可信」。
func TestTLSWrongCARejected(t *testing.T) {
	serverPair, err := tlscert.Generate("broker.example", time.Hour)
	if err != nil {
		t.Fatalf("Generate server: %v", err)
	}
	otherPair, err := tlscert.Generate("broker.example", time.Hour)
	if err != nil {
		t.Fatalf("Generate other: %v", err)
	}
	b := mqtttest.NewTLS(t, serverPair, nil)
	ca := filepath.Join(t.TempDir(), "wrong-ca.pem")
	if err := os.WriteFile(ca, mqtttest.CertPEM(t, otherPair), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	tlsCfg, err := tlscert.ClientConfig(tlscert.ClientOptions{CAFile: ca, ServerName: "broker.example"})
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	c := mqtt.New(mqtt.Options{Addr: b.Addr(), ClientID: "tls-wrongca", TLS: tlsCfg, AckTimeout: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err == nil {
		_ = c.Close()
		t.Fatal("connect with wrong CA succeeded")
	}
}

// TestPlaintextClientAgainstTLSBrokerFails 守护「不静默降级」的反面：
// 服务端要求 TLS 时，明文客户端必须失败，不能靠重试把明文连接当成可用。
func TestPlaintextClientAgainstTLSBrokerFails(t *testing.T) {
	pair, err := tlscert.Generate("broker.example", time.Hour)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	b := mqtttest.NewTLS(t, pair, nil)

	c := mqtt.New(mqtt.Options{Addr: b.Addr(), ClientID: "plaintext", AckTimeout: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err == nil {
		_ = c.Close()
		t.Fatal("plaintext connect to TLS broker succeeded")
	}
}
