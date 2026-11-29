package harness

// orchestrator_tabops.go：setBackend … send 与
// createTab … effectiveOverrides：标签的创建 / 关闭 / 各项设置、模型目录与来源。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
)

// strP：字符串字段（非字符串 / 缺省 = nil）。
func strP(o *util.Obj, k string) *string {
	if s, ok := o.Get(k).(string); ok {
		return &s
	}
	return nil
}

// trimOrNil = `x?.trim() || null`。
func trimOrNil(v any) *string {
	if s, ok := v.(string); ok {
		if t := util.JSTrim(s); t != "" {
			return &t
		}
	}
	return nil
}

func anyOf(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func isBuiltin(b string) bool { return builtin.IsBuiltinCliID(b) }

// SetBackend = setBackend。
func (o *Orchestrator) SetBackend(backend any) *util.Obj {
	o.SetTabBackend(MainTabID, backend)
	return o.State()
}

// ClearTabCarry = clearTabCarry。
func (o *Orchestrator) ClearTabCarry(id string) *util.Obj {
	tab := o.requireTab(id)
	o.setCarried(tab, nil, "")
	o.changed()
	return tab.Clone()
}

func (o *Orchestrator) findUser(id, messageID string) int {
	for i, m := range o.TabMessages(id) {
		if m.Get("id") == messageID && m.Get("role") == "user" {
			return i
		}
	}
	return -1
}

func msgsCopy(list []*util.Obj) []*util.Obj { return append([]*util.Obj{}, list...) }

// RewindTab = rewindTab（async）。
func (o *Orchestrator) RewindTab(id, messageID string) *jsrt.Promise[[]*util.Obj] {
	return jsrt.Async(func() ([]*util.Obj, error) {
		tab := o.requireTab(id)
		if id == MainTabID {
			throw(i18n.T("electron.common.cannot-write-a-cli-transcript-on-the-main"))
		}
		busy := func() bool { s := tab.Get("status"); return s == "running" || s == "queued" }
		if busy() {
			throw(i18n.T("electron.common.previous-turn-still-running"))
		}
		start := o.findUser(id, messageID)
		if start < 0 {
			throw(i18n.T("electron.common.message-not-found"))
		}
		backend := str(tab, "backend")
		if backend != "claude" && backend != "codex" {
			o.messages[id] = o.TabMessages(id)[:start]
			o.persistMessages(id)
			delete(o.progress, id)
			o.changed()
			return msgsCopy(o.messages[id]), nil
		}
		sessionID := strP(tab, "cliSessionId")
		claudeAt := ""
		codexReverted := false
		if sessionID != nil && *sessionID != "" && backend == "claude" {
			env := usage.ProcessEnv().Clone().Assign(o.launchEnvOf(tab))
			dir := usage.ClaudeConfigDir(o.home, env)
			cwd, sid := str(tab, "cwd"), *sessionID
			claudeAt, _ = jsrt.Await(ioAsync(func() string { return cli.ClaudeRewindPoint(dir, cwd, sid, messageID) }))
		} else if sessionID != nil && *sessionID != "" && backend == "codex" {
			if turnID := codexRevertTarget(o.TabMessages(id), start, *sessionID); turnID != "" {
				codexReverted, _ = jsrt.Await(o.revertCodexThread(tab, *sessionID, turnID))
			}
		}
		if busy() {
			throw(i18n.T("electron.common.previous-turn-still-running"))
		}
		idx := o.findUser(id, messageID)
		if idx < 0 {
			throw(i18n.T("electron.common.message-not-found"))
		}
		if codexReverted {
			o.teardownAcpLive(id)
		} else {
			o.teardownClaudeLive(id)
		}
		list := o.TabMessages(id)[:idx]
		o.messages[id] = list
		o.persistMessages(id)
		cur := strP(tab, "cliSessionId")
		same := sessionID != nil && cur != nil && *cur == *sessionID
		if same && claudeAt != "" {
			tab.Set("claudeResumeAt", util.NewObj("sessionId", *sessionID, "at", claudeAt))
			o.setCarried(tab, nil, "")
		} else if same && codexReverted {
			tab.Delete("claudeResumeAt")
			o.setCarried(tab, nil, "")
		} else {
			tab.Delete("claudeResumeAt")
			tab.Set("cliSessionId", nil)
			if len(list) > 0 {
				o.setCarried(tab, list, str(tab, "cwd"))
			} else {
				o.setCarried(tab, nil, str(tab, "cwd"))
			}
		}
		delete(o.progress, id)
		o.changed()
		return msgsCopy(list), nil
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
func (o *Orchestrator) revertCodexThread(tab *util.Obj, threadID, beforeTurnID string) *jsrt.Promise[bool] {
	return jsrt.Async(func() (bool, error) {
		if !o.usesCodexApp() {
			return false, nil
		}
		live, err := jsrt.Await(o.ensureCodexLive(tab, nil))
		if err == nil {
			if live.turn != nil || live.threadID == nil || *live.threadID != threadID {
				return false, nil
			}
			_, err = jsrt.Await(live.driver.Conn.Request("thread/revert", util.NewObj("threadId", threadID, "beforeTurnId", beforeTurnID), rpc.RequestOptions{}))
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
	if o.tab(tabID) == nil {
		return
	}
	for _, m := range o.TabMessages(tabID) {
		if m.Get("id") == messageID {
			m.Set("cliTurn", turn)
			o.persistMessages(tabID)
			return
		}
	}
}

// launchEnvOf = launchEnvOf（launchFor 抛错时 {}）。
func (o *Orchestrator) launchEnvOf(tab *util.Obj) (env *util.Obj) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(jsrt.JSThrow); !ok {
				panic(r)
			}
			env = util.NewObj()
		}
	}()
	return o.launchFor(tab).env
}

// Send = send。
func (o *Orchestrator) Send(prompt string) *jsrt.Promise[*util.Obj] {
	return o.SendTab(MainTabID, prompt, nil, false)
}

// ───────────────────────── 标签 ─────────────────────────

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

// CreateTab = createTab(opts)；opts nil = {}。
func (o *Orchestrator) CreateTab(opts *util.Obj) *util.Obj {
	if opts == nil {
		opts = util.NewObj()
	}
	backendV := opts.Get("backend")
	if backendV == nil {
		backendV = "claude"
	}
	if !isBackend(backendV) || backendV == "nomi" {
		throw(i18n.T("electron.common.new-tabs-can-only-use-a-coding-agent"))
	}
	backend := backendV.(string)
	if builtin.InteractiveOnly(backend) && (opts.Get("delegation") != nil || opts.Get("subagentOf") != nil) {
		throw(i18n.T("electron.common.cli-interactive-only-no-delegate", backendTitle(backend)))
	}
	if builtin.InteractiveOnly(backend) && !truthy(opts.Get("cliSessionId")) {
		if rawMsgs, ok := opts.Get("messages").([]any); ok && len(rawMsgs) > 0 {
			throw(i18n.T("electron.common.cli-interactive-only-no-fork", backendTitle(backend)))
		}
	}
	// 项目：工作目录默认是它的主文件夹（委派的 worktree 标签会另给 cwd）
	projectID, _ := opts.Get("projectId").(string)
	projectPrimary := ""
	if projectID != "" {
		if projectPrimary, _ = o.projectRoots(projectID); projectPrimary == "" {
			throw(i18n.T("electron.common.invalid-working-directory"))
		}
	}
	var cwd string
	switch {
	case truthy(opts.Get("cwd")):
		cwd = validDir(jsStr(opts.Get("cwd")))
		o.checkCwd(cwd)
		o.rememberCwd(cwd)
	case projectPrimary != "":
		cwd = validDir(projectPrimary)
		o.checkCwd(cwd)
		o.rememberCwd(cwd)
	default:
		cwd = o.EnsureDefaultDir(str(o.tab(o.activeTabID), "cwd"))
	}
	// 没指定项目：工作目录在某个已有项目里就直接归进去（本机历史打开的会话、委派开的 worktree 标签等），
	// 不然侧栏里落到「其他对话」，启动时也带不上项目的其余文件夹。项目主文件夹此刻不能用时不归
	if projectID == "" && o.d.ProjectFor != nil {
		if pid := o.d.ProjectFor(cwd); pid != "" {
			if primary, _ := o.projectRoots(pid); primary != "" {
				projectID = pid
			}
		}
	}
	now := nowMs()
	sameKind := 0
	for _, k := range o.tabs.Keys() {
		x := o.tab(k)
		if str(x, "backend") == backend {
			sameKind++
		}
	}
	baseTitle := backendTitle(backend)
	title := ""
	if s, ok := opts.Get("title").(string); ok {
		title = clisdk.Slice0(util.JSTrim(s), 60)
	}
	if title == "" {
		if sameKind > 0 {
			title = fmt.Sprintf("%s %d", baseTitle, sameKind+1)
		} else {
			title = baseTitle
		}
	}
	pm := opts.Get("permissionMode")
	internalBypass := opts.Get("delegation") != nil || opts.Get("subagentOf") != nil
	explicit := cli.IsPermissionMode(pm) && (pm != "bypass" || internalBypass)
	mode := o.newTabMode()
	if builtin.InteractiveOnly(backend) && mode == "bypass" {
		mode = "auto"
	}
	if explicit {
		mode = pm.(string)
	}
	effMode, _ := cli.EffectiveMode(backend, mode)
	tab := util.NewObj("id", clisdk.RandomUUID(), "title", title, "backend", backend)
	if projectID != "" {
		tab.Set("projectId", projectID)
	}
	tab.Set("cwd", cwd).Set("cliSessionId", anyOf(trimOrNil(opts.Get("cliSessionId")))).
		Set("status", "idle").Set("unread", 0.0).Set("createdAt", now).Set("updatedAt", now).
		Set("permissionMode", effMode)
	if truthy(opts.Get("permissionModeSource")) {
		tab.Set("permissionModeSource", opts.Get("permissionModeSource"))
	}
	if del, _ := opts.Get("delegation").(*util.Obj); del != nil {
		d := util.NewObj("by", "nomi")
		if truthy(del.Get("callId")) {
			d.Set("callId", del.Get("callId"))
		}
		d.Set("goal", clisdk.Slice0(jsStr(del.Get("goal")), 200))
		if truthy(del.Get("taskId")) {
			d.Set("taskId", del.Get("taskId"))
		}
		if truthy(del.Get("parentTaskId")) {
			d.Set("parentTaskId", del.Get("parentTaskId"))
		}
		if truthy(del.Get("githubAccess")) {
			d.Set("githubAccess", true)
		}
		if g := sandboxGrantList(del.Get("sandboxGrants")); len(g) > 0 {
			d.Set("sandboxGrants", g)
		}
		if k, _ := del.Get("reuseKey").(string); k != "" {
			d.Set("reuseKey", k)
		}
		d.Set("approvals", util.NewObj("asked", 0.0, "denied", 0.0, "timedOut", 0.0))
		tab.Set("delegation", d)
	}
	// subagentOf：接着某个子代理自己的会话往下说的标签（orchestrator_subagent.go），子任务侧栏按它找回来
	if so, _ := opts.Get("subagentOf").(*util.Obj); so != nil && truthy(so.Get("tabId")) {
		x := util.NewObj("tabId", jsStr(so.Get("tabId")))
		for _, k := range []string{"callId", "agentId"} {
			if v, ok := so.Get(k).(string); ok && v != "" {
				x.Set(k, clisdk.Slice0(v, 200))
			}
		}
		tab.Set("subagentOf", x)
	}
	want, _ := opts.Get("source").(string)
	tab.Set("source", o.defaultSource(backend, want))
	if tab.Get("source") == "official" && isAccountBackend(backend) && !cli.LauncherManagesLogin(backend) {
		var acc *string
		if truthy(opts.Get("accountId")) {
			s := jsStr(opts.Get("accountId"))
			acc = &s
		} else {
			acc = o.defaultAccountId(backend)
		}
		if acc != nil && *acc != "" {
			tab.Set("accountId", *acc)
		}
	}
	o.inheritSettings(tab, explicit)
	if mo, ok := opts.Get("modelOverride").(string); ok && mo != "" && clisdk.IsValidModelID(mo) {
		tab.Set("modelOverride", mo)
	}
	if ref, ok := opts.Get("lastServedRef").(string); ok && o.sourceOf(tab) == "thirdParty" && ref != "" && clisdk.IsValidModelID(ref) {
		tab.Set("lastServedRef", ref)
		tab.Set("modelOverride", nil)
	}
	if re := opts.Get("reasoningEffort"); truthy(re) && clisdk.IsReasoningEffort(re) {
		tab.Set("reasoningEffort", re)
	}
	if o.sourceOf(tab) == "thirdParty" && o.d.Gateway != nil && !truthy(tab.Get("modelOverride")) && !truthy(tab.Get("lastServedRef")) {
		d := o.d.Gateway.Defaults(backend)
		if d.Model == nil || *d.Model == "" {
			if tp := o.defaultThirdPartyModel(backend); tp != nil && *tp != "" {
				tab.Set("modelOverride", *tp)
			}
		}
	}
	id := str(tab, "id")
	o.tabs.Set(id, tab)
	if truthy(opts.Get("delegation")) {
		o.delegatedUnsent[id] = true
	}
	var seeded []*util.Obj
	if raw, ok := opts.Get("messages").([]any); ok {
		seeded = seedMessages(raw, func() float64 { return now })
	} else {
		seeded = []*util.Obj{}
	}
	if o.d.ImageStore != nil {
		o.imageStoreFor(id).Messages(seeded, str(tab, "backend"))
	}
	o.messages[id] = seeded
	if len(seeded) > 0 {
		o.persistMessages(id)
		tab.Set("updatedAt", seeded[len(seeded)-1].Get("timestamp"))
		if !truthy(tab.Get("cliSessionId")) {
			o.setCarried(tab, seeded, "")
		}
	}
	if opts.Get("activate") != false {
		o.activeTabID = id
	}
	o.changed()
	o.prewarm(id)
	return tab.Clone()
}

// OpenSessionKeys = openSessionKeys（插入序）。
func (o *Orchestrator) OpenSessionKeys() []string {
	out := []string{}
	seen := map[string]bool{}
	for _, k := range o.tabs.Keys() {
		x := o.tab(k)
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

func (o *Orchestrator) findSessionTab(backend, sessionID any) *util.Obj {
	for _, k := range o.tabs.Keys() {
		x := o.tab(k)
		if x.Get("backend") == backend && x.Get("cliSessionId") == sessionID {
			return x
		}
	}
	return nil
}

// SyncOpenSessionTitle = syncOpenSessionTitle。
func (o *Orchestrator) SyncOpenSessionTitle(backend, sessionID string, title any) {
	tab := o.findSessionTab(backend, sessionID)
	next := ""
	if title != nil {
		next = clisdk.Slice0(util.JSTrim(jsStr(title)), 60)
	}
	if tab == nil || next == "" || str(tab, "title") == next {
		return
	}
	// 首条发送时写入的截取标题（autoTitlePending）也让位给 CLI 自己的标题，之后不再被智能标题覆盖
	if _, pending := o.autoTitlePending[str(tab, "id")]; !pending && !isGeneratedTabTitle(str(tab, "title"), backend) {
		return
	}
	tab.Set("title", next)
	delete(o.autoTitlePending, str(tab, "id"))
	o.changed()
}

// OpenHistorySession = openHistorySession → {tab, reused}。
func (o *Orchestrator) OpenHistorySession(h *util.Obj) *util.Obj {
	if existing := o.findSessionTab(h.Get("backend"), h.Get("sessionId")); existing != nil {
		o.restoreHistoryImages(str(existing, "id"), h.Get("messages"))
		o.SetActiveTab(str(existing, "id"))
		return util.NewObj("tab", existing.Clone(), "reused", true)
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
	tab := o.requireTab(id)
	if id == MainTabID {
		throw(i18n.T("electron.common.cannot-write-a-cli-transcript-on-the-main"))
	}
	if be := str(tab, "backend"); builtin.InteractiveOnly(be) && !truthy(tab.Get("cliSessionId")) && len(messages) > 0 {
		throw(i18n.T("electron.common.cli-interactive-only-no-fork", backendTitle(be)))
	}
	seeded := seedMessages(messages, nowMs)
	if o.d.ImageStore != nil {
		o.imageStoreFor(id).Messages(seeded, str(tab, "backend"))
	}
	o.messages[id] = seeded
	o.persistMessages(id)
	if len(seeded) > 0 {
		tab.Set("updatedAt", seeded[len(seeded)-1].Get("timestamp"))
	}
	if !truthy(tab.Get("cliSessionId")) {
		if len(seeded) > 0 {
			o.setCarried(tab, seeded, "")
		} else {
			o.setCarried(tab, nil, "")
		}
	}
	o.changed()
	return tab.Clone()
}

// CloseTab = closeTab。
func (o *Orchestrator) CloseTab(id string) *util.Obj {
	o.stopTaskSend(id)
	o.thawIfFrozen(id)
	if id == MainTabID {
		throw(i18n.T("electron.common.the-main-chat-tab-cannot-be-closed"))
	}
	tab := o.requireTab(id)
	// 看板冻结（SIGSTOP）的标签先恢复并清掉冻结记录：不再经 CancelTab，这里不做的话
	// 关掉的标签会一直留在冻结列表（并写进磁盘），看板上显示一个已不存在的「已暂停」
	o.thawIfFrozen(id)
	finishClose := o.beginHistoryClose(tab)
	defer finishClose()
	// Closing a tab ends its process, rather than only interrupting a turn.
	// Abort setup too: an awaited launch must not spawn after the tab is gone.
	if send := o.sendAborts[id]; send != nil {
		send.Abort()
	}
	delete(o.live.claudeStarting, id)
	o.teardownClaudeLive(id)
	if child := o.children.Get(id); child != nil {
		killTree(child)
		o.children.Delete(id)
	}
	for _, child := range o.tabProcs[id] {
		if procAlive(child) {
			killTree(child)
		}
	}
	delete(o.tabProcs, id)
	o.clearPermissionTimeouts(id)
	o.forgetSandbox(id)
	order := o.tabs.Keys()
	idx := -1
	for i, k := range order {
		if k == id {
			idx = i
		}
	}
	o.tabs.Delete(id)
	delete(o.messages, id)
	delete(o.migratedImgTabs, id)
	delete(o.delegatedUnsent, id)
	delete(o.stopBeforeStart, id)
	delete(o.tabFileBytes, id)
	delete(o.progress, id)
	o.writer.Cancel(o.messagesPath(id))
	_ = os.RemoveAll(o.messagesPath(id))
	if o.d.CloseTabCleanup != nil {
		go o.d.CloseTabCleanup(id)
	}
	_ = os.RemoveAll(o.carryPath(id))
	if b := str(tab, "backend"); isBuiltin(b) {
		o.dropTabBinding(tab)
		if o.d.Gateway != nil {
			o.d.Gateway.ReleaseAgent(b, id)
		}
	}
	if o.activeTabID == id {
		rest := removeS(order, id)
		i := idx - 1
		if i < 0 {
			i = 0
		}
		if i < len(rest) {
			o.activeTabID = rest[i]
		} else {
			o.activeTabID = MainTabID
		}
	}
	o.changed()
	return o.ListTabs()
}

// RenameTab = renameTab。
func (o *Orchestrator) RenameTab(id string, title any) *util.Obj {
	tab := o.requireTab(id)
	next := ""
	if title != nil {
		next = clisdk.Slice0(util.JSTrim(jsStr(title)), 60)
	}
	if next == "" {
		throw(i18n.T("electron.common.title-cannot-be-empty"))
	}
	tab.Set("title", next)
	delete(o.autoTitlePending, id)
	o.changed()
	return tab.Clone()
}

// ApplyAutoTitle = applyAutoTitle：仅 autoTitlePending 时生效；成功后清门控。
func (o *Orchestrator) ApplyAutoTitle(id string, title any) *util.Obj {
	if _, ok := o.autoTitlePending[id]; !ok {
		return nil
	}
	tab := o.tab(id)
	if tab == nil {
		return nil
	}
	next := ""
	if title != nil {
		next = clisdk.Slice0(util.JSTrim(jsStr(title)), 60)
	}
	if next == "" {
		return nil
	}
	tab.Set("title", next)
	delete(o.autoTitlePending, id)
	o.changed()
	return tab.Clone()
}

// HasTab 判断指定标签是否存在
func (o *Orchestrator) HasTab(id string) bool {
	return o.tab(id) != nil
}

// SetActiveTab = setActiveTab。
func (o *Orchestrator) SetActiveTab(id string) *util.Obj {
	prev := o.activeTabID
	tab := o.requireTab(id)
	dirty := false
	if prev != "" && prev != id && o.isTransientEmptyTab(o.tab(prev)) {
		o.discardEmptyTab(prev)
		dirty = true
	}
	if o.reconcileEmptyTabSource(tab) {
		dirty = true
	}
	o.prewarm(str(tab, "id"))
	// 已经在这个标签上且没有新结果 / 完成点：无事可做（刚清理或纠偏过仍须通知视图）。
	// 有完成点时也要往下走——用户点一下就是「看到了」，点得消失。
	pending := jsToNumber(tab.Get("unread")) != 0 || truthy(tab.Get("finished"))
	if o.activeTabID == str(tab, "id") && !pending && !dirty {
		return o.ListTabs()
	}
	o.activeTabID = str(tab, "id")
	tab.Set("unread", 0.0)
	tab.Delete("finished")
	o.changed()
	return o.ListTabs()
}

var spaceDigitsRe = regexp.MustCompile(`^ \d+$`)

// SetTabBackend = setTabBackend。
func (o *Orchestrator) SetTabBackend(id string, backendV any) *util.Obj {
	tab := o.requireTab(id)
	if !isBackend(backendV) {
		throw(i18n.T("electron.common.unknown-backend"))
	}
	backend := backendV.(string)
	if backend == "nomi" && id != MainTabID {
		throw(i18n.T("electron.common.new-tabs-can-only-use-a-coding-agent"))
	}
	if s := tab.Get("status"); s == "running" || s == "queued" {
		throw(i18n.T("electron.common.previous-turn-still-running"))
	}
	switched := backend != str(tab, "backend")
	if switched {
		oldBackend := str(tab, "backend")
		if builtin.InteractiveOnly(oldBackend) || builtin.InteractiveOnly(backend) {
			throw(i18n.T("electron.common.cli-interactive-only-no-switch", backendTitle(oldBackend), backendTitle(backend)))
		}
		o.teardownClaudeLive(id)
		o.teardownCodexLive(id)
		o.teardownAcpLive(id)
		tab.Set("cliSessionId", nil)
		tab.Delete("permissionModeSource")
		oldDefault := backendTitle(str(tab, "backend"))
		title := str(tab, "title")
		if strings.HasPrefix(title, oldDefault) {
			rest := title[len(oldDefault):]
			if rest == "" || spaceDigitsRe.MatchString(rest) {
				sameKind := 0
				for _, k := range o.tabs.Keys() {
					if x := o.tab(k); k != id && x.Get("backend") == backend {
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
			tab.Set("source", o.defaultSource(backend, ""))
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
			d := o.d.Gateway.Defaults(backend)
			if d.Model == nil || *d.Model == "" {
				if tp := o.defaultThirdPartyModel(backend); tp != nil && *tp != "" {
					tab.Set("modelOverride", *tp)
				}
			}
		}
		o.changed()
	}
	return tab.Clone()
}

// defaultSource = defaultSource(backend, want?)；want "" = undefined。
// 没有官方账号能力的内置 agent（dsh、Gemini）只有第三方来源；有官方账号能力、但既无已登录官方账号又无本机登录时，
// 若网关存在可用的第三方模型则自动回退第三方来源（无默认且多家供应商时进入待选态）。
func (o *Orchestrator) defaultSource(backend, want string) string {
	g := o.d.Gateway
	if !isBuiltin(backend) {
		return "official"
	}
	if !isAccountBackend(backend) {
		if builtin.LocalOnly(backend) {
			return "local"
		}
		return "thirdParty"
	}
	if want == "local" {
		return "local"
	}
	if want == "thirdParty" && g != nil {
		return "thirdParty"
	}
	if want == "official" {
		return "official"
	}
	hasOff := o.hasSignedInOfficialAccount(backend)
	hasLoc := o.hasLocalLogin(backend)
	if g == nil {
		if !hasOff && hasLoc {
			return "local"
		}
		return "official"
	}
	d := g.Defaults(backend)
	hasTp := o.hasThirdPartyModelFor(backend)
	switch d.Source {
	case "thirdParty":
		if hasTp {
			return "thirdParty"
		}
	case "local":
		if hasLoc {
			return "local"
		}
		if hasOff {
			return "official"
		}
		if hasTp {
			return "thirdParty"
		}
		return "local"
	}
	if hasOff && !cli.LauncherManagesLogin(backend) {
		return "official"
	}
	if hasLoc {
		return "local"
	}
	if hasTp {
		return "thirdParty"
	}
	return "official"
}

// hasSignedInOfficialAccount：有没有已登录的 Nomi 管理官方账号（账号服务不可用时按有处理，不改来源）。
func (o *Orchestrator) hasSignedInOfficialAccount(backend string) bool {
	if o.d.Accounts == nil {
		return true
	}
	if p, ok := o.d.Accounts.(ports.AccountSignInPresence); ok {
		has := true
		func() {
			defer func() { _ = recover() }()
			has = p.HasSignedInAccount(backend)
		}()
		return has
	}
	p, ok := o.d.Accounts.(ports.AccountPresence)
	if !ok {
		return true
	}
	has := true
	func() {
		defer func() { _ = recover() }()
		has = p.HasAccount(backend)
	}()
	return has
}

// hasOfficialAccount：有没有可用的官方/本机登录能力（兼容旧测试调用，LauncherManagesLogin 时视同可用）。
func (o *Orchestrator) hasOfficialAccount(backend string) bool {
	if cli.LauncherManagesLogin(backend) {
		return true
	}
	return o.hasSignedInOfficialAccount(backend)
}

// hasLocalLogin：本机环境是否已检测到登录（优先使用测试注入的 o.home，避免读取宿主机真实目录）。
func (o *Orchestrator) hasLocalLogin(backend string) bool {
	if !isAccountBackend(backend) {
		return false
	}
	if o.home != "" && o.home != usage.Homedir() {
		return cli.HasLocalLogin(backend, o.home)
	}
	return cli.HasLocalLogin(backend, "")
}

var nonCodingModelParts = []string{
	"embed", "rerank", "tts", "whisper", "audio", "realtime",
	"moderation", "safeguard", "ocr", "lyria", "voxtral", "pixtral",
	"image", "dall-e", "flux", "video", "seedance",
}

func isNonCodingThirdPartyRef(ref string) bool {
	bare := ref
	if i := strings.IndexByte(ref, '/'); i >= 0 {
		bare = ref[i+1:]
	}
	bare = strings.ToLower(strings.TrimSpace(bare))
	for _, part := range nonCodingModelParts {
		if strings.Contains(bare, part) {
			return true
		}
	}
	return false
}

// hasThirdPartyModelFor：网关当前是否存在至少一个可用第三方模型（优先检查编码模型，全为非编码时退回任意可用模型；
// Models() 为空时仅在 Defaults(backend).Model 已配置时视同可用以兼容精简测试桩）。
func (o *Orchestrator) hasThirdPartyModelFor(backend string) bool {
	g := o.d.Gateway
	if g == nil {
		return false
	}
	ms := g.Models()
	if len(ms) == 0 {
		if backend != "" {
			if d := g.Defaults(backend); d.Model != nil && *d.Model != "" {
				return true
			}
		}
		return false
	}
	for _, m := range ms {
		if m.Ref != "" && !isNonCodingThirdPartyRef(m.Ref) {
			return true
		}
	}
	for _, m := range ms {
		if m.Ref != "" {
			return true
		}
	}
	return false
}

func isGatewayScope(scope *string) bool {
	return scope != nil && *scope == gatewayScope
}

// defaultThirdPartyModel：优先返回 CLI 显式绑定的网关默认模型（且仍在目录中）；若未绑定且网关当前恰好只有一家
// 可用的第三方供应商，直接回退到该供应商的首个可用编码模型；多供应商无默认时返回 nil（进入显式待选态）。
func (o *Orchestrator) defaultThirdPartyModel(backend string) *string {
	g := o.d.Gateway
	if g == nil {
		return nil
	}
	if m := g.Defaults(backend).Model; m != nil && *m != "" && o.gatewayHasModel(*m) {
		return m
	}
	singleOf := func(skipNonCoding bool) *string {
		var onlyProvider, firstRef string
		for _, m := range g.Models() {
			if skipNonCoding && isNonCodingThirdPartyRef(m.Ref) {
				continue
			}
			idx := strings.IndexByte(m.Ref, '/')
			if idx <= 0 || idx == len(m.Ref)-1 {
				continue
			}
			pid := m.Ref[:idx]
			if onlyProvider == "" {
				onlyProvider = pid
				firstRef = m.Ref
			} else if pid != onlyProvider {
				return nil
			}
		}
		if firstRef == "" {
			return nil
		}
		return &firstRef
	}
	if ref := singleOf(true); ref != nil {
		return ref
	}
	hasCoding := false
	for _, m := range g.Models() {
		if !isNonCodingThirdPartyRef(m.Ref) {
			idx := strings.IndexByte(m.Ref, '/')
			if idx > 0 && idx < len(m.Ref)-1 {
				hasCoding = true
				break
			}
		}
	}
	if hasCoding {
		return nil
	}
	return singleOf(false)
}

// isTransientEmptyTab：判断标签是否仍是未发过任何消息、无状态痕迹的瞬态空标签（只读无副作用）。
func (o *Orchestrator) isTransientEmptyTab(tab *util.Obj) bool {
	if tab == nil {
		return false
	}
	id := str(tab, "id")
	if id == "" || id == MainTabID {
		return false
	}
	if truthy(tab.Get("cliSessionId")) || truthy(tab.Get("delegation")) || truthy(tab.Get("subagentOf")) {
		return false
	}
	st := str(tab, "status")
	if st == "running" || st == "queued" || st == "error" || truthy(tab.Get("lastError")) {
		return false
	}
	if truthy(tab.Get("carriedMessages")) || truthy(tab.Get("finished")) || o.delegatedUnsent[id] {
		return false
	}
	if list, ok := o.messages[id]; ok {
		if len(list) > 0 {
			return false
		}
	} else if len(o.readMessagesFile(id)) > 0 {
		return false
	}
	if _, err := os.Stat(o.carryPath(id)); err == nil {
		return false
	}
	return true
}

// discardEmptyTab：静默清理瞬态空标签及其进程与临时文件，不修改 o.activeTabID / 不触发 changed。
func (o *Orchestrator) discardEmptyTab(id string) {
	if id == "" || id == MainTabID {
		return
	}
	tab := o.tab(id)
	if tab == nil {
		return
	}
	if send := o.sendAborts[id]; send != nil {
		send.Abort()
	}
	delete(o.live.claudeStarting, id)
	o.teardownClaudeLive(id)
	o.teardownCodexLive(id)
	o.teardownAcpLive(id)
	if child := o.children.Get(id); child != nil {
		killTree(child)
		o.children.Delete(id)
	}
	for _, child := range o.tabProcs[id] {
		if procAlive(child) {
			killTree(child)
		}
	}
	delete(o.tabProcs, id)
	o.clearPermissionTimeouts(id)
	o.forgetSandbox(id)
	o.tabs.Delete(id)
	delete(o.messages, id)
	delete(o.migratedImgTabs, id)
	delete(o.delegatedUnsent, id)
	delete(o.stopBeforeStart, id)
	delete(o.tabFileBytes, id)
	delete(o.progress, id)
	delete(o.autoTitlePending, id)
	o.writer.Cancel(o.messagesPath(id))
	_ = os.RemoveAll(o.messagesPath(id))
	if o.d.CloseTabCleanup != nil {
		go o.d.CloseTabCleanup(id)
	}
	_ = os.RemoveAll(o.carryPath(id))
	if b := str(tab, "backend"); isBuiltin(b) {
		o.dropTabBinding(tab)
		if o.d.Gateway != nil {
			o.d.Gateway.ReleaseAgent(b, id)
		}
	}
}

// reconcileEmptyTabSource：对尚未说话的空标签纠偏不可用来源或失效第三方模型；返回是否有改动。
func (o *Orchestrator) reconcileEmptyTabSource(tab *util.Obj) bool {
	if !o.isTransientEmptyTab(tab) {
		return false
	}
	backend := str(tab, "backend")
	if !isBuiltin(backend) {
		return false
	}
	id := str(tab, "id")
	src := o.sourceOf(tab)
	teardown := func() {
		o.teardownClaudeLive(id)
		o.teardownCodexLive(id)
		o.teardownAcpLive(id)
		o.dropTabBinding(tab)
	}
	syncThirdPartyModel := func() bool {
		changed := false
		if o.d.Gateway != nil {
			if mo := trimOrNil(tab.Get("modelOverride")); mo != nil && !o.gatewayHasModel(*mo) {
				tab.Set("modelOverride", nil)
				changed = true
			}
			if !truthy(tab.Get("modelOverride")) && !truthy(tab.Get("lastServedRef")) {
				d := o.d.Gateway.Defaults(backend)
				if d.Model == nil || *d.Model == "" || !o.gatewayHasModel(*d.Model) {
					if def := o.defaultThirdPartyModel(backend); def != nil && *def != "" {
						tab.Set("modelOverride", *def)
						changed = true
					}
				}
			}
		}
		return changed
	}
	switch src {
	case "official":
		if !isAccountBackend(backend) || cli.LauncherManagesLogin(backend) || o.d.Accounts == nil || o.hasSignedInOfficialAccount(backend) {
			return false
		}
		if o.hasLocalLogin(backend) {
			teardown()
			tab.Set("source", "local")
			tab.Delete("accountId")
			o.adoptScope(tab)
			return true
		}
		if o.hasThirdPartyModelFor(backend) {
			teardown()
			tab.Set("source", "thirdParty")
			tab.Delete("accountId")
			o.adoptScope(tab)
			syncThirdPartyModel()
			return true
		}
		return false
	case "local":
		if o.hasLocalLogin(backend) {
			return false
		}
		if !cli.LauncherManagesLogin(backend) && o.d.Accounts != nil && o.hasSignedInOfficialAccount(backend) {
			teardown()
			tab.Set("source", "official")
			if acc := o.defaultAccountId(backend); acc != nil && *acc != "" {
				tab.Set("accountId", *acc)
			}
			o.adoptScope(tab)
			return true
		}
		if o.hasThirdPartyModelFor(backend) {
			teardown()
			tab.Set("source", "thirdParty")
			tab.Delete("accountId")
			o.adoptScope(tab)
			syncThirdPartyModel()
			return true
		}
		return false
	case "thirdParty":
		if isAccountBackend(backend) && !o.hasThirdPartyModelFor(backend) {
			if !cli.LauncherManagesLogin(backend) && o.d.Accounts != nil && o.hasSignedInOfficialAccount(backend) {
				teardown()
				tab.Set("source", "official")
				if acc := o.defaultAccountId(backend); acc != nil && *acc != "" {
					tab.Set("accountId", *acc)
				} else {
					tab.Delete("accountId")
				}
				o.adoptScope(tab)
				return true
			}
			if o.hasLocalLogin(backend) {
				teardown()
				tab.Set("source", "local")
				tab.Delete("accountId")
				o.adoptScope(tab)
				return true
			}
		}
		if syncThirdPartyModel() {
			teardown()
			return true
		}
		return false
	}
	return false
}

// ReconcileEmptyTabs：账号或网关供应商变化后，自动纠偏仍为空白的标签来源与失效模型。
func (o *Orchestrator) ReconcileEmptyTabs() {
	if o == nil || o.disposed {
		return
	}
	moved := false
	for _, k := range o.tabs.Keys() {
		if o.reconcileEmptyTabSource(o.tab(k)) {
			moved = true
		}
	}
	if moved {
		o.changed()
	}
}

// migrateLocalSignIn：旧版本的「本机登录」——标签上的 local-<kind> 账号去掉（跟随默认官方账号）；
// 没有官方账号能力的内置 agent（dsh、Gemini）原来的官方来源就是本机登录，改成第三方来源。返回是否改动。
func (o *Orchestrator) migrateLocalSignIn(tab *util.Obj) bool {
	changed := false
	if a, _ := tab.Get("accountId").(string); strings.HasPrefix(a, "local-") {
		tab.Delete("accountId")
		changed = true
	}
	b := str(tab, "backend")
	if builtin.LocalOnly(b) {
		if tab.Get("source") != "local" {
			tab.Set("source", "local")
			tab.Set("modelOverride", nil)
			tab.Set("reasoningEffort", nil)
			tab.Delete("modelByScope")
			tab.Set("modelScope", anyOf(o.scopeOf(tab)))
			changed = true
		}
		return changed
	}
	if isBuiltin(b) && !isAccountBackend(b) && tab.Get("source") != "thirdParty" {
		tab.Set("source", "thirdParty")
		tab.Set("modelOverride", nil)
		tab.Set("reasoningEffort", nil)
		tab.Delete("modelByScope")
		if truthy(tab.Get("cliSessionId")) {
			// 官方会话里的推理内容不能续到第三方接口：换新会话，带上原来的对话作前文
			tab.Set("cliSessionId", nil)
			if id := str(tab, "id"); id != MainTabID {
				o.setCarried(tab, o.readMessagesFile(id), str(tab, "cwd"))
			}
		}
		tab.Set("modelScope", anyOf(o.scopeOf(tab)))
		changed = true
	}
	return changed
}

// defaultAccountId：nil = null。
func (o *Orchestrator) defaultAccountId(backend string) *string {
	g := o.d.Gateway
	if g == nil || !isBuiltin(backend) {
		return nil
	}
	return g.Defaults(backend).AccountId
}

// SetTabSource = setTabSource(id, source, model?)；model nil = undefined。
func (o *Orchestrator) SetTabSource(id string, source any, model *string) *util.Obj {
	tab := o.requireTab(id)
	backend := str(tab, "backend")
	if backend == "nomi" {
		throw(i18n.T("electron.common.nomi-chat-has-no-source-to-choose"))
	}
	if source != "local" && source != "official" && source != "thirdParty" {
		throw(i18n.T("electron.common.unknown-source"))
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
	if s := tab.Get("status"); s == "running" || s == "queued" {
		throw(i18n.T("electron.common.switch-after-this-turn-finishes"))
	}
	ref := ""
	if model != nil {
		ref = util.JSTrim(*model)
	}
	if ref != "" && !clisdk.IsValidModelID(ref) {
		throw(i18n.T("electron.common.invalid-model-name"))
	}
	if source == o.sourceOf(tab) {
		if ref != "" {
			return o.SetTabModel(id, ref, "")
		}
		return tab.Clone()
	}
	if source == "thirdParty" && ref == "" {
		if !o.hasThirdPartyModelFor(backend) {
			throw(i18n.T("electron.common.assign-a-third-party-model-to-this-coding"))
		}
	}
	prevSource := o.sourceOf(tab)
	hadSession := truthy(tab.Get("cliSessionId")) || len(o.TabMessages(id)) > 0
	o.teardownClaudeLive(id)
	o.teardownCodexLive(id)
	o.teardownAcpLive(id)
	tab.Set("source", source)
	if source == "local" || source == "thirdParty" {
		tab.Delete("accountId")
	} else if source == "official" && !truthy(tab.Get("accountId")) && isAccountBackend(backend) && !cli.LauncherManagesLogin(backend) {
		if acc := o.defaultAccountId(backend); acc != nil && *acc != "" {
			tab.Set("accountId", *acc)
		}
	}
	o.adoptScope(tab)
	if ref != "" {
		tab.Set("modelOverride", ref)
	} else if source == "thirdParty" {
		if mo := trimOrNil(tab.Get("modelOverride")); mo != nil && !o.gatewayHasModel(*mo) {
			tab.Set("modelOverride", nil)
		}
	}
	if hadSession && (source == "official" || source == "local" || prevSource == "local" || backend == "codex") {
		tab.Set("cliSessionId", nil)
		o.setCarried(tab, o.TabMessages(id), str(tab, "cwd"))
	}
	o.changed()
	return tab.Clone()
}

// SetTabCwd = setTabCwd。
func (o *Orchestrator) SetTabCwd(id, cwd string, carry bool) *util.Obj {
	tab := o.requireTab(id)
	abs := validDir(cwd)
	o.checkCwd(abs)
	if abs != str(tab, "cwd") {
		if tab.Get("status") != "running" {
			o.teardownClaudeLive(id)
			o.teardownCodexLive(id)
			o.teardownAcpLive(id)
		}
		tab.Set("cliSessionId", nil)
		if carry {
			o.setCarried(tab, o.TabMessages(id), str(tab, "cwd"))
		} else {
			o.setCarried(tab, nil, str(tab, "cwd"))
		}
		o.clearTabMessages(id)
	}
	tab.Set("cwd", abs)
	o.rememberCwd(abs)
	o.changed()
	return tab.Clone()
}

// PermOpts = setTabPermissionMode 的 opts（Expect nil = undefined；其字段 nil = undefined）。
type PermOpts struct {
	Confirmed bool
	Expect    *struct{ Backend, Cwd *string }
}

// SetTabPermissionMode = setTabPermissionMode → {...tab, degraded}。
func (o *Orchestrator) SetTabPermissionMode(id string, mode any, opts PermOpts) *util.Obj {
	tab := o.requireTab(id)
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
	if next != str(tab, "permissionMode") {
		tab.Set("permissionMode", next)
		o.rememberSettings(tab)
		if gl := o.live.acp[id]; gl != nil && gl.sessionID != nil && *gl.sessionID != "" && (gl.permissionMode != next || gl.modeChange != nil) {
			o.switchAcpMode(id, gl, next)
		}
		if live := o.live.claude[id]; live != nil && (live.permissionMode != next || live.modeChange != nil) {
			o.switchClaudeMode(id, live, next)
		}
		o.changed()
	}
	return tab.Clone().Set("degraded", degraded)
}

// ApplyTabPermissionMode = applyTabPermissionMode（async）。
func (o *Orchestrator) ApplyTabPermissionMode(id string, mode any, opts PermOpts) *jsrt.Promise[*util.Obj] {
	return jsrt.Async(func() (*util.Obj, error) {
		r := o.SetTabPermissionMode(id, mode, opts)
		// Promise.all([claude?.modeChange?.done, acp?.modeChange?.done])：先拒绝的先报
		var ps []*jsrt.Promise[struct{}]
		if l := o.live.claude[id]; l != nil && l.modeChange != nil {
			ps = append(ps, l.modeChange.done)
		}
		if l := o.live.acp[id]; l != nil && l.modeChange != nil {
			ps = append(ps, l.modeChange.done)
		}
		if _, err := jsrt.Await(promiseAll(ps)); err != nil {
			return nil, err
		}
		if o.bypassInEffect(id) {
			for _, rid := range append([]string{}, o.pendingPermOrder[id]...) {
				o.replyPermission(id, rid, true)
			}
		}
		return o.requireTab(id).Clone().Set("degraded", r.Get("degraded")), nil
	})
}

// promiseAll = Promise.all（只关心结算与第一个拒绝）。
func promiseAll(ps []*jsrt.Promise[struct{}]) *jsrt.Promise[struct{}] {
	out := jsrt.NewPromise[struct{}]()
	left := len(ps)
	if left == 0 {
		// Promise.all([undefined, undefined]) 仍是一个微任务后结算
		out.Resolve(struct{}{})
		return out
	}
	for _, p := range ps {
		p := p
		go func() {
			<-p.Done()
			jsrt.Dispatch(func() {
				if _, err := p.Result(); err != nil {
					out.Reject(err)
					return
				}
				left--
				if left == 0 {
					out.Resolve(struct{}{})
				}
			})
		}()
	}
	return out
}

// switchClaudeMode = switchClaudeMode。
func (o *Orchestrator) switchClaudeMode(id string, live *claudeLiveSession, mode string) {
	launchMode := mode
	if tab := o.tab(id); tab != nil {
		launchMode = o.claudeLaunchMode(tab, live.capKey)
	}
	change := &modeChange{mode: mode}
	req := o.requestClaudeControl(live, util.NewObj("subtype", "set_permission_mode", "mode", cli.ClaudeModeName(launchMode)))
	change.done = jsrt.Async(func() (struct{}, error) {
		_, err := jsrt.Await(req)
		if err == nil {
			if o.live.claude[id] == live {
				live.permissionMode = mode
				live.launchMode = launchMode
			}
			if live.modeChange == change {
				live.modeChange = nil
			}
			return struct{}{}, nil
		}
		if live.modeChange != change {
			return struct{}{}, nil
		}
		live.modeChange = nil
		if o.live.claude[id] == live {
			o.teardownClaudeLive(id)
		}
		return struct{}{}, fmt.Errorf("%s", i18n.T("electron.common.claude-code-did-not-confirm-the-permission-mode", errMsg(err)))
	})
	live.modeChange = change
}

// switchAcpMode = switchAcpMode。
func (o *Orchestrator) switchAcpMode(id string, gl *acpLiveSession, mode string) {
	modeID := cli.AcpModeID(gl.backend, mode)
	if modeID == "" {
		gl.permissionMode = mode
		if tab := o.tab(id); tab != nil {
			tab.Delete("permissionModeCli")
		}
		return
	}
	change := &modeChange{mode: mode}
	var modeNow any
	if gl.driver.ModeID != nil {
		modeNow = *gl.driver.ModeID
	}
	req := o.applyAcpSessionMode(gl, mode, modeNow, nil)
	change.done = jsrt.Async(func() (struct{}, error) {
		appliedModeID, err := jsrt.Await(req)
		if err == nil {
			if o.live.acp[id] == gl {
				updateAcpPermissionModeCli(o.tab(id), gl.backend, mode, appliedModeID)
				gl.permissionMode = mode
			}
			if gl.modeChange == change {
				gl.modeChange = nil
			}
			return struct{}{}, nil
		}
		if gl.modeChange != change {
			return struct{}{}, nil
		}
		gl.modeChange = nil
		if o.live.acp[id] == gl {
			o.teardownAcpLive(id)
		}
		why := rpc.InnermostMessage(errMsg(err))
		if ue := acpUntrustedModeErr(gl.backend, str(o.tab(id), "cwd"), err); ue != nil {
			return struct{}{}, ue
		}
		return struct{}{}, fmt.Errorf("%s", i18n.T("electron.common.cli-did-not-confirm-the-permission-mode-change",
			acpDisplayName(gl.backend), why))
	})
	gl.modeChange = change
}

// ModelCatalogFor = modelCatalogFor(backend, {refresh, source})；结果 nil = null。
func (o *Orchestrator) ModelCatalogFor(backend string, refresh bool, source string) *jsrt.Promise[*util.Obj] {
	return jsrt.Async(func() (*util.Obj, error) {
		o.adoptScopes(backend)
		if !isBuiltin(backend) {
			return nil, nil
		}
		if source == "thirdParty" {
			return o.gatewayCatalog(backend), nil
		}
		if !cli.SupportsModelOverride(backend) {
			// 官方来源列不出模型（CLI 没有选模型的参数）：能接第三方的仍给一个空目录，
			// 输入栏照样显示模型按钮，可以在里面换到第三方供应商
			if builtin.WithThirdParty(backend) {
				return util.NewObj("backend", backend, "models", []any{}, "defaultModel", nil), nil
			}
			return nil, nil
		}
		cacheKey := backend
		useLocal := source == "local" && isAccountBackend(backend)
		if useLocal {
			cacheKey = backend + ":local"
		}
		if isAccountBackend(backend) {
			if useLocal && !o.hasLocalLogin(backend) {
				delete(o.modelCatalogs, cacheKey)
				return util.NewObj(
					"backend", backend,
					"models", []any{},
					"defaultModel", nil,
					"error", i18n.T("electron.common.no-local-login-detected-for", builtin.DisplayName(backend)),
				), nil
			}
			if !useLocal && !cli.LauncherManagesLogin(backend) && o.d.Accounts != nil && !o.hasSignedInOfficialAccount(backend) {
				delete(o.modelCatalogs, cacheKey)
				return util.NewObj(
					"backend", backend,
					"models", []any{},
					"defaultModel", nil,
					"error", i18n.T("electron.common.no-official-account-signed-in-for", builtin.DisplayName(backend)),
				), nil
			}
		}
		startDiscover := func() *jsrt.Promise[*util.Obj] {
			if existing := o.modelCatalogInflight[cacheKey]; existing != nil {
				return existing
			}
			gen := o.modelCatalogGen[cacheKey]
			current := func() bool { return o.modelCatalogGen[cacheKey] == gen }
			launchFn := func(b string) *tabLaunch {
				if builtin.LocalOnly(b) || (useLocal && isAccountBackend(b)) {
					return o.localLaunchFor(b)
				}
				return o.officialLaunchFor(b, nil)
			}
			var claudeEnv *util.Obj
			if backend == "claude" {
				claudeEnv = o.childEnv(false, launchFn("claude"), nil)
			}
			deps := cli.ModelDiscoveryDeps{
				Spawn: func(b string, args []string) clisdk.ChildLike {
					bin, prefix := resolveSessionBin(b, true)
					if bin == "" {
						return nil
					}
					useNode := IsScript(bin)
					l := launchFn(b)
					cmd, full := bin, append(append(prefix, args...), l.args...)
					if useNode {
						cmd, full = nodeExecPath(), append([]string{bin}, full...)
					}
					return SpawnHarness(cmd, full, os.TempDir(), o.childEnv(useNode, l, nil), "models:"+b)
				},
			}
			if claudeEnv != nil {
				cd := &cli.ClaudeDefaults{SettingsPath: sp(filepath.Join(usage.ClaudeConfigDir(o.home, claudeEnv), "settings.json"))}
				if v, ok := claudeEnv.Get("CLAUDE_CODE_EFFORT_LEVEL").(string); ok {
					cd.EffortEnv = &v
				}
				deps.ClaudeDefaults = cd
			}
			if ch := os.Getenv("CODEX_HOME"); ch != "" {
				deps.CodexConfigPath = filepath.Join(ch, "config.toml")
			} else {
				deps.CodexConfigPath = filepath.Join(o.home, ".codex", "config.toml")
			}
			gh := usage.GrokHomeDir(o.home, usage.ProcessEnv())
			deps.GrokModelsCachePath = filepath.Join(gh, "models_cache.json")
			deps.GrokSettingsCachePath = filepath.Join(gh, "settings_cache.json")
			if ah := os.Getenv("ANTIGRAVITY_CLI_HOME"); ah != "" {
				deps.AntigravitySettingsPath = filepath.Join(ah, "settings.json")
			} else {
				deps.AntigravitySettingsPath = filepath.Join(o.home, ".gemini", "antigravity-cli", "settings.json")
			}
			disc := cli.DiscoverModels(backend, deps)
			var run *jsrt.Promise[*util.Obj]
			run = jsrt.Async(func() (*util.Obj, error) {
				catalog, err := jsrt.Await(disc)
				if err != nil {
					e := errMsg(err)
					o.d.Logger.Warn("harness model discovery failed", util.NewObj("backend", backend, "error", e))
					catalog = util.NewObj("backend", backend, "models", []any{}, "defaultModel", nil, "error", e)
				}
				if current() {
					if truthy(catalog.Get("error")) {
						delete(o.modelCatalogs, cacheKey)
					} else {
						o.modelCatalogs[cacheKey] = catalogEntry{at: nowMs(), catalog: catalog}
					}
					o.saveModelCatalogs()
				}
				jsrt.QueueMicrotask(func() {
					if o.modelCatalogInflight[cacheKey] == run {
						delete(o.modelCatalogInflight, cacheKey)
					}
				})
				return catalog, nil
			})
			o.modelCatalogInflight[cacheKey] = run
			return run
		}
		if c, ok := o.modelCatalogs[cacheKey]; ok && !refresh {
			age := nowMs() - c.at
			if age < modelCatalogTTLMs {
				return c.catalog, nil
			}
			if age < modelCatalogHardTTLMs {
				_ = startDiscover()
				return c.catalog, nil
			}
		}
		return jsrt.Await(startDiscover())
	})
}

// gatewayCatalog = gatewayCatalog。
func (o *Orchestrator) gatewayCatalog(backend string) *util.Obj {
	g := o.d.Gateway
	var def *string
	models := []any{}
	if g != nil {
		for _, m := range g.Models() {
			x := util.NewObj("id", m.Ref, "label", m.Provider+" / "+m.Label, "reasoning", false, "efforts", []any{})
			// 思考深度：网关按模型能力给的档位（与 Nomi 对话同一份；off 不给选），由网关写进请求
			if th := o.thirdPartyThinking(m.Ref); th != nil {
				lv := make([]any, len(th.Levels))
				for i, l := range th.Levels {
					lv[i] = l
				}
				x.Set("reasoning", true).Set("efforts", lv).Set("defaultEffort", th.Default)
			}
			if m.Vision != nil {
				x.Set("vision", *m.Vision)
			}
			models = append(models, x)
		}
		def = o.defaultThirdPartyModel(backend)
	}
	var dm any
	if def != nil && *def != "" {
		for _, x := range models {
			if x.(*util.Obj).Get("id") == *def {
				dm = x
				break
			}
		}
	}
	return util.NewObj("backend", backend, "models", models, "defaultModel", dm,
		"provider", util.NewObj("id", gatewayScope, "name", i18n.T("electron.common.third-party-models")))
}

// visionOf = visionOf（nil = null）。
func (o *Orchestrator) visionOf(tab *util.Obj) *util.Obj {
	backend := str(tab, "backend")
	if backend == "nomi" {
		return nil
	}
	own := trimOrNil(tab.Get("modelOverride"))
	if o.sourceOf(tab) == "thirdParty" {
		ref := own
		if ref == nil && o.d.Gateway != nil {
			ref = o.defaultThirdPartyModel(backend)
		}
		if ref == nil || *ref == "" || o.d.Gateway == nil {
			return nil
		}
		for _, m := range o.d.Gateway.Models() {
			if m.Ref == *ref {
				if m.Vision == nil {
					return nil
				}
				return util.NewObj("model", m.Provider+" / "+m.Label, "vision", *m.Vision)
			}
		}
		return nil
	}
	cat := o.cachedCatalog(backend)
	var m *util.Obj
	if own != nil {
		ms, _ := cat.Get("models").([]any)
		for _, x := range ms {
			if xo, _ := x.(*util.Obj); xo != nil && xo.Get("id") == *own {
				m = xo
				break
			}
		}
	} else {
		m, _ = cat.Get("defaultModel").(*util.Obj)
	}
	if m == nil || !m.Has("vision") {
		return nil
	}
	label := m.Get("label")
	if label == nil {
		label = m.Get("id")
	}
	return util.NewObj("model", label, "vision", m.Get("vision"))
}

// turnModelResolver = turnModelResolver。
func (o *Orchestrator) turnModelResolver(tab *util.Obj) func(events []*util.Obj, usage *util.Obj) any {
	if str(tab, "backend") == "nomi" {
		return func([]*util.Obj, *util.Obj) any { return nil }
	}
	picked := o.effectiveOverrides(tab).model
	if o.sourceOf(tab) == "thirdParty" {
		return func([]*util.Obj, *util.Obj) any { return anyOf(picked) }
	}
	fallback := anyOf(picked)
	if fallback == nil {
		if dm, _ := o.cachedCatalog(str(tab, "backend")).Get("defaultModel").(*util.Obj); dm != nil {
			fallback = dm.Get("id")
		}
	}
	return func(events []*util.Obj, u *util.Obj) any {
		if m := u.Get("model"); m != nil {
			return m
		}
		if r := reportedModel(events); r != "" {
			return r
		}
		return fallback
	}
}

// InvalidateModelCatalog 清空指定底座的模型目录缓存并推进世代号。
func (o *Orchestrator) InvalidateModelCatalog(backend string) {
	delete(o.modelCatalogs, backend)
	delete(o.modelCatalogs, backend+":local")
	o.modelCatalogGen[backend] = o.modelCatalogGen[backend] + 1
	o.modelCatalogGen[backend+":local"] = o.modelCatalogGen[backend+":local"] + 1
	o.saveModelCatalogs()
}

// cachedCatalog：nil = null。
func (o *Orchestrator) cachedCatalog(backend string) *util.Obj {
	if c, ok := o.modelCatalogs[backend]; ok {
		return c.catalog
	}
	return nil
}

func (o *Orchestrator) cachedCatalogFor(backend string, scope *string) *util.Obj {
	if scope != nil && *scope == "local" {
		if c, ok := o.modelCatalogs[backend+":local"]; ok {
			return c.catalog
		}
	}
	return o.cachedCatalog(backend)
}

// CachedModelIDs 返回已缓存的官方/本机模型 ID 列表；缓存尚未预热且 CLI 已安装时触发一次异步后台拉取。
func (o *Orchestrator) CachedModelIDs(backend, source string) []string {
	var scope *string
	if source != "" {
		s := source
		scope = &s
	}
	cat := o.cachedCatalogFor(backend, scope)
	if cat == nil {
		if source != "thirdParty" && cli.SupportsModelOverride(backend) {
			if bins, _ := o.State().Get("bins").(*util.Obj); bins != nil && truthy(bins.Get(backend)) {
				_ = o.ModelCatalogFor(backend, false, source)
			}
		}
		return nil
	}
	raw, _ := cat.Get("models").([]any)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(*util.Obj); ok && m != nil {
			if id := str(m, "id"); id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

// SetTabModel = setTabModel(id, model, {expectSource})；expectSource "" = undefined。
func (o *Orchestrator) SetTabModel(id, model, expectSource string) *util.Obj {
	tab := o.requireTab(id)
	backend := str(tab, "backend")
	if !o.canOverride(tab) {
		throw(i18n.T("electron.common.this-coding-assistant-doesn-t-support-switching-models"))
	}
	if expectSource != "" && expectSource != o.sourceOf(tab) {
		throw(i18n.T("electron.common.this-tab-s-model-source-has-changed-pick"))
	}
	name := util.JSTrim(model)
	scope := o.adoptScope(tab)
	if name == "" {
		if truthy(tab.Get("modelOverride")) || truthy(tab.Get("reasoningEffort")) {
			tab.Set("modelOverride", nil)
			tab.Set("reasoningEffort", nil)
			o.rememberSettings(tab)
			o.changed()
			o.recycleLiveForOverride(tab)
		}
		return tab.Clone()
	}
	if !clisdk.IsValidModelID(name) {
		throw(i18n.T("electron.common.invalid-model-name"))
	}
	if isGatewayScope(scope) && o.d.Gateway != nil {
		found := false
		for _, m := range o.d.Gateway.Models() {
			if m.Ref == name {
				found = true
				break
			}
		}
		if !found {
			throw(i18n.T("electron.common.isn-t-among-the-third-party-models-enable", name))
		}
	}
	if tab.Get("modelOverride") != name {
		tab.Set("modelOverride", name)
		tab.Set("modelScope", anyOf(scope))
		if isGatewayScope(scope) {
			// 第三方：选过的档位换了模型还在新模型的档位里就留着（与 Nomi 对话一致），否则回到新模型的默认档
			if e, _ := tab.Get("reasoningEffort").(string); e != "" && o.thirdPartyAllows(name, e) {
				tab.Set("reasoningEffort", e)
			} else {
				tab.Set("reasoningEffort", nil)
			}
		} else if e := clisdk.SanitizeEffort(o.cachedCatalogFor(backend, scope), &name, tab.Get("reasoningEffort")); e != "" {
			tab.Set("reasoningEffort", e)
		} else {
			tab.Set("reasoningEffort", nil)
		}
		o.rememberSettings(tab)
		o.changed()
		o.recycleLiveForOverride(tab)
	}
	return tab.Clone()
}

// SetTabReasoningEffort = setTabReasoningEffort（effort nil = null）。
func (o *Orchestrator) SetTabReasoningEffort(id string, effort any) *util.Obj {
	tab := o.requireTab(id)
	backend := str(tab, "backend")
	if effort == nil {
		if truthy(tab.Get("reasoningEffort")) {
			tab.Set("reasoningEffort", nil)
			o.rememberSettings(tab)
			o.changed()
			o.recycleLiveForOverride(tab)
			o.pushTabEffort(tab)
		}
		return tab.Clone()
	}
	if !o.canOverride(tab) {
		throw(i18n.T("electron.common.this-coding-assistant-doesn-t-support-switching-models"))
	}
	scope := o.adoptScope(tab)
	if isGatewayScope(scope) {
		// 第三方模型：档位按网关的模型能力（与 Nomi 对话同一份），登记在标签绑定上，由网关写进请求
		e, _ := effort.(string)
		model := o.effectiveOverrides(tab).model
		if model == nil || *model == "" {
			throw(i18n.T("electron.common.this-tab-has-no-third-party-model-yet"))
		}
		th := o.thirdPartyThinking(*model)
		if th == nil {
			throw(i18n.T("electron.common.this-model-doesn-t-support-reasoning-effort"))
		}
		if !o.thirdPartyAllows(*model, e) {
			throw(i18n.T("electron.common.this-model-doesn-t-support-that-reasoning-effort"))
		}
		if tab.Get("reasoningEffort") != e {
			tab.Set("reasoningEffort", e)
			o.rememberSettings(tab)
			o.changed()
			o.pushTabEffort(tab)
		}
		return tab.Clone()
	}
	if !clisdk.IsReasoningEffort(effort) {
		throw(i18n.T("electron.common.unknown-reasoning-effort"))
	}
	levels, st := clisdk.EffortsForModel(o.cachedCatalogFor(backend, scope), strP(tab, "modelOverride"))
	if st == 1 {
		throw(i18n.T("electron.common.this-model-doesn-t-support-reasoning-effort"))
	}
	if st == 2 {
		ok := false
		for _, l := range levels {
			if l == effort {
				ok = true
			}
		}
		if !ok {
			throw(i18n.T("electron.common.this-model-doesn-t-support-that-reasoning-effort"))
		}
	}
	if tab.Get("reasoningEffort") != effort {
		tab.Set("reasoningEffort", effort)
		o.rememberSettings(tab)
		o.changed()
		o.recycleLiveForOverride(tab)
	}
	return tab.Clone()
}

// SetTabLongContext = setTabLongContext（on nil = null）。
func (o *Orchestrator) SetTabLongContext(id string, on *bool) *util.Obj {
	tab := o.requireTab(id)
	if o.sourceOf(tab) != "thirdParty" {
		throw(i18n.T("electron.common.long-context-is-only-for-third-party-models"))
	}
	model := o.effectiveOverrides(tab).model
	if model == nil || *model == "" {
		throw(i18n.T("electron.common.this-tab-has-no-third-party-model-yet"))
	}
	var next any
	if on != nil {
		next = util.NewObj("model", *model, "on", *on)
	}
	var curOn any
	if lc, _ := tab.Get("longContext").(*util.Obj); lc != nil && lc.Get("model") == *model {
		curOn = lc.Get("on")
	}
	var nextOn any
	if on != nil {
		nextOn = *on
	}
	if curOn == nextOn {
		return tab.Clone()
	}
	if jsToNumber(tab.Get("background")) > 0 {
		throw(i18n.T("electron.common.background-tasks-are-still-running-switch-long"))
	}
	tab.Set("longContext", next)
	o.changed()
	return tab.Clone()
}

// longContextOf：nil = undefined。
func (o *Orchestrator) longContextOf(tab *util.Obj, model string) *bool {
	if lc, _ := tab.Get("longContext").(*util.Obj); lc != nil && lc.Get("model") == model {
		if b, ok := lc.Get("on").(bool); ok {
			return &b
		}
	}
	return nil
}

// recycleLiveForOverride = recycleLiveForOverride。
func (o *Orchestrator) recycleLiveForOverride(tab *util.Obj) {
	if str(tab, "backend") != "claude" {
		return
	}
	id := str(tab, "id")
	live := o.live.claude[id]
	if live != nil && eqStrP(live.reasoningEffort, o.effectiveOverrides(tab).effort) {
		return
	}
	if live != nil && live.turn == nil && !claudeBackgroundActive(live) {
		o.teardownClaudeLive(id)
	}
}

// sourceOf = sourceOf。
func (o *Orchestrator) sourceOf(tab *util.Obj) string {
	b := str(tab, "backend")
	if builtin.LocalOnly(b) {
		return "local"
	}
	if isBuiltin(b) && tab.Get("source") == "thirdParty" && o.d.Gateway != nil {
		return "thirdParty"
	}
	if isAccountBackend(b) && tab.Get("source") == "local" {
		return "local"
	}
	return "official"
}

// scopeOf：nil = null。
func (o *Orchestrator) scopeOf(tab *util.Obj) *string {
	switch o.sourceOf(tab) {
	case "thirdParty":
		return sp(gatewayScope)
	case "local":
		return sp("local")
	}
	return nil
}

// canOverride = canOverride。
func (o *Orchestrator) canOverride(tab *util.Obj) bool {
	b := str(tab, "backend")
	if b == "nomi" {
		return false
	}
	return o.sourceOf(tab) == "thirdParty" || cli.SupportsModelOverride(b)
}

// adoptScope = adoptScope（nil = null）。
func (o *Orchestrator) adoptScope(tab *util.Obj) *string {
	scope := o.scopeOf(tab)
	had := strP(tab, "modelScope")
	if eqStrP(had, scope) {
		return scope
	}
	key := func(s *string) string {
		if s == nil {
			return "official"
		}
		return *s
	}
	stash := util.NewObj()
	if mb, _ := tab.Get("modelByScope").(*util.Obj); mb != nil {
		stash = mb.Clone()
	}
	if truthy(tab.Get("modelOverride")) || truthy(tab.Get("reasoningEffort")) {
		stash.Set(key(had), util.NewObj("model", tab.Get("modelOverride"), "effort", tab.Get("reasoningEffort")))
	} else {
		stash.Delete(key(had))
	}
	next, _ := stash.Get(key(scope)).(*util.Obj)
	stash.Delete(key(scope))
	tab.Set("modelOverride", next.Get("model"))
	// 各来源的档位各自存放：回到哪个来源就恢复它自己的（第三方的档位发请求前还会按模型能力再收一次）
	tab.Set("reasoningEffort", next.Get("effort"))
	tab.Set("modelScope", anyOf(scope))
	if stash.Len() > 0 {
		tab.Set("modelByScope", stash)
	} else {
		tab.Set("modelByScope", util.Undefined)
	}
	return scope
}

// adoptScopes = adoptScopes。
func (o *Orchestrator) adoptScopes(backend string) {
	moved := false
	for _, k := range o.tabs.Keys() {
		tab := o.tab(k)
		if str(tab, "backend") != backend || eqStrP(strP(tab, "modelScope"), o.scopeOf(tab)) {
			continue
		}
		o.adoptScope(tab)
		moved = true
	}
	if moved {
		o.changed()
	}
}

// sessionRef：nil = null。
func (o *Orchestrator) sessionRef(tab *util.Obj) *string {
	ref := strP(tab, "lastServedRef")
	if ref == nil || *ref == "" || o.d.Gateway == nil {
		return nil
	}
	for _, m := range o.d.Gateway.Models() {
		if m.Ref == *ref {
			return ref
		}
	}
	return nil
}

// effectiveOverrides = effectiveOverrides。
func (o *Orchestrator) effectiveOverrides(tab *util.Obj) overrides {
	scope := o.scopeOf(tab)
	ms := strP(tab, "modelScope")
	if isGatewayScope(scope) {
		var own *string
		if eqStrP(ms, scope) {
			own = trimOrNil(tab.Get("modelOverride"))
		}
		if own == nil {
			own = o.sessionRef(tab)
		}
		if own == nil {
			own = o.defaultThirdPartyModel(str(tab, "backend"))
		}
		var stored *string
		if eqStrP(ms, scope) {
			stored = strP(tab, "reasoningEffort")
		}
		return overrides{model: own, bindEffort: o.thirdPartyLevel(str(tab, "backend"), own, stored)}
	}
	if !eqStrP(ms, scope) {
		return overrides{}
	}
	return overrides{model: trimOrNil(tab.Get("modelOverride")), effort: strP(tab, "reasoningEffort")}
}

// thirdPartyThinking：网关里这个第三方模型可调的思考深度（与 Nomi 对话同一份能力表）；nil = 不能调。
// 「不思考」（off / none）和 Nomi 对话一样不给用户选，这里一并去掉；剩下少于两档也当作不能调。
func (o *Orchestrator) thirdPartyThinking(ref string) *ports.GatewayThinking {
	if o.d.Gateway == nil || ref == "" {
		return nil
	}
	for _, m := range o.d.Gateway.Models() {
		if m.Ref != ref || m.Thinking == nil {
			continue
		}
		levels := make([]string, 0, len(m.Thinking.Levels))
		for _, l := range m.Thinking.Levels {
			if l != "off" && l != "none" {
				levels = append(levels, l)
			}
		}
		if len(levels) < 2 {
			return nil
		}
		def := m.Thinking.Default
		if !containsString(levels, def) {
			def = levels[1]
		}
		return &ports.GatewayThinking{Levels: levels, Default: def}
	}
	return nil
}

// thirdPartyAllows：这个档位在第三方模型的可选档位里
func (o *Orchestrator) thirdPartyAllows(ref, level string) bool {
	th := o.thirdPartyThinking(ref)
	return th != nil && level != "" && containsString(th.Levels, level)
}

// isNativeThirdPartyModel：这个第三方模型天然属于当前 CLI 家族（Claude 跑 Claude、Codex 跑 GPT/Codex 等）。
// 同协议原生组合在用户未显式设置思考档位时保持透传，不强插默认网关绑定。
func (o *Orchestrator) isNativeThirdPartyModel(backend, ref string) bool {
	if backend == "" || ref == "" {
		return false
	}
	if o.d.Gateway != nil {
		for _, m := range o.d.Gateway.Models() {
			if m.Ref == ref && m.NativeClient != "" {
				return m.NativeClient == backend
			}
		}
	}
	return models.NativeClientOf(ref, nil) == backend
}

// thirdPartyLevel：第三方标签这一轮发出的档位 = 选过且还有效的档位；未选时同协议原生模型返回 nil（透传 CLI 默认），
// 跨家族模型返回模型默认档；模型不能调 = nil。
func (o *Orchestrator) thirdPartyLevel(backend string, model, stored *string) *string {
	if model == nil || *model == "" {
		return nil
	}
	th := o.thirdPartyThinking(*model)
	if th == nil {
		return nil
	}
	if stored != nil && containsString(th.Levels, *stored) {
		v := *stored
		return &v
	}
	if o.isNativeThirdPartyModel(backend, *model) {
		return nil
	}
	v := th.Default
	return &v
}

// pushTabEffort：第三方标签改了档位，立刻更新网关里的标签绑定（下一个请求就生效，不重启 CLI）
func (o *Orchestrator) pushTabEffort(tab *util.Obj) {
	if !o.needsTabBinding(tab) || o.tabBindings[str(tab, "id")] == nil {
		return
	}
	p := o.syncTabBinding(tab)
	jsrt.Async(func() (struct{}, error) {
		if _, err := jsrt.Await(p); err != nil {
			o.d.Logger.Warn("harness tab effort sync failed", err)
		}
		return struct{}{}, nil
	})
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
