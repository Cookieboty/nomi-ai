package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/accounts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	gwmedia "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/media"
	gwmodels "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models"
	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type mainchatModelView interface {
	ConfigFor(id, backend string) mainchat.RuntimeConfig
	UpdateMeta(id string, patch mainchat.ManagedMetaPatch) error
}

var autoOrchestratorModelRe = regexp.MustCompile(`(?i)(?:^|[-_/])orchestrator(?:$|[-_/])|^auto$`)

func isAutoOrchestratorModel(modelID string) bool {
	return autoOrchestratorModelRe.MatchString(strings.TrimSpace(modelID))
}

// SetModelsAndQuota 注入统一网关、配额服务与多账号服务，使手机控制面可查询/切换模型、思考深度与订阅额度。
func (m *mobilecpSessionSource) SetModelsAndQuota(
	gatewaySvc *gwstore.Service,
	usageFn func() *usage.UsageService,
	accountsFn func() *accounts.AccountService,
) {
	m.gatewaySvc = gatewaySvc
	m.usageSvc = usageFn
	m.accountsSvc = accountsFn
}

func isGatewayImageModel(id string) bool {
	return gwmedia.IsImageModelID(id)
}

func filterActiveEfforts(levels []string) []string {
	out := make([]string, 0, len(levels))
	for _, l := range levels {
		trimmed := strings.TrimSpace(l)
		lower := strings.ToLower(trimmed)
		if trimmed == "" || lower == "off" || lower == "none" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func normalizeDisplayedEffort(effort string) string {
	trimmed := strings.TrimSpace(effort)
	lower := strings.ToLower(trimmed)
	if trimmed == "" || lower == "off" || lower == "none" {
		return ""
	}
	return trimmed
}

func defaultLevelForEfforts(levels []string) string {
	active := filterActiveEfforts(levels)
	if len(active) == 0 {
		return ""
	}
	if len(active) == 1 {
		return active[0]
	}
	return active[len(active)-2]
}

func clampEffortToSupported(want string, supported []string, defaultEffort string) string {
	want = normalizeDisplayedEffort(want)
	if len(supported) == 0 {
		return ""
	}
	if want != "" {
		if clamped := gwmodels.ClampLevel(want, supported); clamped != "" {
			return clamped
		}
		rawAny := make([]any, len(supported))
		for i, s := range supported {
			rawAny[i] = s
		}
		if clamped := clisdk.ClampEffort(rawAny, want); clamped != "" {
			return clamped
		}
	}
	if def := normalizeDisplayedEffort(defaultEffort); def != "" {
		for _, s := range supported {
			if s == def {
				return s
			}
		}
	}
	return defaultLevelForEfforts(supported)
}

func isExplicitFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func (m *mobilecpSessionSource) gatewayModelOptions() (models []mobilecp.ModelOptionView, defaultRef string) {
	return m.gatewayModelOptionsFiltered(false)
}

func (m *mobilecpSessionSource) gatewayModelOptionsFiltered(codingOnly bool) (models []mobilecp.ModelOptionView, defaultRef string) {
	if m.gatewaySvc == nil {
		return nil, ""
	}
	state := m.gatewaySvc.State()
	if state == nil {
		return nil, ""
	}
	var envFirstRef string
	provs, _ := state.Get("providers").([]any)
	for _, rawP := range provs {
		p, _ := rawP.(*util.Obj)
		if p == nil || isExplicitFalse(p.Get("enabled")) {
			continue
		}
		pid := strings.TrimSpace(util.Str(p.Get("id")))
		pName := strings.TrimSpace(util.Str(p.Get("name")))
		if pName == "" {
			pName = pid
		}
		ms, _ := p.Get("models").([]any)
		for _, rawM := range ms {
			mo, _ := rawM.(*util.Obj)
			if mo == nil || isExplicitFalse(mo.Get("enabled")) {
				continue
			}
			mid := strings.TrimSpace(util.Str(mo.Get("id")))
			if mid == "" || isGatewayImageModel(mid) {
				continue
			}
			if codingOnly {
				if isExplicitFalse(mo.Get("toolCalling")) {
					continue
				}
				if !util.Truthy(mo.Get("toolCalling")) && gwmodels.IsNonChatModel(mid) {
					continue
				}
			}
			ref := pid + "/" + mid
			if envFirstRef == "" && strings.HasPrefix(pid, "env-") {
				envFirstRef = ref
			}
			label := strings.TrimSpace(util.Str(mo.Get("label")))
			if label == "" {
				label = mid
			}
			var vision bool
			var efforts []string
			var defaultEffort string
			if eff, _ := mo.Get("effective").(*util.Obj); eff != nil {
				vision = util.Truthy(eff.Get("vision"))
				if th, _ := eff.Get("thinking").(*util.Obj); th != nil {
					if lv, ok := th.Get("levels").([]any); ok {
						rawLv := make([]string, 0, len(lv))
						for _, x := range lv {
							rawLv = append(rawLv, util.Str(x))
						}
						active := filterActiveEfforts(rawLv)
						if len(active) >= 2 {
							efforts = active
							defaultEffort = normalizeDisplayedEffort(util.Str(th.Get("default")))
							if defaultEffort == "" {
								defaultEffort = defaultLevelForEfforts(active)
							}
						}
					}
				}
			} else {
				vision = util.Truthy(mo.Get("vision"))
			}
			models = append(models, mobilecp.ModelOptionView{
				ID:            ref,
				Label:         label,
				ProviderID:    pid,
				ProviderName:  pName,
				Reasoning:     len(efforts) >= 2,
				Efforts:       efforts,
				DefaultEffort: defaultEffort,
				Vision:        vision,
			})
		}
	}
	if cs, _ := state.Get("clients").(*util.Obj); cs != nil {
		if nomi, _ := cs.Get("nomi").(*util.Obj); nomi != nil {
			if ms, _ := nomi.Get("models").(*util.Obj); ms != nil {
				defaultRef = strings.TrimSpace(util.Str(ms.Get("main")))
			}
		}
	}
	if defaultRef == "" {
		defaultRef = envFirstRef
	}
	return models, defaultRef
}

func (m *mobilecpSessionSource) resolveGatewayModelLabel(ref string) string {
	if ref == "" || ref == "chat-route" || m.gatewaySvc == nil {
		return ""
	}
	opts, _ := m.gatewayModelOptions()
	for _, opt := range opts {
		if opt.ID == ref {
			return opt.Label
		}
	}
	if _, mid, ok := strings.Cut(ref, "/"); ok && mid != "" {
		return mid
	}
	return ref
}

func (m *mobilecpSessionSource) availableSourcesForBackend(backend string) []string {
	if backend == "" || backend == "api" || backend == "nomi" {
		return nil
	}
	var out []string
	if builtin.LocalOnly(backend) || builtin.Capability(backend, "localAuth") {
		out = append(out, "local")
	} else if builtin.WithAccounts(backend) {
		out = append(out, "official")
		if cli.DetectLocalLogin(backend, "") {
			out = append(out, "local")
		}
	}
	if builtin.WithThirdParty(backend) {
		out = append(out, "thirdParty")
	}
	return out
}

func (m *mobilecpSessionSource) defaultSourceForBackend(backend string) string {
	if backend == "" || backend == "api" || backend == "nomi" {
		return ""
	}
	if builtin.LocalOnly(backend) || builtin.Capability(backend, "localAuth") {
		return "local"
	}
	if builtin.WithAccounts(backend) {
		if m.accountsSvc != nil {
			if svc := m.accountsSvc(); svc != nil {
				if list, err := svc.List(backend); err == nil && len(list) > 0 {
					return "official"
				}
			}
		}
		if cli.DetectLocalLogin(backend, "") {
			return "local"
		}
		if builtin.WithThirdParty(backend) {
			return "thirdParty"
		}
		return "official"
	}
	if builtin.WithThirdParty(backend) {
		return "thirdParty"
	}
	return "local"
}

func parseCLIModelCatalogObj(backend, source string, obj *util.Obj) (models []mobilecp.ModelOptionView, defaultModelID string, catErr string) {
	if obj == nil {
		return nil, "", ""
	}
	if e := strings.TrimSpace(util.Str(obj.Get("error"))); e != "" {
		catErr = e
	}
	noOfficialEffort := source != "thirdParty" && (backend == "gemini" || backend == "dsh" || backend == "kimi" || backend == "minimax")
	if dm, _ := obj.Get("defaultModel").(*util.Obj); dm != nil {
		defaultModelID = strings.TrimSpace(util.Str(dm.Get("id")))
	}
	rawModels, _ := obj.Get("models").([]any)
	models = make([]mobilecp.ModelOptionView, 0, len(rawModels))
	for _, x := range rawModels {
		mo, _ := x.(*util.Obj)
		if mo == nil {
			continue
		}
		id := strings.TrimSpace(util.Str(mo.Get("id")))
		if id == "" {
			continue
		}
		label := strings.TrimSpace(util.Str(mo.Get("label")))
		if label == "" {
			label = id
		}
		var efforts []string
		var defaultEffort string
		lockedAuto := source != "thirdParty" && isAutoOrchestratorModel(id)
		if !noOfficialEffort && !lockedAuto {
			if lv, ok := mo.Get("efforts").([]any); ok {
				rawLv := make([]string, 0, len(lv))
				for _, e := range lv {
					rawLv = append(rawLv, util.Str(e))
				}
				active := filterActiveEfforts(rawLv)
				minLevels := 1
				if source == "thirdParty" {
					minLevels = 2
				}
				if len(active) >= minLevels {
					efforts = active
					defaultEffort = normalizeDisplayedEffort(util.Str(mo.Get("defaultEffort")))
					if defaultEffort == "" {
						defaultEffort = defaultLevelForEfforts(active)
					}
				}
			}
		}
		var pID, pName string
		if source == "thirdParty" {
			if pid, mid, ok := strings.Cut(id, "/"); ok {
				pID = pid
				if slashName, rest, ok2 := strings.Cut(label, " / "); ok2 {
					pName = slashName
					label = rest
				} else if label == id && mid != "" {
					label = mid
				}
			}
		}
		models = append(models, mobilecp.ModelOptionView{
			ID:            id,
			Label:         label,
			ProviderID:    pID,
			ProviderName:  pName,
			Description:   strings.TrimSpace(util.Str(mo.Get("description"))),
			Reasoning:     len(efforts) > 0 && !lockedAuto,
			Efforts:       efforts,
			DefaultEffort: defaultEffort,
			Vision:        util.Truthy(mo.Get("vision")),
			LockedAuto:    lockedAuto,
		})
	}
	return models, defaultModelID, catErr
}

func (m *mobilecpSessionSource) cliModelOptions(backend, source string, refresh bool) (models []mobilecp.ModelOptionView, defaultModelID string, catErr string) {
	if source == "thirdParty" && m.gatewaySvc != nil {
		gwModels, _ := m.gatewayModelOptionsFiltered(true)
		gwMap := make(map[string]mobilecp.ModelOptionView, len(gwModels))
		for _, gm := range gwModels {
			gwMap[gm.ID] = gm
		}
		orch := m.orchestrator()
		if orch != nil {
			obj, callErr := catchErr(func() *util.Obj {
				fut := orch.ModelCatalogFor(backend, refresh, source)
				if fut == nil {
					return nil
				}
				res, err := fut.Wait()
				if err != nil {
					return nil
				}
				return res
			})
			if callErr == nil && obj != nil {
				parsedModels, parsedDefault, parsedErr := parseCLIModelCatalogObj(backend, source, obj)
				if len(parsedModels) > 0 {
					for i := range parsedModels {
						if gm, ok := gwMap[parsedModels[i].ID]; ok {
							if parsedModels[i].ProviderID == "" {
								parsedModels[i].ProviderID = gm.ProviderID
							}
							if parsedModels[i].ProviderName == "" {
								parsedModels[i].ProviderName = gm.ProviderName
							}
							if parsedModels[i].Label == parsedModels[i].ID && gm.Label != "" {
								parsedModels[i].Label = gm.Label
							}
						}
					}
					return parsedModels, parsedDefault, parsedErr
				}
			}
		}
		defID := ""
		if st := m.gatewaySvc.EffectiveClientModels(backend, ""); st != nil {
			defID = strings.TrimSpace(util.Str(st.Get("main")))
		}
		return gwModels, defID, ""
	}
	orch := m.orchestrator()
	if orch == nil {
		return nil, "", ""
	}
	if source == "" {
		source = m.defaultSourceForBackend(backend)
	}
	obj, callErr := catchErr(func() *util.Obj {
		fut := orch.ModelCatalogFor(backend, refresh, source)
		if fut == nil {
			return nil
		}
		res, err := fut.Wait()
		if err != nil {
			catErr = err.Error()
			return nil
		}
		return res
	})
	if callErr != nil {
		return nil, "", callErr.Error()
	}
	parsedModels, parsedDefault, parsedErr := parseCLIModelCatalogObj(backend, source, obj)
	if catErr == "" {
		catErr = parsedErr
	}
	return parsedModels, parsedDefault, catErr
}

func (m *mobilecpSessionSource) lookupCachedCLIMeta(backend, source, modelID string) (label string, efforts []string, defEffort string, lockedAuto bool) {
	if modelID == "" {
		return "", nil, "", false
	}
	orch := m.orchestrator()
	if orch != nil {
		if source == "" {
			source = m.defaultSourceForBackend(backend)
		}
		var obj *util.Obj
		_ = callOrchSafe(func() {
			obj = orch.PeekModelCatalog(backend, source)
		})
		models, _, _ := parseCLIModelCatalogObj(backend, source, obj)
		for _, opt := range models {
			if opt.ID == modelID {
				return opt.Label, opt.Efforts, opt.DefaultEffort, opt.LockedAuto
			}
		}
	}
	return modelID, nil, "", isAutoOrchestratorModel(modelID)
}

func (m *mobilecpSessionSource) summarizeConvModel(meta convMetaInfo, rt *cr.SessionState) (model, label, effort string) {
	backend := ""
	if rt != nil && rt.Backend != "" {
		backend = rt.Backend
	} else {
		backend = meta.Backend
	}
	if backend == "" || backend == "nomi" {
		backend = "api"
	}
	if rt != nil {
		model = strings.TrimSpace(rt.Model)
		effort = normalizeDisplayedEffort(rt.Effort)
	}
	if model == "chat-route" || model == "cli-default" {
		model = ""
	}
	if model == "" {
		model = strings.TrimSpace(meta.ModelOverride)
	}
	if effort == "" {
		effort = normalizeDisplayedEffort(meta.ReasoningEffort)
	}
	if backend == "api" {
		opts, defRef := m.gatewayModelOptions()
		if model == "" {
			model = defRef
		}
		for _, o := range opts {
			if o.ID == model {
				label = o.Label
				if effort == "" {
					effort = o.DefaultEffort
				} else {
					effort = clampEffortToSupported(effort, o.Efforts, o.DefaultEffort)
				}
				break
			}
		}
		if label == "" && model != "" {
			label = m.resolveGatewayModelLabel(model)
		}
		return model, label, effort
	}
	src := ""
	if rt != nil {
		src = rt.Source
	}
	if src == "" {
		src = meta.CliSource
	}
	if src == "" {
		src = m.defaultSourceForBackend(backend)
	}
	if model != "" {
		l, _, _, _ := m.lookupCachedCLIMeta(backend, src, model)
		label = l
	} else {
		label = builtin.DisplayName(backend)
	}
	return model, label, effort
}

func (m *mobilecpSessionSource) summarizeTabModel(tab *util.Obj) (model, label, effort string) {
	if tab == nil {
		return "", "", ""
	}
	backend := strings.TrimSpace(util.Str(tab.Get("backend")))
	source := strings.TrimSpace(util.Str(tab.Get("source")))
	model = strings.TrimSpace(util.Str(tab.Get("modelOverride")))
	if model == "cli-default" {
		model = ""
	}
	effort = normalizeDisplayedEffort(util.Str(tab.Get("reasoningEffort")))
	if model == "" {
		lastRef := strings.TrimSpace(util.Str(tab.Get("lastServedRef")))
		if lastRef != "" {
			model = lastRef
		}
	}
	if model != "" {
		if source == "thirdParty" {
			label = m.resolveGatewayModelLabel(model)
		} else {
			label, _, _, _ = m.lookupCachedCLIMeta(backend, source, model)
		}
	} else if backend != "" {
		label = builtin.DisplayName(backend)
	}
	return model, label, effort
}

func (m *mobilecpSessionSource) accountOptionsForBackend(backend string) []mobilecp.AccountOptionView {
	if m.accountsSvc == nil || !builtin.WithAccounts(backend) {
		return nil
	}
	svc := m.accountsSvc()
	if svc == nil {
		return nil
	}
	raw, err := svc.List(backend)
	if err != nil || len(raw) == 0 {
		return nil
	}
	out := make([]mobilecp.AccountOptionView, 0, len(raw))
	for _, x := range raw {
		o, _ := x.(*util.Obj)
		if o == nil {
			continue
		}
		id := strings.TrimSpace(util.Str(o.Get("id")))
		if id == "" {
			continue
		}
		label := strings.TrimSpace(util.Str(o.Get("label")))
		var email, plan string
		if ident, _ := o.Get("identity").(*util.Obj); ident != nil {
			email = strings.TrimSpace(util.Str(ident.Get("email")))
			plan = strings.TrimSpace(util.Str(ident.Get("plan")))
		}
		if label == "" {
			if email != "" {
				label = email
			} else {
				label = id
			}
		}
		out = append(out, mobilecp.AccountOptionView{
			ID:       id,
			Label:    label,
			Email:    email,
			Plan:     plan,
			Active:   util.Truthy(o.Get("active")),
			LoggedIn: util.Truthy(o.Get("loggedIn")),
		})
	}
	return out
}

func (m *mobilecpSessionSource) ModelCatalog(ctx context.Context, req mobilecp.SessionModelCatalogReq) (mobilecp.SessionModelCatalogResult, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionModelCatalogResult{}, err
	}
	backend := normalizeRequestedBackend(req.Backend)
	source := strings.TrimSpace(req.Source)
	curModel := ""
	curEffort := ""
	curAccountID := ""

	if strings.HasPrefix(req.SessionID, mobilecpConvPrefix) {
		cid := req.SessionID[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionModelCatalogResult{}, mobilecp.ErrSessionNotFound
		}
		if rt, err := m.runtimeState(cid); err == nil {
			if req.Backend == "" && rt.Backend != "" {
				backend = rt.Backend
			}
			if source == "" && (req.Backend == "" || backend == rt.Backend) {
				source = rt.Source
			}
			if req.Backend == "" || backend == rt.Backend {
				curModel = strings.TrimSpace(rt.Model)
				curEffort = normalizeDisplayedEffort(rt.Effort)
				curAccountID = strings.TrimSpace(rt.AccountID)
			}
		} else {
			if req.Backend == "" && meta.Backend != "" && meta.Backend != "nomi" {
				backend = meta.Backend
			}
			if source == "" {
				source = meta.CliSource
			}
			curModel = strings.TrimSpace(meta.ModelOverride)
			curEffort = normalizeDisplayedEffort(meta.ReasoningEffort)
			curAccountID = strings.TrimSpace(meta.AccountID)
		}
		if curModel == "chat-route" || curModel == "cli-default" {
			curModel = ""
		}
		if mv, ok := m.runtimes.(mainchatModelView); ok && backend != "" {
			cfg := mv.ConfigFor(cid, backend)
			if curModel == "" && cfg.Model != "" && cfg.Model != "cli-default" && cfg.Model != "chat-route" {
				curModel = cfg.Model
			}
			if curEffort == "" && cfg.Effort != "" {
				curEffort = normalizeDisplayedEffort(cfg.Effort)
			}
			if source == "" && cfg.Source != "" {
				source = cfg.Source
			}
			if curAccountID == "" && cfg.AccountID != "" {
				curAccountID = cfg.AccountID
			}
		}
	} else if strings.HasPrefix(req.SessionID, mobilecpTabPrefix) {
		tid := req.SessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionModelCatalogResult{}, mobilecp.ErrSessionNotFound
		}
		found := false
		_ = callOrchSafe(func() {
			if !orch.HasTab(tid) {
				return
			}
			items, _ := orch.ListTabs().Get("tabs").([]any)
			for _, x := range items {
				o, _ := x.(*util.Obj)
				if o != nil && util.Str(o.Get("id")) == tid {
					found = true
					if req.Backend == "" {
						backend = normalizeRequestedBackend(util.Str(o.Get("backend")))
					}
					if source == "" {
						source = util.Str(o.Get("source"))
					}
					curModel = strings.TrimSpace(util.Str(o.Get("modelOverride")))
					curEffort = normalizeDisplayedEffort(util.Str(o.Get("reasoningEffort")))
					curAccountID = strings.TrimSpace(util.Str(o.Get("accountId")))
					break
				}
			}
		})
		if !found {
			return mobilecp.SessionModelCatalogResult{}, mobilecp.ErrSessionNotFound
		}
		if curModel == "cli-default" {
			curModel = ""
		}
	}

	if backend == "" || backend == "nomi" {
		backend = "api"
	}

	if backend == "api" {
		models, defRef := m.gatewayModelOptions()
		if curModel == "" {
			curModel = defRef
		}
		var modelLabel string
		var supportedEfforts []string
		for _, opt := range models {
			if opt.ID == curModel {
				modelLabel = opt.Label
				supportedEfforts = opt.Efforts
				if curEffort == "" {
					curEffort = opt.DefaultEffort
				} else {
					curEffort = clampEffortToSupported(curEffort, opt.Efforts, opt.DefaultEffort)
				}
				break
			}
		}
		if modelLabel == "" && curModel != "" {
			modelLabel = m.resolveGatewayModelLabel(curModel)
		}
		return mobilecp.SessionModelCatalogResult{
			State: mobilecp.SessionModelState{
				SessionID:        req.SessionID,
				Backend:          "api",
				Model:            curModel,
				ModelLabel:       modelLabel,
				Effort:           curEffort,
				SupportedEfforts: supportedEfforts,
				CanSwitchModel:   len(models) > 0,
			},
			Models:         models,
			DefaultModelID: defRef,
		}, nil
	}

	availSources := m.availableSourcesForBackend(backend)
	if source == "" {
		source = m.defaultSourceForBackend(backend)
	}
	models, defModelID, catErr := m.cliModelOptions(backend, source, req.Refresh)
	canSwitch := source == "thirdParty" || cli.SupportsModelOverride(backend)
	lockReason := ""
	if !canSwitch {
		lockReason = "当前官方 CLI 模式由工具自身决定模型"
	}
	activeModelID := curModel
	if activeModelID == "" {
		activeModelID = defModelID
	}
	var modelLabel string
	var supportedEfforts []string
	var lockedAuto bool
	for _, opt := range models {
		if opt.ID == activeModelID {
			modelLabel = opt.Label
			supportedEfforts = opt.Efforts
			lockedAuto = opt.LockedAuto
			if lockedAuto {
				curEffort = ""
			} else if len(opt.Efforts) > 0 {
				if curEffort == "" {
					curEffort = opt.DefaultEffort
				} else {
					curEffort = clampEffortToSupported(curEffort, opt.Efforts, opt.DefaultEffort)
				}
			}
			break
		}
	}
	if modelLabel == "" {
		if activeModelID != "" {
			modelLabel = activeModelID
		} else {
			modelLabel = builtin.DisplayName(backend)
		}
	}
	if lockedAuto {
		supportedEfforts = nil
	}
	var accountsList []mobilecp.AccountOptionView
	if source != "thirdParty" && builtin.WithAccounts(backend) {
		accountsList = m.accountOptionsForBackend(backend)
	}
	var localLoggedIn *bool
	if builtin.Capability(backend, "localAuth") {
		v := cli.DetectLocalLogin(backend, "")
		localLoggedIn = &v
	}
	return mobilecp.SessionModelCatalogResult{
		State: mobilecp.SessionModelState{
			SessionID:        req.SessionID,
			Backend:          backend,
			Source:           source,
			AvailableSources: availSources,
			Model:            activeModelID,
			ModelLabel:       modelLabel,
			Effort:           curEffort,
			SupportedEfforts: supportedEfforts,
			AccountID:        curAccountID,
			CanSwitchModel:   canSwitch,
			LockReason:       lockReason,
		},
		Models:            models,
		DefaultModelID:    defModelID,
		Accounts:          accountsList,
		LocalAuthLoggedIn: localLoggedIn,
		Error:             catErr,
	}, nil
}

func (m *mobilecpSessionSource) SetSessionModel(ctx context.Context, req mobilecp.SetSessionModelReq) (mobilecp.SessionModelState, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionModelState{}, err
	}
	if strings.HasPrefix(req.SessionID, mobilecpConvPrefix) {
		if m.runtimes == nil {
			return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
		}
		cid := req.SessionID[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		if isLegacyCLIMirror(meta, isManaged) {
			return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, "独立 CLI 历史会话不支持在手机端修改模型")
		}
		prevBackend := "api"
		var curGen uint64
		var curModel, curEffort, curSource string
		var isBusy bool
		if isManaged {
			st, err := m.runtimeState(cid)
			if err != nil {
				return mobilecp.SessionModelState{}, err
			}
			isBusy = isStreamingPhase(st.Phase) || st.Work.Running || len(st.Approvals) > 0 || len(m.pendingQuestionsForSession(req.SessionID)) > 0
			if !isBusy && isAutoAbandonable(st) {
				gen := st.Generation
				if resErr := m.runtimes.Resolve(cid, "abandon", true, &gen); resErr == nil {
					if nextSt, stErr := m.runtimeState(cid); stErr == nil {
						st = nextSt
					}
				}
			}
			curGen = st.Generation
			if st.Backend != "" && st.Backend != "nomi" {
				prevBackend = st.Backend
			}
			curModel = st.Model
			curEffort = st.Effort
			curSource = st.Source
		} else {
			if meta.Backend != "" && meta.Backend != "nomi" {
				prevBackend = meta.Backend
			}
			curModel = meta.ModelOverride
			curEffort = meta.ReasoningEffort
			curSource = meta.CliSource
		}
		targetBackend := prevBackend
		if req.Backend != "" {
			targetBackend = normalizeRequestedBackend(req.Backend)
		}
		if targetBackend == "" || targetBackend == "nomi" {
			targetBackend = "api"
		}
		sameBackend := targetBackend == prevBackend

		if isManaged && isBusy && !(sameBackend && targetBackend == "api") {
			return mobilecp.SessionModelState{}, runtimeBusyErr("会话正在运行或等待审批，完成后再切换底座或模型")
		}

		if targetBackend != "api" {
			choices := m.runtimes.Choices(cid)
			var choice mainchat.RuntimeChoice
			var found bool
			if !sameBackend || len(choices) > 0 {
				choice, found = findChoice(choices, targetBackend)
				if !sameBackend {
					if !found {
						return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+targetBackend)
					}
					if !choice.Available && choice.Status != "no-project" {
						msg := choice.Detail
						if msg == "" {
							msg = "该底座当前不可用，请先在电脑端完成配置"
						}
						return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
					}
				}
			}
			if strings.TrimSpace(req.ProjectID) != "" || (!sameBackend && found && choice.RequiresProject && strings.TrimSpace(meta.ProjectID) == "") {
				resolvedProj, pErr := m.resolveRequiredProject(req.ProjectID)
				if pErr != nil {
					return mobilecp.SessionModelState{}, pErr
				}
				if resolvedProj != "" && resolvedProj != strings.TrimSpace(meta.ProjectID) {
					if err := m.applyConvProject(ctx, cid, isManaged, resolvedProj); err != nil {
						return mobilecp.SessionModelState{}, err
					}
					if isManaged {
						if st, stErr := m.runtimeState(cid); stErr == nil {
							curGen = st.Generation
						}
					}
				}
			}
		} else if strings.TrimSpace(req.ProjectID) != "" {
			resolvedProj, pErr := m.resolveRequiredProject(req.ProjectID)
			if pErr != nil {
				return mobilecp.SessionModelState{}, pErr
			}
			if resolvedProj != "" && resolvedProj != strings.TrimSpace(meta.ProjectID) && !isBusy {
				if err := m.applyConvProject(ctx, cid, isManaged, resolvedProj); err != nil {
					return mobilecp.SessionModelState{}, err
				}
				if isManaged {
					if st, stErr := m.runtimeState(cid); stErr == nil {
						curGen = st.Generation
					}
				}
			}
		}

		// 目标模型 / 思考深度计算与钳制
		nextModel := strings.TrimSpace(req.Model)
		if nextModel == "" && sameBackend {
			nextModel = curModel
		}
		if nextModel == "cli-default" || nextModel == "chat-route" {
			nextModel = ""
		}
		nextSource := strings.TrimSpace(req.Source)
		if nextSource == "" && sameBackend {
			nextSource = curSource
		}
		if nextSource == "" && targetBackend != "api" {
			nextSource = m.defaultSourceForBackend(targetBackend)
		}
		wantEffort := strings.TrimSpace(req.Effort)
		if wantEffort == "" && sameBackend {
			wantEffort = curEffort
		}

		if targetBackend == "api" {
			opts, defRef := m.gatewayModelOptions()
			if nextModel != "" && m.gatewaySvc != nil {
				patch := util.NewObj("models", util.NewObj("main", nextModel))
				if _, gErr := catchErr(func() struct{} {
					if err := m.gatewaySvc.SetAssignmentFor("nomi", patch); err != nil {
						panic(util.JSError{Name: "Error", Message: err.Error()})
					}
					return struct{}{}
				}); gErr != nil {
					return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, gErr.Error())
				}
			}
			effectiveRef := nextModel
			if effectiveRef == "" {
				effectiveRef = defRef
			}
			for _, o := range opts {
				if o.ID == effectiveRef {
					wantEffort = clampEffortToSupported(wantEffort, o.Efforts, o.DefaultEffort)
					break
				}
			}
			if !sameBackend {
				swOpts := mainchat.SwitchOptions{
					Backend:            "api",
					Model:              "",
					Effort:             wantEffort,
					Confirm:            true,
					ConfirmUnsafe:      true,
					ExpectedGeneration: &curGen,
				}
				if !isManaged {
					if err := m.runtimes.AdoptWithOptions(cid, "api", true, swOpts); err != nil {
						return mobilecp.SessionModelState{}, err
					}
				} else {
					if _, err := m.runtimes.Switch(ctx, cid, swOpts); err != nil {
						return mobilecp.SessionModelState{}, err
					}
				}
			} else if !isManaged {
				if m.store != nil {
					_, _ = m.store.RewriteMetas(func(mm map[string]any) bool {
						if mm["id"] != cid {
							return false
						}
						delete(mm, "modelOverride")
						if wantEffort != "" {
							mm["reasoningEffort"] = wantEffort
						} else {
							delete(mm, "reasoningEffort")
						}
						return true
					})
				}
				_ = m.runtimes.AdoptWithOptions(cid, "api", true, mainchat.SwitchOptions{
					Backend:       "api",
					Effort:        wantEffort,
					Confirm:       true,
					ConfirmUnsafe: true,
				})
			} else if !isBusy {
				_, _ = m.runtimes.Switch(ctx, cid, mainchat.SwitchOptions{
					Backend:            "api",
					Model:              "",
					Effort:             wantEffort,
					Confirm:            true,
					ConfirmUnsafe:      true,
					ExpectedGeneration: &curGen,
				})
			}
			if mv, ok := m.runtimes.(mainchatModelView); ok {
				var effortPtr *string
				if wantEffort != "" {
					e := wantEffort
					effortPtr = &e
				}
				_ = mv.UpdateMeta(cid, mainchat.ManagedMetaPatch{
					ReasoningEffortSet: true,
					ReasoningEffort:    effortPtr,
				})
			}
		} else {
			if req.Model == "cli-default" {
				nextModel = "cli-default"
			}
			models, defModelID, _ := m.cliModelOptions(targetBackend, nextSource, false)
			checkModel := nextModel
			if checkModel == "" || checkModel == "cli-default" {
				checkModel = defModelID
			}
			for _, o := range models {
				if o.ID == checkModel {
					if o.LockedAuto {
						wantEffort = ""
					} else if len(o.Efforts) > 0 {
						wantEffort = clampEffortToSupported(wantEffort, o.Efforts, o.DefaultEffort)
					} else {
						wantEffort = ""
					}
					break
				}
			}
			swOpts := mainchat.SwitchOptions{
				Backend:            targetBackend,
				Source:             nextSource,
				Model:              nextModel,
				Effort:             wantEffort,
				AccountID:          strings.TrimSpace(req.AccountID),
				Confirm:            true,
				ConfirmUnsafe:      true,
				ExpectedGeneration: &curGen,
			}
			if !isManaged {
				if err := m.runtimes.AdoptWithOptions(cid, targetBackend, true, swOpts); err != nil {
					if errors.Is(err, convstore.ErrMigrationBlocked) {
						return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeUnavailable, "该历史会话包含旧版特殊记录，请先在电脑端发一条消息或新建会话")
					}
					return mobilecp.SessionModelState{}, err
				}
			} else {
				if _, err := m.runtimes.Switch(ctx, cid, swOpts); err != nil {
					return mobilecp.SessionModelState{}, err
				}
			}
		}
		m.notifyConvChanged(cid)
		m.emitConvSnapshot(req.SessionID)
		res, err := m.ModelCatalog(ctx, mobilecp.SessionModelCatalogReq{SessionID: req.SessionID})
		if err != nil {
			return mobilecp.SessionModelState{}, err
		}
		return res.State, nil
	}

	if strings.HasPrefix(req.SessionID, mobilecpTabPrefix) {
		tid := req.SessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
		}
		if req.ProjectID != "" {
			if _, pErr := m.resolveRequiredProject(req.ProjectID); pErr != nil {
				return mobilecp.SessionModelState{}, pErr
			}
		}
		if _, err := catchErr(func() struct{} {
			if !orch.HasTab(tid) {
				panic(util.JSError{Name: "NotFound", Message: "session not found"})
			}
			if req.ProjectID != "" {
				orch.SetTabProject(tid, req.ProjectID, true)
			}
			if b := strings.TrimSpace(req.Backend); b != "" && b != "api" && b != "nomi" {
				orch.SetTabBackend(tid, b)
			}
			if req.Source != "" {
				orch.SetTabSource(tid, req.Source, nil)
			}
			if req.AccountID != "" {
				if req.AccountID == "default" {
					orch.SetTabAccount(tid, nil)
				} else {
					acc := req.AccountID
					orch.SetTabAccount(tid, &acc)
				}
			}
			if req.Model != "" {
				mArg := req.Model
				if mArg == "cli-default" {
					mArg = ""
				}
				orch.SetTabModel(tid, mArg, req.Source)
			}
			if req.Effort != "" {
				if req.Effort == "default" {
					orch.SetTabReasoningEffort(tid, nil)
				} else {
					orch.SetTabReasoningEffort(tid, req.Effort)
				}
			}
			return struct{}{}
		}); err != nil {
			if strings.Contains(err.Error(), "not found") {
				return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
			}
			return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
		}
		res, err := m.ModelCatalog(ctx, mobilecp.SessionModelCatalogReq{SessionID: req.SessionID})
		if err != nil {
			return mobilecp.SessionModelState{}, err
		}
		return res.State, nil
	}
	return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
}

func mapQuotaEntries(entries []usage.QuotaEntry) []mobilecp.QuotaEntryView {
	out := make([]mobilecp.QuotaEntryView, 0, len(entries))
	for _, e := range entries {
		switch e.ID {
		case "antigravity", "claude", "codex", "grok":
		default:
			continue
		}
		wins := make([]mobilecp.QuotaWindowView, 0, len(e.Windows))
		for _, w := range e.Windows {
			expired := w.Expired != nil && *w.Expired
			wins = append(wins, mobilecp.QuotaWindowView{
				ID:            w.ID,
				UsedPercent:   w.UsedPercent,
				WindowMinutes: w.WindowMinutes,
				ResetAt:       w.ResetAt,
				Expired:       expired,
			})
		}
		out = append(out, mobilecp.QuotaEntryView{
			ID:        e.ID,
			Label:     e.Label,
			Status:    e.Status,
			Plan:      e.Plan,
			Auth:      e.Auth,
			UpdatedAt: e.UpdatedAt,
			Stale:     e.Stale,
			Windows:   wins,
		})
	}
	return out
}

func (m *mobilecpSessionSource) ListQuotas(ctx context.Context) ([]mobilecp.QuotaEntryView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.usageSvc == nil {
		return []mobilecp.QuotaEntryView{}, nil
	}
	svc := m.usageSvc()
	if svc == nil {
		return []mobilecp.QuotaEntryView{}, nil
	}
	entries, err := svc.QuotaViewed()
	if err != nil {
		return nil, err
	}
	return mapQuotaEntries(entries), nil
}

func (m *mobilecpSessionSource) RefreshQuota(ctx context.Context, tool string) (mobilecp.QuotaRefreshView, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.QuotaRefreshView{}, err
	}
	if m.usageSvc == nil {
		return mobilecp.QuotaRefreshView{}, mobilecp.NewError(mobilecp.CodeUnavailable, "用量与配额服务未就绪")
	}
	svc := m.usageSvc()
	if svc == nil {
		return mobilecp.QuotaRefreshView{}, mobilecp.NewError(mobilecp.CodeUnavailable, "用量与配额服务未就绪")
	}
	rep, err := svc.RefreshQuota(tool)
	if err != nil {
		return mobilecp.QuotaRefreshView{}, err
	}
	var rawTools struct {
		Tools map[string]mobilecp.QuotaToolRefreshView `json:"tools"`
	}
	if b, jerr := json.Marshal(rep.ToObj()); jerr == nil {
		_ = json.Unmarshal(b, &rawTools)
	}
	return mobilecp.QuotaRefreshView{
		Entries: mapQuotaEntries(rep.Entries),
		Tools:   rawTools.Tools,
	}, nil
}
