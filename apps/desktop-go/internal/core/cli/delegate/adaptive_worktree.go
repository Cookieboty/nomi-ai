package delegate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

const cowCloneTimeout = 15 * time.Second

var cowDepCandidates = []string{
	"node_modules",
	".venv",
	"venv",
	"target",
	".pnpm-store",
	".next",
	"dist",
	"build",
}

// InPlaceTracker serializes in-place repository lease checks across concurrent dispatchers,
// closing the TOCTOU window between PrepareIsolation and tab registration.
type InPlaceTracker struct {
	mu     sync.Mutex
	leases map[string]map[string]struct{}
}

// SharedInPlaceTracker coordinates in-place leases across delegate and scheduled CLI tasks.
var SharedInPlaceTracker = NewInPlaceTracker()

// NewInPlaceTracker constructs an empty InPlaceTracker.
func NewInPlaceTracker() *InPlaceTracker {
	return &InPlaceTracker{
		leases: map[string]map[string]struct{}{},
	}
}

func normalizeGitRootKey(gitRoot string) string {
	if gitRoot == "" {
		return ""
	}
	return realPath(pth.Resolve(gitRoot))
}

// TryAcquire atomically checks for conflicting holders (internal leases or externalBusy) and,
// when idle, records an in-place lease for ownerKey on gitRoot.
func (t *InPlaceTracker) TryAcquire(gitRoot, ownerKey string, externalBusy func(realRoot string) bool) (release func(), inPlace bool) {
	if t == nil {
		return func() {}, true
	}
	key := normalizeGitRootKey(gitRoot)
	if key == "" {
		return func() {}, true
	}
	if ownerKey == "" {
		ownerKey = fmt.Sprintf("anon-%d", time.Now().UnixNano())
	}

	t.mu.Lock()
	holders := t.leases[key]
	for existing := range holders {
		if existing != ownerKey {
			t.mu.Unlock()
			return func() {}, false
		}
	}
	if externalBusy != nil && externalBusy(key) {
		t.mu.Unlock()
		return func() {}, false
	}
	if holders == nil {
		holders = map[string]struct{}{}
		t.leases[key] = holders
	}
	holders[ownerKey] = struct{}{}
	t.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if m := t.leases[key]; m != nil {
				delete(m, ownerKey)
				if len(m) == 0 {
					delete(t.leases, key)
				}
			}
		})
	}, true
}

// AdaptiveIsolationOptions configures adaptive in-place vs. CoW worktree isolation.
type AdaptiveIsolationOptions struct {
	SourceCwd    string
	TaskKey      string
	BaseBranch   string
	Tracker      *InPlaceTracker
	ExternalBusy func(realRoot string) bool
}

// PrepareAdaptiveIsolation runs single writers in place and upgrades concurrent writers on the
// same git repository to an isolated worktree seeded via CoW clones of gitignored dependency dirs.
func PrepareAdaptiveIsolation(opts AdaptiveIsolationOptions) (*IsolationHandle, func(), error) {
	root := ResolveGitRoot(opts.SourceCwd)
	if root == "" {
		return sharedCwd(opts.SourceCwd), func() {}, nil
	}
	base := trim(opts.BaseBranch)
	tracker := opts.Tracker
	if tracker == nil {
		tracker = SharedInPlaceTracker
	}

	if base != "" {
		commit, own, err := resolveBase(root, base)
		if err != nil {
			return nil, nil, err
		}
		if !own {
			h, err := createDetachedWorktree(opts.SourceCwd, root, opts.TaskKey, base, commit, "基于分支 "+base+" 在独立的 git worktree 里改：")
			if err != nil {
				return nil, nil, err
			}
			return h, func() {}, nil
		}
	}

	rel, ok := tracker.TryAcquire(root, opts.TaskKey, opts.ExternalBusy)
	if ok {
		return inPlace(opts.SourceCwd, root, base), rel, nil
	}

	// Concurrent write detected: create an isolated worktree at HEAD (unless repo has unborn HEAD).
	commitOut, err := git(root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	commit := trim(commitOut)
	if err != nil || commit == "" {
		return inPlace(opts.SourceCwd, root, base), func() {}, nil
	}

	branchName := base
	if branchName == "" {
		if bOut, bErr := git(root, "symbolic-ref", "--short", "-q", "HEAD"); bErr == nil {
			branchName = trim(bOut)
		}
	}
	h, err := createDetachedWorktree(opts.SourceCwd, root, opts.TaskKey, branchName, commit, "检测到同仓库并发写入，已自动隔离至独立 git worktree：")
	if err != nil {
		return nil, nil, err
	}
	return h, func() {}, nil
}

func createDetachedWorktree(sourceCwd, root, taskKey, baseBranch, commit, notePrefix string) (*IsolationHandle, error) {
	id := safeID(taskKey)
	wt := pth.Join(pth.Resolve(sourceCwd), hostports.DelegateWorktreeDir, id)
	EnsureDelegateExclude(root)
	if err := os.MkdirAll(pth.Dirname(wt), 0o777); err != nil {
		return nil, err
	}
	if existsSync(wt) {
		if _, err := git(root, "worktree", "remove", "--force", wt); err != nil {
			_ = os.RemoveAll(wt)
			_, _ = git(root, "worktree", "prune")
		}
	}
	if _, err := git(root, "worktree", "add", "--detach", wt, commit); err != nil {
		return nil, fmt.Errorf("无法创建委派 worktree：%s", err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), cowCloneTimeout)
	defer cancel()
	CloneIgnoredDepsCoW(ctx, root, wt)
	return &IsolationHandle{
		Kind:         IsoWorktree,
		Cwd:          wt,
		SourceCwd:    sourceCwd,
		GitRoot:      root,
		WorktreePath: wt,
		BaseBranch:   baseBranch,
		BaseCommit:   commit,
		Note:         notePrefix + wt,
	}, nil
}

// CloneIgnoredDepsCoW best-effort clones verified top-level gitignored dependency/build directories
// from gitRoot into worktreeRoot using platform copy-on-write primitives.
func CloneIgnoredDepsCoW(ctx context.Context, gitRoot, worktreeRoot string) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	realRoot := realPath(pth.Resolve(gitRoot))
	if realRoot == "" {
		return
	}
	for _, name := range cowDepCandidates {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		src := filepath.Join(realRoot, name)
		fi, err := os.Lstat(src)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		resolved := realPath(src)
		if rel, rErr := filepath.Rel(realRoot, resolved); rErr != nil || !insideRel(rel) {
			continue
		}
		dst := filepath.Join(worktreeRoot, name)
		if _, err := os.Lstat(dst); err == nil || !os.IsNotExist(err) {
			continue
		}
		if _, err := git(realRoot, "check-ignore", "-q", "--", name); err != nil {
			continue
		}
		var cmd *exec.Cmd
		if runtime.GOOS == "darwin" {
			cmd = exec.CommandContext(ctx, "cp", "-cR", src, dst)
		} else {
			cmd = exec.CommandContext(ctx, "cp", "--reflink=auto", "-R", src, dst)
		}
		if err := cmd.Run(); err != nil {
			_ = os.RemoveAll(dst)
		}
	}
}

func formatWorktreeBranchNote(baseBranch string) string {
	if strings.TrimSpace(baseBranch) != "" {
		return "基于分支 " + baseBranch + " 在独立的 git worktree 里做"
	}
	return "在独立的 git worktree 里做"
}
