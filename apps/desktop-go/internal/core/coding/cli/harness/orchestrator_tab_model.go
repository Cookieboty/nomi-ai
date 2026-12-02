package harness

// orchestrator_tab_model.go：标签的模型覆盖、思考深度、长上下文与作用域继承。

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// SetTabModel = setTabModel(id, model, {expectSource})；expectSource "" = undefined。
func (o *Orchestrator) SetTabModel(id, model, expectSource string) *util.Obj {
	name := util.JSTrim(model)
	if name != "" && !clisdk.IsValidModelID(name) {
		throw(i18n.T("electron.common.invalid-model-name"))
	}

	var backend string
	var isGW bool
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		backend = str(tab, "backend")
		if !o.canOverride(tab) {
			throw(i18n.T("electron.common.this-coding-assistant-doesn-t-support-switching-models"))
		}
		if expectSource != "" && expectSource != o.sourceOf(tab) {
			throw(i18n.T("electron.common.this-tab-s-model-source-has-changed-pick"))
		}
		isGW = isGatewayScope(o.scopeOf(tab))
	}()

	var gwModels []ports.GatewayModel
	var defTPModel *string
	if isGW && o.d.Gateway != nil {
		if name != "" {
			gwModels = o.d.Gateway.Models()
			found := false
			for _, m := range gwModels {
				if m.Ref == name {
					found = true
					break
				}
			}
			if !found {
				throw(i18n.T("electron.common.isn-t-among-the-third-party-models-enable", name))
			}
		} else {
			defTPModel = o.defaultThirdPartyModel(backend)
		}
	}

	sbxStatus := o.SandboxStatus()
	var batch effectBatch
	var res *util.Obj
	changed := false

	o.mu.Lock()
	var needThirdPartyEffortCheck bool
	var checkEffort string
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		if expectSource != "" && expectSource != o.sourceOf(tab) {
			throw(i18n.T("electron.common.this-tab-s-model-source-has-changed-pick"))
		}
		scope := o.adoptScopeLocked(tab)
		if e, _ := tab.Get("reasoningEffort").(string); e != "" {
			if isGatewayScope(scope) {
				needThirdPartyEffortCheck = true
				checkEffort = e
			}
		}
	}()
	var clampedEffort string
	if needThirdPartyEffortCheck {
		if name != "" {
			clampedEffort = o.thirdPartyClampEffort(name, checkEffort)
		} else if defTPModel != nil && *defTPModel != "" {
			clampedEffort = o.thirdPartyClampEffort(*defTPModel, checkEffort)
		}
	}
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		scope := o.adoptScopeLocked(tab)
		if name == "" {
			var nextEffort any
			if isGatewayScope(scope) {
				if clampedEffort != "" {
					nextEffort = clampedEffort
				}
			} else if e := clisdk.SanitizeEffort(o.cachedCatalogForLocked(backend, scope), nil, tab.Get("reasoningEffort")); e != "" {
				nextEffort = e
			}
			if truthy(tab.Get("modelOverride")) || !eqStrP(strP(tab, "reasoningEffort"), strPtrOrNil(nextEffort)) {
				tab.Set("modelOverride", nil)
				tab.Set("reasoningEffort", nextEffort)
				o.rememberSettingsLocked(tab)
				var td teardownActions
				o.collectRecycleLiveForOverrideLocked(tab, &td, sbxStatus)
				batch.addTeardown(td)
				o.recordChangedLocked(&batch.changed, sbxStatus)
				changed = true
			}
			res = tab.Clone()
			return
		}
		if tab.Get("modelOverride") != name {
			tab.Set("modelOverride", name)
			tab.Set("modelScope", anyOf(scope))
			if isGatewayScope(scope) {
				// 第三方：选过的档位换了模型按目标模型档位就近保留/钳制，不支持则清空
				if clampedEffort != "" {
					tab.Set("reasoningEffort", clampedEffort)
				} else {
					tab.Set("reasoningEffort", nil)
				}
			} else if e := clisdk.SanitizeEffort(o.cachedCatalogForLocked(backend, scope), &name, tab.Get("reasoningEffort")); e != "" {
				tab.Set("reasoningEffort", e)
			} else {
				tab.Set("reasoningEffort", nil)
			}
			o.rememberSettingsLocked(tab)
			var td teardownActions
			o.collectRecycleLiveForOverrideLocked(tab, &td, sbxStatus)
			batch.addTeardown(td)
			o.recordChangedLocked(&batch.changed, sbxStatus)
			changed = true
		}
		res = tab.Clone()
	}()

	if changed {
		batch.run(o)
	}
	return res
}

// SetTabReasoningEffort = setTabReasoningEffort（effort nil = null）。
func (o *Orchestrator) SetTabReasoningEffort(id string, effort any) *util.Obj {
	sbxStatus := o.SandboxStatus()
	var batch effectBatch
	var res *util.Obj
	var pushSnap *util.Obj
	changed := false

	if effort == nil {
		o.mu.Lock()
		func() {
			defer o.mu.Unlock()
			tab := o.requireTabLocked(id)
			if truthy(tab.Get("reasoningEffort")) {
				tab.Set("reasoningEffort", nil)
				o.rememberSettingsLocked(tab)
				var td teardownActions
				o.collectRecycleLiveForOverrideLocked(tab, &td, sbxStatus)
				batch.addTeardown(td)
				o.recordChangedLocked(&batch.changed, sbxStatus)
				pushSnap = tab.Clone()
				changed = true
			}
			res = tab.Clone()
		}()
		if changed {
			batch.run(o)
			o.pushTabEffort(pushSnap)
		}
		return res
	}

	var backend string
	var tabSnap *util.Obj
	var isGW bool
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		backend = str(tab, "backend")
		if !o.canOverride(tab) {
			throw(i18n.T("electron.common.this-coding-assistant-doesn-t-support-switching-models"))
		}
		scope := o.adoptScopeLocked(tab)
		isGW = isGatewayScope(scope)
		tabSnap = tab.Clone()
	}()

	if isGW {
		// 第三方模型：档位按网关的模型能力（与 Nomi 对话同一份），登记在标签绑定上，由网关写进请求
		e, _ := effort.(string)
		model := o.effectiveOverrides(tabSnap).model
		if model == nil || *model == "" {
			throw(i18n.T("electron.common.this-tab-has-no-third-party-model-yet"))
		}
		th := o.thirdPartyThinking(*model)
		if th == nil {
			throw(i18n.T("electron.common.this-model-doesn-t-support-reasoning-effort"))
		}
		if !o.thirdPartyAllows(*model, e) {
			throw(i18n.T("electron.common.this-model-doesn-t-support-that-reasoning-effort"))
		}
		o.mu.Lock()
		func() {
			defer o.mu.Unlock()
			tab := o.requireTabLocked(id)
			if tab.Get("reasoningEffort") != e {
				tab.Set("reasoningEffort", e)
				o.rememberSettingsLocked(tab)
				o.recordChangedLocked(&batch.changed, sbxStatus)
				pushSnap = tab.Clone()
				changed = true
			}
			res = tab.Clone()
		}()
		if changed {
			batch.run(o)
			o.pushTabEffort(pushSnap)
		}
		return res
	}

	if !clisdk.IsReasoningEffort(effort) {
		throw(i18n.T("electron.common.unknown-reasoning-effort"))
	}
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		scope := o.adoptScopeLocked(tab)
		levels, st := clisdk.EffortsForModel(o.cachedCatalogForLocked(backend, scope), strP(tab, "modelOverride"))
		if st == 1 {
			throw(i18n.T("electron.common.this-model-doesn-t-support-reasoning-effort"))
		}
		if st == 2 {
			ok := false
			for _, l := range levels {
				if l == effort {
					ok = true
				}
			}
			if !ok {
				throw(i18n.T("electron.common.this-model-doesn-t-support-that-reasoning-effort"))
			}
		}
		if tab.Get("reasoningEffort") != effort {
			tab.Set("reasoningEffort", effort)
			o.rememberSettingsLocked(tab)
			var td teardownActions
			o.collectRecycleLiveForOverrideLocked(tab, &td, sbxStatus)
			batch.addTeardown(td)
			o.recordChangedLocked(&batch.changed, sbxStatus)
			changed = true
		}
		res = tab.Clone()
	}()
	if changed {
		batch.run(o)
	}
	return res
}

// SetTabLongContext = setTabLongContext（on nil = null）。
func (o *Orchestrator) SetTabLongContext(id string, on *bool) *util.Obj {
	return o.SetTabLongContextWithTokens(id, on, nil)
}

// SetTabLongContextWithTokens 支持携带精确上下文窗口 tokens（>0 时覆盖或配合 on 生效）。
func (o *Orchestrator) SetTabLongContextWithTokens(id string, on *bool, tokens *float64) *util.Obj {
	var tabSnap *util.Obj
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		if o.sourceOf(tab) != "thirdParty" {
			throw(i18n.T("electron.common.long-context-is-only-for-third-party-models"))
		}
		tabSnap = tab.Clone()
	}()

	model := o.effectiveOverrides(tabSnap).model
	if model == nil || *model == "" {
		throw(i18n.T("electron.common.this-tab-has-no-third-party-model-yet"))
	}

	var validTok *float64
	if tokens != nil && *tokens > 0 {
		v := *tokens
		validTok = &v
	}

	sbxStatus := o.SandboxStatus()
	var eff changedEffect
	var res *util.Obj
	changed := false

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		var next any
		if on != nil || validTok != nil {
			ob := util.NewObj("model", *model)
			if on != nil {
				ob.Set("on", *on)
			} else {
				ob.Set("on", true)
			}
			if validTok != nil {
				ob.Set("tokens", *validTok)
			}
			next = ob
		}
		var curOn any
		var curTok any
		if lc, _ := tab.Get("longContext").(*util.Obj); lc != nil && lc.Get("model") == *model {
			curOn = lc.Get("on")
			curTok = lc.Get("tokens")
		}
		var nextOn any
		var nextTok any
		if ob, ok := next.(*util.Obj); ok {
			nextOn = ob.Get("on")
			nextTok = ob.Get("tokens")
		}
		if curOn == nextOn && curTok == nextTok {
			res = tab.Clone()
			return
		}
		if jsToNumber(tab.Get("background")) > 0 {
			throw(i18n.T("electron.common.background-tasks-are-still-running-switch-long"))
		}
		tab.Set("longContext", next)
		eff = o.prepareChangedLocked(sbxStatus)
		changed = true
		res = tab.Clone()
	}()
	if changed {
		o.flushChanged(eff)
	}
	return res
}

// longContextOf：nil = undefined。
func (o *Orchestrator) longContextOf(tab *util.Obj, model string) *bool {
	if lc, _ := tab.Get("longContext").(*util.Obj); lc != nil && lc.Get("model") == model {
		if b, ok := lc.Get("on").(bool); ok {
			return &b
		}
	}
	return nil
}

// contextTokensOf：读取标签上针对当前模型的精确上下文窗口（>0 时有效）。
func (o *Orchestrator) contextTokensOf(tab *util.Obj, model string) *float64 {
	if lc, _ := tab.Get("longContext").(*util.Obj); lc != nil && lc.Get("model") == model {
		if t, ok := lc.Get("tokens").(float64); ok && t > 0 {
			return &t
		}
	}
	return nil
}

// collectRecycleLiveForOverrideLocked：须持 o.mu。
func (o *Orchestrator) collectRecycleLiveForOverrideLocked(tab *util.Obj, td *teardownActions, sbxStatus string) {
	if str(tab, "backend") != "claude" {
		return
	}
	id := str(tab, "id")
	live := o.live.claude[id]
	if live != nil && eqStrP(live.reasoningEffort, o.effectiveOverridesLocked(tab).effort) {
		return
	}
	if live != nil && live.turn == nil && !claudeBackgroundActive(live) {
		o.collectTeardownClaudeLiveLocked(id, td, sbxStatus)
	}
}

// sourceOf = sourceOf。
func (o *Orchestrator) sourceOf(tab *util.Obj) string {
	b := str(tab, "backend")
	if builtin.LocalOnly(b) {
		return "local"
	}
	if isBuiltin(b) && tab.Get("source") == "thirdParty" && o.d.Gateway != nil {
		return "thirdParty"
	}
	if isAccountBackend(b) && tab.Get("source") == "local" {
		return "local"
	}
	return "official"
}

// scopeOf：nil = null。
func (o *Orchestrator) scopeOf(tab *util.Obj) *string {
	switch o.sourceOf(tab) {
	case "thirdParty":
		return sp(gatewayScope)
	case "local":
		return sp("local")
	}
	return nil
}

// canOverride = canOverride。
func (o *Orchestrator) canOverride(tab *util.Obj) bool {
	b := str(tab, "backend")
	if b == "nomi" {
		return false
	}
	return o.sourceOf(tab) == "thirdParty" || cli.SupportsModelOverride(b)
}

// adoptScopeLocked = adoptScope（须持 o.mu；nil = null）。
func (o *Orchestrator) adoptScopeLocked(tab *util.Obj) *string {
	scope := o.scopeOf(tab)
	had := strP(tab, "modelScope")
	if eqStrP(had, scope) {
		return scope
	}
	key := func(s *string) string {
		if s == nil {
			return "official"
		}
		return *s
	}
	stash := util.NewObj()
	if mb, _ := tab.Get("modelByScope").(*util.Obj); mb != nil {
		stash = mb.Clone()
	}
	if truthy(tab.Get("modelOverride")) || truthy(tab.Get("reasoningEffort")) {
		stash.Set(key(had), util.NewObj("model", tab.Get("modelOverride"), "effort", tab.Get("reasoningEffort")))
	} else {
		stash.Delete(key(had))
	}
	next, _ := stash.Get(key(scope)).(*util.Obj)
	stash.Delete(key(scope))
	tab.Set("modelOverride", next.Get("model"))
	// 各来源的档位各自存放：回到哪个来源就恢复它自己的（第三方的档位发请求前还会按模型能力再收一次）
	tab.Set("reasoningEffort", next.Get("effort"))
	tab.Set("modelScope", anyOf(scope))
	if stash.Len() > 0 {
		tab.Set("modelByScope", stash)
	} else {
		tab.Set("modelByScope", util.Undefined)
	}
	return scope
}

func (o *Orchestrator) adoptScopesLocked(backend string) bool {
	moved := false
	for _, k := range o.tabs.Keys() {
		tab := o.tabLocked(k)
		if str(tab, "backend") != backend || eqStrP(strP(tab, "modelScope"), o.scopeOf(tab)) {
			continue
		}
		o.adoptScopeLocked(tab)
		moved = true
	}
	return moved
}

// adoptScopes = adoptScopes。
func (o *Orchestrator) adoptScopes(backend string) {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	moved := o.adoptScopesLocked(backend)
	var eff changedEffect
	if moved {
		eff = o.prepareChangedLocked(sbxStatus)
	}
	o.mu.Unlock()
	if moved {
		o.flushChanged(eff)
	}
}

// sessionRef：nil = null。
func (o *Orchestrator) sessionRef(tab *util.Obj) *string {
	ref := strP(tab, "lastServedRef")
	if ref == nil || *ref == "" || o.d.Gateway == nil {
		return nil
	}
	for _, m := range o.d.Gateway.Models() {
		if m.Ref == *ref {
			return ref
		}
	}
	return nil
}

func (o *Orchestrator) effectiveOverridesLocked(tab *util.Obj) overrides {
	return o.effectiveOverrides(tab)
}

// effectiveOverrides = effectiveOverrides。
func (o *Orchestrator) effectiveOverrides(tab *util.Obj) overrides {
	scope := o.scopeOf(tab)
	ms := strP(tab, "modelScope")
	if isGatewayScope(scope) {
		var own *string
		if eqStrP(ms, scope) {
			own = trimOrNil(tab.Get("modelOverride"))
		}
		if own == nil {
			own = o.sessionRef(tab)
		}
		if own == nil {
			own = o.defaultThirdPartyModel(str(tab, "backend"))
		}
		var stored *string
		if eqStrP(ms, scope) {
			stored = strP(tab, "reasoningEffort")
		}
		return overrides{model: own, bindEffort: o.thirdPartyLevel(str(tab, "backend"), own, stored)}
	}
	if !eqStrP(ms, scope) {
		return overrides{}
	}
	return overrides{model: trimOrNil(tab.Get("modelOverride")), effort: strP(tab, "reasoningEffort")}
}

// thirdPartyThinking：网关里这个第三方模型可调的思考深度（与 Nomi 对话同一份能力表）；nil = 不能调。
// 「不思考」（off / none）和 Nomi 对话一样不给用户选，这里一并去掉；剩下少于两档也当作不能调。
func (o *Orchestrator) thirdPartyThinking(ref string) *ports.GatewayThinking {
	if o.d.Gateway == nil || ref == "" {
		return nil
	}
	for _, m := range o.d.Gateway.Models() {
		if m.Ref != ref || m.Thinking == nil {
			continue
		}
		levels := make([]string, 0, len(m.Thinking.Levels))
		for _, l := range m.Thinking.Levels {
			if l != "off" && l != "none" {
				levels = append(levels, l)
			}
		}
		if len(levels) < 2 {
			return nil
		}
		def := models.DefaultLevelFor(levels)
		return &ports.GatewayThinking{Levels: levels, Default: def}
	}
	return nil
}

// thirdPartyClampEffort：将已选档位按目标第三方模型的可选档位就近钳制，不支持返回空串
func (o *Orchestrator) thirdPartyClampEffort(ref, level string) string {
	th := o.thirdPartyThinking(ref)
	if th == nil || level == "" {
		return ""
	}
	return models.ClampLevel(level, th.Levels)
}

func strPtrOrNil(v any) *string {
	s, ok := v.(string)
	if !ok || s == "" {
		return nil
	}
	return &s
}

// thirdPartyAllows：这个档位在第三方模型的可选档位里
func (o *Orchestrator) thirdPartyAllows(ref, level string) bool {
	th := o.thirdPartyThinking(ref)
	return th != nil && level != "" && containsString(th.Levels, level)
}

// isNativeThirdPartyModel：这个第三方模型天然属于当前 CLI 家族（Claude 跑 Claude、Codex 跑 GPT/Codex 等）。
// 同协议原生组合在用户未显式设置思考档位时保持透传，不强插默认网关绑定。
func (o *Orchestrator) isNativeThirdPartyModel(backend, ref string) bool {
	if backend == "" || ref == "" {
		return false
	}
	if o.d.Gateway != nil {
		for _, m := range o.d.Gateway.Models() {
			if m.Ref == ref && m.NativeClient != "" {
				return m.NativeClient == backend
			}
		}
	}
	return models.NativeClientOf(ref, nil) == backend
}

// thirdPartyLevel：第三方标签这一轮发出的档位 = 选过并按模型能力钳制后的档位；未选时同协议原生模型返回 nil（透传 CLI 默认），
// 跨家族模型返回模型默认档；模型不能调 = nil。
func (o *Orchestrator) thirdPartyLevel(backend string, model, stored *string) *string {
	if model == nil || *model == "" {
		return nil
	}
	th := o.thirdPartyThinking(*model)
	if th == nil {
		return nil
	}
	if stored != nil && *stored != "" {
		if clamped := models.ClampLevel(*stored, th.Levels); clamped != "" {
			return &clamped
		}
	}
	if o.isNativeThirdPartyModel(backend, *model) {
		return nil
	}
	v := th.Default
	return &v
}

// pushTabEffort：第三方标签改了档位，立刻更新网关里的标签绑定（下一个请求就生效，不重启 CLI）
func (o *Orchestrator) pushTabEffort(tab *util.Obj) {
	if !o.needsTabBinding(tab) {
		return
	}
	id := str(tab, "id")
	o.mu.Lock()
	has := o.tabBindings[id] != nil
	o.mu.Unlock()
	if !has {
		return
	}
	f := o.syncTabBinding(tab)
	go func() {
		if _, err := f.Wait(); err != nil {
			o.d.Logger.Warn("harness tab effort sync failed", err)
		}
	}()
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
