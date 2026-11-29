package sandbox

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Linux（bwrap）没有 macOS 那样带 Nomi 标记的系统违规日志。被挡下的访问只能从 CLI 自己的工具输出里认：
// 可授权的位置挂的是权限 0000 的空 tmpfs，沙箱里读写都得到 EACCES；工具输出里同一行既有拒绝的报错、
// 又有落在被遮盖处的路径，才算一次拒绝。归类与授权仍走 Classify / 标签上的授权请求，和 macOS 共用一套。
//
// 这是「CLI 说它被拒」而不是内核日志：伪造只会多弹一条授权请求（用户照样要点允许，范围也只限这个被遮盖的类别 /
// 受保护文件夹），Nomi 数据目录不可授权，伪造它只记日志。

// MaskedRoot：bwrap 下被遮盖的一处与它对应的规则（read:<类别> / read:protected / read:nomi）
type MaskedRoot struct {
	Path string
	Rule string
	// Dir：遮盖的是整个目录（否则是单个文件）
	Dir bool
}

// BwrapMasked：这份配置在 bwrap 下遮盖的位置（真实存在的目录与文件，与 BuildBwrapArgs 一致），
// 包括按文件名规则扫出来的文件（命中的是符号链接时，链接路径也列上，便于从报错里认出来）
func BwrapMasked(s Spec) []MaskedRoot {
	out := bwrapFixedMasks(s)
	for _, f := range secretFileMasks(s) {
		out = append(out, MaskedRoot{Path: f.Path, Rule: "read:" + f.Cat})
		if f.Alias != "" {
			out = append(out, MaskedRoot{Path: f.Alias, Rule: "read:" + f.Cat})
		}
	}
	return out
}

// bwrapFixedMasks：按固定路径遮盖的目录与文件（类别的 Dirs、数据目录、受保护位置），不扫描
func bwrapFixedMasks(s Spec) []MaskedRoot {
	var out []MaskedRoot
	add := func(raw, rule string) {
		if p, isDir, ok := statExisting(raw); ok && p != "/" {
			out = append(out, MaskedRoot{Path: p, Rule: rule, Dir: isDir})
		}
	}
	if s.Home != "" {
		home := s.Home
		if h, isDir, ok := statExisting(s.Home); ok && isDir {
			home = h
		}
		for _, c := range Categories {
			if s.Granted[c.ID] {
				continue
			}
			for _, d := range c.Dirs {
				add(filepath.Join(home, d), "read:"+c.ID)
			}
		}
	}
	if _, isDir, ok := statExisting(s.NomiData); ok && isDir {
		add(s.NomiData, "read:nomi")
	}
	for _, p := range s.Protected {
		add(p, "read:protected")
	}
	return out
}

// reboundInNomi：NomiData 里重新挂回来的子目录（ReadAllow / Writable）
func reboundInNomi(s Spec, nomi string) []string {
	var out []string
	for _, list := range [][]string{s.ReadAllow, s.Writable, s.WritableFiles} {
		for _, p := range list {
			if r, _, ok := statExisting(p); ok && isInside(r, nomi) {
				out = append(out, r)
			}
		}
	}
	return out
}

// CwdBlocked：工作目录落在被遮盖的位置里（bwrap 会先挂工作目录、再被遮盖盖掉，--chdir 失败、进程起不来）。
// NomiData 里重新挂回来的子目录不算；受保护文件夹优先报（它最后遮盖）
func CwdBlocked(s Spec) (MaskedRoot, bool) {
	cwd, isDir, ok := statExisting(s.Cwd)
	if !ok || !isDir {
		return MaskedRoot{}, false
	}
	var hit *MaskedRoot
	for _, m := range bwrapFixedMasks(s) {
		if !m.Dir || !isInside(cwd, m.Path) {
			continue
		}
		if m.Rule == "read:nomi" {
			back := false
			for _, r := range reboundInNomi(s, m.Path) {
				if isInside(cwd, r) {
					back = true
					break
				}
			}
			if back {
				continue
			}
		}
		m := m
		if hit == nil || m.Rule == "read:protected" {
			hit = &m
		}
	}
	if hit == nil {
		return MaskedRoot{}, false
	}
	return *hit, true
}

// 一行里像「被拒」的报错：coreutils / shell（Permission denied、Operation not permitted）、Node（EACCES / EPERM）、
// Python（PermissionError / Errno 13）
var denyLineRe = regexp.MustCompile(`(?i)permission denied|operation not permitted|\beacces\b|\beperm\b|permissionerror|errno 13\b`)

// 写入类的报错用词：归成 write 规则（界面显示「写」）
var writeLineRe = regexp.MustCompile(`(?i)cannot create|can't create|cannot touch|cannot mkdir|cannot make directory|cannot remove|` +
	`cannot move|for writing|\bwrite\b|read-only file system`)

// 行里的路径：绝对路径或 ~/ 开头，到空白、引号、反引号、冒号等为止
var pathTokRe = regexp.MustCompile("(?:~|/)[^\\s'\"`:,;()\\[\\]{}<>|]*")

const maxScanBytes = 256 * 1024

// DetectBwrapDenials：从一段工具输出里认出被 bwrap 遮盖挡下的访问（同一条只报一次）。
// 只认这份配置真遮盖了的位置；授权过的类别不在 BwrapMasked 里，不会再报
func DetectBwrapDenials(output string, s Spec) []Denial {
	if output == "" {
		return nil
	}
	if len(output) > maxScanBytes {
		output = output[:maxScanBytes]
	}
	masked := BwrapMasked(s)
	if len(masked) == 0 {
		return nil
	}
	home := s.Home
	var out []Denial
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		if !denyLineRe.MatchString(line) {
			continue
		}
		write := writeLineRe.MatchString(line)
		for _, tok := range pathTokRe.FindAllString(line, -1) {
			tok = strings.TrimRight(tok, ".")
			if strings.HasPrefix(tok, "~") {
				if home == "" || (tok != "~" && !strings.HasPrefix(tok, "~/")) {
					continue
				}
				tok = filepath.Join(home, strings.TrimPrefix(tok, "~"))
			}
			if !filepath.IsAbs(tok) || hasControl(tok) {
				continue
			}
			p := filepath.Clean(tok)
			real := realDir(p)
			for _, m := range masked {
				var root string
				for _, v := range variants(m.Path) {
					// 报错里的路径可能是指向被遮盖文件的另一个符号链接：按真实路径再比一次
					if isInside(p, v) || (real != p && isInside(real, v)) {
						root = v
						break
					}
				}
				if root == "" {
					continue
				}
				rule := m.Rule
				if write {
					switch rule {
					case "read:protected":
						rule = "write:protected"
					case "read:nomi":
						rule = "write:nomi"
					default:
						rule = "write"
					}
				}
				key := rule + "\x00" + p
				if !seen[key] {
					seen[key] = true
					op := "file-read-data"
					if write {
						op = "file-write-create"
					}
					out = append(out, Denial{Op: op, Path: p, Rule: rule})
				}
				break
			}
		}
	}
	return out
}
