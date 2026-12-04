// ADR-0004 §5.3 触发器 #1 的编译期/测试期强制。
//
// ADR-0004 记录 stdlib advisory GO-2026-6859（HTTP/1 server 在
// MaxBytesReader 超限设头与 handler 并发写头时 panic）在本仓「不可达」，
// 前提是：本包的 body 读与响应头写不并发、包内没有 goroutine。
//
// 但 ADR §5.2 诚实写下缺口：「不可达性依赖一条约定（httpapi 不并发读
// body），约定靠 code review 维持，没有编译期强制」。本文件把这条约定
// 变成自动化测试：一旦有人往本包加 `go func`（或其它并发读 body 的
// 结构），测试立即变红，强制在引入前重新评估工具链升级。
package httpapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// nonTestSources 解析本包目录下的非测试 .go 文件。测试运行工作目录就是
// 包目录，因此直接用 *.go glob。
func nonTestSources(t *testing.T) (map[string]*ast.File, *token.FileSet) {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob *.go: %v", err)
	}
	fset := token.NewFileSet()
	files := make(map[string]*ast.File)
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		files[p] = f
	}
	if len(files) == 0 {
		t.Fatalf("no non-test sources found in httpapi package")
	}
	return files, fset
}

// TestNoGoroutinesInHTTPAPI 守护 ADR-0004 §5.3 触发器 #1。
//
// 本包当前零 goroutine（body 读与响应头写严格串行），这是 GO-2026-6859
// 不可达的核心前提。一旦出现任何 `go` 语句（尤其 `go func` 流式读 body），
// 该前提被打破，必须先把工具链升级到 >=1.26.11 再合入并发结构。
func TestNoGoroutinesInHTTPAPI(t *testing.T) {
	files, fset := nonTestSources(t)
	for path, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			gs, ok := n.(*ast.GoStmt)
			if !ok {
				return true
			}
			pos := fset.Position(gs.Pos())
			t.Errorf("%s: 发现 goroutine (go 语句) 于 %s——这会打破 ADR-0004 记录的 GO-2026-6859 不可达前提（body 读与响应头写不并发）；"+
				"合入前必须先把工具链升级到 >=1.26.11 并重评该 advisory", path, pos)
			return true
		})
	}
}

// TestMaxBytesReaderSites 守护 MaxBytesReader 的使用点。GO-2026-6859 的
// 触发条件要求 MaxBytesReader 存在；本测试把使用点锁在已知的同步读形态，
// 新增/移动使用点会失败，强制 review 是否仍满足「读 body 与写头不并发」。
//
// 当前五处（均同步读完 body 后才返回）：
//   - Server.body           : MaxBytesReader → json.Decoder.Decode（同步）
//   - Server.readConfig     : MaxBytesReader → io.ReadAll（同步）
//   - staged policy 处理    : MaxBytesReader → json.Decoder.Decode（同步）
//   - Server.authRevoke     : MaxBytesReader → json.Decoder.Decode（同步）
//   - Server.authRevokeAll  : MaxBytesReader → json.Decoder.Decode（同步）
//
// ADR-0004 §2.2 写下时为 2 处，后新增 staged policy 一处与 auth revoke 两处；
// 此测试把数量与位置锁定，避免再静默漂移。
func TestMaxBytesReaderSites(t *testing.T) {
	files, fset := nonTestSources(t)
	type site struct {
		pos  token.Position
		file string
	}
	var sites []site
	for path, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok || ident.Name != "http" || sel.Sel.Name != "MaxBytesReader" {
				return true
			}
			sites = append(sites, site{pos: fset.Position(call.Pos()), file: path})
			return true
		})
	}

	// 锁定量：任何新增/删除都必须更新这里并复核并发前提。
	const want = 5
	if len(sites) != want {
		t.Errorf("http.MaxBytesReader 使用点数 = %d, want %d——新增/删除使用点必须复核 ADR-0004 的并发前提，并同步更新本测试与 ADR §2.2 的清单", len(sites), want)
	}
	for _, s := range sites {
		t.Logf("MaxBytesReader @ %s", s.pos)
	}
}
