// Package archguard 用静态扫描守住 Go 版的分层边界
// （docs/development/architecture.md）：
//
//  1. Wails 框架（github.com/wailsapp/wails/v3/...）只能出现在壳层 internal/shell/wailsshell，
//     业务内核（core / gateway / ai / contract / procs / clisdk ...）一律不得依赖宿主框架；
//  2. 壳层包 internal/shell/wailsshell 只能由仓库根的组合根（main.go 等 *_wiring.go）接线，
//     internal/ 下任何包都不得 import 它——业务内核只依赖 hostports 端口，不依赖具体壳实现。
//
// 该测试随 `go test ./...` 运行，无需 build tag 或前端产物；用 go/parser 直接解析，
// 因此平台相关文件（*_windows.go / *_darwin.go / *_linux.go）同样受约束。
package archguard_test

import (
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
	}
	// 存量冻结例外（待后续重构剥离，只减不增）
	frozenExceptions := map[string]map[string]bool{
		"internal/cliplugins/shared": {
			"internal/core/desktop/reminders": true,
			"internal/core/prompts":           true,
		},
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
				if frozenExceptions[relDir][sub] {
					continue
				}
				t.Errorf("%s (%s) 不得反向依赖 %s：请下沉共享原语或通过接口注入", relDir, filepath.Base(path), sub)
			}
		}
	})
}

// TestJsrtAllowlist 冻结全局 GIL (internal/jsrt) 的使用范围，禁止新增业务包接入。
func TestJsrtAllowlist(t *testing.T) {
	modRoot := modRoot(t)
	modulePath := readModulePath(t, filepath.Join(modRoot, "go.mod"))
	jsrtImport := modulePath + "/internal/jsrt"

	allowed := map[string]bool{
		".":                            true,
		"internal/ai/mcp":              true,
		"internal/clisdk":              true,
		"internal/clisdk/drivers":      true,
		"internal/clisdk/rpc":          true,
		"internal/core/agents":         true,
		"internal/core/askuser":        true,
		"internal/core/cli":            true,
		"internal/core/cli/accounts":   true,
		"internal/core/cli/harness":    true,
		"internal/core/cli/ports":      true,
		"internal/core/codinghandlers": true,
		"internal/core/mainchat/acprt": true,
		"internal/core/mainchat/claudert": true,
		"internal/core/mainchat/codexrt":  true,
		"internal/core/mainchat/dshrt":    true,
		"internal/core/mainchat/host":     true,
		"internal/core/usage":          true,
		"internal/core/utils":          true,
		"internal/nodeproc":            true,
	}

	walkNonTestGo(t, modRoot, func(path, relDir string) {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, spec := range file.Imports {
			imp := strings.Trim(spec.Path.Value, `"`)
			if imp == jsrtImport && !allowed[relDir] {
				t.Errorf("%s 导入 internal/jsrt：全局 GIL 已冻结白名单，新模块请使用原生并发原语（sync.Mutex / channel）", relDir)
			}
		}
	})
}

// maxLegacyUntypedContractCalls 冻结存量无类型 r.Call / r.Stream 注册点总数（只减不增）。
// 新增契约过程一律使用 contract.CallTyped / contract.StreamTyped。
const maxLegacyUntypedContractCalls = 102

// TestNoNewUntypedContractCalls 禁止新增无类型契约过程注册（r.Call / r.Stream）。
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
			if id, ok := sel.X.(*ast.Ident); ok && (id.Name == "jsrt" || id.Name == "llm") {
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
