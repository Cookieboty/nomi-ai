package harness

// orchestrator_send.go：sendTab / 质量记录 / finish / 运行计数
// 与 trackProgress / emitEvent / 后台子代理、noteQuality / exitedCause。

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/shared"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/gemini"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

const (
	burstMs        = 100
	burstMinTokens = 20
)

// ensureDefaultDir = ensureDefaultDir。
func (o *Orchestrator) ensureDefaultDir(dir string) string {
	if def := o.d.DefaultCwd; def != "" && samePath(dir, def) {
		if err := os.MkdirAll(def, 0o777); err != nil {
			o.d.Logger.Warn("harness default cwd create failed", err)
		}
	}
	return dir
}

func newMsgID() string { return clisdk.RandomUUID() }

// SendTab = sendTab(id, prompt, images?, {userInitiated?})（async）。
func (o *Orchestrator) SendTab(id, prompt string, images []any, userInitiated bool) *util.Future[*util.Obj] {
	o.thawIfFrozen(id)
	return util.AsyncFuture(func() (*util.Obj, error) {
		o.requireTab(id)
		// 上一轮运行时项目文件夹变了：这一轮发出前先按最新的项目同步（可能换工作目录、开新会话）
		o.applyPendingProject(id)

		o.mu.Lock()
		tab := o.requireTabLocked(id)
		tabSnap := tab.Clone()
		o.mu.Unlock()

		if tabSnap.Get("backend") == "nomi" {
			throw(i18n.T("electron.common.nomi-backend-is-active-use-the-built-in"))
		}
		o.ensureDefaultDir(str(tabSnap, "cwd"))
		text := clisdk.Slice0(prompt, 100_000)
		normalized, rejected := cli.InspectImages(images, 8)
		if len(rejected) > 0 {
			throw(cli.RejectedImagesMessage(rejected, 8))
		}
		if util.JSTrim(text) == "" && len(normalized) == 0 {
			throw(i18n.T("electron.common.message-is-empty"))
		}
		backend := str(tabSnap, "backend")
		if len(normalized) > 0 && cli.ImageSupportFor(backend) == "none" {
			throw(cli.UnsupportedImageMessage(backend))
		}
		if len(normalized) > 0 {
			if v := o.visionOf(tabSnap); v != nil && v.Get("vision") != true {
				throw(cli.ModelNoVisionMessage(str(v, "model")))
			}
		}

		// 委派标签：在跑时用户发消息 = 接手（打断 Nomi 的这一轮）；空闲时就是接着对话，不算接手，结果照样回到来源对话
		o.mu.Lock()
		cur := o.tabLocked(id)
		var needTakeover bool
		if cur != nil {
			if d, _ := cur.Get("delegation").(*util.Obj); userInitiated && d != nil && d.Get("by") == "nomi" && !truthy(d.Get("takenOver")) &&
				(cur.Get("status") == "running" || cur.Get("status") == "queued" || o.taskSends[id] != nil) {
				needTakeover = true
			}
		}
		o.mu.Unlock()
		if needTakeover {
			if _, err := o.takeOverDelegatedTab(id).Wait(); err != nil {
				return nil, err
			}
		}

		sbxStatus := o.SandboxStatus()
		var userMessageID string
		var origin string
		var stopBeforeStart bool
		var modelOf func([]*util.Obj, *util.Obj) any
		var servedRef *string
		var quality *util.Obj
		var runCwd string
		var tabPtr *util.Obj
		var currentSnap *util.Obj
		var tabMsgPayload *util.Obj
		var changedEff changedEffect

		// 先持锁准备消息写入并校验来源（注意避免持锁调外部 Gateway/Accounts 时产生并发问题；reconcile 与 preflight 在锁外做完再持锁提交）
		o.mu.Lock()
		current := o.requireTabLocked(id)
		currentSnap = current.Clone()
		o.mu.Unlock()

		// 检查并纠偏空标签来源与预检
		reconcileRec := o.computeReconcileEmptyTab(currentSnap)
		if reconcileRec != nil {
			o.applyReconcileEmptyTab(id, reconcileRec)
			o.mu.Lock()
			current = o.requireTabLocked(id)
			currentSnap = current.Clone()
			o.mu.Unlock()
		}
		if msg := o.tabPreflightError(currentSnap); msg != "" {
			throw(msg)
		}
		modelOf = o.turnModelResolver(currentSnap)
		if o.sourceOf(currentSnap) == "thirdParty" {
			servedRef = o.effectiveOverrides(currentSnap).model
		}

		func() {
			o.mu.Lock()
			defer o.mu.Unlock()
			current = o.requireTabLocked(id)
			tabPtr = current
			origin = o.nextOrigin[id]
			delete(o.nextOrigin, id)
			if userInitiated {
				origin = "user"
			}
			delete(o.delegatedUnsent, id)
			had := o.stopBeforeStart[id]
			delete(o.stopBeforeStart, id)
			stopBeforeStart = had && !userInitiated
			autoOnly := current.Get("status") == "running" && o.isAutoOnlyLocked(id)
			if (current.Get("status") == "running" && !autoOnly) || current.Get("status") == "queued" {
				throw(i18n.T("electron.common.previous-turn-still-running"))
			}
			if current.Get("modelScope") != anyOf(o.scopeOf(current)) {
				o.adoptScopeLocked(current)
			}
			var thumbs []any
			if len(normalized) > 0 {
				thumbs = cli.ImageThumbsForMessage(normalized)
			}
			userMessageID = newMsgID()
			um := util.NewObj("id", userMessageID, "role", "user", "content", text)
			if len(thumbs) > 0 {
				um.Set("images", thumbs)
			}
			um.Set("timestamp", nowMs())
			tabMsgPayload = o.appendMessageLocked(id, um)
			o.armHeuristicTitleLocked(current, text)
			current.Set("lastError", util.Undefined)
			o.acquireLocked(id)
			changedEff = o.prepareChangedLocked(sbxStatus)
		}()

		if tabMsgPayload != nil {
			o.post("harness.tabMessage", tabMsgPayload)
		}
		// 发射 "tabs" 事件（此时 status 尚未改为 running、sendAborts[id] 尚未安装，与原 Await 让出窗口语义一致）
		o.flushChanged(changedEff)

		var abort *util.AbortController
		var startedAt float64
		var runEff changedEffect
		var stored *string

		o.mu.Lock()
		if !o.tabs.Has(id) {
			o.releaseLocked()
			o.mu.Unlock()
			throw(i18n.T("electron.common.tab-was-closed"))
		}
		// Cancellation can arrive at the window above, before sendAborts is installed.
		if task := o.taskSends[id]; task != nil && task.stopped {
			o.releaseLocked()
			o.mu.Unlock()
			return nil, &StoppedError{Msg: "task stopped"}
		}
		current = o.requireTabLocked(id)
		current.Set("status", "running")
		if o.turnOrigin == nil {
			o.turnOrigin = map[string]string{}
		}
		o.turnOrigin[id] = origin
		abort = util.NewAbortController()
		o.sendAborts[id] = abort
		if stopBeforeStart {
			o.stopRequested[id] = true
			abort.Abort()
		}
		startedAt = nowMs()
		delete(o.turnExits, id)
		quality = o.qualityBaseLocked(current)
		o.partial[id] = &partialTurn{text: "", breaks: []float64{}, events: []*util.Obj{}, q: &turnQuality{}}
		runCwd = str(current, "cwd")
		permMode := str(current, "permissionMode")
		hasSID := truthy(current.Get("cliSessionId"))
		currentSnap = current.Clone()
		runEff = o.prepareChangedLocked(sbxStatus)
		o.mu.Unlock()

		o.flushChanged(runEff)

		if userInitiated && permMode != "plan" && runCwd != "" && o.d.BeforeTurnSnapshot != nil {
			snap := o.d.BeforeTurnSnapshot
			done := make(chan struct{})
			go func() {
				defer close(done)
				snap(id, userMessageID, runCwd)
			}()
			select {
			case <-done:
			case <-time.After(900 * time.Millisecond):
			}
		}
		if !builtin.InteractiveOnly(backend) && !hasSID {
			stored = o.carriedText(id)
		}
		var carried *string
		if stored != nil {
			c, _ := cli.FitCarried(*stored, cli.CarriedBudget(backend, usage.Platform()))
			carried = &c
		}
		toCli := text
		if !builtin.InteractiveOnly(backend) {
			toCli = o.withSandboxNote(currentSnap, backend, cli.WithCarriedContext(carried, text))
		}
		stageDir := ""
		if len(normalized) > 0 {
			stageDir = o.promptImageDir(id)
		}
		defer func() {
			if stageDir != "" {
				cli.CleanupStagedDir(stageDir)
			}
			sbx := o.SandboxStatus()
			o.mu.Lock()
			if o.sendAborts[id] == abort {
				delete(o.sendAborts, id)
			}
			delete(o.partial, id)
			delete(o.turnExits, id)
			delete(o.stopRequested, id)
			o.releaseLocked()
			var bgEff *changedEffect
			if backend != "claude" {
				if o.clearBackgroundAgentsLocked(id) {
					ce := o.prepareChangedLocked(sbx)
					bgEff = &ce
				}
			}
			o.mu.Unlock()
			if bgEff != nil {
				o.flushChanged(*bgEff)
			}
		}()
		result, err := o.runTurn(currentSnap, backend, toCli, abort, normalized, stageDir, userMessageID)
		if err == nil {
			return o.turnOk(id, tabPtr, current, backend, runCwd, result, servedRef, stored, modelOf, quality, startedAt), nil
		}
		return nil, o.turnFailed(id, current, err, modelOf, quality, startedAt)
	})
}

// runTurn：try 块里的 abort 检查 / 暂存图片 / 按后端分派（throw 转成 error）。
func (o *Orchestrator) runTurn(tab *util.Obj, backend, toCli string, abort *util.AbortController, normalized []cli.NormalizedImage, stageDir, userMessageID string) (res *util.Obj, err error) {
	defer func() {
		if r := recover(); r != nil {
			je, ok := asJSError(r)
			if !ok {
				panic(r)
			}
			err = je
		}
	}()
	if abort.Signal.Aborted() {
		throw(i18n.T("electron.common.aborted"))
	}
	staged := []cli.NormalizedImage{}
	if stageDir != "" && len(normalized) > 0 {
		s, e := cli.StageImages(stageDir, normalized)
		if e != nil {
			return nil, e
		}
		staged = s
	}
	id := str(tab, "id")
	var f *util.Future[*util.Obj]
	switch backend {
	case "claude":
		f = o.runClaude(tab, toCli, abort.Signal, normalized, userMessageID)
	case "dsh":
		f = o.runDsh(tab, toCli)
	case "grok":
		f = o.runGrokTurn(tab, toCli, abort.Signal, normalized)
	default:
		// 全部内置 ACP 助手（清单 transport 为 acp）；剩下的是 codex
		if builtin.UsesAcp(backend) {
			f = o.runAcp(tab, toCli, abort.Signal, normalized)
			break
		}
		f = o.runCodexTurn(tab, toCli, abort.Signal, staged, func(turn CodexTurnRef) {
			o.noteCliTurn(id, userMessageID, util.NewObj("sessionId", turn.SessionID, "turnId", turn.TurnID))
		})
	}
	return f.Wait()
}

func evs(v any) []*util.Obj {
	switch x := v.(type) {
	case []*util.Obj:
		return x
	case []any:
		out := make([]*util.Obj, 0, len(x))
		for _, e := range x {
			if ob, ok := e.(*util.Obj); ok {
				out = append(out, ob)
			}
		}
		return out
	}
	return []*util.Obj{}
}

func (o *Orchestrator) turnOk(id string, tab, current *util.Obj, backend, runCwd string, result *util.Obj, servedRef, stored *string, modelOf func([]*util.Obj, *util.Obj) any, quality *util.Obj, startedAt float64) *util.Obj {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	if o.tabLocked(id) != current {
		o.mu.Unlock()
		return result
	}
	var noteAccFn func()
	if sid, _ := result.Get("sessionId").(string); sid != "" && str(current, "backend") == backend && str(current, "cwd") == runCwd {
		noteAccFn = o.bindCliSessionLocked(current, sid)
	}
	var servedSID string
	var servedChanged *changedEffect
	if servedRef != nil && *servedRef != "" && str(current, "backend") == backend && o.sourceOf(current) == "thirdParty" {
		if current.Get("lastServedRef") != *servedRef {
			current.Set("lastServedRef", *servedRef)
			ce := o.prepareChangedLocked(sbxStatus)
			servedChanged = &ce
		}
		servedSID, _ = current.Get("cliSessionId").(string)
	}
	if stored != nil {
		o.setCarriedLocked(tab, nil, "")
	}
	var resumeCh *changedEffect
	if current.Has("claudeResumeAt") && current.Get("claudeResumeAt") != nil {
		current.Delete("claudeResumeAt")
		ce := o.prepareChangedLocked(sbxStatus)
		resumeCh = &ce
	}
	if l := o.live.claude[id]; l != nil && l.auto != nil {
		current.Set("status", "running")
	} else {
		current.Set("status", "idle")
	}
	events := evs(result.Get("events"))
	tools := []any{}
	byKey := map[string]int{}
	for _, e := range events {
		if e.Get("type") != "tool" {
			continue
		}
		key := str(e, "detail")
		if key == "" {
			key = str(e, "name")
		}
		label := str(e, "name")
		switch e.Get("status") {
		case "error":
			label += " ✗"
		case "done":
			label += " ✓"
		}
		if idx, ok := byKey[key]; ok {
			tools[idx] = label
		} else {
			byKey[key] = len(tools)
			tools = append(tools, label)
		}
	}
	trace := clisdk.BuildTrace(events)
	use := clisdk.MergeUsage(events)
	durationMs := nowMs() - startedAt
	msg := util.NewObj("id", newMsgID(), "role", "assistant", "content", result.Get("text"), "timestamp", nowMs(), "durationMs", durationMs)
	withModel(msg, modelOf(events, use))
	noteResponseModel(msg, id, startedAt)
	if use != nil {
		msg.Set("usage", use)
	}
	if len(tools) > 0 {
		msg.Set("tools", tools)
	}
	if len(trace) > 0 {
		msg.Set("trace", trace)
	}
	if tb, _ := result.Get("textBreaks").([]any); len(tb) > 0 {
		msg.Set("textBreaks", tb)
	}
	msgPost := o.appendMessageLocked(id, msg)
	outcome := "ok"
	if o.turnExits[id] {
		outcome = "cli-exit"
	}
	delete(o.turnExits, id)
	m, _ := modelOf(events, use).(string)
	qRec := o.prepareQualityLocked(id, quality, startedAt, outcome, "", use, m)
	hasTask := o.taskSends[id] != nil
	fin := o.prepareFinishLocked(current, true, str(result, "text"), nil, sbxStatus)
	o.mu.Unlock()

	if noteAccFn != nil {
		noteAccFn()
	}
	if servedSID != "" && servedRef != nil {
		o.sessionModels.Note(backend, servedSID, *servedRef)
	}
	if servedChanged != nil {
		o.flushChanged(*servedChanged)
	}
	if resumeCh != nil {
		o.flushChanged(*resumeCh)
	}
	if msgPost != nil {
		o.post("harness.tabMessage", msgPost)
	}
	if qRec != nil {
		o.emitQuality(qRec)
	}
	// Account for each finished round before offering a plan approval, including
	// when the next round is cancelled or fails.
	if hasTask {
		o.events.Emit("task-usage", util.NewObj("tabId", id, "usage", use))
	}
	if fin != nil {
		fin.run(o)
	}
	out := result.Clone()
	out.Set("trace", trace)
	out.Set("durationMs", durationMs)
	if use != nil {
		out.Set("usage", use)
	}
	return out
}

func (o *Orchestrator) turnFailed(id string, current *util.Obj, e error, modelOf func([]*util.Obj, *util.Obj) any, quality *util.Obj, startedAt float64) error {
	message := errMsg(e)
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	stopped := o.stopRequested[id]
	delete(o.stopRequested, id)
	part := o.partial[id]
	var partEvents []*util.Obj
	var partCtx *util.Obj
	partText := ""
	var partBreaks []float64
	var partHasFirst bool
	if part != nil {
		partEvents, partCtx, partText = part.events, part.context, part.text
		partBreaks = append([]float64{}, part.breaks...)
		if part.q != nil {
			partHasFirst = part.q.hasFirst
		}
	}
	if partEvents == nil {
		partEvents = []*util.Obj{}
	}
	trace := clisdk.BuildTrace(partEvents)
	durationMs := nowMs() - startedAt
	model, _ := modelOf(partEvents, partCtx).(string)
	var msgPost *util.Obj
	var qRec *util.Obj
	var chEff *changedEffect
	var fin *finishEffect
	if o.tabs.Has(id) {
		if stopped {
			current.Set("status", "idle")
			msg := util.NewObj("id", newMsgID(), "role", "assistant", "content", partText, "timestamp", nowMs(), "durationMs", durationMs, "stopped", true)
			withModel(msg, model)
			noteResponseModel(msg, id, startedAt)
			if len(trace) > 0 {
				msg.Set("trace", trace)
			}
			if len(partBreaks) > 0 {
				msg.Set("textBreaks", breaksAny(partBreaks))
			}
			if partCtx != nil {
				msg.Set("usage", partCtx)
			}
			msgPost = o.appendMessageLocked(id, msg)
			delete(o.progress, id)
			ce := o.prepareChangedLocked(sbxStatus)
			chEff = &ce
			phase := "before-first"
			if partHasFirst {
				phase = "during"
			}
			qRec = o.prepareQualityLocked(id, quality, startedAt, "client-cancel", phase, partCtx, model)
		} else {
			current.Set("status", "error")
			current.Set("lastError", message)
			mt := util.JSTrim(message)
			repeated := mt != "" && strings.HasSuffix(jsTrimEnd(partText), mt)
			content := partText + "\n\n" + message
			if util.JSTrim(partText) == "" || repeated {
				content = partText
				if content == "" {
					content = message
				}
			}
			msg := util.NewObj("id", newMsgID(), "role", "assistant", "content", content, "timestamp", nowMs(), "error", true, "durationMs", durationMs)
			withModel(msg, model)
			noteResponseModel(msg, id, startedAt)
			if partCtx != nil {
				msg.Set("usage", partCtx)
			}
			var ue *gemini.UntrustedError
			if errors.As(e, &ue) && isUntrusted(e) {
				msg.Set("geminiTrust", util.NewObj("folder", ue.Folder, "broad",
					gemini.IsBroadGeminiFolder(ue.Folder, o.home, []string{o.d.LegacyDefaultCwd}, usage.Platform())))
			}
			if len(trace) > 0 {
				msg.Set("trace", trace)
			}
			if util.JSTrim(partText) != "" && len(partBreaks) > 0 {
				msg.Set("textBreaks", breaksAny(partBreaks))
			}
			msgPost = o.appendMessageLocked(id, msg)
			outcome := "cli-error"
			ex := o.turnExits[id]
			delete(o.turnExits, id)
			if ex || exitedCause(e) {
				outcome = "cli-exit"
			}
			qRec = o.prepareQualityLocked(id, quality, startedAt, outcome, "", partCtx, model)
			fin = o.prepareFinishLocked(current, false, "", &message, sbxStatus)
		}
	}
	o.mu.Unlock()

	if msgPost != nil {
		o.post("harness.tabMessage", msgPost)
	}
	if chEff != nil {
		o.flushChanged(*chEff)
	}
	if qRec != nil {
		o.emitQuality(qRec)
	}
	if fin != nil {
		fin.run(o)
	}
	if stopped {
		return &StoppedError{Msg: message, PartialText: partText}
	}
	return e
}

// isUntrusted：e instanceof GeminiUntrustedError（只看最外层，不看 cause 链）。
func isUntrusted(e error) bool { _, ok := e.(*gemini.UntrustedError); return ok }

func jsTrimEnd(s string) string {
	t := util.JSTrim("x" + s)
	return t[1:]
}

// isAutoOnlyLocked = isAutoOnly（须持 o.mu）。
func (o *Orchestrator) isAutoOnlyLocked(id string) bool {
	l := o.live.claude[id]
	return l != nil && l.auto != nil && l.turn == nil
}

// qualityBaseLocked = qualityBase（须持 o.mu）。
func (o *Orchestrator) qualityBaseLocked(tab *util.Obj) *util.Obj {
	client := str(tab, "backend")
	if o.sourceOf(tab) == "thirdParty" {
		ref := ""
		if m := o.effectiveOverridesLocked(tab).model; m != nil {
			ref = *m
		}
		b := util.NewObj("client", client, "source", "thirdParty")
		if slash := strings.Index(ref, "/"); slash > 0 {
			b.Set("provider", ref[:slash])
		}
		return b
	}
	prov := builtin.Vendor(str(tab, "backend"))
	ok := prov != ""
	if !ok {
		prov = client
	}
	b := util.NewObj("client", client, "source", "official", "provider", prov)
	if truthy(tab.Get("accountId")) {
		b.Set("accountId", tab.Get("accountId"))
	}
	return b
}

func numP(v any) *float64 {
	if f, ok := v.(float64); ok {
		return &f
	}
	if v != nil && v != util.Undefined {
		f := jsToNumber(v)
		return &f
	}
	return nil
}

func (o *Orchestrator) prepareQualityLocked(id string, base *util.Obj, startedAt float64, outcome, cancelPhase string, use *util.Obj, model string) *util.Obj {
	if o.d.Quality == nil {
		return nil
	}
	var q *turnQuality
	if p := o.partial[id]; p != nil {
		q = p.q
	}
	rel := func(t float64) float64 {
		if t-startedAt < 0 {
			return 0
		}
		return t - startedAt
	}
	if use == nil {
		use = util.NewObj()
	}
	output := numP(use.Get("outputTokens"))
	input := usage.QualityLedgerInput(str(base, "client"), numP(use.Get("inputTokens")), numP(use.Get("cacheReadTokens")))
	rec := util.NewObj("id", newMsgID(), "layer", "cli", "ts", startedAt)
	rec.Assign(base)
	rec.Set("tabId", id)
	if model != "" {
		rec.Set("model", model)
	}
	rec.Set("stream", true)
	rec.Set("outcome", outcome)
	if cancelPhase != "" {
		rec.Set("cancelPhase", cancelPhase)
	}
	timing := util.NewObj()
	if q != nil && q.hasFirst {
		timing.Set("firstContentMs", rel(q.first))
	}
	if q != nil && q.hasFirstText {
		timing.Set("firstTextMs", rel(q.firstText))
	}
	if q != nil && q.hasFirst {
		timing.Set("lastContentMs", rel(q.last))
	}
	timing.Set("endMs", nowMs()-startedAt)
	rec.Set("timing", timing)
	tokens := util.NewObj()
	if input != nil {
		tokens.Set("input", *input)
	}
	if output != nil {
		tokens.Set("output", *output)
	}
	if c := numP(use.Get("cacheReadTokens")); c != nil {
		tokens.Set("cacheRead", *c)
	}
	rec.Set("tokens", tokens)
	if c := numP(use.Get("costUsd")); c != nil {
		rec.Set("cost", *c)
	}
	if q != nil && q.retries != 0 {
		rec.Set("retries", q.retries)
	}
	out := 0.0
	if output != nil {
		out = *output
	}
	if q != nil && q.hasFirst && q.last-q.first < burstMs && out >= burstMinTokens {
		rec.Set("burst", true)
	}
	return rec
}

func (o *Orchestrator) emitQuality(rec *util.Obj) {
	sink := o.d.Quality
	if sink == nil || rec == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			o.d.Logger.Warn("harness quality record failed", util.NewObj("error", errMsgAny(r)))
		}
	}()
	sink.AddCli(rec)
}

func errMsgAny(r any) any {
	if je, ok := asJSError(r); ok {
		return je.Message
	}
	if e, ok := r.(error); ok {
		return e.Error()
	}
	return util.Undefined
}

func (o *Orchestrator) prepareFinishLocked(tab *util.Obj, ok bool, text string, errStr *string, sbxStatus string) *finishEffect {
	id := str(tab, "id")
	delete(o.progress, id)
	fe := &finishEffect{tab: tab.Clone(), ok: ok, text: text, errStr: errStr, origin: o.turnOrigin[id]}
	delete(o.turnOrigin, id)
	if o.activeTabID != id {
		fe.bg = true
		if id != MainTabID {
			tab.Set("unread", jsToNumber(tab.Get("unread"))+1)
		}
	}
	// 完成也在侧栏留一个点：让用户知道「这一轮刚跑完」，进会话就消失。
	// 失败不标记（它有自己的红点），新的一轮开始后由下一次 finish 覆盖。
	if ok {
		tab.Set("finished", true)
	} else {
		tab.Delete("finished")
	}
	if d, _ := tab.Get("delegation").(*util.Obj); d != nil && d.Get("by") == "nomi" {
		if ok {
			d.Delete("lastError")
		} else {
			d.Set("lastError", true)
			// 未被用户接手的委派标签出错：下一拍拆掉常驻子进程释放内存（转录与 cliSessionId 仍在，重试或查看时按需拉起），
			// 防止报错的 CLI 进程越攒越多拖垮系统内存
			if !truthy(d.Get("takenOver")) {
				fe.recoverTab = true
			}
		}
	}
	if msgs := o.messages[id]; len(msgs) > 0 {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Get("role") == "user" {
				if at, ok := msgs[i].Get("timestamp").(float64); ok {
					fe.dur = nowMs() - at
				}
				break
			}
		}
	}
	// 运行中项目文件夹变了：这一轮结束后同步（放到下一拍，不在 CLI 进程自己的事件回调里断开它）
	if o.projectPending[id] {
		fe.applyProject = true
	}
	b := str(tab, "backend")
	if ok && tab.Get("permissionMode") == "plan" && builtin.PlanFollowUp(b) && util.JSTrim(text) != "" {
		fe.offerPlan = true
	}
	fe.changed = o.prepareChangedLocked(sbxStatus)
	return fe
}

func (e *finishEffect) run(o *Orchestrator) {
	if e == nil {
		return
	}
	if e.tab != nil && !e.bg && !o.appFocused() {
		// 窗口不在前台：在锁外补计 unread（注意仅当 activeTabID == id 且 !appFocused 时）
		sbxStatus := o.SandboxStatus()
		o.mu.Lock()
		id := str(e.tab, "id")
		if tab := o.tabLocked(id); tab != nil && o.activeTabID == id {
			e.bg = true
			if id != MainTabID {
				tab.Set("unread", jsToNumber(tab.Get("unread"))+1)
				// 合并而不是覆盖：prepareFinishLocked 已排上的广播（startBroadcast）若被丢掉，
				// broadcastQueued 会一直为 true，之后再也不发 harness.tabsChanged
				e.changed.merge(o.prepareChangedLocked(sbxStatus))
			}
		}
		o.mu.Unlock()
	}
	o.flushChanged(e.changed)
	if e.tab == nil {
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

// finish = finish(tab, ok, text, error?)。
func (o *Orchestrator) finish(tab *util.Obj, ok bool, text string, errStr *string) {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	fe := o.prepareFinishLocked(tab, ok, text, errStr, sbxStatus)
	o.mu.Unlock()
	fe.run(o)
}

// offerExecutePlan = offerExecutePlan。
func (o *Orchestrator) offerExecutePlan(tab *util.Obj) {
	id := str(tab, "id")
	o.mu.Lock()
	timeoutMs := o.permissionTimeoutMsLocked(id)
	ev := ExecutePlanEvent(id+":"+util.JSString(nowMs()), i18n.T("electron.common.execute-this-plan-switch-to-auto-edit-and"), timeoutMs)
	if run := o.taskSends[id]; run != nil {
		run.planID = str(ev, "id")
		run.plan = util.NewFuture[bool]()
	}
	o.armPermissionTimeoutLocked(id, str(ev, "id"))
	curTab := o.tabLocked(id)
	var title, backend any
	if curTab != nil {
		title = curTab.Get("title")
		backend = curTab.Get("backend")
	} else {
		title = tab.Get("title")
		backend = tab.Get("backend")
	}
	active := o.activeTabID
	o.mu.Unlock()

	o.emitEvent(id, ev)
	o.events.Emit("permission-needed", util.NewObj("tabId", id, "title", title, "backend", backend,
		"summary", ev.Get("summary"), "background", active != id || !o.appFocused()))
}

func (o *Orchestrator) acquireLocked(string) { o.running++ }
func (o *Orchestrator) releaseLocked() {
	if o.running--; o.running < 0 {
		o.running = 0
	}
}

// trackProgressLocked = trackProgress（须持 o.mu）。
func (o *Orchestrator) trackProgressLocked(tabID string, ev *util.Obj) {
	prev, has := o.progress[tabID]
	switch t := ev.Get("type"); {
	case t == "text-delta" || t == "text":
		base := ""
		if has && prev[0] == "text" {
			base = prev[1]
		}
		v := str(ev, "text")
		if t == "text-delta" {
			v = base + v
		}
		o.progress[tabID] = [2]string{"text", clisdk.SliceFrom(v, -400)}
	case t == "tool" && ev.Get("status") == "start":
		v := str(ev, "name")
		if truthy(ev.Get("detail")) {
			v += " " + str(ev, "detail")
		}
		o.progress[tabID] = [2]string{"tool", clisdk.Slice0(v, 160)}
	}
}

// ProgressHint = progressHint（"" = undefined）。
func (o *Orchestrator) ProgressHint(tabID string) string {
	o.mu.Lock()
	p, ok := o.progress[tabID]
	o.mu.Unlock()
	if !ok || util.JSTrim(p[1]) == "" {
		return ""
	}
	v := util.JSTrim(wsRunRe.ReplaceAllString(p[1], " "))
	if p[0] == "tool" {
		return i18n.T("electron.common.running-named", v)
	}
	return v
}

// slimResult = slimResult：返回给渲染层的结果不含逐条事件。
func slimResult(r *util.Obj) *util.Obj {
	if r == nil {
		return nil
	}
	c := r.Clone()
	c.Delete("events")
	return c
}

// SendTabReply = sendTabReply（async）：用户在标签里发送（userInitiated：接管委派标签）。
func (o *Orchestrator) SendTabReply(id, prompt string, images []any) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		r, err := o.SendTab(id, prompt, images, true).Wait()
		if err != nil {
			return nil, err
		}
		return slimResult(r), nil
	})
}

var wsRunRe = util.JSRe(`\s+`)

// emitEvent = emitEvent。
func (o *Orchestrator) emitEvent(tabID string, ev *util.Obj) {
	o.mu.Lock()
	has := o.tabLocked(tabID) != nil
	o.mu.Unlock()
	if !has {
		return
	}
	if ev.Get("type") == "user-message" {
		o.receiveUserImages(tabID, ev)
		return
	}
	ev = o.normalizeImageEvent(tabID, ev)
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	if o.tabLocked(tabID) == nil {
		o.mu.Unlock()
		return
	}
	o.trackProgressLocked(tabID, ev)
	if ev.Get("type") == "permission-resolved" && ev.Get("reason") != "allowed" {
		k := "denied"
		if ev.Get("reason") == "timeout" {
			k = "timedOut"
		}
		o.countDelegatedApprovalLocked(tabID, k)
	}
	part := o.partial[tabID]
	outgoing := ev
	if part != nil && ev.Get("type") == "context" {
		if ev.Get("tokens") == nil {
			part.context = nil
		} else {
			c := util.NewObj("contextTokens", ev.Get("tokens"))
			if truthy(ev.Get("window")) {
				c.Set("contextWindow", ev.Get("window"))
			}
			if truthy(ev.Get("model")) {
				c.Set("model", ev.Get("model"))
			}
			part.context = c
		}
	}
	if part != nil && part.q != nil {
		noteQuality(part.q, ev, nowMs())
	}
	if part != nil {
		part.text, part.breaks, outgoing = cli.FoldAssistantEvent(part.text, part.breaks, ev)
		if t := outgoing.Get("type"); t == "tool" || t == "thinking" || t == "interject" || t == "agent-text" || t == "agent-input" || t == "plan" {
			part.events = append(part.events, outgoing)
		}
	}
	if outgoing.Get("type") == "permission" {
		o.rememberPermissionLocked(tabID, outgoing)
	}
	var bgEff *changedEffect
	if outgoing.Get("type") == "agent" {
		if o.trackBackgroundAgentLocked(tabID, outgoing) {
			ce := o.prepareChangedLocked(sbxStatus)
			bgEff = &ce
		}
	}
	o.mu.Unlock()

	o.scanSandboxOutput(tabID, outgoing)
	b := outgoing.Clone()
	b.Set("tabId", tabID)
	o.eventBatcher.Push(b)
	o.events.Emit("event", util.NewObj("tabId", tabID, "event", outgoing))
	if bgEff != nil {
		o.flushChanged(*bgEff)
	}
}

// trackBackgroundAgentLocked = trackBackgroundAgent（须持 o.mu；返回是否改变了状态）。
func (o *Orchestrator) trackBackgroundAgentLocked(tabID string, ev *util.Obj) bool {
	m := o.bgAgents[tabID]
	aid := str(ev, "id")
	if ev.Get("op") == "start" && truthy(ev.Get("background")) {
		if m == nil {
			m = &orderedAgents{m: map[string]bgAgent{}}
			o.bgAgents[tabID] = m
		}
		if _, ok := m.m[aid]; !ok {
			a := bgAgent{startedAt: nowMs()}
			if truthy(ev.Get("label")) {
				l := str(ev, "label")
				a.label = &l
			}
			m.m[aid] = a
			m.ids = append(m.ids, aid)
			return true
		}
	} else if ev.Get("op") == "end" && m != nil {
		if _, ok := m.m[aid]; ok {
			delete(m.m, aid)
			m.ids = removeS(m.ids, aid)
			if len(m.ids) == 0 {
				delete(o.bgAgents, tabID)
			}
			return true
		}
	}
	return false
}

// clearBackgroundAgentsLocked（须持 o.mu）。
func (o *Orchestrator) clearBackgroundAgentsLocked(tabID string) bool {
	if _, ok := o.bgAgents[tabID]; ok {
		delete(o.bgAgents, tabID)
		return true
	}
	return false
}

// noteQuality = noteQuality。
func noteQuality(q *turnQuality, ev *util.Obj, now float64) {
	t := ev.Get("type")
	if t == "status" {
		if ev.Get("kind") == "retry" {
			q.retries++
		}
		return
	}
	isText := (t == "text-delta" || t == "text") && truthy(ev.Get("text"))
	if t == "text" && q.hasFirstText {
		return
	}
	content := isText || (t == "thinking" && truthy(ev.Get("text"))) || (t == "tool" && ev.Get("status") == "start")
	if !content {
		return
	}
	if !q.hasFirst {
		q.first, q.hasFirst = now, true
	}
	q.last = now
	if isText && !q.hasFirstText {
		q.firstText, q.hasFirstText = now, true
	}
}

// exitedCause = exitedCause（cause 链最多 8 层）。
func exitedCause(e error) bool {
	for i := 0; e != nil && i < 8; i++ {
		if m := e.Error(); m == rpc.RPCExited || m == appServerExited {
			return true
		}
		e = errors.Unwrap(e)
	}
	return false
}

// armHeuristicTitleLocked = armHeuristicTitle：首条启发式标题；仅默认生成名时改写并挂起 pending（须持 o.mu）。
// RepairTabTitles：启动时修一遍已有标签的标题。以前从本机历史打开的会话可能拿 Nomi 注入的沙箱说明 /
// 带入的前文当了标题；还叫默认名（「Claude Code 11」）但已经说过话的标签也补上。都按第一句提问起标题
// （与 armHeuristicTitle 一样截 30 字）；取不到时，坏标题退回默认名，默认名保持不动。空标签不动
func (o *Orchestrator) RepairTabTitles() {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	var needDisk []string
	for _, k := range o.tabs.Keys() {
		tab := o.tabLocked(k)
		if k == MainTabID || tab == nil || str(tab, "backend") == "nomi" {
			continue
		}
		title := str(tab, "title")
		head := clisdk.JSTrimStart(title)
		leaked := strings.HasPrefix(head, clisdk.SandboxNoteStart) || strings.HasPrefix(head, "[Nomi]")
		if !leaked && !isGeneratedTabTitle(title, str(tab, "backend")) {
			continue
		}
		if o.messages[k] == nil {
			needDisk = append(needDisk, k)
		}
	}
	o.mu.Unlock()

	diskMsgs := map[string][]*util.Obj{}
	for _, k := range needDisk {
		diskMsgs[k] = o.readMessagesFile(k)
	}

	o.mu.Lock()
	n := 0
	for _, k := range o.tabs.Keys() {
		tab := o.tabLocked(k)
		if k == MainTabID || tab == nil {
			continue
		}
		backend := str(tab, "backend")
		if backend == "nomi" {
			continue
		}
		title := str(tab, "title")
		head := clisdk.JSTrimStart(title)
		leaked := strings.HasPrefix(head, clisdk.SandboxNoteStart) || strings.HasPrefix(head, "[Nomi]")
		if !leaked && !isGeneratedTabTitle(title, backend) {
			continue
		}
		msgs := o.messages[k]
		if msgs == nil {
			msgs = diskMsgs[k]
		}
		var next *string
		for _, m := range msgs {
			if m.Get("role") == "user" {
				if c, _ := m.Get("content").(string); c != "" {
					next = shared.CleanTitle(c, 30)
				}
				break
			}
		}
		switch {
		case next != nil && *next != title:
			tab.Set("title", *next)
		case next == nil && leaked:
			tab.Set("title", backendTitle(backend))
		default:
			continue
		}
		n++
	}
	var eff *changedEffect
	if n > 0 {
		ce := o.prepareChangedLocked(sbxStatus)
		eff = &ce
	}
	o.mu.Unlock()
	if eff != nil {
		o.flushChanged(*eff)
	}
}

func (o *Orchestrator) armHeuristicTitleLocked(tab *util.Obj, prompt string) {
	backend := str(tab, "backend")
	if backend == "nomi" {
		return
	}
	id := str(tab, "id")
	title := str(tab, "title")
	if !isGeneratedTabTitle(title, backend) {
		if _, ok := o.autoTitlePending[id]; !ok {
			return
		}
	}
	cleaned := shared.CleanTitle(prompt, 30)
	if cleaned == nil {
		return
	}
	if isGeneratedTabTitle(title, backend) {
		o.autoTitlePending[id] = struct{}{}
		tab.Set("title", *cleaned)
	}
}
