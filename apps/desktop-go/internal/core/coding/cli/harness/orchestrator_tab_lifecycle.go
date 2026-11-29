package harness

// orchestrator_tab_lifecycle.go：标签的生命周期管理（创建、关闭、重命名、激活与清理）。

import (
	"fmt"
	"os"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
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

type tabRemovalCleanup struct {
	id             string
	send           *util.AbortController
	td             teardownActions
	extraChildren  []clisdk.ChildLike
	msgPath        string
	carryPath      string
	dropBinding    func()
	releaseBackend string
	runCloseHook   bool
}

func (c *tabRemovalCleanup) run(o *Orchestrator) {
	if c.send != nil {
		c.send.Abort()
	}
	c.td.run(o)
	for _, ch := range c.extraChildren {
		if ch != nil && ch.ExitCode() == nil && !ch.Killed() {
			killTree(ch)
		}
	}
	if c.msgPath != "" {
		o.writer.Cancel(c.msgPath)
		_ = os.RemoveAll(c.msgPath)
	}
	if c.runCloseHook && o.d.CloseTabCleanup != nil {
		go o.d.CloseTabCleanup(c.id)
	}
	if c.carryPath != "" {
		_ = os.RemoveAll(c.carryPath)
	}
	if c.dropBinding != nil {
		c.dropBinding()
	}
	if c.releaseBackend != "" && o.d.Gateway != nil {
		o.d.Gateway.ReleaseAgent(c.releaseBackend, c.id)
	}
}

func (o *Orchestrator) collectTabRemovalLocked(id string, tab *util.Obj, sbxStatus string, clearAutoTitle bool) tabRemovalCleanup {
	cl := tabRemovalCleanup{
		id:           id,
		send:         o.sendAborts[id],
		msgPath:      o.messagesPath(id),
		carryPath:    o.carryPath(id),
		runCloseHook: true,
	}
	delete(o.live.claudeStarting, id)
	o.collectTeardownClaudeLiveLocked(id, &cl.td, sbxStatus)
	o.collectTeardownCodexLiveLocked(id, &cl.td)
	o.collectTeardownAcpLiveLocked(id, &cl.td)
	if child := o.children.Get(id); child != nil {
		cl.extraChildren = append(cl.extraChildren, child)
		o.children.Delete(id)
	}
	for _, child := range o.tabProcs[id] {
		cl.extraChildren = append(cl.extraChildren, child)
	}
	delete(o.tabProcs, id)
	o.collectClearPermissionTimeoutsLocked(id, &cl.td)
	o.forgetSandboxLocked(id)
	o.tabs.Delete(id)
	delete(o.messages, id)
	delete(o.msgSaveGen, id)
	delete(o.migratedImgTabs, id)
	delete(o.delegatedUnsent, id)
	delete(o.stopBeforeStart, id)
	delete(o.tabFileBytes, id)
	delete(o.progress, id)
	if clearAutoTitle {
		delete(o.autoTitlePending, id)
	}
	if b := str(tab, "backend"); isBuiltin(b) {
		cl.dropBinding = o.dropTabBindingLocked(tab)
		cl.releaseBackend = b
	}
	return cl
}

// CreateTab = createTab(opts)；opts nil = {}。保留供历史测试与兼容层调用，生产路径请直接调用 CreateTabWithOpts。
func (o *Orchestrator) CreateTab(opts *util.Obj) *util.Obj {
	if opts == nil {
		opts = util.NewObj()
	}
	backend := "claude"
	if backendV := opts.Get("backend"); backendV != nil {
		if !isBackend(backendV) || backendV == "nomi" {
			throw(i18n.T("electron.common.new-tabs-can-only-use-a-coding-agent"))
		}
		backend = backendV.(string)
	}
	parsed := CreateTabOpts{
		Backend: backend,
	}
	if s, ok := opts.Get("source").(string); ok {
		parsed.Source = s
	}
	if truthy(opts.Get("cwd")) {
		parsed.Cwd = jsStr(opts.Get("cwd"))
	}
	if s, ok := opts.Get("projectId").(string); ok {
		parsed.ProjectID = s
	}
	if s, ok := opts.Get("title").(string); ok {
		parsed.Title = s
	}
	if s, ok := opts.Get("modelOverride").(string); ok {
		parsed.ModelOverride = s
	}
	if re := opts.Get("reasoningEffort"); truthy(re) && clisdk.IsReasoningEffort(re) {
		parsed.ReasoningEffort = re.(string)
	}
	if pm, ok := opts.Get("permissionMode").(string); ok {
		parsed.PermissionMode = pm
	}
	if truthy(opts.Get("permissionModeSource")) {
		parsed.PermissionModeSource = jsStr(opts.Get("permissionModeSource"))
	}
	if truthy(opts.Get("accountId")) {
		parsed.AccountID = jsStr(opts.Get("accountId"))
	}
	if s := trimOrNil(opts.Get("cliSessionId")); s != nil {
		parsed.CliSessionID = *s
	} else if truthy(opts.Get("cliSessionId")) {
		parsed.CliSessionID = " "
	}
	if s, ok := opts.Get("lastServedRef").(string); ok {
		parsed.LastServedRef = s
	}
	if b, ok := opts.Get("activate").(bool); ok {
		parsed.Activate = &b
	}
	if raw, ok := opts.Get("messages").([]any); ok {
		parsed.Messages = raw
	}
	if del, _ := opts.Get("delegation").(*util.Obj); del != nil {
		d := &TabDelegationOpts{
			Goal:         jsStr(del.Get("goal")),
			GithubAccess: truthy(del.Get("githubAccess")),
		}
		if truthy(del.Get("callId")) {
			d.CallID = jsStr(del.Get("callId"))
		}
		if truthy(del.Get("taskId")) {
			d.TaskID = jsStr(del.Get("taskId"))
		}
		if truthy(del.Get("parentTaskId")) {
			d.ParentTaskID = jsStr(del.Get("parentTaskId"))
		}
		if raw := del.Get("sandboxGrants"); raw != nil {
			for _, g := range sandboxGrantList(raw) {
				if s, ok := g.(string); ok {
					d.SandboxGrants = append(d.SandboxGrants, s)
				}
			}
		}
		if k, ok := del.Get("reuseKey").(string); ok {
			d.ReuseKey = k
		}
		parsed.Delegation = d
	} else if opts.Get("delegation") != nil {
		parsed.Delegation = &TabDelegationOpts{}
	}
	if so, _ := opts.Get("subagentOf").(*util.Obj); so != nil {
		ref := &SubagentRef{}
		if truthy(so.Get("tabId")) {
			ref.TabID = jsStr(so.Get("tabId"))
		}
		if v, ok := so.Get("callId").(string); ok {
			ref.CallID = v
		}
		if v, ok := so.Get("agentId").(string); ok {
			ref.AgentID = v
		}
		parsed.Subagent = ref
	} else if opts.Get("subagentOf") != nil {
		parsed.Subagent = &SubagentRef{}
	}
	return o.CreateTabWithOpts(parsed)
}

// CreateTabWithOpts 是强类型建标签主入口，所有生产路径应直接调用此方法。
func (o *Orchestrator) CreateTabWithOpts(opts CreateTabOpts) *util.Obj {
	backend := opts.Backend
	if backend == "" {
		backend = "claude"
	}
	if !isBackend(backend) || backend == "nomi" {
		throw(i18n.T("electron.common.new-tabs-can-only-use-a-coding-agent"))
	}
	if builtin.InteractiveOnly(backend) && (opts.Delegation != nil || opts.Subagent != nil) {
		throw(i18n.T("electron.common.cli-interactive-only-no-delegate", backendTitle(backend)))
	}
	if builtin.InteractiveOnly(backend) && opts.CliSessionID == "" && len(opts.Messages) > 0 {
		throw(i18n.T("electron.common.cli-interactive-only-no-fork", backendTitle(backend)))
	}
	// 项目：工作目录默认是它的主文件夹（委派的 worktree 标签会另给 cwd）
	projectID := opts.ProjectID
	projectPrimary := ""
	if projectID != "" {
		if projectPrimary, _ = o.projectRoots(projectID); projectPrimary == "" {
			throw(i18n.T("electron.common.invalid-working-directory"))
		}
	}
	var cwd string
	needRemember := false
	switch {
	case opts.Cwd != "":
		cwd = validDir(opts.Cwd)
		o.checkCwd(cwd)
		needRemember = true
	case projectPrimary != "":
		cwd = validDir(projectPrimary)
		o.checkCwd(cwd)
		needRemember = true
	default:
		o.mu.Lock()
		activeCwd := str(o.tabLocked(o.activeTabID), "cwd")
		o.mu.Unlock()
		cwd = o.EnsureDefaultDir(activeCwd)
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
	src := o.defaultSource(backend, opts.Source)
	var defAcc *string
	if src == "official" && isAccountBackend(backend) && !cli.LauncherManagesLogin(backend) && opts.AccountID == "" {
		defAcc = o.defaultAccountId(backend)
	}
	var tpDef *string
	if src == "thirdParty" && o.d.Gateway != nil {
		d := o.d.Gateway.Defaults(backend)
		if d.Model == nil || *d.Model == "" {
			tpDef = o.defaultThirdPartyModel(backend)
		}
	}

	now := nowMs()
	var seeded []*util.Obj
	if opts.Messages != nil {
		seeded = seedMessages(opts.Messages, func() float64 { return now })
	} else {
		seeded = []*util.Obj{}
	}
	var imgStore *cli.MessageImageStore
	if o.d.ImageStore != nil {
		st := *o.d.ImageStore
		st.Cwd = cwd
		imgStore = &st
		imgStore.Messages(seeded, backend)
	}

	sbxStatus := o.SandboxStatus()
	var recentPayload string
	var eff changedEffect
	var res *util.Obj
	var id string

	o.mu.Lock()
	if needRemember {
		recentPayload = o.rememberCwdLocked(cwd)
	}
	sameKind := 0
	for _, k := range o.tabs.Keys() {
		x := o.tabLocked(k)
		if str(x, "backend") == backend {
			sameKind++
		}
	}
	baseTitle := backendTitle(backend)
	title := ""
	if opts.Title != "" {
		title = clisdk.Slice0(util.JSTrim(opts.Title), 60)
	}
	if title == "" {
		if sameKind > 0 {
			title = fmt.Sprintf("%s %d", baseTitle, sameKind+1)
		} else {
			title = baseTitle
		}
	}
	internalBypass := opts.Delegation != nil || opts.Subagent != nil
	explicit := cli.IsPermissionMode(opts.PermissionMode) && (opts.PermissionMode != "bypass" || internalBypass)
	mode := o.newTabModeLocked()
	if builtin.InteractiveOnly(backend) && mode == "bypass" {
		mode = "auto"
	}
	if explicit {
		mode = opts.PermissionMode
	}
	effMode, _ := cli.EffectiveMode(backend, mode)
	tab := util.NewObj("id", clisdk.RandomUUID(), "title", title, "backend", backend)
	if projectID != "" {
		tab.Set("projectId", projectID)
	}
	tab.Set("cwd", cwd).Set("cliSessionId", anyOf(trimOrNil(opts.CliSessionID))).
		Set("status", "idle").Set("unread", 0.0).Set("createdAt", now).Set("updatedAt", now).
		Set("permissionMode", effMode)
	if opts.PermissionModeSource != "" {
		tab.Set("permissionModeSource", opts.PermissionModeSource)
	}
	if del := opts.Delegation; del != nil {
		d := util.NewObj("by", "nomi")
		if del.CallID != "" {
			d.Set("callId", del.CallID)
		}
		d.Set("goal", clisdk.Slice0(del.Goal, 200))
		if del.TaskID != "" {
			d.Set("taskId", del.TaskID)
		}
		if del.ParentTaskID != "" {
			d.Set("parentTaskId", del.ParentTaskID)
		}
		if del.GithubAccess {
			d.Set("githubAccess", true)
		}
		if g := sandboxGrantList(del.SandboxGrants); len(g) > 0 {
			d.Set("sandboxGrants", g)
		}
		if del.ReuseKey != "" {
			d.Set("reuseKey", del.ReuseKey)
		}
		d.Set("approvals", util.NewObj("asked", 0.0, "denied", 0.0, "timedOut", 0.0))
		tab.Set("delegation", d)
	}
	// subagentOf：接着某个子代理自己的会话往下说的标签（orchestrator_subagent.go），子任务侧栏按它找回来
	if so := opts.Subagent; so != nil && so.TabID != "" {
		x := util.NewObj("tabId", so.TabID)
		if so.CallID != "" {
			x.Set("callId", clisdk.Slice0(so.CallID, 200))
		}
		if so.AgentID != "" {
			x.Set("agentId", clisdk.Slice0(so.AgentID, 200))
		}
		tab.Set("subagentOf", x)
	}
	tab.Set("source", src)
	if src == "official" && isAccountBackend(backend) && !cli.LauncherManagesLogin(backend) {
		var acc *string
		if opts.AccountID != "" {
			s := opts.AccountID
			acc = &s
		} else {
			acc = defAcc
		}
		if acc != nil && *acc != "" {
			tab.Set("accountId", *acc)
		}
	}
	o.inheritSettingsLocked(tab, explicit)
	if opts.ModelOverride != "" && clisdk.IsValidModelID(opts.ModelOverride) {
		tab.Set("modelOverride", opts.ModelOverride)
	}
	if opts.LastServedRef != "" && o.sourceOf(tab) == "thirdParty" && clisdk.IsValidModelID(opts.LastServedRef) {
		tab.Set("lastServedRef", opts.LastServedRef)
		tab.Set("modelOverride", nil)
	}
	if opts.ReasoningEffort != "" && clisdk.IsReasoningEffort(opts.ReasoningEffort) {
		tab.Set("reasoningEffort", opts.ReasoningEffort)
	}
	if o.sourceOf(tab) == "thirdParty" && o.d.Gateway != nil && !truthy(tab.Get("modelOverride")) && !truthy(tab.Get("lastServedRef")) {
		if tpDef != nil && *tpDef != "" {
			tab.Set("modelOverride", *tpDef)
		}
	}
	id = str(tab, "id")
	o.tabs.Set(id, tab)
	if opts.Delegation != nil {
		o.delegatedUnsent[id] = true
	}
	o.messages[id] = seeded
	if len(seeded) > 0 {
		o.persistMessagesLocked(id)
		tab.Set("updatedAt", seeded[len(seeded)-1].Get("timestamp"))
		if !truthy(tab.Get("cliSessionId")) {
			o.setCarriedLocked(tab, seeded, "")
		}
	}
	if opts.Activate == nil || *opts.Activate {
		o.activeTabID = id
	}
	eff = o.prepareChangedLocked(sbxStatus)
	res = tab.Clone()
	o.mu.Unlock()

	if recentPayload != "" {
		o.writeRecentFile(recentPayload)
	}
	o.flushChanged(eff)
	o.prewarm(id)
	return res
}

// CloseTab = closeTab。
func (o *Orchestrator) CloseTab(id string) *util.Obj {
	o.thawIfFrozen(id)
	if id == MainTabID {
		throw(i18n.T("electron.common.the-main-chat-tab-cannot-be-closed"))
	}
	// 看板冻结（SIGSTOP）的标签先恢复并清掉冻结记录：不再经 CancelTab，这里不做的话
	// 关掉的标签会一直留在冻结列表（并写进磁盘），看板上显示一个已不存在的「已暂停」
	o.thawIfFrozen(id)
	sbxStatus := o.SandboxStatus()
	var armWatch, finishClose func()
	var batch effectBatch
	var listSnap *util.Obj

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		_, taskEff := o.stopTaskSendLocked(id)
		tab := o.requireTabLocked(id)
		armWatch, finishClose = o.beginHistoryCloseLocked(tab)
		order := o.tabs.Keys()
		idx := -1
		for i, k := range order {
			if k == id {
				idx = i
			}
		}
		// Closing a tab ends its process, rather than only interrupting a turn.
		// Abort setup too: an awaited launch must not spawn after the tab is gone.
		batch.addTaskStop(taskEff)
		batch.addRemoval(o.collectTabRemovalLocked(id, tab, sbxStatus, false))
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
		o.recordChangedLocked(&batch.changed, sbxStatus)
		listSnap = o.listTabsLocked(sbxStatus)
	}()
	if finishClose != nil {
		defer finishClose()
	}
	if armWatch != nil {
		armWatch()
	}
	batch.run(o)
	return listSnap
}

// RenameTab = renameTab。
func (o *Orchestrator) RenameTab(id string, title any) *util.Obj {
	next := ""
	if title != nil {
		next = clisdk.Slice0(util.JSTrim(jsStr(title)), 60)
	}
	if next == "" {
		throw(i18n.T("electron.common.title-cannot-be-empty"))
	}
	sbxStatus := o.SandboxStatus()
	var eff changedEffect
	var res *util.Obj
	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		tab.Set("title", next)
		delete(o.autoTitlePending, id)
		eff = o.prepareChangedLocked(sbxStatus)
		res = tab.Clone()
	}()
	o.flushChanged(eff)
	return res
}

// ApplyAutoTitle = applyAutoTitle：仅 autoTitlePending 时生效；成功后清门控。
func (o *Orchestrator) ApplyAutoTitle(id string, title any) *util.Obj {
	next := ""
	if title != nil {
		next = clisdk.Slice0(util.JSTrim(jsStr(title)), 60)
	}
	if next == "" {
		return nil
	}
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	if _, ok := o.autoTitlePending[id]; !ok {
		o.mu.Unlock()
		return nil
	}
	tab := o.tabLocked(id)
	if tab == nil {
		o.mu.Unlock()
		return nil
	}
	tab.Set("title", next)
	delete(o.autoTitlePending, id)
	eff := o.prepareChangedLocked(sbxStatus)
	res := tab.Clone()
	o.mu.Unlock()
	o.flushChanged(eff)
	return res
}

// HasTab 判断指定标签是否存在
func (o *Orchestrator) HasTab(id string) bool {
	return o.tab(id) != nil
}

// SetActiveTab = setActiveTab。
func (o *Orchestrator) SetActiveTab(id string) *util.Obj {
	var prev string
	var trPrev, needDiskPrev bool
	var curSnap *util.Obj

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		prev = o.activeTabID
		if prev != "" && prev != id {
			trPrev, needDiskPrev = o.isTransientEmptyMemLocked(o.tabLocked(prev))
		}
		curSnap = tab.Clone()
	}()

	discardPrev := prev != "" && prev != id && (trPrev || (needDiskPrev && o.isTransientDiskEmpty(prev)))
	reconcileRec := o.computeReconcileEmptyTab(curSnap)

	sbxStatus := o.SandboxStatus()
	var batch effectBatch
	var dropReconcile func()
	var listSnap *util.Obj
	var noChange bool

	o.mu.Lock()
	func() {
		defer o.mu.Unlock()
		tab := o.requireTabLocked(id)
		dirty := false
		if discardPrev {
			if prevTab := o.tabLocked(prev); prevTab != nil {
				pTr, pNeed := o.isTransientEmptyMemLocked(prevTab)
				if pTr || pNeed {
					batch.addRemoval(o.collectTabRemovalLocked(prev, prevTab, sbxStatus, true))
					dirty = true
				}
			}
		}
		if reconcileRec != nil {
			var td teardownActions
			var ch bool
			ch, dropReconcile = o.applyReconcileEmptyTabLocked(id, reconcileRec, &td, sbxStatus)
			batch.addTeardown(td)
			if ch {
				dirty = true
			}
		}
		// 已经在这个标签上且没有新结果 / 完成点：无事可做（刚清理或纠偏过仍须通知视图）。
		// 有完成点时也要往下走——用户点一下就是「看到了」，点得消失。
		pending := jsToNumber(tab.Get("unread")) != 0 || truthy(tab.Get("finished"))
		if o.activeTabID == str(tab, "id") && !pending && !dirty {
			listSnap = o.listTabsLocked(sbxStatus)
			noChange = true
			return
		}
		o.activeTabID = str(tab, "id")
		tab.Set("unread", 0.0)
		tab.Delete("finished")
		o.recordChangedLocked(&batch.changed, sbxStatus)
		listSnap = o.listTabsLocked(sbxStatus)
	}()

	if dropReconcile != nil {
		dropReconcile()
	}
	if !noChange {
		batch.run(o)
	} else {
		// noChange 时仍可能有空待处理 teardown（理论上 dirty 为 false 时 td 为空，防御性处理）
		batch.teardown.run(o)
	}
	o.prewarm(id)
	return listSnap
}
