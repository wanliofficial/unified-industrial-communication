package runtime

// hsts_test.go 守护 HSTS 的接线：httpapi 只在「本进程自己以 TLS 提供服务」
// 时发 Strict-Transport-Security，而那个开关必须真的来自 server.tls.enabled。
// 只测 httpapi.Options.HSTS 的收发、不测接线，会让「选项永远传 false」这类
// 回归悄无声息地通过——那正是 HSTS 失效最常见的方式。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func hstsFor(t *testing.T, cfg map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	path := writeConfig(t, dir, cfg)
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	rec := httptest.NewRecorder()
	rt.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	return rec.Header().Get("Strict-Transport-Security")
}

func TestHTTPSTSWiredFromTLSConfig(t *testing.T) {
	cfg := minimalAuditConfig(t.TempDir())
	server := cfg["server"].(map[string]any)
	server["tls"] = map[string]any{"enabled": true, "auto": true}
	if got := hstsFor(t, cfg); got != "max-age=31536000" {
		t.Fatalf("HSTS = %q, want max-age=31536000 when server.tls.enabled=true", got)
	}
}

func TestHSTSNotSentWithoutTLS(t *testing.T) {
	cfg := minimalAuditConfig(t.TempDir())
	if got := hstsFor(t, cfg); got != "" {
		t.Fatalf("HSTS = %q, want empty when server.tls is disabled", got)
	}
}
