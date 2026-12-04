package audit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// collector 是测试用的 HTTPS 收集端：记录每次收到的批次、请求头与验签结果。
type collector struct {
	srv       *httptest.Server
	mu        int32 // 收到的批次数
	records   []Record
	lastSig   string
	lastTS    string
	lastBatch string
	sigBad    bool // 主动验签失败
	statusOK  bool // true=200，false=500
	sawHMAC   bool
}

func newCollector(t *testing.T, statusOK bool) *collector {
	t.Helper()
	c := &collector{statusOK: statusOK}
	c.srv = httptest.NewTLSServer(http.HandlerFunc(c.handle))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *collector) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.lastSig = r.Header.Get("X-UIC-Signature")
	c.lastTS = r.Header.Get("X-UIC-Timestamp")
	c.lastBatch = r.Header.Get("X-UIC-Batch")

	// 逐行解 NDJSON。
	dec := json.NewDecoder(strings.NewReader(string(body)))
	var got []Record
	for dec.More() {
		var rec Record
		if err := dec.Decode(&rec); err != nil {
			http.Error(w, "bad record", http.StatusBadRequest)
			return
		}
		got = append(got, rec)
	}

	// 验签：HMAC-SHA256(secret, ts + "\n" + body)。
	if secret := r.Header.Get("X-UIC-Secret"); secret != "" || c.lastSig != "" {
		if !c.statusOK && c.sigBad {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		mac := hmac.New(sha256.New, []byte(testForwardSecret))
		mac.Write([]byte(c.lastTS))
		mac.Write([]byte("\n"))
		mac.Write(body)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if c.lastSig != "" && c.lastSig != want {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		c.sawHMAC = true
	}

	atomic.AddInt32(&c.mu, 1)
	c.records = append(c.records, got...)
	if !c.statusOK {
		http.Error(w, "collector unavailable", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (c *collector) batches() int { return int(atomic.LoadInt32(&c.mu)) }

const testForwardSecret = "unit-test-forward-secret"

// newTestForwarder 构造一个指向测试收集端的外发器。httptest 的 TLS 证书自签，
// 因此注入一个信任该证书的 Client，绕过系统根（模拟 tlsCA）。
func newTestForwarder(t *testing.T, s *Store, c *collector, secret string) *Forwarder {
	t.Helper()
	cli := c.srv.Client()
	o := ForwardOptions{
		URL:        c.srv.URL,
		Secret:     secret,
		CursorPath: filepath.Join(t.TempDir(), "forward.cursor"),
		Batch:      10,
		Interval:   50 * time.Millisecond,
		Timeout:    2 * time.Second,
		Client:     cli,
		Log:        testLog(),
	}
	f, err := NewForwarder(s, o)
	if err != nil {
		t.Fatalf("NewForwarder: %v", err)
	}
	return f
}

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestForwardDeliversRecordsAndSigns 守护端到端：记录被 NDJSON 投递、HMAC
// 头正确、游标推进到末条 Seq。只测「Flush 返回成功」发现不了验签与编码错误。
func TestForwardDeliversRecordsAndSigns(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 5, "alice")
	c := newCollector(t, true)
	f := newTestForwarder(t, s, c, testForwardSecret)

	n, err := f.Flush(t.Context())
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if n != 5 {
		t.Fatalf("delivered %d, want 5", n)
	}
	if !c.sawHMAC {
		t.Fatal("collector did not see/verify a signature")
	}
	if c.lastSig == "" || !strings.HasPrefix(c.lastSig, "sha256=") {
		t.Fatalf("signature header = %q", c.lastSig)
	}
	if f.Cursor() != 5 {
		t.Fatalf("cursor = %d, want 5", f.Cursor())
	}
	st := f.State()
	if st.Sent != 5 || st.Failed != 0 || st.Gap {
		t.Fatalf("state = %+v", st)
	}
}

// TestForwardNoSignatureWhenNoSecret 守护「无密钥=仅依赖 TLS」：不配 secret
// 时不带签名头，收集端仍能收到记录。
func TestForwardNoSignatureWhenNoSecret(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 2, "bob")
	c := newCollector(t, true)
	f := newTestForwarder(t, s, c, "")

	if _, err := f.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if c.lastSig != "" {
		t.Fatalf("expected no signature, got %q", c.lastSig)
	}
	if len(c.records) != 2 {
		t.Fatalf("records = %d, want 2", len(c.records))
	}
}

// TestForwardFailureDoesNotAdvanceCursor 守护 at-least-once 的关键：POST 失败
// （500）时游标绝不推进，下一轮从头重试。把「失败也推进游标」放进来，静默
// 丢记录就无人察觉。
func TestForwardFailureDoesNotAdvanceCursor(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 3, "carol")

	// 先让收集端返回 500。
	c := newCollector(t, false)
	f := newTestForwarder(t, s, c, testForwardSecret)

	if _, err := f.Flush(t.Context()); err == nil {
		t.Fatal("expected error when collector returns 500")
	}
	if f.Cursor() != 0 {
		t.Fatalf("cursor advanced to %d on failure, want 0", f.Cursor())
	}
	if f.State().Failed == 0 {
		t.Fatal("Failed counter not incremented")
	}

	// 收集端恢复 200，同一批应被重新投递。
	c.srv.Close()
	c2 := newCollector(t, true)
	f.o.URL = c2.srv.URL
	f.o.Client = c2.srv.Client()

	if _, err := f.Flush(t.Context()); err != nil {
		t.Fatalf("Flush after recovery: %v", err)
	}
	if f.Cursor() != 3 {
		t.Fatalf("cursor = %d after recovery, want 3", f.Cursor())
	}
	if len(c2.records) != 3 {
		t.Fatalf("re-delivered records = %d, want 3", len(c2.records))
	}
}

// TestForwardResumesFromCursorAfterRestart 守护游标持久化：关闭外发器后重新
// 构造（模拟进程重启），只补发游标之后的新记录，不重发已确认的。
func TestForwardResumesFromCursorAfterRestart(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 4, "dave")
	c := newCollector(t, true)

	f := newTestForwarder(t, s, c, testForwardSecret)
	if _, err := f.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	cursorPath := f.o.CursorPath
	if f.Cursor() != 4 {
		t.Fatalf("cursor = %d, want 4", f.Cursor())
	}

	// 进程重启：追加新记录，用同一游标路径重建外发器。
	appendN(t, s, 3, "erin")
	f2, err := NewForwarder(s, ForwardOptions{
		URL:        c.srv.URL,
		Secret:     testForwardSecret,
		CursorPath: cursorPath,
		Batch:      10,
		Client:     c.srv.Client(),
		Log:        testLog(),
	})
	if err != nil {
		t.Fatalf("NewForwarder after restart: %v", err)
	}
	if f2.Cursor() != 4 {
		t.Fatalf("reloaded cursor = %d, want 4", f2.Cursor())
	}
	if _, err := f2.Flush(t.Context()); err != nil {
		t.Fatalf("Flush after restart: %v", err)
	}
	if f2.Cursor() != 7 {
		t.Fatalf("cursor = %d, want 7 (only new records resent)", f2.Cursor())
	}
}

// TestForwardRejectsInsecureURL 守护 fail-closed：http:// 收集端在构造期就被
// 拒绝，绝不在运行期「先连一下试试」。
func TestForwardRejectsInsecureURL(t *testing.T) {
	s := openStore(t, Options{})
	_, err := NewForwarder(s, ForwardOptions{
		URL:        "http://collector.example/audit",
		CursorPath: filepath.Join(t.TempDir(), "c"),
		Client:     &http.Client{},
	})
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("http url err = %v, want https requirement", err)
	}
}

// TestForwardRejectsURLWithCredentials 守护：URL 里内嵌 userinfo 是凭据泄漏
// 的常见来源（会进日志/错误），构造期拒绝。
func TestForwardRejectsURLWithCredentials(t *testing.T) {
	s := openStore(t, Options{})
	_, err := NewForwarder(s, ForwardOptions{
		URL:        "https://user:pass@collector.example/audit",
		CursorPath: filepath.Join(t.TempDir(), "c"),
		Client:     &http.Client{},
	})
	if err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("url w/ creds err = %v, want credentials refusal", err)
	}
}

// TestForwardCursorFileAtomicCorrupt 守护游标损坏 fail-closed：游标文件不是
// 数字时拒绝启动，绝不归零重发（那会冲垮收集端或造成海量重复）。
func TestForwardCursorFileAtomicCorrupt(t *testing.T) {
	s := openStore(t, Options{})
	path := filepath.Join(t.TempDir(), "c")
	if err := os.WriteFile(path, []byte("not-a-number\\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewForwarder(s, ForwardOptions{
		URL:        "https://collector.example/audit",
		CursorPath: path,
		Client:     &http.Client{},
	})
	if err == nil || !strings.Contains(err.Error(), "seq number") {
		t.Fatalf("corrupt cursor err = %v, want seq number parse failure", err)
	}
}

// TestForwardChainResetWhenStoreSeqRestarts 守护「审计目录被换掉」的场景：
// 旧游标是 10，新 Store 的末条 Seq 却 < 10（目录被清空/换实例，Seq 从 1
// 重新计数）。此时若不强行归零，游标永远追不上，再无一条会被发出。归零
// 重发是唯一诚实的选择，并标记 gap 让运维知道发生过一次不连续。
func TestForwardChainResetWhenStoreSeqRestarts(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 10, "frank")
	c := newCollector(t, true)
	f := newTestForwarder(t, s, c, testForwardSecret)
	if _, err := f.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if f.Cursor() != 10 {
		t.Fatalf("cursor = %d, want 10", f.Cursor())
	}

	// 模拟目录被换新：一个空 Store（Seq 从 0 重新计数）。
	fresh := openStore(t, Options{})
	f.store = fresh

	n, err := f.Flush(t.Context())
	if err != nil {
		t.Fatalf("Flush after chain reset: %v", err)
	}
	if n != 0 {
		t.Fatalf("delivered %d from empty store, want 0", n)
	}
	if !f.State().Gap {
		t.Fatal("Gap flag not set after chain reset")
	}
	// 归零后游标应回到 0，新链（若有记录）才能发出。
	if f.Cursor() != 0 {
		t.Fatalf("cursor = %d after reset, want 0", f.Cursor())
	}
}

// TestForwardDetectsEvictionGap 守护「保留期短于外发滞后」时的如实告警：
// 一批记录已被保留策略淘汰，而游标还停在它们之后。此时首个可用记录的 Seq
// 必然跳过游标一段（firstAvailable > cursor+1）。实现必须标记 gap，绝不把
// 「从更靠后的序号接着发」当成完整投递——否则收集端会以为中间没有缺。
func TestForwardDetectsEvictionGap(t *testing.T) {
	// 小段 + 小总量：写够多记录后，早期段会被保留策略淘汰。
	s := openStore(t, Options{SegmentBytes: 1024, MaxBytes: 8192})
	appendN(t, s, 200, "gaps")
	if s.Stats().LastSeq != 200 {
		t.Fatalf("LastSeq = %d, want 200", s.Stats().LastSeq)
	}

	c := newCollector(t, true)
	// 游标停在很早的位置（10），但 11 号记录所在段早已被淘汰：首个可用 Seq
	// 必然远大于 11。
	cursorPath := filepath.Join(t.TempDir(), "forward.cursor")
	if err := saveForwardCursor(cursorPath, 10); err != nil {
		t.Fatalf("seed cursor: %v", err)
	}
	f, err := NewForwarder(s, ForwardOptions{
		URL:        c.srv.URL,
		Secret:     testForwardSecret,
		CursorPath: cursorPath,
		Batch:      50,
		Client:     c.srv.Client(),
		Log:        testLog(),
	})
	if err != nil {
		t.Fatalf("NewForwarder: %v", err)
	}

	if _, err := f.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if !f.State().Gap {
		t.Fatal("Gap flag not set when records before cursor were evicted")
	}
	// 游标仍应推进到实际投递的末条，而不是停在原地。
	if f.Cursor() <= 10 {
		t.Fatalf("cursor = %d, want advanced past 10", f.Cursor())
	}
}

// TestForwardRefusesRedirect 守护「审计外发绝不跟随重定向」（TLS 降级防线）。
//
// ValidateForwardURL 只校验了**配置的初始 URL** 必须是 https，但 http.Client
// 默认会跟随最多 10 次重定向：收集端（或能伪造其响应者）回一个
// `302 Location: http://…` 就能把整批审计记录明文投递出去，或改投到非配置
// 目标。这里用一个真实会泄漏的明文目标当诱饵：若客户端跟随重定向，它会收到
// POST；断言它一条都没收到、Flush 返回错误、游标不推进。
func TestForwardRefusesRedirect(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 2, "dave")

	// 明文诱饵：跟随重定向就会把审计记录送到这里（正是要防的降级）。
	var leaked int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&leaked, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer plain.Close()

	// 配置里的 https 收集端，回 302 指向明文诱饵。
	redir := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/steal", http.StatusFound)
	}))
	defer redir.Close()

	f, err := NewForwarder(s, ForwardOptions{
		URL:        redir.URL,
		CursorPath: filepath.Join(t.TempDir(), "forward.cursor"),
		Batch:      10,
		Interval:   time.Second,
		Timeout:    2 * time.Second,
		Client:     redir.Client(),
		Log:        testLog(),
	})
	if err != nil {
		t.Fatalf("NewForwarder: %v", err)
	}
	if _, err := f.Flush(t.Context()); err == nil {
		t.Fatal("redirect must be refused, not followed")
	} else if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("error must name the refused redirect: %v", err)
	}
	if got := atomic.LoadInt32(&leaked); got != 0 {
		t.Fatalf("audit records leaked to the plaintext target: %d request(s)", got)
	}
	if f.Cursor() != 0 {
		t.Fatalf("cursor advanced to %d despite a refused redirect (records were not delivered)", f.Cursor())
	}
}

// TestForwardDefaultClientRefusesRedirect 钉住自建 http.Client 分支：默认
// client（生产路径）信任系统根，无法用 httptest 自签证书端到端跑通 TLS，因此
// 这里直接断言构造出的 client 已安装「拒绝跟随」的重定向策略——否则测试全绿、
// 线上仍可被一个 302 降级。
func TestForwardDefaultClientRefusesRedirect(t *testing.T) {
	s := openStore(t, Options{})
	f, err := NewForwarder(s, ForwardOptions{
		URL:        "https://collector.example/api/audit",
		CursorPath: filepath.Join(t.TempDir(), "forward.cursor"),
		Timeout:    2 * time.Second,
		Log:        testLog(),
	})
	if err != nil {
		t.Fatalf("NewForwarder: %v", err)
	}
	if f.cli.CheckRedirect == nil {
		t.Fatal("default client has no CheckRedirect: redirects would be followed")
	}
	req, _ := http.NewRequest(http.MethodGet, "http://plaintext.example/x", nil)
	if err := f.cli.CheckRedirect(req, nil); err == nil {
		t.Fatal("default client must refuse a redirect")
	}
}

// TestForwardDoesNotMutateInjectedClient 钉住「只在副本上改策略」：调用方可能
// 共享同一个 *http.Client，NewForwarder 改它的 CheckRedirect 会带来难以追踪的
// 副作用。注入的 client 应保持原样，但 Forwarder 内部使用的副本要带走策略。
func TestForwardDoesNotMutateInjectedClient(t *testing.T) {
	s := openStore(t, Options{})
	injected := &http.Client{}
	f, err := NewForwarder(s, ForwardOptions{
		URL:        "https://collector.example/api/audit",
		CursorPath: filepath.Join(t.TempDir(), "forward.cursor"),
		Timeout:    2 * time.Second,
		Client:     injected,
		Log:        testLog(),
	})
	if err != nil {
		t.Fatalf("NewForwarder: %v", err)
	}
	if injected.CheckRedirect != nil {
		t.Fatal("caller's client was mutated: CheckRedirect set on the shared instance")
	}
	if f.cli == injected {
		t.Fatal("forwarder must use a private copy of the injected client")
	}
	if f.cli.CheckRedirect == nil {
		t.Fatal("forwarder copy lost the redirect policy")
	}
}

// TestForwarderClampsBatch 钉住单次外发批次的条数上界。
//
// Batch 决定一次 Flush 从 Store 里取多少条记录、编码成一整块 NDJSON 再 POST，
// 直接决定峰值内存。配置层 `validateAudit` 已经拒绝 >MaxForwardBatch 的值，
// 但 NewForwarder 也是公开 API、可被程序化构造（测试、嵌入式集成）绕过配置：
// 这里给它留一道构造期夹取，避免「Batch 写成天文数字 → 一次 Flush 把整个
// 保留窗口读进内存」。零值/负值回落到 DefaultForwardBatch。
func TestForwarderClampsBatch(t *testing.T) {
	s := openStore(t, Options{})
	newF := func(batch int) *Forwarder {
		t.Helper()
		f, err := NewForwarder(s, ForwardOptions{
			URL:        "https://collector.example/api/audit",
			CursorPath: filepath.Join(t.TempDir(), "forward.cursor"),
			Batch:      batch,
			Log:        testLog(),
		})
		if err != nil {
			t.Fatalf("NewForwarder(batch=%d): %v", batch, err)
		}
		return f
	}

	// 零值与负值都是「未配置」，回落到默认批次。
	if got := newF(0).o.Batch; got != DefaultForwardBatch {
		t.Fatalf("batch=0 clamped to %d, want default %d", got, DefaultForwardBatch)
	}
	if got := newF(-1).o.Batch; got != DefaultForwardBatch {
		t.Fatalf("batch=-1 clamped to %d, want default %d", got, DefaultForwardBatch)
	}
	// 恰好等于上界：原样保留（夹取不该改动合法值）。
	if got := newF(MaxForwardBatch).o.Batch; got != MaxForwardBatch {
		t.Fatalf("batch=%d clamped to %d, want %d", MaxForwardBatch, got, MaxForwardBatch)
	}
	// 超过上界：夹到上界而不是原样放行。
	if got := newF(MaxForwardBatch + 100).o.Batch; got != MaxForwardBatch {
		t.Fatalf("batch=%d clamped to %d, want %d", MaxForwardBatch+100, got, MaxForwardBatch)
	}
}
