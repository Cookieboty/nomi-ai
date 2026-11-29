package harness

// sandbox.go：agent 的系统级沙箱（internal/core/cli/sandbox）接到标签上：
// 起 CLI 时包进沙箱（关掉 CLI 自己的沙箱，Seatbelt 不能嵌套）、违规日志 → 标签上的授权请求、
// 用户授权（本会话 / 始终）后让这个标签的 CLI 在下次启动时应用新权限，不自动发送消息。见 docs/development/security.md「Agents」。

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/sandbox"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/prompts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

// SandboxGrant：一项授权（Kind：category / read / folder / file）。
// Project：只在这个项目（git 根或工作目录）里生效；空 = 所有项目（写入类授权都是全局的）
type SandboxGrant struct {
	Kind    string `json:"kind"`
	Value   string `json:"value"`
	Project string `json:"project,omitempty"`
}

// projectScoped：「始终允许」按项目记的授权（读凭据 / 密钥文件）；写入位置（工具缓存、钩子）是全局的
// projectScoped：「始终允许」按项目记（类别、读、文件夹、文件都是）：在一个项目里点的，不会放开别的项目
func projectScoped(kind string) bool {
	return kind == "category" || kind == "read" || kind == "folder" || kind == "file"
}

// projectRoot：工作目录所在的 git 仓库根（往上找 .git，到主目录为止）；不在仓库里就是工作目录本身
func (o *Orchestrator) projectRoot(cwd string) string {
	for d := realDir(cwd); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if d == o.home || d == realDir(o.home) || filepath.Dir(d) == d {
			return realDir(cwd)
		}
	}
}

func grantApplies(g SandboxGrant, cwd string) bool {
	if g.Project == "" {
		return true
	}
	// 两边都按真实路径比：工作目录是符号链接时不能借道套上别的项目的授权
	rel, err := filepath.Rel(realDir(g.Project), realDir(cwd))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// SandboxDeps：沙箱设置（宿主接 desktop.PermissionBroker）
type SandboxDeps struct {
	// Enabled：用户开着沙箱（默认开）
	Enabled func() bool
	// Protected：用户的受保护文件夹
	Protected func() []string
	// Always：「始终允许」的授权
	Always func() []SandboxGrant
	// Persist：记一条「始终允许」
	Persist func(g SandboxGrant)
}

// CLI 自己的主目录变量：值是这个 CLI 要写的地方（官方账号目录等）
var cliHomeEnvs = func() []string {
	out := []string{}
	for _, id := range builtin.Ordered {
		if e := builtin.HomeEnv(id); e != "" {
			out = append(out, e)
		}
	}
	return out
}()

// maxSandboxPending：一个标签同时挂着的授权请求上限
const maxSandboxPending = 5

type sbxPending struct {
	id   string
	req  sandbox.Request
	op   string
	path string
	at   float64
}

type tabSandbox struct {
	// granted：本会话的授权（Request.Key()）。「始终允许」不在这里留副本，只由当前的持久记录提供，
	// 设置里撤销后下一次启动就不再带上；只有没记下来（记录被拒）时才退回本会话授权
	granted   map[string]bool
	dismissed map[string]bool
	pending   []*sbxPending
}

type sbxState struct {
	tabs    map[string]*tabSandbox
	tokens  map[string]string
	seq     int
	monitor *sandbox.Monitor
}

func (o *Orchestrator) sbxTabLocked(id string) *tabSandbox {
	if o.sbx.tabs == nil {
		o.sbx.tabs = map[string]*tabSandbox{}
	}
	t := o.sbx.tabs[id]
	if t == nil {
		t = &tabSandbox{granted: map[string]bool{}, dismissed: map[string]bool{}}
		o.sbx.tabs[id] = t
	}
	return t
}

// SandboxActive：起 CLI 时会不会包进沙箱
func (o *Orchestrator) SandboxActive() bool {
	return o.d.Sandbox != nil && o.d.Sandbox.Enabled != nil && o.d.Sandbox.Enabled() && sandbox.Supported()
}

// SandboxStatus：on / off / unsupported（界面显示）
func (o *Orchestrator) SandboxStatus() string {
	switch {
	case !sandbox.Supported():
		return "unsupported"
	case o.SandboxActive():
		return "on"
	}
	return "off"
}

// grantedFor：这个标签现在生效的授权：「始终允许」（按项目过滤）、任务预授权的类别、本会话的授权
func (o *Orchestrator) grantedFor(id string) []SandboxGrant {
	var always []SandboxGrant
	if o.d.Sandbox != nil && o.d.Sandbox.Always != nil {
		always = o.d.Sandbox.Always()
	}
	o.mu.Lock()
	var tabSnap *util.Obj
	if tab := o.tabLocked(id); tab != nil {
		tabSnap = tab.Clone()
	}
	var sessionKeys []string
	if t := o.sbx.tabs[id]; t != nil {
		for k := range t.granted {
			sessionKeys = append(sessionKeys, k)
		}
	}
	o.mu.Unlock()
	return collectGranted(tabSnap, always, sessionKeys)
}

func collectGranted(tabSnap *util.Obj, always []SandboxGrant, sessionKeys []string) []SandboxGrant {
	var out []SandboxGrant
	cwd := ""
	if tabSnap != nil {
		cwd = str(tabSnap, "cwd")
	}
	for _, g := range always {
		if grantApplies(g, cwd) {
			out = append(out, g)
		}
	}
	if tabSnap != nil {
		if d, _ := tabSnap.Get("delegation").(*util.Obj); d != nil {
			if list, ok := d.Get("sandboxGrants").([]any); ok {
				for _, c := range list {
					if s, ok := c.(string); ok && sandbox.CategoryByID(s) != nil {
						out = append(out, SandboxGrant{Kind: "category", Value: s})
					}
				}
			}
		}
	}
	for _, k := range sessionKeys {
		kind, value := splitKey(k)
		out = append(out, SandboxGrant{Kind: kind, Value: value})
	}
	return out
}

func splitKey(k string) (string, string) {
	for i := 0; i < len(k); i++ {
		if k[i] == ':' {
			return k[:i], k[i+1:]
		}
	}
	return k, ""
}

func newToken() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// sandboxSpec：这一次启动的沙箱配置；不包（关着 / 不支持 / interactiveOnly）时 nil
func (o *Orchestrator) sandboxSpec(tab *util.Obj, cwd string, env *util.Obj) *sandbox.Spec {
	if !o.SandboxActive() || (tab != nil && builtin.InteractiveOnly(str(tab, "backend"))) {
		return nil
	}
	return o.buildSandboxSpec(tab, cwd, env)
}

// buildSandboxSpec：按当前授权算沙箱配置（不看开关与平台，测试在不支持的平台上也能检查）
func (o *Orchestrator) buildSandboxSpec(tab *util.Obj, cwd string, env *util.Obj) *sandbox.Spec {
	id := str(tab, "id")
	token := newToken()
	o.mu.Lock()
	if o.sbx.tokens == nil {
		o.sbx.tokens = map[string]string{}
	}
	o.sbx.tokens[token] = id
	tabSnap := tab.Clone()
	if cur := o.tabLocked(id); cur != nil {
		tabSnap = cur.Clone()
	}
	o.mu.Unlock()

	spec := &sandbox.Spec{
		Token: token, Home: o.home, Cwd: cwd, CwdWritable: str(tabSnap, "permissionMode") != "plan",
		NomiData: filepath.Dir(o.d.Root),
		// 桌面操作 MCP：只放行这个标签自己的 token 文件（agent 拉起的桥接进程要读）
		ReadAllow: append([]string{filepath.Join(o.d.Root, "prompt-images")}, o.computerMcpFiles(tabSnap)...),
		Granted:   map[string]bool{},
	}
	if o.d.Sandbox != nil && o.d.Sandbox.Protected != nil {
		spec.Protected = o.d.Sandbox.Protected()
	}
	// 第三方模型下这个标签的私有目录（Nomi 写的配置、私有主目录）：CLI 要读要写。dsh 经 --patch 传文件，不走主目录变量
	if b := str(tabSnap, "backend"); isBuiltin(b) {
		spec.Writable = append(spec.Writable, cli.GatewayAgentDir(filepath.Join(spec.NomiData, "gateway"), b, id))
	}
	for _, k := range cliHomeEnvs {
		if v, ok := env.Get(k).(string); ok && filepath.IsAbs(v) {
			spec.Writable = append(spec.Writable, v)
		}
	}
	// 项目的其余文件夹：与工作目录一样能写（「计划」只读）
	if spec.CwdWritable {
		spec.Writable = append(spec.Writable, o.extraDirs(tabSnap)...)
	}
	for _, g := range o.grantedFor(id) {
		switch g.Kind {
		case "category":
			spec.Granted[g.Value] = true
		case "read":
			spec.ReadFiles = append(spec.ReadFiles, g.Value)
		case "folder":
			spec.Writable = append(spec.Writable, g.Value)
		case "file":
			spec.WritableFiles = append(spec.WritableFiles, g.Value)
		}
	}
	return spec
}

// spawnCLI：起一个标签的 CLI 会话进程；沙箱开着时包进去（并关掉 CLI 自己的沙箱）
func (o *Orchestrator) spawnCLI(tab *util.Obj, command string, args []string, cwd string, env *util.Obj) clisdk.ChildLike {
	id := str(tab, "id")
	o.mu.Lock()
	// 兼容传入活 tab 或快照：只要该 id 仍存在即可（如原 tab != nil 且是活对象则比对 id）
	cur := o.tabLocked(id)
	exists := cur != nil
	o.mu.Unlock()
	if !exists {
		throw(i18n.T("electron.common.tab-was-closed"))
	}
	spec := o.sandboxSpec(tab, cwd, env)
	if msg := sandboxCwdBlockedError(spec); msg != "" {
		o.mu.Lock()
		delete(o.sbx.tokens, spec.Token)
		o.mu.Unlock()
		throw(msg)
	}
	if spec != nil {
		env = env.Clone()
		dropAgentEnv(spec, env)
		switch str(tab, "backend") {
		case "gemini":
			env.Set("GEMINI_SANDBOX", "false")
		case "dsh":
			env.Set("DSH_PERMISSION_MODE", "danger-full-access")
		}
		o.ensureSandboxMonitor()
	}
	ch := spawnHarness(command, args, cwd, env, id, spec)
	o.trackProc(id, ch)
	return ch
}

// dropAgentEnv：没授权 SSH 凭据时，连 ssh-agent 的路也断掉（沙箱也拒连它的 socket），免得借 agent 里的私钥登录
func dropAgentEnv(spec *sandbox.Spec, env *util.Obj) {
	if !spec.Granted["ssh"] {
		env.Delete("SSH_AUTH_SOCK")
	}
}

// spawnHarness：SpawnHarness 加上可选的沙箱
func spawnHarness(command string, args []string, cwd string, env *util.Obj, tabID string, spec *sandbox.Spec) clisdk.ChildLike {
	l := cli.ResolveHarnessLaunch(command, args, env, usage.Platform(), nil)
	file, argv, verbatim := l.File, l.Args, l.Verbatim
	if spec != nil {
		file, argv = sandbox.WrapSpec(file, argv, *spec)
		verbatim = false
	}
	ch := clisdk.ProcChild{Child: nodeproc.Spawn(file, argv, nodeproc.Options{Cwd: cwd, Env: usage.EnvSlice(l.Env), Verbatim: verbatim})}
	if CliTrap != nil {
		CliTrap(ch, command, args, tabID)
	}
	return ch
}

// claudeSandboxArgs：包进沙箱时关掉 Claude Code 自己的沙箱（嵌套会让它的 Bash 全部失败），并告诉它在沙箱里
func (o *Orchestrator) claudeSandboxArgs() []string {
	if !o.SandboxActive() {
		return nil
	}
	return []string{"--settings", `{"sandbox":{"enabled":false}}`, "--append-system-prompt", sandboxPrompt()}
}

// withSandboxNote：别的 CLI 没有附加系统提示的参数：CLI 会话的第一条消息前面带上沙箱说明
// （被拒时停下说明、等用户授权，不要绕路）；interactiveOnly 保持用户原始 prompt 零注入透传。
func (o *Orchestrator) withSandboxNote(tab *util.Obj, backend, toCli string) string {
	if backend == "claude" || builtin.InteractiveOnly(backend) || !o.SandboxActive() || truthy(tab.Get("cliSessionId")) {
		return toCli
	}
	return sandboxPrompt() + "\n\n" + toCli
}

// sandboxPrompt：沙箱说明。Linux（bwrap）被挡下时看到的是 Permission denied，不是 macOS 的 Operation not permitted
func sandboxPrompt() string {
	if runtime.GOOS == "linux" {
		return prompts.Text("cli-sandbox-linux")
	}
	return prompts.Text("cli-sandbox")
}

func (o *Orchestrator) ensureSandboxMonitor() {
	o.mu.Lock()
	if o.sbx.monitor == nil {
		o.sbx.monitor = &sandbox.Monitor{OnDeny: func(d sandbox.Denial) {
			o.onSandboxDeny(d)
		}}
	}
	m := o.sbx.monitor
	o.mu.Unlock()
	m.Ensure()
}

// persistedCovers：当前的「始终允许」记录里有没有对这个标签生效的这一项
func (o *Orchestrator) persistedCovers(id string, r sandbox.Request) bool {
	if o.d.Sandbox == nil || o.d.Sandbox.Always == nil {
		return false
	}
	o.mu.Lock()
	cwd := ""
	if tab := o.tabLocked(id); tab != nil {
		cwd = str(tab, "cwd")
	}
	o.mu.Unlock()
	for _, g := range o.d.Sandbox.Always() {
		if g.Kind == r.Kind && g.Value == r.Value && grantApplies(g, cwd) {
			return true
		}
	}
	return false
}

// onSandboxDeny：一条违规 → 标签上的授权请求（同一项只挂一次；授权过 / 拒绝过的不再问）
func (o *Orchestrator) onSandboxDeny(d sandbox.Denial) {
	o.mu.Lock()
	if o.disposed {
		o.mu.Unlock()
		return
	}
	id := o.sbx.tokens[d.Token]
	o.mu.Unlock()
	if id == "" {
		return
	}
	o.onSandboxDenyFor(id, d)
}

// onSandboxDenyFor：已经知道是哪个标签的一条拒绝（macOS 由违规日志的 token 找到；Linux 由这个标签的工具输出认出）
func (o *Orchestrator) onSandboxDenyFor(id string, d sandbox.Denial) {
	o.mu.Lock()
	if o.disposed {
		o.mu.Unlock()
		return
	}
	tab := o.tabLocked(id)
	o.mu.Unlock()
	if tab == nil {
		return
	}
	if sandbox.RoutineRead(d, o.home) {
		return
	}
	req, ok := sandbox.Classify(d, o.home)
	if !ok {
		o.d.Logger.Info("cli sandbox blocked nomi data", util.NewObj("tab", id, "op", d.Op, "proc", d.Proc))
		return
	}
	var always []SandboxGrant
	if o.d.Sandbox != nil && o.d.Sandbox.Always != nil {
		always = o.d.Sandbox.Always()
	}

	sbxStatus := o.SandboxStatus()
	var eff changedEffect
	var emitTitle, emitBackend any
	var isNotActive bool
	added := false

	o.mu.Lock()
	if !o.disposed {
		tab := o.tabLocked(id)
		if tab != nil {
			t := o.sbxTabLocked(id)
			key := req.Key()
			coveredByAlways := false
			for _, g := range collectGranted(tab, always, nil) {
				if g.Kind == req.Kind && g.Value == req.Value {
					coveredByAlways = true
					break
				}
			}
			dup := false
			for _, p := range t.pending {
				if p.req.Key() == key {
					dup = true
					break
				}
			}
			if !t.granted[key] && !t.dismissed[key] && !coveredByAlways && !dup && len(t.pending) < maxSandboxPending {
				o.sbx.seq++
				op := "read"
				if len(d.Rule) >= 5 && d.Rule[:5] == "write" {
					op = "write"
				}
				t.pending = append(t.pending, &sbxPending{id: "sbx-" + strconv.Itoa(o.sbx.seq), req: req, op: op, path: d.Path, at: nowMs()})
				eff = o.prepareChangedLocked(sbxStatus)
				emitTitle = tab.Get("title")
				emitBackend = tab.Get("backend")
				isNotActive = o.activeTabID != id
				added = true
			}
		}
	}
	o.mu.Unlock()

	if !added {
		return
	}
	o.d.Logger.Info("cli sandbox blocked", util.NewObj("tab", id, "rule", d.Rule, "op", d.Op, "proc", d.Proc))
	o.flushChanged(eff)
	// 没人看着时（别的标签 / 窗口没在前台 / 委派与任务的标签）走「等权限」的通知：桌面角色气泡与系统通知
	o.events.Emit("permission-needed", util.NewObj("tabId", id, "title", emitTitle, "backend", emitBackend,
		"summary", i18n.T("electron.common.sandbox-needs-permission", grantLabel(req)),
		"background", isNotActive || !o.appFocused()))
}

// bwrapDenialScan：Linux 的 bwrap 沙箱没有违规日志，靠扫工具输出认出被挡下的访问（见 sandbox.DetectBwrapDenials）
var bwrapDenialScan = runtime.GOOS == "linux"

// sandboxMaskSpec：这个标签当前的遮盖范围（主目录、工作目录、数据目录、受保护文件夹、已授权的类别与单个文件），只用来认拒绝，不起进程
func (o *Orchestrator) sandboxMaskSpec(id string) sandbox.Spec {
	spec := sandbox.Spec{Home: o.home, NomiData: filepath.Dir(o.d.Root), Granted: map[string]bool{}}
	o.mu.Lock()
	if tab := o.tabLocked(id); tab != nil {
		spec.Cwd = str(tab, "cwd") // 主目录外的工作目录也是按文件名拒读的根（与 macOS 一致）
	}
	o.mu.Unlock()
	if o.d.Sandbox != nil && o.d.Sandbox.Protected != nil {
		spec.Protected = o.d.Sandbox.Protected()
	}
	for _, g := range o.grantedFor(id) {
		switch g.Kind {
		case "category":
			spec.Granted[g.Value] = true
		case "read":
			spec.ReadFiles = append(spec.ReadFiles, g.Value)
		}
	}
	return spec
}

// scanSandboxOutput：Linux 沙箱开着时，一条工具输出里被 bwrap 挡下的访问 → 标签上的授权请求（与 macOS 共用 onSandboxDenyFor）
func (o *Orchestrator) scanSandboxOutput(tabID string, ev *util.Obj) {
	if !bwrapDenialScan || ev.Get("type") != "tool" {
		return
	}
	output, _ := ev.Get("output").(string)
	if output == "" || !o.SandboxActive() {
		return
	}
	o.mu.Lock()
	tab := o.tabLocked(tabID)
	backend := ""
	if tab != nil {
		backend = str(tab, "backend")
	}
	o.mu.Unlock()
	if tab == nil || builtin.InteractiveOnly(backend) {
		return
	}
	for _, d := range sandbox.DetectBwrapDenials(output, o.sandboxMaskSpec(tabID)) {
		o.onSandboxDenyFor(tabID, d)
	}
}

// sandboxCwdBlockedError：Linux bwrap 下工作目录落在被遮盖处（数据目录 / 受保护文件夹 / 未授权的凭据类别）时，
// 进程根本起不来（--chdir 失败）。起之前给出能看懂的报错，而不是「退出码 1」。遮盖不放松
func sandboxCwdBlockedError(spec *sandbox.Spec) string {
	if spec == nil || runtime.GOOS != "linux" {
		return ""
	}
	m, ok := sandbox.CwdBlocked(*spec)
	if !ok {
		return ""
	}
	var where string
	switch {
	case m.Rule == "read:nomi":
		where = i18n.T("electron.common.app-private-data-folder")
	case m.Rule == "read:protected":
		where = i18n.T("electron.common.protected-by-you", m.Path)
	default:
		where = grantLabel(sandbox.Request{Kind: "category", Value: strings.TrimPrefix(m.Rule, "read:")})
	}
	return i18n.T("electron.common.sandbox-cwd-blocked", spec.Cwd, where)
}

// sandboxPendingOfLocked：须持 o.mu，标签状态里的待授权列表（不落盘）
func (o *Orchestrator) sandboxPendingOfLocked(id string) []any {
	t := o.sbx.tabs[id]
	if t == nil || len(t.pending) == 0 {
		return nil
	}
	out := []any{}
	for _, p := range t.pending {
		out = append(out, util.NewObj("id", p.id, "kind", p.req.Kind, "value", p.req.Value, "op", p.op, "path", p.path, "at", p.at))
	}
	return out
}

// SandboxReply：回答一条授权请求。choice：session（本会话允许）/ always（始终允许）/ deny（不允许，本会话不再问）
func (o *Orchestrator) SandboxReply(tabID, requestID, choice string) bool {
	if choice != "deny" && choice != "session" && choice != "always" {
		return false
	}
	o.mu.Lock()
	t := o.sbx.tabs[tabID]
	var hitReq sandbox.Request
	var cwd string
	found := false
	if t != nil {
		for _, p := range t.pending {
			if p.id == requestID {
				hitReq = p.req
				found = true
				break
			}
		}
	}
	if found {
		if tab := o.tabLocked(tabID); tab != nil {
			cwd = str(tab, "cwd")
		}
	}
	o.mu.Unlock()
	if !found {
		return false
	}
	if (choice == "session" || choice == "always") && hitReq.Kind == "protected" {
		return false // 受保护的文件夹只能在设置里取消保护
	}

	grantSession := false
	if choice == "session" || choice == "always" {
		if choice == "always" && o.d.Sandbox != nil && o.d.Sandbox.Persist != nil {
			g := SandboxGrant{Kind: hitReq.Kind, Value: hitReq.Value}
			if projectScoped(g.Kind) && cwd != "" {
				g.Project = o.projectRoot(cwd)
			}
			o.d.Sandbox.Persist(g)
		}
		// 「始终允许」记下来了就只靠持久记录（撤销即失效）；没记下来（不能记 / 被拒）按本会话授权
		if choice == "session" || !o.persistedCovers(tabID, hitReq) {
			grantSession = true
		}
	}

	sbxStatus := o.SandboxStatus()
	var td teardownActions
	var eff changedEffect
	applied := false

	o.mu.Lock()
	if t := o.sbx.tabs[tabID]; t != nil {
		var hit *sbxPending
		rest := t.pending[:0:0]
		for _, p := range t.pending {
			if p.id == requestID && hit == nil {
				hit = p
				continue
			}
			rest = append(rest, p)
		}
		if hit != nil {
			key := hit.req.Key()
			switch choice {
			case "deny":
				t.dismissed[key] = true
			case "session", "always":
				if grantSession {
					t.granted[key] = true
				}
				o.collectRecycleTabLocked(tabID, &td, sbxStatus)
			}
			t.pending = rest
			eff = o.prepareChangedLocked(sbxStatus)
			applied = true
		}
	}
	o.mu.Unlock()

	if !applied {
		return false
	}
	td.run(o)
	o.flushChanged(eff)
	return true
}

func (o *Orchestrator) recycleTab(id string) {
	sbxStatus := o.SandboxStatus()
	var td teardownActions
	o.mu.Lock()
	o.collectRecycleTabLocked(id, &td, sbxStatus)
	o.mu.Unlock()
	td.run(o)
}

// collectRecycleTabLocked：须持 o.mu；这个标签的常驻 CLI 进程空闲时立刻关掉、在跑时这一轮结束后关掉；下一轮按新的沙箱配置重开（续接会话）
func (o *Orchestrator) collectRecycleTabLocked(id string, td *teardownActions, sbxStatus string) {
	if l := o.live.claude[id]; l != nil {
		if l.turn != nil && !l.turn.settled {
			l.recycleAfterTurn = true
		} else {
			o.collectTeardownClaudeLiveLocked(id, td, sbxStatus)
		}
	}
	if cl := o.live.codex[id]; cl != nil {
		if cl.turn != nil {
			cl.recycleAfterTurn = true
		} else {
			o.collectTeardownCodexLiveLocked(id, td)
		}
	}
	if gl := o.live.acp[id]; gl != nil {
		if gl.turn != nil {
			gl.recycleAfterTurn = true
		} else {
			o.collectTeardownAcpLiveLocked(id, td)
		}
	}
}

// SandboxPolicyChanged：沙箱开关、受保护文件夹、「始终允许」变了：所有常驻 CLI 按新配置重开。
// 标签上不留「始终允许」的副本（见 tabSandbox.granted），重开时 grantedFor 读的就是当前记录
func (o *Orchestrator) SandboxPolicyChanged() {
	sbxStatus := o.SandboxStatus()
	var td teardownActions
	o.mu.Lock()
	ids := map[string]bool{}
	for _, id := range o.live.claudeOrder {
		ids[id] = true
	}
	for _, id := range o.live.codexOrder {
		ids[id] = true
	}
	for _, id := range o.live.acpOrder {
		ids[id] = true
	}
	for id := range ids {
		o.collectRecycleTabLocked(id, &td, sbxStatus)
	}
	eff := o.prepareChangedLocked(sbxStatus)
	o.mu.Unlock()

	td.run(o)
	o.flushChanged(eff)
}

// sandboxCategoryKeys：类别 → 名称（写全 key，i18n 检查才认得出）
var sandboxCategoryKeys = map[string]string{
	"ssh":          "electron.common.sandbox-category-ssh",
	"cloud":        "electron.common.sandbox-category-cloud",
	"keys":         "electron.common.sandbox-category-keys",
	"browser":      "electron.common.sandbox-category-browser",
	"personal":     "electron.common.sandbox-category-personal",
	"secret-files": "electron.common.sandbox-category-secret-files",
}

func grantLabel(r sandbox.Request) string {
	if k := sandboxCategoryKeys[r.Value]; r.Kind == "category" && k != "" {
		return i18n.T(k)
	}
	return r.Value
}

// forgetSandboxLocked：须持 o.mu；关标签时清掉它的授权与启动标记
func (o *Orchestrator) forgetSandboxLocked(id string) {
	delete(o.sbx.tabs, id)
	for tok, tab := range o.sbx.tokens {
		if tab == id {
			delete(o.sbx.tokens, tok)
		}
	}
}

func (o *Orchestrator) disposeSandbox() {
	o.mu.Lock()
	m := o.sbx.monitor
	o.sbx.monitor = nil
	o.mu.Unlock()
	if m != nil {
		m.Stop()
	}
}

// sandboxGrantList：委派 / 任务带来的预授权类别（只留认得的类别 id）
func sandboxGrantList(v any) []any {
	out := []any{}
	switch list := v.(type) {
	case []any:
		for _, x := range list {
			if s, ok := x.(string); ok && sandbox.CategoryByID(s) != nil {
				out = append(out, s)
			}
		}
	case []string:
		for _, s := range list {
			if sandbox.CategoryByID(s) != nil {
				out = append(out, s)
			}
		}
	}
	return out
}
