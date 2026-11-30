package harness

// Codex（app-server 长驻会话 / exec 每轮一个进程）。

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/codex"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/gemini"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// compactCommand：用户输入的 `/compact`，Codex（app-server）与 Grok（ACP）改发各自的
// 压缩请求，不当作消息发给模型。两家的压缩请求都不带压缩说明，`/compact` 后面的参数忽略。
var compactCommand = regexp.MustCompile(`^/compact(?:\s|$)`)

func isCompactCommand(prompt string) bool {
	return compactCommand.MatchString(strings.TrimSpace(prompt))
}

// codexTurn = CodexTurn。
type codexTurn struct {
	events       []*util.Obj
	text         string
	breaks       []float64
	lastError    *string
	settled      bool
	resolve      func(*util.Obj)
	reject       func(error)
	chatRoot     string
	imageAliases ImageAliases
	// compact：手动压缩（thread/compact/start），没有正文时显示「已压缩上下文」
	compact bool
}

// codexLiveSession = CodexLiveSession。
type codexLiveSession struct {
	child         *gatedChild
	driver        *drivers.AppServerDriver
	threadID      *string
	cwd           string
	model, effort *string
	launchSig     string
	// sandboxed：进程包在 Nomi 的沙箱里（Codex 自己的沙箱要关掉，策略用 dangerFullAccess）
	sandboxed        bool
	turn             *codexTurn
	perms            map[string]func(*bool)
	permOrder        []string
	questions        map[string]func(*util.Obj, bool)
	lastActivityAt   float64
	ready            *util.Future[struct{}]
	recycleAfterTurn bool
	used             bool
}

func (l *codexLiveSession) setPermLocked(id string, f func(*bool)) {
	if _, ok := l.perms[id]; !ok {
		l.permOrder = append(l.permOrder, id)
	}
	l.perms[id] = f
}
func (l *codexLiveSession) delPermLocked(id string) {
	delete(l.perms, id)
	l.permOrder = delOrder(l.permOrder, id)
}
func (l *codexLiveSession) takePermsLocked() []func() {
	var out []func()
	for _, id := range append([]string{}, l.permOrder...) {
		if f := l.perms[id]; f != nil {
			fn := f
			out = append(out, func() { fn(nil) })
		}
	}
	return out
}

func (l *codexLiveSession) setQuestionLocked(id string, f func(*util.Obj, bool)) {
	if l.questions == nil {
		l.questions = map[string]func(*util.Obj, bool){}
	}
	l.questions[id] = f
}
func (l *codexLiveSession) delQuestionLocked(id string) { delete(l.questions, id) }

// CodexTurnRef = runCodexTurn 的 onTurn 回调参数。
type CodexTurnRef struct{ SessionID, TurnID string }

// appServerExited = 'app-server process exited'。
const appServerExited = "app-server process exited"

func (o *Orchestrator) runCodexTurn(tab *util.Obj, prompt string, signal *util.AbortSignal, staged []cli.NormalizedImage, onTurn func(CodexTurnRef)) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		if o.usesCodexApp() {
			r, err := o.runCodexLive(tab, prompt, signal, staged, onTurn).Wait()
			if err == nil {
				return r, nil
			}
			var ua *acpUnavailableError
			if !errors.As(err, &ua) || ua != err || signal.Aborted() {
				return nil, err
			}
			o.mu.Lock()
			o.live.codexAppUnavailable = true
			o.mu.Unlock()
			o.d.Logger.Warn("harness codex app-server unavailable, falling back to codex exec", err)
		}
		return o.runCodex(tab, prompt, staged).Wait()
	})
}

func (o *Orchestrator) usesCodexAppLocked() bool {
	return o.d.CodexAppServer && !o.live.codexAppUnavailable
}

func (o *Orchestrator) usesCodexApp() bool {
	o.mu.Lock()
	v := o.usesCodexAppLocked()
	o.mu.Unlock()
	return v
}

func (o *Orchestrator) ensureCodexLive(tab *util.Obj, signal *util.AbortSignal) *util.Future[*codexLiveSession] {
	return util.AsyncFuture(func() (*codexLiveSession, error) {
		id := str(tab, "id")
		o.mu.Lock()
		existing := o.live.codex[id]
		curTab := o.tabLocked(id)
		tabSnap := tab.Clone()
		if curTab != nil {
			tabSnap = curTab.Clone()
		}
		var existingCwd, existingSig string
		var existingReady *util.Future[struct{}]
		var existingDrv *drivers.AppServerDriver
		if existing != nil {
			existingCwd = existing.cwd
			existingSig = existing.launchSig
			existingReady = existing.ready
			existingDrv = existing.driver
		}
		o.mu.Unlock()

		launch := o.launchFor(tabSnap)
		if existing != nil && existingCwd == str(tabSnap, "cwd") && existingSig == launch.sig && !existingDrv.Closed() {
			if _, err := existingReady.Wait(); err != nil {
				return nil, err
			}
			return existing, nil
		}
		if existing != nil {
			o.teardownCodexLive(id)
		}
		spawnLaunch, err := o.bindTabLaunch(tabSnap, launch).Wait()
		if err != nil {
			return nil, err
		}
		bin, prefix := resolveSessionBin("codex", launch.official)
		if bin == "" {
			throw(i18n.T("electron.common.codex-not-found-set-nomi-use-mock-cli"))
		}
		useNode := IsScript(bin)
		tabCwd := str(tabSnap, "cwd")
		o.checkCwd(tabCwd)
		argv := append(append([]string{"app-server"}, launch.args...), o.codexComputerArgs(tabSnap)...)
		cmd, args := bin, append(prefix, argv...)
		if useNode {
			cmd, args = nodeExecPath(), append([]string{bin}, args...)
		}
		sandboxed := o.SandboxActive()
		child := gate(o.spawnCLI(tabSnap, cmd, args, tabCwd, o.taskEnv(tabSnap, o.childEnv(useNode, spawnLaunch, nil))))
		o.watchTabRelease(tabSnap, child)
		child.OnStderr(func(c string) { o.d.Logger.Warn("harness codex stderr", clisdk.Slice0(c, 500)) })
		driver := drivers.NewAppServerDriver(drivers.AppServerDriverOptions{
			Child:              child,
			PermissionIDPrefix: sp("codex-perm-"),
			RPC:                rpc.ConnectionOptions{TimeoutMessage: gemini.AcpTimeoutMessage},
			Kill:               killTree,
			MapItem: func(phase string, item drivers.Json) []drivers.Json {
				x := drivers.CodexExecItem(item)
				if x == nil {
					return []drivers.Json{}
				}
				typ := "item.completed"
				if phase == "started" {
					typ = "item.started"
				}
				out := []drivers.Json{}
				for _, e := range codex.ParseLine(util.Stringify(util.NewObj("type", typ, "item", x))) {
					if e.Get("type") != "done" {
						out = append(out, e)
					}
				}
				return out
			},
		})
		readyFuture := util.NewFuture[struct{}]()
		live := &codexLiveSession{
			child: child, driver: driver, cwd: tabCwd, launchSig: spawnLaunch.sig, sandboxed: sandboxed,
			perms: map[string]func(*bool){}, questions: map[string]func(*util.Obj, bool){},
			lastActivityAt: nowMs(), ready: readyFuture,
		}
		driver.On(func(e clisdk.SessionEvent) {
			o.mu.Lock()
			live.lastActivityAt = nowMs()
			hasTurn := live.turn != nil
			o.mu.Unlock()
			if e.Get("kind") == "harness" && truthy(e.Get("child")) {
				o.onCodexChildEvent(id, live, util.AsObj(e.Get("event")))
				return
			}
			if e.Get("kind") == "harness" && !truthy(e.Get("child")) {
				if ev := util.AsObj(e.Get("event")); ev != nil && ev.Get("type") == "session-info" {
					if title := util.JSTrim(jsStr(ev.Get("title"))); title != "" {
						o.applyTabNativeTitle(id, title)
					}
					return
				}
			}
			if e.Get("kind") == "harness" && truthy(e.Get("turnId")) && hasTurn {
				o.onCodexEvents(id, live, []*util.Obj{util.AsObj(e.Get("event"))})
			}
			if e.Get("kind") == "question" {
				pid := jsStr(e.Get("id"))
				qfn := func(body *util.Obj, cancel bool) {
					o.mu.Lock()
					live.delQuestionLocked(pid)
					o.mu.Unlock()
					driver.RespondQuestion(pid, body, cancel)
				}
				o.mu.Lock()
				live.setQuestionLocked(pid, qfn)
				o.mu.Unlock()
				if o.QuestionHook != nil {
					o.QuestionHook(id, util.NewObj("type", "question", "protocol", "codex",
						"id", pid, "method", e.Get("method"), "params", e.Get("params")))
					return
				}
				qfn(nil, true)
				return
			}
			if e.Get("kind") != "permission" {
				return
			}
			pid := jsStr(e.Get("id"))
			o.mu.Lock()
			live.setPermLocked(pid, func(allow *bool) {
				o.mu.Lock()
				live.delPermLocked(pid)
				o.mu.Unlock()
				dec := "cancel"
				if allow != nil {
					dec = "deny"
					if *allow {
						dec = "allow"
					}
				}
				driver.RespondPermission(pid, util.NewObj("decision", dec))
			})
			o.mu.Unlock()
			var summary any
			if req := util.AsObj(e.Get("request")); req != nil {
				summary = req.Get("summary")
			}
			o.onCodexEvents(id, live, []*util.Obj{
				WithPermissionExpiry(util.NewObj("type", "permission", "id", pid, "summary", summary), o.PermissionTimeoutMs(id)),
			})
		})
		child.OnClose(func(*int, string) {
			o.mu.Lock()
			if o.live.codex[id] == live {
				o.live.delCodex(id)
			}
			var act teardownActions
			o.collectClearPermissionTimeoutsLocked(id, &act)
			act.codexPerms = append(act.codexPerms, live.takePermsLocked()...)
			turn := live.turn
			live.turn = nil
			var rejectTurn *codexTurn
			var rejectMsg string
			if turn != nil && !turn.settled {
				turn.settled = true
				rejectTurn = turn
				rejectMsg = i18n.T("electron.common.the-codex-process-exited")
				if turn.lastError != nil {
					rejectMsg = *turn.lastError
				}
			}
			o.mu.Unlock()
			act.run(o)
			if rejectTurn != nil {
				rejectTurn.reject(errors.New(rejectMsg))
			}
		})
		o.mu.Lock()
		o.live.setCodex(id, live)
		delete(o.dormant, id)
		o.startIdleSweepLocked()
		var resume *string
		if s, ok := tabSnap.Get("cliSessionId").(string); ok {
			resume = &s
		}
		o.mu.Unlock()

		startErr := func() error {
			if _, err := driver.Start(clisdk.StartOptions{Cwd: tabCwd, ResumeID: resume, Signal: signal}).Wait(); err != nil {
				return err
			}
			o.mu.Lock()
			live.threadID = driver.ThreadID
			o.mu.Unlock()
			if title := util.JSTrim(driver.SessionTitle); title != "" {
				o.applyTabNativeTitle(id, title)
			}
			return nil
		}()
		readyFuture.Settle(struct{}{}, startErr)
		if startErr != nil {
			o.teardownCodexLive(id)
			if signal.Aborted() {
				return nil, withCause(i18n.T("electron.common.aborted"), startErr)
			}
			if startErr.Error() == rpc.RPCExited {
				return nil, &acpUnavailableError{i18n.T("electron.common.codex-could-not-start-the-app-server"), startErr}
			}
			return nil, withCause(rpc.InnermostMessage(startErr.Error()), startErr)
		}
		return live, nil
	})
}

func (o *Orchestrator) runCodexLive(tab *util.Obj, prompt string, signal *util.AbortSignal, staged []cli.NormalizedImage, onTurn func(CodexTurnRef)) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		id := str(tab, "id")
		live, err := o.ensureCodexLive(tab, signal).Wait()
		if err != nil {
			return nil, err
		}
		want := o.effectiveOverrides(tab)
		catalog := o.cachedCatalog("codex")
		var defaultModel *string
		if catalog != nil {
			if s, ok := util.AsObj(catalog.Get("defaultModel")).Get("id").(string); ok {
				defaultModel = &s
			}
		}
		o.mu.Lock()
		liveModel := live.model
		liveEffort := live.effort
		o.mu.Unlock()
		var model, effort *string
		if !eqStrP(liveModel, want.model) {
			model = want.model
			if model == nil {
				model = defaultModel
			}
		}
		if !eqStrP(liveEffort, want.effort) || model != nil {
			effort = want.effort
			if effort == nil && catalog != nil {
				target := want.model
				if target == nil {
					target = defaultModel
				}
				models, _ := catalog.Get("models").([]any)
				for _, m := range models {
					mo := util.AsObj(m)
					if (target == nil && mo.Get("id") == nil) || (target != nil && mo.Get("id") == *target) {
						if s, ok := mo.Get("defaultEffort").(string); ok {
							effort = &s
						}
						break
					}
				}
			}
		}
		if (!eqStrP(liveModel, want.model) && (model == nil || *model == "")) || (!eqStrP(liveEffort, want.effort) && (effort == nil || *effort == "")) {
			o.teardownCodexLive(id)
			if live, err = o.ensureCodexLive(tab, signal).Wait(); err != nil {
				return nil, err
			}
		}
		if _, err := o.syncTabBinding(tab).Wait(); err != nil {
			return nil, err
		}
		if signal.Aborted() {
			return nil, errors.New(i18n.T("electron.common.aborted"))
		}
		o.mu.Lock()
		if live.turn != nil {
			o.mu.Unlock()
			return nil, errors.New(i18n.T("electron.common.previous-turn-still-running"))
		}
		compact := isCompactCommand(prompt) && len(staged) == 0
		tidPtr := live.threadID
		o.mu.Unlock()

		// 还没有线程：没有可压缩的内容（不为它新建空线程）
		if compact && (tidPtr == nil || *tidPtr == "") {
			return nil, errors.New(i18n.T("electron.common.nothing-to-compact-yet"))
		}
		if tidPtr == nil || *tidPtr == "" {
			tid, e := live.driver.EnsureThread(str(tab, "cwd")).Wait()
			if e != nil {
				if e.Error() == "app-server returned no thread" {
					return nil, withCause(i18n.T("electron.common.codex-did-not-return-a-session"), e)
				}
				return nil, e
			}
			o.mu.Lock()
			live.threadID = &tid
			tidPtr = live.threadID
			o.mu.Unlock()
			if title := util.JSTrim(live.driver.SessionTitle); title != "" {
				o.applyTabNativeTitle(id, title)
			}
		}
		if signal.Aborted() {
			return nil, errors.New(i18n.T("electron.common.aborted"))
		}
		if tidPtr != nil {
			o.bindRunningSession(tab, *tidPtr)
		}
		text := prompt
		if tab.Get("permissionMode") == "plan" {
			p, _ := cli.PlanPromptPrefix("codex")
			text = p + prompt
		}
		chatRoot := filepath.Join(filepath.Dir(o.d.Root), "chat")
		p := util.NewFuture[*util.Obj]()
		turn := &codexTurn{
			events: []*util.Obj{}, breaks: []float64{}, resolve: p.Resolve, reject: p.Reject,
			chatRoot: chatRoot, imageAliases: LoadImageAliases(chatRoot), compact: compact,
		}
		o.mu.Lock()
		live.used = true
		live.lastActivityAt = nowMs()
		live.turn = turn
		codexNet := o.codexNetwork
		o.mu.Unlock()

		params := util.NewObj("cwd", str(tab, "cwd"))
		params.Assign(drivers.CodexTurnPolicy(str(tab, "permissionMode"), codexNet, live.sandboxed, o.extraDirs(tab)))
		if model != nil && *model != "" {
			params.Set("model", *model)
		}
		if effort != nil && *effort != "" {
			params.Set("effort", *effort)
		}
		in := clisdk.TurnInput{Text: text, Params: params}
		if len(staged) > 0 {
			in.Blocks = cli.CodexTurnInput(text, staged)
		}
		// 手动压缩：thread/compact/start 也是一轮（turn/started → contextCompaction → turn/completed）
		var sent *util.Future[clisdk.TurnResult]
		if compact {
			sent = live.driver.Compact()
		} else {
			sent = live.driver.Send(in)
		}
		go func() {
			r, e := sent.Wait()
			if e == nil {
				// turn/start 已被接受：覆盖已下发（压缩请求不带模型 / 档位，留到下一轮下发）
				o.mu.Lock()
				if !compact {
					live.model = want.model
					live.effort = want.effort
				}
				tidP := live.threadID
				o.mu.Unlock()
				if tid, ok := r.Get("cliTurnId").(string); ok && tid != "" && tidP != nil && *tidP != "" && onTurn != nil {
					onTurn(CodexTurnRef{SessionID: *tidP, TurnID: tid})
				}
				o.finishCodexTurn(id, live, turn, r)
				return
			}
			o.mu.Lock()
			if live.turn == turn {
				live.turn = nil
			}
			if turn.settled {
				o.mu.Unlock()
				return
			}
			turn.settled = true
			msg := e.Error()
			if msg == appServerExited {
				o.turnExits[id] = true
				m := i18n.T("electron.common.the-codex-process-exited")
				if turn.lastError != nil {
					m = *turn.lastError
				}
				o.mu.Unlock()
				p.Reject(errors.New(m))
			} else {
				o.mu.Unlock()
				p.Reject(errors.New(rpc.InnermostMessage(msg)))
			}
		}()
		return p.Wait()
	})
}

func (o *Orchestrator) onCodexEvents(tabID string, live *codexLiveSession, evs []*util.Obj) {
	for _, raw := range evs {
		ev := WithPermissionExpiry(clisdk.StampEvent(raw, nowMs()), o.PermissionTimeoutMs(tabID))
		if ev.Get("type") == "user-message" {
			o.receiveUserImages(tabID, ev)
			continue
		}
		ev = o.normalizeImageEvent(tabID, ev)
		o.mu.Lock()
		turn := live.turn
		if turn != nil {
			if ev.Get("type") == "tool" && truthy(ev.Get("output")) {
				MaterializeGeneratedImages(jsStr(ev.Get("output")), o.home, turn.chatRoot, turn.imageAliases)
				turn.text = RewriteGeneratedImageLinks(turn.text, turn.imageAliases)
			}
			if t := ev.Get("type"); t == "text-delta" || t == "text" {
				old := jsStr(ev.Get("text"))
				if nt := RewriteGeneratedImageLinks(old, turn.imageAliases); nt != old {
					ev = ev.Clone()
					ev.Set("text", nt)
				}
			}
			turn.text, turn.breaks, ev = cli.FoldAssistantEvent(turn.text, turn.breaks, ev)
			if ev.Get("type") != "text-delta" {
				turn.events = append(turn.events, ev)
			}
			if ev.Get("type") == "error" {
				turn.lastError = sp(jsStr(ev.Get("message")))
			}
		}
		if ev.Get("type") == "permission" {
			ev = MarkApprovePlanIfExit(ev)
		}
		o.mu.Unlock()

		o.emitEvent(tabID, ev)
		if ev.Get("type") == "permission" {
			reqID := jsStr(ev.Get("id"))
			o.mu.Lock()
			o.armPermissionTimeoutLocked(tabID, reqID)
			tab := o.tabLocked(tabID)
			var title any = "Codex"
			if tab != nil && tab.Get("title") != nil {
				title = tab.Get("title")
			}
			active := o.activeTabID
			o.mu.Unlock()
			pev := ev
			notify := func() {
				o.events.Emit("permission-needed", util.NewObj(
					"tabId", tabID, "title", title, "backend", "codex", "summary", pev.Get("summary"),
					"background", active != tabID || !o.appFocused()))
			}
			if pev.Get("kind") == "approve-plan" {
				notify()
			} else {
				o.allowIfBypass(tabID, reqID, notify)
			}
		}
	}
}

func (o *Orchestrator) finishCodexTurn(tabID string, live *codexLiveSession, turn *codexTurn, r *util.Obj) {
	o.mu.Lock()
	if live.turn == turn {
		live.turn = nil
	}
	live.lastActivityAt = nowMs()
	var act teardownActions
	o.collectClearPermissionTimeoutsLocked(tabID, &act)
	act.codexPerms = append(act.codexPerms, live.takePermsLocked()...)
	if turn.settled {
		o.mu.Unlock()
		act.run(o)
		return
	}
	turn.settled = true
	turnText := turn.text
	turnBreaks := append([]float64{}, turn.breaks...)
	turnEvents := append([]*util.Obj{}, turn.events...)
	turnLastErr := turn.lastError
	turnCompact := turn.compact
	imageAliases := turn.imageAliases
	threadID := live.threadID
	shouldRecycle := live.recycleAfterTurn && o.live.codex[tabID] == live
	o.mu.Unlock()

	act.run(o)

	switch r.Get("stopReason") {
	case "interrupted":
		turn.reject(errors.New(i18n.T("electron.common.aborted")))
	case "failed":
		msg := jsStr(r.Get("error"))
		if !truthy(r.Get("error")) {
			msg = ""
			if turnLastErr != nil {
				msg = *turnLastErr
			}
			if msg == "" {
				msg = i18n.T("electron.common.codex-error")
			}
		}
		turn.reject(errors.New(msg))
	default:
		ev := util.NewObj("type", "done", "text", turnText)
		if threadID != nil {
			ev.Set("sessionId", *threadID)
		}
		if truthy(r.Get("usage")) {
			ev.Set("usage", r.Get("usage"))
		}
		turnEvents = append(turnEvents, ev)
		o.mu.Lock()
		turn.events = turnEvents
		o.mu.Unlock()
		o.emitEvent(tabID, ev)
		text := RewriteGeneratedImageLinks(turnText, imageAliases)
		if text == "" {
			if turnCompact {
				text = i18n.T("electron.common.context-compacted")
			} else {
				text = i18n.T("electron.common.no-text-output")
			}
		}
		res := util.NewObj("text", text, "sessionId", ptrAny(threadID), "events", evsAny(turnEvents))
		if len(turnBreaks) > 0 {
			res.Set("textBreaks", breaksAny(turnBreaks))
		}
		turn.resolve(res)
	}
	if shouldRecycle {
		o.teardownCodexLive(tabID)
	}
}

// interruptCodexTurn：turn/interrupt；宽限期内没结束才拆进程兜底。
func (o *Orchestrator) interruptCodexTurn(id string, live *codexLiveSession, turn *codexTurn) {
	// 先把还挂着的提问按取消写回，再打断这一轮（空 answers 会让模型当成没选、继续做）
	if o.OnQuestionsCleared != nil {
		o.OnQuestionsCleared(id)
	}
	o.mu.Lock()
	perms := live.takePermsLocked()
	o.mu.Unlock()
	for _, fn := range perms {
		fn()
	}
	fallback := func() {
		o.mu.Lock()
		need := o.live.codex[id] == live && live.turn == turn && !turn.settled
		var act teardownActions
		if need {
			o.collectTeardownCodexLiveLocked(id, &act)
		}
		o.mu.Unlock()
		if need {
			act.run(o)
		}
	}
	grace := time.AfterFunc(o.graceMs(o.d.ClaudeInterruptGraceMs, claudeInterruptGraceMs), fallback)
	ip := live.driver.Interrupt()
	go func() {
		_, e := ip.Wait()
		grace.Stop()
		if e != nil {
			fallback()
		}
	}()
}

func (o *Orchestrator) collectTeardownCodexLiveLocked(tabID string, act *teardownActions) {
	live := o.live.codex[tabID]
	if live == nil {
		return
	}
	o.live.delCodex(tabID)
	act.codexPerms = append(act.codexPerms, live.takePermsLocked()...)
	o.collectClearPermissionTimeoutsLocked(tabID, act)
	turn := live.turn
	live.turn = nil
	if live.driver != nil {
		act.codexDrvs = append(act.codexDrvs, live.driver)
	}
	if turn != nil && !turn.settled {
		turn.settled = true
		act.codexRejectTurns = append(act.codexRejectTurns, turn)
	}
}

func (o *Orchestrator) teardownCodexLive(tabID string) {
	o.mu.Lock()
	var act teardownActions
	o.collectTeardownCodexLiveLocked(tabID, &act)
	o.mu.Unlock()
	act.run(o)
}

func (o *Orchestrator) runCodex(tab *util.Obj, prompt string, staged []cli.NormalizedImage) *util.Future[*util.Obj] {
	// 同步出错也以 rejected Future 交付：util.AsyncFuture 自动捕获 panic(util.JSError)
	return util.AsyncFuture(func() (*util.Obj, error) {
		// exec 每轮一个进程，没有压缩请求；不把 /compact 当消息发给模型
		if isCompactCommand(prompt) {
			return nil, errors.New(i18n.T("electron.common.codex-compact-needs-app-server"))
		}
		launch := o.launchFor(tab)
		bin, prefix := resolveSessionBin("codex", launch.official)
		if bin == "" {
			return nil, errors.New(i18n.T("electron.common.codex-not-found-set-nomi-use-mock-cli"))
		}
		useNode := IsScript(bin)
		o.mu.Lock()
		net := o.codexNetwork
		o.mu.Unlock()
		sandbox := cli.PermissionLaunchFor("codex", str(tab, "permissionMode"), &net).Args
		if o.SandboxActive() {
			sandbox = []string{"-c", `sandbox_mode="danger-full-access"`}
		} else if extra := o.extraDirs(tab); len(extra) > 0 {
			// 项目的其余文件夹：exec / exec resume 都认的配置覆盖（exec resume 没有 --add-dir）
			roots, _ := json.Marshal(extra)
			sandbox = append(sandbox, "-c", "sandbox_workspace_write.writable_roots="+string(roots))
		}
		sandbox = append(append([]string{}, sandbox...), o.codexComputerArgs(tab)...)
		ov := o.effectiveOverrides(tab)
		modelArgs := append(append([]string{}, launch.args...), cli.OverrideArgs("codex", ov.model, ptrAny(ov.effort))...)
		if tab.Get("permissionMode") == "plan" {
			p, _ := cli.PlanPromptPrefix("codex")
			prompt = p + prompt
		}
		imgArgs := []string{}
		if len(staged) > 0 {
			imgArgs = cli.CodexImageArgs(staged)
		}
		var argv []string
		if sid, ok := tab.Get("cliSessionId").(string); ok && sid != "" {
			argv = append([]string{"exec", "resume", "--json", "--skip-git-repo-check"}, sandbox...)
			argv = append(append(append(argv, modelArgs...), imgArgs...), sid, prompt)
		} else {
			argv = append([]string{"exec", "--json", "--skip-git-repo-check"}, sandbox...)
			argv = append(append(argv, modelArgs...), "--cd", str(tab, "cwd"))
			argv = append(append(argv, imgArgs...), prompt)
		}
		cmd, args := bin, append(prefix, argv...)
		if useNode {
			cmd, args = nodeExecPath(), append([]string{bin}, args...)
		}
		return o.spawnCollect(tab, collectOpts{cmd: cmd, argv: args, parseLine: codex.ParseLine, kind: "codex", launch: launch, asNode: useNode}).Wait()
	})
}
