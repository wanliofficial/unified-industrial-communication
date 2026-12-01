package runtime

// audit_chain_test.go 守护「带密钥审计链」在 runtime 的接线：密钥只经环境变量
// 注入（不进配置文件），非法密钥必须让启动/配置失败，配了密钥后新记录走 HMAC
// 且 Verify 如实报告 Keyed/Unkeyed 分布。

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestAuditChainKeyFromEnv(t *testing.T) {
	t.Run("未设置", func(t *testing.T) {
		t.Setenv(auditChainKeyEnv, "")
		k, err := auditChainKeyFromEnv()
		if err != nil || k != nil {
			t.Fatalf("unset: key=%x err=%v", k, err)
		}
	})
	t.Run("非 hex 拒绝", func(t *testing.T) {
		t.Setenv(auditChainKeyEnv, "not-hex!")
		if _, err := auditChainKeyFromEnv(); err == nil {
			t.Fatal("non-hex key must be rejected")
		}
	})
	t.Run("过短拒绝", func(t *testing.T) {
		t.Setenv(auditChainKeyEnv, "0011223344556677") // 8 字节 < 16
		if _, err := auditChainKeyFromEnv(); err == nil {
			t.Fatal("short key must be rejected")
		}
	})
	t.Run("合法", func(t *testing.T) {
		t.Setenv(auditChainKeyEnv, strings.Repeat("ab", 32))
		k, err := auditChainKeyFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		if len(k) != 32 {
			t.Fatalf("key len = %d, want 32", len(k))
		}
	})
}

// minimalAuditConfig 是一份最小可启动配置：一个 virtual 通道 + 一个设备 + 开审计。
func minimalAuditConfig(dir string) map[string]any {
	return map[string]any{
		"schemaVersion": 1, "site": "test-site",
		"server":  map[string]any{"listen": "127.0.0.1:0"},
		"storage": map[string]any{"dir": dir, "journal": true, "audit": map[string]any{"enabled": true}},
		"logging": map[string]any{"level": "error"},
		"channels": []any{map[string]any{
			"id": "ch-v", "protocol": "virtual",
			"transport": map[string]any{"kind": "memory"}, "concurrency": 1, "timeout": "1s",
		}},
		"devices": []any{map[string]any{
			"id": "v1", "name": "v", "channel": "ch-v",
			"interval": "200ms", "timeout": "1s", "enabled": true,
			"labels": map[string]any{"mode": "constant"},
			"points": []any{map[string]any{"id": "c", "dataType": "float32", "enabled": true,
				"address": map[string]any{"kind": "register", "area": "holding", "offset": 0, "length": 2, "bit": -1}}},
		}},
	}
}

func TestAuditChainKeyedWiredIntoRuntime(t *testing.T) {
	t.Setenv(auditChainKeyEnv, strings.Repeat("cd", 32))
	dir := t.TempDir()
	path := writeConfig(t, dir, minimalAuditConfig(dir))
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	if _, err := rt.Command(context.Background(), "outbox.flush", nil); err != nil {
		t.Fatalf("command: %v", err)
	}
	res, err := rt.AuditVerify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("keyed chain must verify: %+v", res)
	}
	if res.Keyed == 0 {
		t.Fatalf("no HMAC records: chain key not wired: %+v", res)
	}
	if res.Unkeyed != 0 {
		t.Fatalf("fresh store must be fully keyed, got Unkeyed=%d", res.Unkeyed)
	}
}

// TestAuditChainKeyInvalidRejectsStart 验证：显式配了非法链密钥时**让启动失败**，
// 而不是静默退回无密钥链（否则部署方会以为审计已防伪造）。
func TestAuditChainKeyInvalidRejectsStart(t *testing.T) {
	t.Setenv(auditChainKeyEnv, "short")
	dir := t.TempDir()
	path := writeConfig(t, dir, minimalAuditConfig(dir))
	if _, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"}); err == nil {
		t.Fatal("invalid audit chain key must fail startup")
	} else if !strings.Contains(err.Error(), auditChainKeyEnv) {
		t.Fatalf("error = %v, want mention of %s", err, auditChainKeyEnv)
	}
}
