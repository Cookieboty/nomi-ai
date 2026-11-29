package harness

// orchestrator_tab_history.go：标签历史消息、回退（Rewind）与会话打开/灌入。

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ClearTabCarry = clearTabCarry。
func (o *Orchestrator) ClearTabCarry(id string) *util.Obj {
	sbxStatus := o.SandboxStatus()
	var eff changedEffect
	var res *util.Obj
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		o.setCarriedLocked(tab, nil, "")
		eff = o.prepareChangedLocked(sbxStatus)
		res = tab.Clone()
	}()
	o.flushChanged(eff)
	return res
}

func (o *Orchestrator) findUserLocked(id, messageID string) int {
	for i, m := range o.tabMessagesLocked(id) {
		if m.Get("id") == messageID && m.Get("role") == "user" {
			return i
		}
	}
	return -1
}

func msgsCopy(list []*util.Obj) []*util.Obj { return append([]*util.Obj{}, list...) }

// RewindTab = rewindTab（async）。
func (o *Orchestrator) RewindTab(id, messageID string) *util.Future[[]*util.Obj] {
	return util.AsyncFuture(func() ([]*util.Obj, error) {
		if id == MainTabID {
			throw(i18n.T("electron.common.cannot-write-a-cli-transcript-on-the-main"))
		}
		sbxStatus := o.SandboxStatus()
		var backend string
		var sessionID *string
		var tabSnap *util.Obj
		var start int
		var earlyRes []*util.Obj
		var earlyEff *changedEffect

		o.mu.Lock()
		func() {
			defer o.mu.Unlock()
			tab := o.requireTabLocked(id)
			if o.busyLocked(tab) {
				throw(i18n.T("electron.common.previous-turn-still-running"))
			}
			start = o.findUserLocked(id, messageID)
			if start < 0 {
				throw(i18n.T("electron.common.message-not-found"))
			}
			backend = str(tab, "backend")
			if backend != "claude" && backend != "codex" {
				list := msgsCopy(o.tabMessagesLocked(id)[:start])
				o.messages[id] = list
				o.persistMessagesLocked(id)
				delete(o.progress, id)
				eff := o.prepareChangedLocked(sbxStatus)
				earlyEff = &eff
				earlyRes = msgsCopy(list)
				return
			}
			sessionID = strP(tab, "cliSessionId")
			tabSnap = tab.Clone()
		}()
		if earlyEff != nil {
			o.flushChanged(*earlyEff)
			return earlyRes, nil
		}

		claudeAt := ""
		codexReverted := false
		if sessionID != nil && *sessionID != "" && backend == "claude" {
			env := usage.ProcessEnv().Clone().Assign(o.launchEnvOf(tabSnap))
			dir := usage.ClaudeConfigDir(o.home, env)
			cwd, sid := str(tabSnap, "cwd"), *sessionID
			claudeAt = cli.ClaudeRewindPoint(dir, cwd, sid, messageID)
		} else if sessionID != nil && *sessionID != "" && backend == "codex" {
			if turnID := codexRevertTarget(o.TabMessages(id), start, *sessionID); turnID != "" {
				codexReverted, _ = o.revertCodexThread(tabSnap, *sessionID, turnID).Wait()
			}
		}

		sbxStatus = o.SandboxStatus()
		var td teardownActions
		var eff changedEffect
		var out []*util.Obj
		o.mu.Lock()
		func() {
			defer o.mu.Unlock()
			tab := o.requireTabLocked(id)
			if o.busyLocked(tab) {
				throw(i18n.T("electron.common.previous-turn-still-running"))
			}
			idx := o.findUserLocked(id, messageID)
			if idx < 0 {
				throw(i18n.T("electron.common.message-not-found"))
			}
			if codexReverted {
				o.collectTeardownAcpLiveLocked(id, &td)
			} else {
				o.collectTeardownClaudeLiveLocked(id, &td, sbxStatus)
			}
			list := msgsCopy(o.tabMessagesLocked(id)[:idx])
			o.messages[id] = list
			o.persistMessagesLocked(id)
			cur := strP(tab, "cliSessionId")
			same := sessionID != nil && cur != nil && *cur == *sessionID
			if same && claudeAt != "" {
				tab.Set("claudeResumeAt", util.NewObj("sessionId", *sessionID, "at", claudeAt))
				o.setCarriedLocked(tab, nil, "")
			} else if same && codexReverted {
				tab.Delete("claudeResumeAt")
				o.setCarriedLocked(tab, nil, "")
			} else {
				tab.Delete("claudeResumeAt")
				tab.Set("cliSessionId", nil)
				if len(list) > 0 {
					o.setCarriedLocked(tab, list, str(tab, "cwd"))
				} else {
					o.setCarriedLocked(tab, nil, str(tab, "cwd"))
				}
			}
			delete(o.progress, id)
			eff = o.prepareChangedLocked(sbxStatus)
			out = msgsCopy(list)
		}()
		td.run(o)
		o.flushChanged(eff)
		return out, nil
	})
}

// codexRevertTarget = codexRevertTarget（"" = null）。
func codexRevertTarget(list []*util.Obj, idx int, threadID string) string {
	if idx >= len(list) {
		return ""
	}
	turn, _ := list[idx].Get("cliTurn").(*util.Obj)
	if turn == nil || turn.Get("sessionId") != threadID {
		return ""
	}
	for _, m := range list[:idx] {
		if t, _ := m.Get("cliTurn").(*util.Obj); m.Get("role") == "user" && t != nil && t.Get("sessionId") == threadID {
			s, _ := turn.Get("turnId").(string)
			return s
		}
	}
	return ""
}

// revertCodexThread = revertCodexThread。
func (o *Orchestrator) revertCodexThread(tab *util.Obj, threadID, beforeTurnID string) *util.Future[bool] {
	return util.AsyncFuture(func() (bool, error) {
		if !o.usesCodexApp() {
			return false, nil
		}
		live, err := o.ensureCodexLive(tab, nil).Wait()
		var conn *rpc.Connection
		if err == nil {
			o.mu.Lock()
			ok := live.turn == nil && live.threadID != nil && *live.threadID == threadID
			if ok && live.driver != nil {
				conn = live.driver.Conn
			}
			o.mu.Unlock()
			if !ok || conn == nil {
				return false, nil
			}
			_, err = conn.Request("thread/revert", util.NewObj("threadId", threadID, "beforeTurnId", beforeTurnID), rpc.RequestOptions{}).Wait()
			if err == nil {
				return true, nil
			}
		}
		o.d.Logger.Warn("harness codex thread/revert failed", err)
		return false, nil
	})
}

// noteCliTurn = noteCliTurn。
func (o *Orchestrator) noteCliTurn(tabID, messageID string, turn *util.Obj) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tabLocked(tabID) == nil {
		return
	}
	for _, m := range o.tabMessagesLocked(tabID) {
		if m.Get("id") == messageID {
			m.Set("cliTurn", turn)
			o.persistMessagesLocked(tabID)
			return
		}
	}
}

// launchEnvOf = launchEnvOf（launchFor 抛错时 {}）。
func (o *Orchestrator) launchEnvOf(tab *util.Obj) (env *util.Obj) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := asJSError(r); !ok {
				panic(r)
			}
			env = util.NewObj()
		}
	}()
	return o.launchFor(tab).env
}

// seedMessages：createTab / seedTabMessages 共用的过滤与规整。
func seedMessages(raw []any, now func() float64) []*util.Obj {
	var ok []*util.Obj
	for _, x := range raw {
		m, _ := x.(*util.Obj)
		if m == nil {
			continue
		}
		r := m.Get("role")
		if _, isStr := m.Get("content").(string); (r == "user" || r == "assistant") && isStr {
			ok = append(ok, m)
		}
	}
	if len(ok) > maxTabMessages {
		ok = ok[len(ok)-maxTabMessages:]
	}
	out := []*util.Obj{}
	for _, m := range ok {
		id := m.Get("id")
		if !truthy(id) {
			id = clisdk.RandomUUID()
		}
		ts := m.Get("timestamp")
		if _, isNum := ts.(float64); !isNum {
			ts = now()
		}
		n := util.NewObj("id", id, "role", m.Get("role"), "content", clisdk.Slice0(m.Get("content").(string), 100_000), "timestamp", ts)
		if truthy(m.Get("error")) {
			n.Set("error", true)
		}
		if a, isArr := m.Get("tools").([]any); isArr {
			n.Set("tools", a)
		}
		seedExtras(n, m)
		out = append(out, n)
	}
	return out
}

// seedExtras = seedExtras（直接写进 dst）。
func seedExtras(dst, m *util.Obj) {
	if images, ok := m.Get("images").([]any); ok && len(images) > 0 {
		if len(images) > clisdk.MaxMessageImages {
			images = images[:clisdk.MaxMessageImages]
		}
		dst.Set("images", append([]any{}, images...))
	}
	if source, ok := m.Get("cliSourceId").(string); ok {
		dst.Set("cliSourceId", source)
	}
	if tr, ok := m.Get("trace").([]any); ok && len(tr) > 0 {
		if len(tr) > 300 {
			tr = tr[:300]
		}
		dst.Set("trace", append([]any{}, tr...))
	}
	if d, ok := m.Get("durationMs").(float64); ok {
		dst.Set("durationMs", d)
	}
	switch u := m.Get("usage").(type) {
	case *util.Obj, []any:
		dst.Set("usage", u)
	}
	if truthy(m.Get("stopped")) {
		dst.Set("stopped", true)
	}
	withModel(dst, m.Get("model"))
	if s, ok := m.Get("responseModel").(string); ok && util.JSTrim(s) != "" {
		dst.Set("responseModel", clisdk.Slice0(util.JSTrim(s), 200))
	}
}

// OpenSessionKeys = openSessionKeys（插入序）。
func (o *Orchestrator) OpenSessionKeys() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := []string{}
	seen := map[string]bool{}
	for _, k := range o.tabs.Keys() {
		x := o.tabLocked(k)
		if sid := x.Get("cliSessionId"); truthy(sid) {
			key := str(x, "backend") + ":" + jsStr(sid)
			if !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	return out
}

func (o *Orchestrator) findSessionTabLocked(backend, sessionID any) *util.Obj {
	for _, k := range o.tabs.Keys() {
		x := o.tabLocked(k)
		if x.Get("backend") == backend && x.Get("cliSessionId") == sessionID {
			return x
		}
	}
	return nil
}

// SyncOpenSessionTitle = syncOpenSessionTitle。
func (o *Orchestrator) SyncOpenSessionTitle(backend, sessionID string, title any) {
	next := ""
	if title != nil {
		next = clisdk.Slice0(util.JSTrim(jsStr(title)), 60)
	}
	if next == "" {
		return
	}
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	tab := o.findSessionTabLocked(backend, sessionID)
	if tab == nil || str(tab, "title") == next {
		o.mu.Unlock()
		return
	}
	// 首条发送时写入的截取标题（autoTitlePending）也让位给 CLI 自己的标题，之后不再被智能标题覆盖
	if _, pending := o.autoTitlePending[str(tab, "id")]; !pending && !isGeneratedTabTitle(str(tab, "title"), backend) {
		o.mu.Unlock()
		return
	}
	tab.Set("title", next)
	delete(o.autoTitlePending, str(tab, "id"))
	eff := o.prepareChangedLocked(sbxStatus)
	o.mu.Unlock()
	o.flushChanged(eff)
}

// OpenHistorySession = openHistorySession → {tab, reused}。
func (o *Orchestrator) OpenHistorySession(h *util.Obj) *util.Obj {
	o.mu.Lock()
	existing := o.findSessionTabLocked(h.Get("backend"), h.Get("sessionId"))
	var existingID string
	var existingSnap *util.Obj
	if existing != nil {
		existingID = str(existing, "id")
		existingSnap = existing.Clone()
	}
	o.mu.Unlock()
	if existingSnap != nil {
		o.restoreHistoryImages(existingID, h.Get("messages"))
		o.SetActiveTab(existingID)
		o.mu.Lock()
		if cur := o.tabLocked(existingID); cur != nil {
			existingSnap = cur.Clone()
		}
		o.mu.Unlock()
		return util.NewObj("tab", existingSnap, "reused", true)
	}
	opts := util.NewObj("backend", h.Get("backend"), "cwd", h.Get("cwd"), "title", h.Get("title"),
		"messages", h.Get("messages"), "cliSessionId", h.Get("sessionId"))
	if h.Get("source") != "thirdParty" && truthy(h.Get("modelOverride")) {
		opts.Set("modelOverride", h.Get("modelOverride"))
	}
	opts.Set("reasoningEffort", h.Get("reasoningEffort"))
	opts.Set("permissionMode", h.Get("permissionMode"))
	opts.Set("permissionModeSource", h.Get("permissionModeSource"))
	for _, k := range []string{"source", "lastServedRef", "accountId"} {
		if truthy(h.Get(k)) {
			opts.Set(k, h.Get(k))
		}
	}
	return util.NewObj("tab", o.CreateTab(opts), "reused", false)
}

// SeedTabMessages = seedTabMessages。
func (o *Orchestrator) SeedTabMessages(id string, messages []any) *util.Obj {
	if id == MainTabID {
		throw(i18n.T("electron.common.cannot-write-a-cli-transcript-on-the-main"))
	}
	o.mu.Lock()
	tab := o.tabLocked(id)
	if tab == nil {
		o.mu.Unlock()
		throw(i18n.T("electron.common.tab-not-found"))
	}
	be := str(tab, "backend")
	hasSid := truthy(tab.Get("cliSessionId"))
	store := o.imageStoreForLocked(id)
	o.mu.Unlock()

	if builtin.InteractiveOnly(be) && !hasSid && len(messages) > 0 {
		throw(i18n.T("electron.common.cli-interactive-only-no-fork", backendTitle(be)))
	}
	seeded := seedMessages(messages, nowMs)
	if store != nil {
		store.Messages(seeded, be)
	}

	sbxStatus := o.SandboxStatus()
	var eff changedEffect
	var res *util.Obj
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab = o.requireTabLocked(id)
		o.messages[id] = seeded
		o.persistMessagesLocked(id)
		if len(seeded) > 0 {
			tab.Set("updatedAt", seeded[len(seeded)-1].Get("timestamp"))
		}
		if !truthy(tab.Get("cliSessionId")) {
			if len(seeded) > 0 {
				o.setCarriedLocked(tab, seeded, "")
			} else {
				o.setCarriedLocked(tab, nil, "")
			}
		}
		eff = o.prepareChangedLocked(sbxStatus)
		res = tab.Clone()
	}()
	o.flushChanged(eff)
	return res
}
