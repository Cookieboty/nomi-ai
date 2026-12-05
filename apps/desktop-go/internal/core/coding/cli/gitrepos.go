package cli

// gitrepos.go：一个目录下直接子目录各自是 git 仓库时，列出这些子仓库供改动面板分段。

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 嵌套仓库扫描的上限：一个文件夹下直接子目录都是独立 git 仓库时，改动面板按仓库分段显示。
const (
	gitNestedMaxDirs  = 200
	gitNestedMaxRepos = 50
)

// nestedRepoRoot：dir 本身就是一个独立 git 仓库的根（.git 目录，或 worktree / submodule 的 gitfile）。
func nestedRepoRoot(dir string) bool {
	dir = deviceRealPath(dir)
	// rev-parse 的 --is-inside-work-tree 只在 --show-toplevel 取不到仓库根时才输出 false：读到 toplevel 就说明在仓库里
	r := gitExecWith(dir, []string{"rev-parse", "--show-toplevel"}, gitLocalMs, "", 64*1024, GitEnv())
	if r.err != "" {
		return false
	}
	top := ""
	for _, l := range strings.Split(strings.ReplaceAll(r.Stdout, "\r\n", "\n"), "\n") {
		if t := util.JSTrim(l); t != "" {
			top = t
			break
		}
	}
	return top != "" && deviceRealPath(top) == dir
}

// deviceRealPath：解析符号链接后的真实路径（dir 已由 ReadDir 枚举，这里只差链接这一层）
func deviceRealPath(p string) string {
	if r, err := desktop.RealpathNative(p); err == nil {
		return r
	}
	return p
}

// GitRepos = gitRepos：cwd 下直接子目录里有多个各自独立的 git 仓库（一个目录里放了多个项目）时，
// 按名字排序列出这些子仓库（最多 gitNestedMaxRepos 个），让改动面板按仓库分段显示；
// 其余情况为空（cwd 自己是一个仓库、只有一个子仓库：面板显示 cwd 即可，单个子仓库没有改动时在段里显示「干净」）。
// 父仓库里的普通子目录不算：同一个仓库的文件夹由 gitRoot 合成一段。
func GitRepos(cwd string) []string {
	if cwd == "" {
		return nil
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		return nil
	}
	var subs []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
			continue
		}
		subs = append(subs, filepath.Join(cwd, e.Name()))
		if len(subs) >= gitNestedMaxDirs {
			break
		}
	}
	// 普通目录远多于仓库：并发探测，仓库父目录也不至于把面板卡住
	repos := make([]string, len(subs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, sub := range subs {
		wg.Add(1)
		go func(i int, sub string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if isRoot := nestedRepoRoot(sub); isRoot {
				repos[i] = sub
			}
		}(i, sub)
	}
	wg.Wait()
	var out []string
	for _, r := range repos {
		if r != "" {
			out = append(out, r)
		}
	}
	if len(out) < 2 {
		return nil
	}
	sort.Strings(out)
	if len(out) > gitNestedMaxRepos {
		out = out[:gitNestedMaxRepos]
	}
	return out
}
