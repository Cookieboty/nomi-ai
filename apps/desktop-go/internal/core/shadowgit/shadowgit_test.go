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
