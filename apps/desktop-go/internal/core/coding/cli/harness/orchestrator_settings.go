package harness

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// brandAppName = brand.appName（packages/types/src/brand.ts）。
const brandAppName = "Nomi"

// SetPermissionDefaults = setPermissionDefaults(o)：nil 字段保持原值。
func (o *Orchestrator) SetPermissionDefaults(p PermissionDefaultsPatch) *util.Obj {
	sbxStatus := o.SandboxStatus()
	var eff changedEffect
	var list *util.Obj
	func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if p.DefaultPermissionMode != nil {
			dpm := *p.DefaultPermissionMode
			if !cli.IsPermissionMode(dpm) {
				throw(i18n.T("electron.common.unknown-permission-mode"))
			}
			if dpm == "bypass" {
				throw(i18n.T("electron.common.full-access-can-t-be-the-default-mode"))
			}
			o.defaultPermMode = dpm
			for _, k := range o.lastSettings.Keys() {
				if st := o.lastSettings.Get(k); st != nil {
					st.PermissionMode = ""
				}
			}
		}
		if p.CodexNetwork != nil {
			o.codexNetwork = *p.CodexNetwork
		}
		if p.AutoApprove != nil {
			o.autoApprove = *p.AutoApprove
		}
		if p.AiReview != nil {
			o.aiReviewOff = !*p.AiReview
		}
		if p.NomiAutoApprove != nil {
			v := *p.NomiAutoApprove
			o.nomiAutoApprove = &v
		}
		eff = o.prepareChangedLocked(sbxStatus)
		list = o.listTabsLocked(sbxStatus)
	}()
	o.flushChanged(eff)
	return list
}

// restoredModeLocked：raw 为 util.Undefined 表示字段缺失（须持 o.mu 调用）。
func (o *Orchestrator) restoredModeLocked(backend string, raw any) string {
	var mode string
	switch {
	case cli.IsPermissionMode(raw) && raw != "bypass":
		mode = raw.(string)
	case raw == util.Undefined && backend == "claude":
		mode = "manual"
	case backend == "nomi":
		mode = o.defaultPermMode
	default:
		mode = o.newTabModeLocked()
		if builtin.InteractiveOnly(backend) && mode == "bypass" {
			mode = "auto"
		}
	}
	m, _ := cli.EffectiveMode(backend, mode)
	return m
}

type pickedOverride struct {
	model  any // string | nil
	effort any // string | nil
}

func pickOverride(m, e any) *pickedOverride {
	model := ""
	if s, ok := m.(string); ok {
		model = util.JSTrim(s)
	}
	if model != "" && !clisdk.IsValidModelID(model) {
		return nil
	}
	p := &pickedOverride{}
	if model != "" {
		p.model = model
	}
	if clisdk.IsReasoningEffort(e) {
		p.effort = e
	}
	return p
}

func (o *Orchestrator) restoreOverrides(tab, raw *util.Obj) {
	backend := str(tab, "backend")
	// 能接第三方的 CLI 都保留：第三方来源的模型经网关切换，不靠 CLI 自己的模型参数
	if !cli.SupportsModelOverride(backend) && !builtin.WithThirdParty(backend) {
		tab.Set("modelOverride", nil)
		tab.Set("reasoningEffort", nil)
		tab.Set("modelScope", nil)
		tab.Set("modelByScope", util.Undefined)
		return
	}
	cur := pickOverride(raw.Get("modelOverride"), raw.Get("reasoningEffort"))
	if cur != nil {
		tab.Set("modelOverride", cur.model)
		tab.Set("reasoningEffort", cur.effort)
	} else {
		tab.Set("modelOverride", nil)
		tab.Set("reasoningEffort", nil)
	}
	if s, ok := raw.Get("modelScope").(string); ok && s != "" {
		tab.Set("modelScope", s)
	} else {
		tab.Set("modelScope", nil)
	}
	stash := util.NewObj()
	if mb, ok := raw.Get("modelByScope").(*util.Obj); ok {
		for _, k := range jsObjectKeys(mb) {
			v, _ := mb.Get(k).(*util.Obj)
			if v == nil {
				v = util.NewObj()
			}
			got := pickOverride(v.Get("model"), v.Get("effort"))
			if k != "" && got != nil && (got.model != nil || got.effort != nil) {
				stash.Set(k, util.NewObj("model", got.model, "effort", got.effort))
			}
		}
	} else if arr, ok := raw.Get("modelByScope").([]any); ok {
		// 数组也是 object：Object.entries 给出下标键
		for i, x := range arr {
			v, _ := x.(*util.Obj)
			if v == nil {
				v = util.NewObj()
			}
			got := pickOverride(v.Get("model"), v.Get("effort"))
			if got != nil && (got.model != nil || got.effort != nil) {
				stash.Set(util.FormatNumber(float64(i)), util.NewObj("model", got.model, "effort", got.effort))
			}
		}
	}
	if stash.Len() > 0 {
		tab.Set("modelByScope", stash)
	} else {
		tab.Set("modelByScope", util.Undefined)
	}
}

// jsObjectKeys = Object.keys（整数键先按数值升序，其余按插入序）。
func jsObjectKeys(o *util.Obj) []string { return o.Keys() }

func (o *Orchestrator) restoreLastSettings(raw any) {
	ro, ok := raw.(*util.Obj)
	if !ok {
		return
	}
	for _, backend := range jsObjectKeys(ro) {
		v, ok := ro.Get(backend).(*util.Obj)
		if !isBackend(backend) || backend == "nomi" || !ok {
			continue
		}
		probe := util.NewObj("backend", backend)
		o.restoreOverrides(probe, v)
		s := &lastTabSettings{}
		if pm := v.Get("permissionMode"); cli.IsPermissionMode(pm) && pm != "bypass" {
			m, _ := cli.EffectiveMode(backend, pm.(string))
			s.PermissionMode = m
		}
		if truthy(probe.Get("modelOverride")) {
			s.ModelOverride = jsStr(probe.Get("modelOverride"))
		}
		if truthy(probe.Get("reasoningEffort")) {
			s.ReasoningEffort = jsStr(probe.Get("reasoningEffort"))
		}
		if truthy(probe.Get("modelScope")) {
			s.ModelScope = jsStr(probe.Get("modelScope"))
		}
		if !s.empty() {
			o.lastSettings.Set(backend, s)
		}
	}
}

func (o *Orchestrator) lastSettingsObjLocked() *util.Obj {
	out := util.NewObj()
	for _, k := range o.lastSettings.Keys() {
		if st := o.lastSettings.Get(k); st != nil {
			out.Set(k, st.toObj())
		}
	}
	return out
}

func (o *Orchestrator) usesGrokAcpLocked() bool { return o.d.GrokAcp && !o.live.grokAcpUnavailable }

func (o *Orchestrator) usesGrokAcp() bool {
	o.mu.Lock()
	v := o.usesGrokAcpLocked()
	o.mu.Unlock()
	return v
}

func (o *Orchestrator) rememberSettingsLocked(tab *util.Obj) {
	b := str(tab, "backend")
	if b == "nomi" {
		return
	}
	prev := o.lastSettings.Get(b)
	mode := ""
	if pm := str(tab, "permissionMode"); pm != "bypass" {
		mode = pm
	} else if prev != nil {
		mode = prev.PermissionMode
	}
	s := &lastTabSettings{PermissionMode: mode}
	if v := tab.Get("modelOverride"); truthy(v) {
		s.ModelOverride = jsStr(v)
	}
	if v := tab.Get("reasoningEffort"); truthy(v) {
		s.ReasoningEffort = jsStr(v)
	}
	if v := tab.Get("modelScope"); truthy(v) {
		s.ModelScope = jsStr(v)
	}
	o.lastSettings.Set(b, s)
}
