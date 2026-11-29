package harness

import (
	"errors"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 各后端长驻会话的分工：
//   orchestrator_claude.go    Claude Code
//   orchestrator_acp.go       Gemini / Grok / 其余内置 ACP 助手
//   orchestrator_codex.go     Codex
//   orchestrator_dsh_grok.go  dsh / grok / spawnCollect
// sendTab / cancelTab / dispose / 回收只经下列方法签名调用；
// 所有 run* 返回 *util.Future[*util.Obj]（HarnessSendResult），rejection = error / util.JSError。

// liveState：各后端长驻会话表（Map<tabId, …>，插入序见 *Order），由 Orchestrator.mu 保护。
type liveState struct {
	claude map[string]*claudeLiveSession
	acp    map[string]*acpLiveSession
	codex  map[string]*codexLiveSession
	// 插入序（[...map.keys()] 用）
	claudeOrder, acpOrder, codexOrder []string
	// claudeStarting = claudeStarting（第三方标签登记绑定后才拉起的进程）
	claudeStarting map[string]*util.Future[*claudeLiveSession]
	// codexAppUnavailable / grokAcpUnavailable：app-server / ACP 不可用，退回每轮一个进程
	codexAppUnavailable, grokAcpUnavailable bool
}

func (l *liveState) init() {
	l.claude = map[string]*claudeLiveSession{}
	l.acp = map[string]*acpLiveSession{}
	l.codex = map[string]*codexLiveSession{}
	l.claudeStarting = map[string]*util.Future[*claudeLiveSession]{}
}

func delOrder(s []string, id string) []string {
	for i, x := range s {
		if x == id {
			return append(s[:i:i], s[i+1:]...)
		}
	}
	return s
}

// setClaude / delClaude 等维持 Map 插入序。
func (l *liveState) setClaude(id string, v *claudeLiveSession) {
	if _, ok := l.claude[id]; !ok {
		l.claudeOrder = append(l.claudeOrder, id)
	}
	l.claude[id] = v
}
func (l *liveState) delClaude(id string) {
	delete(l.claude, id)
	l.claudeOrder = delOrder(l.claudeOrder, id)
}
func (l *liveState) setAcp(id string, v *acpLiveSession) {
	if _, ok := l.acp[id]; !ok {
		l.acpOrder = append(l.acpOrder, id)
	}
	l.acp[id] = v
}
func (l *liveState) delAcp(id string) { delete(l.acp, id); l.acpOrder = delOrder(l.acpOrder, id) }
func (l *liveState) setCodex(id string, v *codexLiveSession) {
	if _, ok := l.codex[id]; !ok {
		l.codexOrder = append(l.codexOrder, id)
	}
	l.codex[id] = v
}
func (l *liveState) delCodex(id string) {
	delete(l.codex, id)
	l.codexOrder = delOrder(l.codexOrder, id)
}

type acpCloseReq struct {
	drv          *drivers.AcpDriver
	closeSession bool
}

type autoTurnEffect struct {
	tabID       string
	noteFn      func()
	postPayload *util.Obj
	finish      *finishEffect
}

type finishEffect struct {
	tab          *util.Obj
	ok           bool
	text         string
	errStr       *string
	bg           bool
	dur          float64
	origin       string
	offerPlan    bool
	applyProject bool
	recoverTab   bool
	changed      changedEffect
}

// teardownActions 收集在 Orchestrator.mu 锁内摘除的外部资源清理动作，统一在锁外执行，避免与驱动/子进程产生 AB-BA 死锁或重入。
type teardownActions struct {
	thaws             []*FrozenTab
	clearQuestionTabs []string
	acpPerms          []func()
	acpCloses         []acpCloseReq
	codexPerms        []func()
	codexDrvs         []*drivers.AppServerDriver
	codexRejectTurns  []*codexTurn
	claudeDrvs        []*drivers.StreamJsonDriver
	claudeRejectTurns []*claudeTurnWaiter
	autoEnds          []autoTurnEffect
	extraChildren     []clisdk.ChildLike
	tabPosts          []*util.Obj
	changed           *changedEffect
	abortedMsg        string
}

func (a *teardownActions) mergeChanged(eff changedEffect) {
	if eff.tabsSnap == nil && !eff.startBroadcast {
		return
	}
	if a.changed == nil {
		a.changed = &changedEffect{}
	}
	a.changed.merge(eff)
}

func (a *teardownActions) runCore(o *Orchestrator, dstChanged *changedEffect, dstFinishes *[]*finishEffect) {
	for _, f := range a.thaws {
		thawFrozenProcesses(f)
	}
	if len(a.thaws) > 0 {
		o.writeFrozenDisk()
	}
	for _, tid := range a.clearQuestionTabs {
		if o.OnQuestionsCleared != nil {
			o.OnQuestionsCleared(tid)
		}
	}
	for _, fn := range a.acpPerms {
		fn()
	}
	for _, req := range a.acpCloses {
		if req.closeSession {
			drv := req.drv
			go func() {
				_, _ = drv.CloseSession(1500).Wait()
				drv.Close()
			}()
		} else {
			req.drv.Close()
		}
	}
	for _, fn := range a.codexPerms {
		fn()
	}
	for _, drv := range a.codexDrvs {
		drv.Close()
	}
	for _, drv := range a.claudeDrvs {
		drv.Close()
	}
	for _, ch := range a.extraChildren {
		killTree(ch)
	}
	msg := a.abortedMsg
	if msg == "" {
		msg = i18n.T("electron.common.aborted")
	}
	for _, turn := range a.codexRejectTurns {
		turn.reject(errors.New(msg))
	}
	for _, turn := range a.claudeRejectTurns {
		turn.reject(errors.New(msg))
	}
	for _, p := range a.tabPosts {
		o.post("harness.tabMessage", p)
	}
	for _, ae := range a.autoEnds {
		if ae.noteFn != nil {
			ae.noteFn()
		}
		if ae.postPayload != nil {
			o.post("harness.tabMessage", ae.postPayload)
		}
		if ae.finish != nil {
			dstChanged.merge(ae.finish.changed)
			ae.finish.changed = changedEffect{}
			*dstFinishes = append(*dstFinishes, ae.finish)
		}
	}
	if a.changed != nil {
		dstChanged.merge(*a.changed)
		a.changed = nil
	}
}

func (a *teardownActions) run(o *Orchestrator) {
	var ch changedEffect
	var finishes []*finishEffect
	a.runCore(o, &ch, &finishes)
	for _, fe := range finishes {
		if fe != nil {
			fe.syncBackgroundUnread(o)
			ch.merge(fe.changed)
			fe.changed = changedEffect{}
		}
	}
	o.flushChanged(ch)
	for _, fe := range finishes {
		if fe != nil {
			fe.emitEffects(o)
		}
	}
}

type modeChangeReq struct {
	kind       string // "claude" | "acp"
	tabID      string
	mode       string
	launchMode string
	claudeLive *claudeLiveSession
	acpLive    *acpLiveSession
	change     *modeChange
	modeNow    any
}

type modeChangeActions struct {
	reqs []modeChangeReq
}

func (m *modeChangeActions) run(o *Orchestrator) {
	if m == nil {
		return
	}
	for _, req := range m.reqs {
		switch req.kind {
		case "claude":
			o.runClaudeModeChange(req)
		case "acp":
			o.runAcpModeChange(req)
		}
	}
}
