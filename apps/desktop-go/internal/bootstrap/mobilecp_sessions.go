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
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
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
	// harness 由 编排器自带互斥，这里直接读标签表（不再经已删除的 jsrt GIL）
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
	seen     map[string]map[string]bool
	seenInit map[string]bool
	// lastPartial：对话最后一次推过的半截文本（避免每次 50ms 节拍重复推送同一文本）
	lastPartial map[string]string
	// tabPartial：CLI 标签实时流式拼出来的当前半截回答
	tabPartial map[string]string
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
			sum.PendingApprovals = convPendingApprovalCount(rt)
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
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, convstore.ErrNotFound) {
				return mobilecp.NewError(mobilecp.CodeUnavailable, "this conversation is not using the managed runtime")
			}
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
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.ErrSessionNotFound
		}
		var has bool
		if err := callOrchSafe(func() { has = orch.HasTab(tid) }); err != nil || !has {
			return mobilecp.ErrSessionNotFound
		}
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
				m.emit(id, mobilecp.SourceEvent{Type: mobilecp.EventError, ErrorText: err.Error()})
			}
		}()
		return nil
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
	return "none"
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

// ---- 实时事件 ----

// runtimeChanged：主会话运行时的变化（开始 / 结束 / 批准卡 / 标题）。同一条会话的事件合并成 50ms 一拍。
