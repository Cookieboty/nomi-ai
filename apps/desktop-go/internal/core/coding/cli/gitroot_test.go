package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// gitDiff 带上仓库根：项目里同一个仓库的两个文件夹在右栏合成一段
func TestGitDiffReportsGitRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	sub := filepath.Join(repo, "api")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	real, _ := filepath.EvalSymlinks(repo)
	diff := func(dir string) *util.Obj {
		return GitDiff(dir)
	}
	for _, dir := range []string{repo, sub} {
		r := diff(dir)
		if r.Get("ok") != true {
			t.Fatalf("%s: %v", dir, r.Get("error"))
		}
		got, _ := r.Get("gitRoot").(string)
		if g, _ := filepath.EvalSymlinks(got); g != real {
			t.Fatalf("%s: gitRoot = %q, want %q", dir, got, real)
		}
	}
	if r := diff(t.TempDir()); r.Get("gitRoot") != nil {
		t.Fatal("not a repo: no gitRoot")
	}
}

// gitSummary 与 gitDiff 的规模一致（文件数按 status 行、增删按 numstat HEAD），但不带整份 diff
func TestGitSummaryMatchesDiff(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("a.txt", "1\n2\n3\n")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	write("a.txt", "1\nx\n3\n4\n") // +2 -1
	write("new.txt", "n\n")        // 未跟踪：只计数

	s, d := GitSummary(repo), GitDiff(repo)
	if s.Get("ok") != true {
		t.Fatalf("summary: %v", s.Get("error"))
	}
	if s.Get("status") != d.Get("status") {
		t.Fatalf("status %q vs %q", s.Get("status"), d.Get("status"))
	}
	if s.Get("added") != 2.0 || s.Get("removed") != 1.0 {
		t.Fatalf("added/removed = %v/%v", s.Get("added"), s.Get("removed"))
	}
	if s.Has("diff") {
		t.Fatal("summary must not carry the diff text")
	}
	// 并行跑的 diff 结果各就各位
	if d.Get("diff") == "" || d.Get("unstaged") == "" || d.Get("stat") == "" {
		t.Fatalf("diff fields missing: %v", d)
	}

	if r := GitSummary(t.TempDir()); r.Get("ok") != false {
		t.Fatal("not a repo: ok=false")
	}
}

// gitRepos：一个目录下直接子目录各自是 git 仓库时按名字列出来；父目录自己的仓库、普通子目录、
// 同一个仓库的普通子目录都不算（它们由 gitRoot 合成一段）。
func TestGitReposFindsNestedProjects(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	gitIn := func(dir string, args ...string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(root, "no-gitconfig"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
	repos := func(dir string) []string {
		t.Helper()
		var names []string
		for _, p := range GitRepos(dir) {
			names = append(names, filepath.Base(p))
		}
		return names
	}

	// 父目录不是仓库：两个子目录各自是仓库，一个是普通目录
	plainParent := filepath.Join(root, "plain")
	for _, name := range []string{"b-repo", "a-repo"} {
		gitIn(filepath.Join(plainParent, name), "init", "-q")
	}
	if err := os.MkdirAll(filepath.Join(plainParent, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := repos(plainParent); !slices.Equal(got, []string{"a-repo", "b-repo"}) {
		t.Fatalf("plain parent: %v", got)
	}

	// 只有一个子仓库：不分区，照常显示父目录
	single := filepath.Join(root, "single")
	gitIn(filepath.Join(single, "only"), "init", "-q")
	if got := repos(single); got != nil {
		t.Fatalf("single nested repo should not force sections: %v", got)
	}

	// 父目录也是仓库：子仓库和普通子目录都不算；父目录里只有一个子仓库时也不分区
	parentRepo := filepath.Join(root, "parent")
	gitIn(parentRepo, "init", "-q")
	gitIn(filepath.Join(parentRepo, "sub"), "init", "-q")
	if got := repos(parentRepo); got != nil {
		t.Fatalf("parent repo with one nested repo should not force sections: %v", got)
	}
	gitIn(filepath.Join(parentRepo, "vendor"), "init", "-q")
	if got := repos(parentRepo); !slices.Equal(got, []string{"sub", "vendor"}) {
		t.Fatalf("parent repo: %v", got)
	}

	if got := GitRepos(t.TempDir()); got != nil {
		t.Fatalf("empty dir: %v", got)
	}
}
