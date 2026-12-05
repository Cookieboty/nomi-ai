package shadowgit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

const (
	// MaxFileBytes caps individual snapshotted file size at 10 MiB to keep checkpoints fast and bounded.
	MaxFileBytes int64 = 10 << 20
	mainRef            = "refs/heads/main"
	cpRefPrefix        = "refs/nomi-checkpoints/"
)

var defaultExclude = strings.Join([]string{
	"# Nomi Shadow Git Excludes",
	".git/",
	".nomi*/",
	"node_modules/",
	".venv/",
	"venv/",
	"target/",
	".pnpm-store/",
	".next/",
	"dist/",
	"build/",
	"",
}, "\n")

var safeTurnRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// Store manages non-invasive workspace snapshots backed by isolated shadow git repositories.
type Store struct {
	root   string
	mu     sync.Mutex
	scopes map[string]*sync.Mutex
}

// StatusResult describes how a workspace currently differs from a captured checkpoint.
type StatusResult struct {
	Available    bool
	Commit       string
	ChangedFiles []string
}

// RestoreResult reports the outcome of rolling a workspace back to a checkpoint.
type RestoreResult struct {
	RestoredCount int
	RestoredFiles []string
}

// New constructs a shadowgit Store rooted at dir (for example filepath.Join(userData, "shadow-git")).
func New(dir string) *Store {
	return &Store{
		root:   dir,
		scopes: map[string]*sync.Mutex{},
	}
}

func (s *Store) lockScope(scopeID string) func() {
	s.mu.Lock()
	m := s.scopes[scopeID]
	if m == nil {
		m = &sync.Mutex{}
		s.scopes[scopeID] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

func scopeDir(root, scopeID string) string {
	sum := sha256.Sum256([]byte(scopeID))
	return filepath.Join(root, hex.EncodeToString(sum[:12]))
}

func checkpointRef(turnID string) string {
	clean := safeTurnRe.ReplaceAllString(strings.TrimSpace(turnID), "-")
	clean = strings.Trim(clean, ".-")
	if clean == "" {
		clean = "turn"
	}
	return cpRefPrefix + clean
}

func stripGitEnv(extra ...string) []string {
	drop := map[string]bool{
		"GIT_DIR":                          true,
		"GIT_WORK_TREE":                    true,
		"GIT_COMMON_DIR":                   true,
		"GIT_INDEX_FILE":                   true,
		"GIT_OBJECT_DIRECTORY":             true,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	}
	env := make([]string, 0, len(os.Environ())+len(extra))
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			env = append(env, kv)
		}
	}
	return append(env, extra...)
}

func gitEnv(shadowDir, workTree, indexFile string) []string {
	extra := []string{
		"GIT_DIR=" + shadowDir,
		"GIT_WORK_TREE=" + workTree,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Nomi Checkpoint",
		"GIT_AUTHOR_EMAIL=checkpoint@nomi.local",
		"GIT_COMMITTER_NAME=Nomi Checkpoint",
		"GIT_COMMITTER_EMAIL=checkpoint@nomi.local",
	}
	if indexFile != "" {
		extra = append(extra, "GIT_INDEX_FILE="+indexFile)
	}
	return stripGitEnv(extra...)
}

func runGit(ctx context.Context, env []string, workTree string, stdin []byte, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = workTree
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.Bytes(), fmt.Errorf("git %v: %s", args, msg)
	}
	return stdout.Bytes(), nil
}

func validateWorkspace(workspaceRoot string) (string, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return "", errors.New("empty workspace root")
	}
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(realRoot)
	if err != nil || !fi.IsDir() {
		return "", errors.New("workspace is not an existing directory")
	}
	return realRoot, nil
}

func (s *Store) ensureRepo(ctx context.Context, scopeID, realWorkTree string) (string, error) {
	if s.root == "" {
		return "", errors.New("shadowgit root is empty")
	}
	dir := scopeDir(s.root, scopeID)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		env := stripGitEnv("GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
		if _, err := runGit(ctx, env, realWorkTree, nil, "init", "--bare", dir); err != nil {
			return "", err
		}
		_ = os.WriteFile(filepath.Join(dir, "info", "exclude"), []byte(defaultExclude), 0o600)
		// Configure core.worktree only dynamically via GIT_WORK_TREE, keeping bare repo portable.
		_, _ = runGit(ctx, gitEnv(dir, realWorkTree, ""), realWorkTree, nil, "config", "core.autocrlf", "false")
		_, _ = runGit(ctx, gitEnv(dir, realWorkTree, ""), realWorkTree, nil, "config", "core.quotepath", "false")
	}
	return dir, nil
}

func isSymlinkEscaping(realRoot, rel string) bool {
	abs := filepath.Join(realRoot, filepath.FromSlash(rel))
	cur := realRoot
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return true
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return false
			}
			return true
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				// Broken symlink: check link target lexically so external targets are caught.
				linkTarget, rErr := os.Readlink(cur)
				if rErr != nil {
					return true
				}
				if !filepath.IsAbs(linkTarget) {
					linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
				}
				cleanTarget := filepath.Clean(linkTarget)
				r, relErr := filepath.Rel(realRoot, cleanTarget)
				return relErr != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator))
			}
			r, relErr := filepath.Rel(realRoot, resolved)
			if relErr != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
				return true
			}
			if i == len(parts)-1 {
				_ = abs
				return false
			}
		}
	}
	return false
}

func splitNullPaths(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	parts := bytes.Split(raw, []byte{0})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) > 0 {
			out = append(out, string(p))
		}
	}
	return out
}

// isNestedRepoDir：rel 是不是一个独立 git 仓库的根（.git 目录，或 worktree / submodule 的 gitfile）。
// 工作区根目录下嵌套的仓库，影子 git 只会把目录本身列成未跟踪项；快照要按文件记下里面的工作区文件，
// 恢复时只删本轮新增的文件，不能把整个仓库目录（连同 .git）删掉。
func isNestedRepoDir(realRoot, rel string) bool {
	abs := filepath.Join(realRoot, filepath.FromSlash(rel))
	fi, err := os.Lstat(abs)
	if err != nil || !fi.IsDir() {
		return false
	}
	fi, err = os.Lstat(filepath.Join(abs, ".git"))
	if err != nil {
		return false
	}
	return fi.IsDir() || fi.Mode().IsRegular()
}

// expandNestedPaths：paths 里嵌套 git 仓库下的路径展开成工作区文件（不含仓库自己的 .git，含更深一层仓库的文件）；
// 嵌套仓库的目录本身不进 index（git 会打印 Ignoring path）。positions 是路径在 paths 里的位置，展开项跟着原位置走。
func expandNestedPaths(realRoot string, paths []string) (expanded []string, positions []int) {
	for i, rel := range paths {
		dir := strings.TrimSuffix(rel, "/")
		for {
			if isNestedRepoDir(realRoot, dir) {
				for _, f := range workTreeFiles(realRoot, dir) {
					expanded = append(expanded, f)
					positions = append(positions, i)
				}
				break
			}
			next := filepath.ToSlash(filepath.Dir(dir))
			if next == dir || next == "." || next == "/" {
				break
			}
			dir = next
		}
	}
	return expanded, positions
}

// workTreeFiles：嵌套仓库 root 下的工作区文件（相对工作区根的斜杠路径），排除该仓库自己的 .git 元数据与影子 git 的默认忽略项。
func workTreeFiles(realRoot, root string) []string {
	base := filepath.Join(realRoot, filepath.FromSlash(root))
	var out []string
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(base, p)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		name := d.Name()
		ignored := name == ".git"
		if d.IsDir() && !ignored {
			// 嵌套仓库里可能还有更深一层仓库：跳过它自己的 .git 与各层构建/依赖目录，工作区文件照样纳入快照
			switch name {
			case "node_modules", ".nomi", ".venv", "venv", "target", ".pnpm-store", ".next", "dist", "build":
				ignored = true
			}
		}
		if ignored {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			out = append(out, root+"/"+rel)
		}
		return nil
	})
	return out
}

// Capture creates an isolated workspace snapshot before an agent turn and binds it to turnID.
func (s *Store) Capture(ctx context.Context, scopeID, turnID, workspaceRoot string) (string, error) {
	if s == nil || scopeID == "" || turnID == "" {
		return "", errors.New("invalid checkpoint arguments")
	}
	realRoot, err := validateWorkspace(workspaceRoot)
	if err != nil {
		return "", err
	}
	unlock := s.lockScope(scopeID)
	defer unlock()

	dir, err := s.ensureRepo(ctx, scopeID, realRoot)
	if err != nil {
		return "", err
	}

	tmpIdx := filepath.Join(dir, fmt.Sprintf("idx-cap-%d", os.Getpid()))
	defer os.Remove(tmpIdx)
	env := gitEnv(dir, realRoot, tmpIdx)

	parent := ""
	if out, err := runGit(ctx, env, realRoot, nil, "rev-parse", "--verify", "--quiet", mainRef); err == nil {
		parent = strings.TrimSpace(string(out))
		_, _ = runGit(ctx, env, realRoot, nil, "read-tree", parent)
	}

	// List all previously tracked and currently unignored files.
	lsRaw, err := runGit(ctx, env, realRoot, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	var listed []string
	for _, rel := range splitNullPaths(lsRaw) {
		if seen[rel] || rel == ".git" || strings.HasPrefix(rel, ".git/") {
			continue
		}
		seen[rel] = true
		abs := filepath.Join(realRoot, filepath.FromSlash(rel))
		fi, statErr := os.Lstat(abs)
		if statErr == nil {
			if isSymlinkEscaping(realRoot, rel) {
				continue
			}
			if !fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 && fi.Size() > MaxFileBytes {
				continue
			}
		} else if !os.IsNotExist(statErr) {
			continue
		}
		listed = append(listed, rel)
	}
	// 嵌套 git 仓库：ls-files 只给出仓库目录本身，展开成里面的工作区文件（不含仓库自己的 .git），
	// 否则快照里没有这些文件，恢复时整个仓库目录会被当成新增项删掉。
	// 普通目录（如本轮新建、里面没有嵌套仓库）照原样记下，恢复时整目录删掉。
	nested := map[int]bool{}
	extra, positions := expandNestedPaths(realRoot, listed)
	for _, pos := range positions {
		nested[pos] = true
	}
	after := make([][]string, len(listed))
	for i, rel := range extra {
		after[positions[i]] = append(after[positions[i]], rel)
	}
	var pathsBuf bytes.Buffer
	put := func(rel string) {
		if seen[rel] || rel == ".git" || strings.HasPrefix(rel, ".git/") || isSymlinkEscaping(realRoot, rel) {
			return
		}
		if fi, statErr := os.Lstat(filepath.Join(realRoot, filepath.FromSlash(rel))); statErr != nil || fi.IsDir() {
			return
		}
		seen[rel] = true
		pathsBuf.WriteString(rel)
		pathsBuf.WriteByte(0)
	}
	for i, rel := range listed {
		if !nested[i] {
			pathsBuf.WriteString(rel)
			pathsBuf.WriteByte(0)
			continue
		}
		for _, f := range after[i] {
			put(f)
		}
	}

	if pathsBuf.Len() > 0 {
		if _, err := runGit(ctx, env, realRoot, pathsBuf.Bytes(), "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
			return "", err
		}
	}

	treeRaw, err := runGit(ctx, env, realRoot, nil, "write-tree")
	if err != nil {
		return "", err
	}
	treeSHA := strings.TrimSpace(string(treeRaw))

	commitArgs := []string{"commit-tree", treeSHA, "-m", "checkpoint:" + turnID}
	if parent != "" {
		commitArgs = append(commitArgs, "-p", parent)
	}
	commitRaw, err := runGit(ctx, env, realRoot, nil, commitArgs...)
	if err != nil {
		return "", err
	}
	commitSHA := strings.TrimSpace(string(commitRaw))

	if _, err := runGit(ctx, env, realRoot, nil, "update-ref", mainRef, commitSHA); err != nil {
		return "", err
	}
	if _, err := runGit(ctx, env, realRoot, nil, "update-ref", checkpointRef(turnID), commitSHA); err != nil {
		return "", err
	}
	return commitSHA, nil
}

func (s *Store) diffAgainstCheckpoint(ctx context.Context, dir, realRoot, turnID string) (commitSHA string, trackedChanged []string, untrackedAdded []string, err error) {
	baseEnv := gitEnv(dir, realRoot, "")
	out, revErr := runGit(ctx, baseEnv, realRoot, nil, "rev-parse", "--verify", "--quiet", checkpointRef(turnID))
	if revErr != nil || strings.TrimSpace(string(out)) == "" {
		return "", nil, nil, nil
	}
	commitSHA = strings.TrimSpace(string(out))

	tmpIdx := filepath.Join(dir, fmt.Sprintf("idx-stat-%d", os.Getpid()))
	defer os.Remove(tmpIdx)
	env := gitEnv(dir, realRoot, tmpIdx)

	if _, err := runGit(ctx, env, realRoot, nil, "read-tree", commitSHA); err != nil {
		return "", nil, nil, err
	}
	diffRaw, err := runGit(ctx, env, realRoot, nil, "diff-index", "--name-only", "-z", commitSHA)
	if err != nil {
		return "", nil, nil, err
	}
	otherRaw, err := runGit(ctx, env, realRoot, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", nil, nil, err
	}
	return commitSHA, splitNullPaths(diffRaw), splitNullPaths(otherRaw), nil
}

// Status reports whether a checkpoint exists for turnID and which unignored files changed since it.
func (s *Store) Status(ctx context.Context, scopeID, turnID, workspaceRoot string) (StatusResult, error) {
	if s == nil || scopeID == "" || turnID == "" {
		return StatusResult{}, nil
	}
	realRoot, err := validateWorkspace(workspaceRoot)
	if err != nil {
		return StatusResult{}, err
	}
	unlock := s.lockScope(scopeID)
	defer unlock()

	dir := scopeDir(s.root, scopeID)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		return StatusResult{}, nil
	}
	commitSHA, trackedChanged, untrackedAdded, err := s.diffAgainstCheckpoint(ctx, dir, realRoot, turnID)
	if err != nil || commitSHA == "" {
		return StatusResult{}, err
	}

	seen := map[string]bool{}
	var changed []string
	for _, f := range append(trackedChanged, untrackedAdded...) {
		if f == "" || seen[f] || isSymlinkEscaping(realRoot, f) {
			continue
		}
		seen[f] = true
		changed = append(changed, f)
	}
	sort.Strings(changed)
	return StatusResult{
		Available:    true,
		Commit:       commitSHA,
		ChangedFiles: changed,
	}, nil
}

// Restore rolls back tracked files to turnID's snapshot and removes unignored files created afterwards,
// while strictly preserving gitignored files and refusing symlink escapes.
func (s *Store) Restore(ctx context.Context, scopeID, turnID, workspaceRoot string) (RestoreResult, error) {
	if s == nil || scopeID == "" || turnID == "" {
		return RestoreResult{}, errors.New("invalid restore arguments")
	}
	realRoot, err := validateWorkspace(workspaceRoot)
	if err != nil {
		return RestoreResult{}, err
	}
	unlock := s.lockScope(scopeID)
	defer unlock()

	dir := scopeDir(s.root, scopeID)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		return RestoreResult{}, errors.New("checkpoint repository not found")
	}
	commitSHA, trackedChanged, untrackedAdded, err := s.diffAgainstCheckpoint(ctx, dir, realRoot, turnID)
	if err != nil {
		return RestoreResult{}, err
	}
	if commitSHA == "" {
		return RestoreResult{}, errors.New("checkpoint not found for turn")
	}

	// Guard against symlink escapes before touching the workspace.
	for _, rel := range append(append([]string{}, trackedChanged...), untrackedAdded...) {
		if rel != "" && isSymlinkEscaping(realRoot, rel) {
			return RestoreResult{}, fmt.Errorf("refusing to restore across escaping symlink: %s", rel)
		}
	}

	tmpIdx := filepath.Join(dir, fmt.Sprintf("idx-rst-%d", os.Getpid()))
	defer os.Remove(tmpIdx)
	env := gitEnv(dir, realRoot, tmpIdx)

	if _, err := runGit(ctx, env, realRoot, nil, "read-tree", "--reset", "-u", commitSHA); err != nil {
		return RestoreResult{}, err
	}
	if _, err := runGit(ctx, env, realRoot, nil, "checkout-index", "-a", "-f"); err != nil {
		return RestoreResult{}, err
	}

	// Remove newly added unignored files while leaving .gitignore / info/exclude files (e.g. .env, node_modules) untouched.
	// 嵌套 git 仓库的目录本身永远不整目录删除：快照时已在里面的文件由 read-tree 恢复，本轮新增的按文件删。
	for _, rel := range untrackedAdded {
		if rel == "" || rel == ".git" || strings.HasPrefix(rel, ".git/") || isNestedRepoDir(realRoot, rel) {
			continue
		}
		abs := filepath.Join(realRoot, filepath.FromSlash(rel))
		_ = os.RemoveAll(abs)
		pruneEmptyParents(filepath.Dir(abs), realRoot)
	}

	seen := map[string]bool{}
	var restored []string
	for _, f := range append(trackedChanged, untrackedAdded...) {
		if f != "" && !seen[f] {
			seen[f] = true
			restored = append(restored, f)
		}
	}
	sort.Strings(restored)
	return RestoreResult{
		RestoredCount: len(restored),
		RestoredFiles: restored,
	}, nil
}

func pruneEmptyParents(dir, stopAt string) {
	for dir != stopAt && strings.HasPrefix(dir, stopAt+string(filepath.Separator)) {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// DeleteScope removes the shadow repository for a closed tab or deleted conversation.
func (s *Store) DeleteScope(scopeID string) {
	if s == nil || s.root == "" || scopeID == "" {
		return
	}
	unlock := s.lockScope(scopeID)
	defer unlock()
	_ = os.RemoveAll(scopeDir(s.root, scopeID))
}
