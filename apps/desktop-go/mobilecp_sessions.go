package main

// mobilecp_sessions.go：手机控制面（internal/core/mobilecp）的会话适配器。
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
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mobilecp"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/util"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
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

// mainchatRegistryView：只包适配器用到的主会话运行时方法（*mainchat.Registry 直接满足，测试可以换掉）。
type mainchatRegistryView interface {
	State(id string) (cr.SessionState, error)
	Send(ctx context.Context, id string, request cr.Request, expected uint64) (cr.AttemptToken, error)
	Cancel(ctx context.Context, id string) (cr.CancelResult, error)
	CancelTurn(ctx context.Context, id, turn string, before uint64) (cr.CancelResult, error)
	Approve(ctx context.Context, id string, token cr.AttemptToken, approval string, allow bool) error
}

// mobilecpSessionSource：手机控制面的会话适配器（对话 + CLI 标签）。
type mobilecpSessionSource struct {
	store    *convstore.Store
	runtimes mainchatRegistryView
	// harness 由 jsrt.Call 包一层取：编排器只由 jsrt 单线程碰
	harness func() *harness.Orchestrator
	// onEvent：门面的 SourceEvent（main 里在 mobilecp.New 之后接成 phoneCtl.SourceEvent）
	onEvent func(toSession string, ev mobilecp.SourceEvent)

	mu sync.Mutex
	// pendingFlush：「c:<id>」→ 等着合并推送的运行时会话（同一条 50ms 一拍）
	pendingFlush map[string]bool
	// approvals：会话 id + capSep + approvalId → 推给过手机的卡片种类（解决时补一条 approvalResolved）
	approvals map[string]string
	// states：会话 id → 上次推过的状态摘要（status / title / backend 没变不重复推）
	states map[string]string
	// seen：会话 id → 已经出现在水位里的消息 / 批准卡 id（只推新的）
	seen map[string]map[string]bool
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
	}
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

// AddRuntimeListeners：订阅主会话运行时的变化（shellhandlers.InstallConversationRuntime 里留的后挂口）。
func (m *mobilecpSessionSource) AddRuntimeListeners(l *shellhandlers.RuntimeListeners) {
	if l == nil {
		return
	}
	l.AddChanged(m.runtimeChanged)
}

// wireMobilecpHarnessEvents：订阅编排器的标签事件。回调在 jsrt 线程上跑（里面只读回调带进来的值），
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

// conversations：索引里的对话（归档的不列）。
func (m *mobilecpSessionSource) conversations() []mobilecp.SessionSummary {
	if m.store == nil {
		return nil
	}
	st, err := m.store.State()
	if err != nil {
		return nil
	}
	out := make([]mobilecp.SessionSummary, 0, len(st.Conversations))
	for _, raw := range st.Conversations {
		meta := decodeMeta(raw)
		if meta.ID == "" || meta.Archived() {
			continue
		}
		sum := mobilecp.SessionSummary{ID: mobilecpConvPrefix + meta.ID, Kind: mobilecp.KindConversation,
			Title: conversationTitle(meta, st.Previews[meta.ID]), Status: mobilecp.StatusIdle,
			Backend: meta.Backend, UpdatedAt: meta.UpdatedAt}
		if rt, err := m.runtimeState(meta.ID); err == nil {
			sum.Status = runtimeStatus(rt)
			if rt.Backend != "" {
				sum.Backend = rt.Backend
			}
		}
		out = append(out, sum)
	}
	return out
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
	return jsrt.Call(func() []mobilecp.SessionSummary {
		obj := orch.ListTabs()
		if obj == nil {
			return nil
		}
		items, _ := obj.Get("tabs").([]any)
		out := make([]mobilecp.SessionSummary, 0, len(items))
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
				Title: util.Str(tab.Get("title")), Status: tabStatus(tab, orch), Backend: backend, UpdatedAt: int64(updatedAt)})
		}
		return out
	})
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
	for i, r := range raw {
		h.Events = append(h.Events, convStoredMessage(cid, i, r))
	}
	// 运行时是活的（打开过 / 跑过）：状态与半截回答以它为准
	if rt, err := m.runtimeState(cid); err == nil {
		h.Session.Status = runtimeStatus(rt)
		if rt.Backend != "" {
			h.Session.Backend = rt.Backend
		}
		if rt.Partial != "" {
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
	}
	return h, nil
}

func (m *mobilecpSessionSource) tabHistory(tid string) (mobilecp.SessionHistory, error) {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	view, ok := jsrt.Call(func() (mobilecpTabView, bool) {
		if !orch.HasTab(tid) {
			return mobilecpTabView{}, false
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
		return v, true
	})
	if !ok {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	h := mobilecp.SessionHistory{
		Session:   mobilecp.SessionSummary{ID: mobilecpTabPrefix + tid, Kind: mobilecp.KindAgentTab, Title: view.title, Status: view.status, Backend: view.backend, UpdatedAt: view.updatedAt},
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
	sid := mobilecpTabPrefix + tid
	for _, p := range view.perms {
		if p.TabID == tid {
			h.Approvals = append(h.Approvals, tabApproval(p))
		}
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
//   - 对话：messageId / turnId / expectedGeneration 当场从运行时状态读（与对话窗口发送时完全相同），
//     generation 不做「自动放弃失败回合」，那些决策留在电脑上；不跑 agent 的对话按运行时自己的规则开
//     （runtimeSend 的 get() 会按需建 actor）。
//   - 标签：SendTab(userInitiated = true)，与用户在标签里按发送一样（接管 Nomi 的委派标签也走这一条）。
func (m *mobilecpSessionSource) Send(ctx context.Context, id, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		if _, _, ok := m.convMeta(cid); !ok {
			return mobilecp.ErrSessionNotFound
		}
		st, err := m.runtimeState(cid)
		if err != nil {
			return err
		}
		if st.Phase == cr.PhaseRunning || st.Phase == cr.PhasePreparing || st.Phase == cr.PhaseCanceling {
			return runtimeBusyErr("this conversation is still answering the previous turn")
		}
		if len(st.Approvals) > 0 {
			return runtimeBusyErr("this conversation is waiting for an approval")
		}
		mid := newPhoneMessageID()
		_, err = m.runtimes.Send(ctx, cid, cr.Request{MessageID: mid, TurnID: "turn_" + mid, Text: text}, st.Generation)
		return err
	case strings.HasPrefix(id, mobilecpTabPrefix):
		tid := id[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) || !jsrt.Call(func() bool { return orch.HasTab(tid) }) {
			return mobilecp.ErrSessionNotFound
		}
		_, err := jsrt.Block(jsrt.Call(func() *jsrt.Promise[*util.Obj] { return orch.SendTab(tid, text, nil, true) }))
		return err
	}
	return mobilecp.ErrSessionNotFound
}

// Cancel：停掉这一轮（同一轮只接受第一次取消）。
func (m *mobilecpSessionSource) Cancel(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		if _, _, ok := m.convMeta(cid); !ok {
			return mobilecp.ErrSessionNotFound
		}
		_, err := m.runtimes.Cancel(ctx, cid)
		return err
	case strings.HasPrefix(id, mobilecpTabPrefix):
		tid := id[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) || !jsrt.Call(func() bool { return orch.HasTab(tid) }) {
			return mobilecp.ErrSessionNotFound
		}
		jsrt.Call(func() bool { return orch.CancelTab(tid) })
		return nil
	}
	return mobilecp.ErrSessionNotFound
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
		if _, _, ok := m.convMeta(cid); !ok {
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
		tid := id[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.ErrSessionNotFound
		}
		kind, ok := jsrt.Call(func() (string, bool) {
			if !orch.HasTab(tid) {
				return "", false
			}
			for _, p := range orch.PendingPermissionList() {
				if p.TabID == tid && p.ID == approvalID {
					return p.Kind, true
				}
			}
			return "", false
		})
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if kind == "approve-plan" && allow {
			return planDesktopOnlyErr("approve the plan on the desktop")
		}
		done := jsrt.Call(func() bool {
			if kind == "approve-plan" {
				return orch.ReplyApprovePlan(tid, approvalID, "deny")
			}
			return orch.ReplyPermission(tid, approvalID, allow, "", "")
		})
		if !done {
			// 卡还在但写不回去（进程已经没了 / 这一轮已结束）：当作这张卡不在了
			return mobilecp.ErrSessionNotFound
		}
		return nil
	}
	return mobilecp.ErrSessionNotFound
}

// ---- 门面之外的窄扩展 ----

// ApprovalKind：tool | plan | none。
func (m *mobilecpSessionSource) ApprovalKind(sessionID, approvalID string) string {
	switch {
	case strings.HasPrefix(sessionID, mobilecpConvPrefix):
		cid := sessionID[len(mobilecpConvPrefix):]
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
		tid := sessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil {
			return "none"
		}
		return jsrt.Call(func() string {
			for _, p := range orch.PendingPermissionList() {
				if p.TabID == tid && p.ID == approvalID {
					if p.Kind == "approve-plan" {
						return "plan"
					}
					return "tool"
				}
			}
			return "none"
		})
	}
	return "none"
}

// CancelTurn：同 conversations.runtimeCancel 带 beforeGeneration + turnId。
func (m *mobilecpSessionSource) CancelTurn(ctx context.Context, sessionID, turnID string, beforeGeneration uint64) (bool, error) {
	if !strings.HasPrefix(sessionID, mobilecpConvPrefix) || m.runtimes == nil {
		return false, nil
	}
	_, err := m.runtimes.CancelTurn(ctx, sessionID[len(mobilecpConvPrefix):], turnID, beforeGeneration)
	return err == nil, err
}

// ---- 实时事件 ----

// runtimeChanged：主会话运行时的变化（开始 / 结束 / 批准卡 / 标题）。同一条会话的事件合并成 50ms 一拍。
func (m *mobilecpSessionSource) runtimeChanged(id string) {
	sid := mobilecpConvPrefix + id
	m.mu.Lock()
	if m.pendingFlush == nil {
		m.pendingFlush = map[string]bool{}
	}
	m.pendingFlush[sid] = true
	flush := len(m.pendingFlush) == 1
	m.mu.Unlock()
	if !flush {
		return
	}
	time.AfterFunc(50*time.Millisecond, m.flushRuntime)
}

func (m *mobilecpSessionSource) flushRuntime() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.pendingFlush))
	for sid := range m.pendingFlush {
		ids = append(ids, sid)
		delete(m.pendingFlush, sid)
	}
	m.mu.Unlock()
	for _, sid := range ids {
		m.emitConvSnapshot(sid)
	}
}

// emitConvSnapshot：拿一次运行时状态，补齐 status / 新消息 / 半截回答 / 批准卡。
// 消息按会话记一份「已经推过的 id」，只推新的（与手机侧的 history 去重）。
func (m *mobilecpSessionSource) emitConvSnapshot(sid string) {
	cid := sid[len(mobilecpConvPrefix):]
	st, err := m.runtimeState(cid)
	if err != nil {
		return
	}
	meta, preview, _ := m.convMeta(cid)
	m.emitSummary(sid, mobilecp.SessionSummary{Kind: mobilecp.KindConversation, Title: conversationTitle(meta, preview),
		Status: runtimeStatus(st), Backend: st.Backend, UpdatedAt: meta.UpdatedAt})
	// 新消息：只比 id，不重新读整份文件（运行时每 50ms 才来一次）
	if m.store != nil {
		if raw, err := m.store.Messages(cid, mobilecpHistoryLimit); err == nil {
			var fresh []mobilecp.HistoryMessage
			m.mu.Lock()
			seen := m.seen[sid]
			first := len(seen) == 0
			if first {
				// 第一次：已有的消息都算推过（手机那边的 history 里已经有它们）
				seen = make(map[string]bool, len(raw))
				m.seen[sid] = seen
			}
			for i, r := range raw {
				mid := convMessageID(cid, r, i)
				if first || seen[mid] {
					seen[mid] = true
					continue
				}
				seen[mid] = true
				msg := convStoredMessage(cid, i, r)
				msg.ID = mid
				fresh = append(fresh, msg)
			}
			m.mu.Unlock()
			for _, msg := range fresh {
				m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventMessage, Message: msg})
			}
		}
	}
	if st.Partial != "" {
		m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventMessage,
			Message: mobilecp.HistoryMessage{ID: partialMessageID(cid), Role: "assistant", Text: clipRunes(st.Partial, mobilecpTextLimit), Timestamp: time.Now().UnixMilli(), Partial: true}})
	}
	details := map[string]cr.ApprovalInfo{}
	for _, a := range st.ApprovalDetails {
		details[a.ID] = a
	}
	live := map[string]bool{}
	var fresh []mobilecp.PendingApproval
	var gone []string
	m.mu.Lock()
	if m.approvals == nil {
		m.approvals = map[string]string{}
	}
	for _, aid := range st.Approvals {
		live[aid] = true
		k := sid + capSep + aid
		if m.approvals[k] == "" {
			app := convApproval(aid, details[aid])
			m.approvals[k] = app.Kind
			fresh = append(fresh, app)
		}
	}
	// 之前推过的卡不在列表里了：解决掉了（谁点的都是 allow；超时 / 拒绝按 expired 报，手机只收起）
	for k := range m.approvals {
		sp, aid, ok := strings.Cut(k, capSep)
		if ok && sp == sid && !live[aid] {
			gone = append(gone, aid)
			delete(m.approvals, k)
		}
	}
	m.mu.Unlock()
	for _, app := range fresh {
		m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventApproval, Approval: app})
	}
	for _, aid := range gone {
		m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventApprovalDone, Approval: mobilecp.PendingApproval{ID: aid}, Decision: "allow"})
	}
}

// harnessEvent：编排器的事件（见 wireMobilecpHarnessEvents）。
//   - "event"：标签里的流式文本 / 工具调用 / 权限卡；
//   - "tabs"：标签状态（在跑 / 空闲 / 出错）；
//   - "tab-finished"：一轮结束：补最后一条完整消息，出错时推 session.error。
//
// 回调在 jsrt 线程上跑，这里只读回调带进来的值（不再进 jsrt），推给门面是内存操作。
func (m *mobilecpSessionSource) harnessEvent(name string, v any) {
	switch name {
	case "event":
		ev, _ := v.(*util.Obj)
		if ev == nil {
			return
		}
		tabID := util.Str(ev.Get("tabId"))
		inner, _ := ev.Get("event").(*util.Obj)
		if inner == nil || !mobilecpTabIDOK(tabID) {
			return
		}
		sid := mobilecpTabPrefix + tabID
		switch util.Str(inner.Get("type")) {
		case "permission":
			kind := util.Str(inner.Get("kind"))
			if kind == "" {
				kind = "tool"
			}
			p := mobilecp.PendingApproval{ID: util.Str(inner.Get("id")), Kind: kind,
				Summary: util.Str(inner.Get("summary")), Tool: util.Str(inner.Get("toolName"))}
			if p.ID == "" {
				return
			}
			m.mu.Lock()
			if m.approvals == nil {
				m.approvals = map[string]string{}
			}
			k := sid + capSep + p.ID
			known := m.approvals[k] != ""
			m.approvals[k] = p.Kind
			m.mu.Unlock()
			if !known {
				m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventApproval, Approval: p})
			}
		case "permission-resolved":
			aid := util.Str(inner.Get("id"))
			if aid == "" {
				return
			}
			m.mu.Lock()
			known := false
			if _, ok := m.approvals[sid+capSep+aid]; ok {
				delete(m.approvals, sid+capSep+aid)
				known = true
			}
			m.mu.Unlock()
			if !known {
				return // 这张卡没推给过手机（或被用户点掉时略过）：不凭空补一条
			}
			dec := "allow"
			switch util.Str(inner.Get("reason")) {
			case "denied", "deny", "timeout":
				dec = "expired"
			}
			m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventApprovalDone, Approval: mobilecp.PendingApproval{ID: aid}, Decision: dec})
		}
	case "tabs":
		obj, _ := v.(*util.Obj)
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
			updatedAt, _ := util.Num(tab.Get("updatedAt"))
			status := mobilecp.StatusIdle
			switch util.Str(tab.Get("status")) {
			case "running", "queued":
				status = mobilecp.StatusRunning
			case "error":
				status = mobilecp.StatusError
			default:
				if util.Truthy(tab.Get("lastError")) {
					status = mobilecp.StatusError
				}
			}
			// PendingPermissions 只在 jsrt 线程上用：这个回调本身就在 jsrt 线程上
			if n := m.pendingPermissions(tid); n > 0 {
				status = mobilecp.StatusWaitingApproval
			}
			m.emitSummary(mobilecpTabPrefix+tid, mobilecp.SessionSummary{Kind: mobilecp.KindAgentTab, Title: util.Str(tab.Get("title")),
				Status: status, Backend: backend, UpdatedAt: int64(updatedAt)})
		}
	case "tab-finished":
		fin, ok := v.(harness.TabFinished)
		if !ok || !mobilecpTabIDOK(fin.TabID) {
			return
		}
		sid := mobilecpTabPrefix + fin.TabID
		// 一轮结束：按 transcript（没变化的话）补最后一条完整消息；只推没推过的 id
		orch := m.orchestrator()
		if orch != nil {
			msgs := jsrt.Call(func() []*util.Obj { return orch.TabMessages(fin.TabID) })
			if n := len(msgs); n > 0 {
				msg := tabMessage(msgs[n-1])
				m.mu.Lock()
				seen := m.seen[sid]
				if seen == nil {
					seen = map[string]bool{}
					m.seen[sid] = seen
				}
				fresh := !seen["msg:"+msg.ID]
				seen["msg:"+msg.ID] = true
				m.mu.Unlock()
				if fresh {
					m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventMessage, Message: msg})
				}
			}
		}
		if !fin.Ok && fin.Error != nil && *fin.Error != "" {
			m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventError, ErrorText: *fin.Error})
		}
	}
}

// pendingPermissions：某个标签还在等的权限请求数（只在 jsrt 线程上调用）。
func (m *mobilecpSessionSource) pendingPermissions(tid string) int {
	orch := m.orchestrator()
	if orch == nil {
		return 0
	}
	return jsrt.Call(func() int { return orch.PendingPermissions(tid) })
}

// emitSummary：状态 / 标题变了才推（同一状态不重复占水位）。
func (m *mobilecpSessionSource) emitSummary(sid string, sum mobilecp.SessionSummary) {
	sum.ID = sid
	key := sum.Status + "\x1f" + sum.Title + "\x1f" + sum.Backend
	m.mu.Lock()
	if m.states == nil {
		m.states = map[string]string{}
	}
	prev, ok := m.states[sid]
	m.states[sid] = key
	m.mu.Unlock()
	if ok && prev == key {
		return
	}
	m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventUpdate, Summary: sum})
}

// emit：门面的出口（只在 main 里接一次 phoneCtl.SourceEvent）。
func (m *mobilecpSessionSource) emit(sid string, ev mobilecp.SourceEvent) {
	ev.SessionID = sid
	if m.onEvent != nil {
		m.onEvent(sid, ev)
	}
}

// ---- 错误 ----

// runtimeBusyErr：运行时正在忙（在回答上一轮 / 等批准）。门面的会话方法只认这几种错误：
// 自己的错误码（*mobilecp.Error）、ErrSessionNotFound，以及契约的 *contract.Error（mapSourceErr 按码映射）。
// 这里用的是门面已有的码，不另发明协议码：RUNTIME_BUSY → FORBIDDEN。
func runtimeBusyErr(msg string) error { return mobilecp.NewError(mobilecp.CodeForbidden, msg) }

// planDesktopOnlyErr：批准计划 / 恢复提示只能去电脑上处理。BAD_INPUT（手机给了这边永远不会接受的答案）。
// 误用 FORBIDDEN，与 RUNTIME_BUSY（现在不行）区分开。
func planDesktopOnlyErr(msg string) error { return mobilecp.NewError(mobilecp.CodeBadInput, msg) }

// ---- 小工具 ----

func (m *mobilecpSessionSource) orchestrator() *harness.Orchestrator {
	if m.harness == nil {
		return nil
	}
	return m.harness()
}

func mobilecpTabIDOK(id string) bool {
	if id == "" || id == harness.MainTabID || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

type convMetaInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Backend    string `json:"backend"`
	UpdatedAt  int64  `json:"updatedAt"`
	ArchivedAt *int64 `json:"archivedAt"`
}

// Archived：归档与否（视图的 ChatSession.archivedAt 为空 = 没归档）。
func (c convMetaInfo) Archived() bool { return c.ArchivedAt != nil }

func decodeMeta(raw json.RawMessage) convMetaInfo {
	var out convMetaInfo
	_ = json.Unmarshal(raw, &out)
	return out
}

// conversationTitle：会话名；还没起名的用预览（第一条用户消息的前 300 字，与侧栏一致）；
// 都没有时给一个通用标题——不写死角色名（AGENTS.md 的角色名规则）。
func conversationTitle(meta convMetaInfo, preview string) string {
	if n := strings.TrimSpace(meta.Name); n != "" {
		return clipRunes(n, 200)
	}
	if p := strings.TrimSpace(preview); p != "" {
		return clipRunes(strings.Join(strings.Fields(p), " "), 120)
	}
	return mobilecpDefaultTitle
}

// convMessageID：jsonl 里的一行没有 id（视图的 ChatMessage 有的带、旧的不带）：
// 带 id 用 id，否则「会话 + 角色 + 时间」——同一个会话里稳定，同一条消息只推一次。
func convMessageID(cid string, raw json.RawMessage, _ int) string {
	var m struct {
		ID        string  `json:"id"`
		Role      string  `json:"role"`
		Timestamp float64 `json:"timestamp"`
	}
	_ = json.Unmarshal(raw, &m)
	if m.ID != "" {
		return m.ID
	}
	return cid + "-" + m.Role + "-" + strconv.FormatFloat(m.Timestamp, 'f', -1, 64)
}

// convStoredMessage：conversations.messages 里的一行（视图的 ChatMessage，内核不解析）→ 手机上的纯文本。
// 图片只计数（图片本身不经过手机协议）。
func convStoredMessage(cid string, idx int, raw json.RawMessage) mobilecp.HistoryMessage {
	var m struct {
		ID        string            `json:"id"`
		Role      string            `json:"role"`
		Content   json.RawMessage   `json:"content"`
		Timestamp float64           `json:"timestamp"`
		Images    []json.RawMessage `json:"images"`
	}
	_ = json.Unmarshal(raw, &m)
	text := contentText(m.Content)
	if text == "" && len(m.Images) > 0 {
		text = "[" + stritoa(len(m.Images)) + " image]"
	}
	return mobilecp.HistoryMessage{ID: convMessageID(cid, raw, idx), Role: m.Role, Text: clipRunes(text, mobilecpTextLimit),
		Timestamp: int64(m.Timestamp), Images: len(m.Images)}
}

// contentText：content 可能是字符串或内容块数组（[{type:"text",text}]）。
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" || p.Type == "" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func convApproval(id string, info cr.ApprovalInfo) mobilecp.PendingApproval {
	p := mobilecp.PendingApproval{ID: id, Kind: "tool", Tool: info.Tool}
	switch {
	case info.Summary != "":
		p.Summary = info.Summary
	case info.ArgsPreview != "":
		p.Summary = info.ArgsPreview
	case info.Tool != "":
		p.Summary = info.Tool
	}
	return p
}

func partialMessageID(cid string) string { return "partial-" + cid }

// tabMessage：标签转录里的一条（HarnessTabMessage）→ 手机上的纯文本：正文 + 工具调用 / 思考压成几行。
// 图片只计数，缩略图（data URL）不经过手机协议。
func tabMessage(m *util.Obj) mobilecp.HistoryMessage {
	if m == nil {
		return mobilecp.HistoryMessage{}
	}
	id := util.Str(m.Get("id"))
	var b strings.Builder
	b.WriteString(util.Str(m.Get("content")))
	if tr, ok := m.Get("trace").([]any); ok && len(tr) > 0 {
		b.WriteString("\n")
		for _, x := range tr {
			ev, _ := x.(*util.Obj)
			if ev == nil {
				continue
			}
			switch util.Str(ev.Get("type")) {
			case "tool":
				name := util.Str(ev.Get("name"))
				detail := util.Str(ev.Get("detail"))
				status := util.Str(ev.Get("status"))
				line := "🔧 " + name
				if detail != "" && detail != name {
					line += " " + detail
				}
				switch status {
				case "start", "running":
					line += " …"
				case "error":
					line += " ✗"
				default:
					line += " ✓"
				}
				b.WriteString("\n" + clipRunes(line, 400))
				if out := util.Str(ev.Get("output")); out != "" {
					b.WriteString("\n" + clipRunes(out, 400))
				}
			case "thinking":
				if txt := strings.TrimSpace(util.Str(ev.Get("text"))); txt != "" {
					b.WriteString("\n💭 " + clipRunes(txt, 400))
				}
			}
		}
	}
	imgs := 0
	if arr, ok := m.Get("images").([]any); ok {
		imgs = len(arr)
	}
	ts, _ := util.Num(m.Get("timestamp"))
	return mobilecp.HistoryMessage{ID: id, Role: util.Str(m.Get("role")), Text: clipRunes(b.String(), mobilecpTextLimit),
		Timestamp: int64(ts), Images: imgs}
}

func tabApproval(p harness.PendingPerm) mobilecp.PendingApproval {
	kind := p.Kind
	if kind == "" {
		kind = "tool"
	}
	if kind == "approve-plan" {
		kind = "plan"
	}
	return mobilecp.PendingApproval{ID: p.ID, Kind: kind, Summary: p.Summary, Tool: p.ToolName}
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// newPhoneMessageID：手机发的一条消息的 id（时间 + 进程内单调序号，同一毫秒也不撞）。
func newPhoneMessageID() string {
	phoneMsgSeq.Add(1)
	return "m_" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "_" + stritoa(int(phoneMsgSeq.Load()))
}

var phoneMsgSeq atomic.Uint64

func stritoa(n int) string { return strconv.Itoa(n) }

// clipRunes：按 rune 边界截断（中文按字数算）。
func clipRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

const capSep = "\x1f"

// mobilecpTabView：jsrt.Call 一次取回的标签快照（不把 *util.Obj 带出 jsrt 线程用）。
type mobilecpTabView struct {
	id, title, backend, status string
	updatedAt                  int64
	messages                   []*util.Obj
	perms                      []harness.PendingPerm
}

// 编译期检查：适配器是门面的真相源，也实现了两个窄端口。
var (
	_ mobilecp.SessionSource     = (*mobilecpSessionSource)(nil)
	_ mobilecpCancelExtensions   = (*mobilecpSessionSource)(nil)
	_ mobilecpApprovalExtensions = (*mobilecpSessionSource)(nil)
	_ mainchatRegistryView       = (*mainchat.Registry)(nil)
)
