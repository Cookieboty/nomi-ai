// Package archguard 用静态扫描守住 Go 版的分层边界
// （docs/development/architecture.md）：
//
//  1. Wails 框架（github.com/wailsapp/wails/v3/...）只能出现在壳层 internal/shell/wailsshell，
//     业务内核（bootstrap / core / gateway / ai / contract / procs / clisdk ...）一律不得依赖宿主框架；
//  2. 壳层包 internal/shell/wailsshell 只能由仓库根入口 main.go 注入，
//     internal/ 下任何包都不得 import 它——组合根 internal/bootstrap 只依赖 internal/shell 接口；
//  3. 底层基础包（jsutil / contract / clisdk / cliplugins / hostports / shell / procbox）严禁反向依赖 gateway 或 core；
//  4. 全仓严禁重新引入已删除的 internal/jsrt 全局 GIL；
//  5. 全仓所有契约过程必须使用强类型注册；internal/core 顶层目录严格受限于 8 个约定保留包与 9 个限界上下文；
//  6. 非生成非测试 Go 源码单文件默认不超过 1000 行（存量超大文件受 shrink-only 棘轮表约束，只减不增）。
//
// 该测试随 `go test ./...` 运行，无需 build tag 或前端产物；用 go/parser 直接解析，
// 因此平台相关文件（*_windows.go / *_darwin.go / *_linux.go）同样受约束。
package archguard_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	shellPkgSuffix = "/internal/shell/wailsshell"
	wailsPrefix    = "github.com/wailsapp/wails/v3"
)

type violation struct {
	file string
	imp  string
	msg  string
}

func TestBoundaries(t *testing.T) {
	modRoot := modRoot(t)
	modulePath := readModulePath(t, filepath.Join(modRoot, "go.mod"))
	shellImportPath := modulePath + shellPkgSuffix

	var violations []violation
	internalDir := filepath.Join(modRoot, "internal")

	err := filepath.WalkDir(internalDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		// 与 go/build 一致：忽略 _ / . 开头的目录文件以及 testdata，只扫描真正参与构建的源码
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") || name == "testdata" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		rel, err := filepath.Rel(modRoot, filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		relDir := filepath.ToSlash(rel)
		inShell := strings.HasPrefix(relDir, "internal/shell/wailsshell")

		for _, spec := range file.Imports {
			imp := strings.Trim(spec.Path.Value, `"`)

			if strings.HasPrefix(imp, wailsPrefix) && !inShell {
				violations = append(violations, violation{
					file: rel, imp: imp,
					msg: "业务内核不能依赖 Wails 框架：平台能力走 hostports 端口，宿主实现放 internal/shell/wailsshell",
				})
			}

			if (imp == shellImportPath || strings.HasPrefix(imp, shellImportPath+"/")) &&
				!inShell && strings.HasPrefix(relDir, "internal/") {
				violations = append(violations, violation{
					file: rel, imp: imp,
					msg: "internal/ 下的包不能依赖壳层 wailsshell：只能由仓库根组合根接线，业务内核依赖 hostports 端口",
				})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal: %v", err)
	}

	for _, v := range violations {
		t.Errorf("%s 导入 %s：%s", v.file, v.imp, v.msg)
	}
}

func walkNonTestGo(t *testing.T, modRoot string, fn func(path, relDir string)) {
	t.Helper()
	err := filepath.WalkDir(modRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") || name == "testdata" || name == "node_modules" || name == "frontend" || name == "dist" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(modRoot, filepath.Dir(path))
		if err != nil {
			return err
		}
		fn(path, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", modRoot, err)
	}
}

// TestRootShellIsolation 守住：
//  1. 仓库根（package main）只有 main.go 允许导入 wailsshell（用于创建实例），其余 *_wiring.go 只依赖 shell 端口接口；
//  2. 除 internal/shell/wailsshell 自身外，全仓非测试源码不得引用或强转 wailsshell.Wails。
func TestRootShellIsolation(t *testing.T) {
	modRoot := modRoot(t)
	modulePath := readModulePath(t, filepath.Join(modRoot, "go.mod"))
	shellImportPath := modulePath + shellPkgSuffix

	walkNonTestGo(t, modRoot, func(path, relDir string) {
		if strings.HasPrefix(relDir, "internal/shell/wailsshell") {
			return
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		base := filepath.Base(path)
		for _, spec := range file.Imports {
			imp := strings.Trim(spec.Path.Value, `"`)
			if (imp == shellImportPath || strings.HasPrefix(imp, shellImportPath+"/")) && !(relDir == "." && base == "main.go") {
				t.Errorf("%s/%s 导入 %s：仅 main.go 允许导入 wailsshell 构造实例，其余代码须走 internal/shell 接口", relDir, base, imp)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "wailsshell" && sel.Sel.Name == "Wails" {
				t.Errorf("%s/%s 引用了 wailsshell.Wails：请通过 internal/shell 接口访问宿主能力", relDir, base)
			}
			return true
		})
	})
}

// TestLowerLayerDependencies 守住底层基础包的单向依赖边界：
// jsutil / contract / clisdk / cliplugins / hostports / shell 不得反向依赖 gateway 或 core。
func TestLowerLayerDependencies(t *testing.T) {
	modRoot := modRoot(t)
	modulePath := readModulePath(t, filepath.Join(modRoot, "go.mod"))
	lowerLayers := []string{
		"internal/jsutil",
		"internal/contract",
		"internal/clisdk",
		"internal/cliplugins",
		"internal/hostports",
		"internal/shell",
		"internal/procbox",
	}

	walkNonTestGo(t, filepath.Join(modRoot, "internal"), func(path, _ string) {
		rel, err := filepath.Rel(modRoot, filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		relDir := filepath.ToSlash(rel)
		isLower := false
		for _, l := range lowerLayers {
			if relDir == l || strings.HasPrefix(relDir, l+"/") {
				isLower = true
				break
			}
		}
		if !isLower {
			return
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, spec := range file.Imports {
			imp := strings.Trim(spec.Path.Value, `"`)
			sub, ok := strings.CutPrefix(imp, modulePath+"/")
			if !ok {
				continue
			}
			if sub == "internal/gateway" || strings.HasPrefix(sub, "internal/gateway/") ||
				sub == "internal/core" || strings.HasPrefix(sub, "internal/core/") {
				t.Errorf("%s (%s) 不得反向依赖 %s：请下沉共享原语或通过接口注入", relDir, filepath.Base(path), sub)
			}
		}
	})
}

// TestNoJsrtReintroduced 守住：全局 GIL（internal/jsrt）已彻底拆除并删除，
// 全仓任何 Go 源码或测试一律禁止重新引入它，新模块必须使用原生并发原语（sync.Mutex / channel / context）。
func TestNoJsrtReintroduced(t *testing.T) {
	modRoot := modRoot(t)
	modulePath := readModulePath(t, filepath.Join(modRoot, "go.mod"))
	jsrtImport := modulePath + "/internal/jsrt"

	err := filepath.WalkDir(modRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") || name == "testdata" || name == "node_modules" || name == "frontend" || name == "dist" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(name, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		rel, err := filepath.Rel(modRoot, path)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			imp := strings.Trim(spec.Path.Value, `"`)
			if imp == jsrtImport || strings.HasPrefix(imp, jsrtImport+"/") {
				t.Errorf("%s 重新导入了已废弃的 %s：禁止恢复全局 GIL", filepath.ToSlash(rel), imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", modRoot, err)
	}
}

// maxLegacyUntypedContractCalls 现已清零：全仓所有契约过程必须使用强类型 CallTyped / CallTypedWithRaw / StreamTyped。
const maxLegacyUntypedContractCalls = 0

// TestNoNewUntypedContractCalls 禁止任何无类型契约过程注册（r.Call / r.Stream）。
func TestNoNewUntypedContractCalls(t *testing.T) {
	modRoot := modRoot(t)
	modulePath := readModulePath(t, filepath.Join(modRoot, "go.mod"))
	contractImport := modulePath + "/internal/contract"

	count := 0
	walkNonTestGo(t, modRoot, func(path, relDir string) {
		if relDir == "internal/contract" || strings.HasPrefix(relDir, "internal/contract/") ||
			relDir == "internal/procs" || strings.HasPrefix(relDir, "internal/procs/") {
			return
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		importsContract := false
		for _, spec := range file.Imports {
			if strings.Trim(spec.Path.Value, `"`) == contractImport {
				importsContract = true
				break
			}
		}
		if !importsContract {
			return
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Call" && sel.Sel.Name != "Stream") {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "llm" {
				return true
			}
			count++
			return true
		})
	})

	if count > maxLegacyUntypedContractCalls {
		t.Errorf("无类型契约注册点（r.Call/r.Stream）从 %d 增长到了 %d：请改用 contract.CallTyped / contract.StreamTyped", maxLegacyUntypedContractCalls, count)
	}
}

// TestCoreTopLevelLayout 守住 internal/core 的限界上下文分层：
// 一级目录只允许 8 个顶层约定保留包（*handlers / i18n / projects / services）与 9 个限界上下文分组，
// 禁止在 internal/core 根部新增散落文件或平铺包。
func TestCoreTopLevelLayout(t *testing.T) {
	modRoot := modRoot(t)
	coreDir := filepath.Join(modRoot, "internal", "core")
	entries, err := os.ReadDir(coreDir)
	if err != nil {
		t.Fatalf("read core dir: %v", err)
	}
	allowedDirs := map[string]bool{
		// 8 个顶层约定保留目录
		"codinghandlers":    true,
		"knowledgehandlers": true,
		"mascothandlers":    true,
		"mediahandlers":     true,
		"shellhandlers":     true,
		"i18n":              true,
		"projects":          true,
		"services":          true,
		// 9 个限界上下文分组
		"foundation":   true,
		"coding":       true,
		"chat":         true,
		"companion":    true,
		"provider":     true,
		"workspace":    true,
		"intelligence": true,
		"media":        true,
		"app":          true,
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !entry.IsDir() {
			t.Errorf("internal/core 根部不得直接存放文件 %s：请归入对应限界上下文包", name)
			continue
		}
		if !allowedDirs[name] {
			t.Errorf("internal/core 出现未归类的顶层目录 %s：新包必须归入 9 个限界上下文（foundation/coding/chat/companion/provider/workspace/intelligence/media/app）之一", name)
		}
	}
}

const maxGoFileLines = 1000

// legacyGoFileSizeLimits 为存量超大 Go 文件的 shrink-only 棘轮上限表（只减不增）。
// 新建文件或已拆至 ≤ 1000 行的文件均不得再入表；存量文件回落至 ≤ 1000 行后必须立即移出本表。
var legacyGoFileSizeLimits = map[string]int{
	"internal/gateway/server/gateway.go":                      2347,
	"internal/core/intelligence/tasks/runtime.go":             1964,
	"internal/core/intelligence/extensions/service.go":        1776,
	"internal/core/coding/cli/accounts/accountservice.go":     1704,
	"internal/core/coding/cli/cli_update_service.go":          1688,
	"internal/core/coding/agents/service.go":                  1672,
	"internal/core/coding/cli/harness/orchestrator.go":        1657,
	"internal/core/chat/mainchat/acprt/runtime.go":            1627,
	"internal/core/provider/usage/ledger.go":                  1497,
	"internal/core/chat/mainchat/registry.go":                 1460,
	"internal/clisdk/drivers/acpevents.go":                    1435,
	"internal/core/intelligence/tasks/service.go":             1394,
	"internal/core/intelligence/knowledge/service.go":         1373,
	"internal/core/provider/gwstore/service_write.go":         1372,
	"internal/core/coding/cli/session_history_service.go":     1368,
	"internal/core/coding/cli/harness/orchestrator_claude.go": 1321,
	"internal/core/coding/cli/harness/orchestrator_acp.go":    1312,
	"internal/core/workspace/desktop/permission_broker.go":    1281,
	"internal/core/workspace/desktop/parse/pdfjs_text.go":     1270,
	"internal/core/workspace/desktop/parse/pdfjs_font.go":     1253,
	"internal/core/coding/cli/delegate/core.go":               1220,
	"internal/clisdk/drivers/acp.go":                          1220,
	"internal/core/coding/cli/harness/orchestrator_send.go":   1164,
	"internal/core/coding/cli/gitops.go":                      1149,
	"internal/core/intelligence/memory/service.go":            1148,
	"internal/ai/runtime/aisdk/provider.go":                   1130,
	"internal/core/chat/mainchat/host/wiring.go":              1083,
	"internal/ai/runtime/igtools/deskfs.go":                   1054,
	"internal/core/intelligence/tasks/executor_cli.go":        1042,
	"internal/core/workspace/desktop/desktop_service.go":      1039,
}

// TestGoFileSizeLimits 守住 Go 非生成非测试文件的行数上限（默认 1000 行，存量文件受棘轮表锁定）。
func TestGoFileSizeLimits(t *testing.T) {
	modRoot := modRoot(t)
	seen := make(map[string]bool, len(legacyGoFileSizeLimits))

	walkNonTestGo(t, filepath.Join(modRoot, "internal"), func(path, _ string) {
		base := filepath.Base(path)
		if strings.HasSuffix(base, "_gen.go") {
			return
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if bytes.HasPrefix(b, []byte("// Code generated")) {
			return
		}
		rel, err := filepath.Rel(modRoot, path)
		if err != nil {
			t.Fatalf("rel %s: %v", path, err)
		}
		relFile := filepath.ToSlash(rel)
		lines := countGoFileLines(b)

		legacyLimit, isLegacy := legacyGoFileSizeLimits[relFile]
		if isLegacy {
			seen[relFile] = true
			if lines > legacyLimit {
				t.Errorf("%s 行数为 %d，超过存量棘轮上限 %d：请拆分子模块，禁止继续膨胀", relFile, lines, legacyLimit)
			} else if lines <= maxGoFileLines {
				t.Errorf("%s 已降至 %d 行（≤ %d），请从 legacyGoFileSizeLimits 移除该豁免条目", relFile, lines, maxGoFileLines)
			}
			return
		}
		if lines > maxGoFileLines {
			t.Errorf("%s 行数为 %d，超过单文件上限 %d 行：请按职责拆分为 ≤ %d 行的同包文件", relFile, lines, maxGoFileLines, maxGoFileLines)
		}
	})

	for relFile := range legacyGoFileSizeLimits {
		if !seen[relFile] {
			t.Errorf("legacyGoFileSizeLimits 包含不存在的文件 %s，请清理过时条目", relFile)
		}
	}
}

func countGoFileLines(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	n := bytes.Count(b, []byte{'\n'})
	if b[len(b)-1] != '\n' {
		n++
	}
	return n
}

func modRoot(t *testing.T) string {
	t.Helper()
	// 本文件位于 <modRoot>/internal/archguard/
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位测试文件路径")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(self), "..", ".."))
}

func readModulePath(t *testing.T, goMod string) string {
	t.Helper()
	b, err := os.ReadFile(goMod)
	if err != nil {
		t.Fatalf("读 go.mod: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module"))
		}
	}
	t.Fatal("go.mod 里找不到 module 路径")
	return ""
}
