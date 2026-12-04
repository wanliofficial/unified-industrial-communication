package outbox

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTemp(t *testing.T, opt Options) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, opt)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return s, dir
}

func enqueueN(t *testing.T, s *Store, n int, now time.Time) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := s.Enqueue("s1", fmt.Sprintf("k%d", i), []byte(fmt.Sprintf(`{"i":%d}`, i)), now); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
}

func TestEnqueuePendingAck(t *testing.T) {
	s, dir := openTemp(t, Options{Sync: true})
	defer s.Close()
	now := time.Now()
	enqueueN(t, s, 3, now)

	st := s.Stats()
	if len(st) != 1 || st[0].Pending != 3 {
		t.Fatalf("stats = %+v", st)
	}
	recs, err := s.Pending("s1", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 3 {
		t.Fatalf("pending = %d", len(recs))
	}
	for i, r := range recs {
		if r.Seq != uint64(i+1) {
			t.Fatalf("seq[%d] = %d", i, r.Seq)
		}
		if string(r.Data) != fmt.Sprintf(`{"i":%d}`, i) {
			t.Fatalf("data[%d] = %s", i, r.Data)
		}
	}
	if err := s.Ack("s1", recs[1].Seq); err != nil {
		t.Fatal(err)
	}
	recs, _ = s.Pending("s1", 10, now)
	if len(recs) != 1 || recs[0].Seq != 3 {
		t.Fatalf("after ack: %+v", recs)
	}
	if st := s.Stats()[0]; st.Delivered != 2 || st.Pending != 1 {
		t.Fatalf("stats after ack = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(dir, "s1.cursor")); err != nil {
		t.Fatalf("cursor file missing: %v", err)
	}
}

// 未确认的消息必须在重启后重放（至少一次语义）。
func TestReplayAfterRestart(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	s, err := Open(dir, Options{Sync: true})
	if err != nil {
		t.Fatal(err)
	}
	enqueueN(t, s, 5, now)
	recs, _ := s.Pending("s1", 10, now)
	if len(recs) != 5 {
		t.Fatalf("pending = %d", len(recs))
	}
	if err := s.Ack("s1", recs[1].Seq); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(dir, Options{Sync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	recs, err = s2.Pending("s1", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 3 {
		t.Fatalf("after restart pending = %d, want 3", len(recs))
	}
	if recs[0].Seq != 3 {
		t.Fatalf("first replay seq = %d, want 3", recs[0].Seq)
	}
	// 继续追加时序号不能回退。
	seq, err := s2.Enqueue("s1", "new", []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if seq != 6 {
		t.Fatalf("next seq = %d, want 6", seq)
	}
}

// 崩溃留下的半行既不能被当作有效记录，也不能阻塞后续写入。
func TestRepairsTruncatedTail(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	s, err := Open(dir, Options{Sync: true})
	if err != nil {
		t.Fatal(err)
	}
	enqueueN(t, s, 2, now)
	s.Close()

	path := filepath.Join(dir, "s1.wal")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"sink":"s1","seq":3,"key":"trunc`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	s2, err := Open(dir, Options{Sync: true})
	if err != nil {
		t.Fatalf("reopen after truncation: %v", err)
	}
	defer s2.Close()
	recs, err := s2.Pending("s1", 10, now)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("pending = %d, want 2", len(recs))
	}
	if _, err := s2.Enqueue("s1", "after", []byte(`{}`), now); err != nil {
		t.Fatalf("append after truncated tail: %v", err)
	}
	recs, err = s2.Pending("s1", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 3 || string(recs[2].Data) != `{}` {
		t.Fatalf("tail append broken: %+v", recs)
	}
}

// Pending 遇到批次「中段」的损坏记录时，不能连带丢掉它前面那条好且未确认
// 的记录，更不能在没有任何 Ack 的情况下推进 cursorSeq。
//
// 旧实现遇到损坏记录调 dropHead，而 dropHead 只删队头：损坏的在 seq2 时，
// 被删的是 seq1（好记录），cursorSeq 前进到 1。若此刻崩溃，重启后 scan 会
// 跳过 seq <= cursorSeq 的记录，seq1 永久丢失——违反 at-least-once。损坏
// 记录只是「读不出」，不是「已送达」，不应带走别的好记录。
func TestCorruptMidBatchKeepsGoodRecords(t *testing.T) {
	s, dir := openTemp(t, Options{Sync: true})
	defer s.Close()
	now := time.Now()
	enqueueN(t, s, 3, now) // seq 1,2,3

	k := s.sinks["s1"]
	mid := k.entries[1] // seq2，非队头
	f, err := os.OpenFile(filepath.Join(dir, "s1.wal"), os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte("x"), int(mid.n)), mid.off); err != nil {
		t.Fatal(err)
	}
	f.Close()

	recs, err := s.Pending("s1", 10, now)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(recs) != 2 || recs[0].Seq != 1 || recs[1].Seq != 3 {
		t.Fatalf("pending seqs = %v, want [1 3]", recordSeqs(recs))
	}
	st := s.Stats()[0]
	if st.CursorSeq != 0 {
		t.Fatalf("cursor advanced without Ack: cursorSeq=%d", st.CursorSeq)
	}
	if st.Dropped["corrupt"] != 1 {
		t.Fatalf("corrupt drop not counted: %+v", st.Dropped)
	}

	// 好记录 seq1 必须仍在队列，下一次 Pending 仍能取到（未被投递确认）。
	recs2, err := s.Pending("s1", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range recs2 {
		if r.Seq == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("good un-acked seq1 was dropped: second pending = %v", recordSeqs(recs2))
	}

	// Ack seq1 之后，位点才推进，且只剩 seq3。
	if err := s.Ack("s1", 1); err != nil {
		t.Fatal(err)
	}
	recs3, _ := s.Pending("s1", 10, now)
	if len(recs3) != 1 || recs3[0].Seq != 3 {
		t.Fatalf("after ack: %v, want [3]", recordSeqs(recs3))
	}
}

// TestNeverAckedSinkStaysBounded 钉住「下游长期不可达、从不 Ack」时队列仍然
// 有界：enforce 丢弃旧记录只推进 head，被丢记录仍占 entries 索引与 WAL 字节；
// 若不在死记录过半时压缩，entries 与文件会随入队次数无界增长，MaxRecords/
// MaxBytes 只约束了存活记录、约束不住这份死空间（边缘网关连续数月宕一个
// sink 即可吃掉数十 MB 内存与数百 MB 磁盘）。
func TestNeverAckedSinkStaysBounded(t *testing.T) {
	s, _ := openTemp(t, Options{MaxRecords: 100})
	defer s.Close()
	now := time.Now()
	payload := bytes.Repeat([]byte("x"), 200)
	const total = 30000
	for i := 0; i < total; i++ {
		if _, err := s.Enqueue("s1", "k", payload, now); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
	k := s.sinks["s1"]
	if got := int64(len(k.entries) - k.head); got != 100 {
		t.Fatalf("live entries = %d, want 100", got)
	}
	// 死记录压缩阈值 1 MiB、存活集约 100*350B≈35KB：索引应远小于入队总数。
	if len(k.entries) > 15000 {
		t.Fatalf("entries index grew without ack: %d (enqueued %d)", len(k.entries), total)
	}
	// WAL 应稳定在「一个死记录下限 + 存活集」量级，而不是随入队线性增长。
	if k.fileSize > 3<<20 {
		t.Fatalf("wal grew without ack: %d bytes", k.fileSize)
	}
	// 压缩不能伤到存活记录：最近一条必须还在，且能完整读出。
	recs, err := s.Pending("s1", 200, now)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(recs) != 100 {
		t.Fatalf("pending = %d, want 100", len(recs))
	}
	if recs[len(recs)-1].Seq != total {
		t.Fatalf("newest record lost: last seq = %d, want %d", recs[len(recs)-1].Seq, total)
	}
	if !bytes.Equal(recs[len(recs)-1].Data, payload) {
		t.Fatal("payload corrupted after compaction")
	}
}

func recordSeqs(recs []Record) []uint64 {
	out := make([]uint64, len(recs))
	for i, r := range recs {
		out[i] = r.Seq
	}
	return out
}

func TestCountCapDropsOldest(t *testing.T) {
	s, _ := openTemp(t, Options{Sync: true, MaxRecords: 3})
	defer s.Close()
	now := time.Now()
	enqueueN(t, s, 10, now)

	st := s.Stats()[0]
	if st.Pending != 3 {
		t.Fatalf("pending = %d, want 3", st.Pending)
	}
	if st.Dropped["count"] != 7 {
		t.Fatalf("dropped = %+v", st.Dropped)
	}
	recs, _ := s.Pending("s1", 10, now)
	if len(recs) != 3 || recs[0].Seq != 8 {
		t.Fatalf("kept = %+v", recs)
	}
}

func TestSizeCapDropsOldest(t *testing.T) {
	// 每条记录约 60+ 字节；限制 200 字节只应保留 2-3 条。
	s, _ := openTemp(t, Options{Sync: true, MaxBytes: 200})
	defer s.Close()
	now := time.Now()
	enqueueN(t, s, 10, now)

	st := s.Stats()[0]
	if st.PendingBytes > 200 {
		t.Fatalf("bytes = %d, want <= 200", st.PendingBytes)
	}
	if st.Dropped["size"] == 0 {
		t.Fatalf("expected size drops, got %+v", st.Dropped)
	}
	if st.Pending == 0 {
		t.Fatal("size cap must keep newest records")
	}
}

func TestTTLDropsExpired(t *testing.T) {
	s, _ := openTemp(t, Options{Sync: true, TTL: time.Second})
	defer s.Close()
	old := time.Now().Add(-time.Hour)
	enqueueN(t, s, 2, old)
	// 过期判定在 Pending 时执行（Stats 是只读快照）。
	if _, err := s.Pending("s1", 10, time.Now()); err != nil {
		t.Fatal(err)
	}
	if st := s.Stats()[0]; st.Pending != 0 || st.Dropped["ttl"] != 2 {
		t.Fatalf("stats = %+v", st)
	}
	now := time.Now()
	enqueueN(t, s, 2, now)
	if st := s.Stats()[0]; st.Pending != 2 {
		t.Fatalf("fresh records must survive, got %+v", st)
	}
}

// 已确认记录超过一半且超过 256 条时压缩 WAL。
func TestCompaction(t *testing.T) {
	s, dir := openTemp(t, Options{Sync: true})
	defer s.Close()
	now := time.Now()
	enqueueN(t, s, 400, now)
	before, err := os.Stat(filepath.Join(dir, "s1.wal"))
	if err != nil {
		t.Fatal(err)
	}
	recs, err := s.Pending("s1", 400, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 400 {
		t.Fatalf("pending = %d", len(recs))
	}
	if err := s.Ack("s1", recs[299].Seq); err != nil {
		t.Fatal(err)
	}
	if before.Size() == 0 {
		t.Fatal("wal should not be empty")
	}
	remaining, err := s.Pending("s1", 400, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 100 {
		t.Fatalf("remaining = %d, want 100", len(remaining))
	}
	if remaining[0].Seq != 301 {
		t.Fatalf("first remaining = %d", remaining[0].Seq)
	}
	after, _ := os.Stat(filepath.Join(dir, "s1.wal"))
	if after.Size() >= before.Size() {
		t.Fatalf("compaction did not shrink: %d -> %d", before.Size(), after.Size())
	}
	// 压缩后仍可继续写入，且位点正确。
	if _, err := s.Enqueue("s1", "post", []byte(`{}`), now); err != nil {
		t.Fatal(err)
	}
	remaining, _ = s.Pending("s1", 400, now)
	if len(remaining) != 101 || remaining[100].Seq != 401 {
		t.Fatalf("post-compaction append broken: len=%d", len(remaining))
	}
}

func TestDropBefore(t *testing.T) {
	s, _ := openTemp(t, Options{Sync: true})
	defer s.Close()
	base := time.Now()
	for i := 0; i < 4; i++ {
		if _, err := s.Enqueue("s1", "k", []byte(`{}`), base.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.DropBefore("s1", base.Add(2*time.Second)); n != 2 {
		t.Fatalf("dropped = %d, want 2", n)
	}
	if st := s.Stats()[0]; st.Pending != 2 || st.Dropped["manual"] != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestMultipleSinksAreIndependent(t *testing.T) {
	s, _ := openTemp(t, Options{Sync: true})
	defer s.Close()
	now := time.Now()
	enqueueN(t, s, 2, now)
	for i := 0; i < 3; i++ {
		if _, err := s.Enqueue("s2", "k", []byte(`{}`), now); err != nil {
			t.Fatal(err)
		}
	}
	recs1, _ := s.Pending("s1", 10, now)
	if len(recs1) != 2 {
		t.Fatalf("s1 pending = %d", len(recs1))
	}
	// ack s1 不应影响 s2。
	_ = s.Ack("s1", recs1[0].Seq)
	recs2, _ := s.Pending("s2", 10, now)
	if len(recs2) != 3 {
		t.Fatalf("s2 pending = %d", len(recs2))
	}
	if got := s.Sinks(); len(got) != 2 || got[0] != "s1" || got[1] != "s2" {
		t.Fatalf("sinks = %v", got)
	}
}

func TestClosedStoreRejectsWrites(t *testing.T) {
	s, _ := openTemp(t, Options{})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enqueue("s1", "k", []byte(`{}`), time.Now()); err != ErrClosed {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	if _, err := s.Pending("s1", 1, time.Now()); err != ErrClosed {
		t.Fatalf("pending err = %v, want ErrClosed", err)
	}
	if err := s.Flush(); err != ErrClosed {
		t.Fatalf("flush err = %v, want ErrClosed", err)
	}
}

// TestDirAndFileMode 钉住 outbox 目录 0o700、WAL 段文件 0o600：WAL 里是断网
// 时尚未投递的北向载荷（发往 MQTT/Sparkplug 的设备读数），目录若 0o755 会让
// 同机其它用户列出全部 WAL 文件名与游标元数据。与 internal/audit /
// internal/history 同姿势。FS 不保留权限位时（如某些容器 FS）skip。
func TestDirAndFileMode(t *testing.T) {
	base := t.TempDir()
	// 探测文件系统是否保留权限位；不保留则跳过。
	probe := filepath.Join(base, "probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(probe); err == nil && info.Mode().Perm() != 0o600 {
		t.Skipf("filesystem does not preserve permission bits (probe mode %o)", info.Mode().Perm())
	}

	dir := filepath.Join(base, "outbox") // 不存在 → Open 以 0o700 创建
	s, err := Open(dir, Options{Sync: true})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := s.Enqueue("s1", "k0", []byte(`{"i":0}`), time.Now()); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Fatalf("outbox dir mode = %o, want 700", mode)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".wal") {
			continue // .cursor 走 atomicWrite 的 CreateTemp，本就是 0o600
		}
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		if mode := fi.Mode().Perm(); mode != 0o600 {
			t.Fatalf("%s mode = %o, want 600", e.Name(), mode)
		}
	}
}
