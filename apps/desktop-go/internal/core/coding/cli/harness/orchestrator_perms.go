package harness

// orchestrator_perms.go：CLI 档位回写、权限应答、
// 「完全放开」放行、审批超时、委派接管。

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/gemini"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// applyCliPermissionModeLocked = applyCliPermissionMode（须持 o.mu）。
func (o *Orchestrator) applyCliPermissionModeLocked(tabID, raw string, sbxStatus string) *changedEffect {
	tab := o.tabLocked(tabID)
	if tab == nil || tab.Get("backend") == "nomi" {
		return nil
	}
	mapped := cli.FromCliPermissionMode(str(tab, "backend"), raw)
	if mapped == "" || mapped == str(tab, "permissionMode") {
		return nil
	}
	// 两个档位在这个 CLI 上落到同一个原生值（Kimi 的「自动」与「完全放开」都是 auto）：
	// 回报值分不出用户选的是哪个，保持原样。
	if cur := str(tab, "permissionMode"); cur != "" && cur != mapped {
		backend := str(tab, "backend")
		a, ok1 := cli.ModeIDFor(backend, cur)
		b, ok2 := cli.ModeIDFor(backend, mapped)
		if ok1 && ok2 && a != "" && a == b {
			return nil
		}
	}
	// 实际下发的档位跟用户选的不是一个（Claude 的「自动」在第三方端点上降级成 acceptEdits）：
	// CLI 回报的是我们发下去的那个，不是用户改了档位。
	if cliMode := str(tab, "permissionModeCli"); cliMode != "" && cliMode == mapped {
		return nil
	}
	tab.Set("permissionMode", mapped)
	tab.Delete("permissionModeCli")
	tab.Delete("permissionModeSource")
	if live := o.live.claude[tabID]; live != nil && live.modeChange == nil {
		live.permissionMode = mapped
	}
	if gl := o.live.acp[tabID]; gl != nil && gl.modeChange == nil {
		gl.permissionMode = mapped
	}
	o.rememberSettingsLocked(tab)
	eff := o.prepareChangedLocked(sbxStatus)
	return &eff
}

// tryWarn：`try { … } catch (e) { logger.warn(msg, e) }`。
func (o *Orchestrator) tryWarn(msg string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			je, ok := asJSError(r)
			if !ok {
				panic(r)
			}
			o.d.Logger.Warn(msg, je)
		}
	}()
	fn()
}

// ReplyPermission = replyPermission(tabId, requestId, allow, reason?, {approvePlan?})；
// reason "" = 缺省（按 allow），approvePlan "" = undefined。
func (o *Orchestrator) ReplyPermission(tabID, requestID string, allow bool, reason, approvePlan string) bool {
	return o.ReplyPermissionOption(tabID, requestID, allow, reason, approvePlan, "")
}

// ReplyPermissionOption 支持透传 ACP 原生 permission optionId。
func (o *Orchestrator) ReplyPermissionOption(tabID, requestID string, allow bool, reason, approvePlan, optionID string) bool {
	o.thawIfFrozen(tabID)
	if reason == "" {
		reason = "denied"
		if allow {
			reason = "allowed"
		}
	}
	if IsExecutePlanID(requestID) {
		sbxStatus := o.SandboxStatus()
		o.mu.Lock()
		// A late click after cancellation or completion must not start an untracked turn.
		if o.pendingPerms.Get(tabID)[requestID] == nil {
			o.mu.Unlock()
			return false
		}
		task := o.taskSends[tabID]
		if task != nil && (task.stopped || task.planID != requestID || task.plan == nil || isSettled(task.plan)) {
			o.mu.Unlock()
			return false
		}
		o.clearOnePermissionTimeoutLocked(tabID, requestID)
		choice := approvePlan
		if choice == "" {
			choice = "deny"
			if allow {
				choice = "acceptEdits"
			}
		}
		r := "allowed"
		if choice == "deny" {
			r = "denied"
			if reason == "timeout" {
				r = "timeout"
			}
		}
		var pmEff *modeChangeActions
		var chEff *changedEffect
		var planToResolve *util.Future[bool]
		var planVal bool
		var startFollowUp bool
		if choice != "deny" {
			mode := ApprovePlanMode(choice)
			if mode == "" {
				mode = "acceptEdits"
			}
			o.tryWarn("harness execute-plan mode switch failed", func() {
				var ce changedEffect
				ce, pmEff = o.setTabPermissionModeWithStatusLocked(tabID, mode, PermOpts{}, sbxStatus)
				if ce.tabsSnap != nil || ce.startBroadcast {
					chEff = &ce
				}
			})
			if task != nil {
				planToResolve = task.plan
				planVal = true
			} else {
				startFollowUp = true
			}
		} else {
			if reason == "timeout" {
				o.countDelegatedApprovalLocked(tabID, "timedOut")
			} else if !allow {
				o.countDelegatedApprovalLocked(tabID, "denied")
			}
			if task != nil {
				planToResolve = task.plan
				planVal = false
			}
		}
		o.mu.Unlock()
		if chEff != nil {
			o.flushChanged(*chEff)
		}
		if pmEff != nil {
			pmEff.run(o)
		}
		o.emitEvent(tabID, util.NewObj("type", "permission-resolved", "id", requestID, "reason", r))
		if planToResolve != nil {
			planToResolve.Resolve(planVal)
			return true
		}
		if startFollowUp {
			f := o.SendTab(tabID, i18n.T(ExecutePlanFollowUp), nil, false)
			go func() {
				if _, err := f.Wait(); err != nil {
					o.d.Logger.Warn("harness execute-plan follow-up failed", err)
				}
			}()
		}
		return true
	}

	approve := func(msg string) {
		if allow && approvePlan != "" && approvePlan != "deny" {
			if mode := ApprovePlanMode(approvePlan); mode != "" {
				o.tryWarn(msg, func() { o.SetTabPermissionMode(tabID, mode, PermOpts{}) })
			}
		}
	}

	o.mu.Lock()
	var acpReply func(*bool, string)
	var acpDriver interface {
		CheckPermissionOption(id, optionID string, allow *bool) (bool, error)
	}
	if gl := o.live.acp[tabID]; gl != nil {
		acpReply = gl.perms[requestID]
		acpDriver = gl.driver
	}
	if acpReply != nil {
		if optionID != "" && acpDriver != nil {
			o.mu.Unlock()
			if _, err := acpDriver.CheckPermissionOption(requestID, optionID, &allow); err != nil {
				o.d.Logger.Warn("harness rejected ACP permission option", err)
				return false
			}
			o.mu.Lock()
			if gl := o.live.acp[tabID]; gl != nil {
				acpReply = gl.perms[requestID]
			} else {
				acpReply = nil
			}
			if acpReply == nil {
				o.mu.Unlock()
				return false
			}
		}
		o.clearOnePermissionTimeoutLocked(tabID, requestID)
		o.mu.Unlock()
		a := allow
		acpReply(&a, optionID)
		o.emitEvent(tabID, util.NewObj("type", "permission-resolved", "id", requestID, "reason", reason))
		approve("harness approve-plan mode switch failed")
		return true
	}
	var codexReply func(*bool)
	if cl := o.live.codex[tabID]; cl != nil {
		codexReply = cl.perms[requestID]
	}
	if codexReply != nil {
		o.clearOnePermissionTimeoutLocked(tabID, requestID)
		o.mu.Unlock()
		a := allow
		codexReply(&a)
		o.emitEvent(tabID, util.NewObj("type", "permission-resolved", "id", requestID, "reason", reason))
		approve("harness approve-plan mode switch failed")
		return true
	}
	var stdin interface {
		Writable() bool
		Write(string) bool
	}
	if c := o.children.Get(tabID); c != nil {
		stdin = c.Stdin()
	} else if l := o.live.claude[tabID]; l != nil && l.child != nil {
		stdin = l.child.Stdin()
	}
	if stdin == nil || requestID == "" || !stdin.Writable() {
		o.mu.Unlock()
		return false
	}
	o.clearOnePermissionTimeoutLocked(tabID, requestID)
	o.mu.Unlock()

	var resp *util.Obj
	if allow {
		resp = util.NewObj("behavior", "allow")
	} else {
		msg := strings.TrimSpace(reason)
		if msg == "" || msg == "denied" || msg == "timeout" {
			msg = i18n.T("electron.common.the-user-didn-t-allow-this-call")
		}
		resp = util.NewObj("behavior", "deny", "message", msg)
	}
	payload := util.NewObj("type", "control_response", "response",
		util.NewObj("subtype", "success", "request_id", requestID, "response", resp))
	ok := true
	func() {
		defer func() {
			if r := recover(); r != nil {
				o.d.Logger.Warn("harness permission reply failed", r)
				ok = false
			}
		}()
		stdin.Write(util.Stringify(payload) + "\n")
		o.emitEvent(tabID, util.NewObj("type", "permission-resolved", "id", requestID, "reason", reason))
		approve("harness ExitPlanMode mode switch failed")
	}()
	return ok
}

// replyPermission：内部调用（reason 缺省）。
func (o *Orchestrator) replyPermission(tabID, requestID string, allow bool) bool {
	return o.ReplyPermission(tabID, requestID, allow, "", "")
}

// ReplyLiveQuestion：把问题卡的结果写回 Codex / ACP 正在等的那次请求。
// cancel 为真时 Codex 的 request_user_input 以错误结束；elicitation 的取消写在 body 里，cancel 为假。
func (o *Orchestrator) ReplyLiveQuestion(tabID, requestID string, body *util.Obj, cancel bool) bool {
	o.mu.Lock()
	var fn func(*util.Obj, bool)
	if cl := o.live.codex[tabID]; cl != nil {
		fn = cl.questions[requestID]
	}
	if fn == nil {
		if gl := o.live.acp[tabID]; gl != nil {
			fn = gl.questions[requestID]
		}
	}
	o.mu.Unlock()
	if fn != nil {
		fn(body, cancel)
		return true
	}
	return false
}

// ReplyClaudeQuestion：回答 Claude Code 的 AskUserQuestion。allow 时把带 answers 的 input 写回去；
// 否则拒绝。
func (o *Orchestrator) ReplyClaudeQuestion(tabID, requestID string, allow bool, updated *util.Obj, reason string) bool {
	o.mu.Lock()
	var stdin interface {
		Writable() bool
		Write(string) bool
	}
	if c := o.children.Get(tabID); c != nil {
		stdin = c.Stdin()
	} else if l := o.live.claude[tabID]; l != nil && l.child != nil {
		stdin = l.child.Stdin()
	}
	o.mu.Unlock()
	if stdin == nil || requestID == "" || !stdin.Writable() {
		return false
	}
	var resp *util.Obj
	if allow {
		resp = util.NewObj("behavior", "allow")
		if updated != nil {
			resp.Set("updatedInput", updated)
		}
	} else {
		msg := i18n.T("electron.common.the-user-didn-t-allow-this-call")
		if reason == "timeout" {
			msg = i18n.T("electron.common.timed-out")
		}
		resp = util.NewObj("behavior", "deny", "message", msg)
	}
	payload := util.NewObj("type", "control_response", "response",
		util.NewObj("subtype", "success", "request_id", requestID, "response", resp))
	ok := true
	func() {
		defer func() {
			if r := recover(); r != nil {
				o.d.Logger.Warn("harness question reply failed", r)
				ok = false
			}
		}()
		stdin.Write(util.Stringify(payload) + "\n")
	}()
	return ok
}

// ReplyApprovePlan = replyApprovePlan。
func (o *Orchestrator) ReplyApprovePlan(tabID, requestID, choice string) bool {
	if choice == "deny" {
		return o.ReplyPermission(tabID, requestID, false, "denied", "deny")
	}
	return o.ReplyPermission(tabID, requestID, true, "allowed", choice)
}

// TrustGeminiFolder = trustGeminiFolder（async）。
func (o *Orchestrator) TrustGeminiFolder(tabID, messageID string, confirmed bool) *util.Future[*gemini.TrustResult] {
	return util.AsyncFuture(func() (*gemini.TrustResult, error) {
		if !confirmed {
			throw(i18n.T("electron.common.please-confirm-before-trusting-this-folder"))
		}
		o.mu.Lock()
		if !o.tabs.Has(tabID) || tabID == MainTabID {
			o.mu.Unlock()
			throw(i18n.T("electron.common.tab-not-found"))
		}
		folder := ""
		msgs := o.tabMessagesLocked(tabID)
		for _, m := range msgs {
			if m.Get("id") == messageID {
				if gt, _ := m.Get("geminiTrust").(*util.Obj); gt != nil {
					folder = str(gt, "folder")
				}
				break
			}
		}
		home := o.home
		o.mu.Unlock()
		if folder == "" {
			throw(i18n.T("electron.common.this-message-has-no-folder-to-trust"))
		}
		env := usage.ProcessEnv().Clone()
		r, err := gemini.TrustGeminiFolder(folder, home, env, "")
		if err != nil {
			return nil, err
		}
		o.d.Logger.Info("gemini folder trusted by user", util.NewObj("folder", r.Folder, "file", r.File))
		o.teardownAcpLive(tabID)
		return r, nil
	})
}

// bypassInEffectLocked = bypassInEffect（须持 o.mu）。
func (o *Orchestrator) bypassInEffectLocked(tabID string) bool {
	tab := o.tabLocked(tabID)
	if tab == nil || tab.Get("permissionMode") != "bypass" {
		return false
	}
	if l := o.live.claude[tabID]; l != nil {
		return l.permissionMode == "bypass" && l.modeChange == nil
	}
	if l := o.live.acp[tabID]; l != nil {
		return l.permissionMode == "bypass" && l.modeChange == nil
	}
	return tab.Get("backend") == "codex" && o.live.codex[tabID] != nil
}

func (o *Orchestrator) bypassInEffect(tabID string) bool {
	o.mu.Lock()
	v := o.bypassInEffectLocked(tabID)
	o.mu.Unlock()
	return v
}

// allowIfBypass = allowIfBypass（须在锁外调用）。
func (o *Orchestrator) allowIfBypass(tabID, requestID string, notify func()) {
	if !o.bypassInEffect(tabID) {
		notify()
		return
	}
	go func() {
		o.mu.Lock()
		m := o.pendingPerms.Get(tabID)
		has := m != nil && m[requestID] != nil
		o.mu.Unlock()
		if !has {
			return
		}
		if !o.replyPermission(tabID, requestID, true) {
			notify()
		}
	}()
}

// armPermissionTimeoutLocked = armPermissionTimeout（须持 o.mu）。
func (o *Orchestrator) armPermissionTimeoutLocked(tabID, requestID string) {
	m := o.pendingPerms.Get(tabID)
	if m == nil {
		m = map[string]*permTimer{}
		o.pendingPerms.Set(tabID, m)
	}
	prev := m[requestID]
	if prev != nil {
		prev.t.Stop()
	} else {
		o.countDelegatedApprovalLocked(tabID, "asked")
		o.pendingPermOrder[tabID] = append(o.pendingPermOrder[tabID], requestID)
	}
	pt := &permTimer{}
	pt.t = time.AfterFunc(time.Duration(o.permissionTimeoutMsLocked(tabID))*time.Millisecond, func() {
		o.mu.Lock()
		cur := o.pendingPerms.Get(tabID)
		if cur == nil || cur[requestID] != pt {
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()
		o.ReplyPermission(tabID, requestID, false, "timeout", "")
	})
	m[requestID] = pt
}

func (o *Orchestrator) permissionTimeoutMsLocked(tabID string) float64 {
	tab := o.tabLocked(tabID)
	if tab == nil {
		return PermissionTimeoutMs
	}
	if d, _ := tab.Get("delegation").(*util.Obj); d != nil && !truthy(d.Get("takenOver")) {
		if truthy(d.Get("taskId")) {
			return TaskPermissionTimeoutMs
		}
		return DelegatedPermissionTimeoutMs
	}
	return PermissionTimeoutMs
}

// PermissionTimeoutMs：标签的审批超时（毫秒）。
func (o *Orchestrator) PermissionTimeoutMs(tabID string) float64 {
	o.mu.Lock()
	v := o.permissionTimeoutMsLocked(tabID)
	o.mu.Unlock()
	return v
}

// countDelegatedApprovalLocked = countDelegatedApproval（须持 o.mu）。
func (o *Orchestrator) countDelegatedApprovalLocked(tabID, k string) {
	tab := o.tabLocked(tabID)
	if tab == nil {
		return
	}
	if d, _ := tab.Get("delegation").(*util.Obj); d != nil {
		if a, _ := d.Get("approvals").(*util.Obj); a != nil {
			a.Set(k, jsToNumber(a.Get(k))+1)
		}
	}
}

func (o *Orchestrator) countDelegatedApproval(tabID, k string) {
	o.mu.Lock()
	o.countDelegatedApprovalLocked(tabID, k)
	o.mu.Unlock()
}

// markTakenOverLocked = markTakenOver（须持 o.mu）。
func (o *Orchestrator) markTakenOverLocked(id string, sbxStatus string) *changedEffect {
	tab := o.tabLocked(id)
	if tab == nil {
		return nil
	}
	if d, _ := tab.Get("delegation").(*util.Obj); d != nil && !truthy(d.Get("takenOver")) {
		d.Set("takenOver", true)
		eff := o.prepareChangedLocked(sbxStatus)
		return &eff
	}
	return nil
}

// takeOverDelegatedTab = takeOverDelegatedTab（async）。
func (o *Orchestrator) takeOverDelegatedTab(id string) *util.Future[struct{}] {
	o.mu.Lock()
	if existing := o.takeoverInFlight[id]; existing != nil {
		o.mu.Unlock()
		return existing
	}
	if o.takeoverInFlight == nil {
		o.takeoverInFlight = map[string]*util.Future[struct{}]{}
	}
	f := util.NewFuture[struct{}]()
	o.takeoverInFlight[id] = f
	o.mu.Unlock()

	go func() {
		var resErr error
		defer func() {
			if r := recover(); r != nil {
				if je, ok := asJSError(r); ok {
					resErr = je
				} else {
					o.mu.Lock()
					if o.takeoverInFlight[id] == f {
						delete(o.takeoverInFlight, id)
					}
					o.mu.Unlock()
					panic(r)
				}
			}
			o.mu.Lock()
			if o.takeoverInFlight[id] == f {
				delete(o.takeoverInFlight, id)
			}
			o.mu.Unlock()
			f.Settle(struct{}{}, resErr)
		}()
		_, resErr = o.performTakeover(id).Wait()
	}()
	return f
}

func (o *Orchestrator) performTakeover(id string) *util.Future[struct{}] {
	return util.AsyncFuture(func() (struct{}, error) {
		sbxStatus := o.SandboxStatus()
		o.mu.Lock()
		tab := o.tabLocked(id)
		if tab == nil {
			o.mu.Unlock()
			throw(i18n.T("electron.common.tab-not-found"))
		}
		d, _ := tab.Get("delegation").(*util.Obj)
		if d == nil || truthy(d.Get("takenOver")) {
			o.mu.Unlock()
			return struct{}{}, nil
		}
		eff := o.markTakenOverLocked(id, sbxStatus)
		s := tab.Get("status")
		needCancel := s == "running" || s == "queued" || o.taskSends[id] != nil
		o.mu.Unlock()
		if eff != nil {
			o.flushChanged(*eff)
		}
		if needCancel {
			if !o.CancelTab(id) {
				throw(i18n.T("electron.common.cannot-take-over-the-previous-turn-is-still"))
			}
			if _, err := o.waitForTabIdle(id, 30_000).Wait(); err != nil {
				return struct{}{}, err
			}
		}
		o.mu.Lock()
		tab = o.tabLocked(id)
		if tab == nil {
			o.mu.Unlock()
			throw(i18n.T("electron.common.tab-not-found"))
		}
		s = tab.Get("status")
		o.mu.Unlock()
		if s == "running" || s == "queued" {
			throw(i18n.T("electron.common.cannot-take-over-the-previous-turn-is-still"))
		}
		return struct{}{}, nil
	})
}

func (o *Orchestrator) waitForTabIdle(id string, timeoutMs float64) *util.Future[struct{}] {
	isIdle := func() bool {
		o.mu.Lock()
		t := o.tabLocked(id)
		var idle bool
		if t == nil {
			idle = true
		} else {
			s := t.Get("status")
			idle = s != "running" && s != "queued"
		}
		o.mu.Unlock()
		return idle
	}
	if isIdle() {
		return util.ResolvedFuture(struct{}{})
	}
	f := util.NewFuture[struct{}]()
	var once sync.Once
	var offMu sync.Mutex
	var off func()
	var timer *time.Timer
	cleanup := func() {
		offMu.Lock()
		fn := off
		tm := timer
		offMu.Unlock()
		if fn != nil {
			fn()
		}
		if tm != nil {
			tm.Stop()
		}
	}
	offMu.Lock()
	off = o.events.onOff("tabs", func(any) {
		if !isIdle() {
			return
		}
		once.Do(func() {
			cleanup()
			f.Resolve(struct{}{})
		})
	})
	timer = time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() {
		once.Do(func() {
			cleanup()
			f.Reject(fmt.Errorf("%s", i18n.T("electron.common.cannot-take-over-the-previous-turn-did-not")))
		})
	})
	offMu.Unlock()
	if isIdle() {
		once.Do(func() {
			cleanup()
			f.Resolve(struct{}{})
		})
	}
	return f
}

// clearOnePermissionTimeoutLocked = clearOnePermissionTimeout（须持 o.mu）。
func (o *Orchestrator) clearOnePermissionTimeoutLocked(tabID, requestID string) {
	m := o.pendingPerms.Get(tabID)
	if t := m[requestID]; t != nil {
		t.t.Stop()
	}
	if m == nil {
		return
	}
	delete(m, requestID)
	o.pendingPermOrder[tabID] = removeS(o.pendingPermOrder[tabID], requestID)
	if len(m) == 0 {
		o.pendingPerms.Delete(tabID)
		delete(o.pendingPermOrder, tabID)
	}
}

// collectClearPermissionTimeoutsLocked（须持 o.mu）。
func (o *Orchestrator) collectClearPermissionTimeoutsLocked(tabID string, act *teardownActions) {
	if o.OnQuestionsCleared != nil {
		act.clearQuestionTabs = append(act.clearQuestionTabs, tabID)
	}
	m := o.pendingPerms.Get(tabID)
	if m == nil {
		return
	}
	for _, rid := range o.pendingPermOrder[tabID] {
		if pt := m[rid]; pt != nil {
			pt.t.Stop()
		}
	}
	o.pendingPerms.Delete(tabID)
	delete(o.pendingPermOrder, tabID)
}

func (o *Orchestrator) clearPermissionTimeouts(tabID string) {
	o.mu.Lock()
	var act teardownActions
	o.collectClearPermissionTimeoutsLocked(tabID, &act)
	o.mu.Unlock()
	act.run(o)
}
