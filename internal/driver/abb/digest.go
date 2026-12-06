package abb

import (
	"crypto/md5" // #nosec G501 -- RWS 的 Digest 默认就是 MD5；这是协议要求，不是自选弱哈希
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
)

// digestAuth 维护一次 HTTP Digest 认证所需的全部状态。
//
// RWS 的默认认证是 HTTP Digest（`curl --digest -u "Default User":robotics
// http://host/rw/...`）。这里只实现协议默认的 MD5 + qop=auth；其它算法显式
// 报不支持，绝不静默降级到明文——降级失败只会表现成「401」，让人误以为是
// 口令错。
type digestAuth struct {
	user string
	pass string

	realm     string
	nonce     string
	opaque    string
	qop       string // "" 或 "auth"
	algorithm string // 规范化后的 "MD5"
	nc        int    // nonce count，每次预/重试认证递增
}

func newDigestAuth(user, pass string) *digestAuth {
	return &digestAuth{user: user, pass: pass}
}

// md5hex 是 Digest 的摘要函数。RWS 默认算法就是 MD5。
func md5hex(s string) string {
	sum := md5.Sum([]byte(s)) // #nosec G401 -- 只用于 HTTP Digest 的协议摘要，不是通用哈希
	return hex.EncodeToString(sum[:])
}

// computeResponse 计算 Digest 的 response 字段。
//
// 抽成纯函数是为了用 RFC 2617 §3.5 的示例向量做金测试——认证逻辑出错时
// 现场只会看到「401」，从错误文案上区分不出「口令错」还是「摘要算错」。
func computeResponse(user, realm, pass, method, uri, nonce, nc, cnonce, qop string) string {
	ha1 := md5hex(user + ":" + realm + ":" + pass)
	ha2 := md5hex(method + ":" + uri)
	if qop != "" {
		return md5hex(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":" + qop + ":" + ha2)
	}
	return md5hex(ha1 + ":" + nonce + ":" + ha2)
}

// parseChallenge 从 401 响应的 `WWW-Authenticate` 里提取 Digest 参数。
//
// 只接受 MD5 与 qop=auth（或缺省 qop）。遇到 SHA-256、qop=auth-int 等
// 返回明确错误，由调用方转成「本驱动未实现该 Digest 变体」。
func (a *digestAuth) parseChallenge(h http.Header) error {
	for _, v := range h.Values("WWW-Authenticate") {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "digest") {
			continue
		}
		params := parseAuthParams(v)
		nonce := params["nonce"]
		if nonce == "" {
			return fmt.Errorf("Digest challenge has no nonce")
		}
		alg := params["algorithm"]
		if alg == "" {
			alg = "MD5"
		}
		switch strings.ToUpper(alg) {
		case "MD5":
			alg = "MD5"
		default:
			return fmt.Errorf("unsupported Digest algorithm %q (this driver implements MD5, the RWS default)", alg)
		}
		qop := params["qop"]
		if qop != "" {
			ok := false
			for _, q := range strings.Split(qop, ",") {
				if strings.EqualFold(strings.TrimSpace(q), "auth") {
					ok = true
					break
				}
			}
			if !ok {
				return fmt.Errorf("Digest challenge offers qop=%q but this driver implements qop=auth", qop)
			}
			qop = "auth"
		}
		a.realm = params["realm"]
		a.nonce = nonce
		a.opaque = params["opaque"]
		a.qop = qop
		a.algorithm = alg
		a.nc = 0
		return nil
	}
	return fmt.Errorf("no Digest challenge in WWW-Authenticate")
}

// header 构造 `Authorization: Digest ...` 头。
//
// uri 必须是请求行的 Request-URI（含查询串），否则服务端会按「摘要里的 uri
// 与实际请求不一致」拒绝。调用方传 http.Request.URL.RequestURI() 的结果。
func (a *digestAuth) header(method, uri string) string {
	a.nc++
	nc := fmt.Sprintf("%08x", a.nc)
	cnonce := randomHex(8)
	resp := computeResponse(a.user, a.realm, a.pass, method, uri, a.nonce, nc, cnonce, a.qop)

	parts := []string{
		`username="` + a.user + `"`,
		`realm="` + a.realm + `"`,
		`nonce="` + a.nonce + `"`,
		`uri="` + uri + `"`,
		`response="` + resp + `"`,
		"algorithm=" + a.algorithm,
	}
	if a.qop != "" {
		parts = append(parts, "qop="+a.qop, "nc="+nc, `cnonce="`+cnonce+`"`)
	}
	if a.opaque != "" {
		parts = append(parts, `opaque="`+a.opaque+`"`)
	}
	return "Digest " + strings.Join(parts, ", ")
}

// randomHex 返回 n 字节的随机十六进制串（用作 cnonce）。
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand 失败是系统级异常；退化为全零 cnonce 仍能完成一次认证，
		// 但会显著降低随机性。这里不 panic：认证失败会以 401 暴露。
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(b)
}

// parseAuthParams 解析 `Digest realm="x", nonce="y", qop=auth, ...`。
//
// 不引入 MIME 解析器：Digest 的参数语法比 RFC 7235 的通用 auth-param 窄，
// 但引号内可能含逗号，必须按引号状态扫描而不是直接 strings.Split。
func parseAuthParams(s string) map[string]string {
	out := make(map[string]string)
	s = strings.TrimSpace(s)
	// 去掉 scheme（"Digest "）。
	if i := strings.IndexByte(s, ' '); i >= 0 {
		s = s[i+1:]
	}
	for {
		s = strings.TrimLeft(s, " \t,")
		if s == "" {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = s[eq+1:]
		var val string
		if strings.HasPrefix(s, `"`) {
			var b strings.Builder
			i := 1
			for i < len(s) {
				c := s[i]
				if c == '\\' && i+1 < len(s) {
					b.WriteByte(s[i+1])
					i += 2
					continue
				}
				if c == '"' {
					i++
					break
				}
				b.WriteByte(c)
				i++
			}
			val = b.String()
			s = s[i:]
		} else {
			if end := strings.IndexByte(s, ','); end >= 0 {
				val = strings.TrimSpace(s[:end])
				s = s[end+1:]
			} else {
				val = strings.TrimSpace(s)
				s = ""
			}
		}
		out[key] = val
	}
	return out
}
