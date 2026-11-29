package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"testing"
)

// newDiagHarness 起一个最小运行时（虚拟设备 + 报警），供诊断工件测试复用。
// 复用 alarm_test.go 的 newAlarmHarness 配置骨架，但只保留一个设备/一条规则，
// 让 box/hist/alarms 子系统的存在性可控（通过 mutate 增删配置块）。
func newDiagHarness(t *testing.T) *harness {
	t.Helper()
	return newAlarmHarness(t, func(cfg map[string]any) {
		// newAlarmHarness 已含 channels/devices/alarms，这里不再增删，
		// 诊断工件测试只关心「9 个合法名都有内容、未知名报错、bundle 回归」。
	})
}

// coreArtifactNames 是无条件存在的工件（不依赖可选子系统）。
var coreArtifactNames = []string{
	"manifest", "config.redacted", "metrics", "logs", "health", "devices", "alarms",
}

// optionalArtifactBySubsys 把可选工件名映射到其对应的子系统启用信号：
// key=工件名，val=「该子系统是否已启用」的判定。未启用时端点须报错而非空文件。
var optionalArtifactBySubsys = map[string]func(*Runtime) bool{
	"outbox":  func(r *Runtime) bool { return r.box != nil },
	"history": func(r *Runtime) bool { return r.hist != nil },
}

// TestDiagnosticsArtifactNames 验证每个合法工件名都有正确行为：无条件工件返回
// 非空内容；可选工件在子系统启用时返回非空内容、未启用时报错（而非空文件冒充数据）。
func TestDiagnosticsArtifactNames(t *testing.T) {
	h := newDiagHarness(t)
	ctx := context.Background()

	for _, name := range coreArtifactNames {
		t.Run(name, func(t *testing.T) {
			data, err := h.rt.DiagnosticsArtifact(ctx, name)
			if err != nil {
				t.Fatalf("DiagnosticsArtifact(%q) error = %v", name, err)
			}
			if len(data) == 0 {
				t.Fatalf("DiagnosticsArtifact(%q) returned empty content", name)
			}
		})
	}

	// 本最小运行时未启用 outbox/history：这两个工件必须报错，不得返回空文件。
	for name, enabled := range optionalArtifactBySubsys {
		t.Run(name, func(t *testing.T) {
			if enabled(h.rt) {
				t.Skip("subsystem enabled in this harness; absence path not exercised")
			}
			_, err := h.rt.DiagnosticsArtifact(ctx, name)
			if err == nil {
				t.Fatalf("DiagnosticsArtifact(%q): want error for disabled subsystem, got nil", name)
			}
		})
	}
}

// TestDiagnosticsArtifactOptionalEnabled 验证可选子系统启用后，对应工件返回
// 非空内容（与「未启用报错」互补，覆盖 enabled 路径）。
func TestDiagnosticsArtifactOptionalEnabled(t *testing.T) {
	h := newAlarmHarness(t, func(cfg map[string]any) {
		// 启用历史库：storage.history.enabled 让 r.hist 非 nil。
		base := cfg["storage"].(map[string]any)
		base["history"] = map[string]any{
			"enabled": true, "minInterval": "50ms", "heartbeat": "1s",
			"maxBytes": 4 << 20, "segmentBytes": 256 << 10,
		}
	})
	ctx := context.Background()

	// 启用后 history 工件应返回非空内容。
	data, err := h.rt.DiagnosticsArtifact(ctx, "history")
	if err != nil {
		t.Fatalf("history artifact (enabled) error = %v", err)
	}
	if len(data) == 0 {
		t.Fatal("history artifact (enabled) returned empty content")
	}
}

// TestDiagnosticsArtifactUnknown 验证未知名返回错误（端点据此回 404）。
func TestDiagnosticsArtifactUnknown(t *testing.T) {
	h := newDiagHarness(t)
	if _, err := h.rt.DiagnosticsArtifact(context.Background(), "bogus"); err == nil {
		t.Fatal("unknown artifact: want error, got nil")
	}
	if _, err := h.rt.DiagnosticsArtifact(context.Background(), ""); err == nil {
		t.Fatal("empty artifact name: want error, got nil")
	}
}

// TestDiagnosticsBundleStillComplete 回归：重构出 per-artifact 方法后，
// bundle 仍是合法 zip，且包含全部基础条目。
func TestDiagnosticsBundleStillComplete(t *testing.T) {
	h := newDiagHarness(t)
	data, err := h.rt.DiagnosticsBundle(context.Background())
	if err != nil {
		t.Fatalf("DiagnosticsBundle error = %v", err)
	}
	if len(data) == 0 {
		t.Fatal("empty bundle")
	}

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("not a valid zip: %v", err)
	}
	// 基础条目（不含可选子系统）：清单/配置/指标/日志/健康/设备。
	want := map[string]bool{
		"manifest.json": false, "config.redacted.json": false, "metrics.txt": false,
		"logs/uic.json": false, "health.json": false, "devices.json": false,
	}
	for _, f := range zr.File {
		if _, ok := want[f.Name]; ok {
			want[f.Name] = true
		}
		// 每个条目都能读出非空内容（确认没有写出空文件）。
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if len(b) == 0 {
			t.Fatalf("entry %s is empty", f.Name)
		}
	}
	for name, found := range want {
		if !found {
			t.Fatalf("bundle missing entry %q", name)
		}
	}
}
