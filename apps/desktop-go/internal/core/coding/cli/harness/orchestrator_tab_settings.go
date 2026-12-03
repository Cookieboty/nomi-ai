package harness

// orchestrator_tab_settings.go：标签的后端、来源、工作目录与权限模式切换。

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var spaceDigitsRe = regexp.MustCompile(`^ \d+$`)

// SetTabBackend = setTabBackend。
func (o *Orchestrator) SetTabBackend(id string, backendV any) *util.Obj {
	if !isBackend(backendV) {
		throw(i18n.T("electron.common.unknown-backend"))
	}
	backend := backendV.(string)
	if backend == "nomi" && id != MainTabID {
		throw(i18n.T("electron.common.new-tabs-can-only-use-a-coding-agent"))
	}
	var defSource string
	var defTPModel *string
	if backend != "nomi" {
		defSource = o.defaultSource(backend, "")
		if defSource == "thirdParty" && o.d.Gateway != nil {
			d := o.d.Gateway.Defaults(backend)
			if d.Model == nil || *d.Model == "" {
				defTPModel = o.defaultThirdPartyModel(backend)
			}
		}
	}

	sbxStatus := o.SandboxStatus()
	var td teardownActions
	var eff changedEffect
	var res *util.Obj
	switched := false

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		if o.busyLocked(tab) {
			throw(i18n.T("electron.common.previous-turn-still-running"))
		}
		switched = backend != str(tab, "backend")
		if switched {
			oldBackend := str(tab, "backend")
			if builtin.InteractiveOnly(oldBackend) || builtin.InteractiveOnly(backend) {
				throw(i18n.T("electron.common.cli-interactive-only-no-switch", backendTitle(oldBackend), backendTitle(backend)))
			}
			o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
			o.collectTeardownCodexLiveLocked(id, &td)
			o.collectTeardownAcpLiveLocked(id, &td)
			tab.Set("cliSessionId", nil)
			tab.Delete("permissionModeSource")
			oldDefault := backendTitle(oldBackend)
			title := str(tab, "title")
			if strings.HasPrefix(title, oldDefault) {
				rest := title[len(oldDefault):]
				if rest == "" || spaceDigitsRe.MatchString(rest) {
					sameKind := 0
					for _, k := range o.tabs.Keys() {
						if x := o.tabLocked(k); k != id && x.Get("backend") == backend {
							sameKind++
						}
					}
					if sameKind > 0 {
						tab.Set("title", fmt.Sprintf("%s %d", backendTitle(backend), sameKind+1))
					} else {
						tab.Set("title", backendTitle(backend))
					}
				}
			}
		}
		tab.Set("backend", backend)
		if switched {
			if backend == "nomi" {
				tab.Delete("source")
			} else {
				tab.Set("source", defSource)
			}
			tab.Set("modelScope", anyOf(o.scopeOf(tab)))
			tab.Delete("modelByScope")
			tab.Delete("lastServedRef")
		}
		m, _ := cli.EffectiveMode(backend, str(tab, "permissionMode"))
		tab.Set("permissionMode", m)
		if switched {
			tab.Set("modelOverride", nil)
			tab.Set("reasoningEffort", nil)
			if o.sourceOf(tab) == "thirdParty" && o.d.Gateway != nil {
				if defTPModel != nil && *defTPModel != "" {
					tab.Set("modelOverride", *defTPModel)
				}
			}
			eff = o.prepareChangedLocked(sbxStatus)
		}
		res = tab.Clone()
	}()

	td.run(o)
	if switched {
		o.flushChanged(eff)
	}
	return res
}

// SetTabSource = setTabSource(id, source, model?)；model nil = undefined。
func (o *Orchestrator) SetTabSource(id string, source any, model *string) *util.Obj {
	if source != "local" && source != "official" && source != "thirdParty" {
		throw(i18n.T("electron.common.unknown-source"))
	}
	ref := ""
	if model != nil {
		ref = util.JSTrim(*model)
	}
	if ref != "" && !clisdk.IsValidModelID(ref) {
		throw(i18n.T("electron.common.invalid-model-name"))
	}

	var backend, curSource string
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		backend = str(tab, "backend")
		if backend == "nomi" {
			throw(i18n.T("electron.common.nomi-chat-has-no-source-to-choose"))
		}
		if builtin.LocalOnly(backend) {
			if source != "local" {
				throw(i18n.T("electron.common.cli-local-only", builtin.DisplayName(backend)))
			}
		} else if (source == "official" || source == "local") && isBuiltin(backend) && !isAccountBackend(backend) {
			throw(i18n.T("electron.common.only-third-party-models", builtin.DisplayName(backend)))
		}
		if source == "thirdParty" && o.d.Gateway == nil {
			throw(i18n.T("electron.common.the-model-gateway-is-unavailable"))
		}
		if o.busyLocked(tab) {
			throw(i18n.T("electron.common.switch-after-this-turn-finishes"))
		}
		curSource = o.sourceOf(tab)
	}()

	if source == curSource {
		if ref != "" {
			return o.SetTabModel(id, ref, "")
		}
		var res *util.Obj
		o.mu.Lock()
		func() {
			defer o.mu.Unlock()
			res = o.requireTabLocked(id).Clone()
		}()
		return res
	}
	if source == "thirdParty" && ref == "" {
		if !o.hasThirdPartyModelFor(backend) {
			throw(i18n.T("electron.common.assign-a-third-party-model-to-this-coding"))
		}
	}
	var defAcc *string
	if source == "official" && isAccountBackend(backend) && !cli.LauncherManagesLogin(backend) {
		defAcc = o.defaultAccountId(backend)
	}
	var gwValid map[string]bool
	gwEmpty := false
	if source == "thirdParty" && ref == "" && o.d.Gateway != nil {
		ms := o.d.Gateway.Models()
		if len(ms) == 0 {
			gwEmpty = true
		} else {
			gwValid = make(map[string]bool, len(ms))
			for _, m := range ms {
				gwValid[m.Ref] = true
			}
		}
	}

	sbxStatus := o.SandboxStatus()
	var td teardownActions
	var eff changedEffect
	var res *util.Obj
	sameAfterLock := false

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		if o.busyLocked(tab) {
			throw(i18n.T("electron.common.switch-after-this-turn-finishes"))
		}
		if source == o.sourceOf(tab) {
			sameAfterLock = true
			res = tab.Clone()
			return
		}
		prevSource := o.sourceOf(tab)
		msgs := o.tabMessagesLocked(id)
		hadSession := truthy(tab.Get("cliSessionId")) || len(msgs) > 0
		o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
		o.collectTeardownCodexLiveLocked(id, &td)
		o.collectTeardownAcpLiveLocked(id, &td)
		tab.Set("source", source)
		if source == "local" || source == "thirdParty" {
			tab.Delete("accountId")
		} else if source == "official" && !truthy(tab.Get("accountId")) && isAccountBackend(backend) && !cli.LauncherManagesLogin(backend) {
			if defAcc != nil && *defAcc != "" {
				tab.Set("accountId", *defAcc)
			}
		}
		o.adoptScopeLocked(tab)
		if ref != "" {
			tab.Set("modelOverride", ref)
		} else if source == "thirdParty" && !gwEmpty {
			if mo := trimOrNil(tab.Get("modelOverride")); mo != nil && !gwValid[*mo] {
				tab.Set("modelOverride", nil)
			}
		}
		if hadSession && (source == "official" || source == "local" || prevSource == "local" || backend == "codex") {
			tab.Set("cliSessionId", nil)
			o.setCarriedLocked(tab, msgs, str(tab, "cwd"))
		}
		o.rememberSettingsLocked(tab)
		eff = o.prepareChangedLocked(sbxStatus)
		res = tab.Clone()
	}()

	if sameAfterLock {
		if ref != "" {
			return o.SetTabModel(id, ref, "")
		}
		return res
	}
	td.run(o)
	o.flushChanged(eff)
	return res
}

// SetTabCwd = setTabCwd。
func (o *Orchestrator) SetTabCwd(id, cwd string, carry bool) *util.Obj {
	abs := validDir(cwd)
	o.checkCwd(abs)
	sbxStatus := o.SandboxStatus()
	var td teardownActions
	var eff changedEffect
	var recentPayload string
	var res *util.Obj

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		if abs != str(tab, "cwd") {
			if tab.Get("status") != "running" {
				o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
				o.collectTeardownCodexLiveLocked(id, &td)
				o.collectTeardownAcpLiveLocked(id, &td)
			}
			tab.Set("cliSessionId", nil)
			if carry {
				o.setCarriedLocked(tab, o.tabMessagesLocked(id), str(tab, "cwd"))
			} else {
				o.setCarriedLocked(tab, nil, str(tab, "cwd"))
			}
			o.clearTabMessagesLocked(id)
		}
		tab.Set("cwd", abs)
		recentPayload = o.rememberCwdLocked(abs)
		eff = o.prepareChangedLocked(sbxStatus)
		res = tab.Clone()
	}()

	td.run(o)
	if recentPayload != "" {
		o.writeRecentFile(recentPayload)
	}
	o.flushChanged(eff)
	return res
}

// PermOpts = setTabPermissionMode 的 opts（Expect nil = undefined；其字段 nil = undefined）。
type PermOpts struct {
	Confirmed bool
	Expect    *struct{ Backend, Cwd *string }
}

func (o *Orchestrator) setTabPermissionModeFullLocked(id string, mode any, opts PermOpts, sbxStatus string) (changedEffect, *modeChangeActions, *util.Obj) {
	tab := o.requireTabLocked(id)
	if !cli.IsPermissionMode(mode) {
		throw(i18n.T("electron.common.unknown-permission-mode"))
	}
	if mode == "bypass" && !opts.Confirmed {
		throw(i18n.T("electron.common.full-access-requires-confirmation-first"))
	}
	if w := opts.Expect; mode == "bypass" && w != nil &&
		((w.Backend != nil && *w.Backend != str(tab, "backend")) || (w.Cwd != nil && *w.Cwd != str(tab, "cwd"))) {
		throw(i18n.T("electron.common.this-tab-s-backend-or-working-directory-changed"))
	}
	next, degraded := cli.EffectiveMode(str(tab, "backend"), mode.(string))
	tab.Delete("permissionModeSource")
	var eff changedEffect
	var pmEff *modeChangeActions
	if next != str(tab, "permissionMode") {
		tab.Set("permissionMode", next)
		o.rememberSettingsLocked(tab)
		var reqs []modeChangeReq
		if gl := o.live.acp[id]; gl != nil && gl.sessionID != nil && *gl.sessionID != "" && (gl.permissionMode != next || gl.modeChange != nil) {
			if req := o.switchAcpModeLocked(id, gl, next); req != nil {
				reqs = append(reqs, *req)
			}
		}
		if live := o.live.claude[id]; live != nil && (live.permissionMode != next || live.modeChange != nil) {
			if req := o.switchClaudeModeLocked(id, live, next); req != nil {
				reqs = append(reqs, *req)
			}
		}
		if len(reqs) > 0 {
			pmEff = &modeChangeActions{reqs: reqs}
		}
		eff = o.prepareChangedLocked(sbxStatus)
	}
	return eff, pmEff, tab.Clone().Set("degraded", degraded)
}

func (o *Orchestrator) setTabPermissionModeWithStatusLocked(id string, mode any, opts PermOpts, sbxStatus string) (changedEffect, *modeChangeActions) {
	eff, pmEff, _ := o.setTabPermissionModeFullLocked(id, mode, opts, sbxStatus)
	return eff, pmEff
}

func (o *Orchestrator) setTabPermissionModeLocked(id string, mode any, opts PermOpts) (changedEffect, *modeChangeActions) {
	return o.setTabPermissionModeWithStatusLocked(id, mode, opts, "")
}

// SetTabPermissionMode = setTabPermissionMode → {...tab, degraded}。
func (o *Orchestrator) SetTabPermissionMode(id string, mode any, opts PermOpts) *util.Obj {
	sbxStatus := o.SandboxStatus()
	var eff changedEffect
	var pmEff *modeChangeActions
	var res *util.Obj
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		eff, pmEff, res = o.setTabPermissionModeFullLocked(id, mode, opts, sbxStatus)
	}()
	pmEff.run(o)
	o.flushChanged(eff)
	return res
}

// ApplyTabPermissionMode = applyTabPermissionMode（async）。
func (o *Orchestrator) ApplyTabPermissionMode(id string, mode any, opts PermOpts) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		r := o.SetTabPermissionMode(id, mode, opts)
		var dones []*util.Future[struct{}]
		o.mu.Lock()
		if l := o.live.claude[id]; l != nil && l.modeChange != nil && l.modeChange.done != nil {
			dones = append(dones, l.modeChange.done)
		}
		if l := o.live.acp[id]; l != nil && l.modeChange != nil && l.modeChange.done != nil {
			dones = append(dones, l.modeChange.done)
		}
		o.mu.Unlock()
		if err := waitAllFutures(dones); err != nil {
			return nil, err
		}
		if o.bypassInEffect(id) {
			o.mu.Lock()
			rids := append([]string{}, o.pendingPermOrder[id]...)
			o.mu.Unlock()
			for _, rid := range rids {
				o.replyPermission(id, rid, true)
			}
		}
		var res *util.Obj
		o.mu.Lock()
		func() {
			defer o.mu.Unlock()
			res = o.requireTabLocked(id).Clone().Set("degraded", r.Get("degraded"))
		}()
		return res, nil
	})
}

func waitAllFutures(fs []*util.Future[struct{}]) error {
	if len(fs) == 0 {
		return nil
	}
	errCh := make(chan error, len(fs))
	for _, f := range fs {
		f := f
		go func() {
			_, err := f.Wait()
			errCh <- err
		}()
	}
	for range fs {
		if err := <-errCh; err != nil {
			return err
		}
	}
	return nil
}

// switchClaudeModeLocked = switchClaudeMode（须持 o.mu，返回锁外执行的 modeChangeReq）。
func (o *Orchestrator) switchClaudeModeLocked(id string, live *claudeLiveSession, mode string) *modeChangeReq {
	launchMode := mode
	if tab := o.tabLocked(id); tab != nil {
		launchMode = o.claudeLaunchMode(tab, live.capKey)
	}
	change := &modeChange{mode: mode, done: util.NewFuture[struct{}]()}
	live.modeChange = change
	return &modeChangeReq{
		kind:       "claude",
		tabID:      id,
		mode:       mode,
		launchMode: launchMode,
		claudeLive: live,
		change:     change,
	}
}

func (o *Orchestrator) runClaudeModeChange(req modeChangeReq) {
	live, change, id := req.claudeLive, req.change, req.tabID
	ctrlReq := o.requestClaudeControl(live, util.NewObj("subtype", "set_permission_mode", "mode", cli.ClaudeModeName(req.launchMode)))
	go func() {
		_, err := ctrlReq.Wait()
		if err == nil {
			o.mu.Lock()
			if o.live.claude[id] == live {
				live.permissionMode = req.mode
				live.launchMode = req.launchMode
			}
			if live.modeChange == change {
				live.modeChange = nil
			}
			o.mu.Unlock()
			change.done.Resolve(struct{}{})
			return
		}
		sbxStatus := o.SandboxStatus()
		var td teardownActions
		stale := false
		o.mu.Lock()
		if live.modeChange != change {
			stale = true
		} else {
			live.modeChange = nil
			if o.live.claude[id] == live {
				o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
			}
		}
		o.mu.Unlock()
		if stale {
			change.done.Resolve(struct{}{})
			return
		}
		td.run(o)
		change.done.Reject(fmt.Errorf("%s", i18n.T("electron.common.claude-code-did-not-confirm-the-permission-mode", errMsg(err))))
	}()
}

// switchAcpModeLocked = switchAcpMode（须持 o.mu，返回锁外执行的 modeChangeReq）。
func (o *Orchestrator) switchAcpModeLocked(id string, gl *acpLiveSession, mode string) *modeChangeReq {
	modeID := cli.AcpModeID(gl.backend, mode)
	if modeID == "" {
		gl.permissionMode = mode
		if tab := o.tabLocked(id); tab != nil {
			tab.Delete("permissionModeCli")
		}
		return nil
	}
	change := &modeChange{mode: mode, done: util.NewFuture[struct{}]()}
	var modeNow any
	if gl.driver != nil && gl.driver.ModeID != nil {
		modeNow = *gl.driver.ModeID
	}
	gl.modeChange = change
	return &modeChangeReq{
		kind:    "acp",
		tabID:   id,
		mode:    mode,
		acpLive: gl,
		change:  change,
		modeNow: modeNow,
	}
}

func (o *Orchestrator) runAcpModeChange(req modeChangeReq) {
	gl, change, id := req.acpLive, req.change, req.tabID
	appReq := o.applyAcpSessionMode(gl, req.mode, req.modeNow, nil)
	go func() {
		appliedModeID, err := appReq.Wait()
		if err == nil {
			o.mu.Lock()
			if o.live.acp[id] == gl {
				updateAcpPermissionModeCli(o.tabLocked(id), gl.backend, req.mode, appliedModeID)
				gl.permissionMode = req.mode
			}
			if gl.modeChange == change {
				gl.modeChange = nil
			}
			o.mu.Unlock()
			change.done.Resolve(struct{}{})
			return
		}
		var td teardownActions
		var cwd string
		stale := false
		o.mu.Lock()
		if gl.modeChange != change {
			stale = true
		} else {
			gl.modeChange = nil
			if o.live.acp[id] == gl {
				o.collectTeardownAcpLiveLocked(id, &td)
			}
			cwd = str(o.tabLocked(id), "cwd")
		}
		o.mu.Unlock()
		if stale {
			change.done.Resolve(struct{}{})
			return
		}
		td.run(o)
		why := rpc.InnermostMessage(errMsg(err))
		if ue := acpUntrustedModeErr(gl.backend, cwd, err); ue != nil {
			change.done.Reject(ue)
			return
		}
		change.done.Reject(fmt.Errorf("%s", i18n.T("electron.common.cli-did-not-confirm-the-permission-mode-change",
			acpDisplayName(gl.backend), why)))
	}()
}
