package harness

// orchestrator_idle.go：空闲回收、换账号 / 升级时重启长驻进程。

import (
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func (o *Orchestrator) startIdleSweepLocked() {
	if o.idleTimer != nil || o.idleReclaimMs <= 0 || o.disposed {
		return
	}
	interval := time.Duration(cli.SweepIntervalMs(o.idleReclaimMs)) * time.Millisecond
	if interval <= 0 {
		interval = time.Millisecond
	}
	var tm *time.Timer
	tm = time.AfterFunc(interval, func() {
		o.mu.Lock()
		active := !o.disposed && o.idleTimer == tm && o.idleReclaimMs > 0
		if active {
			nextInterval := time.Duration(cli.SweepIntervalMs(o.idleReclaimMs)) * time.Millisecond
			if nextInterval <= 0 {
				nextInterval = time.Millisecond
			}
			tm.Reset(nextInterval)
		}
		o.mu.Unlock()
		if !active {
			return
		}
		o.ReclaimIdle(nowMs())
	})
	o.idleTimer = tm
}

func (o *Orchestrator) stopIdleSweepLocked() {
	if o.idleTimer != nil {
		o.idleTimer.Stop()
		o.idleTimer = nil
	}
}

// SetIdleReclaimMs = setIdleReclaimMs。
func (o *Orchestrator) SetIdleReclaimMs(ms float64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.idleReclaimMs = cli.ResolveIdleReclaimMs(&ms, nil)
	o.stopIdleSweepLocked()
	// 任一种长驻会话在就重开（只看 claude 时，只有 codex / acp 会话的进程改设置后就不再回收）
	if len(o.live.claude) > 0 || len(o.live.acp) > 0 || len(o.live.codex) > 0 {
		o.startIdleSweepLocked()
	}
}

func (o *Orchestrator) tabBusyLocked(id string) bool {
	s := o.tabLocked(id).Get("status")
	return s == "running" || s == "queued"
}

// ReclaimIdle = reclaimIdle(now)。
func (o *Orchestrator) ReclaimIdle(now float64) []string {
	o.mu.Lock()
	ms := o.idleReclaimMs
	o.mu.Unlock()
	return o.reclaimIdle(now, ms)
}

// MemoryReclaimIdleMs：内存紧张时空闲多久的标签就回收（刚答完、用户可能马上接着问的不动）
const MemoryReclaimIdleMs = 60_000

// ReclaimIdleNow：内存紧张时立刻回收空闲的 CLI 进程（会话留着，下一条消息照常接上；与空闲回收同一套条件：
// 没在跑、没有待审批、没有后台任务、能续上会话），不等设置里的空闲时间。返回回收的标签。
func (o *Orchestrator) ReclaimIdleNow() []string { return o.reclaimIdle(nowMs(), MemoryReclaimIdleMs) }

func (o *Orchestrator) reclaimIdle(now, idleMs float64) []string {
	type codexCheck struct {
		id  string
		drv *drivers.AppServerDriver
	}
	o.mu.Lock()
	var codexChecks []codexCheck
	for _, id := range o.live.codexOrder {
		if cl := o.live.codex[id]; cl != nil {
			codexChecks = append(codexChecks, codexCheck{id: id, drv: cl.driver})
		}
	}
	o.mu.Unlock()

	codexBgActive := map[string]bool{}
	for _, cc := range codexChecks {
		if cc.drv != nil && cc.drv.HasActiveChildren() {
			codexBgActive[cc.id] = true
		}
	}

	sbxStatus := o.SandboxStatus()
	var td teardownActions
	var eff changedEffect
	var picked []string

	o.mu.Lock()
	cands := []cli.IdleCandidate{}
	for _, id := range o.live.acpOrder {
		gl := o.live.acp[id]
		cands = append(cands, cli.IdleCandidate{ID: id, LastActivityAt: gl.lastActivityAt, TurnActive: gl.turn != nil,
			PermissionPending: len(gl.perms) > 0, TabBusy: o.tabBusyLocked(id), Resumable: truthy(o.tabLocked(id).Get("cliSessionId")) || !gl.used})
	}
	for _, id := range o.live.codexOrder {
		cl := o.live.codex[id]
		cands = append(cands, cli.IdleCandidate{ID: id, LastActivityAt: cl.lastActivityAt, TurnActive: cl.turn != nil,
			PermissionPending: len(cl.perms) > 0, TabBusy: o.tabBusyLocked(id), Resumable: truthy(o.tabLocked(id).Get("cliSessionId")) || !cl.used,
			BackgroundActive: codexBgActive[id]})
	}
	for _, id := range o.live.claudeOrder {
		l := o.live.claude[id]
		cands = append(cands, cli.IdleCandidate{ID: id, LastActivityAt: l.lastActivityAt, TurnActive: l.turn != nil,
			PermissionPending: len(o.pendingPerms.Get(id)) > 0, TabBusy: o.tabBusyLocked(id),
			Resumable: truthy(o.tabLocked(id).Get("cliSessionId")) || l.prewarmed, BackgroundActive: claudeBackgroundActive(l)})
	}
	picked = cli.PickIdle(cands, now, idleMs)
	for _, id := range picked {
		o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
		if truthy(o.tabLocked(id).Get("cliSessionId")) {
			o.dormant[id] = true
		}
		o.d.Logger.Info("harness idle process reclaimed", util.NewObj("tabId", id))
	}
	if len(picked) > 0 {
		eff = o.prepareChangedLocked(sbxStatus)
	}
	if len(o.live.claude) == 0 && len(o.live.acp) == 0 && len(o.live.codex) == 0 {
		o.stopIdleSweepLocked()
	}
	o.mu.Unlock()

	td.run(o)
	if len(picked) > 0 {
		o.flushChanged(eff)
	}
	return picked
}

func (o *Orchestrator) invalidateCatalogLocked(kind string) {
	for _, key := range []string{kind, kind + ":local"} {
		delete(o.modelCatalogs, key)
		o.modelCatalogGen[key]++
		delete(o.modelCatalogInflight, key)
	}
}

// RecycleBackend = recycleBackend(kind, only?)。
func (o *Orchestrator) RecycleBackend(kind string, only func(*util.Obj) bool) {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	o.invalidateCatalogLocked(kind)
	moved := o.adoptScopesLocked(kind)
	var eff changedEffect
	if moved {
		eff = o.prepareChangedLocked(sbxStatus)
	}
	if last, _ := o.lastSettings.Get(kind).(*util.Obj); last != nil && (truthy(last.Get("modelOverride")) || truthy(last.Get("reasoningEffort"))) {
		last.Delete("modelOverride")
		last.Delete("reasoningEffort")
		o.persistLocked()
	}
	// 收集候选标签快照并在锁外调用 only，防止外部回调重入 o.mu
	type snapItem struct {
		id   string
		snap *util.Obj
	}
	var acpSnaps, codexSnaps, claudeSnaps []snapItem
	switch {
	case builtin.UsesAcp(kind):
		for _, id := range o.live.acpOrder {
			if gl := o.live.acp[id]; gl != nil && gl.backend == kind {
				acpSnaps = append(acpSnaps, snapItem{id: id, snap: o.tabLocked(id).Clone()})
			}
		}
	case kind == "codex":
		for _, id := range o.live.codexOrder {
			codexSnaps = append(codexSnaps, snapItem{id: id, snap: o.tabLocked(id).Clone()})
		}
	case kind == "claude":
		for _, id := range o.live.claudeOrder {
			claudeSnaps = append(claudeSnaps, snapItem{id: id, snap: o.tabLocked(id).Clone()})
		}
	}
	o.mu.Unlock()

	if moved {
		o.flushChanged(eff)
	}

	official := func(tab *util.Obj) bool {
		if tab == nil {
			return true
		}
		src := o.sourceOf(tab)
		return (src == "official" || src == "local") && (only == nil || only(tab))
	}
	matchAcp := map[string]bool{}
	for _, s := range acpSnaps {
		if official(s.snap) {
			matchAcp[s.id] = true
		}
	}
	matchCodex := map[string]bool{}
	for _, s := range codexSnaps {
		if official(s.snap) {
			matchCodex[s.id] = true
		}
	}
	matchClaude := map[string]bool{}
	for _, s := range claudeSnaps {
		if official(s.snap) {
			matchClaude[s.id] = true
		}
	}

	var td teardownActions
	o.mu.Lock()
	switch {
	case builtin.UsesAcp(kind):
		for _, id := range append([]string{}, o.live.acpOrder...) {
			gl := o.live.acp[id]
			if gl == nil || gl.backend != kind || !matchAcp[id] {
				continue
			}
			if gl.turn != nil {
				gl.recycleAfterTurn = true
			} else {
				o.collectTeardownAcpLiveLocked(id, &td)
			}
		}
	case kind == "codex":
		for _, id := range append([]string{}, o.live.codexOrder...) {
			cl := o.live.codex[id]
			if cl == nil || !matchCodex[id] {
				continue
			}
			if cl.turn != nil {
				cl.recycleAfterTurn = true
			} else {
				o.collectTeardownCodexLiveLocked(id, &td)
			}
		}
	case kind == "claude":
		for _, id := range append([]string{}, o.live.claudeOrder...) {
			l := o.live.claude[id]
			if l == nil || !matchClaude[id] {
				continue
			}
			if l.turn != nil && !l.turn.settled {
				l.recycleAfterTurn = true
				continue
			}
			o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
		}
		if len(o.live.claude) == 0 {
			o.stopIdleSweepLocked()
		}
	}
	o.mu.Unlock()
	td.run(o)
}

// RestartForUpgrade = restartForUpgrade。
func (o *Orchestrator) RestartForUpgrade(kind string) (restarted, deferred int) {
	sbxStatus := o.SandboxStatus()
	var td teardownActions
	o.mu.Lock()
	o.invalidateCatalogLocked(kind)
	switch {
	case builtin.UsesAcp(kind):
		for _, id := range append([]string{}, o.live.acpOrder...) {
			gl := o.live.acp[id]
			if gl.backend != kind {
				continue
			}
			if gl.turn != nil {
				gl.recycleAfterTurn = true
				deferred++
			} else {
				o.collectTeardownAcpLiveLocked(id, &td)
				restarted++
			}
		}
	case kind == "codex":
		for _, id := range append([]string{}, o.live.codexOrder...) {
			if cl := o.live.codex[id]; cl.turn != nil {
				cl.recycleAfterTurn = true
				deferred++
			} else {
				o.collectTeardownCodexLiveLocked(id, &td)
				restarted++
			}
		}
	case kind == "claude":
		for _, id := range append([]string{}, o.live.claudeOrder...) {
			if l := o.live.claude[id]; l.turn != nil && !l.turn.settled {
				l.recycleAfterTurn = true
				deferred++
			} else {
				o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
				restarted++
			}
		}
		if len(o.live.claude) == 0 {
			o.stopIdleSweepLocked()
		}
	}
	o.mu.Unlock()
	td.run(o)
	if restarted > 0 || deferred > 0 {
		o.d.Logger.Info("cli upgraded: restarting sessions at idle", util.NewObj("kind", kind, "restarted", restarted, "deferred", deferred))
	}
	return
}

// BusyTurns = busyTurns。
func (o *Orchestrator) BusyTurns(kind string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, k := range o.tabs.Keys() {
		if t := o.tabLocked(k); t.Get("backend") == kind && t.Get("status") == "running" {
			n++
		}
	}
	return n
}

// RecycleDefaultAccount = recycleDefaultAccount。
func (o *Orchestrator) RecycleDefaultAccount(kind string) {
	o.RecycleBackend(kind, func(t *util.Obj) bool {
		return o.sourceOf(t) == "official" && !truthy(t.Get("accountId"))
	})
}

// OfficialAccountTabs = officialAccountTabs（nil = null）。
func (o *Orchestrator) OfficialAccountTabs(kind string) []any {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := []any{}
	for _, k := range o.tabs.Keys() {
		if k == MainTabID {
			continue
		}
		t := o.tabLocked(k)
		if t == nil || t.Get("backend") != kind || o.sourceOf(t) != "official" {
			continue
		}
		aid := t.Get("accountId")
		pinned := false
		if s, ok := aid.(string); ok && s != "" && !strings.HasPrefix(s, "local-") {
			pinned = true
		}
		status := t.Get("status")
		if pinned || status == "running" || status == "queued" {
			out = append(out, aid)
		}
	}
	return out
}

// SetTabAccount = setTabAccount(id, accountId|null)。
func (o *Orchestrator) SetTabAccount(id string, accountID *string) *util.Obj {
	sbxStatus := o.SandboxStatus()
	var backend, sid string
	var accPtr *string
	var noteSession bool
	var unchangedSnap *util.Obj

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		backend = str(tab, "backend")
		if !isAccountBackend(backend) {
			throw(i18n.T("electron.common.this-coding-assistant-has-no-official-accounts"))
		}
		var next any
		if accountID != nil && *accountID != "" {
			next = *accountID
		}
		if tab.Get("accountId") == next {
			unchangedSnap = tab.Clone()
			return
		}
		tab.Set("accountId", next)
		if s, _ := tab.Get("cliSessionId").(string); s != "" && o.sourceOf(tab) == "official" && !cli.LauncherManagesLogin(backend) {
			sid = s
			accPtr = strP(tab, "accountId")
			noteSession = true
		}
	}()
	if unchangedSnap != nil {
		return unchangedSnap
	}
	if noteSession {
		if n, ok := o.d.Accounts.(ports.AccountSessionNoter); ok && o.d.Accounts != nil {
			n.NoteSession(backend, sid, accPtr)
		}
	}
	o.RecycleBackend(backend, func(x *util.Obj) bool { return x.Get("id") == id })
	var eff changedEffect
	var res *util.Obj
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		eff = o.prepareChangedLocked(sbxStatus)
		res = tab.Clone()
	}()
	o.flushChanged(eff)
	return res
}

// LauncherChanged applies saved launcher or account-source changes to live state and catalogs.
func (o *Orchestrator) LauncherChanged(kind string, prev, next cli.LauncherSettings) {
	if !isAccountBackend(kind) || prev == next {
		return
	}
	if prev.AccountSource == next.AccountSource && prev.Enabled == next.Enabled && (!next.Enabled || prev.Command == next.Command) {
		return
	}
	if prev.AccountSource != next.AccountSource {
		o.mu.Lock()
		for _, k := range o.tabs.Keys() {
			if k == MainTabID {
				continue
			}
			t := o.tabLocked(k)
			if t == nil || str(t, "backend") != kind || o.sourceOf(t) != "official" {
				continue
			}
			if next.AccountSource == "local" {
				t.Delete("accountId")
			} else if next.AccountSource == "nomi" && !truthy(t.Get("accountId")) {
				o.adoptScopeLocked(t)
			}
			msgs := o.tabMessagesLocked(k)
			if t.Get("status") != "running" && (truthy(t.Get("cliSessionId")) || len(msgs) > 0) {
				t.Set("cliSessionId", nil)
				o.setCarriedLocked(t, msgs, str(t, "cwd"))
			}
		}
		o.mu.Unlock()
	}
	o.RecycleBackend(kind, nil)
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	eff := o.prepareChangedLocked(sbxStatus)
	o.mu.Unlock()
	o.flushChanged(eff)
	o.post("harness.changed", o.State())
}
