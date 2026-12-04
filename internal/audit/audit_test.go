package audit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func openStore(t *testing.T, o Options) *Store {
	t.Helper()
	if o.Dir == "" {
		o.Dir = t.TempDir()
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 1 << 20
	}
	if o.SegmentBytes == 0 {
		o.SegmentBytes = 64 << 10
	}
	if o.MaxAge == 0 {
		o.MaxAge = 24 * time.Hour
	}
	s, err := Open(o)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func appendN(t *testing.T, s *Store, n int, user string) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := s.Append(Record{
			User: user, Role: "operator", Action: "point.write",
			Target: "plc/reg0", Result: ResultOK,
			Detail: map[string]string{"value": "1"},
		}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
}

// TestAppendChainsRecords 验证序号递增与哈希链成立。
func TestAppendChainsRecords(t *testing.T) {
	s := openStore(t, Options{})

	var prev string
	for i := 1; i <= 5; i++ {
		rec, err := s.Append(Record{User: "alice", Action: "a", Result: ResultOK})
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		if rec.Seq != uint64(i) {
			t.Fatalf("seq = %d, want %d", rec.Seq, i)
		}
		if rec.Prev != prev {
			t.Fatalf("rec %d prev = %q, want %q", i, rec.Prev, prev)
		}
		if want := chainHash(rec); rec.Hash != want {
			t.Fatalf("rec %d hash = %q, want %q", i, rec.Hash, want)
		}
		prev = rec.Hash
	}

	res, err := s.Verify()
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !res.OK || res.Checked != 5 {
		t.Fatalf("verify = %+v", res)
	}
}

// TestVerifyDetectsTampering 是哈希链存在的全部理由：改动一条记录必须被抓住。
func TestVerifyDetectsTampering(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{Dir: dir})
	appendN(t, s, 3, "alice")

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
		t.Fatal("no segment file")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// 只改动第二条记录的目标字段，不动 hash——这正是「事后悄悄改一笔」。
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("want 3 lines, got %d", len(lines))
	}
	lines[1] = strings.Replace(lines[1], `"target":"plc/reg0"`, `"target":"plc/reg9"`, 1)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(Options{Dir: dir, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()

	res, err := s2.Verify()
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if res.OK {
		t.Fatal("tampering was not detected")
	}
	if res.BrokenAt != 2 {
		t.Fatalf("brokenAt = %d, want 2 (reason: %s)", res.BrokenAt, res.Reason)
	}
	if !strings.Contains(res.Reason, "hash") {
		t.Fatalf("reason = %q, want it to mention the hash", res.Reason)
	}
}

// TestVerifyDetectsDeletedRecord 证明整条删除也会被序号跳空抓住。
func TestVerifyDetectsDeletedRecord(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{Dir: dir})
	appendN(t, s, 4, "alice")

	ents, _ := os.ReadDir(dir)
	var path string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			path = filepath.Join(dir, e.Name())
		}
	}
	_ = s.Close()

	raw, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	kept := append(lines[:1], lines[2:]...)
	if err := os.WriteFile(path, []byte(strings.Join(kept, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(Options{Dir: dir, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	res, err := s2.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("deleted record was not detected")
	}
	if !strings.Contains(res.Reason, "seq gap") {
		t.Fatalf("reason = %q, want a seq gap", res.Reason)
	}
}

// TestChainResumesAcrossRestart 保证重启后链能接上，而不是从 1 重来
// （重来会让 Verify 看到两条 seq=1）。
func TestChainResumesAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{Dir: dir})
	appendN(t, s, 3, "alice")
	before := s.Stats()
	_ = s.Close()

	s2, err := Open(Options{Dir: dir, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	rec, err := s2.Append(Record{User: "bob", Action: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Seq != before.LastSeq+1 {
		t.Fatalf("seq after restart = %d, want %d", rec.Seq, before.LastSeq+1)
	}
	res, err := s2.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Checked != 4 {
		t.Fatalf("verify = %+v", res)
	}
}

// TestTornTailStartsNewSegment 验证掉电留下的半行不会污染新记录。
func TestTornTailStartsNewSegment(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{Dir: dir})
	appendN(t, s, 2, "alice")
	_ = s.Close()

	ents, _ := os.ReadDir(dir)
	var path string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			path = filepath.Join(dir, e.Name())
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// 没有换行的半行：模拟写到一半掉电。
	if _, err := f.WriteString(`{"seq":3,"user":"ali`); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	s2, err := Open(Options{Dir: dir, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	if _, err := s2.Append(Record{User: "bob", Action: "a"}); err != nil {
		t.Fatal(err)
	}
	res, err := s2.Query(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	// 两条完整记录 + 新的一条；半行被跳过。
	if res.Total != 3 {
		t.Fatalf("total = %d, want 3", res.Total)
	}
	for _, rec := range res.Items {
		if rec.User == "ali" {
			t.Fatal("torn record was parsed as a valid record")
		}
	}
}

// TestQueryPaging 验证游标分页不漏不重。
func TestQueryPaging(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 25, "alice")

	var seen []uint64
	cursor := ""
	for page := 0; page < 10; page++ {
		res, err := s.Query(Filter{Limit: 10, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range res.Items {
			seen = append(seen, rec.Seq)
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	if len(seen) != 25 {
		t.Fatalf("got %d records across pages, want 25", len(seen))
	}
	// 倒序：25,24,...,1
	for i, seq := range seen {
		want := uint64(25 - i)
		if seq != want {
			t.Fatalf("position %d seq = %d, want %d", i, seq, want)
		}
	}
}

// TestQueryLastPageHasNoCursor 防止最后一页凭空多出一个游标（客户端会多请求一次）。
func TestQueryLastPageHasNoCursor(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 5, "alice")

	res, err := s.Query(Filter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.NextCursor != "" {
		t.Fatalf("nextCursor = %q, want empty on the last page", res.NextCursor)
	}
	if len(res.Items) != 5 {
		t.Fatalf("items = %d, want 5", len(res.Items))
	}
}

// TestQueryFilters 验证按用户/动作/结果/关键字过滤。
func TestQueryFilters(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 2, "alice")
	if _, err := s.Append(Record{User: "bob", Action: "config.apply", Result: ResultDenied, Code: "auth.forbidden"}); err != nil {
		t.Fatal(err)
	}

	if res, _ := s.Query(Filter{User: "bob"}); res.Total != 1 {
		t.Fatalf("user filter = %d, want 1", res.Total)
	}
	if res, _ := s.Query(Filter{Action: "point.write"}); res.Total != 2 {
		t.Fatalf("action filter = %d, want 2", res.Total)
	}
	if res, _ := s.Query(Filter{Role: "operator"}); res.Total != 2 {
		t.Fatalf("role filter = %d, want 2", res.Total)
	}
	if res, _ := s.Query(Filter{Result: ResultDenied}); res.Total != 1 {
		t.Fatalf("result filter = %d, want 1", res.Total)
	}
	if res, _ := s.Query(Filter{Q: "forbidden"}); res.Total != 1 {
		t.Fatalf("q filter = %d, want 1", res.Total)
	}
}

// TestQueryRejectsBadInput 验证非法参数是客户端错误。
func TestQueryRejectsBadInput(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 1, "alice")

	if _, err := s.Query(Filter{Cursor: "nope"}); err == nil {
		t.Fatal("bad cursor accepted")
	}
	now := time.Now()
	if _, err := s.Query(Filter{From: now, To: now.Add(-time.Hour)}); err == nil {
		t.Fatal("inverted range accepted")
	}
}

// TestQueryRejectsAbsurdCursor 守护游标偏移上界。
//
// 游标是客户端可任意构造的输入。没有上界时，一个接近 MaxInt 的偏移会让
// Query 的 `offset + limit + 1` 溢出成负数：扫描循环立刻退出，而
// `total` 被算成 `offset+limit`（负数）返回——审计复核工具会拿到「总数为负、
// 页为空」的自相矛盾结果，且溢出绕过了「多取一条判断下一页」的不变量。
func TestQueryRejectsAbsurdCursor(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 3, "alice")

	// 远超可达记录数的偏移必须被当成非法游标。
	if _, err := s.Query(Filter{Cursor: "o9223372036854775807"}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("absurd cursor err = %v, want ErrInvalidQuery", err)
	}
	if _, err := s.Query(Filter{Cursor: "o" + strconv.Itoa(maxCursorOffset+1)}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("over-cap cursor err = %v, want ErrInvalidQuery", err)
	}
	// 恰好上限仍是合法偏移（锁住「>」而非「>=」），且 total 不为负。
	res, err := s.Query(Filter{Cursor: "o" + strconv.Itoa(maxCursorOffset)})
	if err != nil {
		t.Fatalf("at-cap cursor rejected: %v", err)
	}
	if res.Total < 0 || len(res.Items) != 0 {
		t.Fatalf("at-cap result = total %d items %d, want 0/0", res.Total, len(res.Items))
	}
	// 真实游标仍然可用：上界只在「不可达」时才拒绝，不能把正常分页一起挡掉。
	if res, err := s.Query(Filter{Cursor: "o1", Limit: 10}); err != nil || res.Total != 3 || len(res.Items) != 2 {
		t.Fatalf("real cursor broken: total %d items %d err %v, want 3/2/nil", res.Total, len(res.Items), err)
	}
}

// TestRetentionDropsOldestSegments 验证按字节上限整段淘汰，且永远保留最后一段。
func TestRetentionDropsOldestSegments(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{
		Dir: dir, MaxBytes: 8 << 10, SegmentBytes: 2 << 10, MaxAge: 24 * time.Hour,
	})
	// 每条记录约 150 字节，写 200 条 ≈ 30KB，远超 8KB 上限。
	appendN(t, s, 200, "alice")

	st := s.Stats()
	if st.Evicted == 0 {
		t.Fatal("no segments were evicted; retention is not working")
	}
	if st.Segments == 0 {
		t.Fatal("all segments were removed; at least one must always stay")
	}
	if st.Bytes > st.MaxBytes*3/2 {
		t.Fatalf("bytes = %d, way above maxBytes %d", st.Bytes, st.MaxBytes)
	}

	// 最新的记录必须还在：淘汰只能发生在最旧的一端。
	res, err := s.Query(Filter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].Seq != 200 {
		t.Fatalf("newest record = %+v", res.Items)
	}
	// 淘汰后链仍然可校验（起点允许 Prev 为空）。
	vres, err := s.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !vres.OK {
		t.Fatalf("verify after eviction = %+v", vres)
	}

	// Records 必须随整段淘汰一起下降，并与磁盘上真实剩余的条数一致。
	var onDisk uint64
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			onDisk += countRecords(filepath.Join(dir, e.Name()))
		}
	}
	if st.Records != onDisk {
		t.Fatalf("stats.records = %d, on disk = %d", st.Records, onDisk)
	}
	if st.Records == st.Appended {
		t.Fatalf("records = %d equals appended; eviction did not adjust the count", st.Records)
	}
}

// TestSegmentRotation 验证单段上限生效。
func TestSegmentRotation(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{
		Dir: dir, MaxBytes: 1 << 20, SegmentBytes: 1 << 10, MaxAge: 24 * time.Hour,
	})
	appendN(t, s, 100, "alice")

	ents, _ := os.ReadDir(dir)
	segs := 0
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			segs++
		}
	}
	if segs < 3 {
		t.Fatalf("segments = %d, want at least 3 (rotation not working)", segs)
	}
}

// TestDirAndFileMode 验证审计文件不是所有人都能读。
//
// 只在会保留权限位的文件系统上断言：容器卷、FAT/exFAT 挂载点会忽略 0600，
// 在那里断言会得到一条与代码无关的失败。
func TestDirAndFileMode(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(probe); err == nil && info.Mode().Perm() != 0o600 {
		t.Skipf("filesystem does not preserve permission bits (probe mode %o)", info.Mode().Perm())
	}
	s := openStore(t, Options{Dir: dir})
	appendN(t, s, 1, "alice")

	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".ndjson") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("%s mode = %o, want 600", e.Name(), mode)
		}
	}
}

// TestAppendAfterCloseFails 验证关闭后不再悄悄丢弃记录。
func TestAppendAfterCloseFails(t *testing.T) {
	s := openStore(t, Options{})
	_ = s.Close()
	if _, err := s.Append(Record{Action: "a"}); err == nil {
		t.Fatal("append after close succeeded")
	}
}

// TestRecordTimesAreUTC 保证对外时间戳统一 UTC（规范 §2.1）。
func TestRecordTimesAreUTC(t *testing.T) {
	s := openStore(t, Options{})
	loc := time.FixedZone("CST", 8*3600)
	rec, err := s.Append(Record{Action: "a", Time: time.Now().In(loc)})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Time.Location() != time.UTC {
		t.Fatalf("stored time location = %v, want UTC", rec.Time.Location())
	}
	if _, offset := rec.Time.Zone(); offset != 0 {
		t.Fatalf("stored time offset = %d, want 0", offset)
	}
}

// TestDetailKeysAreCanonical 验证 Detail 顺序不影响哈希（否则同一份数据
// 两次写入会得到不同 hash，链校验随机失败）。
func TestDetailKeysAreCanonical(t *testing.T) {
	a := Record{Seq: 1, Time: time.Unix(1, 0).UTC(), User: "u", Action: "a",
		Detail: map[string]string{"b": "2", "a": "1", "c": "3"}}
	b := Record{Seq: 1, Time: time.Unix(1, 0).UTC(), User: "u", Action: "a",
		Detail: map[string]string{"c": "3", "a": "1", "b": "2"}}
	if chainHash(a) != chainHash(b) {
		t.Fatal("hash depends on map iteration order")
	}
}

// TestHashFieldSeparatorInjection 防止「值里塞分隔符」构造出碰撞。
func TestHashFieldSeparatorInjection(t *testing.T) {
	a := Record{Seq: 1, Time: time.Unix(1, 0).UTC(), User: "ab", Action: "c"}
	b := Record{Seq: 1, Time: time.Unix(1, 0).UTC(), User: "a", Action: "bc"}
	if chainHash(a) == chainHash(b) {
		t.Fatal("field boundary is not encoded; concatenation collision possible")
	}
}

// TestStatsReportsWatermarks 验证水位字段。
func TestStatsReportsWatermarks(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 3, "alice")

	st := s.Stats()
	if st.Records != 3 || st.Appended != 3 || st.LastSeq != 3 {
		t.Fatalf("stats = %+v", st)
	}
	if st.Oldest.IsZero() || st.Newest.IsZero() {
		t.Fatalf("watermarks = %+v", st)
	}
	if st.Segments != 1 {
		t.Fatalf("segments = %d, want 1", st.Segments)
	}

	// 重启后水位必须仍然准确：Records 反映磁盘上的记录数，Appended 只反映
	// 本进程写过多少。把两者混用，会让「审计还在工作吗」在每次重启后归零。
	dir := s.Dir()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := openStore(t, Options{Dir: dir})
	st2 := s2.Stats()
	if st2.Records != 3 || st2.Appended != 0 || st2.LastSeq != 3 {
		t.Fatalf("stats after reopen = %+v", st2)
	}
}

// TestEncodeDecodeRoundTrip 保证写出去的行能被原样读回来。
func TestEncodeDecodeRoundTrip(t *testing.T) {
	rec := Record{
		Seq: 7, Time: time.Unix(1700000000, 123456789).UTC(),
		User: "alice", Role: "admin", Action: "point.write", Target: "plc/reg0",
		Result: ResultOK, Code: "", Message: "", Remote: "127.0.0.1:5000",
		RequestID: "req-1", Detail: map[string]string{"value": "42"},
		Prev: "abc", Hash: "def",
	}
	line, err := encodeRecord(rec)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeRecord(line)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(rec)
	b, _ := json.Marshal(got)
	if string(a) != string(b) {
		t.Fatalf("round trip mismatch:\n%s\n%s", a, b)
	}
}

// TestEmptyDirIsAnError 验证目录必填（否则会在进程 cwd 里写出一堆文件）。
func TestEmptyDirIsAnError(t *testing.T) {
	if _, err := Open(Options{Dir: "   "}); err == nil {
		t.Fatal("empty dir accepted")
	}
}

// TestSinceReturnsRecordsAfterCursor 守护 Seq 游标读取的正向语义：
// 严格大于 after 的记录按 Seq 升序返回，数量受 limit 约束。
func TestSinceReturnsRecordsAfterCursor(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 5, "u1")

	recs, err := s.Since(0, 100)
	if err != nil {
		t.Fatalf("Since: %v", err)
	}
	if len(recs) != 5 {
		t.Fatalf("got %d records, want 5", len(recs))
	}
	for i, r := range recs {
		if r.Seq != uint64(i+1) {
			t.Fatalf("recs[%d].Seq = %d, want %d (ascending)", i, r.Seq, i+1)
		}
	}

	// 游标之后：只应拿到 Seq > 2 的三条。
	recs, err = s.Since(2, 100)
	if err != nil {
		t.Fatalf("Since: %v", err)
	}
	if len(recs) != 3 || recs[0].Seq != 3 {
		t.Fatalf("Since(2) = %+v, want seq 3,4,5", seqs(recs))
	}

	// limit 截断。
	recs, _ = s.Since(0, 2)
	if len(recs) != 2 || recs[1].Seq != 2 {
		t.Fatalf("Since(0,2) = %+v, want seq 1,2", seqs(recs))
	}
}

// TestSinceAfterLastReturnsEmpty 守护游标追平：after >= 末条 Seq 时返回空，
// 外发循环据此判断「本轮发完」。
func TestSinceAfterLastReturnsEmpty(t *testing.T) {
	s := openStore(t, Options{})
	appendN(t, s, 3, "u1")
	recs, err := s.Since(3, 100)
	if err != nil {
		t.Fatalf("Since: %v", err)
	}
	if len(recs) != 0 {
		t.Fatalf("Since(3) = %d records, want 0", len(recs))
	}
}

// TestSinceSpansSegments 守护「整段都已在游标之前」的跳过逻辑：写入足够多
// 记录触发分段，游标落在中段时仍能拿到后续段里的记录（firstSeq/lastSeq 边界
// 一旦算错，就会错误跳过仍有新记录的段）。
func TestSinceSpansSegments(t *testing.T) {
	s := openStore(t, Options{SegmentBytes: 2048})
	appendN(t, s, 40, "u1") // 必然跨越多个段

	last := s.Stats().LastSeq
	if last != 40 {
		t.Fatalf("LastSeq = %d, want 40", last)
	}
	// 从 20 之后续发，应恰好拿到 21..40。
	recs, err := s.Since(20, 1000)
	if err != nil {
		t.Fatalf("Since: %v", err)
	}
	if len(recs) != 20 || recs[0].Seq != 21 || recs[len(recs)-1].Seq != 40 {
		t.Fatalf("Since(20) spans %d..%d, want 21..40", firstSeq(recs), lastSeq(recs))
	}
}

func seqs(recs []Record) []uint64 {
	out := make([]uint64, len(recs))
	for i, r := range recs {
		out[i] = r.Seq
	}
	return out
}

func firstSeq(recs []Record) uint64 {
	if len(recs) == 0 {
		return 0
	}
	return recs[0].Seq
}

func lastSeq(recs []Record) uint64 {
	if len(recs) == 0 {
		return 0
	}
	return recs[len(recs)-1].Seq
}

// TestAuditDirMode 钉住审计目录权限为 0o700：段文件是 0o600，但目录若宽松到
// 0o755 会让同机其它用户列出全部审计文件名与元数据。用不存在的子目录让 Open
// 真正创建它（MkdirAll 的权限位才会生效）。
func TestAuditDirMode(t *testing.T) {
	base := t.TempDir()
	// 探测文件系统是否保留权限位；不保留（如某些容器 FS）则跳过，避免假失败。
	probe := filepath.Join(base, "probe")
	if err := os.WriteFile(probe, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(probe); err == nil && info.Mode().Perm() != 0o700 {
		t.Skipf("filesystem does not preserve permission bits (probe mode %o)", info.Mode().Perm())
	}

	dir := filepath.Join(base, "audit") // 不存在 → Open 以 0o700 创建
	s := openStore(t, Options{Dir: dir})
	defer s.Close()

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Fatalf("audit dir mode = %o, want 700", mode)
	}
}

// TestVerifyLocalBoundary 钉住本地审计链的能力边界，是等保对照表 1.3 b)
// 登记为「◐」而非「✓」的代码证据。本次新增锚点后，边界已从「删尾/整份删除
// 也返回 OK」收窄为：
//
//   - 已发现的：记录之间篡改/跳号（TestVerifyDetectsTampering /
//     TestVerifyDetectsDeletedRecord）、**删尾**与**整份删除**（锚点 audit.anchor.json
//     指向的 seq/hash 在现存记录里找不到）；
//   - 仍未发现的：**删头**（剩下的仍自洽，本机不知道原本从哪条开始）、以及
//     「记录 + 锚点一起回滚到某历史真实状态」的截断/回滚攻击；未配密钥时，
//     有写权限者还可整条重算链并把锚点一并改写（无密钥锚点无 MAC）。
//
// 真正的「防删除/防伪造」兜底是：配 UIC_AUDIT_CHAIN_KEY（HMAC 链 + MAC 锚点）
// 让伪造不可行，以及站外集中审计（Forwarder 的 Seq 游标 + uic_audit_forward_gap
// + 收集端 append-only 且与主机隔离）让截断/回滚可见。
//
// 若将来给本地审计加了外部单调锚点（如收集端回传已确认 Seq 再校验），本测试会
// 变红——届时请把对照表该行升格并改写本测试，不要凭空放宽断言。
func TestVerifyLocalBoundary(t *testing.T) {
	// probe 用一组新记录验证「保留/删除若干行后 Verify 是否仍 OK」。
	// names 说明被删的是哪部分，wantOK 记录当前诚实边界。
	cases := []struct {
		name   string
		keep   func([]string) []string
		wantOK bool
		reason string
	}{
		// 锚点仍指向被删的那条 → 锚点 seq 超过现存最大 seq → 抓住。
		{"删尾（最后一条）", func(l []string) []string { return l[:3] }, false, "tail records deleted"},
		// 删头后剩下的仍是一条自洽的链（首条不做 seq/prev 校验），本地不可检测。
		{"删头（最前一条）", func(l []string) []string { return l[1:] }, true, ""},
		// 整份删除 → 锚点指向的记录一条都不存在 → 抓住。
		{"整份删除", func(l []string) []string { return nil }, false, "tail records deleted"},
		// 删中间仍然会被序号跳空抓住——证明这套链不是完全不设防。
		{"删中间（保留首尾）", func(l []string) []string { return append(l[:1:1], l[2:]...) }, false, "seq gap"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 每个用例独立目录，避免相互污染。
			d := t.TempDir()
			s := openStore(t, Options{Dir: d})
			appendN(t, s, 4, "alice")
			_ = s.Close()

			// 找出该目录下的段文件并改写。
			ents, _ := os.ReadDir(d)
			var path string
			for _, e := range ents {
				if strings.HasSuffix(e.Name(), ".ndjson") {
					path = filepath.Join(d, e.Name())
				}
			}
			if path == "" {
				t.Fatal("no audit segment found")
			}
			raw, _ := os.ReadFile(path)
			lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
			kept := tc.keep(lines)
			_ = os.WriteFile(path, []byte(strings.Join(kept, "\n")+"\n"), 0o600)

			s2, err := Open(Options{Dir: d, SegmentBytes: 64 << 10, MaxBytes: 1 << 20, MaxAge: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			defer s2.Close()
			res, err := s2.Verify()
			if err != nil {
				t.Fatal(err)
			}
			if res.OK != tc.wantOK {
				t.Fatalf("Verify.OK = %v, want %v (reason=%q) —— 若本地链新增了外部锚点检测，请同步更新对照表 1.3 b) 与注释",
					res.OK, tc.wantOK, res.Reason)
			}
			if tc.reason != "" && !strings.Contains(res.Reason, tc.reason) {
				t.Fatalf("reason = %q, want contains %q", res.Reason, tc.reason)
			}
		})
	}
}

// TestAppendBoundsRecordFields 守护存储层的「单条记录有界」兜底：审计字段大多
// 来自客户端（点位名、命令参数、确认人、请求 ID、被吊销用户……），仅受请求体
// 上限约束。一条数 MB 的记录会挤占真实审计的保留窗口（等保「审计记录保护」
// 的可用性面）并放大内存；命令 params 还可能是数万个键、逐个成 Detail 条目。
// 这里用超大且「第 N 字节劈开多字节字符」的字段，断言 Append 落盘前把它们截到
// 上界、保留合法 UTF-8、Detail 条目数被封顶并标注丢弃计数，且哈希链仍能通过
// Verify（劈开多字节字符若原样落盘会因 json.Marshal 的 U+FFFD 替换导致假断链）。
func TestAppendBoundsRecordFields(t *testing.T) {
	s := openStore(t, Options{})

	// target 的第 1024 字节正好劈开一个 3 字节汉字（1023 个 t + 中）。
	target := strings.Repeat("t", 1023) + "中" + strings.Repeat("t", 100)
	detail := map[string]string{}
	for i := 0; i < 100; i++ {
		key := "k" + itoa3(i)
		if i == 0 {
			// Detail 的键同样来自客户端（命令 params 的 "param."+k，k 完全由
			// 请求体决定），也必须按 rune 边界截到上界。构造「第 128 字节正好
			// 劈开一个 3 字节汉字」的键：前缀 1+126=127 字节后接汉字，尾部再
			// 补足到上界之上，这样不截断时长度一定越界、截断后必须仍是合法
			// UTF-8。键以 "0" 开头，排序后在保留窗口内。
			key = "0" + strings.Repeat("k", 126) + "中" + strings.Repeat("t", 20)
		}
		detail[key] = strings.Repeat("v", 1000)
	}
	rec := Record{
		User:      strings.Repeat("u", 5000),
		Role:      strings.Repeat("r", 5000),
		Action:    "point.write",
		Target:    target,
		Result:    ResultOK,
		Message:   strings.Repeat("m", 5000),
		Remote:    strings.Repeat("o", 5000),
		RequestID: strings.Repeat("q", 5000),
		Detail:    detail,
	}
	if _, err := s.Append(rec); err != nil {
		t.Fatalf("append: %v", err)
	}
	// 追加一条正常记录，验证「有界记录」与「普通记录」能接成一条合法链。
	if _, err := s.Append(Record{Action: "test.small", Result: ResultOK}); err != nil {
		t.Fatalf("append small: %v", err)
	}

	res, err := s.Query(Filter{Limit: 10})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	var got *Record
	for i := range res.Items {
		if res.Items[i].Action == "point.write" {
			got = &res.Items[i]
			break
		}
	}
	if got == nil {
		t.Fatal("bounded record not found")
	}
	mark := len(auditTruncMark)
	check := func(name, v string, max int) {
		t.Helper()
		if len(v) > max+mark {
			t.Fatalf("%s not bounded: %d bytes (max %d)", name, len(v), max)
		}
		if !utf8.ValidString(v) {
			t.Fatalf("%s is not valid UTF-8: %q", name, v)
		}
	}
	check("user", got.User, maxAuditUserLen)
	check("role", got.Role, maxAuditRoleLen)
	check("target", got.Target, maxAuditTargetLen)
	check("message", got.Message, maxAuditMessageLen)
	check("remote", got.Remote, maxAuditRemoteLen)
	check("requestId", got.RequestID, maxAuditRequestIDLen)

	// Detail 条目数封顶：保留前 maxAuditDetailCount 条 + 一条丢弃计数标记。
	if len(got.Detail) != maxAuditDetailCount+1 {
		t.Fatalf("detail entries = %d, want %d", len(got.Detail), maxAuditDetailCount+1)
	}
	if got.Detail[detailTruncatedKey] != strconv.Itoa(100-maxAuditDetailCount) {
		t.Fatalf("detail_truncated = %q, want %d", got.Detail[detailTruncatedKey], 100-maxAuditDetailCount)
	}
	for k, v := range got.Detail {
		if k == detailTruncatedKey {
			continue
		}
		if len(k) > maxAuditDetailKeyLen+mark {
			t.Fatalf("detail key not bounded: %d bytes (max %d)", len(k), maxAuditDetailKeyLen)
		}
		if !utf8.ValidString(k) {
			t.Fatalf("detail key is not valid UTF-8: %q", k)
		}
		if len(v) > maxAuditDetailValLen+mark {
			t.Fatalf("detail[%q] value not bounded: %d bytes", k, len(v))
		}
		if !utf8.ValidString(v) {
			t.Fatalf("detail[%q] not valid UTF-8", k)
		}
	}

	// 最强断言：劈开的多字节字符若原样落盘会让链校验失败；有界+合法 UTF-8 后必须 OK。
	vr, err := s.Verify()
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !vr.OK {
		t.Fatalf("chain broken by bounded record: %s (brokenAt=%d)", vr.Reason, vr.BrokenAt)
	}
}

// itoa3 把 0..999 格式化成 3 位定宽字符串，保证 Detail 键排序稳定。
func itoa3(i int) string {
	s := strconv.Itoa(i)
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}
