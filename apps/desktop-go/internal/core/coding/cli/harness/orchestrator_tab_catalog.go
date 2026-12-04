package harness

// orchestrator_tab_catalog.go：标签模型目录发现、缓存查询与视觉/轮次模型解析。

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ModelCatalogFor = modelCatalogFor(backend, {refresh, source})；结果 nil = null。
func (o *Orchestrator) ModelCatalogFor(backend string, refresh bool, source string) *util.Future[*util.Obj] {
	o.adoptScopes(backend)
	if !isBuiltin(backend) {
		return util.ResolvedFuture[*util.Obj](nil)
	}
	if source == "thirdParty" {
		return util.ResolvedFuture(o.gatewayCatalog(backend))
	}
	if !cli.SupportsModelOverride(backend) {
		// 官方来源列不出模型（CLI 没有选模型的参数）：能接第三方的仍给一个空目录，
		// 输入栏照样显示模型按钮，可以在里面换到第三方供应商
		if builtin.WithThirdParty(backend) {
			return util.ResolvedFuture(util.NewObj("backend", backend, "models", []any{}, "defaultModel", nil))
		}
		return util.ResolvedFuture[*util.Obj](nil)
	}
	cacheKey := modelCatalogCacheKey(backend, source)
	useLocal := source == "local" && isAccountBackend(backend)
	if isAccountBackend(backend) {
		if useLocal && !o.hasLocalLogin(backend) {
			o.mu.Lock()
			delete(o.modelCatalogs, cacheKey)
			o.mu.Unlock()
			return util.ResolvedFuture(util.NewObj(
				"backend", backend,
				"models", []any{},
				"defaultModel", nil,
				"error", i18n.T("electron.common.no-local-login-detected-for", builtin.DisplayName(backend)),
			))
		}
		if !useLocal && !cli.LauncherManagesLogin(backend) && o.d.Accounts != nil && !o.hasSignedInOfficialAccount(backend) {
			o.mu.Lock()
			delete(o.modelCatalogs, cacheKey)
			o.mu.Unlock()
			return util.ResolvedFuture(util.NewObj(
				"backend", backend,
				"models", []any{},
				"defaultModel", nil,
				"error", i18n.T("electron.common.no-official-account-signed-in-for", builtin.DisplayName(backend)),
			))
		}
	}

	startDiscoverLocked := func() (*util.Future[*util.Obj], func()) {
		if existing := o.modelCatalogInflight[cacheKey]; existing != nil {
			return existing, nil
		}
		gen := o.modelCatalogGen[cacheKey]
		run := util.NewFuture[*util.Obj]()
		o.modelCatalogInflight[cacheKey] = run
		startBg := func() {
			launchFn := func(b string) *tabLaunch {
				if builtin.LocalOnly(b) || (useLocal && isAccountBackend(b)) {
					return o.localLaunchFor(b)
				}
				return o.officialLaunchFor(b, nil)
			}
			launchEnv := o.childEnv(false, launchFn(backend), nil)
			deps := cli.ModelDiscoveryDeps{
				Spawn: func(b string, args []string) clisdk.ChildLike {
					bin, prefix := resolveSessionBin(b, true)
					if bin == "" {
						return nil
					}
					useNode := IsScript(bin)
					l := launchFn(b)
					extraArgs := l.args
					if b == "grok" && len(args) > 0 && args[0] == "models" {
						extraArgs = nil
					}
					cmd, full := bin, append(append(prefix, args...), extraArgs...)
					if useNode {
						cmd, full = nodeExecPath(), append([]string{bin}, full...)
					}
					var extraEnv *util.Obj
					if b == "claude" && !l.env.Has("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC") {
						extraEnv = util.NewObj("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
					}
					return SpawnHarness(cmd, full, os.TempDir(), o.childEnv(useNode, l, extraEnv), "models:"+b)
				},
			}
			if backend == "claude" {
				cd := &cli.ClaudeDefaults{SettingsPath: sp(filepath.Join(usage.ClaudeConfigDir(o.home, launchEnv), "settings.json"))}
				if v, ok := launchEnv.Get("CLAUDE_CODE_EFFORT_LEVEL").(string); ok {
					cd.EffortEnv = &v
				}
				deps.ClaudeDefaults = cd
			}
			codexHome := filepath.Join(o.home, ".codex")
			if ch, ok := launchEnv.Get("CODEX_HOME").(string); ok && ch != "" {
				codexHome = ch
			}
			deps.CodexConfigPath = filepath.Join(codexHome, "config.toml")
			deps.CodexModelsCachePath = filepath.Join(codexHome, "models_cache.json")
			gh := usage.GrokHomeDir(o.home, launchEnv)
			deps.GrokModelsCachePath = filepath.Join(gh, "models_cache.json")
			deps.GrokSettingsCachePath = filepath.Join(gh, "settings_cache.json")
			agyHome := filepath.Join(o.home, ".gemini", "antigravity-cli")
			if ah, ok := launchEnv.Get("ANTIGRAVITY_CLI_HOME").(string); ok && ah != "" {
				agyHome = ah
			}
			deps.AntigravitySettingsPath = filepath.Join(agyHome, "settings.json")
			catalog, err := cli.DiscoverModels(backend, deps)
			if err != nil {
				e := errMsg(err)
				o.d.Logger.Warn("harness model discovery failed", util.NewObj("backend", backend, "error", e))
				catalog = util.NewObj("backend", backend, "models", []any{}, "defaultModel", nil, "error", e)
			}
			result := catalog
			o.mu.Lock()
			if o.modelCatalogGen[cacheKey] == gen {
				if truthy(catalog.Get("error")) {
					errText := strings.ToLower(str(catalog, "error"))
					isAuthErr := strings.Contains(errText, "not authenticated") ||
						strings.Contains(errText, "authentication") ||
						strings.Contains(errText, "auth_required") ||
						strings.Contains(errText, "unauthenticated") ||
						strings.Contains(errText, "unauthorized") ||
						strings.Contains(errText, "not logged in") ||
						strings.Contains(errText, "auth expired") ||
						strings.Contains(errText, "login")
					prev, hasPrev := o.modelCatalogs[cacheKey]
					var prevModels []any
					if hasPrev && prev.catalog != nil {
						prevModels, _ = prev.catalog.Get("models").([]any)
					}
					prevValid := hasPrev && prev.catalog != nil && !truthy(prev.catalog.Get("error")) && len(prevModels) > 0 && nowMs()-prev.at < modelCatalogHardTTLMs
					if !prevValid || isAuthErr {
						delete(o.modelCatalogs, cacheKey)
					} else {
						fallback := prev.catalog.Clone()
						fallback.Delete("error")
						fallback.Set("refreshError", str(catalog, "error"))
						result = fallback
					}
				} else {
					o.modelCatalogs[cacheKey] = catalogEntry{at: nowMs(), catalog: catalog}
				}
				o.saveModelCatalogsLocked()
			}
			if o.modelCatalogInflight[cacheKey] == run {
				delete(o.modelCatalogInflight, cacheKey)
			}
			o.mu.Unlock()
			run.Resolve(result)
		}
		return run, startBg
	}

	o.mu.Lock()
	if c, ok := o.modelCatalogs[cacheKey]; ok && !refresh {
		age := nowMs() - c.at
		if age < modelCatalogTTLMs {
			cat := c.catalog
			o.mu.Unlock()
			return util.ResolvedFuture(cat)
		}
		if age < modelCatalogHardTTLMs {
			cat := c.catalog
			_, startBg := startDiscoverLocked()
			o.mu.Unlock()
			if startBg != nil {
				go startBg()
			}
			return util.ResolvedFuture(cat)
		}
	}
	run, startBg := startDiscoverLocked()
	o.mu.Unlock()
	if startBg != nil {
		go startBg()
	}
	return run
}

// gatewayCatalog = gatewayCatalog。
func (o *Orchestrator) gatewayCatalog(backend string) *util.Obj {
	g := o.d.Gateway
	var def *string
	models := []any{}
	if g != nil {
		for _, m := range g.Models() {
			x := util.NewObj("id", m.Ref, "label", m.Provider+" / "+m.Label, "reasoning", false, "efforts", []any{})
			// 思考深度：网关按模型能力给的档位（与 Nomi 对话同一份；off 不给选），由网关写进请求
			if th := o.thirdPartyThinking(m.Ref); th != nil {
				lv := make([]any, len(th.Levels))
				for i, l := range th.Levels {
					lv[i] = l
				}
				x.Set("reasoning", true).Set("efforts", lv).Set("defaultEffort", th.Default)
			}
			if m.Vision != nil {
				x.Set("vision", *m.Vision)
			}
			models = append(models, x)
		}
		def = o.defaultThirdPartyModel(backend)
	}
	var dm any
	if def != nil && *def != "" {
		for _, x := range models {
			if x.(*util.Obj).Get("id") == *def {
				dm = x
				break
			}
		}
	}
	return util.NewObj("backend", backend, "models", models, "defaultModel", dm,
		"provider", util.NewObj("id", gatewayScope, "name", i18n.T("electron.common.third-party-models")))
}

// visionOf = visionOf（nil = null）。
func (o *Orchestrator) visionOf(tab *util.Obj) *util.Obj {
	backend := str(tab, "backend")
	if backend == "nomi" {
		return nil
	}
	own := trimOrNil(tab.Get("modelOverride"))
	if o.sourceOf(tab) == "thirdParty" {
		ref := own
		if ref == nil && o.d.Gateway != nil {
			ref = o.defaultThirdPartyModel(backend)
		}
		if ref == nil || *ref == "" || o.d.Gateway == nil {
			return nil
		}
		for _, m := range o.d.Gateway.Models() {
			if m.Ref == *ref {
				if m.Vision == nil {
					return nil
				}
				return util.NewObj("model", m.Provider+" / "+m.Label, "vision", *m.Vision)
			}
		}
		return nil
	}
	cat := o.cachedCatalog(backend)
	var m *util.Obj
	if own != nil {
		ms, _ := cat.Get("models").([]any)
		for _, x := range ms {
			if xo, _ := x.(*util.Obj); xo != nil && xo.Get("id") == *own {
				m = xo
				break
			}
		}
	} else {
		m, _ = cat.Get("defaultModel").(*util.Obj)
	}
	if m == nil || !m.Has("vision") {
		return nil
	}
	label := m.Get("label")
	if label == nil {
		label = m.Get("id")
	}
	return util.NewObj("model", label, "vision", m.Get("vision"))
}

func (o *Orchestrator) buildTurnModelResolver(tab *util.Obj, cat *util.Obj) func(events []*util.Obj, usage *util.Obj) any {
	if str(tab, "backend") == "nomi" {
		return func([]*util.Obj, *util.Obj) any { return nil }
	}
	picked := o.effectiveOverridesLocked(tab).model
	if o.sourceOf(tab) == "thirdParty" {
		return func([]*util.Obj, *util.Obj) any { return anyOf(picked) }
	}
	fallback := anyOf(picked)
	if fallback == nil {
		if dm, _ := cat.Get("defaultModel").(*util.Obj); dm != nil {
			fallback = dm.Get("id")
		}
	}
	return func(events []*util.Obj, u *util.Obj) any {
		if m := u.Get("model"); m != nil {
			return m
		}
		if r := reportedModel(events); r != "" {
			return r
		}
		return fallback
	}
}

func (o *Orchestrator) turnModelResolverLocked(tab *util.Obj) func(events []*util.Obj, usage *util.Obj) any {
	return o.buildTurnModelResolver(tab, o.cachedCatalogLocked(str(tab, "backend")))
}

// turnModelResolver = turnModelResolver。
func (o *Orchestrator) turnModelResolver(tab *util.Obj) func(events []*util.Obj, usage *util.Obj) any {
	var cat *util.Obj
	if tab != nil && str(tab, "backend") != "nomi" && o.sourceOf(tab) != "thirdParty" {
		cat = o.cachedCatalog(str(tab, "backend"))
	}
	return o.buildTurnModelResolver(tab, cat)
}

// InvalidateModelCatalog 清空指定底座的模型目录缓存并推进世代号。
func (o *Orchestrator) InvalidateModelCatalog(backend string) {
	o.mu.Lock()
	delete(o.modelCatalogs, backend)
	delete(o.modelCatalogs, backend+":local")
	o.modelCatalogGen[backend] = o.modelCatalogGen[backend] + 1
	o.modelCatalogGen[backend+":local"] = o.modelCatalogGen[backend+":local"] + 1
	o.saveModelCatalogsLocked()
	o.mu.Unlock()
}

func (o *Orchestrator) cachedCatalogLocked(backend string) *util.Obj {
	if c, ok := o.modelCatalogs[backend]; ok {
		return c.catalog
	}
	return nil
}

// cachedCatalog：nil = null。
func (o *Orchestrator) cachedCatalog(backend string) *util.Obj {
	o.mu.Lock()
	cat := o.cachedCatalogLocked(backend)
	o.mu.Unlock()
	return cat
}

func (o *Orchestrator) cachedCatalogForLocked(backend string, scope *string) *util.Obj {
	if scope != nil && *scope == "local" {
		if c, ok := o.modelCatalogs[backend+":local"]; ok {
			return c.catalog
		}
	}
	return o.cachedCatalogLocked(backend)
}

func (o *Orchestrator) cachedCatalogFor(backend string, scope *string) *util.Obj {
	o.mu.Lock()
	cat := o.cachedCatalogForLocked(backend, scope)
	o.mu.Unlock()
	return cat
}

// PeekModelCatalog 非阻塞读取已缓存的 CLI 模型目录（或 thirdParty 网关目录），绝不启动子进程探测。
func (o *Orchestrator) PeekModelCatalog(backend, source string) *util.Obj {
	if !isBuiltin(backend) {
		return nil
	}
	if source == "thirdParty" {
		return o.gatewayCatalog(backend)
	}
	var scope *string
	if source != "" {
		s := source
		scope = &s
	}
	return o.cachedCatalogFor(backend, scope)
}

// CachedModelIDs 返回已缓存的官方/本机模型 ID 列表；缓存尚未预热且 CLI 已安装时触发一次异步后台拉取。
func (o *Orchestrator) CachedModelIDs(backend, source string) []string {
	var scope *string
	if source != "" {
		s := source
		scope = &s
	}
	cat := o.cachedCatalogFor(backend, scope)
	if cat == nil {
		if source != "thirdParty" && cli.SupportsModelOverride(backend) {
			if bins, _ := o.State().Get("bins").(*util.Obj); bins != nil && truthy(bins.Get(backend)) {
				_ = o.ModelCatalogFor(backend, false, source)
			}
		}
		return nil
	}
	raw, _ := cat.Get("models").([]any)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(*util.Obj); ok && m != nil {
			if id := str(m, "id"); id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

func modelCatalogCacheKey(backend, source string) string {
	if source == "local" && isAccountBackend(backend) {
		return backend + ":local"
	}
	return backend
}

// PrewarmModelCatalogs 在后台静默预热已安装且已登录 CLI 的模型目录缓存。
func (o *Orchestrator) PrewarmModelCatalogs() {
	for _, backend := range builtin.Ordered {
		if !cli.SupportsModelOverride(backend) {
			continue
		}
		if ResolveEffectiveHarnessBin(backend) == "" {
			continue
		}
		var sources []string
		switch {
		case builtin.LocalOnly(backend):
			if o.hasDetectedLocalLogin(backend) {
				sources = []string{"local"}
			}
		case isAccountBackend(backend):
			if o.hasLocalLogin(backend) {
				sources = append(sources, "local")
			}
			if cli.LauncherManagesLogin(backend) || o.d.Accounts == nil || o.hasSignedInOfficialAccount(backend) {
				sources = append(sources, "")
			}
		}
		for _, src := range sources {
			key := modelCatalogCacheKey(backend, src)
			o.mu.Lock()
			entry, ok := o.modelCatalogs[key]
			fresh := ok && nowMs()-entry.at < modelCatalogTTLMs
			o.mu.Unlock()
			if !fresh {
				_ = o.ModelCatalogFor(backend, false, src)
			}
		}
	}
}
