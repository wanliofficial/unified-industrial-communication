package audit

// 审计外发（集中审计）。等保 2.0 要求审计记录集中保护：本地哈希链解决
// 「单机被篡改能发现」，但不解决「机器被拿走/烧掉，审计还在」——后者需要
// 把记录实时送到站外收集器（SIEM/日志平台）。这个文件只做一件事：按 Seq
// 游标把本地审计记录以 at-least-once 语义 POST 到 HTTPS 收集端。
//
// 刻意不做的事：
//   - 不内置收集端：收集端是部署方的资产，格式必须是「可被任何接收方解析」
//     的 NDJSON，而不是本产品私有协议；
//   - 不做磁盘队列：本地审计段本身就是队列，游标落后时从段里补发。保留期
//     短于收集端停机时间会丢一段——此时用 Seq 空洞如实告警，不假装完整；
//   - 不阻塞审计写入：外发是独立协程，失败只记指标/日志，绝不让「发不出去」
//     变成「业务操作失败」或「审计写不进去」。

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultForwardBatch 是单次 POST 的最大记录条数。
	DefaultForwardBatch = 200
	// MaxForwardBatch 防止配置写大后一次拉爆内存。
	MaxForwardBatch = 1000
	// DefaultForwardInterval 是两次外发尝试的间隔。
	DefaultForwardInterval = 15 * time.Second
	// DefaultForwardTimeout 是单次 POST 的上限。
	DefaultForwardTimeout = 10 * time.Second
	// forwardMaxRounds 限制单次 Flush 连续补发的批数，避免积压时长时间
	// 占着锁把第 100 批之后的新记录饿死。剩下的下一轮继续。
	forwardMaxRounds = 20
)

// ForwardState 是一次外发后的对外可见状态（供指标与测试）。
type ForwardState struct {
	Sent    uint64 // 累计成功投递的记录数
	Failed  uint64 // 累计失败的批次尝试数
	LastSeq uint64 // 已确认投递的最大 Seq（游标）
	Gap     bool   // 是否发生过「游标之前已被保留策略淘汰」的空洞
}

// ForwardOptions 是 Forwarder 的构造参数。
type ForwardOptions struct {
	// URL 是 HTTPS 收集端。必须是 https（配置层与本构造器双重拒绝 http）。
	URL string
	// Secret 用于 HMAC-SHA256 签名（可为空＝不签名，仅依赖 TLS）。
	// 签名覆盖 "<unix 时间戳>\n<body>"，绑定时间戳防重放到旧时间窗。
	Secret string
	// CursorPath 是游标文件路径（十进制 Seq）。重启后从游标继续。
	CursorPath string
	// Batch/Interval/Timeout/Batch 的零值使用上面的默认值。
	Batch    int
	Interval time.Duration
	Timeout  time.Duration
	// Client 允许测试注入信任自签证书的客户端；nil 使用带超时的默认客户端。
	Client *http.Client
	Log    *slog.Logger
	Now    func() time.Time
	// Observe 在每次成功/失败后调用，用于把状态接到指标。
	Observe func(ForwardState)
}

// Forwarder 把 Store 里的审计记录按 Seq 游标外发。
//
// 并发模型：Flush 由一把互斥锁串行化。Run 的后台协程与测试/关停路径可能
// 同时触发，若两个 Flush 并行，同一批记录会被发两次、游标还会交错回退。
type Forwarder struct {
	store *Store
	o     ForwardOptions
	cli   *http.Client

	mu      sync.Mutex
	cursor  uint64
	sent    uint64
	failed  uint64
	gapSeen bool
}

// ValidateForwardURL 是「收集端地址必须可信」的唯一规则入口：配置校验与
// 运行期构造共用，避免一处放行 http、另一处拒绝的分歧。
func ValidateForwardURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("audit forward: url required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("audit forward: parse url: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("audit forward: url %q must use https (audit records leave the site; plaintext is not acceptable)", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("audit forward: url %q has no host", raw)
	}
	if u.User != nil {
		return fmt.Errorf("audit forward: url %q must not embed credentials; use the secret/env or a client certificate", raw)
	}
	return nil
}

// NewForwarder 构造外发器并加载已有游标。游标文件损坏时返回错误而不是
// 归零重发：把 90 天审计全部重发一遍可能冲垮收集端，也可能造成重复计费。
func NewForwarder(store *Store, o ForwardOptions) (*Forwarder, error) {
	if store == nil {
		return nil, errors.New("audit forward: store required")
	}
	if err := ValidateForwardURL(o.URL); err != nil {
		return nil, err
	}
	if o.CursorPath == "" {
		return nil, errors.New("audit forward: cursor path required")
	}
	if o.Batch <= 0 {
		o.Batch = DefaultForwardBatch
	}
	if o.Batch > MaxForwardBatch {
		o.Batch = MaxForwardBatch
	}
	if o.Interval <= 0 {
		o.Interval = DefaultForwardInterval
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultForwardTimeout
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}

	if err := os.MkdirAll(filepath.Dir(o.CursorPath), 0o700); err != nil {
		return nil, fmt.Errorf("audit forward: create cursor dir: %w", err)
	}
	cursor, err := loadForwardCursor(o.CursorPath)
	if err != nil {
		return nil, err
	}

	cli := o.Client
	if cli == nil {
		cli = &http.Client{Timeout: o.Timeout}
	} else {
		// 不修改调用方传入的 client 本体（它可能被测试或其它路径共享），只在
		// 副本上钉死重定向策略。
		clone := *cli
		cli = &clone
	}
	// 审计记录一旦离开站点就必须走 https——ValidateForwardURL 只约束了初始
	// URL，而 http.Client 默认会跟随最多 10 次重定向：收集端（或能伪造其响应
	// 者）回一个 `302 Location: http://…` 就足以把整批审计记录明文投递出去，
	// 或改投到非配置目标，绕过 https-only 这条不变式。
	//
	// 收集端地址是固定的配置项，重定向只可能是配置错误或中间人，必须显式
	// 失败而不是跟随：失败不推进游标，运维能在指标与日志里看到并修正。
	cli.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		return fmt.Errorf(
			"audit forward: refusing to follow redirect to %q (collector URL is fixed; a redirect can downgrade https to plaintext or re-route records)",
			req.URL.Redacted())
	}
	return &Forwarder{store: store, o: o, cli: cli, cursor: cursor}, nil
}

// Cursor 返回当前已确认投递的最大 Seq。
func (f *Forwarder) Cursor() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cursor
}

// Interval 返回补发周期，供后台循环驱动计时器。热重建后循环每轮重取，因此改周期
// 立即生效。
func (f *Forwarder) Interval() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.o.Interval
}

// State 返回累计状态，供指标与运维诊断。
func (f *Forwarder) State() ForwardState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return ForwardState{Sent: f.sent, Failed: f.failed, LastSeq: f.cursor, Gap: f.gapSeen}
}

// Run 是后台循环：启动先立刻补发一次（重启后尽快追平），之后按 interval。
// ctx 取消即退出；游标已落盘，未发完的记录下次启动继续。
func (f *Forwarder) Run(ctx context.Context) {
	f.flushLogged(ctx)
	t := time.NewTicker(f.o.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.flushLogged(ctx)
		}
	}
}

func (f *Forwarder) flushLogged(ctx context.Context) {
	if _, err := f.Flush(ctx); err != nil && ctx.Err() == nil {
		f.o.Log.Warn("audit_forward_failed", "error", err.Error(), "cursor", f.Cursor())
	}
}

// Flush 同步补发一批（最多 forwardMaxRounds 批），返回本轮成功投递的条数。
// 任何一次 POST 失败都立即停止并返回错误——继续重试只会把后面的记录也卡在
// 同一个故障上，下一轮再从头来更简单。
func (f *Forwarder) Flush(ctx context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	stats := f.store.Stats()
	// 审计目录被换掉/清空后，Seq 会从 1 重新开始；旧游标比链尾还大时
	// 不归零就永远不会再发任何记录。归零重发是唯一诚实的选择（重复由
	// 收集端按 Seq 去重），并在状态里标记 gap。
	if stats.LastSeq < f.cursor {
		f.o.Log.Warn("audit_forward_chain_reset",
			"cursor", f.cursor, "store_last_seq", stats.LastSeq)
		f.cursor = 0
		f.gapSeen = true
	}

	total := 0
	for round := 0; round < forwardMaxRounds; round++ {
		recs, err := f.store.Since(f.cursor, f.o.Batch)
		if err != nil {
			f.failed++
			f.notify()
			return total, err
		}
		if len(recs) == 0 {
			return total, nil
		}
		// Seq 只在单个 Store 内连续；被保留策略淘汰后首个剩余记录会
		// 跳过一段。如实记录空洞，不把「重发从 1001 开始」当成完整。
		if recs[0].Seq > f.cursor+1 {
			if !f.gapSeen {
				f.o.Log.Warn("audit_forward_gap",
					"cursor", f.cursor, "first_available_seq", recs[0].Seq,
					"detail", "records before first_available_seq were evicted before they could be forwarded")
			}
			f.gapSeen = true
		}

		body, err := encodeForwardBatch(recs)
		if err != nil {
			f.failed++
			f.notify()
			return total, err
		}
		first, last := recs[0].Seq, recs[len(recs)-1].Seq
		if err := f.post(ctx, body, first, last); err != nil {
			f.failed++
			f.notify()
			return total, err
		}
		// 先落盘再计成功：POST 已经成功但游标没写进去，崩溃后会重发
		// 这一批（at-least-once），比「以为发了其实没发」安全得多。
		if err := saveForwardCursor(f.o.CursorPath, last); err != nil {
			f.failed++
			f.notify()
			return total, err
		}
		f.cursor = last
		f.sent += uint64(len(recs))
		total += len(recs)
		f.notify()
		if len(recs) < f.o.Batch {
			return total, nil
		}
	}
	return total, nil
}

func (f *Forwarder) notify() {
	if f.o.Observe == nil {
		return
	}
	f.o.Observe(ForwardState{Sent: f.sent, Failed: f.failed, LastSeq: f.cursor, Gap: f.gapSeen})
}

func (f *Forwarder) post(ctx context.Context, body []byte, first, last uint64) error {
	ctx, cancel := context.WithTimeout(ctx, f.o.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.o.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("audit forward: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("X-UIC-Batch", fmt.Sprintf("%d-%d", first, last))
	ts := strconv.FormatInt(f.o.Now().Unix(), 10)
	req.Header.Set("X-UIC-Timestamp", ts)
	if f.o.Secret != "" {
		req.Header.Set("X-UIC-Signature", "sha256="+forwardSignature(f.o.Secret, ts, body))
	}

	resp, err := f.cli.Do(req)
	if err != nil {
		return fmt.Errorf("audit forward: post %s: %w", f.o.URL, err)
	}
	defer resp.Body.Close()
	// 读掉（有限的）响应体，让连接能复用；同时保留一小段用于错误信息。
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("audit forward: collector returned %d: %s",
			resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return nil
}

// forwardSignature 计算 "HMAC-SHA256(secret, timestamp + \n + body)"。
// 收集端必须用同一份 secret 与同一算法验签；时间戳用于限制重放窗口。
func forwardSignature(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("\n"))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// encodeForwardBatch 把记录编码成 NDJSON。直接复用审计段的编码（不含链
// 字段之外的自定义包装），收集端拿到的是与本地文件一致的可复核记录。
func encodeForwardBatch(recs []Record) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for i := range recs {
		if err := enc.Encode(recs[i]); err != nil {
			return nil, fmt.Errorf("audit forward: encode record seq %d: %w", recs[i].Seq, err)
		}
	}
	return buf.Bytes(), nil
}

func loadForwardCursor(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("audit forward: read cursor: %w", err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("audit forward: cursor %q is not a seq number: %w", s, err)
	}
	return n, nil
}

// saveForwardCursor 原子写游标：临时文件 + fsync + rename，掉电不会留下
// 半个数字（例如把 1234 写成 12，导致重发上千条）。
func saveForwardCursor(path string, seq uint64) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".forward-cursor-*")
	if err != nil {
		return fmt.Errorf("audit forward: create cursor temp: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := fmt.Fprintf(tmp, "%d\n", seq); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	return nil
}
