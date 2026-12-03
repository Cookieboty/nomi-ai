package bootstrap

// mobilecp_sessions.go：手机控制面（internal/core/app/mobilecp）的会话适配器。
//
// 门面（mobilecp.SessionSource）只认两种会话，适配器把它们接到电脑上已有的真相源上，不另建存储：
//   - 对话「c:<convstore id>」：bundle.Conversations（索引 + messages/*.jsonl）+ bundle.ConversationRuntime
//     （发送 / 中断 / 批准，参数与 conversations.runtimeSend / runtimeCancel / runtimeApprove 完全相同）；
//   - CLI 标签「t:<tabId>」：harness.Orchestrator 的标签表 / 标签消息 / SendTab / CancelTab / ReplyPermission。
//     main 标签属于对话那一侧（它跑的就是 Nomi 对话），不在这里出现。
//
// 实时事件：不轮询文件。主会话运行时经由 shellhandlers.RuntimeListeners（InstallConversationRuntime 里
// 与推给对话窗口的 conversations.runtimeChanged 同一条链）推 id，编排器经由 Events().On("event" /
// "tabs" / "tab-finished") 推标签事件与状态；两者都在这里翻成 mobilecp.SourceEvent，交给
// phoneCtl.SourceEvent（toSession = 门面的会话 id）记进水位、推给手机。
//
// 门面没写进 SessionSource 的两件事（工具审批的选择 / 中断的 turnId）走本文件的窄端口
// （mobilecpApprovalExtensions / mobilecpCancelExtensions）：门面按接口断言调用，没实现的真相源不受影响。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/projects"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 会话适配器的口径（与门面一致：手机只看得到有界的一份）。
const (
	// mobilecpHistoryLimit：history 最多带这么多条消息（门面自己还留 200 条）
	mobilecpHistoryLimit = 200
	// mobilecpTextLimit：单条消息的字符上限（一帧 256KB；更长的截断）
	mobilecpTextLimit = 16 << 10
	// mobilecpListLimit：列表最多这么多项（按最近更新排）
	mobilecpListLimit = 100
	// mobilecpPendingApproval：恢复失败时手机上那张「回不去原会话」的提示卡（approvalId）。
	// 它没有可以回答的东西：approve / reject 都回 BAD_INPUT，说明要在电脑上开新会话 / 回滚 / 放弃。
	mobilecpPendingApproval = "pending-plan"
	// mobilecpDefaultTitle：没起名、也没有预览时的标题（不写死角色名）。
	mobilecpDefaultTitle = "Untitled"
)

const mobilecpConvPrefix = "c:"
const mobilecpTabPrefix = "t:"

// mobilecpApprovalExtensions：批准卡带种类 / 工具名（门面只给 ID / Kind / Summary / Tool）。
type mobilecpApprovalExtensions interface {
	// ApprovalKind：tool | plan；approvalID 不存在时返回 "none"（历史里不再给这张卡）
	ApprovalKind(sessionID, approvalID string) string
}

// mobilecpCancelExtensions：对话的中断要带 turnId 与发起时的 generation（同 conversations.runtimeCancel）。
type mobilecpCancelExtensions interface {
	// CancelTurn：cancel 一个还没被取消的回合；返回 false = 没有在跑的回合，适配器退到普通 Cancel
	CancelTurn(ctx context.Context, sessionID, turnID string, beforeGeneration uint64) (bool, error)
}

// mobilecpRuntimeExtensions：底座查询、切换与新建会话。
type mobilecpRuntimeExtensions interface {
	Runtimes(ctx context.Context, sessionID string) (mobilecp.SessionRuntimes, error)
	SwitchRuntime(ctx context.Context, sessionID, backend, projectID string) (mobilecp.SessionSummary, error)
	CreateSession(ctx context.Context, backend, projectID, title string) (mobilecp.SessionSummary, error)
}

// mainchatRegistryView：只包适配器用到的主会话运行时方法（*mainchat.Registry 直接满足，测试可以换掉）。
type mainchatRegistryView interface {
	State(id string) (cr.SessionState, error)
	Send(ctx context.Context, id string, request cr.Request, expected uint64) (cr.AttemptToken, error)
	Cancel(ctx context.Context, id string) (cr.CancelResult, error)
	CancelTurn(ctx context.Context, id, turn string, before uint64) (cr.CancelResult, error)
	Approve(ctx context.Context, id string, token cr.AttemptToken, approval string, allow bool) error
	Choices(id string) []mainchat.RuntimeChoice
	AdoptWithOptions(id, name string, confirm bool, opts mainchat.SwitchOptions) error
	Switch(ctx context.Context, id string, opts mainchat.SwitchOptions) (cr.SwitchOutcome, error)
	Resolve(id, decision string, confirm bool, expected *uint64) error
	BindProjectIfUnset(id, projectID string) error
}

// mobilecpSessionSource：手机控制面的会话适配器（对话 + CLI 标签）。
type mobilecpSessionSource struct {
	store    *convstore.Store
	runtimes mainchatRegistryView
	projects *projects.Store
	// harness 由 编排器自带互斥，这里直接读标签表（不再经已删除的 jsrt GIL）
	harness func() *harness.Orchestrator
	// onEvent：门面的 SourceEvent（main 里在 mobilecp.New 之后接成 phoneCtl.SourceEvent）
	onEvent       func(toSession string, ev mobilecp.SourceEvent)
	onConvChanged func(ids []string)

	mu sync.Mutex
	// pendingFlush：「c:<id>」→ 等着合并推送的运行时会话（同一条 50ms 一拍）
	pendingFlush map[string]bool
	// approvals：会话 id + capSep + approvalId → 推给过手机的卡片种类（解决时补一条 approvalResolved）
	approvals map[string]string
	// states：会话 id → 上次推过的状态摘要（status / title / backend 没变不重复推）
	states map[string]string
	// seen：会话 id → 已经出现在水位里的消息 / 批准卡 id（只推新的）
	seen     map[string]map[string]bool
	seenInit map[string]bool
	// lastPartial：对话最后一次推过的半截文本（避免每次 50ms 节拍重复推送同一文本）
	lastPartial map[string]string
	// tabPartial：CLI 标签实时流式拼出来的当前半截回答
	tabPartial map[string]string
	// legacyTabs / tabMirrors：CLI 侧栏镜像对话 id ↔ 活跃编排器标签 id 的映射
	legacyTabs map[string]string
	tabMirrors map[string]string
}

// newMobilecpSessionSource：适配器（store / 运行时 / 编排器都只按窄接口读）。出口与实时事件在
// wireMobilecpSessions 里接上（phoneCtl 之后才存在）。
func newMobilecpSessionSource(store *convstore.Store, runtimes mainchatRegistryView, orch func() *harness.Orchestrator) *mobilecpSessionSource {
	return &mobilecpSessionSource{
		store:        store,
		runtimes:     runtimes,
		harness:      orch,
		pendingFlush: map[string]bool{},
		approvals:    map[string]string{},
		states:       map[string]string{},
		seen:         map[string]map[string]bool{},
		seenInit:     map[string]bool{},
		lastPartial:  map[string]string{},
		tabPartial:   map[string]string{},
		legacyTabs:   map[string]string{},
		tabMirrors:   map[string]string{},
	}
}

// SetWorkspace：注入项目存储与桌面侧会话变更通知（新建/接管/改项目后通知桌面端刷新）。
func (m *mobilecpSessionSource) SetWorkspace(projs *projects.Store, onConvChanged func(ids []string)) {
	m.projects = projs
	m.onConvChanged = onConvChanged
}

func (m *mobilecpSessionSource) notifyConvChanged(ids ...string) {
	if m.onConvChanged == nil || len(ids) == 0 {
		return
	}
	m.onConvChanged(ids)
}

// wireMobilecpSessions：把会话适配器接到手机控制面上（main 里 phoneCtl 构造好之后调用）。
//
//   - onEvent：适配器推给门面的唯一出口（门面按会话记水位、推给订阅的手机）；
//   - runtimeListeners：InstallConversationRuntime 留给「运行时装好之后才挂」的订阅表——对话的变化
//     与推给对话窗口的 conversations.runtimeChanged 是同一条链，不另起轮询；
//   - harnessOrch：编排器的标签事件（同岛 / 委派等已经在用的同一份 Events，不新增轮询）。
//
// runtimeListeners 可以为 nil（没有 Bundle 的测试 / 宿主），那时只有编排器的标签事件。
func wireMobilecpSessions(src *mobilecpSessionSource, phoneCtl *mobilecp.Service, runtimeListeners *shellhandlers.RuntimeListeners, harnessOrch *harness.Orchestrator) {
	if src == nil || phoneCtl == nil {
		return
	}
	src.onEvent = phoneCtl.SourceEvent
	if runtimeListeners != nil {
		src.AddRuntimeListeners(runtimeListeners)
	}
	if harnessOrch != nil {
		wireMobilecpHarnessEvents(src, harnessOrch)
	}
}

// AddRuntimeListeners：订阅主会话运行时的变化与流式增量（shellhandlers.InstallConversationRuntime 里留的后挂口）。
func (m *mobilecpSessionSource) AddRuntimeListeners(l *shellhandlers.RuntimeListeners) {
	if l == nil {
		return
	}
	l.AddChanged(m.runtimeChanged)
	l.AddStream(m.runtimeChanged, nil)
}

// wireMobilecpHarnessEvents：订阅编排器的标签事件。回调里只读事件带进来的值，
// 返回取消函数。
func wireMobilecpHarnessEvents(src *mobilecpSessionSource, orch *harness.Orchestrator) func() {
	if src == nil || orch == nil {
		return func() {}
	}
	ev := orch.Events()
	offs := make([]func(), 0, 3)
	for _, name := range []string{"event", "tabs", "tab-finished"} {
		name := name
		offs = append(offs, ev.OnOff(name, func(v any) { src.harnessEvent(name, v) }))
	}
	return func() {
		for _, off := range offs {
			off()
		}
	}
}

// ---- SessionSource ----

// List：最近更新的对话 + 正在跑的 CLI 标签（按更新时间倒序，各留上限）。
func (m *mobilecpSessionSource) List(ctx context.Context) ([]mobilecp.SessionSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := append(m.conversations(), m.tabs()...)
	// 稳定排序：更新时间相同按 id，手机每次拿到的顺序一致
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && betterSession(out[j], out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > mobilecpListLimit {
		out = out[:mobilecpListLimit]
	}
	return out, nil
}

func betterSession(a, b mobilecp.SessionSummary) bool {
	if a.UpdatedAt != b.UpdatedAt {
		return a.UpdatedAt > b.UpdatedAt
	}
	return a.ID < b.ID
}

// conversations：索引里的对话（归档的不列；已有活跃 CLI 标签代表的历史镜像也去重）。
func (m *mobilecpSessionSource) conversations() []mobilecp.SessionSummary {
	if m.store == nil {
		return nil
	}
	st, err := m.store.State()
	if err != nil {
		return nil
	}
	activeTabIDs, activeSessionTabs := m.snapshotActiveTabs()
	out := make([]mobilecp.SessionSummary, 0, len(st.Conversations))
	for _, raw := range st.Conversations {
		meta := decodeMeta(raw)
		if meta.ID == "" || meta.Archived() {
			continue
		}
		if isLegacyCLIMirror(meta, m.store.IsManaged(meta.ID)) {
			if meta.TabID != "" && activeTabIDs[meta.TabID] {
				m.bindMirrorTab(meta.ID, meta.TabID)
				continue
			}
			if meta.CliSessionID != "" {
				if tid := activeSessionTabs[meta.Backend+":"+meta.CliSessionID]; tid != "" {
					m.bindMirrorTab(meta.ID, tid)
					continue
				}
			}
		}
		sum := mobilecp.SessionSummary{ID: mobilecpConvPrefix + meta.ID, Kind: mobilecp.KindConversation,
			Title: conversationTitle(meta, st.Previews[meta.ID]), Status: mobilecp.StatusIdle,
			Backend: meta.Backend, UpdatedAt: meta.UpdatedAt}
		if rt, err := m.runtimeState(meta.ID); err == nil {
			sum.Status = runtimeStatus(rt)
			sum.PendingApprovals = convPendingApprovalCount(rt)
			if rt.Backend != "" {
				sum.Backend = rt.Backend
			}
		}
		out = append(out, sum)
	}
	return out
}

func (m *mobilecpSessionSource) snapshotActiveTabs() (map[string]bool, map[string]string) {
	tabIDs := map[string]bool{}
	sessionTabs := map[string]string{}
	orch := m.orchestrator()
	if orch == nil {
		return tabIDs, sessionTabs
	}
	_ = callOrchSafe(func() {
		obj := orch.ListTabs()
		if obj == nil {
			return
		}
		items, _ := obj.Get("tabs").([]any)
		for _, x := range items {
			tab, _ := x.(*util.Obj)
			if tab == nil {
				continue
			}
			tid := util.Str(tab.Get("id"))
			if !mobilecpTabIDOK(tid) {
				continue
			}
			backend := util.Str(tab.Get("backend"))
			if backend == "" || backend == "nomi" {
				continue
			}
			tabIDs[tid] = true
			if csid := util.Str(tab.Get("cliSessionId")); csid != "" {
				sessionTabs[backend+":"+csid] = tid
			}
		}
	})
	return tabIDs, sessionTabs
}

func (m *mobilecpSessionSource) bindMirrorTab(cid, tid string) {
	if cid == "" || tid == "" {
		return
	}
	m.mu.Lock()
	if m.legacyTabs == nil {
		m.legacyTabs = map[string]string{}
	}
	if m.tabMirrors == nil {
		m.tabMirrors = map[string]string{}
	}
	if prev := m.legacyTabs[cid]; prev != "" && prev != tid {
		delete(m.tabMirrors, prev)
	}
	m.legacyTabs[cid] = tid
	m.tabMirrors[tid] = cid
	m.mu.Unlock()
}

func (m *mobilecpSessionSource) lookupMirrorTab(cid string, meta convMetaInfo) string {
	orch := m.orchestrator()
	if orch == nil {
		return ""
	}
	m.mu.Lock()
	tid := m.legacyTabs[cid]
	m.mu.Unlock()
	var ok bool
	if tid != "" {
		_ = callOrchSafe(func() { ok = orch.HasTab(tid) })
		if ok {
			return tid
		}
	}
	if meta.TabID != "" {
		_ = callOrchSafe(func() { ok = orch.HasTab(meta.TabID) })
		if ok {
			m.bindMirrorTab(cid, meta.TabID)
			return meta.TabID
		}
	}
	if meta.CliSessionID != "" {
		_, bySession := m.snapshotActiveTabs()
		if found := bySession[meta.Backend+":"+meta.CliSessionID]; found != "" {
			m.bindMirrorTab(cid, found)
			return found
		}
	}
	return ""
}

func isStreamingPhase(p cr.Phase) bool {
	return p == cr.PhasePreparing || p == cr.PhaseRunning || p == cr.PhaseCanceling
}

func isLegacyCLIMirror(meta convMetaInfo, isManaged bool) bool {
	if isManaged {
		return false
	}
	if meta.TabID != "" || meta.CliSessionID != "" {
		return true
	}
	return meta.Backend != "" && meta.Backend != "nomi" && meta.Backend != "api"
}

func isAutoAbandonable(st cr.SessionState) bool {
	if st.PendingSwitch != nil || len(st.Approvals) > 0 || st.Work.PendingApprovals > 0 {
		return false
	}
	if st.Phase == cr.PhaseFailed && st.Recovery.Kind == "" {
		return true
	}
	if st.Phase == cr.PhaseUncertain && st.Recovery.Kind != cr.RecoveryUnknown {
		return true
	}
	return st.Phase == cr.PhaseCanceled && st.Recovery.Kind == cr.RecoveryUnknown
}

// convMeta：索引里按 id 找对话的元信息与预览（归档的当作不存在：发送 / 历史都看不到它）。
// 索引读不出来时返回 false（调用方按「电脑上没有这个会话」处理，不编造一份空历史）。
func (m *mobilecpSessionSource) convMeta(cid string) (convMetaInfo, string, bool) {
	if m.store == nil || !convstore.ValidID(cid) {
		return convMetaInfo{}, "", false
	}
	st, err := m.store.State()
	if err != nil {
		return convMetaInfo{}, "", false
	}
	for _, raw := range st.Conversations {
		meta := decodeMeta(raw)
		if meta.ID != cid {
			continue
		}
		if meta.Archived() {
			return convMetaInfo{}, "", false
		}
		return meta, st.Previews[cid], true
	}
	return convMetaInfo{}, "", false
}

// runtimeState：读运行时状态；运行时没接（nil）时按「还没跑过」处理。
func (m *mobilecpSessionSource) runtimeState(cid string) (cr.SessionState, error) {
	if m.runtimes == nil {
		return cr.SessionState{}, errRuntimeMissing
	}
	return m.runtimes.State(cid)
}

var errRuntimeMissing = errors.New("conversation runtime is not wired")

// tabs：编排器里还在的 CLI 标签（瞬态空标签不算，main 标签不算）。
func (m *mobilecpSessionSource) tabs() []mobilecp.SessionSummary {
	orch := m.orchestrator()
	if orch == nil {
		return nil
	}
	var out []mobilecp.SessionSummary
	_ = callOrchSafe(func() {
		obj := orch.ListTabs()
		if obj == nil {
			return
		}
		items, _ := obj.Get("tabs").([]any)
		out = make([]mobilecp.SessionSummary, 0, len(items))
		for _, x := range items {
			tab, _ := x.(*util.Obj)
			if tab == nil {
				continue
			}
			id := util.Str(tab.Get("id"))
			if !mobilecpTabIDOK(id) || tabTransientEmpty(tab) {
				continue
			}
			backend := util.Str(tab.Get("backend"))
			if backend == "" || backend == "nomi" {
				continue // nomi 标签跑的是内置对话，不是 CLI
			}
			updatedAt, _ := util.Num(tab.Get("updatedAt"))
			out = append(out, mobilecp.SessionSummary{ID: mobilecpTabPrefix + id, Kind: mobilecp.KindAgentTab,
				Title: util.Str(tab.Get("title")), Status: tabStatus(tab, orch), Backend: backend,
				PendingApprovals: orch.PendingPermissions(id), UpdatedAt: int64(updatedAt)})
		}
	})
	return out
}

// tabTransientEmpty：编排器自己也会从侧栏藏起来的空标签（从没说过话、没开过会话）。
func tabTransientEmpty(tab *util.Obj) bool {
	if util.Truthy(tab.Get("cliSessionId")) || util.Truthy(tab.Get("delegation")) || util.Truthy(tab.Get("subagentOf")) {
		return false
	}
	switch util.Str(tab.Get("status")) {
	case "running", "queued", "error":
		return false
	}
	return !util.Truthy(tab.Get("finished")) && !util.Truthy(tab.Get("carriedMessages"))
}

func tabStatus(tab *util.Obj, orch *harness.Orchestrator) string {
	switch util.Str(tab.Get("status")) {
	case "running", "queued":
		return mobilecp.StatusRunning
	case "error":
		return mobilecp.StatusError
	}
	if util.Truthy(tab.Get("lastError")) {
		return mobilecp.StatusError
	}
	if n := orch.PendingPermissions(util.Str(tab.Get("id"))); n > 0 {
		return mobilecp.StatusWaitingApproval
	}
	return mobilecp.StatusIdle
}

func runtimeStatus(rt cr.SessionState) string {
	switch {
	case len(rt.Approvals) > 0 || rt.Work.PendingApprovals > 0 || rt.Recovery.Kind == cr.RecoveryError:
		return mobilecp.StatusWaitingApproval
	case rt.Phase == cr.PhaseFailed || rt.Phase == cr.PhaseUncertain:
		return mobilecp.StatusError
	case rt.Phase == cr.PhaseRunning, rt.Phase == cr.PhasePreparing, rt.Phase == cr.PhaseCanceling,
		rt.Phase == cr.PhaseCompleted && rt.Work.Running, rt.Work.Running:
		return mobilecp.StatusRunning
	}
	return mobilecp.StatusIdle
}

// History：会话摘要 + 最新 ≤200 条消息 + 还在等的批准卡。水位由门面填。
func (m *mobilecpSessionSource) History(ctx context.Context, id string) (mobilecp.SessionHistory, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionHistory{}, err
	}
	if strings.HasPrefix(id, mobilecpConvPrefix) {
		return m.convHistory(id[len(mobilecpConvPrefix):])
	}
	if strings.HasPrefix(id, mobilecpTabPrefix) {
		return m.tabHistory(id[len(mobilecpTabPrefix):])
	}
	return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) convHistory(cid string) (mobilecp.SessionHistory, error) {
	meta, preview, ok := m.convMeta(cid)
	if !ok {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	raw, err := m.store.Messages(cid, mobilecpHistoryLimit+1)
	if err != nil {
		if errors.Is(err, convstore.ErrNotFound) || errors.Is(err, convstore.ErrBadID) {
			return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
		}
		return mobilecp.SessionHistory{}, err
	}
	more := len(raw) > mobilecpHistoryLimit
	if more {
		raw = raw[len(raw)-mobilecpHistoryLimit:]
	}
	h := mobilecp.SessionHistory{
		Session:   mobilecp.SessionSummary{ID: mobilecpConvPrefix + cid, Kind: mobilecp.KindConversation, Title: conversationTitle(meta, preview), Status: mobilecp.StatusIdle, Backend: meta.Backend, UpdatedAt: meta.UpdatedAt},
		Events:    make([]mobilecp.HistoryMessage, 0, len(raw)),
		Approvals: []mobilecp.PendingApproval{},
		More:      more,
	}
	sid := mobilecpConvPrefix + cid
	seen := make(map[string]bool, len(raw))
	for i, r := range raw {
		msg := convStoredMessage(cid, i, r)
		mid := convMessageID(cid, r, i)
		seen[mid] = true
		h.Events = append(h.Events, msg)
	}
	m.mu.Lock()
	if m.seen == nil {
		m.seen = map[string]map[string]bool{}
	}
	if m.seenInit == nil {
		m.seenInit = map[string]bool{}
	}
	cur := m.seen[sid]
	if cur == nil {
		m.seen[sid] = seen
	} else {
		for k := range seen {
			cur[k] = true
		}
	}
	m.seenInit[sid] = true
	m.mu.Unlock()
	// 运行时是活的（打开过 / 跑过）：状态与半截回答以它为准
	if rt, err := m.runtimeState(cid); err == nil {
		h.Session.Status = runtimeStatus(rt)
		h.Session.PendingApprovals = convPendingApprovalCount(rt)
		if rt.Backend != "" {
			h.Session.Backend = rt.Backend
		}
		if isStreamingPhase(rt.Phase) && rt.Partial != "" {
			h.Events = append(h.Events, mobilecp.HistoryMessage{ID: partialMessageID(cid), Role: "assistant",
				Text: clipRunes(rt.Partial, mobilecpTextLimit), Timestamp: time.Now().UnixMilli(), Partial: true})
		}
		if len(rt.Approvals) > 0 {
			info := map[string]cr.ApprovalInfo{}
			for _, a := range rt.ApprovalDetails {
				info[a.ID] = a
			}
			for _, aid := range rt.Approvals {
				h.Approvals = append(h.Approvals, convApproval(aid, info[aid]))
			}
		} else if rt.Recovery.Kind == cr.RecoveryError {
			// 恢复失败：桌面这时会问「开新会话 / 回滚 / 放弃」，手机上只能显示它（见 Approval）
			app := mobilecp.PendingApproval{ID: mobilecpPendingApproval, Kind: "plan", Summary: rt.Recovery.Detail}
			if app.Summary == "" {
				app.Summary = "recovery"
			}
			h.Approvals = append(h.Approvals, app)
		}
	} else if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
		if tid := m.lookupMirrorTab(cid, meta); tid != "" {
			if tabH, err := m.tabHistory(tid); err == nil {
				h.Session.Status = tabH.Session.Status
				h.Session.PendingApprovals = tabH.Session.PendingApprovals
				if tabH.Session.Backend != "" {
					h.Session.Backend = tabH.Session.Backend
				}
				h.Approvals = tabH.Approvals
				if len(tabH.Events) > 0 && tabH.Events[len(tabH.Events)-1].Partial {
					h.Events = append(h.Events, tabH.Events[len(tabH.Events)-1])
				}
			}
		}
	}
	return h, nil
}

func (m *mobilecpSessionSource) tabHistory(tid string) (mobilecp.SessionHistory, error) {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	var view mobilecpTabView
	var ok bool
	if err := callOrchSafe(func() {
		if !orch.HasTab(tid) {
			return
		}
		v := mobilecpTabView{id: tid}
		items, _ := orch.ListTabs().Get("tabs").([]any)
		for _, x := range items {
			o, _ := x.(*util.Obj)
			if o != nil && util.Str(o.Get("id")) == tid {
				v.title = util.Str(o.Get("title"))
				v.backend = util.Str(o.Get("backend"))
				v.status = tabStatus(o, orch)
				updatedAt, _ := util.Num(o.Get("updatedAt"))
				v.updatedAt = int64(updatedAt)
				break
			}
		}
		v.messages = orch.TabMessages(tid)
		v.perms = orch.PendingPermissionList()
		view = v
		ok = true
	}); err != nil || !ok {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	sid := mobilecpTabPrefix + tid
	h := mobilecp.SessionHistory{
		Session:   mobilecp.SessionSummary{ID: sid, Kind: mobilecp.KindAgentTab, Title: view.title, Status: view.status, Backend: view.backend, UpdatedAt: view.updatedAt},
		Events:    make([]mobilecp.HistoryMessage, 0, len(view.messages)),
		Approvals: []mobilecp.PendingApproval{},
	}
	msgs := view.messages
	if len(msgs) > mobilecpHistoryLimit {
		h.More = true
		msgs = msgs[len(msgs)-mobilecpHistoryLimit:]
	}
	for _, msg := range msgs {
		h.Events = append(h.Events, tabMessage(msg))
	}
	for _, p := range view.perms {
		if p.TabID == tid {
			h.Approvals = append(h.Approvals, tabApproval(p))
		}
	}
	h.Session.PendingApprovals = len(h.Approvals)
	// 若标签仍在实时流式回答，附上当前的半截文本
	m.mu.Lock()
	partial := m.tabPartial[sid]
	m.mu.Unlock()
	if partial != "" {
		h.Events = append(h.Events, mobilecp.HistoryMessage{
			ID:        tabPartialMessageID(tid),
			Role:      "assistant",
			Text:      clipRunes(partial, mobilecpTextLimit),
			Timestamp: time.Now().UnixMilli(),
			Partial:   true,
		})
	}
	// 历史里已经带着的卡记成「见过」：之后解决时不凭空多补一条，列表也不再重复推同一张卡
	m.markApprovalsSeen(sid, h.Approvals)
	return h, nil
}

// markApprovalsSeen：把批准卡记成已经在列表 / 历史里出现过。
func (m *mobilecpSessionSource) markApprovalsSeen(sid string, apps []mobilecp.PendingApproval) {
	if len(apps) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.approvals == nil {
		m.approvals = map[string]string{}
	}
	for _, a := range apps {
		if k := sid + capSep + a.ID; m.approvals[k] == "" {
			m.approvals[k] = a.Kind
		}
	}
}

// Send：手机说一句话。
//   - 对话：
//     1) 非托管 CLI 侧栏镜像：按需通过编排器 OpenHistorySession 恢复标签并转发；
//     2) 未托管 Nomi 对话：自动以 "api" 接管为托管运行时后发送；
//     3) 已托管对话：若处于可安全放弃的失败/中断态则自动 Resolve("abandon")；遇到 ErrStaleBinding 自动 Switch 刷新一次。
//   - 标签：SendTab(userInitiated = true)，与用户在标签里按发送一样（接管 Nomi 的委派标签也走这一条）。
func (m *mobilecpSessionSource) Send(ctx context.Context, id, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			tid, err := m.ensureMirrorTab(cid, meta)
			if err != nil {
				return err
			}
			return m.sendToTab(tid, text)
		}
		if m.runtimes == nil {
			return mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		st, err := m.runtimeState(cid)
		if err != nil {
			if !isManaged && (errors.Is(err, os.ErrNotExist) || errors.Is(err, convstore.ErrNotFound)) {
				adoptErr := m.runtimes.AdoptWithOptions(cid, "api", true, mainchat.SwitchOptions{})
				if adoptErr != nil {
					if errors.Is(adoptErr, convstore.ErrMigrationBlocked) {
						return mobilecp.NewError(mobilecp.CodeUnavailable, "该历史会话包含旧版特殊记录，请先在电脑端发一条消息或新建会话")
					}
					return adoptErr
				}
				m.notifyConvChanged(cid)
				st, err = m.runtimeState(cid)
			}
			if err != nil {
				return err
			}
		}
		if isAutoAbandonable(st) {
			gen := st.Generation
			if resErr := m.runtimes.Resolve(cid, "abandon", true, &gen); resErr == nil {
				if nextSt, stErr := m.runtimeState(cid); stErr == nil {
					st = nextSt
				}
			}
		}
		if len(st.Approvals) == 0 && (st.Recovery.Kind == cr.RecoveryError || st.Recovery.Kind == cr.RecoveryUnknown || st.PendingSwitch != nil) {
			return mobilecp.NewError(mobilecp.CodeForbidden, "该会话在电脑端有待确认的恢复提示，请先在电脑端处理或新建会话")
		}
		if st.Phase == cr.PhaseRunning || st.Phase == cr.PhasePreparing || st.Phase == cr.PhaseCanceling {
			return runtimeBusyErr("this conversation is still answering the previous turn")
		}
		if len(st.Approvals) > 0 {
			return runtimeBusyErr("this conversation is waiting for an approval")
		}
		mid := newPhoneMessageID()
		req := cr.Request{MessageID: mid, TurnID: "turn_" + mid, Text: text}
		_, err = m.runtimes.Send(ctx, cid, req, st.Generation)
		if errors.Is(err, cr.ErrStaleBinding) {
			gen := st.Generation
			backend := st.Backend
			if backend == "" {
				backend = "api"
			}
			if _, swErr := m.runtimes.Switch(ctx, cid, mainchat.SwitchOptions{
				Backend:            backend,
				Confirm:            true,
				ConfirmUnsafe:      true,
				ExpectedGeneration: &gen,
			}); swErr == nil {
				if nextSt, stErr := m.runtimeState(cid); stErr == nil {
					_, err = m.runtimes.Send(ctx, cid, req, nextSt.Generation)
				}
			}
		}
		return err
	case strings.HasPrefix(id, mobilecpTabPrefix):
		tid := id[len(mobilecpTabPrefix):]
		return m.sendToTab(tid, text)
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) sendToTab(tid, text string) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var has bool
	if err := callOrchSafe(func() { has = orch.HasTab(tid) }); err != nil || !has {
		return mobilecp.ErrSessionNotFound
	}
	tabSID := mobilecpTabPrefix + tid
	// 异步启动发送并立即返回：不能阻塞 conn.loop，否则 CLI 弹权限审批卡时手机的 approve/reject 会死锁
	fut := orch.SendTab(tid, text, nil, true)
	go func() {
		var err error
		perr := callOrchSafe(func() {
			_, err = fut.Wait()
		})
		if perr != nil {
			err = perr
		}
		if err != nil {
			m.emit(tabSID, mobilecp.SourceEvent{Type: mobilecp.EventError, ErrorText: err.Error()})
		}
	}()
	return nil
}

func (m *mobilecpSessionSource) ensureMirrorTab(cid string, meta convMetaInfo) (string, error) {
	orch := m.orchestrator()
	if orch == nil {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端 CLI 编排器未就绪")
	}
	if tid := m.lookupMirrorTab(cid, meta); tid != "" {
		return tid, nil
	}
	backend := strings.TrimSpace(meta.Backend)
	if backend == "" || backend == "nomi" || backend == "api" {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "无法确定该会话的 CLI 底座")
	}
	if strings.TrimSpace(meta.CliSessionID) == "" {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "该历史 CLI 会话缺少可恢复的会话标识，请新建会话")
	}
	var msgs []any
	if m.store != nil {
		if raw, err := m.store.Messages(cid, mobilecpHistoryLimit); err == nil {
			for _, line := range raw {
				if parsed, err := util.Parse(line); err == nil {
					if obj, ok := parsed.(*util.Obj); ok {
						msgs = append(msgs, obj)
					}
				}
			}
		}
	}
	cwd := m.resolveMirrorCwd(meta)
	title := meta.Name
	var openedID string
	if err := callOrchSafe(func() {
		res := orch.OpenHistorySession(harness.HistoryOpenOpts{
			Backend:         backend,
			SessionID:       meta.CliSessionID,
			Cwd:             cwd,
			Title:           title,
			Source:          meta.CliSource,
			ModelOverride:   meta.ModelOverride,
			AccountID:       meta.AccountID,
			ReasoningEffort: meta.ReasoningEffort,
			PermissionMode:  meta.PermissionMode,
			Messages:        msgs,
		})
		if res.Tab != nil {
			openedID = util.Str(res.Tab.Get("id"))
		}
	}); err != nil {
		return "", mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
	}
	if !mobilecpTabIDOK(openedID) {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "未能打开对应的 CLI 会话标签")
	}
	m.bindMirrorTab(cid, openedID)
	return openedID, nil
}

func (m *mobilecpSessionSource) resolveMirrorCwd(meta convMetaInfo) string {
	if m.projects != nil {
		if meta.ProjectID != "" {
			if roots := m.projects.Roots(meta.ProjectID); !roots.Empty() {
				return roots.Primary
			}
		}
		if meta.Cwd != "" && m.projects.Contains(meta.Cwd) {
			return meta.Cwd
		}
	}
	return meta.Cwd
}

// Cancel：停掉这一轮（同一轮只接受第一次取消）。
func (m *mobilecpSessionSource) Cancel(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				return m.cancelTab(tid)
			}
			return mobilecp.ErrSessionNotFound
		}
		_, err := m.runtimes.Cancel(ctx, cid)
		return err
	case strings.HasPrefix(id, mobilecpTabPrefix):
		return m.cancelTab(id[len(mobilecpTabPrefix):])
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) cancelTab(tid string) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var has bool
	if err := callOrchSafe(func() {
		has = orch.HasTab(tid)
		if has {
			orch.CancelTab(tid)
		}
	}); err != nil || !has {
		return mobilecp.ErrSessionNotFound
	}
	return nil
}

// Approval：只回答列出来的那张卡；要不要问、问完怎么执行仍在电脑上。
//
// 标签的批准计划（approve-plan，桌面上的三选一：自动编辑 / 每次询问 / 继续编辑）与对话的恢复提示
// （pending-plan：开新会话 / 回滚 / 放弃）在手机上都没有安全的默认答案：
//   - approve（allow = true）一律 BAD_INPUT，提示到电脑上选（协议上不发明新码，也不用 FORBIDDEN——
//     那是给「现在不行」的，这里永远只能去电脑上做）；
//   - reject（allow = false）照常回电脑：标签的 approve-plan 拒绝 = deny；恢复提示 reject 同样说明要在
//     电脑上处理（它没有「拒绝」这个选项，不当作回滚 / 放弃下发）。
//
// 普通工具审批：allow / reject 原样交给 ReplyPermission / runtime.Approve，与桌面上点的是同一个入口。
func (m *mobilecpSessionSource) Approval(ctx context.Context, id, approvalID string, allow bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				return m.approveTab(tid, approvalID, allow)
			}
			return mobilecp.ErrSessionNotFound
		}
		st, err := m.runtimeState(cid)
		if err != nil {
			return err
		}
		if approvalID == mobilecpPendingApproval {
			if st.Recovery.Kind != cr.RecoveryError {
				return mobilecp.ErrSessionNotFound
			}
			return planDesktopOnlyErr("recovery is only handled on the desktop")
		}
		if !hasString(st.Approvals, approvalID) {
			return mobilecp.ErrSessionNotFound
		}
		return m.runtimes.Approve(ctx, cid, st.Token, approvalID, allow)
	case strings.HasPrefix(id, mobilecpTabPrefix):
		return m.approveTab(id[len(mobilecpTabPrefix):], approvalID, allow)
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) approveTab(tid, approvalID string, allow bool) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var kind string
	var ok bool
	if err := callOrchSafe(func() {
		if !orch.HasTab(tid) {
			return
		}
		for _, p := range orch.PendingPermissionList() {
			if p.TabID == tid && p.ID == approvalID {
				kind = p.Kind
				ok = true
				return
			}
		}
	}); err != nil || !ok {
		return mobilecp.ErrSessionNotFound
	}
	if kind == "approve-plan" && allow {
		return planDesktopOnlyErr("approve the plan on the desktop")
	}
	var done bool
	if err := callOrchSafe(func() {
		if kind == "approve-plan" {
			done = orch.ReplyApprovePlan(tid, approvalID, "deny")
			return
		}
		done = orch.ReplyPermission(tid, approvalID, allow, "", "")
	}); err != nil || !done {
		// 卡还在但写不回去（进程已经没了 / 这一轮已结束）：当作这张卡不在了
		return mobilecp.ErrSessionNotFound
	}
	return nil
}

// ---- 门面之外的窄扩展 ----

// ApprovalKind：tool | plan | none。
func (m *mobilecpSessionSource) ApprovalKind(sessionID, approvalID string) string {
	switch {
	case strings.HasPrefix(sessionID, mobilecpConvPrefix):
		cid := sessionID[len(mobilecpConvPrefix):]
		if m.store != nil {
			if meta, _, ok := m.convMeta(cid); ok && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
				if tid := m.lookupMirrorTab(cid, meta); tid != "" {
					return m.approvalKindTab(tid, approvalID)
				}
				return "none"
			}
		}
		st, err := m.runtimeState(cid)
		if err != nil {
			return "none"
		}
		if approvalID == mobilecpPendingApproval {
			if st.Recovery.Kind == cr.RecoveryError {
				return "plan"
			}
			return "none"
		}
		if hasString(st.Approvals, approvalID) {
			return "tool"
		}
		return "none"
	case strings.HasPrefix(sessionID, mobilecpTabPrefix):
		return m.approvalKindTab(sessionID[len(mobilecpTabPrefix):], approvalID)
	}
	return "none"
}

func (m *mobilecpSessionSource) approvalKindTab(tid, approvalID string) string {
	orch := m.orchestrator()
	if orch == nil {
		return "none"
	}
	kind := "none"
	_ = callOrchSafe(func() {
		for _, p := range orch.PendingPermissionList() {
			if p.TabID == tid && p.ID == approvalID {
				if p.Kind == "approve-plan" {
					kind = "plan"
				} else {
					kind = "tool"
				}
				return
			}
		}
	})
	return kind
}

func callOrchSafe(fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("orchestrator error: %v", r)
		}
	}()
	fn()
	return nil
}

func convPendingApprovalCount(rt cr.SessionState) int {
	n := len(rt.Approvals)
	if n == 0 && rt.Recovery.Kind == cr.RecoveryError {
		return 1
	}
	if rt.Work.PendingApprovals > n {
		return rt.Work.PendingApprovals
	}
	return n
}

// CancelTurn：同 conversations.runtimeCancel 带 beforeGeneration + turnId。
func (m *mobilecpSessionSource) CancelTurn(ctx context.Context, sessionID, turnID string, beforeGeneration uint64) (bool, error) {
	if !strings.HasPrefix(sessionID, mobilecpConvPrefix) || m.runtimes == nil {
		return false, nil
	}
	_, err := m.runtimes.CancelTurn(ctx, sessionID[len(mobilecpConvPrefix):], turnID, beforeGeneration)
	return err == nil, err
}

// ---- 底座查询、切换与新建会话 ----

func normalizeRequestedBackend(backend string) string {
	b := strings.TrimSpace(backend)
	if b == "" || strings.EqualFold(b, "nomi") {
		return "api"
	}
	return b
}

func (m *mobilecpSessionSource) availableProjects() []mobilecp.ProjectOption {
	if m.projects == nil {
		return []mobilecp.ProjectOption{}
	}
	views := m.projects.List()
	out := make([]mobilecp.ProjectOption, 0, len(views))
	for _, v := range views {
		if m.projects.Roots(v.ID).Empty() {
			continue
		}
		out = append(out, mobilecp.ProjectOption{
			ID:     v.ID,
			Name:   v.Name,
			Folder: filepath.Base(v.Primary),
		})
	}
	return out
}

func (m *mobilecpSessionSource) resolveRequiredProject(projectID string) (string, error) {
	if m.projects == nil {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "电脑端尚未配置项目目录")
	}
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		if m.projects.Roots(projectID).Empty() {
			return "", mobilecp.NewError(mobilecp.CodeBadInput, "所选项目不可用，请重新选择")
		}
		return projectID, nil
	}
	projs := m.availableProjects()
	switch len(projs) {
	case 0:
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "电脑端尚未添加可用项目文件夹，请先在电脑端添加项目")
	case 1:
		return projs[0].ID, nil
	default:
		return "", mobilecp.NewError(mobilecp.CodeBadInput, "请先选择一个项目文件夹")
	}
}

func mapRuntimeChoices(choices []mainchat.RuntimeChoice, hasAvailableProjects bool) []mobilecp.RuntimeOption {
	out := make([]mobilecp.RuntimeOption, 0, len(choices))
	for _, c := range choices {
		opt := mobilecp.RuntimeOption{
			ID:              c.ID,
			Available:       c.Available,
			RequiresProject: c.RequiresProject,
			InteractiveOnly: builtin.InteractiveOnly(c.ID),
			Status:          c.Status,
			Detail:          c.Detail,
		}
		if c.Status == "no-project" {
			opt.RequiresProject = true
			if hasAvailableProjects {
				opt.Available = true
				opt.Status = "ready"
				opt.Detail = ""
			} else {
				opt.Available = false
				opt.LockedReason = "电脑端尚未添加可用项目文件夹，请先在电脑端添加项目"
			}
		}
		out = append(out, opt)
	}
	return out
}

func (m *mobilecpSessionSource) hasConvHistory(cid string) bool {
	if m.store == nil {
		return false
	}
	if msgs, err := m.store.Messages(cid, 1); err == nil && len(msgs) > 0 {
		return true
	}
	if m.store.IsManaged(cid) {
		if doc, err := m.store.ReadManaged(cid); err == nil && len(doc.State.History) > 0 {
			return true
		}
	}
	return false
}

// Runtimes：查询新建会话或指定会话可用的执行底座与已授权项目。
func (m *mobilecpSessionSource) Runtimes(ctx context.Context, sessionID string) (mobilecp.SessionRuntimes, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionRuntimes{}, err
	}
	if m.runtimes == nil {
		return mobilecp.SessionRuntimes{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
	}
	projs := m.availableProjects()
	hasProjs := len(projs) > 0
	if sessionID == "" {
		return mobilecp.SessionRuntimes{
			Current:   "api",
			CanSwitch: true,
			Runtimes:  mapRuntimeChoices(m.runtimes.Choices(""), hasProjs),
			Projects:  projs,
		}, nil
	}
	if strings.HasPrefix(sessionID, mobilecpConvPrefix) {
		cid := sessionID[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
		}
		opts := mapRuntimeChoices(m.runtimes.Choices(cid), hasProjs)
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			cur := meta.Backend
			if cur == "" {
				cur = "api"
			}
			return mobilecp.SessionRuntimes{
				SessionID:  sessionID,
				Current:    cur,
				ProjectID:  meta.ProjectID,
				CanSwitch:  false,
				LockReason: "独立 CLI 历史会话不支持中途切换底座，请新建会话",
				Runtimes:   opts,
				Projects:   projs,
			}, nil
		}
		cur := "api"
		busy := false
		if rt, err := m.runtimeState(cid); err == nil {
			if rt.Backend != "" {
				cur = rt.Backend
			}
			busy = rt.Phase == cr.PhaseRunning || rt.Phase == cr.PhasePreparing || rt.Phase == cr.PhaseCanceling || rt.Work.Running || len(rt.Approvals) > 0
		}
		hasHistory := m.hasConvHistory(cid)
		canSwitch := true
		lockReason := ""
		if busy {
			canSwitch = false
			lockReason = "会话正在运行或等待审批，完成后再切换底座"
		} else if hasHistory && builtin.InteractiveOnly(cur) {
			canSwitch = false
			lockReason = "当前底座已有对话记录，不支持中途切换底座，请新建会话"
		}
		if hasHistory {
			for i := range opts {
				if opts[i].ID != cur && opts[i].InteractiveOnly {
					opts[i].Available = false
					opts[i].LockedReason = "仅支持在新建会话或空对话中使用"
				}
			}
		}
		return mobilecp.SessionRuntimes{
			SessionID:  sessionID,
			Current:    cur,
			ProjectID:  meta.ProjectID,
			CanSwitch:  canSwitch,
			LockReason: lockReason,
			Runtimes:   opts,
			Projects:   projs,
		}, nil
	}
	if strings.HasPrefix(sessionID, mobilecpTabPrefix) {
		tid := sessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
		}
		var exists, busy, hasHistory bool
		var curBackend, projectID string
		_ = callOrchSafe(func() {
			exists = orch.HasTab(tid)
			if !exists {
				return
			}
			hasHistory = len(orch.TabMessages(tid)) > 0
			items, _ := orch.ListTabs().Get("tabs").([]any)
			for _, x := range items {
				o, _ := x.(*util.Obj)
				if o != nil && util.Str(o.Get("id")) == tid {
					curBackend = util.Str(o.Get("backend"))
					projectID = util.Str(o.Get("projectId"))
					st := util.Str(o.Get("status"))
					busy = st == "running" || st == "queued"
					break
				}
			}
		})
		if !exists {
			return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
		}
		opts := mapRuntimeChoices(m.runtimes.Choices(""), hasProjs)
		canSwitch := true
		lockReason := ""
		if busy || m.pendingPermissions(tid) > 0 {
			canSwitch = false
			lockReason = "会话正在运行或等待审批，完成后再切换底座"
		} else if hasHistory && builtin.InteractiveOnly(curBackend) {
			canSwitch = false
			lockReason = "当前底座已有对话记录，不支持中途切换底座，请新建会话"
		}
		for i := range opts {
			if opts[i].ID == "api" {
				opts[i].Available = false
				opts[i].LockedReason = "独立 CLI 标签不支持切回内置对话，请新建会话"
			} else if hasHistory && opts[i].ID != curBackend && opts[i].InteractiveOnly {
				opts[i].Available = false
				opts[i].LockedReason = "仅支持在新建会话或空对话中使用"
			}
		}
		return mobilecp.SessionRuntimes{
			SessionID:  sessionID,
			Current:    curBackend,
			ProjectID:  projectID,
			CanSwitch:  canSwitch,
			LockReason: lockReason,
			Runtimes:   opts,
			Projects:   projs,
		}, nil
	}
	return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
}

// SwitchRuntime：切换指定会话的执行底座，并在需要时一次性绑定项目目录。
func (m *mobilecpSessionSource) SwitchRuntime(ctx context.Context, sessionID, backend, projectID string) (mobilecp.SessionSummary, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if m.runtimes == nil {
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
	}
	if strings.HasPrefix(sessionID, mobilecpConvPrefix) {
		cid := sessionID[len(mobilecpConvPrefix):]
		meta, preview, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		if isLegacyCLIMirror(meta, isManaged) {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "独立 CLI 历史会话不支持中途切换底座，请新建会话")
		}
		target := normalizeRequestedBackend(backend)
		choice, found := findChoice(m.runtimes.Choices(cid), target)
		if !found {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+target)
		}
		if !choice.Available && choice.Status != "no-project" {
			msg := choice.Detail
			if msg == "" {
				msg = "该底座当前不可用，请先在电脑端完成配置"
			}
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
		}
		if strings.TrimSpace(meta.ProjectID) == "" && (choice.RequiresProject || projectID != "") {
			var resolvedProj string
			var err error
			if choice.RequiresProject {
				resolvedProj, err = m.resolveRequiredProject(projectID)
			} else if projectID != "" {
				resolvedProj, err = m.resolveRequiredProject(projectID)
			}
			if err != nil {
				return mobilecp.SessionSummary{}, err
			}
			if resolvedProj != "" {
				if !isManaged {
					if m.store != nil {
						if _, rwErr := m.store.RewriteMetas(func(mm map[string]any) bool {
							if mm["id"] == cid {
								if cur, _ := mm["projectId"].(string); strings.TrimSpace(cur) == "" {
									mm["projectId"] = resolvedProj
									return true
								}
							}
							return false
						}); rwErr != nil {
							return mobilecp.SessionSummary{}, rwErr
						}
					}
				} else {
					if bindErr := m.runtimes.BindProjectIfUnset(cid, resolvedProj); bindErr != nil {
						return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, bindErr.Error())
					}
				}
			}
		}
		if !isManaged {
			if err := m.runtimes.AdoptWithOptions(cid, target, true, mainchat.SwitchOptions{}); err != nil {
				if errors.Is(err, convstore.ErrMigrationBlocked) {
					return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, "该历史会话包含旧版特殊记录，请先在电脑端发一条消息或新建会话")
				}
				return mobilecp.SessionSummary{}, err
			}
		} else {
			st, err := m.runtimeState(cid)
			if err != nil {
				return mobilecp.SessionSummary{}, err
			}
			if isAutoAbandonable(st) {
				gen := st.Generation
				if resErr := m.runtimes.Resolve(cid, "abandon", true, &gen); resErr == nil {
					if nextSt, stErr := m.runtimeState(cid); stErr == nil {
						st = nextSt
					}
				}
			}
			if st.Phase == cr.PhaseRunning || st.Phase == cr.PhasePreparing || st.Phase == cr.PhaseCanceling || len(st.Approvals) > 0 {
				return mobilecp.SessionSummary{}, runtimeBusyErr("会话正在运行或等待审批，完成后再切换底座")
			}
			if st.Backend != target {
				gen := st.Generation
				if _, swErr := m.runtimes.Switch(ctx, cid, mainchat.SwitchOptions{
					Backend:            target,
					Confirm:            true,
					ConfirmUnsafe:      true,
					ExpectedGeneration: &gen,
				}); swErr != nil {
					return mobilecp.SessionSummary{}, swErr
				}
			}
		}
		m.notifyConvChanged(cid)
		sum := mobilecp.SessionSummary{
			ID:        sessionID,
			Kind:      mobilecp.KindConversation,
			Title:     conversationTitle(meta, preview),
			Status:    mobilecp.StatusIdle,
			Backend:   target,
			UpdatedAt: meta.UpdatedAt,
		}
		if rt, err := m.runtimeState(cid); err == nil {
			sum.Status = runtimeStatus(rt)
			sum.PendingApprovals = convPendingApprovalCount(rt)
			if rt.Backend != "" {
				sum.Backend = rt.Backend
			}
		}
		return sum, nil
	}
	if strings.HasPrefix(sessionID, mobilecpTabPrefix) {
		tid := sessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		target := strings.TrimSpace(backend)
		if target == "" || strings.EqualFold(target, "nomi") || strings.EqualFold(target, "api") {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "独立 CLI 标签不支持切回内置对话，请新建会话")
		}
		choice, found := findChoice(m.runtimes.Choices(""), target)
		if !found {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+target)
		}
		if !choice.Available && choice.Status != "no-project" {
			msg := choice.Detail
			if msg == "" {
				msg = "该底座当前不可用，请先在电脑端完成配置"
			}
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
		}
		var exists bool
		var updated *util.Obj
		if err := callOrchSafe(func() {
			exists = orch.HasTab(tid)
			if !exists {
				return
			}
			if projectID != "" {
				if _, pErr := m.resolveRequiredProject(projectID); pErr != nil {
					panic(pErr)
				}
				orch.SetTabProject(tid, projectID, true)
			}
			updated = orch.SetTabBackend(tid, target)
		}); err != nil {
			var pe *mobilecp.Error
			if errors.As(err, &pe) {
				return mobilecp.SessionSummary{}, pe
			}
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
		}
		if !exists {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		sum := mobilecp.SessionSummary{
			ID:      sessionID,
			Kind:    mobilecp.KindAgentTab,
			Status:  mobilecp.StatusIdle,
			Backend: target,
		}
		if updated != nil {
			sum.Title = util.Str(updated.Get("title"))
			sum.Status = tabStatus(updated, orch)
			if b := util.Str(updated.Get("backend")); b != "" {
				sum.Backend = b
			}
			if ua, ok := util.Num(updated.Get("updatedAt")); ok {
				sum.UpdatedAt = int64(ua)
			}
			sum.PendingApprovals = orch.PendingPermissions(tid)
		}
		return sum, nil
	}
	return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
}

// CreateSession：在电脑端新建一个托管会话并绑定指定底座与项目。
func (m *mobilecpSessionSource) CreateSession(ctx context.Context, backend, projectID, title string) (mobilecp.SessionSummary, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if m.store == nil || m.runtimes == nil {
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端会话存储或运行时未就绪")
	}
	target := normalizeRequestedBackend(backend)
	choice, found := findChoice(m.runtimes.Choices(""), target)
	if !found {
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+target)
	}
	if !choice.Available {
		msg := choice.Detail
		if msg == "" {
			msg = "该底座当前不可用，请先在电脑端完成配置"
		}
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
	}
	resolvedProj := ""
	if choice.RequiresProject {
		var err error
		resolvedProj, err = m.resolveRequiredProject(projectID)
		if err != nil {
			return mobilecp.SessionSummary{}, err
		}
	} else if strings.TrimSpace(projectID) != "" {
		var err error
		resolvedProj, err = m.resolveRequiredProject(projectID)
		if err != nil {
			return mobilecp.SessionSummary{}, err
		}
	}
	now := time.Now().UnixMilli()
	cid := newPhoneConvID(now)
	metaMap := map[string]any{
		"id":        cid,
		"backend":   "nomi",
		"createdAt": now,
		"updatedAt": now,
	}
	if title != "" {
		metaMap["name"] = title
	}
	if resolvedProj != "" {
		metaMap["projectId"] = resolvedProj
	}
	metaBytes, err := json.Marshal(metaMap)
	if err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if _, err := m.store.Put(metaBytes, []json.RawMessage{}, nil); err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if err := m.runtimes.AdoptWithOptions(cid, target, true, mainchat.SwitchOptions{}); err != nil {
		_ = m.store.Delete(cid)
		return mobilecp.SessionSummary{}, err
	}
	m.notifyConvChanged(cid)
	meta := convMetaInfo{ID: cid, Name: title, Backend: target, UpdatedAt: now, ProjectID: resolvedProj}
	return mobilecp.SessionSummary{
		ID:        mobilecpConvPrefix + cid,
		Kind:      mobilecp.KindConversation,
		Title:     conversationTitle(meta, ""),
		Status:    mobilecp.StatusIdle,
		Backend:   target,
		UpdatedAt: now,
	}, nil
}

func findChoice(choices []mainchat.RuntimeChoice, id string) (mainchat.RuntimeChoice, bool) {
	for _, c := range choices {
		if c.ID == id {
			return c, true
		}
	}
	return mainchat.RuntimeChoice{}, false
}

func newPhoneConvID(now int64) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "conv_" + strconv.FormatInt(now, 10) + "_" + hex.EncodeToString(b[:])
}

// ---- 实时事件 ----

// runtimeChanged：主会话运行时的变化（开始 / 结束 / 批准卡 / 标题）。同一条会话的事件合并成 50ms 一拍。
