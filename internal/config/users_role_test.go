package config

// users_role_test.go 守护「server.users[] 的 role 必须显式声明」。
//
// rbac.Parse("") 为兼容「只有 server.token 一个凭据」的老部署返回 admin；但
// server.users[] 是引入 RBAC 时才一起出现的多身份入口，从来没有「省略 role 也
// 合法」的历史。旧校验直接调用 rbac.Parse(u.Role)，于是「忘了写 role」的 users[]
// 条目会静默变成 admin——一次配置笔误就是一次提权。现在配置期显式拒绝空角色，
// 强制部署方选择最小权限。

import (
	"strings"
	"testing"
)

func userFile(role string) *File {
	f := baseFile()
	f.Server.Users = []User{{
		Name:  "alice",
		Role:  role,
		Token: "0123456789abcdef01234567", // 24 字符，满足 MinTokenLen
	}}
	return f
}

func TestValidateUsersRoleRequired(t *testing.T) {
	// 缺省（空串）角色：拒绝，而不是静默提权成 admin。
	f := userFile("")
	err := f.Validate()
	if err == nil {
		t.Fatal("users[] with empty role must be rejected (silently becoming admin is a privilege escalation)")
	}
	if !strings.Contains(err.Error(), "role is required") {
		t.Fatalf("error should say role is required, got: %v", err)
	}

	// 纯空白同样拒绝（TrimSpace 后为空）。
	f = userFile("   ")
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "role is required") {
		t.Fatalf("whitespace role must be rejected, got: %v", err)
	}
}

func TestValidateUsersRoleValid(t *testing.T) {
	registerDrivers(t)
	for _, role := range []string{"viewer", "operator", "admin", "ADMIN"} {
		f := userFile(role)
		if err := f.Validate(); err != nil {
			t.Fatalf("role %q should be accepted: %v", role, err)
		}
	}
}

func TestValidateUsersRoleUnknown(t *testing.T) {
	// 非空但未知的角色仍走 rbac.Parse 拒绝，错误不应误报成「role is required」。
	f := userFile("root")
	err := f.Validate()
	if err == nil {
		t.Fatal("unknown role must be rejected")
	}
	if strings.Contains(err.Error(), "role is required") {
		t.Fatalf("unknown role should fail as unknown, not as missing: %v", err)
	}
}
