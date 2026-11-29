package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"uic/internal/obs"
)

// TestAuditForwardWiredIntoRuntime 守护外发器真的接进 runtime：
// 配置开启 storage.audit.forward 后，runtime 持有 forwarder，后台循环跑起来，
// 且**外发失败不影响审计写入与业务**（等保要求审计不可丢，外发是 best-effort）。
//
// 收集端用一个立刻关闭的 TLS 服务：地址是 https（过配置校验）但连接被拒，
// 因此投递必然失败——正好验证失败路径不拖垮任何东西。
func TestAuditForwardWiredIntoRuntime(t *testing.T) {
	dir := t.TempDir()
	// 起一个 https 地址再关掉，得到一个「合法 https 但无人监听」的端口。
	dead := deadHTTPSEndpoint(t)

	cfg := map[string]any{
		"schemaVersion": 1, "site": "test-site",
		"server": map[string]any{"listen": "127.0.0.1:0"},
		"storage": map[string]any{
			"dir": dir, "journal": true, "outboxMaxRecords": 1000,
			"audit": map[string]any{
				"enabled": true,
				"forward": map[string]any{
					"enabled": true, "url": dead,
					"interval": "1s", "timeout": "1s", "batch": 50,
				},
			},
		},
		"logging": map[string]any{"level": "warn"},
		"channels": []any{map[string]any{
			"id": "ch-v", "protocol": "virtual",
			"transport": map[string]any{"kind": "memory"}, "concurrency": 1, "timeout": "1s",
		}},
		"devices": []any{map[string]any{
			"id": "v1", "name": "v", "channel": "ch-v",
			"interval": "200ms", "timeout": "1s", "enabled": true,
			"labels": map[string]any{"mode": "sine"},
			"points": []any{map[string]any{"id": "sine", "dataType": "float32", "enabled": true,
				"address": map[string]any{"kind": "register", "area": "holding", "offset": 0, "length": 2, "bit": -1}}},
		}},
	}
	path := writeConfig(t, dir, cfg)

	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt.Start(ctx)

	// 产生一条审计记录（outbox.flush 是一条被审计的命令）。
	if _, err := rt.Command(context.Background(), "outbox.flush", nil); err != nil {
		t.Fatalf("command: %v", err)
	}

	// 外发因收集端不可达必然失败：失败指标必须累计，但审计与业务照常。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rt.metrics.Value("uic_audit_forward_failed_total", obs.Labels{}) >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v := rt.metrics.Value("uic_audit_forward_failed_total", obs.Labels{}); v < 1 {
		t.Fatal("forward failure metric never incremented; loop may not be running")
	}

	// 审计记录仍在本地可查（外发失败没有连累审计）。
	st, ok := rt.AuditStats()
	if !ok || st.Records < 1 {
		t.Fatalf("audit records = %d (enabled=%v), want >=1 despite forward failures", st.Records, ok)
	}

	if err := rt.Stop(5 * time.Second); err != nil {
		t.Fatalf("stop: %v", err)
	}
	cancel()
}

// deadHTTPSEndpoint 返回一个 https:// scheme 的 URL，端口上无人监听。
func deadHTTPSEndpoint(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()
	return url
}
