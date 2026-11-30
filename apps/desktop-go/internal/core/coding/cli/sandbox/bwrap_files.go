package sandbox

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 按文件名的拒读规则（Categories.Files，如 .netrc、.git-credentials、.env、私钥）在 bwrap 下的落实。
//
// macOS Seatbelt 直接按路径正则拒读（根是主目录，工作目录不在主目录里时再加上工作目录，任意深度）。bwrap 只能挂载，
// 所以起进程前在同样的根下找出命中的文件，逐个用一个权限 0000 的空占位文件只读挂上去：沙箱里读得到 EACCES
// （Permission denied），和遮盖目录一样能被 DetectBwrapDenials 认出、弹授权请求；写 / 改权限是 EROFS、删 / 改名是 EBUSY；
// 占位文件是空的，真实内容不会露出来。
// 不用 /dev/null：读到的是一个空文件，CLI 不知道被挡，授权请求永远不会出现。
//
// 扫描有界：只走这两个根；不跟随符号链接目录（WalkDir 本身不跟）；跳过版本库元数据、依赖与构建缓存、已经整个遮盖的目录；
// 条目数、深度、挂载数都有上限，超出部分不遮盖（见 docs/development/security.md）。命中的是符号链接时挂到它解析后的
// 真实文件上（挂载跟着 inode 走，别的路径指过去也一样被挡）；只遮盖、从不因为扫描结果放开任何东西。

// 扫描上限
const (
	maxSecretScanEntries = 200_000
	maxSecretScanDepth   = 16
	maxSecretFileMasks   = 2_000
	secretScanTTL        = 20 * time.Second
)

// scanSkipNames：任何位置都不进去的目录（版本库元数据、依赖与缓存：量大且是公开包里的文件）
var scanSkipNames = map[string]bool{
	".git": true, ".hg": true, ".svn": true, "node_modules": true, "__pycache__": true,
}

// scanSkipHome：相对主目录、不进去的缓存目录
var scanSkipHome = []string{
	".cache", "Library", ".npm", ".pnpm-store", ".local/share/pnpm", ".local/share/Trash", ".yarn", ".bun",
	"go/pkg", ".cargo/registry", ".cargo/git", ".rustup", ".gradle", ".m2", ".ivy2", ".nuget", ".dotnet",
	".cocoapods", ".android", "snap", ".vscode-server", ".cursor-server",
}

// secretFile：扫到的一个命中文件（Path 为真实路径；Alias 是命中规则的符号链接路径，没有则为空）
type secretFile struct {
	Path  string
	Alias string
	Cat   string
}

type compiledRule struct {
	cat    string
	re     *regexp.Regexp
	except []*regexp.Regexp
}

// 规则（Files / Except）都只约束最后一段文件名：/ 开头的按完整文件名（Profile 里是 root/(.*/)?<rest>），
// 其余按后缀（root/.*<re>），中间不含 /。所以对「/文件名」匹配与 Profile 对完整路径匹配等价，不用每个根各编一套。
// TestFileRulesAreBasenameOnly 守着这个前提
var (
	nameRulesOnce sync.Once
	nameRules     []compiledRule
)

func fileNameRules() []compiledRule {
	nameRulesOnce.Do(func() {
		for _, c := range Categories {
			var ex []*regexp.Regexp
			for _, e := range c.Except {
				ex = append(ex, regexp.MustCompile(e))
			}
			for _, re := range c.Files {
				nameRules = append(nameRules, compiledRule{cat: c.ID, re: regexp.MustCompile(re), except: ex})
			}
		}
	})
	return nameRules
}

// matchName：「/文件名」命中哪个类别的规则（被 Except 排除的不算）
func matchName(name string) string {
	n := "/" + name
	for _, r := range fileNameRules() {
		if r.re.MatchString(n) {
			for _, e := range r.except {
				if e.MatchString(n) {
					return ""
				}
			}
			return r.cat
		}
	}
	return ""
}

type scanCacheEntry struct {
	at    time.Time
	files []secretFile
}

var (
	scanMu    sync.Mutex
	scanCache = map[string]scanCacheEntry{}
	// scanNow：测试里换掉以跳过缓存
	scanNow = time.Now
)

// scanSecretFiles：在 roots 下找命中 Categories.Files 的文件（不看授权；授权在 secretFileMasks 里过滤）。
// skip：整个遮盖掉的目录（不用进去）
func scanSecretFiles(home string, roots, skip []string) []secretFile {
	key := strings.Join(roots, "\x00") + "\x01" + strings.Join(skip, "\x00")
	scanMu.Lock()
	if e, ok := scanCache[key]; ok && scanNow().Sub(e.at) < secretScanTTL {
		scanMu.Unlock()
		return e.files
	}
	scanMu.Unlock()

	skipDirs := map[string]bool{}
	for _, d := range skip {
		skipDirs[d] = true
	}
	if home != "" {
		for _, d := range scanSkipHome {
			skipDirs[filepath.Join(home, d)] = true
		}
	}
	var out []secretFile
	seen := map[string]bool{}
	entries := 0
	for _, root := range roots {
		base := strings.Count(root, string(filepath.Separator))
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			entries++
			if entries > maxSecretScanEntries || len(out) >= maxSecretFileMasks {
				return fs.SkipAll
			}
			if d.IsDir() {
				if p != root && (scanSkipNames[d.Name()] || skipDirs[p] ||
					strings.Count(p, string(filepath.Separator))-base > maxSecretScanDepth) {
					return fs.SkipDir
				}
				return nil
			}
			cat := matchName(d.Name())
			if cat == "" {
				return nil
			}
			f := secretFile{Path: p, Cat: cat}
			if d.Type()&fs.ModeSymlink != 0 {
				t, err := filepath.EvalSymlinks(p)
				if err != nil {
					return nil
				}
				st, err := os.Stat(t)
				if err != nil || !st.Mode().IsRegular() {
					return nil
				}
				f = secretFile{Path: t, Alias: p, Cat: cat}
			} else if !d.Type().IsRegular() {
				return nil
			}
			if !seen[f.Path] {
				seen[f.Path] = true
				out = append(out, f)
			}
			return nil
		})
	}
	scanMu.Lock()
	now := scanNow()
	for k, e := range scanCache {
		if now.Sub(e.at) >= secretScanTTL {
			delete(scanCache, k)
		}
	}
	scanCache[key] = scanCacheEntry{at: now, files: out}
	scanMu.Unlock()
	return out
}

// secretFileMasks：这份配置在 bwrap 下要遮盖的命中文件：未授权的类别、没有单独授权读取（ReadFiles）、
// 不在已经整个遮盖的目录里
func secretFileMasks(s Spec) []secretFile {
	if s.Home == "" {
		return nil
	}
	home := realDir(s.Home)
	roots := []string{home}
	if s.Cwd != "" {
		if c := realDir(s.Cwd); c != "" && !isInside(c, home) {
			if st, err := os.Stat(c); err == nil && st.IsDir() {
				roots = append(roots, c)
			}
		}
	}
	var skip []string
	for _, m := range bwrapFixedMasks(s) {
		if m.Dir {
			skip = append(skip, m.Path)
		}
	}
	readOK := map[string]bool{}
	for _, f := range s.ReadFiles {
		for _, v := range variants(f) {
			readOK[v] = true
		}
	}
	var out []secretFile
	for _, f := range scanSecretFiles(home, roots, skip) {
		if s.Granted[f.Cat] || readOK[f.Path] || (f.Alias != "" && readOK[f.Alias]) {
			continue
		}
		// 缓存里的文件之后可能被删掉：不存在的不挂（bwrap 在只读根上建不出挂载点会整个起不来）
		if st, err := os.Stat(f.Path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		covered := false
		for _, d := range skip {
			if isInside(f.Path, d) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, f)
		}
	}
	return out
}

// denyPlaceholder：权限 0000 的空文件，用来只读挂到要遮盖的文件上。放在 Nomi 数据目录里（沙箱里数据目录被遮盖，
// 碰不到它）；没有数据目录或建不出来时返回 ""，调用方退回 /dev/null（仍然藏住内容，只是认不出拒绝）
var placeholderMu sync.Mutex

func denyPlaceholder(s Spec) string {
	nd, isDir, ok := statExisting(s.NomiData)
	if !ok || !isDir {
		return ""
	}
	dir := filepath.Join(nd, "sandbox")
	p := filepath.Join(dir, "deny-mask")
	placeholderMu.Lock()
	defer placeholderMu.Unlock()
	if st, err := os.Lstat(p); err == nil {
		if st.Mode().IsRegular() && st.Mode().Perm() == 0 && st.Size() == 0 {
			return p
		}
		if err := os.Remove(p); err != nil {
			return ""
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0)
	if err != nil {
		return ""
	}
	_ = f.Close()
	if err := os.Chmod(p, 0); err != nil {
		return ""
	}
	if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0 || st.Size() != 0 {
		return ""
	}
	return p
}
