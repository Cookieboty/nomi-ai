package harness

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/sandbox"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func requireBwrap(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" || !sandbox.Supported() {
		t.Skip("Linux bwrap sandbox not available")
	}
}

// bwrapOrch：真实布局（数据目录与主目录、工作目录分开），沙箱开着，假 CLI
func bwrapOrch(t *testing.T, root, home, cwd string) *Orchestrator {
	t.Helper()
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	t.Setenv("NOMI_MOCK_DELAY_MS", "10")
	t.Chdir(repoRoot(t))
	idle := 0.0
	return New(Deps{Root: root, Home: home, DefaultCwd: cwd, LegacyDefaultCwd: cwd, Logger: nopLogger{},
		Ports: nopPorts{}, IdleReclaimMs: &idle, Sandbox: &SandboxDeps{Enabled: func() bool { return true }}})
}

// Linux：沙箱里的 CLI 读 ~/.ssh 被 bwrap 挡下（Permission denied）→ 标签上出现「SSH 与 Git 凭据」的授权请求；
// 本会话允许后下一轮按新配置重开，同一条读取成功，不再弹请求
func TestBwrapDenialFromToolOutputBecomesGrant(t *testing.T) {
	requireBwrap(t)
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(tmp, "home")
	work := filepath.Join(home, "work")
	_ = os.MkdirAll(work, 0o755)
	secret := filepath.Join(home, ".ssh", "id_test")
	if err := os.MkdirAll(filepath.Dir(secret), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("sekret-k"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOMI_MOCK_READ_PATH", secret)
	o := bwrapOrch(t, filepath.Join(tmp, "userdata", "harness"), home, work)
	defer o.Dispose()
	tab := o.CreateTab(util.NewObj("backend", "claude"))
	id := str(tab, "id")

	var mu sync.Mutex
	var outputs []string
	snapshot := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), outputs...) }
	o.events.On("event", func(a any) {
		if p, ok := a.(*util.Obj); ok && p.Get("tabId") == id {
			if ev, ok := p.Get("event").(*util.Obj); ok && ev.Get("type") == "tool" {
				if s, ok := ev.Get("output").(string); ok {
					mu.Lock()
					outputs = append(outputs, s)
					mu.Unlock()
				}
			}
		}
	})

	awaitSend(t, o, id, "read my key")
	p := pendingOf(o, id)
	if len(p) != 1 || p[0].Get("kind") != "category" || p[0].Get("value") != "ssh" || p[0].Get("path") != secret {
		t.Fatalf("pending = %v (tool outputs %q)", util.Stringify(p), snapshot())
	}
	for _, s := range snapshot() {
		if strings.Contains(s, "sekret-k") {
			t.Fatalf("secret leaked before grant: %q", s)
		}
	}
	if !o.SandboxReply(id, str(p[0], "id"), "session") {
		t.Fatal("SandboxReply failed")
	}
	mu.Lock()
	outputs = nil
	mu.Unlock()
	awaitSend(t, o, id, "continue")
	if len(pendingOf(o, id)) != 0 {
		t.Fatalf("still pending after grant: %v", util.Stringify(pendingOf(o, id)))
	}
	found := false
	for _, s := range snapshot() {
		if strings.Contains(s, "sekret-k") {
			found = true
		}
	}
	if !found {
		t.Fatalf("granted read did not succeed on the next turn: %q", snapshot())
	}
}

// Linux：项目在 Nomi 数据目录里时，起 CLI 前就给出能看懂的报错（以前 bwrap --chdir 失败，只看到「退出码 1」）；
// 工作目录是数据目录的上级（主目录）时照常运行
func TestBwrapCwdInsideDataDirFailsClearly(t *testing.T) {
	requireBwrap(t)
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(tmp, "home")
	userdata := filepath.Join(home, ".config", "Nomi")
	proj := filepath.Join(userdata, "projects", "p1")
	_ = os.MkdirAll(proj, 0o755)
	o := bwrapOrch(t, filepath.Join(userdata, "harness"), home, home)
	defer o.Dispose()
	want := i18n.T("electron.common.sandbox-cwd-blocked", proj, i18n.T("electron.common.app-private-data-folder"))
	for _, b := range []string{"claude", "codex", "grok"} {
		tab := o.CreateTab(util.NewObj("backend", b, "cwd", proj))
		_, err := o.SendTab(str(tab, "id"), "hi", nil, false).Wait()
		if err == nil || err.Error() != want {
			t.Fatalf("%s: err = %v, want %q", b, err, want)
		}
	}
	o.mu.Lock()
	leaked := len(o.sbx.tokens)
	o.mu.Unlock()
	if leaked != 0 {
		t.Fatalf("blocked spawns left %d sandbox tokens", leaked)
	}
	// 主目录（数据目录的上级）照常：数据目录在里面被遮盖，工作目录不受影响
	tab := o.CreateTab(util.NewObj("backend", "claude", "cwd", home))
	awaitSend(t, o, str(tab, "id"), "hi")
}

// Linux：按文件名的拒读规则——~/.netrc（ssh 类别）与项目里的 .env（密钥文件，按文件授权）在沙箱里读到 Permission denied，
// 标签上出现对应的授权请求；允许后下一轮读到内容，另一个没授权的 .env 仍然挡着
func TestBwrapSecretFileDenialBecomesGrant(t *testing.T) {
	requireBwrap(t)
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(tmp, "home")
	work := filepath.Join(home, "work")
	_ = os.MkdirAll(work, 0o755)
	write := func(p, v string) {
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	netrc := filepath.Join(home, ".netrc")
	env := filepath.Join(work, ".env")
	write(netrc, "machine x password NETRC-SEKRET")
	write(env, "API=ENV-SEKRET")
	write(filepath.Join(work, ".env.local"), "API=LOCAL-SEKRET")
	o := bwrapOrch(t, filepath.Join(tmp, "userdata", "harness"), home, work)
	defer o.Dispose()

	var mu sync.Mutex
	outputs := map[string][]string{}
	o.events.On("event", func(a any) {
		if p, ok := a.(*util.Obj); ok {
			if ev, ok := p.Get("event").(*util.Obj); ok && ev.Get("type") == "tool" {
				if s, ok := ev.Get("output").(string); ok {
					mu.Lock()
					outputs[str(p, "tabId")] = append(outputs[str(p, "tabId")], s)
					mu.Unlock()
				}
			}
		}
	})
	take := func(id string) string {
		mu.Lock()
		defer mu.Unlock()
		s := strings.Join(outputs[id], "\n")
		outputs[id] = nil
		return s
	}

	for _, c := range []struct {
		path, secret, kind, value string
	}{
		{netrc, "NETRC-SEKRET", "category", "ssh"},
		{env, "ENV-SEKRET", "read", env},
	} {
		t.Setenv("NOMI_MOCK_READ_PATH", c.path) // 每个标签自己的 CLI 进程启动时读
		tab := o.CreateTab(util.NewObj("backend", "claude", "cwd", work))
		id := str(tab, "id")
		awaitSend(t, o, id, "read it")
		out := take(id)
		if strings.Contains(out, c.secret) || !strings.Contains(out, "Permission denied") {
			t.Fatalf("%s before grant: %q", c.path, out)
		}
		p := pendingOf(o, id)
		if len(p) != 1 || p[0].Get("kind") != c.kind || p[0].Get("value") != c.value {
			t.Fatalf("%s pending = %v", c.path, util.Stringify(p))
		}
		if !o.SandboxReply(id, str(p[0], "id"), "session") {
			t.Fatal("SandboxReply failed")
		}
		awaitSend(t, o, id, "continue")
		if out := take(id); !strings.Contains(out, c.secret) {
			t.Fatalf("%s after grant: %q", c.path, out)
		}
		if len(pendingOf(o, id)) != 0 {
			t.Fatalf("%s: pending after grant: %v", c.path, util.Stringify(pendingOf(o, id)))
		}
	}
	// 按文件授权只放开那一个：同目录的 .env.local 仍然挡着
	t.Setenv("NOMI_MOCK_READ_PATH", filepath.Join(work, ".env.local"))
	tab := o.CreateTab(util.NewObj("backend", "claude", "cwd", work))
	id := str(tab, "id")
	awaitSend(t, o, id, "read it")
	if out := take(id); strings.Contains(out, "LOCAL-SEKRET") || !strings.Contains(out, "Permission denied") {
		t.Fatalf(".env.local: %q", out)
	}
}
