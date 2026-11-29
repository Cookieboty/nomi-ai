package harness

import "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"

// effectBatch 收集在 Orchestrator.mu 临界区内产生的副作用与状态变更，
// 统一在释放互斥锁后按确定顺序执行，并把多次 changedEffect 收敛为单次 flushChanged。
type effectBatch struct {
	aborts    []*util.AbortController
	taskStops []*taskStopEffect
	removals  []tabRemovalCleanup
	teardown  teardownActions
	modes     modeChangeActions
	finishes  []*finishEffect
	noteFns   []func()
	tabPosts  []*util.Obj
	changed   changedEffect
}

func (b *effectBatch) addAbort(ac *util.AbortController) {
	if ac != nil {
		b.aborts = append(b.aborts, ac)
	}
}

func (b *effectBatch) addChanged(eff changedEffect) {
	b.changed.merge(eff)
}

func (b *effectBatch) addNote(fn func()) {
	if fn != nil {
		b.noteFns = append(b.noteFns, fn)
	}
}

func (b *effectBatch) addTabPost(p *util.Obj) {
	if p != nil {
		b.tabPosts = append(b.tabPosts, p)
	}
}

func (b *effectBatch) addMode(m *modeChangeActions) {
	b.modes.merge(m)
}

func (b *effectBatch) addFinish(f *finishEffect) {
	if f == nil {
		return
	}
	b.changed.merge(f.changed)
	f.changed = changedEffect{}
	b.finishes = append(b.finishes, f)
}

func absorbTeardownChanged(td *teardownActions, dst *changedEffect) {
	if td == nil || dst == nil {
		return
	}
	for i := range td.autoEnds {
		if f := td.autoEnds[i].finish; f != nil {
			dst.merge(f.changed)
			f.changed = changedEffect{}
		}
	}
	if td.changed != nil {
		dst.merge(*td.changed)
		td.changed = nil
	}
}

func (b *effectBatch) addTeardown(td teardownActions) {
	absorbTeardownChanged(&td, &b.changed)
	b.teardown.merge(td)
}

func (b *effectBatch) addRemoval(cl tabRemovalCleanup) {
	absorbTeardownChanged(&cl.td, &b.changed)
	b.removals = append(b.removals, cl)
}

func (b *effectBatch) addTaskStop(ts *taskStopEffect) {
	if ts == nil {
		return
	}
	absorbTeardownChanged(&ts.act, &b.changed)
	b.taskStops = append(b.taskStops, ts)
}

func (b *effectBatch) run(o *Orchestrator) {
	for _, ac := range b.aborts {
		ac.Abort()
	}
	for _, ts := range b.taskStops {
		ts.run(o)
	}
	for i := range b.removals {
		b.removals[i].run(o)
	}
	b.teardown.runCore(o, &b.changed, &b.finishes)
	for _, fn := range b.noteFns {
		fn()
	}
	b.modes.run(o)
	for _, p := range b.tabPosts {
		o.post("harness.tabMessage", p)
	}
	for _, fe := range b.finishes {
		if fe != nil {
			fe.syncBackgroundUnread(o)
			b.changed.merge(fe.changed)
			fe.changed = changedEffect{}
		}
	}
	o.flushChanged(b.changed)
	for _, fe := range b.finishes {
		if fe != nil {
			fe.emitEffects(o)
		}
	}
}

// recordChangedLocked 在持锁状态下向 dst 原地累加状态变更，避免直接赋值覆盖早先的 startBroadcast。
func (o *Orchestrator) recordChangedLocked(dst *changedEffect, sbxStatus string) {
	if dst == nil {
		return
	}
	dst.merge(o.prepareChangedLocked(sbxStatus))
}

func (m *modeChangeActions) merge(next *modeChangeActions) {
	if m == nil || next == nil || len(next.reqs) == 0 {
		return
	}
	m.reqs = append(m.reqs, next.reqs...)
}

func (a *teardownActions) merge(src teardownActions) {
	a.thaws = append(a.thaws, src.thaws...)
	a.clearQuestionTabs = append(a.clearQuestionTabs, src.clearQuestionTabs...)
	a.acpPerms = append(a.acpPerms, src.acpPerms...)
	a.acpCloses = append(a.acpCloses, src.acpCloses...)
	a.codexPerms = append(a.codexPerms, src.codexPerms...)
	a.codexDrvs = append(a.codexDrvs, src.codexDrvs...)
	a.codexRejectTurns = append(a.codexRejectTurns, src.codexRejectTurns...)
	a.claudeDrvs = append(a.claudeDrvs, src.claudeDrvs...)
	a.claudeRejectTurns = append(a.claudeRejectTurns, src.claudeRejectTurns...)
	a.autoEnds = append(a.autoEnds, src.autoEnds...)
	a.extraChildren = append(a.extraChildren, src.extraChildren...)
	a.tabPosts = append(a.tabPosts, src.tabPosts...)
	if src.changed != nil {
		a.mergeChanged(*src.changed)
	}
	if a.abortedMsg == "" && src.abortedMsg != "" {
		a.abortedMsg = src.abortedMsg
	}
}

func (e *autoTurnEffect) run(o *Orchestrator) {
	if e == nil {
		return
	}
	if e.noteFn != nil {
		e.noteFn()
	}
	if e.postPayload != nil {
		o.post("harness.tabMessage", e.postPayload)
	}
	if e.finish != nil {
		e.finish.run(o)
	}
}

func (e *finishEffect) syncBackgroundUnread(o *Orchestrator) {
	if e == nil || e.tab == nil || e.bg || o.appFocused() {
		return
	}
	// 窗口不在前台：在锁外补计 unread（注意仅当 activeTabID == id 且 !appFocused 时）
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	id := str(e.tab, "id")
	if tab := o.tabLocked(id); tab != nil && o.activeTabID == id {
		e.bg = true
		if id != MainTabID {
			tab.Set("unread", jsToNumber(tab.Get("unread"))+1)
			o.recordChangedLocked(&e.changed, sbxStatus)
		}
	}
	o.mu.Unlock()
}

func (e *finishEffect) emitEffects(o *Orchestrator) {
	if e == nil || e.tab == nil {
		return
	}
	id := str(e.tab, "id")
	if e.recoverTab {
		go o.RecoverDelegatedTab(id, false)
	}
	if e.applyProject {
		go o.applyPendingProject(id)
	}
	o.events.Emit("tab-finished", TabFinished{TabID: id, Title: str(e.tab, "title"), Backend: str(e.tab, "backend"), Ok: e.ok, Text: e.text,
		Error: e.errStr, Background: e.bg, DurationMs: e.dur, Origin: e.origin})
	if e.offerPlan {
		o.offerExecutePlan(e.tab)
	}
}

func (e *finishEffect) run(o *Orchestrator) {
	if e == nil {
		return
	}
	e.syncBackgroundUnread(o)
	o.flushChanged(e.changed)
	e.emitEffects(o)
}
