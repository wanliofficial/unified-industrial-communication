package main

import (
	"strings"
	"testing"

	"uic/internal/model"
)

// 与其它 *read 的自检用例一致：只测「命令行输入 → 资源点 / 类型」这类纯函数。
// 真实读取（Digest + HAL 解析）由 driver/abb 与 sim/abb 的用例覆盖，不在 CLI
// 层再造一个客户端。

// 空 -points 时取驱动支持的全部资源，且顺序为驱动 ResourcePaths() 的排序，
// 类型按取值类别映射（文本枚举→string、数值→uint16）。
func TestPickResourcesAll(t *testing.T) {
	got, err := pickResources("")
	if err != nil {
		t.Fatalf("pickResources(\"\") error: %v", err)
	}
	want := []struct {
		path string
		dt   model.DataType
	}{
		{"rw/panel/ctrlstate", model.TypeString},
		{"rw/panel/opmode", model.TypeString},
		{"rw/panel/speedratio", model.TypeUint16},
		{"rw/rapid/execution", model.TypeString},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d resources, want %d (%v)", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].path != w.path || got[i].dt != w.dt {
			t.Fatalf("resource[%d] = {%s,%s}, want {%s,%s}", i, got[i].path, got[i].dt, w.path, w.dt)
		}
	}
}

// 指定子集时只保留所列资源，顺序按输入、类型仍取自驱动资源表。
func TestPickResourcesSubset(t *testing.T) {
	got, err := pickResources(" rw/panel/speedratio , rw/rapid/execution ,, ")
	if err != nil {
		t.Fatalf("pickResources error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d resources, want 2: %v", len(got), got)
	}
	if got[0].path != "rw/panel/speedratio" || got[0].dt != model.TypeUint16 {
		t.Fatalf("resource[0] = %+v, want speedratio/uint16", got[0])
	}
	if got[1].path != "rw/rapid/execution" || got[1].dt != model.TypeString {
		t.Fatalf("resource[1] = %+v, want execution/string", got[1])
	}
}

// 表外路径必须报错（与驱动「表外路径 Open 期报 ErrAddress」同口径），
// 且错误里要列出受支持路径，方便现场纠错。
func TestPickResourcesUnknown(t *testing.T) {
	_, err := pickResources("rw/motionsupervision/state")
	if err == nil {
		t.Fatal("unknown resource should error")
	}
	if !strings.Contains(err.Error(), "未知资源") {
		t.Fatalf("error = %q, want it to mention 未知资源", err)
	}
	if !strings.Contains(err.Error(), "rw/panel/ctrlstate") {
		t.Fatalf("error should list supported paths, got %q", err)
	}
}

// 纯空白与空串等价（都表示「未指定」→ 取全部资源），与 -points 默认值一致。
func TestPickResourcesWhitespaceIsAll(t *testing.T) {
	got, err := pickResources("   ")
	if err != nil {
		t.Fatalf("whitespace spec should be treated as default(all), got error: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("whitespace spec should yield all 4 resources, got %d", len(got))
	}
}

// 只有分隔符（非空白但没有任何有效项）应报「未指定任何资源」，
// 而不是静默返回空集合后读到 0 个样本。
func TestPickResourcesSeparatorsOnly(t *testing.T) {
	if _, err := pickResources(",,,"); err == nil {
		t.Fatal("separators-only spec should error")
	}
}

// resourcePoint 单独覆盖类型映射，避免 pickResources 的过滤逻辑掩盖映射错误。
func TestResourcePointTypeMapping(t *testing.T) {
	cases := map[string]model.DataType{
		"rw/panel/ctrlstate":  model.TypeString,
		"rw/panel/opmode":     model.TypeString,
		"rw/panel/speedratio": model.TypeUint16,
		"rw/rapid/execution":  model.TypeString,
	}
	for path, want := range cases {
		rp, err := resourcePoint(path)
		if err != nil {
			t.Fatalf("resourcePoint(%q) error: %v", path, err)
		}
		if rp.path != path || rp.dt != want {
			t.Fatalf("resourcePoint(%q) = {%s,%s}, want {%s,%s}", path, rp.path, rp.dt, path, want)
		}
	}
	if _, err := resourcePoint("rw/bogus"); err == nil {
		t.Fatal("resourcePoint on unknown path should error")
	}
}
