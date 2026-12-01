package audit

// audit_head_test.go 覆盖「头部锚定」——把等保 1.3 b) 里原先如实登记为
// 「本机不可检测」的删头攻击收窄到「只有无密钥配置才不可检测」。
//
// 背景：哈希链只校验记录之间的连续性，首条不做 Prev 校验（合法保留淘汰后它
// 指向一条已被删除的记录，这是正常的）。于是「删掉最旧的若干条/整段」之后，
// 剩下的仍是一条完全自洽的链，Verify 会返回 OK。
//
// 头部锚定把「本存储合法保留的第一条（seq+hash）」写进锚点（v2 起），并在配了
// 链密钥时纳入 MAC。这样：
//   - 删头 → 现存首条 seq 大于锚点 HeadSeq → 失败；
//   - 删头 + 改写首条记录（例如清空 Prev 伪装成新链起点）→ hash 变了 → 失败；
//   - 正常保留淘汰 → 淘汰路径自己推进头部并重写锚点 → 仍然通过；
//   - 无密钥时锚点可被改写 → 头部锚定不成立，如实保留为边界（不虚标）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// headStore 打开一个段很小、总容量也很小的带密钥库，便于触发保留淘汰。
func headStore(t *testing.T, dir string, key []byte, segBytes, maxBytes int64) *Store {
	t.Helper()
	s, err := Open(Options{
		Dir: dir, SegmentBytes: segBytes, MaxBytes: maxBytes, MaxAge: time.Hour,
		ChainKey: key,
	})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// readAnchorOrFail 读锚点文件（测试内直接看内容，验证头部字段真的写了）。
func readAnchorOrFail(t *testing.T, dir string) anchor {
	t.Helper()
	a, ok, err := readAnchor(filepath.Join(dir, anchorName))
	if err != nil {
		t.Fatalf("read anchor: %v", err)
	}
	if !ok {
		t.Fatal("anchor file missing")
	}
	return a
}

// TestHeadAnchorDetectsHeadDeletion 是本次改动的核心断言：删掉最旧的记录后，
// 带密钥的库必须从 OK 变红。
func TestHeadAnchorDetectsHeadDeletion(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	appendN(t, s, 3, "bob")
	_ = s.Close()

	if res, err := keyedStore(t, d, key).Verify(); err != nil || !res.OK {
		t.Fatalf("baseline must verify: %+v err=%v", res, err)
	}

	path := segmentOnly(t, d)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	// 删掉最旧的一条（删头），锚点保持不动。
	if err := os.WriteFile(path, []byte(strings.Join(lines[1:], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "head anchor mismatch") {
		t.Fatalf("head deletion must be caught: %+v", res)
	}
	if res.BrokenAt != 2 {
		t.Fatalf("BrokenAt = %d, want 2 (the surviving head)", res.BrokenAt)
	}

	// 还原后必须恢复通过：证明失败来自头部锚定，而不是「删了一行就永远红」。
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := keyedStore(t, d, key).Verify(); err != nil || !res.OK {
		t.Fatalf("restored store must verify: %+v err=%v", res, err)
	}
}

// TestHeadAnchorNotHealedByNewWrites 钉住「证据不会被正常写入抹掉」：
// 发现删头后继续采集，新记录写进锚点，但头部字段必须保留攻击前的值，
// Verify 持续失败，直到运维处理。
func TestHeadAnchorNotHealedByNewWrites(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	appendN(t, s, 3, "bob")
	_ = s.Close()

	path := segmentOnly(t, d)
	raw, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if err := os.WriteFile(path, []byte(strings.Join(lines[1:], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 重启 + 继续追加：锚点尾部会被新记录推进，头部不能被「现存首条」自愈。
	s2 := keyedStore(t, d, key)
	appendN(t, s2, 2, "carol")
	_ = s2.Close()

	a := readAnchorOrFail(t, d)
	if a.V < anchorV {
		t.Fatalf("anchor version = %d, want >= %d", a.V, anchorV)
	}
	if a.HeadSeq != 1 {
		t.Fatalf("anchor headSeq = %d, want 1（不能用现存首条 2 自愈）", a.HeadSeq)
	}
	res, err := keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "head anchor mismatch") {
		t.Fatalf("tamper evidence must survive new writes: %+v", res)
	}
}

// TestHeadAnchorDetectsWholeSegmentDeletion 用「删掉整个最旧段」复现真实攻击：
// 攻击者不会逐行编辑，而是直接 rm 掉最旧的段文件。
func TestHeadAnchorDetectsWholeSegmentDeletion(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	// 段很小，确保 8 条记录跨多段。
	s := headStore(t, d, key, 400, 1<<20)
	appendN(t, s, 8, "bob")
	if res, err := s.Verify(); err != nil || !res.OK {
		t.Fatalf("baseline must verify: %+v err=%v", res, err)
	}
	_ = s.Close()

	ents, err := os.ReadDir(d)
	if err != nil {
		t.Fatal(err)
	}
	var segs []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			segs = append(segs, filepath.Join(d, e.Name()))
		}
	}
	if len(segs) < 2 {
		t.Fatalf("segments = %d, want >= 2（测试需要多段）", len(segs))
	}
	// 段按文件名（含时间）升序；删最旧的一段。
	oldest := segs[0]
	saved, err := os.ReadFile(oldest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(oldest); err != nil {
		t.Fatal(err)
	}

	res, err := keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "head anchor mismatch") {
		t.Fatalf("whole-segment head deletion must be caught: %+v", res)
	}

	// 还原段文件：必须恢复通过（锚点没有因为失败而被改写）。
	if err := os.WriteFile(oldest, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := keyedStore(t, d, key).Verify(); err != nil || !res.OK {
		t.Fatalf("restored store must verify: %+v err=%v", res, err)
	}
}

// TestHeadAnchorAdvancesOnRetentionEviction 钉住「合法淘汰不能误报」：
// 保留策略删掉最旧段后，头部锚点必须跟着推进，重启后仍然通过。
func TestHeadAnchorAdvancesOnRetentionEviction(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := headStore(t, d, key, 400, 1200)
	appendN(t, s, 40, "bob")

	res, err := s.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("legitimate retention eviction must still verify: %+v", res)
	}
	if s.evicted == 0 {
		t.Fatal("test did not trigger eviction; adjust SegmentBytes/MaxBytes")
	}

	a := readAnchorOrFail(t, d)
	if a.V < anchorV {
		t.Fatalf("anchor version = %d, want >= %d", a.V, anchorV)
	}
	if a.HeadSeq <= 1 {
		t.Fatalf("anchor headSeq = %d, want > 1（淘汰后头部应推进）", a.HeadSeq)
	}
	first, ok := firstRecord(s.segs[0].path)
	if !ok {
		t.Fatal("cannot read first retained record")
	}
	if a.HeadSeq != first.Seq || a.HeadHash != first.Hash {
		t.Fatalf("anchor head = (%d,%s…), first retained = (%d,%s…)",
			a.HeadSeq, short(a.HeadHash), first.Seq, short(first.Hash))
	}
	_ = s.Close()

	// 重启后头部从锚点恢复，仍然通过（证明淘汰时真的重写了锚点）。
	res, err = keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("verify after restart must pass: %+v", res)
	}
}

// TestHeadAnchorMAC CoversHeadFields 白盒钉住两件事：
//  1. 头部字段被 MAC 覆盖——直接改 HeadSeq 而沿用旧 MAC 必须报 MAC 不符；
//  2. 头部 hash 真的参与比对——用正确 MAC 写入「seq 对、hash 错」的锚点，
//     Verify 必须报 head anchor mismatch（只比 seq 的实现会漏掉）。
func TestHeadAnchorMAC(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	appendN(t, s, 3, "bob")
	_ = s.Close()

	anchorPath := filepath.Join(d, anchorName)
	orig, err := os.ReadFile(anchorPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1) 改 HeadSeq，保留原 MAC。
	var a anchor
	if err := json.Unmarshal(orig, &a); err != nil {
		t.Fatal(err)
	}
	if a.HeadSeq != 1 {
		t.Fatalf("headSeq = %d, want 1", a.HeadSeq)
	}
	a.HeadSeq = 2
	if err := writeAnchorFile(t, anchorPath, a); err != nil {
		t.Fatal(err)
	}
	res, err := keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "anchor MAC mismatch") {
		t.Fatalf("tampering head fields must break the MAC: %+v", res)
	}

	// 2) 用正确 MAC 写入「seq 对、hash 错」的头部（模拟有密钥者的错误记录，
	//    或验证「hash 参与比对」这条断言）。
	if err := os.WriteFile(anchorPath, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	a2 := readAnchorOrFail(t, d)
	a2.HeadHash = strings.Repeat("ab", 32)
	a2.MAC = anchorMAC(a2, key)
	if err := writeAnchorFile(t, anchorPath, a2); err != nil {
		t.Fatal(err)
	}
	res, err = keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "head anchor mismatch") {
		t.Fatalf("head hash must be compared, not just seq: %+v", res)
	}
}

// TestHeadAnchorUnkeyedStillBoundary 如实钉住边界：没有密钥时锚点可被改写，
// 头部锚定不成立——删头在无密钥配置下仍然不可检测。将来若引入外部（站外）
// 单调锚点，这个用例会变红，届时须同步升格对照表。
func TestHeadAnchorUnkeyedStillBoundary(t *testing.T) {
	d := t.TempDir()
	s, err := Open(Options{Dir: d, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	appendN(t, s, 3, "alice")
	_ = s.Close()

	a := readAnchorOrFail(t, d)
	if a.MAC != "" {
		t.Fatalf("unkeyed anchor must not carry a MAC: %+v", a)
	}

	path := segmentOnly(t, d)
	raw, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if err := os.WriteFile(path, []byte(strings.Join(lines[1:], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(Options{Dir: d, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	res, err := s2.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("unkeyed head deletion is still locally undetectable (documented boundary), got %+v", res)
	}
}

// TestTornTailWithEvictionKeepsTailEvidence 钉住一个容易被「顺手修好」掩盖的
// 边界：掉电把最后一段整段写坏（resumeChain 取不到尾部 → 内存 seq 归零），
// 同时又触发了保留淘汰。此时锚点重写必须**保留原有尾部**、只推进头部：
//   - 不能写 (0,"") 或「最后一个能解析的记录」——那会把一次真实的尾部截断洗白；
//   - 也不能只写头部而让锚点指向一个已淘汰的头部（会让合法淘汰误报成删头）。
//
// 正确结果是：报尾部被删（证据仍在），且不出现 head anchor mismatch（误报）。
func TestTornTailWithEvictionKeepsTailEvidence(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := headStore(t, d, key, 400, 1<<20)
	appendN(t, s, 12, "bob")
	_ = s.Close()

	ents, err := os.ReadDir(d)
	if err != nil {
		t.Fatal(err)
	}
	var segs []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			segs = append(segs, filepath.Join(d, e.Name()))
		}
	}
	if len(segs) < 2 {
		t.Fatalf("segments = %d, want >= 2", len(segs))
	}
	last := segs[len(segs)-1]
	// 真正的「写坏」：整段都不是可解析的 JSON（掉电常留下的是半截二进制/
	// 半行，而不是一条结构完整的记录）。这样 scan 的 start 取 mtime，该段
	// 排在最后，resumeChain 取不到尾部 → 内存 seq 归零。
	if err := os.WriteFile(last, []byte("\x00\x00torn-half-line"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 用更小的 MaxBytes 重开，强制在 Open 时淘汰若干段（此时 resumeChain 已
	// 因最后一段不可解析把 seq 归零）。
	s2 := headStore(t, d, key, 400, 600)
	res, err := s2.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("truncated tail must stay visible, got %+v", res)
	}
	if !strings.Contains(res.Reason, "tail records deleted") {
		t.Fatalf("reason = %q, want tail records deleted（尾部证据不能被淘汰重写洗白）", res.Reason)
	}
	if strings.Contains(res.Reason, "head anchor") {
		t.Fatalf("reason = %q: legitimate eviction must not be reported as head deletion", res.Reason)
	}
}

// short 只用于失败信息里截短哈希，避免一行日志被 64 个十六进制字符淹没。
func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
