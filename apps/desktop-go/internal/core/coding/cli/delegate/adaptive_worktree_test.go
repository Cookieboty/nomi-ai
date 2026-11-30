package delegate

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = stripGitEnv(
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Nomi Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Nomi Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "demo-pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "demo-pkg", "index.js"), []byte("module.exports = 42;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".gitignore", "README.md")
	runGit("-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "initial")
	return dir
}

func TestAdaptiveWorktreeConcurrencyAndCoW(t *testing.T) {
	repo := initTestRepo(t)
	tracker := NewInPlaceTracker()

	// 1. 单个写入方：原地执行
	iso1, rel1, err := PrepareAdaptiveIsolation(AdaptiveIsolationOptions{
		SourceCwd: repo,
		TaskKey:   "task-1",
		Tracker:   tracker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if iso1.Kind != IsoInPlace {
		t.Fatalf("first writer must stay in-place, got %+v", iso1)
	}

	// 2. 第二个并发写入方：自动升级为独立 worktree，并在 Darwin/Linux 上 CoW 克隆 gitignored 的 node_modules
	iso2, rel2, err := PrepareAdaptiveIsolation(AdaptiveIsolationOptions{
		SourceCwd: repo,
		TaskKey:   "task-2",
		Tracker:   tracker,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		rel2()
		ReleaseIsolation(iso2, nil)
	})
	if iso2.Kind != IsoWorktree || iso2.WorktreePath == "" {
		t.Fatalf("second concurrent writer must upgrade to worktree, got %+v", iso2)
	}
	if iso2.BaseBranch != "main" {
		t.Fatalf("auto-upgraded worktree BaseBranch = %q, want main", iso2.BaseBranch)
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		cloned := filepath.Join(iso2.WorktreePath, "node_modules", "demo-pkg", "index.js")
		b, err := os.ReadFile(cloned)
		if err != nil || string(b) != "module.exports = 42;\n" {
			t.Fatalf("expected gitignored dependency cloned via CoW at %s: err=%v body=%q", cloned, err, string(b))
		}
	}

	// 3. 释放第一个任务租约后，第三个任务可重新获得 in-place
	rel1()
	iso3, rel3, err := PrepareAdaptiveIsolation(AdaptiveIsolationOptions{
		SourceCwd: repo,
		TaskKey:   "task-3",
		Tracker:   tracker,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rel3()
	if iso3.Kind != IsoInPlace {
		t.Fatalf("after lease release writer should regain in-place, got %+v", iso3)
	}
	rel3()

	// 4. 外部繁忙检测：若 ExternalBusy 返回 true（比如另一会话在写），切到 worktree
	iso4, rel4, err := PrepareAdaptiveIsolation(AdaptiveIsolationOptions{
		SourceCwd:    repo,
		TaskKey:      "task-4",
		Tracker:      tracker,
		ExternalBusy: func(string) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		rel4()
		ReleaseIsolation(iso4, nil)
	}()
	if iso4.Kind != IsoWorktree {
		t.Fatalf("externalBusy=true must force worktree isolation, got %+v", iso4)
	}
}

func TestFormatWorktreeBranchNoteEmptyBase(t *testing.T) {
	if got := formatWorktreeBranchNote(""); strings.Contains(got, "基于分支  ") || got != "在独立的 git worktree 里做" {
		t.Fatalf("unexpected empty base note: %q", got)
	}
	if got := formatWorktreeBranchNote("feat/x"); got != "基于分支 feat/x 在独立的 git worktree 里做" {
		t.Fatalf("unexpected named base note: %q", got)
	}
}
