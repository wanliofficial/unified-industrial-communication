package enip

import (
	"context"
	"fmt"
	"testing"

	enipcodec "uic/internal/codec/enip"
	enipsim "uic/internal/sim/enip"
)

// TestBrowseAll 锁定：包级 Browse 能枚举全部符号（含分页）。
func TestBrowseAll(t *testing.T) {
	srv := newSim(t)
	var syms []enipcodec.BrowseEntry
	for i := 0; i < 20; i++ { // > pageSize(8)，强制分页
		syms = append(syms, enipcodec.BrowseEntry{
			InstanceID: uint32(i + 1), Name: fmt.Sprintf("TAG_%02d", i),
			TypeCode: 0x00C4, ExternalAccess: 0,
		})
	}
	srv.SetSymbols(syms)

	entries, err := Browse(context.Background(), deviceInfoConfig(srv.Addr()), "")
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if len(entries) != 20 {
		t.Fatalf("expected 20 symbols, got %d", len(entries))
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if seen[e.Name] {
			t.Fatalf("duplicate symbol %q", e.Name)
		}
		seen[e.Name] = true
	}
}

// TestBrowseProgramFilter 锁定：按程序名过滤，External Access=None 的符号
// 仍列出并标注（不静默丢弃）。
func TestBrowseProgramFilter(t *testing.T) {
	srv := newSim(t)
	srv.SetSymbols([]enipcodec.BrowseEntry{
		{InstanceID: 1, Name: "Program:Main.local1", TypeCode: 0x00C2, ExternalAccess: 0},
		{InstanceID: 2, Name: "Program:Main.secret", TypeCode: 0x00C2, ExternalAccess: 3},
		{InstanceID: 3, Name: "Program:Other.remote", TypeCode: 0x00C2, ExternalAccess: 0},
		{InstanceID: 4, Name: "ControllerTag", TypeCode: 0x00C4, ExternalAccess: 2},
	})
	entries, err := Browse(context.Background(), deviceInfoConfig(srv.Addr()), "Main")
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 Main symbols, got %d: %+v", len(entries), entries)
	}
	foundNone := false
	for _, e := range entries {
		if e.Name == "Program:Main.secret" && e.ExternalAccess == 3 {
			foundNone = true
		}
	}
	if !foundNone {
		t.Fatalf("External Access=None symbol missing: %+v", entries)
	}
}

// TestBrowseStallTerminates 锁定 V6：设备游标停滞时主站停止并返回已有符号，
// 而不是死循环到 maxBrowsePages。
func TestBrowseStallTerminates(t *testing.T) {
	srv := newSim(t)
	srv.SetStallBrowse(true)
	srv.SetSymbols([]enipcodec.BrowseEntry{
		{InstanceID: 1, Name: "T1"}, {InstanceID: 2, Name: "T2"},
	})
	entries, err := Browse(context.Background(), deviceInfoConfig(srv.Addr()), "")
	if err != nil {
		t.Fatalf("Browse with stall should still return: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 symbols on stall, got %d", len(entries))
	}
}

var _ = enipcodec.SymbolObjectClass
var _ = enipsim.NewServer
