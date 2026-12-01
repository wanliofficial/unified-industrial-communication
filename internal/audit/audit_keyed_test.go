package audit

// audit_keyed_test.go 覆盖「带密钥审计链 + 锚点」——把等保 1.3 b)「审计记录
// 保护」从「防意外损坏与朴素篡改」提升到「防有写权限者伪造」的代码证据。
//
// 关键断言分四层：
//  1. 配密钥时记录走 HMAC（Alg=hmac-sha256:v1），Verify 通过且 Keyed 计数正确；
//  2. 篡改一条记录后**按无密钥 SHA-256 重算整条链**，Verify 仍必须失败——
//     这正是无密钥链做不到、带密钥链能做到的事；
//  3. 没有密钥时无法校验带 MAC 的记录，Verify 必须判失败（不假装通过）；
//  4. 删尾 / 删锚点 / 伪造锚点 都被抓住；只有「记录+锚点一起回滚」的截断
//     攻击本地不可检测（如实钉住边界）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// keyedStore 打开一个配了链密钥的审计库。
func keyedStore(t *testing.T, dir string, key []byte) *Store {
	t.Helper()
	s, err := Open(Options{
		Dir: dir, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour,
		ChainKey: key,
	})
	if err != nil {
		t.Fatalf("open keyed store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// segmentOnly 返回目录里唯一（或最后）的段文件路径。
func segmentOnly(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var path string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			path = filepath.Join(dir, e.Name())
		}
	}
	if path == "" {
		t.Fatal("no audit segment found")
	}
	return path
}

// appendNRecords 追加 n 条并返回补齐了 Seq/Hash 的副本。
func appendNRecords(t *testing.T, s *Store, n int, user string) []Record {
	t.Helper()
	out := make([]Record, 0, n)
	for i := 0; i < n; i++ {
		r, err := s.Append(Record{
			User: user, Role: "operator", Action: "point.write",
			Target: "plc/reg0", Result: ResultOK,
			Detail: map[string]string{"value": "1"},
		})
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		out = append(out, r)
	}
	return out
}

func TestKeyedChainVerifies(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	recs := appendNRecords(t, s, 3, "bob")
	if len(recs) != 3 {
		t.Fatalf("appended %d", len(recs))
	}
	for _, r := range recs {
		if r.Alg != AlgHMAC {
			t.Fatalf("record %d Alg = %q, want %q", r.Seq, r.Alg, AlgHMAC)
		}
	}
	res, err := s.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("keyed chain must verify: %+v", res)
	}
	if res.Keyed != 3 || res.Unkeyed != 0 {
		t.Fatalf("Keyed=%d Unkeyed=%d, want 3/0", res.Keyed, res.Unkeyed)
	}
}

// TestKeyedChainRejectsRecomputedForgery 是最核心的一条：攻击者拿到审计目录
// 写权限、改了记录内容，并把整条链按**无密钥 SHA-256** 重算（Alg 也改成 sha256）
// ——无密钥时代这能骗过 Verify；带密钥后必须失败。
func TestKeyedChainRejectsRecomputedForgery(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	appendN(t, s, 3, "bob")
	_ = s.Close()

	path := segmentOnly(t, d)
	recs, err := readSegment(path, 1<<20)
	if err != nil || len(recs) != 3 {
		t.Fatalf("read segment: %d recs, err=%v", len(recs), err)
	}
	// 篡改第 2 条：改动作，然后像无密钥攻击者那样整条重算链。
	var prev string
	for i := range recs {
		if i == 1 {
			recs[i].Action = "forged.action"
		}
		recs[i].Alg = AlgSHA256 // 降级伪装成无密钥记录
		recs[i].Prev = prev
		recs[i].Hash = chainDigest(recs[i], nil) // 用无密钥算法重算
		prev = recs[i].Hash
	}
	var out []string
	for _, r := range recs {
		line, err := encodeRecord(r)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.TrimRight(string(line), "\n"))
	}
	if err := os.WriteFile(path, []byte(strings.Join(out, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 未配密钥重新打开：降级后的记录会「自洽」通过——这本身说明不了什么，
	// 因为它已经不是原来的链；关键是配密钥时必须失败。
	res, err := keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("recomputed (downgraded) chain must NOT verify against the key: %+v", res)
	}
	if !strings.Contains(res.Reason, "anchor") {
		t.Fatalf("reason = %q, want anchor mismatch caught", res.Reason)
	}
}

// TestKeyedChainRequiresKeyToVerify 验证：无密钥读带 MAC 的链 → 不可校验，
// Verify 必须判失败（fail-closed），而不是把「验不了」当成「没问题」。
func TestKeyedChainRequiresKeyToVerify(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	appendN(t, s, 2, "bob")
	_ = s.Close()

	plain, err := Open(Options{Dir: d, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	res, err := plain.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("without chain key, HMAC records must not verify: %+v", res)
	}
	if !strings.Contains(res.Reason, "chain key") {
		t.Fatalf("reason = %q, want mention of chain key", res.Reason)
	}
}

// TestAnchorDetectsTailDeletionAndForgery 验证锚点的三条防线：
// 删尾（锚点指向的记录消失）、伪造锚点（MAC 不符）、删锚点（带 MAC 链却无锚点）。
func TestAnchorDetectsTailDeletionAndForgery(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	appendN(t, s, 3, "bob")
	_ = s.Close()

	// 1) 删掉最后一条记录（保留锚点）。
	path := segmentOnly(t, d)
	raw, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if err := os.WriteFile(path, []byte(strings.Join(lines[:2], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "tail records deleted") {
		t.Fatalf("tail deletion must be caught: %+v", res)
	}
	// 还原。
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 2) 伪造锚点（改 seq/hash 但不改 MAC）→ MAC 不符。
	anchorPath := filepath.Join(d, anchorName)
	// 先恢复成功状态，确认还原后能通过。
	if res, _ := keyedStore(t, d, key).Verify(); !res.OK {
		t.Fatalf("restored store must verify: %+v", res)
	}
	os.Remove(anchorPath + ".tmp")
	orig, err := os.ReadFile(anchorPath)
	if err != nil {
		t.Fatal(err)
	}
	forged := strings.Replace(string(orig), "\"seq\":3", "\"seq\":2", 1)
	if forged == string(orig) {
		t.Fatalf("anchor shape changed, update the test: %s", orig)
	}
	if err := os.WriteFile(anchorPath, []byte(forged), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "anchor") {
		t.Fatalf("forged anchor must be caught: %+v", res)
	}

	// 4) 真正的攻击：删掉尾部记录，并把锚点改成「指向仍存在的第 2 条」。此时锚点
	// 内容与现存记录**自洽**（seq/hash 都对得上），只有 MAC 能证明它是伪造的
	// ——这是「无密钥攻击者无法伪造锚点」的核心断言。没有密钥算不出新 MAC，
	// 攻击者只能沿用旧 MAC 或留空。
	if err := os.WriteFile(anchorPath, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines[:2], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recs, err := readSegment(path, 1<<20)
	if err != nil || len(recs) != 2 {
		t.Fatalf("read segment: %d recs, err=%v", len(recs), err)
	}
	forgedAnchor := anchor{Seq: 2, Hash: recs[1].Hash}
	if err := writeAnchorFile(t, anchorPath, forgedAnchor); err != nil {
		t.Fatal(err)
	}
	res, err = keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "anchor has no MAC") {
		t.Fatalf("anchor without MAC must be caught (content otherwise consistent): %+v", res)
	}

	// 4b) 攻击者给锚点塞一个**非空但错误**的 MAC（试图绕过「空 MAC 拒绝」）。
	// 必须由 MAC 比对本身抓住——这是「锚点 MAC 校验真的在算」的断言。
	forgedAnchor.MAC = strings.Repeat("de", 32)
	if err := writeAnchorFile(t, anchorPath, forgedAnchor); err != nil {
		t.Fatal(err)
	}
	res, err = keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "anchor MAC mismatch") {
		t.Fatalf("wrong non-empty anchor MAC must be caught: %+v", res)
	}

	// 3) 删掉锚点文件：带 MAC 的链必须报「锚点缺失」——锚点被删本身就是
	// 「有人在动审计目录」的证据，不能当成「还没有锚点」放过。
	if err := os.WriteFile(anchorPath, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(anchorPath); err != nil {
		t.Fatal(err)
	}
	res, err = keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Reason, "no anchor") {
		t.Fatalf("missing anchor must be caught: %+v", res)
	}
}

// writeAnchorFile 直接写锚点文件（模拟攻击者改写；不带 MAC）。
func writeAnchorFile(t *testing.T, path string, a anchor) error {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// TestKeyedChainUpgradesLegacyChain 验证「先无密钥、后配密钥」的存量审计仍可
// 逐条校验：老记录走 SHA-256、新记录走 HMAC，链按 Prev 相连，Verify 通过且
// 两类计数如实分开。
func TestKeyedChainUpgradesLegacyChain(t *testing.T) {
	d := t.TempDir()
	plain, err := Open(Options{Dir: d, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	appendN(t, plain, 2, "legacy")
	_ = plain.Close()

	key := []byte("0123456789abcdef0123456789abcdef")
	s := keyedStore(t, d, key)
	appendN(t, s, 2, "keyed")
	res, err := s.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("legacy→keyed upgrade must verify: %+v", res)
	}
	if res.Unkeyed != 2 || res.Keyed != 2 {
		t.Fatalf("Keyed=%d Unkeyed=%d, want 2/2", res.Keyed, res.Unkeyed)
	}
}

// TestAnchorFileModeAndNoTemp 验证锚点文件权限 0o600 且不残留临时文件。
func TestAnchorFileModeAndNoTemp(t *testing.T) {
	d := t.TempDir()
	s := keyedStore(t, d, []byte("0123456789abcdef0123456789abcdef"))
	appendN(t, s, 1, "bob")
	info, err := os.Stat(filepath.Join(d, anchorName))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("anchor mode = %o, want 600", mode)
	}
	if _, err := os.Stat(filepath.Join(d, anchorName+".tmp")); !os.IsNotExist(err) {
		t.Fatalf("anchor temp file must be renamed away: %v", err)
	}
}

// TestAnchorTruncationBoundary 如实钉住本地视角的剩余边界：「记录 + 锚点」一起
// 回滚到某个更早的、历史真实状态（截断/回滚攻击），本地不可检测。这一层只能靠
// 站外集中审计的 Seq 游标兜底（对照表 1.3 b/1.3 e）。
func TestAnchorTruncationBoundary(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	d := t.TempDir()
	s := keyedStore(t, d, key)
	appendN(t, s, 2, "bob")
	_ = s.Close()
	// 保存「2 条记录 + 对应锚点」的真实历史快照。
	path := segmentOnly(t, d)
	snapSeg, _ := os.ReadFile(path)
	snapAnchor, err := os.ReadFile(filepath.Join(d, anchorName))
	if err != nil {
		t.Fatal(err)
	}
	s2 := keyedStore(t, d, key)
	appendN(t, s2, 1, "bob")
	_ = s2.Close()
	// 整体回滚：段与锚点一起退回 2 条的旧状态。
	if err := os.WriteFile(path, snapSeg, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, anchorName), snapAnchor, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := keyedStore(t, d, key).Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("known local boundary: consistent rollback is undetectable locally, got %+v", res)
	}
}
