package httpapi

// security_headers_test.go 守护 HSTS 的「只在真 TLS 端点发送」语义（等保
// 1.1 c 远程管理防鉴别信息被窃听、1.7 浏览器侧安全加固）。
//
// HSTS 一旦被浏览器记住，后续对同主机的访问会被强制升级到 HTTPS。在明文
// 后端（server.tls.enabled=false 或反代终止 TLS）上误发 HSTS，会把一个没有
// TLS 的域钉死，反而制造不可用；反之在真 TLS 端点不发，则失去「首次被降级后
// 一直明文」的防线。所以两个方向都要钉住。

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHSTSHeaderOnlyWhenTLS(t *testing.T) {
	tlsSrv, _ := newServer(t, Options{HSTS: true, Token: "secret"})

	// 所有响应都该带 HSTS：成功、401（未认证）、404（未知路径）。
	cases := []struct {
		method, path string
		auth         bool
		want         int
	}{
		{http.MethodGet, "/healthz", false, http.StatusOK},
		{http.MethodGet, "/api/v1/devices", false, http.StatusUnauthorized},
		// 带上正确凭据才会走到路由层看到 404——安全头必须在认证之前就已写好。
		{http.MethodGet, "/no/such/path", true, http.StatusNotFound},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.auth {
			req.Header.Set("Authorization", "Bearer secret")
		}
		rec := httptest.NewRecorder()
		tlsSrv.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s: code = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
		if got := rec.Header().Get("Strict-Transport-Security"); got != "max-age=31536000" {
			t.Fatalf("%s %s: HSTS = %q, want max-age=31536000", tc.method, tc.path, got)
		}
	}

	// 明文端点绝不发送 HSTS。
	plain, _ := newServer(t, Options{})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	plain.ServeHTTP(rec, req)
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("plaintext server must not send HSTS, got %q", got)
	}
}

// TestBasePathMismatchKeepsSecurityHeaders 守护「打错前缀的 404 也要带安全头」。
//
// 配了 basePath（反代前缀）时，路径不在前缀下的请求会被判 404。此前这条分支
// 直接写原始 ResponseWriter 并 return，绕过了 ServeHTTP 统一设置的安全响应头
// 与指标统计——正好制造「404 路径不带 nosniff/DENY/no-store/X-Request-Id」的
// 缺口。现在它经由同一层 ww 写出。
func TestBasePathMismatchKeepsSecurityHeaders(t *testing.T) {
	s, _ := newServer(t, Options{BasePath: "/uic"})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("outside base path = %d, want 404", rec.Code)
	}
	for k, v := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Error("404 outside base path must still carry a request id")
	}
}
