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
