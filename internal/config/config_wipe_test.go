package config

// config_wipe_test.go 覆盖等保 2.1.6 c)「剩余信息保护」在配置装载路径上的落地：
// 配置文件正文与版本快照正文在解析完成后必须清零。
//
// 为什么是这两处：
//   - 未注入 KEK 时，配置里的通道凭据是明文（向后兼容的默认状态）；
//     `Open` 把整份文件读进 `raw`，解析完就交给 GC——GC 不写零。
//   - `loadVersion` 读快照正文，此前还把 `raw` 返回给调用方（Rollback 根本
//     不用，只是 `_ = raw`）。多一份不易追踪的副本，就多一个泄露面。
//
// 清零本身不可观察，用包内 `wipe` 接缝做白盒断言：记录「清之前」的快照
// （证明清的是含凭据的那份正文），并检查同一块内存在函数返回后已全零。

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"uic/internal/model"
	"uic/internal/secret"
)

// wipeCall 是一次 wipe 调用的观察记录。
type wipeCall struct {
	buf    []byte
	before []byte
}

// spyWipe 替换包级 wipe，记录调用后再真正清零。
func spyWipe(t *testing.T) *[]wipeCall {
	t.Helper()
	var calls []wipeCall
	orig := wipe
	wipe = func(b []byte) {
		calls = append(calls, wipeCall{buf: b, before: append([]byte(nil), b...)})
		secret.Wipe(b)
	}
	t.Cleanup(func() { wipe = orig })
	return &calls
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// writeConfigWithPassword 写一份含明文通道口令的配置文件，返回路径。
func writeConfigWithPassword(t *testing.T, dir, password string) string {
	t.Helper()
	registerDrivers(t)
	f := baseFile()
	f.Channels = append(f.Channels, model.Channel{
		ID: "mqtt-ch", Protocol: "mqtt",
		Transport: model.Transport{Kind: "tcp", Address: "broker:1883"},
		Password:  password,
	})
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := f.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestOpenWipesConfigRaw 断言 Open 清零了配置文件正文缓冲，且 Manager 内
// 解析出的配置仍然完整（清零没有伤到解析结果）。
func TestOpenWipesConfigRaw(t *testing.T) {
	dir := t.TempDir()
	const password = "super-secret-pw"
	path := writeConfigWithPassword(t, dir, password)

	calls := spyWipe(t)
	m, err := Open(path, dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	sawRaw := false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		if bytes.Contains(c.before, []byte(password)) {
			sawRaw = true
			// 必须是整份配置文件正文，而不是某个只含口令的小片段。
			if !bytes.Contains(c.before, []byte(`"schemaVersion"`)) {
				t.Fatalf("被清的缓冲不是配置文件正文: %q", c.before)
			}
		}
	}
	if !sawRaw {
		t.Fatalf("配置文件正文（含明文口令）没有被清零: %d 次 wipe", len(*calls))
	}

	// 清零不能伤到解析结果：口令与站点身份都还在。
	var got string
	for _, ch := range m.Current().Channels {
		if ch.ID == "mqtt-ch" {
			got = ch.Password
		}
	}
	if got != password {
		t.Fatalf("清零后 Current().Password = %q, want %q", got, password)
	}
	if m.Current().Site != "plant-01" {
		t.Fatalf("清零后 Site = %q", m.Current().Site)
	}
}

// TestLoadVersionWipesSnapshotRaw 断言 loadVersion 清零了版本快照正文，
// 且返回的配置内容正确。快照里可能是密文（有 KEK）或明文（无 KEK），
// 两者都按敏感材料处理。
func TestLoadVersionWipesSnapshotRaw(t *testing.T) {
	dir := t.TempDir()
	path := writeConfigWithPassword(t, dir, "snapshot-pw")
	m, err := Open(path, dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	ver, err := m.currentVersion()
	if err != nil {
		t.Fatal(err)
	}
	calls := spyWipe(t)
	f, err := m.loadVersion(ver)
	if err != nil {
		t.Fatalf("loadVersion: %v", err)
	}
	if f.Site != "plant-01" {
		t.Fatalf("loadVersion 返回的配置不完整: %+v", f.Site)
	}

	if len(*calls) == 0 {
		t.Fatal("loadVersion 没有清零快照正文")
	}
	sawRaw := false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		if bytes.Contains(c.before, []byte(`"schemaVersion"`)) {
			sawRaw = true
		}
	}
	if !sawRaw {
		t.Fatalf("快照正文没有被清零: %d 次 wipe", len(*calls))
	}

	// VersionConfig 走同一条路径：返回内容正确、正文被清。
	calls2 := spyWipe(t)
	f2, err := m.VersionConfig(ver)
	if err != nil {
		t.Fatalf("VersionConfig: %v", err)
	}
	if f2.Site != "plant-01" {
		t.Fatalf("VersionConfig 返回的配置不完整")
	}
	if len(*calls2) == 0 {
		t.Fatal("VersionConfig 没有清零快照正文")
	}
}

// TestLoadVersionMissingDoesNotWipe 钉住「读失败时没有缓冲可清」：文件不存在
// 必须返回 ErrVersionNotFound，且不 panic（清零接缝不会被调用到空指针上）。
func TestLoadVersionMissingDoesNotWipe(t *testing.T) {
	dir := t.TempDir()
	path := writeConfigWithPassword(t, dir, "pw")
	m, err := Open(path, dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	calls := spyWipe(t)
	if _, err := m.loadVersion("sha256:0000"); err == nil {
		t.Fatal("不存在的版本必须报错")
	}
	if len(*calls) != 0 {
		t.Fatalf("读失败时不该有缓冲可清，却清了 %d 次", len(*calls))
	}
}
