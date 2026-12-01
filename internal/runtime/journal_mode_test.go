package runtime

// journal_mode_test.go 守护 journal.ndjson 的落盘权限（等保 1.6 c 剩余信息保护）。
//
// journal 是设备遥测的本地留痕，与 history 段、outbox WAL、应用日志同源；后三者
// 都已收紧到 0o600，journal 此前漏在 0o644——同机其它用户能读到「哪些设备/点位
// 在何时变化」。这里钉住 0o600，防止回退。

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJournalFileMode(t *testing.T) {
	base := t.TempDir()
	// 探测文件系统是否保留权限位；不保留则跳过。
	probe := filepath.Join(base, "probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(probe); err == nil && info.Mode().Perm() != 0o600 {
		t.Skipf("filesystem does not preserve permission bits (probe mode %o)", info.Mode().Perm())
	}

	dir := filepath.Join(base, "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// minimalAuditConfig 打开 storage.journal。
	path := writeConfig(t, dir, minimalAuditConfig(dir))
	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer func() { _ = rt.Stop(5 * time.Second) }()

	info, err := os.Stat(filepath.Join(dir, "journal.ndjson"))
	if err != nil {
		t.Fatalf("journal file not created: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("journal file mode = %o, want 600", mode)
	}
}
