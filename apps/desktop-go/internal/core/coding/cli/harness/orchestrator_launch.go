package harness

// orchestrator_launch.go：来源注入（launchFor / 标签绑定）、
// 会话归属、子进程环境、设置继承、预热、选目录、取消与 dispose。

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// tabLaunch = TabLaunch（一次启动的来源注入，见 launchFor）。
type tabLaunch struct {
	env           *util.Obj // Record<string,string>
	args          []string
	strip         []string
	official      bool
	modelInConfig bool
	sig           string
	modelSig      string
}

// officialLaunch = OFFICIAL_LAUNCH。
var officialLaunch = &tabLaunch{env: util.NewObj(), args: []string{}, strip: []string{}, official: true, sig: "official"}

// overrides = effectiveOverrides 的返回（nil = null）。
// effort 只给官方来源（写进 CLI 的参数）；第三方来源的思考深度是 bindEffort：登记在网关的标签绑定上，
// 由网关按模型能力写进上游请求（与 Nomi 对话同一条路），不改 CLI 的参数。
type overrides struct{ model, effort, bindEffort *string }

var modelKeyRe = regexp.MustCompile(`MODEL`)

func strsAny(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// launchFor 可能 throw；不得在持有 o.mu 时调用。
func (o *Orchestrator) launchFor(tab *util.Obj) *tabLaunch {
	src := o.sourceOf(tab)
	if src == "local" {
		return o.localLaunchFor(str(tab, "backend"))
	}
	if src == "official" {
		l := o.officialLaunchFor(str(tab, "backend"), strP(tab, "accountId"))
		if isAccountBackend(str(tab, "backend")) {
			if s := cli.LauncherFor(str(tab, "backend")); s.Enabled || s.AccountSource == "local" {
				copy := *l
				copy.sig += ":launcher:" + util.Stringify(s)
				return &copy
			}
		}
		return l
	}
	m := o.effectiveOverrides(tab).model
	if m == nil || *m == "" {
		throw(i18n.T("electron.common.this-tab-has-no-third-party-model-yet"))
	}
	model := *m
	opts := &ports.GatewayLaunchOpts{
		TabBound:      o.needsTabBinding(tab),
		LongContext:   o.longContextOf(tab, model),
		ContextTokens: o.contextTokensOf(tab, model),
	}
	l := o.d.Gateway.Launch(str(tab, "backend"), str(tab, "id"), model, opts)
	if l == nil {
		throw(i18n.T("electron.common.the-model-gateway-isn-t-running-so-third"))
	}
	var boundCopy *tabBinding
	if o.needsTabBinding(tab) {
		o.mu.Lock()
		if b := o.tabBindings[str(tab, "id")]; b != nil {
			bc := *b
			boundCopy = &bc
		}
		o.mu.Unlock()
	}
	var modelInConfig bool
	if boundCopy != nil && boundCopy.modelInConfig != nil {
		modelInConfig = *boundCopy.modelInConfig
	} else {
		modelInConfig = l.ModelInConfig != nil && *l.ModelInConfig
	}
	byModel := func(k string) bool { return !modelInConfig && modelKeyRe.MatchString(k) }
	stable, aux := util.NewObj(), util.NewObj()
	for _, k := range l.Env.Keys() {
		if byModel(k) {
			aux.Set(k, l.Env.Get(k))
		} else {
			stable.Set(k, l.Env.Get(k))
		}
	}
	inCfg := ""
	if modelInConfig {
		inCfg = model
	}
	return &tabLaunch{
		env: l.Env, args: l.Args, strip: l.Strip, official: false, modelInConfig: modelInConfig,
		sig:      util.Stringify([]any{"thirdParty", stable, strsAny(l.Args), inCfg}),
		modelSig: util.Stringify(aux),
	}
}

func (o *Orchestrator) gatewayTabs() ports.HarnessGatewayTabs {
	if o.d.Gateway == nil {
		return nil
	}
	gt, _ := o.d.Gateway.(ports.HarnessGatewayTabs)
	return gt
}

// needsTabBinding = needsTabBinding。
func (o *Orchestrator) needsTabBinding(tab *util.Obj) bool {
	return str(tab, "backend") != "nomi" && o.sourceOf(tab) == "thirdParty" && o.gatewayTabs() != nil
}

// bindTabLaunch = bindTabLaunch（async）。
func (o *Orchestrator) bindTabLaunch(tab *util.Obj, launch *tabLaunch) *util.Future[*tabLaunch] {
	return util.AsyncFuture(func() (*tabLaunch, error) {
		if launch.official || !o.needsTabBinding(tab) {
			return launch, nil
		}
		ov := o.effectiveOverrides(tab)
		m := ov.model
		if m == nil || *m == "" {
			throw(i18n.T("electron.common.this-tab-has-no-third-party-model-yet"))
		}
		model := *m
		effort := ov.bindEffort
		id := str(tab, "id")
		backend := str(tab, "backend")
		lc := o.longContextOf(tab, model)
		ctxTok := o.contextTokensOf(tab, model)
		var r *ports.GatewayTabLaunch
		var err error
		if gw, ok := o.gatewayTabs().(ports.HarnessGatewayTabsWindow); ok {
			r, err = gw.LaunchForTabWithWindow(backend, id, model, effort, lc, ctxTok)
		} else {
			r, err = o.gatewayTabs().LaunchForTab(backend, id, model, effort, lc)
		}
		if err != nil {
			return nil, err
		}
		if r == nil {
			throw(i18n.T("electron.common.the-model-gateway-isn-t-running-so-third"))
		}
		o.mu.Lock()
		o.tabBindings[id] = &tabBinding{generation: r.Generation, model: model, effort: derefStr(effort), modelInConfig: r.ModelInConfig}
		o.mu.Unlock()
		next := *o.launchFor(tab)
		next.env = r.Env
		return &next, nil
	})
}

// watchTabRelease = watchTabRelease。
func (o *Orchestrator) watchTabRelease(tab *util.Obj, child clisdk.ChildLike) {
	id := str(tab, "id")
	backend := str(tab, "backend")
	o.mu.Lock()
	bound := o.tabBindings[id]
	if bound == nil {
		o.mu.Unlock()
		return
	}
	generation := bound.generation
	o.mu.Unlock()
	var once atomic.Bool
	child.OnClose(func(*int, string) {
		if !once.CompareAndSwap(false, true) {
			return
		}
		o.mu.Lock()
		b := o.tabBindings[id]
		if b == nil || b.generation != generation {
			o.mu.Unlock()
			return
		}
		delete(o.tabBindings, id)
		o.mu.Unlock()
		if gt := o.gatewayTabs(); gt != nil {
			gt.ReleaseTab(backend, id, &generation)
		}
	})
}

// syncTabBinding = syncTabBinding（async）。
func (o *Orchestrator) syncTabBinding(tab *util.Obj) *util.Future[struct{}] {
	return util.AsyncFuture(func() (struct{}, error) {
		id := str(tab, "id")
		backend := str(tab, "backend")
		if !o.needsTabBinding(tab) {
			return struct{}{}, nil
		}
		ov := o.effectiveOverrides(tab)
		o.mu.Lock()
		bound := o.tabBindings[id]
		if bound == nil {
			o.mu.Unlock()
			return struct{}{}, nil
		}
		// 模型或思考深度变了都要更新绑定：档位在网关这边生效，不用重启 CLI
		if ov.model == nil || *ov.model == "" || (*ov.model == bound.model && derefStr(ov.bindEffort) == bound.effort) {
			o.mu.Unlock()
			return struct{}{}, nil
		}
		// 先记下要登记的值（连着改两次档位时，第二次比较的是第一次要写的值），没写成再退回
		prevModel, prevEffort := bound.model, bound.effort
		nextModel, nextEffort := *ov.model, derefStr(ov.bindEffort)
		bound.model, bound.effort = nextModel, nextEffort
		o.mu.Unlock()
		ok, err := o.gatewayTabs().UpdateTab(backend, id, nextModel, ov.bindEffort)
		if err != nil || !ok {
			o.mu.Lock()
			if cur := o.tabBindings[id]; cur != nil && cur.model == nextModel && cur.effort == nextEffort {
				cur.model, cur.effort = prevModel, prevEffort
			}
			o.mu.Unlock()
		}
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
}

// dropTabBindingLocked = dropTabBinding（须持 o.mu）；返回需锁外释放的回调。
func (o *Orchestrator) dropTabBindingLocked(tab *util.Obj) func() {
	id := str(tab, "id")
	if _, ok := o.tabBindings[id]; !ok {
		return nil
	}
	delete(o.tabBindings, id)
	backend := str(tab, "backend")
	if gt := o.gatewayTabs(); gt != nil {
		return func() { gt.ReleaseTab(backend, id, nil) }
	}
	return nil
}

func (o *Orchestrator) dropTabBinding(tab *util.Obj) {
	o.mu.Lock()
	rel := o.dropTabBindingLocked(tab)
	o.mu.Unlock()
	if rel != nil {
		rel()
	}
}

// noteServed = noteServed。
func (o *Orchestrator) noteServed(tab *util.Obj, ref string) {
	if o.sourceOf(tab) != "thirdParty" {
		return
	}
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	var eff *changedEffect
	if tab.Get("lastServedRef") != ref {
		tab.Set("lastServedRef", ref)
		ce := o.prepareChangedLocked(sbxStatus)
		eff = &ce
	}
	sid, _ := tab.Get("cliSessionId").(string)
	backend := str(tab, "backend")
	o.mu.Unlock()
	if eff != nil {
		o.flushChanged(*eff)
	}
	if sid != "" {
		o.sessionModels.Note(backend, sid, ref)
	}
}

// SessionModel = sessionModel（"" , false = undefined）。
func (o *Orchestrator) SessionModel(backend, sessionID string) (string, bool) {
	return o.sessionModels.Get(backend, sessionID)
}

// bindRunningSession publishes the native identity as soon as the CLI creates it.
// Late callbacks from a closed/replaced tab cannot bind or resurrect a session.
// 同一个标签对象仍在（没被关掉重建）才记，其余判断与 noteLiveSession 一致。
func (o *Orchestrator) bindRunningSession(tab *util.Obj, sessionID string) {
	if tab == nil {
		return
	}
	id := str(tab, "id")
	o.mu.Lock()
	cur := o.tabLocked(id)
	if cur == nil {
		o.mu.Unlock()
		return
	}
	backend := str(cur, "backend")
	cwd := str(cur, "cwd")
	o.mu.Unlock()
	o.noteLiveSession(id, backend, cwd, sessionID)
}

// bindCliSessionLocked = bindCliSession（须持 o.mu）；返回需要锁外通知的账户会话记录回调。
func (o *Orchestrator) bindCliSessionLocked(tab *util.Obj, sessionID string) func() {
	changed := tab.Get("cliSessionId") != sessionID
	tab.Set("cliSessionId", sessionID)
	backend := str(tab, "backend")
	if d, _ := tab.Get("delegation").(*util.Obj); d != nil && d.Get("by") == "nomi" {
		o.noteDelegatedSessionLocked(backend, sessionID)
	}
	if !changed || o.sourceOf(tab) != "official" || !isAccountBackend(backend) || cli.LauncherManagesLogin(backend) {
		return nil
	}
	if n, ok := o.d.Accounts.(ports.AccountSessionNoter); ok && o.d.Accounts != nil {
		accID := strP(tab, "accountId")
		return func() {
			defer func() { _ = recover() }() // 记录失败只影响历史标注
			n.NoteSession(backend, sessionID, accID)
		}
	}
	return nil
}

func (o *Orchestrator) bindCliSession(tab *util.Obj, sessionID string) {
	o.mu.Lock()
	noteFn := o.bindCliSessionLocked(tab, sessionID)
	o.mu.Unlock()
	if noteFn != nil {
		noteFn()
	}
}

func (o *Orchestrator) requireAccountBackend(backend string) {
	if builtin.LocalOnly(backend) {
		throw(i18n.T("electron.common.cli-local-only", builtin.DisplayName(backend)))
	}
	if isBuiltin(backend) && !isAccountBackend(backend) {
		if o.d.Gateway == nil {
			throw(i18n.T("electron.common.the-model-gateway-isn-t-running-so-third"))
		}
		throw(i18n.T("electron.common.only-third-party-models", builtin.DisplayName(backend)))
	}
}

func (o *Orchestrator) localLaunchFor(backend string) *tabLaunch {
	if builtin.LocalOnly(backend) {
		return &tabLaunch{env: util.NewObj(), args: []string{}, strip: []string{}, official: true, sig: "local"}
	}
	o.requireAccountBackend(backend)
	sig := "local"
	if isAccountBackend(backend) {
		if s := cli.LauncherFor(backend); s.Enabled || s.AccountSource == "local" {
			sig += ":launcher:" + util.Stringify(s)
		}
	}
	return &tabLaunch{env: util.NewObj(), args: []string{}, strip: []string{}, official: true, sig: sig}
}

// officialLaunchFor = officialLaunch(backend, accountId)（方法名避开同名变量 OFFICIAL_LAUNCH）。
// 官方来源按每个 CLI 的账号来源选择本机登录或 Nomi 的独立账号目录。
func (o *Orchestrator) officialLaunchFor(backend string, accountID *string) *tabLaunch {
	if cli.LauncherManagesLogin(backend) {
		// Never create or sync a Nomi account home for an external login.
		return &tabLaunch{env: util.NewObj(), args: []string{}, strip: []string{}, official: true, sig: "launcher-login"}
	}
	o.requireAccountBackend(backend)
	if o.d.Accounts == nil || !isAccountBackend(backend) {
		return officialLaunch
	}
	a := o.d.Accounts.Launch(backend, accountID)
	return &tabLaunch{env: a.Env, args: a.Args, strip: a.Strip, official: true, modelInConfig: false, sig: a.Sig, modelSig: ""}
}

// childEnv(useNode, l, extra?)；extra nil = {}。
func (o *Orchestrator) childEnv(useNode bool, l *tabLaunch, extra *util.Obj) *util.Obj {
	if extra == nil {
		extra = util.NewObj()
	}
	var allow []string
	if o.d.EnvAllow != nil {
		allow = o.d.EnvAllow()
	}
	env := CliChildEnv(useNode, extra.Clone().Assign(l.env), allow)
	if l.official && o.d.Gateway != nil {
		env = o.d.Gateway.OfficialEnv(env)
	}
	for _, k := range l.strip {
		if !l.env.Has(k) && !extra.Has(k) {
			env.Delete(k)
		}
	}
	return env
}

// taskEnv = taskEnv：持续任务开的标签默认隔离 gh 登录（空的 GH_CONFIG_DIR、去掉令牌变量、关交互）；
// 任务授权里有 GitHub 对外能力（delegation.githubAccess）时不隔离（docs/features/scheduling-calendar.md）。其他标签原样返回。
func (o *Orchestrator) taskEnv(tab *util.Obj, env *util.Obj) *util.Obj {
	d, _ := tab.Get("delegation").(*util.Obj)
	if d == nil || !truthy(d.Get("taskId")) || truthy(d.Get("githubAccess")) {
		return env
	}
	dir := filepath.Join(os.TempDir(), "nomi-task-gh", taskGhDirRe.ReplaceAllString(str(tab, "id"), "_"))
	_ = os.MkdirAll(dir, 0o700) // 建不了目录也照样指过去：gh 读不到登录即可
	return IsolateGhEnv(env, dir)
}

var taskGhDirRe = regexp.MustCompile(`[^\w.-]`)

// RouteModels = routeModels（插入序去重）。
func (o *Orchestrator) RouteModels(backend string) []string {
	o.mu.Lock()
	var tabs []*util.Obj
	for _, k := range o.tabs.Keys() {
		t := o.tabLocked(k)
		if str(t, "backend") == backend {
			tabs = append(tabs, t.Clone())
		}
	}
	o.mu.Unlock()
	out := []string{}
	seen := map[string]bool{}
	for _, tab := range tabs {
		if m := o.effectiveOverrides(tab).model; m != nil && *m != "" && !seen[*m] {
			seen[*m] = true
			out = append(out, *m)
		}
	}
	return out
}

func (o *Orchestrator) gatewayHasModel(ref string) bool {
	if o.d.Gateway == nil || ref == "" {
		return false
	}
	ms := o.d.Gateway.Models()
	if len(ms) == 0 {
		// 兼容未填充 Models() 的测试桩（如 plainGateway）
		return true
	}
	for _, m := range ms {
		if m.Ref == ref {
			return true
		}
	}
	return false
}

// tabPreflightError 返回启动 / 发送前发现的配置缺失原因；可启动时返回 ""。
func (o *Orchestrator) tabPreflightError(tab *util.Obj) string {
	if tab == nil {
		return ""
	}
	backend := str(tab, "backend")
	if backend == "" || backend == "nomi" {
		return ""
	}
	switch o.sourceOf(tab) {
	case "thirdParty":
		if isBuiltin(backend) && !builtin.WithThirdParty(backend) {
			return i18n.T("electron.common.cli-local-only", builtin.DisplayName(backend))
		}
		if o.d.Gateway == nil {
			return i18n.T("electron.common.the-model-gateway-isn-t-running-so-third")
		}
		m := o.effectiveOverrides(tab).model
		if m == nil || *m == "" || !o.gatewayHasModel(*m) {
			return i18n.T("electron.common.this-tab-has-no-third-party-model-yet")
		}
	case "local":
		if builtin.LocalOnly(backend) {
			return ""
		}
		if isBuiltin(backend) && !isAccountBackend(backend) {
			return i18n.T("electron.common.only-third-party-models", builtin.DisplayName(backend))
		}
		if !o.hasLocalLogin(backend) {
			return i18n.T("electron.common.no-local-login-detected-for", builtin.DisplayName(backend))
		}
	case "official":
		if builtin.LocalOnly(backend) {
			return i18n.T("electron.common.cli-local-only", builtin.DisplayName(backend))
		}
		if isBuiltin(backend) && !isAccountBackend(backend) {
			return i18n.T("electron.common.only-third-party-models", builtin.DisplayName(backend))
		}
		if !cli.LauncherManagesLogin(backend) && o.d.Accounts != nil && !o.hasSignedInOfficialAccount(backend) {
			return i18n.T("electron.common.no-official-account-signed-in-for", builtin.DisplayName(backend))
		}
	}
	return ""
}

func (o *Orchestrator) isTabReady(tab *util.Obj) bool {
	return o.tabPreflightError(tab) == ""
}

// inheritSettingsLocked = inheritSettings（须持 o.mu）。
func (o *Orchestrator) inheritSettingsLocked(tab *util.Obj, explicitMode bool) {
	tab.Set("modelScope", anyOf(o.scopeOf(tab)))
	s := o.lastSettings.Get(str(tab, "backend"))
	if s == nil {
		return
	}
	if !explicitMode && (!o.autoApprove || builtin.InteractiveOnly(str(tab, "backend"))) && s.PermissionMode != "" {
		m, _ := cli.EffectiveMode(str(tab, "backend"), s.PermissionMode)
		tab.Set("permissionMode", m)
	}
	if !o.canOverride(tab) || s.ModelScope != str(tab, "modelScope") {
		return
	}
	if util.JSTrim(s.ModelOverride) != "" {
		if !isGatewayScope(strP(tab, "modelScope")) || o.gatewayHasModel(s.ModelOverride) {
			tab.Set("modelOverride", s.ModelOverride)
		}
	}
	if s.ReasoningEffort != "" {
		if !isGatewayScope(strP(tab, "modelScope")) {
			tab.Set("reasoningEffort", s.ReasoningEffort)
		} else if modelRef := trimOrNil(tab.Get("modelOverride")); modelRef != nil {
			if clamped := o.thirdPartyClampEffort(*modelRef, s.ReasoningEffort); clamped != "" {
				tab.Set("reasoningEffort", clamped)
			}
		} else if defTP := o.defaultThirdPartyModel(str(tab, "backend")); defTP != nil {
			if clamped := o.thirdPartyClampEffort(*defTP, s.ReasoningEffort); clamped != "" {
				tab.Set("reasoningEffort", clamped)
			}
		} else {
			tab.Set("reasoningEffort", s.ReasoningEffort)
		}
	}
}

// prewarm = prewarm。
func (o *Orchestrator) prewarm(id string) {
	if !o.d.PrewarmClaude {
		return
	}
	o.mu.Lock()
	tab := o.tabLocked(id)
	if tab == nil || tab.Get("status") == "running" || tab.Get("status") == "queued" {
		o.mu.Unlock()
		return
	}
	tabSnap := tab.Clone()
	backend := str(tabSnap, "backend")
	hasClaude := o.live.claude[id] != nil
	hasCodex := o.live.codex[id] != nil
	hasAcp := o.live.acp[id] != nil
	usesCodexApp := o.usesCodexAppLocked()
	usesGrokAcp := o.usesGrokAcpLocked()
	o.mu.Unlock()

	if builtin.InteractiveOnly(backend) || !o.isTabReady(tabSnap) {
		return
	}
	switch {
	case backend == "claude" && !hasClaude:
		if o.needsTabBinding(tabSnap) {
			f := o.ensureClaudeLiveBound(tabSnap)
			go func() {
				live, err := f.Wait()
				if err != nil {
					o.d.Logger.Warn("harness claude prewarm failed", err)
					return
				}
				o.mu.Lock()
				if o.live.claude[id] == live && live.turn == nil {
					live.prewarmed = true
				}
				o.mu.Unlock()
			}()
		} else {
			func() {
				defer func() {
					if r := recover(); r != nil {
						if je, ok := asJSError(r); ok {
							o.d.Logger.Warn("harness claude prewarm failed", je)
							return
						}
						panic(r)
					}
				}()
				live := o.ensureClaudeLive(tabSnap, nil)
				o.mu.Lock()
				if o.live.claude[id] == live {
					live.prewarmed = true
				}
				o.mu.Unlock()
			}()
		}
	case backend == "codex" && usesCodexApp && !hasCodex:
		f := o.ensureCodexLive(tabSnap, nil)
		go func() {
			if _, err := f.Wait(); err != nil {
				var ua *acpUnavailableError
				if errors.As(err, &ua) {
					o.mu.Lock()
					o.live.codexAppUnavailable = true
					o.mu.Unlock()
				}
				o.d.Logger.Info("harness codex prewarm skipped", util.NewObj("error", jsErrString(err)))
			}
		}()
	case builtin.UsesAcp(backend) && (backend != "grok" || usesGrokAcp) && !hasAcp:
		f := o.ensureAcpLive(tabSnap, nil)
		go func() {
			if _, err := f.Wait(); err != nil {
				var ua *acpUnavailableError
				if errors.As(err, &ua) {
					o.mu.Lock()
					o.live.grokAcpUnavailable = true
					o.mu.Unlock()
				}
				o.d.Logger.Info("harness acp prewarm skipped", util.NewObj("backend", backend, "error", jsErrString(err)))
			}
		}()
	}
}

// jsErrString = String(e)（Error → "Error: msg"）。
func jsErrString(err error) string { return "Error: " + errMsg(err) }

// SteerTab = steerTab：一轮进行中插入一条用户消息（工作台 Enter 插入，docs/development/coding-agents.md），交给长驻进程，
// CLI 在下一个工具 / 模型步骤取走，这一轮不中断。成功后在这一轮的轨迹里记一条 interject（落盘、实时显示）。
// 没有进行中的轮次、后端不支持（Gemini / dsh / exec 退路）或 CLI 拒绝时 false，视图改为排队。
func (o *Orchestrator) SteerTab(id, text string) *util.Future[bool] {
	o.thawIfFrozen(id)
	return util.AsyncFuture(func() (bool, error) {
		body := util.JSTrim(text)
		if body == "" {
			return false, nil
		}
		o.mu.Lock()
		tab := o.tabLocked(id)
		if tab == nil || tab.Get("status") != "running" {
			o.mu.Unlock()
			return false, nil
		}
		var steerFn func() *util.Future[bool]
		var kind string
		claude := o.live.claude[id]
		codex := o.live.codex[id]
		acp := o.live.acp[id]
		if claude != nil && claude.turn != nil && !claude.turn.settled {
			kind = "claude"
			drv := claude.driver
			steerFn = func() *util.Future[bool] { return drv.Steer(body) }
		} else if codex != nil && codex.turn != nil && !codex.turn.settled {
			kind = "codex"
			drv := codex.driver
			steerFn = func() *util.Future[bool] { return drv.Steer(body) }
		} else if acp != nil && acp.turn != nil {
			kind = "acp"
			drv := acp.driver
			steerFn = func() *util.Future[bool] { return drv.Steer(body) }
		}
		o.mu.Unlock()
		if steerFn == nil {
			return false, nil
		}
		ok, _ := steerFn().Wait()
		if !ok {
			return false, nil
		}
		o.mu.Lock()
		var ev *util.Obj
		switch kind {
		case "claude":
			if o.live.claude[id] == claude && claude.turn != nil && !claude.turn.settled {
				_, _, ev = cli.FoldAssistantEvent(claude.turn.text, claude.turn.breaks, util.NewObj("type", "interject", "text", body, "at", nowMs()))
				claude.turn.events = append(claude.turn.events, ev)
			}
		case "codex":
			if o.live.codex[id] == codex && codex.turn != nil && !codex.turn.settled {
				_, _, ev = cli.FoldAssistantEvent(codex.turn.text, codex.turn.breaks, util.NewObj("type", "interject", "text", body, "at", nowMs()))
				codex.turn.events = append(codex.turn.events, ev)
			}
		case "acp":
			if o.live.acp[id] == acp && acp.turn != nil {
				_, _, ev = cli.FoldAssistantEvent(acp.turn.text, acp.turn.breaks, util.NewObj("type", "interject", "text", body, "at", nowMs()))
				acp.turn.events = append(acp.turn.events, ev)
			}
		}
		o.mu.Unlock()
		if ev != nil {
			o.emitEvent(id, ev)
		}
		return true, nil
	})
}

// CancelTab = cancelTab。
func (o *Orchestrator) CancelTab(id string) bool {
	o.thawIfFrozen(id)
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	taskStopped, taskEff := o.stopTaskSendLocked(id)
	if o.delegatedUnsent[id] && o.tabs.Has(id) {
		o.stopBeforeStart[id] = true
		o.mu.Unlock()
		if taskEff != nil {
			taskEff.run(o)
		}
		return true
	}
	tab := o.tabLocked(id)
	queued := tab != nil && tab.Get("status") == "queued"
	if queued {
		o.stopRequested[id] = true
	}
	hasChild := o.children.Has(id)
	liveClaude := o.live.claude[id]
	liveAcp := o.live.acp[id]
	liveCodex := o.live.codex[id]
	if send := o.sendAborts[id]; send != nil && !send.Signal.Aborted() &&
		(liveClaude == nil || liveClaude.turn == nil) &&
		(liveAcp == nil || liveAcp.turn == nil) &&
		(liveCodex == nil || liveCodex.turn == nil) && !hasChild {
		o.stopRequested[id] = true
		var act teardownActions
		o.collectTeardownClaudeLiveLocked(id, &act, sbxStatus)
		o.mu.Unlock()
		if taskEff != nil {
			taskEff.run(o)
		}
		send.Abort()
		act.run(o)
		return true
	}
	if liveClaude != nil && liveClaude.turn != nil && !liveClaude.turn.settled {
		o.stopRequested[id] = true
		turn := liveClaude.turn
		o.mu.Unlock()
		if taskEff != nil {
			taskEff.run(o)
		}
		o.interruptClaudeTurn(id, liveClaude, turn)
		return true
	}
	if liveAcp != nil && liveAcp.turn != nil {
		o.stopRequested[id] = true
		o.mu.Unlock()
		if taskEff != nil {
			taskEff.run(o)
		}
		o.cancelAcpTurn(liveAcp)
		return true
	}
	if liveCodex != nil && liveCodex.turn != nil && !liveCodex.turn.settled {
		o.stopRequested[id] = true
		turn := liveCodex.turn
		o.mu.Unlock()
		if taskEff != nil {
			taskEff.run(o)
		}
		o.interruptCodexTurn(id, liveCodex, turn)
		return true
	}
	if !hasChild && liveClaude == nil {
		if queued {
			o.mu.Unlock()
			if taskEff != nil {
				taskEff.run(o)
			}
			return true
		}
		delete(o.stopRequested, id)
		o.mu.Unlock()
		if taskEff != nil {
			taskEff.run(o)
		}
		return taskStopped
	}
	o.stopRequested[id] = true
	var act teardownActions
	o.collectTeardownClaudeLiveLocked(id, &act, sbxStatus)
	if child := o.children.Get(id); child != nil {
		act.extraChildren = append(act.extraChildren, child)
		o.children.Delete(id)
		o.collectClearPermissionTimeoutsLocked(id, &act)
	}
	o.mu.Unlock()
	if taskEff != nil {
		taskEff.run(o)
	}
	act.run(o)
	return true
}

// Dispose = dispose。
func (o *Orchestrator) Dispose() {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	o.disposed = true
	o.stopIdleSweepLocked()
	var taskEffs []*taskStopEffect
	for id := range o.taskSends {
		if _, eff := o.stopTaskSendLocked(id); eff != nil {
			taskEffs = append(taskEffs, eff)
		}
	}
	var frozenIDs []string
	for id := range o.frozen {
		frozenIDs = append(frozenIDs, id)
	}
	sbxMonitor := o.sbx.monitor
	var act teardownActions
	for _, id := range append([]string{}, o.live.claudeOrder...) {
		o.collectTeardownClaudeLiveLocked(id, &act, sbxStatus)
	}
	for _, id := range append([]string{}, o.live.acpOrder...) {
		o.collectTeardownAcpLiveLocked(id, &act)
	}
	for _, id := range append([]string{}, o.live.codexOrder...) {
		o.collectTeardownCodexLiveLocked(id, &act)
	}
	for _, id := range o.children.Keys() {
		act.extraChildren = append(act.extraChildren, o.children.Get(id))
		o.children.Delete(id)
	}
	for _, id := range o.pendingPerms.Keys() {
		o.collectClearPermissionTimeoutsLocked(id, &act)
	}
	o.mu.Unlock()

	for _, eff := range taskEffs {
		eff.run(o)
	}
	for _, id := range frozenIDs {
		o.ThawTab(id)
	}
	if sbxMonitor != nil {
		sbxMonitor.Stop()
	}
	o.writer.Dispose()
	o.eventBatcher.Dispose()
	act.run(o)
}
