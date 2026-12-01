package main

// checkext_test.go 验证 `uic -check` 的进程外驱动能力校验开关 `-check-ext`：
//   - 默认 `-check` 不拉起子进程，故不校验 ext 的传输/TLS 能力（这是如实登记的
//     缺口边界：CI 不该因为一次 check 就启动第三方二进制）。
//   - 显式 `-check -check-ext` 会拉起 `uic -driverproc -protocol virtual`，取回其
//     真实 Meta，发现「配了不支持的传输」并在校验期拒绝。
//
// 用真实二进制 + 真实子进程端到端，才证明「check 期能覆盖 ext 能力」不是空话。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeExtConfig 写一份带 ext 通道的最小配置，返回路径。transportKind 决定通道
// 传输方式：virtual 只声明 memory，用 tcp 即构造「能力不匹配」。
func writeExtConfig(t *testing.T, transportKind, address string) string {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cfg := `{
  "schemaVersion": 1,
  "site": "ext-check-lab",
  "server": {"listen": "127.0.0.1:0", "token": "dev-token-0123456789"},
  "storage": {"dir": "` + dataDir + `", "journal": false},
  "logging": {"level": "error"},
  "channels": [{
    "id": "ch-ext",
    "protocol": "virtual",
    "ext": {"command": ["` + uicBinary(t) + `", "-driverproc", "-protocol", "virtual"]},
    "transport": {"kind": "` + transportKind + `", "address": "` + address + `"},
    "concurrency": 1,
    "timeout": "3s"
  }],
  "devices": [{
    "id": "dev1",
    "channel": "ch-ext",
    "interval": "1s",
    "enabled": true,
    "points": [{
      "id": "p0",
      "address": {"kind": "register", "area": "holding", "offset": 0, "length": 2, "bit": -1},
      "dataType": "float32",
      "enabled": true
    }]
  }]
}`
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// TestCheckExtPassesWithSupportedTransport：ext 通道配 virtual 支持的 memory 传输，
// -check -check-ext 应拉起子进程、取回 Meta、校验通过并打印「配置有效」。
func TestCheckExtPassesWithSupportedTransport(t *testing.T) {
	cfg := writeExtConfig(t, "memory", "")
	code, out := run(t, "-check", "-check-ext", "-config", cfg)
	if code != 0 {
		t.Fatalf("exit=%d out=%s", code, out)
	}
	if !strings.Contains(out, "配置有效") {
		t.Fatalf("out = %s, want 配置有效", out)
	}
}

// TestCheckExtRejectsUnsupportedTransport：ext 通道配 virtual 不支持的 tcp 传输。
//   - 默认 -check（不拉起子进程）不做能力校验 → 通过（登记为缺口边界）；
//   - -check -check-ext → 拉起子进程取回真实 Meta，发现 tcp 不在 Transports 中，拒绝。
func TestCheckExtRejectsUnsupportedTransport(t *testing.T) {
	cfg := writeExtConfig(t, "tcp", "127.0.0.1:1")

	// 默认 check：纯静态校验，通过（不覆盖 ext 能力）。
	if code, out := run(t, "-check", "-config", cfg); code != 0 {
		t.Fatalf("plain -check should pass (ext capabilities not validated): exit=%d out=%s", code, out)
	}

	// -check-ext：拉起子进程，拒绝不支持的传输。
	code, out := run(t, "-check", "-check-ext", "-config", cfg)
	if code == 0 {
		t.Fatalf("expected failure for unsupported ext transport, out=%s", out)
	}
	if !strings.Contains(out, "unsupported_transport") && !strings.Contains(out, "supports transports") {
		t.Fatalf("out = %s, want transport mismatch", out)
	}
}
