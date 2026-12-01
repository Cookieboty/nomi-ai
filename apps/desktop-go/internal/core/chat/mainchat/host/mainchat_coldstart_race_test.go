package host

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
)

func TestColdStartLatePathDiscoveryAutoRegistersWithoutManualRefresh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	emptyDir := t.TempDir()
	lateDir := t.TempDir()
	t.Setenv("PATH", emptyDir)
	t.Setenv("NOMI_CLAUDE_BIN", "")
	t.Setenv("HOME", lateDir)

	s := convstore.New(t.TempDir())
	r := mainchat.New(s, nil)
	defer r.Close()
	p := migrationStore(t.TempDir())
	project, err := p.Create("test", lateDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	putConv(t, s, map[string]any{"id": "c-late", "backend": "nomi", "projectId": project.ID})

	_ = WireManagedCLIs(r, s, p, Deps{})
	if slices.Contains(r.Available(), "claude") {
		t.Fatal("claude should not be registered when missing at cold start")
	}

	// 模拟冷启动之后登录 shell PATH 合并完成，但未手动调用 refreshCLI
	marker := filepath.Join(lateDir, "MUST-NOT-EXECUTE")
	exe := filepath.Join(lateDir, "claude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho executed > '"+marker+"'\nexit 19\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", lateDir)

	// 直接调用 Choices 与 Adopt：均应自动补注册成功，且不执行假 CLI
	choice := namedChoice(t, r.Choices("c-late"), "claude")
	if !choice.Available || choice.Status != "ready" {
		t.Fatalf("expected claude ready after PATH arrived, got %+v", choice)
	}
	if !slices.Contains(r.Available(), "claude") {
		t.Fatal("claude not registered after Choices")
	}
	if err := r.Adopt("c-late", "claude", true); err != nil {
		t.Fatalf("adopt claude without manual refresh failed: %v", err)
	}

	// 验证即使不先调 Choices，直接 Adopt 也能通过 SetFactoryEnsurer 兜底注册
	r2 := mainchat.New(s, nil)
	defer r2.Close()
	t.Setenv("PATH", emptyDir)
	putConv(t, s, map[string]any{"id": "c-direct", "backend": "nomi", "projectId": project.ID})
	_ = WireManagedCLIs(r2, s, p, Deps{})
	t.Setenv("PATH", lateDir)
	if err := r2.Adopt("c-direct", "claude", true); err != nil {
		t.Fatalf("direct adopt via factory ensurer failed: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("cold-start discovery/adoption executed CLI binary")
	}
}

func TestConcurrentRefreshCLIIsIdempotentAndPreservesFactory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "claude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 19\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "cfg"))

	s := convstore.New(t.TempDir())
	r := mainchat.New(s, nil)
	defer r.Close()
	p := migrationStore(t.TempDir())
	project, err := p.Create("test", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	putConv(t, s, map[string]any{"id": "c-race", "backend": "nomi", "projectId": project.ID})

	refreshCLI := WireManagedCLIs(r, s, p, Deps{})
	if err := r.Adopt("c-race", "claude", true); err != nil {
		t.Fatalf("adopt claude: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			refreshCLI("claude")
			_ = r.Choices("c-race")
			_, _ = r.State("c-race")
		}()
	}
	wg.Wait()

	if err := r.Release("c-race"); err != nil {
		t.Fatalf("release after concurrent refresh: %v", err)
	}
}
