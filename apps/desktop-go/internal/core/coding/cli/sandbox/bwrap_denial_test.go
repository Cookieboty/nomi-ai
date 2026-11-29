package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type denialFixture struct {
	home, nomi, protected, cwd string
	spec                       Spec
}

func newDenialFixture(t *testing.T) denialFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := denialFixture{
		home:      filepath.Join(tmp, "home"),
		nomi:      filepath.Join(tmp, "userdata"),
		protected: filepath.Join(tmp, "finance"),
	}
	f.cwd = filepath.Join(f.home, "work")
	for _, d := range []string{f.cwd, filepath.Join(f.home, ".ssh"), filepath.Join(f.home, ".aws"),
		filepath.Join(f.nomi, "harness", "prompt-images"), filepath.Join(f.nomi, "gateway", "claude", "t1"), f.protected} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.spec = Spec{Home: f.home, Cwd: f.cwd, CwdWritable: true, NomiData: f.nomi, Protected: []string{f.protected},
		ReadAllow: []string{filepath.Join(f.nomi, "harness", "prompt-images")},
		Writable:  []string{filepath.Join(f.nomi, "gateway", "claude", "t1")}, Granted: map[string]bool{}}
	return f
}

func TestDetectBwrapDenials(t *testing.T) {
	f := newDenialFixture(t)
	ssh := filepath.Join(f.home, ".ssh", "id_ed25519")
	cases := []struct {
		name, out string
		want      []Denial
	}{
		{"coreutils cat", "cat: " + ssh + ": Permission denied",
			[]Denial{{Op: "file-read-data", Path: ssh, Rule: "read:ssh"}}},
		{"ls tilde", "ls: cannot open directory '~/.aws': Permission denied",
			[]Denial{{Op: "file-read-data", Path: filepath.Join(f.home, ".aws"), Rule: "read:cloud"}}},
		{"node", "Error: EACCES: permission denied, open '" + ssh + "'",
			[]Denial{{Op: "file-read-data", Path: ssh, Rule: "read:ssh"}}},
		{"python", "PermissionError: [Errno 13] Permission denied: '" + filepath.Join(f.protected, "a.csv") + "'",
			[]Denial{{Op: "file-read-data", Path: filepath.Join(f.protected, "a.csv"), Rule: "read:protected"}}},
		{"write", "sh: 1: cannot create " + filepath.Join(f.protected, "x") + ": Permission denied",
			[]Denial{{Op: "file-write-create", Path: filepath.Join(f.protected, "x"), Rule: "write:protected"}}},
		{"write category", "touch: cannot touch '" + filepath.Join(f.home, ".ssh", "k") + "': Permission denied",
			[]Denial{{Op: "file-write-create", Path: filepath.Join(f.home, ".ssh", "k"), Rule: "write"}}},
		{"nomi data", "cat: " + filepath.Join(f.nomi, "secrets.json") + ": Permission denied",
			[]Denial{{Op: "file-read-data", Path: filepath.Join(f.nomi, "secrets.json"), Rule: "read:nomi"}}},
		{"duplicates collapse", "cat: " + ssh + ": Permission denied\ncat: " + ssh + ": Permission denied",
			[]Denial{{Op: "file-read-data", Path: ssh, Rule: "read:ssh"}}},
		// 不是遮盖处的拒绝（脚本没执行位）不报
		{"unrelated", "bash: " + filepath.Join(f.cwd, "run.sh") + ": Permission denied", nil},
		// 只提到路径、没有拒绝报错的不报
		{"no error", "reading " + ssh + " ...", nil},
		{"empty", "", nil},
	}
	for _, c := range cases {
		got := DetectBwrapDenials(c.out, f.spec)
		if len(got) != len(c.want) {
			t.Fatalf("%s: got %+v want %+v", c.name, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%s: got %+v want %+v", c.name, got[i], c.want[i])
			}
		}
	}
	// 授权过的类别不再遮盖，也就不再报
	g := f.spec
	g.Granted = map[string]bool{"ssh": true}
	if got := DetectBwrapDenials("cat: "+ssh+": Permission denied", g); len(got) != 0 {
		t.Fatalf("granted ssh still reported: %+v", got)
	}
	// 归类沿用 macOS 的规则：类别 → 可授权；Nomi 数据目录 → 不可授权
	if r, ok := Classify(Denial{Path: ssh, Rule: "read:ssh"}, f.home); !ok || r.Kind != "category" || r.Value != "ssh" {
		t.Fatalf("classify ssh = %+v %v", r, ok)
	}
	if r, ok := Classify(Denial{Path: filepath.Join(f.home, ".ssh", "k"), Rule: "write"}, f.home); !ok || r.Kind != "category" || r.Value != "ssh" {
		t.Fatalf("classify ssh write = %+v %v", r, ok)
	}
	if _, ok := Classify(Denial{Path: filepath.Join(f.nomi, "x"), Rule: "read:nomi"}, f.home); ok {
		t.Fatal("nomi data must not be grantable")
	}
}

func TestCwdBlocked(t *testing.T) {
	f := newDenialFixture(t)
	check := func(name, cwd string, granted map[string]bool, wantRule string) {
		t.Helper()
		_ = os.MkdirAll(cwd, 0o755)
		s := f.spec
		s.Cwd = cwd
		if granted != nil {
			s.Granted = granted
		}
		m, ok := CwdBlocked(s)
		if wantRule == "" {
			if ok {
				t.Fatalf("%s: unexpectedly blocked by %+v", name, m)
			}
			return
		}
		if !ok || m.Rule != wantRule {
			t.Fatalf("%s: got %+v %v, want rule %s", name, m, ok, wantRule)
		}
	}
	check("normal project", f.cwd, nil, "")
	check("inside nomi data", filepath.Join(f.nomi, "projects", "p1"), nil, "read:nomi")
	check("nomi data itself", f.nomi, nil, "read:nomi")
	check("rebound gateway dir inside nomi data", filepath.Join(f.nomi, "gateway", "claude", "t1"), nil, "")
	check("parent of nomi data", filepath.Dir(f.nomi), nil, "")
	check("home (parent of masked dirs)", f.home, nil, "")
	check("protected folder", filepath.Join(f.protected, "q1"), nil, "read:protected")
	check("ungranted ssh", filepath.Join(f.home, ".ssh"), nil, "read:ssh")
	check("granted ssh", filepath.Join(f.home, ".ssh"), map[string]bool{"ssh": true}, "")
	s := f.spec
	s.Cwd = filepath.Join(f.nomi, "missing")
	if _, ok := CwdBlocked(s); ok {
		t.Fatal("nonexistent cwd must not be reported (spawn reports it)")
	}
	// 受保护文件夹在数据目录里时优先报受保护（它最后遮盖）
	s = f.spec
	s.Protected = []string{filepath.Join(f.nomi, "vault")}
	s.Cwd = filepath.Join(f.nomi, "vault", "p")
	_ = os.MkdirAll(s.Cwd, 0o755)
	if m, ok := CwdBlocked(s); !ok || m.Rule != "read:protected" {
		t.Fatalf("protected inside nomi = %+v %v", m, ok)
	}
}

// 真跑 bwrap：可授权的遮盖处读写得到 Permission denied，并能被认成拒绝；数据目录照旧「不存在」；放行的子目录照常可用
func TestBwrapDeniesGrantableMasks(t *testing.T) {
	if runtime.GOOS != "linux" || !Supported() {
		t.Skip("bwrap not available")
	}
	if !bwrapHasPerms() {
		t.Skip("bwrap without --perms")
	}
	f := newDenialFixture(t)
	secret := filepath.Join(f.home, ".ssh", "id_test")
	if err := os.WriteFile(secret, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	nomiSecret := filepath.Join(f.nomi, "secrets.json")
	if err := os.WriteFile(nomiSecret, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	gw := filepath.Join(f.nomi, "gateway", "claude", "t1")
	run := func(s Spec, script string) (string, error) {
		file, args := WrapSpec("/bin/sh", []string{"-c", script}, s)
		out, err := exec.Command(file, args...).CombinedOutput()
		return string(out), err
	}
	out, _ := run(f.spec, "cat "+secret+"; touch "+filepath.Join(f.home, ".ssh", "new")+"; cat "+nomiSecret+"; echo ok > "+gw+"/w && cat "+gw+"/w")
	if !strings.Contains(out, secret+": Permission denied") {
		t.Fatalf("masked ssh read should be EACCES: %q", out)
	}
	if strings.Contains(out, "\nk\n") || strings.HasPrefix(out, "k") {
		t.Fatalf("secret leaked: %q", out)
	}
	if !strings.Contains(out, nomiSecret+": No such file or directory") {
		t.Fatalf("nomi data stays hidden: %q", out)
	}
	if !strings.Contains(out, "\nok") {
		t.Fatalf("rebound gateway dir inside nomi data must stay writable: %q", out)
	}
	ds := DetectBwrapDenials(out, f.spec)
	rules := map[string]bool{}
	for _, d := range ds {
		rules[d.Rule+" "+d.Path] = true
	}
	if !rules["read:ssh "+secret] || !rules["write "+filepath.Join(f.home, ".ssh", "new")] {
		t.Fatalf("denials = %+v from %q", ds, out)
	}
	// 授权 ssh 后同一条命令读得到
	g := f.spec
	g.Granted = map[string]bool{"ssh": true}
	if out, err := run(g, "cat "+secret); err != nil || strings.TrimSpace(out) != "k" {
		t.Fatalf("granted ssh read = %q %v", out, err)
	}
	// 进程里 chmod 回来也只是一个空目录，拿不到真实文件
	if out, _ := run(f.spec, "chmod 700 "+filepath.Join(f.home, ".ssh")+" 2>&1; cat "+secret+" 2>&1"); strings.Contains(out, "\nk") || strings.TrimSpace(out) == "k" {
		t.Fatalf("chmod inside sandbox leaked secret: %q", out)
	}
}
