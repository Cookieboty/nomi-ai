package shadowgit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestShadowGitCaptureStatusRestoreNonGitAndGitWorkspace(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	shadowRoot := filepath.Join(t.TempDir(), "shadow-git")
	store := New(shadowRoot)

	// Make workspace itself a real git repository to verify shadowgit never touches user's .git/index.
	gitInit := exec.Command("git", "-C", ws, "init", "-b", "main")
	gitInit.Env = stripGitEnv(
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=User",
		"GIT_AUTHOR_EMAIL=user@example.com",
		"GIT_COMMITTER_NAME=User",
		"GIT_COMMITTER_EMAIL=user@example.com",
	)
	if out, err := gitInit.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, out)
	}

	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(".gitignore", ".env\n*.secret\n")
	mustWrite(".env", "API_KEY=keep-me-intact\n")
	mustWrite("src/main.go", "package main\nfunc main() { println(\"v1\") }\n")
	mustWrite("src/keep.txt", "original")
	mustWrite("node_modules/pkg/a.js", "dep-v1")

	userGitAdd := exec.Command("git", "-C", ws, "add", ".gitignore", "src/main.go")
	if out, err := userGitAdd.CombinedOutput(); err != nil {
		t.Fatalf("user git add: %v\n%s", err, out)
	}
	userIndexBefore, err := os.ReadFile(filepath.Join(ws, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}

	sha, err := store.Capture(ctx, "tab:t1", "turn-1", ws)
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	if sha == "" {
		t.Fatal("expected non-empty checkpoint commit sha")
	}

	// User workspace .git/index must be untouched.
	userIndexAfter, err := os.ReadFile(filepath.Join(ws, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(userIndexBefore, userIndexAfter) {
		t.Fatal("shadowgit Capture modified user repository .git/index!")
	}

	// Simulate an agent modifying src/main.go, deleting src/keep.txt, creating src/extra.txt,
	// and also having an untracked ignored .env file untouched.
	mustWrite("src/main.go", "package main\nfunc main() { println(\"broken-v2\") }\n")
	if err := os.Remove(filepath.Join(ws, "src", "keep.txt")); err != nil {
		t.Fatal(err)
	}
	mustWrite("src/nested/newfile.txt", "should be removed on restore")
	mustWrite(".env", "API_KEY=updated-secret-stay-safe\n")

	st, err := store.Status(ctx, "tab:t1", "turn-1", ws)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Available {
		t.Fatal("expected Available checkpoint status")
	}
	for _, want := range []string{"src/main.go", "src/keep.txt", "src/nested/newfile.txt"} {
		if !slices.Contains(st.ChangedFiles, want) {
			t.Fatalf("Status missing %q in %v", want, st.ChangedFiles)
		}
	}
	if slices.Contains(st.ChangedFiles, ".env") {
		t.Fatalf(".env should remain gitignored, got %v", st.ChangedFiles)
	}

	res, err := store.Restore(ctx, "tab:t1", "turn-1", ws)
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if res.RestoredCount < 3 {
		t.Fatalf("expected >= 3 restored files, got %+v", res)
	}

	if b, err := os.ReadFile(filepath.Join(ws, "src", "main.go")); err != nil || string(b) != "package main\nfunc main() { println(\"v1\") }\n" {
		t.Fatalf("src/main.go not restored: err=%v got=%q", err, string(b))
	}
	if b, err := os.ReadFile(filepath.Join(ws, "src", "keep.txt")); err != nil || string(b) != "original" {
		t.Fatalf("src/keep.txt not restored: err=%v got=%q", err, string(b))
	}
	if _, err := os.Stat(filepath.Join(ws, "src", "nested", "newfile.txt")); !os.IsNotExist(err) {
		t.Fatalf("newly created unignored file should have been removed, stat err=%v", err)
	}
	if b, err := os.ReadFile(filepath.Join(ws, ".env")); err != nil || string(b) != "API_KEY=updated-secret-stay-safe\n" {
		t.Fatalf("CRITICAL: .env gitignored file must NOT be deleted or overwritten on Restore! err=%v got=%q", err, string(b))
	}
	if _, err := os.Stat(filepath.Join(ws, "node_modules", "pkg", "a.js")); err != nil {
		t.Fatalf("node_modules ignored file must remain intact: %v", err)
	}

	// Test DeleteScope cleanup.
	store.DeleteScope("tab:t1")
	stAfterDel, err := store.Status(ctx, "tab:t1", "turn-1", ws)
	if err != nil || stAfterDel.Available {
		t.Fatalf("expected unavailable status after DeleteScope, got %+v err=%v", stAfterDel, err)
	}
}

// 工作区根目录下有多个嵌套 git 仓库：快照要按文件记下嵌套仓库里的工作区文件（不含 .git），
// 恢复时不能把嵌套仓库目录整个删掉——那会把用户的其他项目删掉。
func TestShadowGitNestedReposRestoreKeepsRepos(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	ws := t.TempDir()
	store := New(filepath.Join(t.TempDir(), "shadow-git"))

	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn := func(dir string, args ...string) {
		t.Helper()
		full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)
		cmd := exec.Command("git", full...)
		cmd.Env = stripGitEnv("GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(t.TempDir(), "gitconfig"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	mustRead := func(rel string) (string, bool) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(rel)))
		if err != nil {
			return "", false
		}
		return string(b), true
	}
	exists := func(rel string) bool {
		t.Helper()
		_, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel)))
		return err == nil
	}

	// 父目录本身不是 git 仓库；两个直接子目录各自是仓库，一个子目录用自己的 .gitignore。
	for _, repo := range []string{"CTG_container", "CTG_domestic"} {
		mustWrite(repo+"/tracked.txt", "v1:"+repo)
		gitIn(filepath.Join(ws, repo), "init", "-q")
		gitIn(filepath.Join(ws, repo), "add", "tracked.txt")
		gitIn(filepath.Join(ws, repo), "commit", "-q", "-m", "init")
	}
	mustWrite("CTG_domestic/ignored.log", "log-v1")
	mustWrite("CTG_domestic/.gitignore", "*.log\n")
	mustWrite("top.txt", "top-v1")
	mustWrite("docs/readme.md", "docs-v1")

	if _, err := store.Capture(ctx, "tab:nested", "turn-1", ws); err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	for _, rel := range []string{"CTG_container/.git/HEAD", "CTG_domestic/.git/HEAD"} {
		if !exists(rel) {
			t.Fatalf("fixture: %s missing", rel)
		}
	}

	// 改一个嵌套仓库的文件、在另一个仓库新增文件、删掉一个快照里已有的文件；本轮新建普通目录与文件。
	mustWrite("CTG_container/tracked.txt", "v2:broken")
	mustWrite("CTG_domestic/added-this-turn.txt", "remove me")
	if err := os.Remove(filepath.Join(ws, "CTG_domestic", "ignored.log")); err != nil {
		t.Fatal(err)
	}
	mustWrite("newdir/a.txt", "remove me")
	mustWrite("scratch.txt", "remove me")

	st, err := store.Status(ctx, "tab:nested", "turn-1", ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CTG_container/tracked.txt",
		"CTG_domestic/added-this-turn.txt",
		"newdir/a.txt",
		"scratch.txt",
	} {
		if !slices.Contains(st.ChangedFiles, want) {
			t.Fatalf("Status missing %q in %v", want, st.ChangedFiles)
		}
	}
	if slices.Contains(st.ChangedFiles, "CTG_container/") || slices.Contains(st.ChangedFiles, "CTG_domestic/") {
		t.Fatalf("nested repo dirs must not be reported as opaque entries: %v", st.ChangedFiles)
	}

	if _, err := store.Restore(ctx, "tab:nested", "turn-1", ws); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	// 嵌套仓库还在，.git 还在，快照里已有的文件内容回到快照，本轮新增的文件被删。
	for _, repo := range []string{"CTG_container", "CTG_domestic"} {
		if !exists(repo + "/.git/HEAD") {
			t.Fatalf("CRITICAL: nested repo %s (with .git) was deleted by Restore", repo)
		}
		if got, ok := mustRead(repo + "/tracked.txt"); !ok || got != "v1:"+repo {
			t.Fatalf("%s/tracked.txt not restored: ok=%v got=%q", repo, ok, got)
		}
	}
	if exists("CTG_domestic/added-this-turn.txt") {
		t.Fatal("file added in a nested repo this turn should be removed")
	}
	if got, ok := mustRead("CTG_domestic/ignored.log"); !ok || got != "log-v1" {
		t.Fatalf("ignored file inside nested repo not restored: ok=%v got=%q", ok, got)
	}
	// 普通目录与文件照原有语义整目录删掉。
	if exists("newdir") || exists("newdir/a.txt") || exists("scratch.txt") {
		t.Fatal("plain files / dirs created this turn should be removed")
	}
	if got, ok := mustRead("top.txt"); !ok || got != "top-v1" {
		t.Fatalf("top.txt not restored: ok=%v got=%q", ok, got)
	}
	if got, ok := mustRead("docs/readme.md"); !ok || got != "docs-v1" {
		t.Fatalf("docs/readme.md not restored: ok=%v got=%q", ok, got)
	}
	// 嵌套仓库的 git 状态照常可用（.git 没被破坏）
	if out, err := exec.Command("git", "-C", filepath.Join(ws, "CTG_container"), "status", "--porcelain").Output(); err != nil || string(out) != "" {
		t.Fatalf("nested repo git status: err=%v out=%q", err, string(out))
	}
}

// 父目录自己也是一个 git 仓库：嵌套仓库被父仓库记成目录时，同样按文件纳入快照，恢复不删整个仓库。
func TestShadowGitNestedRepoInsideParentRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	ws := t.TempDir()
	store := New(filepath.Join(t.TempDir(), "shadow-git"))
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	readOr := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(rel)))
		if err != nil {
			return ""
		}
		return string(b)
	}
	write("app/main.txt", "app-v1")
	gitCmd := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = stripGitEnv("GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(t.TempDir(), "gitconfig"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitCmd(ws, "init", "-q")
	gitCmd(filepath.Join(ws, "app"), "init", "-q")
	if _, err := store.Capture(ctx, "tab:parent", "turn-1", ws); err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	write("app/main.txt", "app-v2")
	write("app/fresh.txt", "remove me")
	if _, err := store.Restore(ctx, "tab:parent", "turn-1", ws); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "app", ".git")); err != nil {
		t.Fatalf("nested repo .git was deleted: %v", err)
	}
	if got := readOr("app/main.txt"); got != "app-v1" {
		t.Fatalf("app/main.txt not restored: %q", got)
	}
	if _, err := os.Stat(filepath.Join(ws, "app", "fresh.txt")); !os.IsNotExist(err) {
		t.Fatalf("fresh.txt should be removed, err=%v", err)
	}
}

func TestShadowGitPlainDirectoryAndSymlinkEscape(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "host.txt")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := New(filepath.Join(t.TempDir(), "shadow-git"))
	if _, err := store.Capture(ctx, "conv:c1", "msg-1", ws); err != nil {
		t.Fatalf("Capture on non-git workspace failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outsideFile, filepath.Join(ws, "escape.txt")); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Restore(ctx, "conv:c1", "msg-1", ws); err == nil {
			t.Fatal("Restore must refuse escaping symlink")
		}
	}
}

func TestShadowGitNestedRepoSkipsDeepGitAndNodeModules(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	ws := t.TempDir()
	store := New(filepath.Join(t.TempDir(), "shadow-git"))

	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn := func(dir string, args ...string) {
		t.Helper()
		full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)
		cmd := exec.Command("git", full...)
		cmd.Env = stripGitEnv("GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(t.TempDir(), "gitconfig"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	write("outer/app.txt", "outer-v1")
	write("outer/deep/inner.txt", "inner-v1")
	write("outer/packages/a/node_modules/pkg/index.js", "dep-v1")
	gitIn(filepath.Join(ws, "outer"), "init", "-q")
	gitIn(filepath.Join(ws, "outer", "deep"), "init", "-q")

	if _, err := store.Capture(ctx, "tab:deep", "turn-1", ws); err != nil {
		t.Fatalf("Capture failed: %v", err)
	}

	// 修改更深层仓库的工作区文件与依赖目录文件，确认工作区文件受快照保护、node_modules 与深层 .git 不进快照
	write("outer/deep/inner.txt", "inner-v2")
	write("outer/packages/a/node_modules/pkg/index.js", "dep-v2")
	write("outer/deep/.git/HEAD", "ref: refs/heads/mutated\n")

	st, err := store.Status(ctx, "tab:deep", "turn-1", ws)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.ChangedFiles, "outer/deep/inner.txt") {
		t.Fatalf("deep nested worktree file missing from Status: %v", st.ChangedFiles)
	}
	for _, unexpected := range []string{
		"outer/packages/a/node_modules/pkg/index.js",
		"outer/deep/.git/HEAD",
	} {
		if slices.Contains(st.ChangedFiles, unexpected) {
			t.Fatalf("%s must be ignored during nested snapshot: %v", unexpected, st.ChangedFiles)
		}
	}
}
