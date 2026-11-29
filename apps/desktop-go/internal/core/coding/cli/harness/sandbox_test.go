package harness

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/sandbox"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/prompts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func pendingOf(o *Orchestrator, id string) []*util.Obj {
	for _, x := range o.ListTabs().Get("tabs").([]any) {
		t := x.(*util.Obj)
		if t.Get("id") == id {
			if p, ok := t.Get("sandboxPending").([]any); ok {
				out := []*util.Obj{}
				for _, e := range p {
					out = append(out, e.(*util.Obj))
				}
				return out
			}
		}
	}
	return nil
}

// 违规 → 标签上的授权请求；本会话允许 / 始终允许 / 不允许；受保护文件夹不能在这里授权
func TestSandboxRequests(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	var persisted []SandboxGrant
	idle := 0.0
	o := New(Deps{Root: filepath.Join(tmp, "h"), Home: "/Users/me", DefaultCwd: proj, Logger: nopLogger{}, Ports: nopPorts{},
		IdleReclaimMs: &idle, Sandbox: &SandboxDeps{
			Enabled: func() bool { return true },
			Always:  func() []SandboxGrant { return persisted },
			Persist: func(g SandboxGrant) { persisted = append(persisted, g) },
		}})
	defer o.Dispose()
	tab := o.CreateTab(util.NewObj("backend", "claude", "cwd", proj, "activate", false))
	id := util.Str(tab.Get("id"))
	o.mu.Lock()
	o.sbx.tokens = map[string]string{"tok": id}
	o.mu.Unlock()

	deny := func(rule, path string) {
		o.onSandboxDeny(sandbox.Denial{Token: "tok", Rule: rule, Op: "file-read-data", Path: path, Proc: "cat"})
	}
	deny("read:ssh", "/Users/me/.ssh/config")
	deny("read:ssh", "/Users/me/.ssh/id_ed25519") // 同一类只挂一次
	deny("write", "/Users/me/.ai-usage/logs/a.log")
	deny("read:protected", "/Users/me/finance/a.pdf")
	deny("read:nomi", "/Users/me/Library/Application Support/nomi/chat/x.json") // 不让授权，不挂
	o.onSandboxDeny(sandbox.Denial{Token: "unknown", Rule: "read:ssh", Path: "/x"})
	p := pendingOf(o, id)
	if len(p) != 3 {
		t.Fatalf("pending = %v", util.Stringify(p))
	}
	if p[0].Get("kind") != "category" || p[0].Get("value") != "ssh" || p[1].Get("kind") != "folder" ||
		p[1].Get("value") != filepath.FromSlash("/Users/me/.ai-usage/logs") || p[1].Get("op") != "write" || p[2].Get("kind") != "protected" {
		t.Fatalf("pending = %v", util.Stringify(p))
	}

	if o.SandboxReply(id, util.Str(p[2].Get("id")), "session") {
		t.Fatal("protected folders can't be granted from a chat")
	}
	if !o.SandboxReply(id, util.Str(p[0].Get("id")), "session") {
		t.Fatal("session grant")
	}
	// 「始终允许」写文件夹也按项目记（只在这个项目里生效），记的是真实路径
	if !o.SandboxReply(id, util.Str(p[1].Get("id")), "always") || len(persisted) != 1 ||
		persisted[0] != (SandboxGrant{Kind: "folder", Value: filepath.FromSlash("/Users/me/.ai-usage/logs"), Project: realDir(proj)}) {
		t.Fatalf("always grant persisted = %v", persisted)
	}
	if !o.SandboxReply(id, util.Str(p[2].Get("id")), "deny") {
		t.Fatal("deny")
	}
	if got := pendingOf(o, id); len(got) != 0 {
		t.Fatalf("all answered, got %v", util.Stringify(got))
	}
	// 授权过 / 拒绝过的不再问（旧进程迟到的违规也一样）
	deny("read:ssh", "/Users/me/.ssh/config")
	deny("write", "/Users/me/.ai-usage/logs/b.log")
	deny("read:protected", "/Users/me/finance/a.pdf")
	if got := pendingOf(o, id); len(got) != 0 {
		t.Fatalf("answered items must not come back, got %v", util.Stringify(got))
	}
	// 授权进下一次启动的配置
	got := map[string]bool{}
	for _, g := range o.grantedFor(id) {
		got[g.Kind+":"+g.Value] = true
	}
	if !got["category:ssh"] || !got["folder:"+filepath.FromSlash("/Users/me/.ai-usage/logs")] {
		t.Fatalf("grantedFor = %v", got)
	}
	o.CloseTab(id)
	o.mu.Lock()
	leaked := o.sbx.tabs[id] != nil || o.sbx.tokens["tok"] != ""
	o.mu.Unlock()
	if leaked {
		t.Fatal("closing the tab forgets its grants")
	}
}

// 沙箱配置：计划模式项目只读、CLI 的账号目录可写、授权的类别与文件夹进配置
func TestSandboxSpec(t *testing.T) {
	if !sandbox.Supported() {
		// CI 的 Linux go test 设 NOMI_REQUIRE_LINUX_SANDBOX=1：沙箱测试不许静默 skip，跑不起来就红
		if runtime.GOOS == "linux" && os.Getenv("NOMI_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatal("NOMI_REQUIRE_LINUX_SANDBOX=1 but the Linux bwrap sandbox is not usable")
		}
		t.Skip("sandbox not supported here")
	}
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	var on atomic.Bool
	on.Store(true)
	idle := 0.0
	o := New(Deps{Root: filepath.Join(tmp, "h"), Home: tmp, DefaultCwd: proj, Logger: nopLogger{}, Ports: nopPorts{},
		IdleReclaimMs: &idle, Sandbox: &SandboxDeps{
			Enabled:   func() bool { return on.Load() },
			Protected: func() []string { return []string{filepath.Join(tmp, "finance")} },
			Always:    func() []SandboxGrant { return []SandboxGrant{{Kind: "file", Value: filepath.Join(tmp, ".zshrc")}} },
		}})
	defer o.Dispose()
	tab := o.CreateTab(util.NewObj("backend", "claude", "cwd", proj, "activate", false))
	id := util.Str(tab.Get("id"))
	o.mu.Lock()
	o.sbxTabLocked(id).granted["category:cloud"] = true
	o.mu.Unlock()
	env := util.NewObj("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "acct"))
	s := o.sandboxSpec(o.tab(id), proj, env)
	if s == nil || !s.CwdWritable || !s.Granted["cloud"] || len(s.Protected) != 1 ||
		len(s.WritableFiles) != 1 || len(s.Writable) != 2 || s.Writable[1] != filepath.Join(tmp, "acct") {
		t.Fatalf("spec = %+v", s)
	}
	o.mu.Lock()
	tokTab := o.sbx.tokens[s.Token]
	o.mu.Unlock()
	if tokTab != id {
		t.Fatal("token maps back to the tab")
	}
	o.mu.Lock()
	o.tabLocked(id).Set("permissionMode", "plan")
	o.mu.Unlock()
	if s := o.sandboxSpec(o.tab(id), proj, env); s.CwdWritable {
		t.Fatal("plan mode keeps the project read-only")
	}
	if len(o.claudeSandboxArgs()) == 0 || o.SandboxStatus() != "on" {
		t.Fatal("Claude's own sandbox is switched off inside ours")
	}
	on.Store(false)
	if o.sandboxSpec(o.tab(id), proj, env) != nil || o.SandboxStatus() != "off" || o.claudeSandboxArgs() != nil {
		t.Fatal("switched off: no wrapping")
	}
}

// 沙箱开着时真起（假的）CLI：Claude 常驻进程、Codex app-server、Grok 每轮一个进程都能在 sandbox-exec 里跑完一轮
func TestSandboxedTurns(t *testing.T) {
	if !sandbox.Supported() {
		// CI 的 Linux go test 设 NOMI_REQUIRE_LINUX_SANDBOX=1：沙箱测试不许静默 skip，跑不起来就红
		if runtime.GOOS == "linux" && os.Getenv("NOMI_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatal("NOMI_REQUIRE_LINUX_SANDBOX=1 but the Linux bwrap sandbox is not usable")
		}
		t.Skip("sandbox not supported here")
	}
	// 与真实应用一致：数据目录（Root 的上级）与主目录、工作目录分开。数据目录包住工作目录时，
	// Linux bwrap 会用 tmpfs 盖掉工作目录而 chdir 失败（macOS 由 Go 先切目录，不受影响）
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(tmp, "home")
	docs := filepath.Join(home, "Documents")
	_ = os.MkdirAll(filepath.Join(docs, "nomi"), 0o755)
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	t.Setenv("NOMI_MOCK_DELAY_MS", "10")
	t.Chdir(repoRoot(t))
	idle := 0.0
	o := New(Deps{Root: filepath.Join(tmp, "userdata", "harness"), Home: home, DefaultCwd: filepath.Join(docs, "nomi"),
		LegacyDefaultCwd: docs, Logger: nopLogger{}, Ports: nopPorts{}, IdleReclaimMs: &idle,
		Sandbox: &SandboxDeps{Enabled: func() bool { return true }}})
	defer o.Dispose()
	for _, backend := range []string{"claude", "codex", "grok"} {
		tab := o.CreateTab(util.NewObj("backend", backend))
		id := str(tab, "id")
		awaitSend(t, o, id, "hello from the sandbox")
		o.mu.Lock()
		toks := 0
		for _, tID := range o.sbx.tokens {
			if tID == id {
				toks++
			}
		}
		o.mu.Unlock()
		if toks == 0 {
			t.Fatalf("%s: the turn did not go through the sandbox", backend)
		}
	}
}

// 真的违规：沙箱里读 ~/.ssh → 系统日志 → 标签上出现「SSH 与 Git 凭据」的授权请求
func TestSandboxDenialReachesTab(t *testing.T) {
	// 违规上报靠 macOS 的 log stream（sandbox.Monitor 只在 darwin 启动）；Linux bwrap 把未授权目录换成空 tmpfs，
	// 读到的是「不存在」而不是违规日志，这条链路在 Linux 上本来就没有
	if runtime.GOOS != "darwin" || !sandbox.Supported() {
		t.Skip("sandbox denial reporting needs macOS log stream")
	}
	// 数据目录与主目录分开（真实应用里数据目录在 ~/Library/Application Support 下，不是主目录的上级）
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(tmp, "home")
	work := filepath.Join(home, "work")
	_ = os.MkdirAll(work, 0o755)
	idle := 0.0
	o := New(Deps{Root: filepath.Join(tmp, "userdata", "harness"), Home: home, DefaultCwd: work, Logger: nopLogger{},
		Ports: nopPorts{}, IdleReclaimMs: &idle, Sandbox: &SandboxDeps{Enabled: func() bool { return true }}})
	defer o.Dispose()
	secret := filepath.Join(home, ".ssh", "id_test")
	if err := os.MkdirAll(filepath.Dir(secret), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	tab := o.CreateTab(util.NewObj("backend", "claude"))
	id := str(tab, "id")
	// 监听先起来（log stream 启动要一点时间），再触发违规；违规可能早于监听就绪，重试几次
	o.ensureSandboxMonitor()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		tObj := o.tab(id)
		ch := o.spawnCLI(tObj, "/bin/cat", []string{secret}, str(tObj, "cwd"), util.NewObj("PATH", "/usr/bin:/bin"))
		_ = ch
		time.Sleep(700 * time.Millisecond)
		if p := pendingOf(o, id); len(p) > 0 {
			if p[0].Get("kind") != "category" || p[0].Get("value") != "ssh" {
				t.Fatalf("pending = %v", util.Stringify(p))
			}
			return
		}
	}
	t.Fatal("the denial never reached the tab")
}

// 「始终允许」读凭据按项目记（另一个项目不生效），写入位置是全局的；任务预授权的类别直接生效；被挡下时发「等权限」通知
func TestSandboxProjectScopeAndPregrants(t *testing.T) {
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(tmp, "repo")
	sub := filepath.Join(repo, "pkg")
	other := filepath.Join(tmp, "other")
	for _, d := range []string{filepath.Join(repo, ".git"), sub, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var persisted []SandboxGrant
	idle := 0.0
	o := New(Deps{Root: filepath.Join(tmp, "ud", "h"), Home: tmp, DefaultCwd: repo, Logger: nopLogger{}, Ports: nopPorts{},
		IdleReclaimMs: &idle, Sandbox: &SandboxDeps{
			Enabled: func() bool { return true },
			Always:  func() []SandboxGrant { return persisted },
			Persist: func(g SandboxGrant) { persisted = append(persisted, g) },
		}})
	defer o.Dispose()
	var noticesMu sync.Mutex
	var notices []*util.Obj
	o.events.On("permission-needed", func(v any) {
		noticesMu.Lock()
		notices = append(notices, v.(*util.Obj))
		noticesMu.Unlock()
	})

	a := util.Str(o.CreateTab(util.NewObj("backend", "claude", "cwd", sub, "activate", false)).Get("id"))
	b := util.Str(o.CreateTab(util.NewObj("backend", "claude", "cwd", other, "activate", false)).Get("id"))
	o.mu.Lock()
	o.sbx.tokens = map[string]string{"ta": a, "tb": b}
	o.mu.Unlock()
	o.onSandboxDeny(sandbox.Denial{Token: "ta", Rule: "read:cloud", Path: filepath.Join(tmp, ".aws", "credentials")})
	o.onSandboxDeny(sandbox.Denial{Token: "ta", Rule: "read:secret-files", Path: filepath.Join(sub, ".env")})
	p := pendingOf(o, a)
	noticesMu.Lock()
	nc := len(notices)
	noticesMu.Unlock()
	if len(p) != 2 || p[1].Get("kind") != "read" || nc != 2 {
		t.Fatalf("pending = %v, notices = %d", util.Stringify(p), nc)
	}
	o.SandboxReply(a, util.Str(p[0].Get("id")), "always")
	o.SandboxReply(a, util.Str(p[1].Get("id")), "always")
	if len(persisted) != 2 || persisted[0].Project != repo || persisted[1] != (SandboxGrant{Kind: "read", Value: filepath.Join(sub, ".env"), Project: repo}) {
		t.Fatalf("persisted = %+v", persisted)
	}
	has := func(id string, g SandboxGrant) bool {
		for _, x := range o.grantedFor(id) {
			if x.Kind == g.Kind && x.Value == g.Value {
				return true
			}
		}
		return false
	}
	if !has(a, SandboxGrant{Kind: "category", Value: "cloud"}) || has(b, SandboxGrant{Kind: "category", Value: "cloud"}) {
		t.Fatal("a project-scoped grant applies inside that repo only")
	}
	// 另一个项目里同一类还会问
	o.onSandboxDeny(sandbox.Denial{Token: "tb", Rule: "read:cloud", Path: filepath.Join(tmp, ".aws", "config")})
	if len(pendingOf(o, b)) != 1 {
		t.Fatal("another project is asked again")
	}

	// 任务预授权：委派带来的类别（认不出的丢掉）
	c := util.Str(o.CreateTab(util.NewObj("backend", "codex", "cwd", other, "activate", false,
		"delegation", util.NewObj("goal", "g", "taskId", "task_1", "sandboxGrants", []any{"ssh", "bogus"}))).Get("id"))
	if !has(c, SandboxGrant{Kind: "category", Value: "ssh"}) || has(c, SandboxGrant{Kind: "category", Value: "bogus"}) {
		t.Fatalf("pregrants = %+v", o.grantedFor(c))
	}
	o.mu.Lock()
	o.sbx.tokens["tc"] = c
	o.mu.Unlock()
	o.onSandboxDeny(sandbox.Denial{Token: "tc", Rule: "read:ssh", Path: filepath.Join(tmp, ".ssh", "config")})
	if len(pendingOf(o, c)) != 0 {
		t.Fatal("pre-granted categories are not asked")
	}
}

// 撤销「始终允许」：删掉持久记录后，原标签、同项目的别的标签、空闲回收后的下一轮都不再带上它（不等策略通知）；
// 本会话授权不受影响；记录被拒时退回本会话授权；受保护文件夹照样拒
func TestSandboxAlwaysRevoked(t *testing.T) {
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(tmp, "repo")
	sub := filepath.Join(repo, "pkg")
	other := filepath.Join(tmp, "other")
	finance := filepath.Join(tmp, "finance")
	for _, d := range []string{filepath.Join(repo, ".git"), sub, other, finance} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 假的持久记录：同一项不重复记（同 AddCliSandboxAllow）；reject 时不记（同 normalizeSandboxAllow 丢掉）
	var persisted []SandboxGrant
	reject := false
	idle := 0.0
	o := New(Deps{Root: filepath.Join(tmp, "ud", "h"), Home: tmp, DefaultCwd: repo, Logger: nopLogger{}, Ports: nopPorts{},
		IdleReclaimMs: &idle, Sandbox: &SandboxDeps{
			Enabled:   func() bool { return true },
			Protected: func() []string { return []string{finance} },
			Always:    func() []SandboxGrant { return append([]SandboxGrant{}, persisted...) },
			Persist: func(g SandboxGrant) {
				if !reject && !slices.Contains(persisted, g) {
					persisted = append(persisted, g)
				}
			},
		}})
	defer o.Dispose()
	revoke := func(kind, value string) {
		persisted = slices.DeleteFunc(persisted, func(g SandboxGrant) bool { return g.Kind == kind && g.Value == value })
	}
	mk := func(cwd string) string {
		return util.Str(o.CreateTab(util.NewObj("backend", "claude", "cwd", cwd, "activate", false)).Get("id"))
	}
	a, b, c := mk(repo), mk(sub), mk(other)
	o.mu.Lock()
	o.sbx.tokens = map[string]string{"ta": a, "tb": b, "tc": c}
	o.mu.Unlock()
	deny := func(tok, rule, path string) {
		o.onSandboxDeny(sandbox.Denial{Token: tok, Rule: rule, Op: "file-read-data", Path: path, Proc: "cat"})
	}
	reply := func(id, kind, value, choice string) {
		t.Helper()
		for _, p := range pendingOf(o, id) {
			if p.Get("kind") == kind && p.Get("value") == value {
				if !o.SandboxReply(id, util.Str(p.Get("id")), choice) {
					t.Fatalf("reply %s %s:%s", choice, kind, value)
				}
				return
			}
		}
		t.Fatalf("no pending %s:%s on %s: %v", kind, value, id, util.Stringify(pendingOf(o, id)))
	}
	has := func(id, kind, value string) bool {
		for _, g := range o.grantedFor(id) {
			if g.Kind == kind && g.Value == value {
				return true
			}
		}
		return false
	}
	folder := filepath.Join(tmp, "cache-dir")
	file := filepath.Join(tmp, "Documents", "notes.txt") // 所在文件夹太宽，只授权这一个文件
	env := filepath.Join(repo, ".env")

	// 四类「始终允许」各点一次；a、b 同时被拦下 cloud，两边都点「始终」（重复授权只记一条）。
	// 一个标签最多挂 5 条，分两批
	deny("ta", "read:cloud", filepath.Join(tmp, ".aws", "credentials"))
	deny("tb", "read:cloud", filepath.Join(tmp, ".aws", "config"))
	deny("ta", "write", filepath.Join(folder, "a.log"))
	deny("ta", "write", file)
	deny("ta", "read:secret-files", env)
	deny("ta", "read:ssh", filepath.Join(tmp, ".ssh", "config"))
	deny("tb", "read:keys", filepath.Join(tmp, ".gnupg", "x"))
	deny("tc", "read:cloud", filepath.Join(tmp, ".aws", "credentials"))
	reply(a, "category", "cloud", "always")
	reply(b, "category", "cloud", "always")
	reply(a, "folder", folder, "always")
	reply(a, "file", file, "always")
	reply(a, "read", env, "always")
	reply(a, "category", "ssh", "session")
	reply(c, "category", "cloud", "session")
	deny("ta", "read:keys", filepath.Join(tmp, ".gnupg", "y"))
	deny("ta", "read:protected", filepath.Join(finance, "a.pdf"))
	reply(a, "category", "keys", "session")
	reply(b, "category", "keys", "always")
	for _, p := range pendingOf(o, a) {
		if p.Get("kind") == "protected" && o.SandboxReply(a, util.Str(p.Get("id")), "always") {
			t.Fatal("protected folders can't be granted from a chat")
		}
	}
	reply(a, "protected", filepath.Join(finance, "a.pdf"), "deny")
	if len(persisted) != 5 {
		t.Fatalf("persisted = %+v", persisted)
	}
	for _, k := range []string{"cloud", "ssh", "keys"} {
		if !has(a, "category", k) {
			t.Fatalf("before revoking, a has %s: %+v", k, o.grantedFor(a))
		}
	}
	if !has(a, "folder", folder) || !has(a, "file", file) || !has(a, "read", env) || !has(b, "category", "cloud") {
		t.Fatalf("before revoking: a = %+v, b = %+v", o.grantedFor(a), o.grantedFor(b))
	}
	if p := sandbox.Profile(*o.buildSandboxSpec(o.tab(a), repo, util.NewObj())); strings.Contains(p, "read:cloud") {
		t.Fatal("granted category is not denied in the profile")
	}

	// 撤销：只删持久记录；策略通知还没到（异步）时新算的配置就已经不带了
	for _, g := range []SandboxGrant{{Kind: "category", Value: "cloud"}, {Kind: "folder", Value: folder},
		{Kind: "file", Value: file}, {Kind: "read", Value: env}, {Kind: "category", Value: "keys"}} {
		revoke(g.Kind, g.Value)
	}
	check := func(when string) {
		t.Helper()
		for _, id := range []string{a, b} {
			if has(id, "category", "cloud") {
				t.Fatalf("%s: revoked category still granted to %s: %+v", when, id, o.grantedFor(id))
			}
			s := o.buildSandboxSpec(o.tab(id), str(o.tab(id), "cwd"), util.NewObj())
			if s.Granted["cloud"] || slices.Contains(s.Writable, folder) || slices.Contains(s.WritableFiles, file) ||
				slices.Contains(s.ReadFiles, env) {
				t.Fatalf("%s: revoked grants still in %s's spec: %+v", when, id, s)
			}
			p := sandbox.Profile(*s)
			if !strings.Contains(p, "read:cloud") {
				t.Fatalf("%s: revoked category is denied again in the profile", when)
			}
			// 受保护文件夹：配置里还在，且拒写排在所有放行之后
			if !slices.Contains(s.Protected, finance) ||
				strings.LastIndex(p, "write:protected") < strings.LastIndex(p, "(allow file-write*") {
				t.Fatalf("%s: protected folder is no longer the final deny", when)
			}
		}
		if has(b, "category", "keys") {
			t.Fatalf("%s: b's revoked always-grant came back", when)
		}
		// 本会话授权：a 的 ssh、keys（同一项 b 点过「始终」又撤销）、c 的 cloud（同一项 a 撤销过）都还在
		if !has(a, "category", "ssh") || !has(a, "category", "keys") || !has(c, "category", "cloud") {
			t.Fatalf("%s: session grants were cleared: a = %+v, c = %+v", when, o.grantedFor(a), o.grantedFor(c))
		}
		if s := o.buildSandboxSpec(o.tab(a), repo, util.NewObj()); !s.Granted["ssh"] || !s.Granted["keys"] {
			t.Fatalf("%s: session grants missing from a's spec: %+v", when, s.Granted)
		}
	}
	check("before the notice")
	o.SandboxPolicyChanged()
	check("after the notice")
	// 空闲回收后的下一轮、新开的同项目标签：一样按当前记录算
	o.ReclaimIdleNow()
	check("after idle reclaim")
	if d := mk(sub); has(d, "category", "cloud") || has(d, "folder", folder) {
		t.Fatalf("a new tab in the project got a revoked grant: %+v", o.grantedFor(d))
	}

	// 撤销后再被拦下会重新问
	deny("ta", "read:cloud", filepath.Join(tmp, ".aws", "credentials"))
	if p := pendingOf(o, a); len(p) != 1 || p[0].Get("value") != "cloud" {
		t.Fatalf("a revoked grant is asked again, pending = %v", util.Stringify(p))
	}
	// 记录被拒（存不下）：这一次按本会话授权，撤销不了也不会丢
	reject = true
	reply(a, "category", "cloud", "always")
	if len(persisted) != 0 || !has(a, "category", "cloud") || has(b, "category", "cloud") {
		t.Fatalf("refused always-grant falls back to this session only: a = %+v, persisted = %+v", o.grantedFor(a), persisted)
	}
	o.SandboxPolicyChanged()
	if !has(a, "category", "cloud") {
		t.Fatal("a policy notice does not clear session grants")
	}
}

// 沙箱说明：Claude 走附加系统提示；别的 CLI 只在 CLI 会话的第一条消息前带上
func TestSandboxNote(t *testing.T) {
	if !sandbox.Supported() {
		// CI 的 Linux go test 设 NOMI_REQUIRE_LINUX_SANDBOX=1：沙箱测试不许静默 skip，跑不起来就红
		if runtime.GOOS == "linux" && os.Getenv("NOMI_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatal("NOMI_REQUIRE_LINUX_SANDBOX=1 but the Linux bwrap sandbox is not usable")
		}
		t.Skip("sandbox not supported here")
	}
	tmp := t.TempDir()
	idle := 0.0
	o := New(Deps{Root: filepath.Join(tmp, "h"), Home: tmp, DefaultCwd: tmp, Logger: nopLogger{}, Ports: nopPorts{},
		IdleReclaimMs: &idle, Sandbox: &SandboxDeps{Enabled: func() bool { return true }}})
	defer o.Dispose()
	args := o.claudeSandboxArgs()
	if len(args) != 4 || args[2] != "--append-system-prompt" || !strings.Contains(args[3], "Operation not permitted") {
		t.Fatalf("claude args = %v", args)
	}
	tab := util.NewObj("backend", "codex")
	if got := o.withSandboxNote(tab, "codex", "hi"); !strings.HasSuffix(got, "\n\nhi") || !strings.Contains(got, "sandbox") {
		t.Fatalf("first turn = %q", got)
	}
	tab.Set("cliSessionId", "s1")
	if o.withSandboxNote(tab, "codex", "hi") != "hi" || o.withSandboxNote(util.NewObj(), "claude", "hi") != "hi" {
		t.Fatal("only the first message of a non-Claude session carries the note")
	}
}

// 按项目的授权按真实路径比：符号链接进项目里的照样生效，链到别处的不算这个项目
func TestGrantAppliesRealPath(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "proj")
	other := filepath.Join(tmp, "other")
	for _, d := range []string{filepath.Join(proj, "sub"), other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	into := filepath.Join(tmp, "into")
	away := filepath.Join(tmp, "away")
	if os.Symlink(filepath.Join(proj, "sub"), into) != nil || os.Symlink(other, away) != nil {
		t.Skip("symlinks not available")
	}
	g := SandboxGrant{Kind: "folder", Value: "/x", Project: proj}
	if !grantApplies(g, into) {
		t.Fatal("a symlinked cwd inside the project gets the project's grants")
	}
	if grantApplies(g, away) || grantApplies(g, other) {
		t.Fatal("a cwd outside the project does not")
	}
	if !grantApplies(SandboxGrant{Kind: "folder", Value: "/x"}, other) {
		t.Fatal("grants without a project apply everywhere")
	}
}

func TestDropAgentEnv(t *testing.T) {
	env := util.NewObj("SSH_AUTH_SOCK", "/private/var/run/com.apple.launchd.x/Listeners", "PATH", "/bin")
	dropAgentEnv(&sandbox.Spec{Granted: map[string]bool{}}, env)
	if _, ok := env.Lookup("SSH_AUTH_SOCK"); ok || env.Get("PATH") != "/bin" {
		t.Fatalf("without the ssh category the agent socket is dropped: %v", env.Keys())
	}
	env = util.NewObj("SSH_AUTH_SOCK", "/x")
	dropAgentEnv(&sandbox.Spec{Granted: map[string]bool{"ssh": true}}, env)
	if env.Get("SSH_AUTH_SOCK") != "/x" {
		t.Fatal("with the ssh category granted it stays")
	}
}

// 第三方模型下标签的私有目录在 Nomi 数据目录里（dsh 的 --patch 文件、Kimi / MiniMax 的私有主目录）：沙箱要放行
func TestSandboxAllowsTabAgentDir(t *testing.T) {
	tmp := t.TempDir()
	o := New(Deps{Root: filepath.Join(tmp, "h"), Home: "/Users/me", DefaultCwd: tmp, Logger: nopLogger{}, Ports: nopPorts{},
		Sandbox: &SandboxDeps{Enabled: func() bool { return true }}})
	defer o.Dispose()
	tab := o.CreateTab(util.NewObj("backend", "dsh", "cwd", tmp, "activate", false))
	id := util.Str(tab.Get("id"))
	want := cli.GatewayAgentDir(filepath.Join(tmp, "gateway"), "dsh", id)
	s := o.buildSandboxSpec(o.tab(id), tmp, util.NewObj())
	if !slices.Contains(s.Writable, want) {
		t.Fatalf("writable = %v, want %s", s.Writable, want)
	}
}

// 沙箱说明放在第一条消息前面；标题与历史要能认出来去掉：开头与 clisdk.SandboxNoteStart 一致，中间不能有空行
func TestSandboxNoteIsStrippable(t *testing.T) {
	for _, name := range []string{"cli-sandbox", "cli-sandbox-linux"} {
		checkSandboxNote(t, prompts.Text(name))
	}
}

func checkSandboxNote(t *testing.T, note string) {
	t.Helper()
	if !strings.HasPrefix(note, clisdk.SandboxNoteStart) || strings.Contains(strings.TrimSpace(note), "\n\n") {
		t.Fatalf("cli-sandbox note must start with %q and be one paragraph", clisdk.SandboxNoteStart)
	}
	// CLI 自己的技能能用；没有执行位的脚本（"Permission denied" / 126）不是沙箱拦的，不能就此停下
	for _, want := range []string{"skills", "~/.agents", "exit code 126"} {
		if !strings.Contains(note, want) {
			t.Fatalf("cli-sandbox note should mention %q", want)
		}
	}
	if got := clisdk.StripCarriedContext(note + "\n\n你好"); got != "你好" {
		t.Fatalf("stripped = %q", got)
	}
	if got := clisdk.StripCarriedContext("你好"); got != "你好" {
		t.Fatalf("plain text changed: %q", got)
	}
}

// 沙箱授权只改变权限，不代表用户发送了新的对话消息。
func TestSandboxGrantDoesNotSendMessage(t *testing.T) {
	for _, choice := range []string{"session", "always"} {
		t.Run(choice, func(t *testing.T) {
			o := titleTestOrch(t)
			defer o.Dispose()
			tab := o.CreateTab(util.NewObj("backend", "claude"))
			id := str(tab, "id")
			o.mu.Lock()
			o.sbxTabLocked(id).pending = []*sbxPending{{id: "ssh-grant", req: sandbox.Request{Kind: "category", Value: "ssh"}}}
			o.mu.Unlock()
			if !o.SandboxReply(id, "ssh-grant", choice) {
				t.Fatal("grant rejected")
			}
			o.mu.Lock()
			grantedSSH := o.sbxTabLocked(id).granted["category:ssh"]
			o.mu.Unlock()
			if !grantedSSH {
				t.Fatal("grant must still apply to this session")
			}
			if messages := o.TabMessages(id); len(messages) != 0 {
				t.Fatalf("grant injected a user message: %v", util.Stringify(messages))
			}
			if status := str(o.tab(id), "status"); status != "idle" {
				t.Fatalf("grant started a turn: status=%s", status)
			}
		})
	}
}

func TestSandboxGrantDoesNotResumeAfterTurn(t *testing.T) {
	for _, stop := range []bool{false, true} {
		name := "normal completion"
		if stop {
			name = "user stopped"
		}
		t.Run(name, func(t *testing.T) {
			o := titleTestOrch(t)
			defer o.Dispose()
			t.Setenv("NOMI_MOCK_FIRST_TOKEN_MS", "250")
			if stop {
				t.Setenv("NOMI_MOCK_HOLD_PROMPT", "original-request")
			}
			id := str(o.CreateTab(util.NewObj("backend", "claude")), "id")
			p := o.SendTab(id, "original-request", nil, true)
			deadline := time.Now().Add(5 * time.Second)
			for {
				o.mu.Lock()
				live := o.live.claude[id]
				active := live != nil && live.turn != nil && !live.turn.settled
				o.mu.Unlock()
				if active {
					break
				}
				if isSettled(p) || time.Now().After(deadline) {
					t.Fatal("mock Claude turn did not start")
				}
				time.Sleep(10 * time.Millisecond)
			}
			o.mu.Lock()
			o.sbxTabLocked(id).pending = []*sbxPending{{id: "ssh-grant", req: sandbox.Request{Kind: "category", Value: "ssh"}}}
			o.mu.Unlock()
			if !o.SandboxReply(id, "ssh-grant", "session") {
				t.Fatal("grant rejected")
			}
			o.mu.Lock()
			recycled := o.live.claude[id].recycleAfterTurn
			o.mu.Unlock()
			if !recycled {
				t.Fatal("running CLI must still be recycled for the updated sandbox")
			}
			if stop && !o.CancelTab(id) {
				t.Fatal("stop rejected")
			}
			select {
			case <-p.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("turn did not finish")
			}
			// 留出迟到收尾回调的窗口：不允许授权在本轮结束（包括停止）后偷偷开新一轮。
			for until := time.Now().Add(200 * time.Millisecond); time.Now().Before(until); {
				users := 0
				for _, m := range o.TabMessages(id) {
					if str(m, "role") == "user" {
						users++
						if str(m, "content") != "original-request" {
							t.Errorf("sandbox injected a follow-up: %s", str(m, "content"))
						}
					}
				}
				if users != 1 {
					t.Errorf("user messages = %d, want only the original request", users)
				}
				if t.Failed() {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
