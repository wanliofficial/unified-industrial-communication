// Package audit 是「谁在何时对什么做了什么」的追加日志。
//
// 它与 history 是两类东西，尽管形状相似（都是 NDJSON 分段）：
//
//   - history 是**有损缓存**：写不进去就丢最新、放不下就淘汰最旧，丢一条
//     只影响一张趋势图；
//   - audit 是**证据**：必须能回答「上周三谁把 setpoint 改成了 120」，
//     因此每条记录带序号与前一条的哈希，形成可校验的链。篡改或误删中间
//     某条，Verify 会指出来。
//
// 但审计同样必须有界。无界日志最终会写满边缘设备的磁盘，而写满之后网关
// 连采集都跑不动——那时运维第一件事就是关掉审计。因此这里采用与 history
// 相同的保留策略：整段淘汰、保留期到期删除，并把淘汰事实记进 Stats。
//
// 边界（写进文档，避免被当成 SIEM 用）：
//   - 不提供实时转发（需要的话由 Outbox/Webhook 做，那是投递不是存储）；
//   - 不支持按字段建索引，查询是「扫重叠段 + 过滤」，由 maxBytes 保证上界；
//   - 哈希链防的是「事后悄悄改动」：**未配链密钥**时只防意外损坏与朴素篡改，
//     有磁盘写权限者可整条重算；**配了 ChainKey**（HMAC-SHA256）后，没有密钥
//     就伪造不出合法链。删尾由尾部锚点（audit.anchor.json，配密钥时带 MAC）
//     兜住；「删头」与「记录+锚点一起回滚到某历史真实状态」的截断/回滚攻击
//     本地仍不可检测——只能靠站外集中审计的 Seq 游标兜底。
package audit

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// DefaultSegmentBytes 决定单段上限。审计量远小于采集量（一次写入一条），
	// 8MB 约等于 5 万条记录，够一个中型站点写几个月。
	DefaultSegmentBytes int64 = 8 << 20
	// DefaultMaxBytes 是审计目录默认上限。
	DefaultMaxBytes int64 = 64 << 20
	// DefaultMaxAge 是默认保留期。等保/审计通常要求 6 个月，但边缘设备
	// 磁盘有限，默认取 90 天并要求部署方按合规要求调大。
	DefaultMaxAge = 90 * 24 * time.Hour
	// DefaultLimit 是单次查询默认返回条数。
	DefaultLimit = 100
	// MaxLimit 是单次查询上限，防止一次拉爆内存。
	MaxLimit = 5000
	// maxScanRecords 是单次查询最多扫描的记录数。记录再多也会被 maxBytes
	// 挡住，这里只是兜底，避免配置被改坏时把进程拖死。
	maxScanRecords = 1 << 20
)

// 链哈希算法标识（写进 Record.Alg）。
const (
	// AlgSHA256 是无密钥 SHA-256（历史默认）。只能防意外损坏与朴素篡改：
	// 有写权限者可以整条重算。
	AlgSHA256 = "sha256"
	// AlgHMAC 是带密钥的 HMAC-SHA256。没有密钥就无法为篡改内容重算出
	// 合法 Hash，也无法伪造锚点。
	AlgHMAC = "hmac-sha256:v1"
)

// anchorName 是锚点文件名。它记录「最新一条记录的 seq+hash（+MAC）」，用来
// 发现「把尾部记录整段删掉」这类哈希链自身看不见的删除（链只校验已有记录之间
// 的连续性，删尾后剩下的仍是一条自洽的链）。文件不以 .ndjson 结尾，故不参与
// segment 扫描。
const anchorName = "audit.anchor.json"

// Result 取值。三态而不是布尔：运维要能一眼区分「被拒绝」与「执行失败」——
// 前者是权限问题，后者要去查设备。
const (
	ResultOK     = "ok"
	ResultDenied = "denied"
	ResultError  = "error"
)

// ErrClosed 表示 Store 已关闭。
var ErrClosed = errors.New("audit: store is closed")

// ErrInvalidQuery 表示查询参数不合法。
var ErrInvalidQuery = errors.New("audit: invalid query")

// Record 是一条审计记录。
//
// Detail 只存字符串：哈希链要对记录做规范化编码，允许任意 JSON 类型就得
// 处理浮点格式化、map 顺序等一堆不稳定因素。审计的字段本来就该是「可读的
// 事实」而不是嵌套结构。
type Record struct {
	Seq       uint64            `json:"seq"`
	Time      time.Time         `json:"time"`
	User      string            `json:"user"`
	Role      string            `json:"role"`
	Action    string            `json:"action"`
	Target    string            `json:"target,omitempty"`
	Result    string            `json:"result"`
	Code      string            `json:"code,omitempty"`
	Message   string            `json:"message,omitempty"`
	Remote    string            `json:"remote,omitempty"`
	RequestID string            `json:"requestId,omitempty"`
	Detail    map[string]string `json:"detail,omitempty"`
	Prev      string            `json:"prev,omitempty"`
	Hash      string            `json:"hash,omitempty"`
	// Alg 声明 Hash 用的算法。空或 "sha256" 是无密钥 SHA-256（历史格式，
	// 只能防意外损坏与朴素篡改）；"hmac-sha256:v1" 是带密钥的 HMAC-SHA256
	// （掌握审计目录写权限但没有密钥的攻击者无法重算出合法链）。
	//
	// 逐条声明而不是全局开关，是为了让「先无密钥、后配密钥」的存量审计仍
	// 可逐条校验：新旧记录各自的 Alg 都写着，链的 Prev 继续按值相连。
	Alg string `json:"alg,omitempty"`
}

// Options 是 Open 的参数。零值字段使用默认值。
type Options struct {
	Dir          string
	MaxBytes     int64
	MaxAge       time.Duration
	SegmentBytes int64
	// ChainKey 是哈希链的 MAC 密钥。非空时新记录用 HMAC-SHA256
	// （Alg="hmac-sha256:v1"），并给锚点文件加 MAC。
	//
	// 为什么需要它：无密钥的 SHA-256 链，掌握审计目录写权限的攻击者可以把
	// 改过的记录**重算整条链**，Verify 照样通过。带密钥后，不知道密钥就无法
	// 为篡改内容重算出合法 Hash/MAC——这是「审计记录保护」从「防意外」升级到
	// 「防有写权限的本地攻击者伪造」的关键一步。
	//
	// 密钥必须来自环境变量/密钥管理系统，不得写进配置文件（配置文件会随快照
	// 与备份扩散）。为空时保持既有行为并告警。
	ChainKey []byte
	// Log 只用于报告淘汰与写入失败。审计写失败不允许回滚业务动作，
	// 但必须在日志与指标里留下痕迹。
	Log *slog.Logger
	// Now 注入时钟（测试用）。
	Now func() time.Time
}

// Stats 是审计日志的水位。
type Stats struct {
	Records     uint64    `json:"records"`
	Bytes       int64     `json:"bytes"`
	MaxBytes    int64     `json:"maxBytes"`
	Segments    int       `json:"segments"`
	Oldest      time.Time `json:"oldest,omitempty"`
	Newest      time.Time `json:"newest,omitempty"`
	Appended    uint64    `json:"appended"`
	Evicted     uint64    `json:"evicted"`
	WriteErrors uint64    `json:"writeErrors"`
	LastSeq     uint64    `json:"lastSeq"`
}

// Filter 是一次查询。
type Filter struct {
	From   time.Time
	To     time.Time
	User   string
	Role   string
	Action string
	Result string
	Q      string
	Limit  int
	Cursor string
}

// Result 是查询结果。Items 按时间倒序（最新在前）。
//
// Total 是「本次扫描范围内命中的条数」，不一定是全库命中数：查询为了
// 「最近 100 条不必读完 90 天日志」会在凑够一页后停止。Scanned 说明这次
// 到底扫了多少条，让调用方能判断 Total 的可信度。
type Result struct {
	Items      []Record `json:"items"`
	NextCursor string   `json:"nextCursor,omitempty"`
	Total      int      `json:"total"`
	Scanned    int      `json:"scanned"`
}

// VerifyResult 是哈希链校验结果。
type VerifyResult struct {
	Checked int  `json:"checked"`
	OK      bool `json:"ok"`
	// Keyed 是本次校验中带 MAC 的记录条数，Unkeyed 是无密钥记录的条数。
	// 诚实披露「有多少记录仍只有无密钥保护」——这一段的防伪造强度取决于它。
	Keyed    int    `json:"keyed"`
	Unkeyed  int    `json:"unkeyed"`
	BrokenAt uint64 `json:"brokenAt,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type segment struct {
	path  string
	start time.Time
	size  int64
	// records 是这段里完整的记录条数。Stats 的 Records 要跨重启仍然准确，
	// 就不能只靠「本进程 Append 了几次」；淘汰整段时也要能把这部分减掉。
	records uint64
	// firstSeq/lastSeq 是段内首尾记录的序号（0 表示空段或无法解析）。
	// 外发游标按 Seq 推进，有了这两个界就能跳过「整段都已在游标之前」的
	// 文件，避免每来一条新记录就重读 64MB 历史。
	firstSeq uint64
	lastSeq  uint64
	f        *os.File
	w        *bufio.Writer
}

func (s *segment) close() error {
	var first error
	if s.w != nil {
		if err := s.w.Flush(); err != nil {
			first = err
		}
	}
	if s.f != nil {
		if err := s.f.Sync(); err != nil && first == nil {
			first = err
		}
		if err := s.f.Close(); err != nil && first == nil {
			first = err
		}
	}
	s.w, s.f = nil, nil
	return first
}

// Store 是一份有界审计日志。所有方法并发安全。
type Store struct {
	mu           sync.Mutex
	dir          string
	maxBytes     int64
	segmentBytes int64
	maxAge       time.Duration
	now          func() time.Time
	log          *slog.Logger

	segs     []*segment // 按 start 升序
	active   *segment
	bytes    int64
	seq      uint64
	lastHash string
	count    uint64
	// chainKey 非空时新记录用 HMAC-SHA256；anchorPath 是锚点文件位置。
	chainKey   []byte
	anchorPath string
	// headSeq/headHash 是「本存储合法保留的第一条记录」的 seq 与哈希，写进
	// 锚点的头部字段。保留策略淘汰段时推进；重启时以锚点为准（见 initHead）。
	headSeq  uint64
	headHash string

	appended    uint64
	evicted     uint64
	writeErrors uint64
	closed      bool
}

// Open 打开（或创建）审计目录，并恢复哈希链的尾状态。
func Open(o Options) (*Store, error) {
	if strings.TrimSpace(o.Dir) == "" {
		return nil, errors.New("audit: dir is required")
	}
	if o.SegmentBytes <= 0 {
		o.SegmentBytes = DefaultSegmentBytes
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxAge <= 0 {
		o.MaxAge = DefaultMaxAge
	}
	if o.SegmentBytes > o.MaxBytes {
		o.SegmentBytes = o.MaxBytes
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	// 0o700：审计段文件本身是 0o600，但目录若 0o755 会让同机其它用户能列出
	// 全部审计文件名与元数据（谁在何时做了多少操作），对「审计记录保护」而言
	// 是不必要的暴露。目录只由本进程使用，收紧到 0o700 不影响功能（跨机收集走
	// storage.audit.forward 的 HTTPS 通道，不是共享目录）。
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("audit: create dir: %w", err)
	}
	s := &Store{
		dir: o.Dir, maxBytes: o.MaxBytes, segmentBytes: o.SegmentBytes,
		maxAge: o.MaxAge, now: o.Now, log: o.Log,
		chainKey:   append([]byte(nil), o.ChainKey...),
		anchorPath: filepath.Join(o.Dir, anchorName),
	}
	if len(s.chainKey) > 0 {
		s.log.Info("audit_chain_keyed", "alg", AlgHMAC,
			"detail", "审计链使用 HMAC-SHA256：本地无密钥者无法伪造合法链")
	} else {
		s.log.Warn("audit_chain_unkeyed",
			"detail", "未提供审计链密钥（UIC_AUDIT_CHAIN_KEY）：哈希链可被有写权限者整条重算，只有站外审计能兜底伪造/删除")
	}
	if err := s.scan(); err != nil {
		return nil, err
	}
	if err := s.resumeChain(); err != nil {
		return nil, err
	}
	s.initHead()
	if err := s.openActive(); err != nil {
		return nil, err
	}
	s.enforceLocked()
	return s, nil
}

// initHead 决定「本存储合法保留的第一条」应当是哪一条，写入 s.headSeq/headHash。
//
// 优先信任锚点里的头部字段（v2）：如果现存首条比它新，说明头部记录被删了。
// 此时**绝不能**用现存首条自愈——正常写入会把锚点改写一遍，等于替攻击者抹掉
// 证据；保留旧头，让 Verify 持续报「head records deleted or rewritten」直到运维
// 介入（这与尾部锚点被抓后的行为一致）。
//
// 只有在没有可用的头部锚点时（首次部署、从 v1 升级、全部记录已被合法淘汰），
// 才采纳现存首条作为基准。
func (s *Store) initHead() {
	anc, ok, err := readAnchor(s.anchorPath)
	if err != nil {
		// 锚点损坏不让存储打不开：Verify 会把解码错误如实报出来，这里的职责
		// 只是别把「读不出来」变成「整个审计不可用」。
		s.log.Warn("audit_anchor_read_failed", "path", s.anchorPath, "error", err.Error())
	}
	if ok && anc.V >= anchorV && anc.HeadSeq > 0 {
		s.headSeq, s.headHash = anc.HeadSeq, anc.HeadHash
		rec, hasRec := s.firstRetained()
		switch {
		case !hasRec:
			s.log.Error("audit_head_missing",
				"expect_seq", anc.HeadSeq,
				"detail", "锚点记录的头部记录全部不存在：审计段被删除（或整体回滚），Verify 将持续失败")
		case rec.Seq != s.headSeq || rec.Hash != s.headHash:
			s.log.Error("audit_head_mismatch",
				"expect_seq", anc.HeadSeq, "actual_seq", rec.Seq,
				"detail", "现存首条与锚点记录的头部不一致：最旧的审计段被删除或被改写（Verify 将持续失败）")
		}
		return
	}
	if rec, ok := s.firstRetained(); ok {
		s.headSeq, s.headHash = rec.Seq, rec.Hash
	}
}

// firstRetained 取当前现存的第一条记录。段按起点升序，故取第一段的头。
func (s *Store) firstRetained() (Record, bool) {
	for _, seg := range s.segs {
		if rec, ok := firstRecord(seg.path); ok {
			return rec, true
		}
	}
	return Record{}, false
}

// scan 读取目录里已有的段。首行取起点，大小取文件信息，记录条数则要读
// 整段——Stats 的 Records 在重启后必须仍然准确，否则「审计还在工作吗」
// 这个最常被问的问题会在每次重启后给出 0。
func (s *Store) scan() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("audit: read dir: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "audit-") || !strings.HasSuffix(name, ".ndjson") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(s.dir, name)
		seg := &segment{path: path, size: info.Size(), start: info.ModTime().UTC()}
		if t, ok := firstRecordTime(path); ok {
			seg.start = t
		}
		seg.firstSeq = firstRecordSeq(path)
		if r, ok := lastRecord(path, info.Size()); ok {
			seg.lastSeq = r.Seq
		}
		seg.records = countRecords(path)
		s.segs = append(s.segs, seg)
		s.bytes += info.Size()
		s.count += seg.records
	}
	sort.Slice(s.segs, func(i, j int) bool {
		if s.segs[i].start.Equal(s.segs[j].start) {
			return s.segs[i].path < s.segs[j].path
		}
		return s.segs[i].start.Before(s.segs[j].start)
	})
	return nil
}

// resumeChain 从最后一段的尾部取回 seq 与 hash，让重启后链能接上。
//
// 尾部可能因为掉电留下半行：从后往前找第一条能解析的记录。找不到就用
// 空链起点（seq=0）——这意味着链从这里重新开始，Verify 会把之前的段
// 视为「没有可校验的链」，而不是伪造一个连不上的 Prev。
func (s *Store) resumeChain() error {
	if len(s.segs) == 0 {
		return nil
	}
	last := s.segs[len(s.segs)-1]
	rec, ok := lastRecord(last.path, last.size)
	if !ok {
		s.log.Warn("audit_chain_head_missing", "path", last.path)
		return nil
	}
	s.seq = rec.Seq
	s.lastHash = rec.Hash
	return nil
}

// countRecords 数一段里完整的记录行（以 '\n' 结尾且非空）。
//
// 末尾可能因为掉电留下半行：它不会被计入——那条记录没有成功返回给调用方，
// 也不该出现在水位里。
func countRecords(path string) uint64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 256<<10)
	var n uint64
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 1 && line[len(line)-1] == '\n' && len(bytes.TrimSpace(line)) > 0 {
			n++
		}
		if err != nil {
			return n
		}
	}
}

// firstRecordSeq 取一段的首条完整记录的 Seq（0 表示读不到/空段）。
func firstRecordSeq(path string) uint64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	line, err := br.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return 0
	}
	rec, err := decodeRecord(line)
	if err != nil {
		return 0
	}
	return rec.Seq
}

// firstRecord 取一段里第一条完整记录。与 firstRecordSeq 的区别是它返回整条
// 记录（头部锚定需要 hash，不只需要 seq）。最多试探 4 行：掉电可能留下半行
// 或空行，只读一行就放弃会把「段里有记录」误判成空段。
func firstRecord(path string) (Record, bool) {
	f, err := os.Open(path)
	if err != nil {
		return Record{}, false
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	for i := 0; i < 4; i++ {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if rec, derr := decodeRecord(line); derr == nil {
				return rec, true
			}
		}
		if err != nil {
			return Record{}, false
		}
	}
	return Record{}, false
}

func firstRecordTime(path string) (time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	for i := 0; i < 4; i++ {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if rec, derr := decodeRecord(line); derr == nil {
				return rec.Time, true
			}
		}
		if err != nil {
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}

func lastRecord(path string, size int64) (Record, bool) {
	f, err := os.Open(path)
	if err != nil {
		return Record{}, false
	}
	defer f.Close()
	const tail = 64 << 10
	off := size - tail
	if off < 0 {
		off = 0
	}
	buf := make([]byte, size-off)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return Record{}, false
	}
	lines := bytes.Split(buf, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		if len(lines[i]) == 0 {
			continue
		}
		if rec, derr := decodeRecord(lines[i]); derr == nil {
			return rec, true
		}
	}
	return Record{}, false
}

func endsWithNewline(path string, size int64) (bool, error) {
	if size <= 0 {
		return true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var b [1]byte
	if _, err := f.ReadAt(b[:], size-1); err != nil {
		return false, err
	}
	return b[0] == '\n', nil
}

// openActive 打开最后一个段继续追加。与 history 同样的规则：尾部不完整
// 就换新段，绝不把新记录拼进那条永远解析不了的行里。
func (s *Store) openActive() error {
	if n := len(s.segs); n > 0 {
		last := s.segs[n-1]
		ok, err := endsWithNewline(last.path, last.size)
		if err != nil {
			s.log.Warn("audit_segment_probe_failed", "path", last.path, "error", err.Error())
		}
		if !ok {
			s.log.Warn("audit_segment_torn_tail", "path", last.path)
		} else if last.size < s.segmentBytes*3/4 {
			f, err := os.OpenFile(last.path, os.O_WRONLY|os.O_APPEND, 0o644)
			if err == nil {
				last.f = f
				last.w = bufio.NewWriterSize(f, 32<<10)
				s.active = last
				return nil
			}
			s.log.Warn("audit_segment_open_failed", "path", last.path, "error", err.Error())
		}
	}
	return s.createSegmentLocked()
}

func (s *Store) createSegmentLocked() error {
	now := s.now().UTC()
	for i := 0; i < 100; i++ {
		path := filepath.Join(s.dir, fmt.Sprintf("audit-%020d.ndjson", now.UnixNano()+int64(i)))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("audit: create segment: %w", err)
		}
		// 0600：审计里有操作人标识与配置片段，不该让同机其他用户读。
		seg := &segment{path: path, f: f, w: bufio.NewWriterSize(f, 32<<10), start: now}
		s.segs = append(s.segs, seg)
		s.active = seg
		return nil
	}
	return errors.New("audit: cannot allocate a unique segment name")
}

// 审计记录单字段上界（存储层兜底）。这些字段大多来自客户端——点位名、命令
// 参数、确认人、请求 ID、远程地址、被吊销用户等——仅受请求体上限（默认 4MB）
// 约束。一条数 MB 的记录会挤占真实审计的保留窗口（等保「审计记录保护」的
// 可用性面）并放大内存；命令的 params 还可能是数万个键，逐项成 Detail 条目。
// 因此在存储层唯一写入口 Append 统一截断：无论哪个调用方（点位写、命令、报警
// 确认、会话吊销……）漏了界，审计库本身都不会被一条超大记录撑爆。
//
// 取值按「字段语义够用即可」：标识类（user/role/action/code/requestId/remote）
// 都远小于 256；target/message 留 1KB 给人读；Detail 每条键值 128/512、条目数
// 64（正常审计 Detail 只有个位数条目）。
const (
	maxAuditUserLen      = 256
	maxAuditRoleLen      = 64
	maxAuditActionLen    = 128
	maxAuditTargetLen    = 1024
	maxAuditResultLen    = 32
	maxAuditCodeLen      = 128
	maxAuditMessageLen   = 1024
	maxAuditRemoteLen    = 256
	maxAuditRequestIDLen = 256
	maxAuditDetailKeyLen = 128
	maxAuditDetailValLen = 512
	maxAuditDetailCount  = 64
)

// auditTruncMark 是字段被截断时追加的标记；detailTruncatedKey 记录被丢弃的
// Detail 条目数。
const (
	auditTruncMark     = "…(truncated)"
	detailTruncatedKey = "detail_truncated"
)

// truncateField 把 s 按 rune 边界截到至多 max 字节并加截断标记。按 rune 边界
// 是硬要求：审计链的 Hash 用原文计算，而 json.Marshal 会把非法 UTF-8 替换成
// U+FFFD；若截断劈开多字节字符，存盘内容与哈希原文不一致，Verify 会误判断链。
func truncateField(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + auditTruncMark
}

// boundRecord 把一条记录的各字符串字段截到上界，并把 Detail 的条目数与键值
// 都钉住。Detail 的条目数超出上界时，按键排序保留前 maxAuditDetailCount 条
// （排序后取前 N 是确定性的，保证同一条输入每次得到相同记录、哈希稳定），
// 其余丢弃并用 detail_truncated 计数标注。
func boundRecord(r Record) Record {
	r.User = truncateField(r.User, maxAuditUserLen)
	r.Role = truncateField(r.Role, maxAuditRoleLen)
	r.Action = truncateField(r.Action, maxAuditActionLen)
	r.Target = truncateField(r.Target, maxAuditTargetLen)
	r.Result = truncateField(r.Result, maxAuditResultLen)
	r.Code = truncateField(r.Code, maxAuditCodeLen)
	r.Message = truncateField(r.Message, maxAuditMessageLen)
	r.Remote = truncateField(r.Remote, maxAuditRemoteLen)
	r.RequestID = truncateField(r.RequestID, maxAuditRequestIDLen)
	if r.Detail == nil {
		return r
	}
	bounded := make(map[string]string, len(r.Detail)+1)
	if len(r.Detail) > maxAuditDetailCount {
		keys := make([]string, 0, len(r.Detail))
		for k := range r.Detail {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		dropped := len(keys) - maxAuditDetailCount
		for _, k := range keys[:maxAuditDetailCount] {
			bounded[truncateField(k, maxAuditDetailKeyLen)] = truncateField(r.Detail[k], maxAuditDetailValLen)
		}
		bounded[detailTruncatedKey] = strconv.Itoa(dropped)
	} else {
		for k, v := range r.Detail {
			bounded[truncateField(k, maxAuditDetailKeyLen)] = truncateField(v, maxAuditDetailValLen)
		}
	}
	r.Detail = bounded
	return r
}

// Append 追加一条记录并返回补齐了 Seq/Prev/Hash 的副本。
//
// 写入后立刻 Flush：审计记录必须在上层返回响应之前到达内核，否则「客户端
// 收到 200，审计里没有」这类缺口会让事后复盘直接失真。
func (s *Store) Append(r Record) (Record, error) {
	if r.Result == "" {
		r.Result = ResultOK
	}
	// 存储层兜底：把这条记录的各字符串字段（大多来自客户端，仅受请求体上限
	// 约束）与 Detail 的规模钉在上界内，再算哈希、落盘。见 boundRecord 的说明。
	r = boundRecord(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return r, ErrClosed
	}
	if r.Time.IsZero() {
		r.Time = s.now()
	}
	r.Time = r.Time.UTC()
	r.Seq = s.seq + 1
	r.Prev = s.lastHash
	// 配了密钥就用 HMAC；否则保持历史的无密钥 SHA-256（并已在 Open 里告警）。
	r.Alg = ""
	if len(s.chainKey) > 0 {
		r.Alg = AlgHMAC
	}
	r.Hash = chainDigest(r, s.chainKey)

	line, err := encodeRecord(r)
	if err != nil {
		s.writeErrors++
		return r, err
	}
	if s.active == nil {
		if err := s.createSegmentLocked(); err != nil {
			s.writeErrors++
			return r, err
		}
	}
	if s.active.size > 0 && s.active.size+int64(len(line)) > s.segmentBytes {
		if err := s.rotateLocked(); err != nil {
			s.writeErrors++
			return r, err
		}
	}
	n, err := s.active.w.Write(line)
	if err != nil {
		s.writeErrors++
		return r, err
	}
	if err := s.active.w.Flush(); err != nil {
		s.writeErrors++
		return r, err
	}
	s.active.size += int64(n)
	s.active.records++
	if s.active.firstSeq == 0 {
		s.active.firstSeq = r.Seq
	}
	s.active.lastSeq = r.Seq
	s.bytes += int64(n)
	s.seq = r.Seq
	s.lastHash = r.Hash
	s.count++
	s.appended++
	// 头部锚定：本存储的第一条记录就是「合法保留的头部」。只在当前没有头部时
	// 设置——若头部已经存在（重启后从锚点恢复、或发现删头后保留的旧头），
	// 绝不用新记录覆盖它，否则删头证据会在下一次写入时被抹掉。
	//
	// 头部为 0 有两种来源：全新库，或「全部记录被淘汰/首段已损坏」后重新开始。
	// 后者不能直接拿本次记录当头部——它前面可能还有能解析的记录，把最新一条
	// 记成「合法头部」会让 Verify 把那些更早的记录误判成「头部被改写」。
	if s.headSeq == 0 {
		if first, ok := s.firstRetained(); ok {
			s.headSeq, s.headHash = first.Seq, first.Hash
		} else {
			s.headSeq, s.headHash = r.Seq, r.Hash
		}
	}
	// 锚点：把「最新一条」的 seq/hash（配了密钥时再加 MAC）写到独立文件。
	// 逐条写是为了让「删尾」在 Verify 里立刻暴露——锚点比链尾超前或对不上
	// 任何一条现存记录，就说明尾部记录被删了。写失败只告警不失败（记录已经
	// 落盘，把 Append 判失败会让业务以为没记上），但要计入 writeErrors。
	if err := s.writeAnchorLocked(r); err != nil {
		s.writeErrors++
		s.log.Warn("audit_anchor_write_failed", "path", s.anchorPath, "error", err.Error())
	}
	s.enforceLocked()
	return r, nil
}

func (s *Store) rotateLocked() error {
	if s.active != nil {
		if err := s.active.close(); err != nil {
			s.log.Warn("audit_segment_close_failed", "path", s.active.path, "error", err.Error())
		}
		s.active = nil
	}
	return s.createSegmentLocked()
}

// enforceLocked 执行保留策略：先按年龄删整段，再按总字节数删最旧的段。
// 永远保留至少一段，否则「刚写的记录立刻被自己删掉」。
func (s *Store) enforceLocked() {
	before := s.evicted
	if s.maxAge > 0 {
		cut := s.now().UTC().Add(-s.maxAge)
		for len(s.segs) > 1 {
			seg := s.segs[0]
			if seg == s.active || !seg.start.Before(cut) {
				break
			}
			s.dropLocked(seg)
		}
	}
	for len(s.segs) > 1 && s.bytes > s.maxBytes {
		seg := s.segs[0]
		if seg == s.active {
			break
		}
		s.dropLocked(seg)
	}
	// 头部变了（淘汰了段）就必须把新头写进锚点：否则重启时锚点里的旧头会让
	// 一次合法的保留淘汰看起来像「删头」。写失败只告警：记录没有因此丢失，
	// 但下一次 Verify 会如实报不一致（宁可报可疑，也不假装完整）。
	//
	// 尾部沿用内存状态；若内存尾部不可信（resumeChain 因掉电截断把 seq 归零），
	// 则**保留锚点里已有的尾部**、只推进头部。绝不在这里「猜」一个尾部：
	// 把锚点改指向最后一个能解析的记录，会把一次真实的尾部截断洗白成正常。
	if s.evicted != before {
		seq, hash := s.seq, s.lastHash
		if seq == 0 {
			if anc, ok, err := readAnchor(s.anchorPath); err == nil && ok {
				seq, hash = anc.Seq, anc.Hash
			}
		}
		if seq > 0 {
			if err := s.writeAnchorStateLocked(seq, hash); err != nil {
				s.writeErrors++
				s.log.Warn("audit_anchor_write_failed", "path", s.anchorPath, "error", err.Error())
			}
		}
	}
}

func (s *Store) dropLocked(seg *segment) {
	if err := os.Remove(seg.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warn("audit_segment_remove_failed", "path", seg.path, "error", err.Error())
		return
	}
	if seg.size > 0 {
		s.bytes -= seg.size
		if s.bytes < 0 {
			s.bytes = 0
		}
	}
	// Records 必须跟着整段淘汰一起减少，否则它只是「本进程写过多少条」，
	// 在长期运行的网关上会一路涨到与磁盘内容无关的数字。
	if seg.records >= s.count {
		s.count = 0
	} else {
		s.count -= seg.records
	}
	for i, x := range s.segs {
		if x == seg {
			s.segs = append(s.segs[:i], s.segs[i+1:]...)
			break
		}
	}
	s.evicted++
	// 头部锚定跟着实际首条走：淘汰之后「合法保留的第一条」就是新首段的头。
	// 取不到（空段）就把头部归零，Verify 此时以尾部锚点为准。
	s.headSeq, s.headHash = 0, ""
	if len(s.segs) > 0 {
		if rec, ok := firstRecord(s.segs[0].path); ok {
			s.headSeq, s.headHash = rec.Seq, rec.Hash
		}
	}
}

// Query 执行一次查询。Items 按时间倒序返回，游标是不透明的偏移量。
// Since 返回 Seq 严格大于 after 的最多 limit 条记录，按 Seq 升序。
//
// 这是审计外发（集中审计）的读口：Seq 在单个 Store 内单调递增且跨重启延续，
// 因此可以直接当游标；记录被保留策略淘汰后可能出现空洞，调用方据首条记录的
// Seq 是否等于 after+1 判断「中间丢了一段」并如实告警。
//
// 与 Query 的倒序分页不同，这里必须正序——外发方按写入顺序投递，倒序会让
// 游标语义变成「已发送的最大 Seq」，反而更简单，但重放顺序与事故时间线相反，
// 排障时最难受。
func (s *Store) Since(after uint64, limit int) ([]Record, error) {
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}
	s.mu.Lock()
	segs := append([]*segment(nil), s.segs...)
	last := s.seq
	s.mu.Unlock()
	if after >= last {
		return nil, nil
	}

	out := make([]Record, 0, limit)
	for _, seg := range segs {
		// lastSeq 为 0 说明空段或旧段解析失败：保守读取，不跳过。
		if seg.lastSeq != 0 && seg.lastSeq <= after {
			continue
		}
		recs, err := readSegment(seg.path, seg.size)
		if err != nil {
			return out, fmt.Errorf("audit: read segment %s: %w", seg.path, err)
		}
		for _, r := range recs {
			if r.Seq <= after {
				continue
			}
			out = append(out, r)
			if len(out) >= limit {
				return out, nil
			}
		}
	}
	return out, nil
}

func (s *Store) Query(f Filter) (Result, error) {
	if f.Limit <= 0 {
		f.Limit = DefaultLimit
	}
	if f.Limit > MaxLimit {
		f.Limit = MaxLimit
	}
	if !f.From.IsZero() && !f.To.IsZero() && f.To.Before(f.From) {
		return Result{}, fmt.Errorf("%w: to is before from", ErrInvalidQuery)
	}
	offset, err := decodeCursor(f.Cursor)
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	segs := append([]*segment(nil), s.segs...)
	s.mu.Unlock()

	// 多取一条用来判断「还有没有下一页」，否则最后一页会凭空多出一个游标。
	need := offset + f.Limit + 1
	matches := make([]Record, 0, 128)
	scanned := 0
scan:
	for i := len(segs) - 1; i >= 0 && len(matches) < need; i-- {
		seg := segs[i]
		recs, err := readSegment(seg.path, seg.size)
		if err != nil {
			return Result{}, fmt.Errorf("audit: read segment %s: %w", seg.path, err)
		}
		// 段内按时间升序，倒着扫能让最新的记录最先命中，命中够了就停——
		// 查询「最近 100 条」不必读完 90 天的日志。
		for j := len(recs) - 1; j >= 0; j-- {
			scanned++
			if scanned > maxScanRecords {
				break scan
			}
			if !match(recs[j], f) {
				continue
			}
			matches = append(matches, recs[j])
			if len(matches) >= need {
				break
			}
		}
	}

	// matches 已经是「全局倒序」：段从新到旧、段内从后到前。
	// 多取的那一条只用于判断还有没有下一页，不返回给调用方。
	total := len(matches)
	if total > offset+f.Limit {
		total = offset + f.Limit
	}
	res := Result{Total: total, Scanned: scanned}
	if offset >= len(matches) {
		return res, nil
	}
	end := offset + f.Limit
	if end > len(matches) {
		end = len(matches)
	}
	res.Items = matches[offset:end]
	if len(matches) > end {
		res.NextCursor = encodeCursor(end)
	}
	return res, nil
}

func match(r Record, f Filter) bool {
	if !f.From.IsZero() && r.Time.Before(f.From) {
		return false
	}
	if !f.To.IsZero() && r.Time.After(f.To) {
		return false
	}
	if f.User != "" && !strings.EqualFold(r.User, f.User) {
		return false
	}
	if f.Role != "" && !strings.EqualFold(r.Role, f.Role) {
		return false
	}
	if f.Action != "" && !strings.EqualFold(r.Action, f.Action) {
		return false
	}
	if f.Result != "" && !strings.EqualFold(r.Result, f.Result) {
		return false
	}
	if f.Q != "" {
		q := strings.ToLower(f.Q)
		// Code 也必须可搜：运维排查时手里往往只有一个错误码
		// （auth.forbidden、point.not_writable），而不是用户名。
		hit := strings.Contains(strings.ToLower(r.User), q) ||
			strings.Contains(strings.ToLower(r.Action), q) ||
			strings.Contains(strings.ToLower(r.Target), q) ||
			strings.Contains(strings.ToLower(r.Message), q) ||
			strings.Contains(strings.ToLower(r.Code), q)
		if !hit {
			return false
		}
	}
	return true
}

// Verify 逐条重算哈希链，并核对锚点。它读全部段，因此不建议放进高频调用路径
// （由 /api/v1/audit/verify 手动触发，或诊断包里跑一次）。
//
// 校验规则（fail-closed）：
//   - 序号连续、Prev 指向前一条的 Hash；
//   - 每条按自己的 Alg 重算：无密钥记录用 SHA-256，带 MAC 记录用 HMAC-SHA256；
//     带 MAC 记录在本进程没有密钥时**无法校验**，直接判失败（绝不假装通过）；
//   - 锚点存在时，锚点 seq 必须存在且 hash 一致（发现删尾）；锚点带 MAC 时必须
//     校验通过（发现伪造）；链里有带 MAC 的记录却没有锚点 → 判失败（锚点被删）；
//   - 锚点带 MAC 且记录了头部（v2）时，现存首条的 seq/hash 必须与头部一致
//     （发现删头——否则剩下的仍是一条自洽的链）。
func (s *Store) Verify() (VerifyResult, error) {
	s.mu.Lock()
	segs := append([]*segment(nil), s.segs...)
	key := append([]byte(nil), s.chainKey...)
	anchorPath := s.anchorPath
	s.mu.Unlock()

	anc, anchOK, err := readAnchor(anchorPath)
	if err != nil {
		return VerifyResult{OK: false, Reason: err.Error()}, nil
	}

	res := VerifyResult{OK: true}
	var prevHash string
	var prevSeq uint64
	var maxSeq uint64
	var firstSeq uint64
	var firstHash string
	anchorSeen := false
	first := true
	fail := func(seq uint64, reason string) (VerifyResult, error) {
		res.OK = false
		res.BrokenAt = seq
		res.Reason = reason
		return res, nil
	}
	for _, seg := range segs {
		recs, err := readSegment(seg.path, seg.size)
		if err != nil {
			return res, fmt.Errorf("audit: read segment %s: %w", seg.path, err)
		}
		for _, rec := range recs {
			res.Checked++
			// 算法分派：带 MAC 记录在没有密钥时不可校验——这是「无法证明完整」
			// 而不是「完整」，必须失败而不是放行。
			keyed := rec.Alg == AlgHMAC
			if keyed && len(key) == 0 {
				return fail(rec.Seq,
					"record is HMAC-chained but no chain key is configured (UIC_AUDIT_CHAIN_KEY): cannot verify integrity")
			}
			if rec.Alg != "" && rec.Alg != AlgSHA256 && rec.Alg != AlgHMAC {
				return fail(rec.Seq, "unknown chain algorithm "+strconv.Quote(rec.Alg))
			}
			// 链的起点：seq 必须为 1，或（被淘汰过时）Prev 为空但 seq>1。
			// 首条不做 Prev 校验是必要的（合法淘汰后它指向已删记录），但
			// 「起点是哪一条」不能由现存文件自己说了算——那正是删头攻击
			// 要制造的假象。头部锚点负责钉住它（见锚点核对）。
			if first {
				first = false
				firstSeq, firstHash = rec.Seq, rec.Hash
			} else {
				if rec.Seq != prevSeq+1 {
					return fail(rec.Seq,
						fmt.Sprintf("seq gap: want %d, got %d", prevSeq+1, rec.Seq))
				}
				if rec.Prev != prevHash {
					return fail(rec.Seq, "prev hash mismatch")
				}
			}
			var dig string
			if keyed {
				dig = chainDigest(rec, key)
				res.Keyed++
			} else {
				dig = chainDigest(rec, nil)
				res.Unkeyed++
			}
			if dig != rec.Hash {
				return fail(rec.Seq, "record hash mismatch")
			}
			if anchOK && rec.Seq == anc.Seq {
				if rec.Hash != anc.Hash {
					return fail(rec.Seq, "anchor hash mismatch")
				}
				anchorSeen = true
			}
			prevSeq, prevHash = rec.Seq, rec.Hash
			maxSeq = rec.Seq
		}
	}

	// 锚点核对。先验 MAC 再用内容：未经认证的 seq/hash 不可信，不能让攻击者
	// 通过伪造锚点内容把校验引向别的分支（例如把 seq 改小以掩盖删尾）。
	if anchOK {
		if anc.MAC == "" && res.Keyed > 0 {
			// 链里有带 MAC 的记录，锚点却没有 MAC：只可能是被剥掉（或旧锚点
			// 从未升级）。这是「删掉 MAC 就能绕过校验」的降级口子，必须拒绝。
			return fail(anc.Seq, "anchor has no MAC but the chain is HMAC-chained (MAC stripped?)")
		}
		if anc.MAC != "" {
			if len(key) == 0 {
				return fail(anc.Seq, "anchor is MAC-signed but no chain key is configured")
			}
			// anchorMAC 按锚点自己的版本选择布局：v1 只覆盖尾部，v2 连头部
			// 一起覆盖。剥掉 v 字段冒充 v1 会让 MAC 校验对不上（除非攻击者
			// 有密钥），因此这个版本号本身也被认证。
			if anchorMAC(anc, key) != anc.MAC {
				return fail(anc.Seq, "anchor MAC mismatch (anchor forged or tampered)")
			}
			// 头部锚定：只有带密钥（MAC 已验证）时才是可信事实。记录被删头后
			// 首条 seq 会大于锚点 HeadSeq；若攻击者改写首条记录伪装成新的链
			// 起点，hash 会与 HeadHash 不符。两种情况都必须失败。
			if anc.V >= anchorV && anc.HeadSeq > 0 {
				if firstSeq != anc.HeadSeq || firstHash != anc.HeadHash {
					return fail(firstSeq, fmt.Sprintf(
						"head anchor mismatch: chain starts at seq %d but anchor expects seq %d (head records deleted or rewritten)",
						firstSeq, anc.HeadSeq))
				}
			}
		}
		if anc.Seq > maxSeq {
			return fail(anc.Seq, fmt.Sprintf(
				"anchor points at seq %d but the newest record is %d (tail records deleted)", anc.Seq, maxSeq))
		}
		if !anchorSeen {
			return fail(anc.Seq, "anchor hash does not match any surviving record")
		}
	} else if res.Keyed > 0 {
		return fail(maxSeq, "keyed chain has no anchor file (deleted?)")
	}
	return res, nil
}

// Stats 返回水位。
func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{
		Records: s.count, Bytes: s.bytes, MaxBytes: s.maxBytes,
		Segments: len(s.segs), Appended: s.appended, Evicted: s.evicted,
		WriteErrors: s.writeErrors, LastSeq: s.seq,
	}
	if len(s.segs) > 0 {
		st.Oldest = s.segs[0].start
		if rec, ok := lastRecord(s.segs[len(s.segs)-1].path, s.segs[len(s.segs)-1].size); ok {
			st.Newest = rec.Time
		}
	}
	return st
}

// Dir 返回存储目录。runtime 用它判断「配置是否把审计指到了别处」。
func (s *Store) Dir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dir
}

// Flush 把缓冲刷到内核。Append 已经逐条 Flush，这里是给 Close 前的显式调用
// 与运维命令用的。
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil || s.active.w == nil {
		return nil
	}
	return s.active.w.Flush()
}

// Close 关闭并刷盘。之后 Append 返回 ErrClosed，Query 仍可读。
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var first error
	for _, seg := range s.segs {
		if err := seg.close(); err != nil && first == nil {
			first = err
		}
	}
	s.active = nil
	return first
}

// ---------------------------------------------------------------------------
// 编码与哈希链
// ---------------------------------------------------------------------------

func encodeRecord(r Record) ([]byte, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("audit: encode record: %w", err)
	}
	return append(b, '\n'), nil
}

func decodeRecord(line []byte) (Record, error) {
	var r Record
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return r, errors.New("audit: empty line")
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return r, err
	}
	return r, nil
}

// appendField 用「长度:内容」编码每个字段。用 \x1f 之类的分隔符会让
// 「值里含分隔符」变成一次可构造的哈希碰撞——审计的规范化编码不能留
// 这种口子。
func appendField(b []byte, s string) []byte {
	b = strconv.AppendInt(b, int64(len(s)), 10)
	b = append(b, ':')
	return append(b, s...)
}

// chainHash 是无密钥链的哈希（历史格式 / 未配密钥时的默认）。
//
// 保留这个入口是为了既有测试与「无密钥模式」的可读性；带密钥时走 chainDigest。
func chainHash(r Record) string { return chainDigest(r, nil) }

// chainDigest 计算一条记录的哈希：Alg + prev + 全部字段的规范化编码。
//
// key 为空 → SHA-256；非空 → HMAC-SHA256（Alg 也参与编码，防止把带 MAC 的
// 记录冒充成无密钥记录）。
func chainDigest(r Record, key []byte) string {
	b := make([]byte, 0, 256)
	b = appendField(b, r.Alg)
	b = appendField(b, r.Prev)
	b = strconv.AppendUint(b, r.Seq, 10)
	b = append(b, '|')
	b = appendField(b, r.Time.UTC().Format(time.RFC3339Nano))
	b = appendField(b, r.User)
	b = appendField(b, r.Role)
	b = appendField(b, r.Action)
	b = appendField(b, r.Target)
	b = appendField(b, r.Result)
	b = appendField(b, r.Code)
	b = appendField(b, r.Message)
	b = appendField(b, r.Remote)
	b = appendField(b, r.RequestID)
	keys := make([]string, 0, len(r.Detail))
	for k := range r.Detail {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b = appendField(b, k)
		b = appendField(b, r.Detail[k])
	}
	if len(key) > 0 {
		m := hmac.New(sha256.New, key)
		_, _ = m.Write(b)
		return hex.EncodeToString(m.Sum(nil))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// 锚点（tail anchor）
// ---------------------------------------------------------------------------
//
// 为什么需要锚点：哈希链只校验「已存在的记录之间」的连续性。把最新的若干条
// 整段删掉之后，剩下的仍是一条完全自洽的链，Verify 会返回 OK——这是无密钥
// 链（甚至带密钥链）在本地视角的固有盲区，因为本机不知道「原本应该有多少条」。
//
// 锚点文件记录两端：
//   - 尾部（Seq/Hash）：最新一条的 seq + hash。删掉尾部记录而锚点未动 → 锚点
//     seq 超过现存最大 seq，或该 seq 记录的 hash 不符 → 立刻暴露；
//   - 头部（HeadSeq/HeadHash，v2 起）：本存储在保留策略下**合法保留的第一条**
//     的 seq + hash。没有它时，删掉最旧的若干段后剩下的仍是一条自洽的链，
//     本机无从判断「原本从哪一条开始」——「删头」因此不可检测。
//     有了头部锚定：删头后首条的 seq 会大于锚点记录的 HeadSeq，直接暴露；
//     若攻击者进一步改写首条记录（例如把 Prev 清空、伪装成新的链起点），
//     hash 会改变，同样与 HeadHash 对不上。
//
// 两条只对**带密钥**配置成立：锚点的 MAC 才让「头部应从哪里开始」成为不可
// 伪造的事实；无密钥时锚点文件本身可被改写，有写权限者可以顺带把头部锚定
// 一起改掉（与「无密钥链可整条重算」是同一个边界，不虚标成已解决）。
//
// 仍不可检测的边界：把「记录 + 锚点」一起回滚到某个更早的、历史真实状态
// （经典截断/回滚攻击），以及把全部段与锚点整体降级重写为无密钥链。这两层
// 只能靠站外集中审计的 Seq 游标与收集端 append-only 存储兜底。

// anchorV 是锚点布局版本。v1 只锚定尾部（MAC 覆盖 seq|hash）；v2 增加头部
// 锚定（MAC 覆盖 seq|hash|headSeq|headHash）。
//
// 版本号必须显式写在文件里，而不是「有 headSeq 就是 v2」：v2 锚点在全部记录
// 被保留策略淘汰后 HeadSeq 会是 0，靠字段是否存在无法区分「v2 空头」与
// 「v1 老锚点」，会让 MAC 按错的布局计算，把一个正常状态报成「锚点被伪造」。
const anchorV = 2

// anchor 是锚点文件内容。
type anchor struct {
	// V 是布局版本（0 表示升级前的 v1 文件）。
	V    int    `json:"v,omitempty"`
	Seq  uint64 `json:"seq"`
	Hash string `json:"hash"`
	// HeadSeq/HeadHash 是本存储合法保留的第一条记录（保留策略淘汰后由
	// dropLocked 推进；重启时以锚点里的值为准，绝不用现存首条「自愈」——
	// 那会把删头证据抹掉）。
	HeadSeq  uint64 `json:"headSeq,omitempty"`
	HeadHash string `json:"headHash,omitempty"`
	MAC      string `json:"mac,omitempty"`
}

// anchorMAC 计算锚点的 MAC（域标签分隔，避免与记录哈希互为伪造材料）。
//
// v2 把头部字段也纳入 MAC：只锚定尾部内容、让头部成为「无认证的建议值」，
// 等于给攻击者留一个「改 HeadSeq 让删头看起来合法」的口子。
func anchorMAC(a anchor, key []byte) string {
	m := hmac.New(sha256.New, key)
	if a.V >= anchorV {
		_, _ = m.Write([]byte("uic:audit:anchor:v2|"))
		_, _ = m.Write([]byte(strconv.FormatUint(a.Seq, 10)))
		_, _ = m.Write([]byte("|"))
		_, _ = m.Write([]byte(a.Hash))
		_, _ = m.Write([]byte("|"))
		_, _ = m.Write([]byte(strconv.FormatUint(a.HeadSeq, 10)))
		_, _ = m.Write([]byte("|"))
		_, _ = m.Write([]byte(a.HeadHash))
		return hex.EncodeToString(m.Sum(nil))
	}
	_, _ = m.Write([]byte("uic:audit:anchor:v1|"))
	_, _ = m.Write([]byte(strconv.FormatUint(a.Seq, 10)))
	_, _ = m.Write([]byte("|"))
	_, _ = m.Write([]byte(a.Hash))
	return hex.EncodeToString(m.Sum(nil))
}

// writeAnchorLocked 原子写锚点（先写临时文件再 rename，掉电不会留下半截）。
func (s *Store) writeAnchorLocked(r Record) error {
	return s.writeAnchorStateLocked(r.Seq, r.Hash)
}

// writeAnchorStateLocked 用给定的尾部状态 + 当前头部状态写锚点。
//
// 独立出来是因为「保留策略淘汰段」也必须重写锚点：头部锚定一旦落后于实际
// 首条，重启后就会把一次合法的保留淘汰误报成「删头」。淘汰不产生新记录，
// 所以尾部沿用内存里的 s.seq/s.lastHash。
func (s *Store) writeAnchorStateLocked(seq uint64, hash string) error {
	a := anchor{V: anchorV, Seq: seq, Hash: hash,
		HeadSeq: s.headSeq, HeadHash: s.headHash}
	if len(s.chainKey) > 0 {
		a.MAC = anchorMAC(a, s.chainKey)
	}
	b, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("audit: encode anchor: %w", err)
	}
	tmp := s.anchorPath + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("audit: write anchor: %w", err)
	}
	if err := os.Rename(tmp, s.anchorPath); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("audit: publish anchor: %w", err)
	}
	return nil
}

// readAnchor 读锚点。返回 ok=false 表示文件不存在（例如首次启动或老版本
// 升级上来——那时没有任何锚点，不是错误）。
func readAnchor(path string) (anchor, bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return anchor{}, false, nil
		}
		return anchor{}, false, err
	}
	var a anchor
	if err := json.Unmarshal(bytes.TrimSpace(b), &a); err != nil {
		return anchor{}, false, fmt.Errorf("audit: decode anchor: %w", err)
	}
	return a, true, nil
}

// readSegment 读取整段。审计量小，读全文件比维护偏移索引简单得多；
// 半行（掉电）直接跳过，不让一条垃圾毁掉整个查询。
func readSegment(path string, size int64) ([]Record, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	out := make([]Record, 0, 256)
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if rec, derr := decodeRecord(line); derr == nil {
				out = append(out, rec)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return out, err
		}
	}
	return out, nil
}

func encodeCursor(off int) string {
	if off <= 0 {
		return ""
	}
	return "o" + strconv.Itoa(off)
}

// maxCursorOffset 是分页游标允许的最大偏移。
//
// 游标是客户端可任意构造的输入（`?cursor=o<数字>`）。不做上界时，一个接近
// MaxInt 的偏移会让 Query 里的 `offset + limit + 1` 溢出成负数——扫描循环
// 立刻退出、`total` 被算成 `offset+limit`（负数）返回给调用方。虽然不会 panic，
// 但审计复核工具会拿到「总数为负、页为空」这种自相矛盾的结果，且溢出绕过了
// 「多取一条判断下一页」的不变量。真实记录数被存储的字节上限钉在几十万条，
// 1<<24（约 1677 万）远超任何可达偏移；超出即视为非法游标。
const maxCursorOffset = 1 << 24

func decodeCursor(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	if !strings.HasPrefix(s, "o") {
		return 0, fmt.Errorf("%w: bad cursor", ErrInvalidQuery)
	}
	n, err := strconv.Atoi(s[1:])
	if err != nil || n < 0 || n > maxCursorOffset {
		return 0, fmt.Errorf("%w: bad cursor", ErrInvalidQuery)
	}
	return n, nil
}
