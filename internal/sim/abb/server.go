// Package abb 是 ABB Robot Web Services（RWS）的虚拟控制器，供 `uic sim -protocol abb-rws`
// 在**没有真实机器人**时把 abb-rws 驱动完整跑起来（G3「无真机验收驱动」的能力）。
//
// 它只模拟本仓库 abb-rws 驱动覆盖的那 4 个只读资源（面板状态/速度倍率/操作模式/
// RAPID 执行状态），复刻 RWS 的两个关键事实：
//
//   - **HTTP Digest 认证**（MD5 + qop=auth）：未携带 / 摘要不符一律 401 并带质询头，
//     与真机一致——驱动靠这条路径验证认证逻辑，sim 若放行就失去了意义；
//   - **HAL JSON**（`?json=1` → `{"_embedded":{"_state":[{<field>: <value>}]}}`）：
//     字段名取自驱动的封闭资源表（`abb.LookupResource`），保证 sim 与驱动的解析口径
//     永远同步，不会因为手抄字段名漂移。
//
// 边界：sim 不校验 `?json=1` 之外的 RWS 语义（版本协商、`_links`、写动作），也不代表
// 任何真实控制器行为；它只用于回环自检。真实设备验证仍需现场控制器。
package abb

import (
	"crypto/md5" // #nosec G501 -- RWS 的 Digest 默认就是 MD5；协议要求，非自选弱哈希
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"

	abbdrv "uic/internal/driver/abb"
)

// RWS 默认凭据（ABB 文档示例）。sim 默认接受它们，便于配合仓库示例直接跑。
const (
	DefaultUser  = "Default User"
	DefaultPass  = "robotics"
	defaultRealm = "ABBrobotwebservices"
)

// Options 允许覆盖 sim 的用户名/口令（默认用 RWS 文档示例值）。
type Options struct {
	Username string
	Password string
}

// Server 是一个虚拟 RWS 控制器。它把 4 个资源的值保存在内存里，可被 Set 修改，
// 以此模拟「设备侧读数变化」。
type Server struct {
	addr  string
	url   string
	srv   *http.Server
	user  string
	pass  string
	nonce string

	mu     sync.Mutex
	values map[string]any // 规范资源路径 -> 当前值
}

// NewServer 在 addr（host:port）上启动一个虚拟 RWS 控制器，使用默认凭据与默认读数。
func NewServer(addr string) (*Server, error) {
	return NewServerWithOptions(addr, Options{})
}

// NewServerWithOptions 同 NewServer，但可覆盖凭据。
func NewServerWithOptions(addr string, opt Options) (*Server, error) {
	user := opt.Username
	if user == "" {
		user = DefaultUser
	}
	pass := opt.Password
	if pass == "" {
		pass = DefaultPass
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		addr:   ln.Addr().String(),
		user:   user,
		pass:   pass,
		nonce:  randomHex(8),
		values: make(map[string]any),
	}
	s.url = "http://" + s.addr
	s.loadDefaults()

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.serve)
	s.srv = &http.Server{Handler: mux}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// loadDefaults 给 4 个资源各一个合理的初始读数。
func (s *Server) loadDefaults() {
	defs := map[string]any{
		"rw/panel/ctrlstate":  "motoron",
		"rw/panel/speedratio": 100,
		"rw/panel/opmode":     "AUTO",
		"rw/rapid/execution":  "stopped",
	}
	for path, v := range defs {
		_ = s.Set(path, v)
	}
}

// Set 修改某资源的当前读数。path 会先经驱动的封闭资源表校验；未知资源返回错误
// （这与驱动「表外路径在 Open 期报错」的口径一致）。
func (s *Server) Set(path string, value any) error {
	res, ok := abbdrv.LookupResource(path)
	if !ok {
		return fmt.Errorf("abb-rws sim: unknown resource %q (supported: %s)",
			path, strings.Join(abbdrv.ResourcePaths(), ", "))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[res.Path] = value
	return nil
}

// serve 处理一次 RWS 资源请求：校验 ?json=1 → Digest 认证 → 查资源表 → 回 HAL JSON。
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("json") != "1" {
		http.Error(w, "RWS resources are served with ?json=1", http.StatusBadRequest)
		return
	}
	if !s.authorized(r) {
		s.challenge(w)
		return
	}
	res, ok := abbdrv.LookupResource(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	v, has := s.values[res.Path]
	s.mu.Unlock()
	if !has {
		http.NotFound(w, r)
		return
	}
	body, err := json.Marshal(map[string]any{
		"_embedded": map[string]any{
			"_state": []any{map[string]any{res.Field: v}},
		},
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/hal+json;v=2.0")
	_, _ = w.Write(body)
}

func (s *Server) challenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate",
		`Digest realm="`+defaultRealm+`", nonce="`+s.nonce+`", qop="auth", algorithm=MD5, opaque="op"`)
	w.WriteHeader(http.StatusUnauthorized)
}

// authorized 按 RFC 2617 §3.5 校验 Digest 应答（MD5 + qop=auth）。
func (s *Server) authorized(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return false
	}
	p := parseAuthParams(auth)
	if p["username"] != s.user || p["nonce"] != s.nonce {
		return false
	}
	uri := p["uri"]
	if uri == "" {
		uri = r.RequestURI
	}
	want := computeResponse(s.user, defaultRealm, s.pass, r.Method, uri, s.nonce, p["nc"], p["cnonce"], p["qop"])
	return p["response"] == want
}

// Addr 返回 host:port（供驱动 transport.address 使用）。
func (s *Server) Addr() string { return s.addr }

// URL 返回带 scheme 的完整 URL（便于日志/自检提示）。
func (s *Server) URL() string { return s.url }

// Close 关闭监听。
func (s *Server) Close() error { return s.srv.Close() }

// ---------------------------------------------------------------------------
// Digest 纯函数（与 internal/driver/abb 的实现同源；sim 侧自包含，避免导出内部细节）
// ---------------------------------------------------------------------------

func md5hex(v string) string {
	sum := md5.Sum([]byte(v)) // #nosec G401 -- HTTP Digest 协议摘要，非通用哈希
	return hex.EncodeToString(sum[:])
}

// computeResponse 计算 Digest 的 response 字段。
func computeResponse(user, realm, pass, method, uri, nonce, nc, cnonce, qop string) string {
	ha1 := md5hex(user + ":" + realm + ":" + pass)
	ha2 := md5hex(method + ":" + uri)
	if qop != "" {
		return md5hex(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":" + qop + ":" + ha2)
	}
	return md5hex(ha1 + ":" + nonce + ":" + ha2)
}

// parseAuthParams 解析 `Digest realm="x", nonce="y", qop=auth, ...`（引号内可含逗号）。
func parseAuthParams(v string) map[string]string {
	out := make(map[string]string)
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ' '); i >= 0 {
		v = v[i+1:]
	}
	for {
		v = strings.TrimLeft(v, " \t,")
		if v == "" {
			break
		}
		eq := strings.IndexByte(v, '=')
		if eq < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(v[:eq]))
		v = v[eq+1:]
		var val string
		if strings.HasPrefix(v, `"`) {
			var b strings.Builder
			i := 1
			for i < len(v) {
				c := v[i]
				if c == '\\' && i+1 < len(v) {
					b.WriteByte(v[i+1])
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
			v = v[i:]
		} else if end := strings.IndexByte(v, ','); end >= 0 {
			val = strings.TrimSpace(v[:end])
			v = v[end+1:]
		} else {
			val = strings.TrimSpace(v)
			v = ""
		}
		out[key] = val
	}
	return out
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(b)
}
