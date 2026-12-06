package abb

import (
	"net/http"
	"strings"
	"testing"
)

// TestComputeResponseRFC2617 用 RFC 2617 §3.5 的示例向量钉死摘要计算。
// 认证算错时现场只会看到「401」，从文案上区分不出「口令错」还是「摘要错」，
// 所以这一条必须有金向量。
func TestComputeResponseRFC2617(t *testing.T) {
	got := computeResponse(
		"Mufasa", "testrealm@host.com", "Circle Of Life",
		"GET", "/dir/index.html",
		"dcd98b7102dd2f0e8b11d0f600bfb0c093", "00000001", "0a4f113b", "auth",
	)
	const want = "6629fae49393a05397450978507c4ef1"
	if got != want {
		t.Fatalf("computeResponse = %q, want %q", got, want)
	}
	// 无 qop 的旧式 Digest（RFC 2069）也不能算错。
	got = computeResponse("u", "r", "p", "GET", "/x", "n", "", "", "")
	if got == "" {
		t.Fatal("no-qop response is empty")
	}
}

func TestParseAuthParams(t *testing.T) {
	// 引号内可含逗号，必须在引号状态里扫描而不是直接 Split。
	got := parseAuthParams(`Digest realm="test, realm", nonce="abc", qop=auth, algorithm=MD5, opaque="op1"`)
	want := map[string]string{
		"realm": "test, realm", "nonce": "abc", "qop": "auth",
		"algorithm": "MD5", "opaque": "op1",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("param %q = %q, want %q", k, got[k], v)
		}
	}
}

func TestParseChallenge(t *testing.T) {
	h := http.Header{}
	h.Set("WWW-Authenticate", `Digest realm="RWS", nonce="n1", qop="auth", algorithm=MD5, opaque="op"`)
	a := newDigestAuth("u", "p")
	if err := a.parseChallenge(h); err != nil {
		t.Fatalf("parseChallenge: %v", err)
	}
	if a.realm != "RWS" || a.nonce != "n1" || a.qop != "auth" || a.algorithm != "MD5" || a.opaque != "op" {
		t.Fatalf("parsed = %+v", a)
	}
	// 两次 header 的 nc 必须递增，否则服务端会把它当成重放。
	h1 := a.header("GET", "/rw/panel/ctrlstate?json=1")
	h2 := a.header("GET", "/rw/panel/ctrlstate?json=1")
	if !strings.Contains(h1, "nc=00000001") || !strings.Contains(h2, "nc=00000002") {
		t.Fatalf("nc not incrementing:\n%s\n%s", h1, h2)
	}
	if !strings.Contains(h1, `username="u"`) || !strings.Contains(h1, "qop=auth") {
		t.Fatalf("header missing fields: %s", h1)
	}
}

func TestParseChallengeRejectsUnsupported(t *testing.T) {
	cases := []struct{ name, hdr, want string }{
		{"sha256", `Digest realm="r", nonce="n", algorithm=SHA-256`, "unsupported Digest algorithm"},
		{"auth-int", `Digest realm="r", nonce="n", qop="auth-int"`, "qop=auth"},
		{"no nonce", `Digest realm="r"`, "no nonce"},
		{"no digest", `Basic realm="r"`, "no Digest challenge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("WWW-Authenticate", tc.hdr)
			err := newDigestAuth("u", "p").parseChallenge(h)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestDigestDefaultsToMD5(t *testing.T) {
	// 质询不带 algorithm 时按协议默认的 MD5 处理。
	h := http.Header{}
	h.Set("WWW-Authenticate", `Digest realm="r", nonce="n"`)
	a := newDigestAuth("u", "p")
	if err := a.parseChallenge(h); err != nil {
		t.Fatalf("parseChallenge: %v", err)
	}
	if a.algorithm != "MD5" {
		t.Fatalf("algorithm = %q, want MD5", a.algorithm)
	}
}
