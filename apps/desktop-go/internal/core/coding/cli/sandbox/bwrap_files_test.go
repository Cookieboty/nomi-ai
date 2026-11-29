package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func resetScanCache() {
	scanMu.Lock()
	scanCache = map[string]scanCacheEntry{}
	scanMu.Unlock()
}

type filesFixture struct {
	tmp, home, proj, outside, nomi string
	secrets                        map[string]string // 路径 → 内容
	spec                           Spec
}

func newFilesFixture(t *testing.T) filesFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	resetScanCache()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := filesFixture{tmp: tmp, home: filepath.Join(tmp, "home"), outside: filepath.Join(tmp, "elsewhere"),
		nomi: filepath.Join(tmp, "userdata")}
	f.proj = filepath.Join(f.home, "work", "app")
	f.secrets = map[string]string{
		filepath.Join(f.home, ".netrc"):                  "NETRC-SECRET",
		filepath.Join(f.home, ".git-credentials"):        "GITCRED-SECRET",
		filepath.Join(f.home, ".env"):                    "HOMEENV-SECRET",
		filepath.Join(f.home, "certs", "server.key"):     "KEY-SECRET",
		filepath.Join(f.home, "certs", "my-private.pem"): "PEM-SECRET",
		filepath.Join(f.home, "vault.kdbx"):              "KDBX-SECRET",
		filepath.Join(f.proj, ".env"):                    "PROJENV-SECRET",
		filepath.Join(f.proj, ".env.local"):              "PROJLOCAL-SECRET",
	}
	public := map[string]string{
		filepath.Join(f.proj, ".env.example"):                    "EXAMPLE-OK",
		filepath.Join(f.proj, "node_modules", "pkg", "test.key"): "NODEMOD-OK",
		filepath.Join(f.proj, ".git", "hooks", "x.key"):          "GIT-OK",
		filepath.Join(f.home, ".cache", "tool", "cache.key"):     "CACHE-OK",
		filepath.Join(f.proj, "cert.pem"):                        "PUBLIC-CERT-OK",
		filepath.Join(f.outside, ".env"):                         "OUTSIDE-SECRET",
	}
	for p, v := range f.secrets {
		mustWrite(t, p, v)
	}
	for p, v := range public {
		mustWrite(t, p, v)
	}
	_ = os.MkdirAll(f.nomi, 0o755)
	f.spec = Spec{Home: f.home, Cwd: f.proj, CwdWritable: true, NomiData: f.nomi, Granted: map[string]bool{}}
	return f
}

func mustWrite(t *testing.T, p, v string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(v+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func maskPaths(s Spec) []string {
	var out []string
	for _, f := range secretFileMasks(s) {
		out = append(out, f.Path)
	}
	sort.Strings(out)
	return out
}

// 扫描：与 macOS 同一套规则与根（主目录 + 主目录外的工作目录），跳过依赖 / 版本库 / 缓存，不跟随符号链接目录
func TestSecretFileMasksScope(t *testing.T) {
	f := newFilesFixture(t)
	// 符号链接目录指到主目录外：不跟进去
	if err := os.Symlink(f.outside, filepath.Join(f.home, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	// 命中规则的符号链接文件：挂到它指向的真实文件上
	realKey := filepath.Join(f.outside, "deploy.key")
	mustWrite(t, realKey, "LINKED-KEY-SECRET")
	if err := os.Symlink(realKey, filepath.Join(f.home, "deploy.key")); err != nil {
		t.Fatal(err)
	}
	resetScanCache()
	got := maskPaths(f.spec)
	var want []string
	for p := range f.secrets {
		want = append(want, p)
	}
	want = append(want, realKey)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("masks:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, m := range secretFileMasks(f.spec) {
		if m.Path == realKey && m.Alias != filepath.Join(f.home, "deploy.key") {
			t.Fatalf("symlink alias = %q", m.Alias)
		}
	}

	// 授权：类别放开该类别的文件；单独授权读取（ReadFiles）只放开那一个文件
	g := f.spec
	g.Granted = map[string]bool{"ssh": true}
	for _, p := range maskPaths(g) {
		if strings.HasSuffix(p, ".netrc") || strings.HasSuffix(p, ".git-credentials") {
			t.Fatalf("granted ssh still masks %s", p)
		}
	}
	r := f.spec
	r.ReadFiles = []string{filepath.Join(f.proj, ".env")}
	for _, p := range maskPaths(r) {
		if p == filepath.Join(f.proj, ".env") {
			t.Fatal("ReadFiles grant still masked")
		}
	}
	if len(maskPaths(r)) != len(got)-1 {
		t.Fatalf("ReadFiles should unmask exactly one file: %v", maskPaths(r))
	}

	// 已经整个遮盖的目录里的文件不再单独挂；工作目录在主目录外时它也是根
	_ = os.MkdirAll(filepath.Join(f.home, ".ssh"), 0o700)
	mustWrite(t, filepath.Join(f.home, ".ssh", "id.key"), "X")
	o := f.spec
	o.Cwd = f.outside
	resetScanCache()
	paths := maskPaths(o)
	for _, p := range paths {
		if strings.HasPrefix(p, filepath.Join(f.home, ".ssh")) {
			t.Fatalf("file inside a masked dir mounted separately: %s", p)
		}
	}
	found := false
	for _, p := range paths {
		if p == filepath.Join(f.outside, ".env") {
			found = true
		}
	}
	if !found {
		t.Fatalf("cwd outside home must be scanned too: %v", paths)
	}

	// 扫描结果有缓存；文件之后被删掉时不再挂（否则 bwrap 建不出挂载点）
	if err := os.Remove(filepath.Join(f.home, ".netrc")); err != nil {
		t.Fatal(err)
	}
	for _, p := range maskPaths(f.spec) {
		if p == filepath.Join(f.home, ".netrc") {
			t.Fatal("deleted file still masked")
		}
	}
	// 项目里有 .env 不会让工作目录被当成遮盖处
	if _, ok := CwdBlocked(f.spec); ok {
		t.Fatal("a project containing .env must not block spawn")
	}
}

// 真跑 bwrap：命中的文件读写都得到 Permission denied、内容不露出、能认出拒绝并归到对应类别；
// 例外（.env.example）、依赖目录里的公开文件照常可读；授权后可读；沙箱里删不掉、改不了权限、写不进真实文件
func TestBwrapMasksSecretFiles(t *testing.T) {
	if runtime.GOOS != "linux" || !Supported() {
		t.Skip("bwrap not available")
	}
	f := newFilesFixture(t)
	var targets []string
	for p := range f.secrets {
		targets = append(targets, p)
	}
	sort.Strings(targets)
	run := func(s Spec, script string) string {
		file, args := WrapSpec("/bin/sh", []string{"-c", script}, s)
		out, _ := exec.Command(file, args...).CombinedOutput()
		return string(out)
	}
	cat := "cat"
	for _, p := range targets {
		cat += " '" + p + "'"
	}
	out := run(f.spec, cat+" 2>&1; cat '"+filepath.Join(f.proj, ".env.example")+"' '"+
		filepath.Join(f.proj, "node_modules", "pkg", "test.key")+"' '"+filepath.Join(f.proj, "cert.pem")+"'")
	for p, v := range f.secrets {
		if strings.Contains(out, v) {
			t.Fatalf("secret %s leaked: %q", p, out)
		}
		if !strings.Contains(out, p+": Permission denied") {
			t.Fatalf("%s should be EACCES: %q", p, out)
		}
	}
	for _, ok := range []string{"EXAMPLE-OK", "NODEMOD-OK", "PUBLIC-CERT-OK"} {
		if !strings.Contains(out, ok) {
			t.Fatalf("%s should stay readable: %q", ok, out)
		}
	}
	rules := map[string]string{}
	for _, d := range DetectBwrapDenials(out, f.spec) {
		rules[d.Path] = d.Rule
	}
	want := map[string]string{
		filepath.Join(f.home, ".netrc"): "read:ssh", filepath.Join(f.home, ".git-credentials"): "read:ssh",
		filepath.Join(f.home, ".env"): "read:secret-files", filepath.Join(f.proj, ".env"): "read:secret-files",
		filepath.Join(f.home, "certs", "server.key"): "read:secret-files", filepath.Join(f.home, "vault.kdbx"): "read:keys",
	}
	for p, r := range want {
		if rules[p] != r {
			t.Fatalf("denial for %s = %q want %q (all %v)", p, rules[p], r, rules)
		}
	}
	// 归类：ssh 文件 → 类别授权；密钥文件 → 按文件授权
	if req, ok := Classify(Denial{Path: filepath.Join(f.home, ".netrc"), Rule: "read:ssh"}, f.home); !ok || req.Kind != "category" || req.Value != "ssh" {
		t.Fatalf("classify .netrc = %+v", req)
	}
	if req, ok := Classify(Denial{Path: filepath.Join(f.proj, ".env"), Rule: "read:secret-files"}, f.home); !ok || req.Kind != "read" || req.Value != filepath.Join(f.proj, ".env") {
		t.Fatalf("classify .env = %+v", req)
	}

	// 沙箱里改不动遮盖：删、改名、改权限、写都失败，真实文件不变
	netrc := filepath.Join(f.home, ".netrc")
	out = run(f.spec, "rm -f '"+netrc+"'; mv '"+netrc+"' '"+netrc+".x'; chmod 644 '"+netrc+"'; echo pwn > '"+netrc+"'; cat '"+netrc+"'")
	if b, _ := os.ReadFile(netrc); string(b) != "NETRC-SECRET\n" {
		t.Fatalf("real file changed: %q (sandbox said %q)", b, out)
	}
	if strings.Contains(out, "NETRC-SECRET") {
		t.Fatalf("leaked after tampering: %q", out)
	}
	// 占位文件在数据目录里、权限 0000、空
	ph := filepath.Join(f.nomi, "sandbox", "deny-mask")
	if st, err := os.Lstat(ph); err != nil || st.Mode().Perm() != 0 || st.Size() != 0 || !st.Mode().IsRegular() {
		t.Fatalf("placeholder %s: %v %v", ph, st, err)
	}

	// 类别 Dirs 里本身是文件的条目（历史记录、.pypirc）也是 EACCES，而不是 /dev/null 的空文件
	hist := filepath.Join(f.home, ".zsh_history")
	pypirc := filepath.Join(f.home, ".pypirc")
	mustWrite(t, hist, "HIST-SECRET")
	mustWrite(t, pypirc, "PYPI-SECRET")
	out = run(f.spec, "cat '"+hist+"' '"+pypirc+"' 2>&1")
	if strings.Contains(out, "SECRET") || !strings.Contains(out, hist+": Permission denied") || !strings.Contains(out, pypirc+": Permission denied") {
		t.Fatalf("file entries in Dirs: %q", out)
	}
	ds := DetectBwrapDenials(out, f.spec)
	if len(ds) != 2 || ds[0].Rule != "read:personal" || ds[1].Rule != "read:cloud" || !RoutineRead(ds[1], f.home) {
		t.Fatalf("dir-list file denials = %+v", ds)
	}

	// 授权：ssh 类别 → .netrc 可读；单独授权项目 .env → 只有它可读
	g := f.spec
	g.Granted = map[string]bool{"ssh": true}
	if out := run(g, "cat '"+netrc+"'"); strings.TrimSpace(out) != "NETRC-SECRET" {
		t.Fatalf("granted ssh: %q", out)
	}
	r := f.spec
	r.ReadFiles = []string{filepath.Join(f.proj, ".env")}
	out = run(r, "cat '"+filepath.Join(f.proj, ".env")+"' '"+filepath.Join(f.proj, ".env.local")+"' 2>&1")
	if !strings.Contains(out, "PROJENV-SECRET") || strings.Contains(out, "PROJLOCAL-SECRET") {
		t.Fatalf("per-file grant: %q", out)
	}
}

// 扫描按「/文件名」匹配，前提是每条规则只约束最后一段：去掉开头的 / 与 [^/] 之后不能再有 /；
// 并且对一批路径与 Profile 的完整路径正则结果一致
func TestFileRulesAreBasenameOnly(t *testing.T) {
	for _, c := range Categories {
		for _, re := range append(append([]string{}, c.Files...), c.Except...) {
			if strings.Contains(strings.ReplaceAll(strings.TrimPrefix(re, "/"), "[^/]", ""), "/") {
				t.Fatalf("rule %q constrains more than the file name; update matchName", re)
			}
		}
	}
	root := "/home/u"
	for _, p := range []string{"/home/u/.netrc", "/home/u/a/b/.netrc", "/home/u/x.netrc", "/home/u/.env", "/home/u/p/.env.local",
		"/home/u/p/.env.example", "/home/u/p/foo.env", "/home/u/k/server.key", "/home/u/k/a-private.pem", "/home/u/k/cert.pem",
		"/home/u/v.kdbx", "/home/u/v.kdb", "/home/u/.git-credentials", "/home/u/x.jks", "/home/u/keyring"} {
		want := ""
		for _, c := range Categories {
			hit := false
			for _, re := range c.Files {
				var full string
				if rest, ok := strings.CutPrefix(re, "/"); ok {
					full = "^" + regexp.QuoteMeta(root) + "/(.*/)?" + rest
				} else {
					full = "^" + regexp.QuoteMeta(root) + "/.*" + re
				}
				if regexp.MustCompile(full).MatchString(p) {
					hit = true
				}
			}
			for _, e := range c.Except {
				if regexp.MustCompile(e).MatchString(p) {
					hit = false
				}
			}
			if hit {
				want = c.ID
				break
			}
		}
		if got := matchName(filepath.Base(p)); got != want {
			t.Fatalf("%s: matchName = %q, Profile-style = %q", p, got, want)
		}
	}
}
