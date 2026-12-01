package config

// audit_required_test.go 守护 storage.audit.required 的配置面（等保 1.3 c：
// 审计中断时宁愿拒绝写，也不留下无痕的写操作）。
//
// 这里只钉两件事：
//   - required 必须与审计开启同时成立——「拒绝所有写、却又不记审计」是把
//     服务变成一台什么都不做的机器，不是合规；
//   - 不配 required 时行为完全不变（默认可用性优先，向后兼容）。

import (
	"strings"
	"testing"
)

func TestValidateAuditRequiredNeedsEnabled(t *testing.T) {
	registerDrivers(t)
	off := false

	// required=true + enabled=false：拒绝。
	f := baseFile()
	f.Storage.Audit.Enabled = &off
	f.Storage.Audit.Required = true
	err := f.Validate()
	if err == nil {
		t.Fatal("required audit with enabled=false must be rejected")
	}
	if !strings.Contains(err.Error(), "storage.audit.required") {
		t.Fatalf("error = %v, want storage.audit.required", err)
	}

	// required=true + 默认（未配 enabled，即开启）：通过。
	f = baseFile()
	f.Storage.Audit.Required = true
	if err := f.Validate(); err != nil {
		t.Fatalf("required audit with default enabled: %v", err)
	}
	if !f.Storage.Audit.Required {
		t.Fatal("Required flag lost during validation")
	}

	// 不配 required 时显式关闭审计仍然合法（默认行为不变）。
	f = baseFile()
	f.Storage.Audit.Enabled = &off
	if err := f.Validate(); err != nil {
		t.Fatalf("disabling audit without required must stay legal: %v", err)
	}
	if f.Storage.Audit.Required {
		t.Fatal("Required must default to false")
	}
}
