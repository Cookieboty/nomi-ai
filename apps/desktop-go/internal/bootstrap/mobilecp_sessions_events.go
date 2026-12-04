package bootstrap

// 会话适配器的运行时事件与标签推送（与 mobilecp_sessions.go 同包）。

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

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
	meta, preview, ok := m.convMeta(cid)
	if !ok {
		return
	}
	backend := st.Backend
	if backend == "" {
		backend = meta.Backend
	}
	pid, pname := m.resolveProjectName(meta.ProjectID, meta.Cwd)
	cModel, cModelLabel, cEffort := m.summarizeConvModel(meta, &st)
	sumStatus := runtimeStatus(st)
	pendingCnt := convPendingApprovalCount(st)
	if qCount := len(m.pendingQuestionsForSession(sid)); qCount > 0 {
		pendingCnt += qCount
		sumStatus = mobilecp.StatusWaitingApproval
	}
	m.emitSummary(sid, mobilecp.SessionSummary{Kind: mobilecp.KindConversation, Title: conversationTitle(meta, preview),
		Status: sumStatus, Backend: backend, Model: cModel, ModelLabel: cModelLabel, Effort: cEffort,
		ProjectID: pid, ProjectName: pname,
		PendingApprovals: pendingCnt, UpdatedAt: meta.UpdatedAt})
	// 新消息：只比 id，不重新读整份文件（运行时每 50ms 才来一次）
	if m.store != nil {
		if raw, err := m.store.Messages(cid, mobilecpHistoryLimit); err == nil {
			var fresh []mobilecp.HistoryMessage
			m.mu.Lock()
			seen := m.seen[sid]
			first := !m.seenInit[sid]
			if first {
				// 第一次（之前没调用过 convHistory）：已有的消息都算推过
				if seen == nil {
					seen = make(map[string]bool, len(raw))
					m.seen[sid] = seen
				}
				if m.seenInit == nil {
					m.seenInit = map[string]bool{}
				}
				m.seenInit[sid] = true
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
	var emitPartialMsg *mobilecp.HistoryMessage
	m.mu.Lock()
	if m.lastPartial == nil {
		m.lastPartial = map[string]string{}
	}
	if pmsg, ok := convPartialMessage(cid, st); ok {
		fp := st.Partial + "\x1f" + traceFingerprint(pmsg.Trace)
		if m.lastPartial[sid] != fp {
			m.lastPartial[sid] = fp
			emitPartialMsg = &pmsg
		}
	} else {
		delete(m.lastPartial, sid)
	}
	m.mu.Unlock()
	if emitPartialMsg != nil {
		m.emit(sid, mobilecp.SourceEvent{Type: mobilecp.EventMessage, Message: *emitPartialMsg})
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
// 这里只读事件带进来的值，推给门面是内存操作。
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
		switch typ := util.Str(inner.Get("type")); typ {
		case "text-delta", "text", "done":
			delta := util.Str(inner.Get("text"))
			var cur string
			var changed bool
			var traces []mobilecp.TraceItem
			m.mu.Lock()
			if m.tabPartial == nil {
				m.tabPartial = map[string]string{}
			}
			prev := m.tabPartial[sid]
			switch typ {
			case "text-delta":
				cur = prev + delta
			case "text":
				cur, _ = cli.MergeAssistantText(prev, delta, nil, "segment")
			case "done":
				cur, _ = cli.MergeAssistantText(prev, delta, nil, "final")
			}
			if cur != "" && cur != prev {
				m.tabPartial[sid] = cur
				changed = true
			}
			traces = append([]mobilecp.TraceItem(nil), m.tabLiveTraces[sid]...)
			m.mu.Unlock()
			if changed {
				m.emit(sid, mobilecp.SourceEvent{
					Type: mobilecp.EventMessage,
					Message: mobilecp.HistoryMessage{
						ID:        tabPartialMessageID(tabID),
						Role:      "assistant",
						Text:      clipRunes(cur, mobilecpTextLimit),
						Trace:     traces,
						Timestamp: time.Now().UnixMilli(),
						Partial:   true,
					},
				})
			}
		case "tool", "thinking", "agent":
			var item mobilecp.TraceItem
			switch typ {
			case "tool":
				stStr := normalizeTraceStatus(util.Str(inner.Get("status")))
				name := util.Str(inner.Get("name"))
				title := util.Str(inner.Get("title"))
				detail := util.Str(inner.Get("detail"))
				if title == "" {
					title = detail
				}
				tid := util.Str(inner.Get("id"))
				if tid == "" {
					tid = name + ":" + detail
				}
				item = mobilecp.TraceItem{
					ID:     tid,
					Kind:   "tool",
					Name:   name,
					Title:  clipRunes(title, 200),
					Detail: clipRunes(detail, 800),
					Input:  clipRunes(anyToString(inner.Get("input")), 2000),
					Output: clipRunes(anyToString(inner.Get("output")), 3200),
					Status: stStr,
					At:     time.Now().UnixMilli(),
				}
			case "thinking":
				txt := strings.TrimSpace(util.Str(inner.Get("text")))
				if txt == "" {
					return
				}
				item = mobilecp.TraceItem{
					ID:     "live-thinking",
					Kind:   "thinking",
					Detail: clipRunes(txt, 2400),
					Status: "running",
					At:     time.Now().UnixMilli(),
				}
			case "agent":
				op := util.Str(inner.Get("op"))
				stStr := "running"
				if op == "stop" {
					stStr = "done"
				}
				item = mobilecp.TraceItem{
					ID:     util.Str(inner.Get("id")),
					Kind:   "agent",
					Name:   util.Str(inner.Get("label")),
					Title:  op,
					Status: stStr,
					At:     time.Now().UnixMilli(),
				}
			}
			m.upsertTabLiveTrace(sid, item)
			m.mu.Lock()
			cur := m.tabPartial[sid]
			traces := append([]mobilecp.TraceItem(nil), m.tabLiveTraces[sid]...)
			m.mu.Unlock()
			m.emit(sid, mobilecp.SourceEvent{
				Type: mobilecp.EventMessage,
				Message: mobilecp.HistoryMessage{
					ID:        tabPartialMessageID(tabID),
					Role:      "assistant",
					Text:      clipRunes(cur, mobilecpTextLimit),
					Trace:     traces,
					Timestamp: time.Now().UnixMilli(),
					Partial:   true,
				},
			})
		case "permission":
			rawKind := util.Str(inner.Get("kind"))
			if rawKind == "" {
				rawKind = "tool"
			}
			kind := rawKind
			if kind == "approve-plan" {
				kind = "plan"
			}
			aid := util.Str(inner.Get("id"))
			toolName := util.Str(inner.Get("toolName"))
			if aid == "" {
				return
			}
			// 若用户在手机端已选择过「本会话允许同类普通工具」，直接自动放行
			if kind == "tool" && toolName != "" && m.isSessionToolGranted(sid, toolName) {
				if orch := m.orchestrator(); orch != nil {
					_ = callOrchSafe(func() { orch.ReplyPermission(tabID, aid, true, "", "") })
					return
				}
			}
			p := mobilecp.PendingApproval{
				ID:              aid,
				Kind:            kind,
				Summary:         util.Str(inner.Get("summary")),
				Tool:            toolName,
				CanApprovePlan:  rawKind == "approve-plan",
				CanAllowSession: rawKind != "approve-plan",
			}
			if rawKind == "approve-plan" {
				p.Options = []mobilecp.ApprovalOption{
					{ID: "manual", Kind: "manual", Name: "逐项确认"},
					{ID: "acceptEdits", Kind: "acceptEdits", Name: "自动编辑"},
				}
			} else {
				p.Options = []mobilecp.ApprovalOption{
					{ID: "allow_once", Kind: "allow_once", Name: "仅本次"},
					{ID: "allow_session", Kind: "allow_always", Name: "本会话允许"},
				}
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
			// PendingPermissions 在编排器自己的锁里读
			tabSID := mobilecpTabPrefix + tid
			pending := m.pendingPermissions(tid)
			if qCount := len(m.pendingQuestionsForSession(tabSID)); qCount > 0 {
				pending += qCount
				status = mobilecp.StatusWaitingApproval
			} else if pending > 0 {
				status = mobilecp.StatusWaitingApproval
			}
			pid, pname := m.resolveProjectName(util.Str(tab.Get("projectId")), util.Str(tab.Get("cwd")))
			tModel, tModelLabel, tEffort := m.summarizeTabModel(tab)
			m.emitSummary(tabSID, mobilecp.SessionSummary{Kind: mobilecp.KindAgentTab, Title: util.Str(tab.Get("title")),
				Status: status, Backend: backend, Model: tModel, ModelLabel: tModelLabel, Effort: tEffort,
				ProjectID: pid, ProjectName: pname,
				PendingApprovals: pending, UpdatedAt: int64(updatedAt)})
		}
	case "tab-finished":
		fin, ok := v.(harness.TabFinished)
		if !ok || !mobilecpTabIDOK(fin.TabID) {
			return
		}
		sid := mobilecpTabPrefix + fin.TabID
		m.mu.Lock()
		delete(m.tabPartial, sid)
		delete(m.tabLiveTraces, sid)
		m.mu.Unlock()
		// 一轮结束：按 transcript（没变化的话）补最后一条完整消息；只推没推过的 id
		orch := m.orchestrator()
		if orch != nil {
			var msgs []*util.Obj
			_ = callOrchSafe(func() { msgs = orch.TabMessages(fin.TabID) })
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

// pendingPermissions：某个标签还在等的权限请求数。
func (m *mobilecpSessionSource) pendingPermissions(tid string) int {
	orch := m.orchestrator()
	if orch == nil {
		return 0
	}
	var n int
	_ = callOrchSafe(func() { n = orch.PendingPermissions(tid) })
	return n
}

// emitSummary：状态 / 标题 / 待批数变了才推（同一状态不重复占水位）。
func (m *mobilecpSessionSource) emitSummary(sid string, sum mobilecp.SessionSummary) {
	sum.ID = sid
	key := sum.Status + "\x1f" + sum.Title + "\x1f" + sum.Backend + "\x1f" + sum.Model + "\x1f" + sum.Effort + "\x1f" + sum.ProjectID + "\x1f" + strconv.Itoa(sum.PendingApprovals)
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

// emit：门面的出口（只在 main 里接一次 phoneCtl.SourceEvent）。若该 CLI 标签关联了侧栏镜像对话，一并推送。
func (m *mobilecpSessionSource) emit(sid string, ev mobilecp.SourceEvent) {
	ev.SessionID = sid
	if m.onEvent != nil {
		m.onEvent(sid, ev)
	}
	if strings.HasPrefix(sid, mobilecpTabPrefix) && m.onEvent != nil {
		tid := sid[len(mobilecpTabPrefix):]
		m.mu.Lock()
		cid := m.tabMirrors[tid]
		m.mu.Unlock()
		if cid != "" {
			mirrorSID := mobilecpConvPrefix + cid
			mirrorEv := ev
			mirrorEv.SessionID = mirrorSID
			if ev.Type == mobilecp.EventUpdate {
				sum := ev.Summary
				sum.ID = mirrorSID
				sum.Kind = mobilecp.KindConversation
				mirrorEv.Summary = sum
			}
			m.onEvent(mirrorSID, mirrorEv)
		}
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
	ID              string `json:"id"`
	Name            string `json:"name"`
	Backend         string `json:"backend"`
	ProjectID       string `json:"projectId"`
	TabID           string `json:"tabId"`
	CliSessionID    string `json:"cliSessionId"`
	Cwd             string `json:"cwd"`
	CliSource       string `json:"cliSource"`
	ModelOverride   string `json:"modelOverride"`
	ReasoningEffort string `json:"reasoningEffort"`
	PermissionMode  string `json:"permissionMode"`
	AccountID       string `json:"accountId"`
	UpdatedAt       int64  `json:"updatedAt"`
	ArchivedAt      *int64 `json:"archivedAt"`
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
	imgItems := extractMessageImagesFromRaw(m.Images)
	trace, durMs, stopped := extractTraceFromManagedJSON(raw)
	if text == "" && len(m.Images) > 0 {
		text = "[" + stritoa(len(m.Images)) + " image]"
	}
	return mobilecp.HistoryMessage{
		ID:         convMessageID(cid, raw, idx),
		Role:       m.Role,
		Text:       clipRunes(text, mobilecpTextLimit),
		Timestamp:  int64(m.Timestamp),
		Images:     len(m.Images),
		ImageItems: imgItems,
		Trace:      trace,
		DurationMs: durMs,
		Stopped:    stopped,
	}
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
	p := mobilecp.PendingApproval{
		ID:              id,
		Kind:            "tool",
		Tool:            info.Tool,
		CanAllowSession: true,
	}
	switch {
	case info.Summary != "":
		p.Summary = info.Summary
	case info.ArgsPreview != "":
		p.Summary = info.ArgsPreview
	case info.Tool != "":
		p.Summary = info.Tool
	}
	if len(info.Options) > 0 {
		opts := make([]mobilecp.ApprovalOption, 0, len(info.Options))
		for _, o := range info.Options {
			if o.ID == "" {
				continue
			}
			opts = append(opts, mobilecp.ApprovalOption{ID: o.ID, Kind: o.Kind, Name: o.Name})
		}
		p.Options = opts
	} else {
		p.Options = []mobilecp.ApprovalOption{
			{ID: "allow_once", Kind: "allow_once", Name: "仅本次"},
			{ID: "allow_session", Kind: "allow_always", Name: "本会话允许"},
		}
	}
	return p
}

func partialMessageID(cid string) string    { return "partial-" + cid }
func tabPartialMessageID(tid string) string { return "partial-tab-" + tid }

// tabMessage：标签转录里的一条（HarnessTabMessage）→ 结构化文本 + 轨迹 + 图片元信息。
func tabMessage(m *util.Obj) mobilecp.HistoryMessage {
	if m == nil {
		return mobilecp.HistoryMessage{}
	}
	id := util.Str(m.Get("id"))
	text := util.Str(m.Get("content"))
	var traces []mobilecp.TraceItem
	if tr, ok := m.Get("trace").([]any); ok && len(tr) > 0 {
		for _, x := range tr {
			ev, _ := x.(*util.Obj)
			if ev == nil {
				continue
			}
			typ := util.Str(ev.Get("type"))
			switch typ {
			case "tool":
				name := util.Str(ev.Get("name"))
				title := util.Str(ev.Get("title"))
				detail := util.Str(ev.Get("detail"))
				if title == "" {
					title = detail
				}
				tid := util.Str(ev.Get("id"))
				if tid == "" {
					tid = name + ":" + detail
				}
				at, _ := util.Num(ev.Get("at"))
				endAt, _ := util.Num(ev.Get("endedAt"))
				dur := int64(0)
				if endAt > at && at > 0 {
					dur = int64(endAt - at)
				}
				traces = append(traces, mobilecp.TraceItem{
					ID:         tid,
					Kind:       "tool",
					Name:       name,
					Title:      clipRunes(title, 200),
					Detail:     clipRunes(detail, 800),
					Input:      clipRunes(anyToString(ev.Get("input")), 2000),
					Output:     clipRunes(anyToString(ev.Get("output")), 3200),
					Status:     normalizeTraceStatus(util.Str(ev.Get("status"))),
					At:         int64(at),
					EndedAt:    int64(endAt),
					DurationMs: dur,
				})
			case "thinking":
				if txt := strings.TrimSpace(util.Str(ev.Get("text"))); txt != "" {
					at, _ := util.Num(ev.Get("at"))
					endAt, _ := util.Num(ev.Get("endedAt"))
					dur := int64(0)
					if endAt > at && at > 0 {
						dur = int64(endAt - at)
					}
					traces = append(traces, mobilecp.TraceItem{
						Kind:       "thinking",
						Detail:     clipRunes(txt, 2400),
						Status:     "done",
						At:         int64(at),
						EndedAt:    int64(endAt),
						DurationMs: dur,
					})
				}
			case "plan":
				md := strings.TrimSpace(util.Str(ev.Get("markdown")))
				if md != "" {
					at, _ := util.Num(ev.Get("at"))
					traces = append(traces, mobilecp.TraceItem{
						ID:     util.Str(ev.Get("planId")),
						Kind:   "plan",
						Title:  "Plan",
						Detail: clipRunes(md, 2400),
						At:     int64(at),
					})
				}
			case "agent-text", "agent-input":
				if txt := strings.TrimSpace(util.Str(ev.Get("text"))); txt != "" {
					at, _ := util.Num(ev.Get("at"))
					traces = append(traces, mobilecp.TraceItem{
						ID:     util.Str(ev.Get("parentId")),
						Kind:   "agent",
						Name:   util.Str(ev.Get("agent")),
						Title:  typ,
						Detail: clipRunes(txt, 1600),
						At:     int64(at),
					})
				}
			}
		}
	}
	imgs := 0
	var imgItems []mobilecp.MessageImage
	if arr, ok := m.Get("images").([]any); ok {
		imgs = len(arr)
		imgItems = extractMessageImagesFromTab(arr)
	}
	if text == "" && imgs > 0 {
		text = "[" + stritoa(imgs) + " image]"
	}
	ts, _ := util.Num(m.Get("timestamp"))
	durMs, _ := util.Num(m.Get("durationMs"))
	return mobilecp.HistoryMessage{
		ID:         id,
		Role:       util.Str(m.Get("role")),
		Text:       clipRunes(text, mobilecpTextLimit),
		Timestamp:  int64(ts),
		Images:     imgs,
		ImageItems: imgItems,
		Trace:      traces,
		DurationMs: int64(durMs),
		Stopped:    util.Truthy(m.Get("stopped")),
	}
}

func tabApproval(p harness.PendingPerm) mobilecp.PendingApproval {
	rawKind := p.Kind
	if rawKind == "" {
		rawKind = "tool"
	}
	kind := rawKind
	if kind == "approve-plan" {
		kind = "plan"
	}
	app := mobilecp.PendingApproval{
		ID:              p.ID,
		Kind:            kind,
		Summary:         p.Summary,
		Tool:            p.ToolName,
		CanApprovePlan:  rawKind == "approve-plan",
		CanAllowSession: rawKind != "approve-plan",
	}
	if rawKind == "approve-plan" {
		app.Options = []mobilecp.ApprovalOption{
			{ID: "manual", Kind: "manual", Name: "逐项确认"},
			{ID: "acceptEdits", Kind: "acceptEdits", Name: "自动编辑"},
		}
	} else if len(p.Options) > 0 {
		opts := make([]mobilecp.ApprovalOption, 0, len(p.Options))
		for _, o := range p.Options {
			if o.ID == "" {
				continue
			}
			opts = append(opts, mobilecp.ApprovalOption{ID: o.ID, Kind: o.Kind, Name: o.Name})
		}
		app.Options = opts
	} else {
		app.Options = []mobilecp.ApprovalOption{
			{ID: "allow_once", Kind: "allow_once", Name: "仅本次"},
			{ID: "allow_session", Kind: "allow_always", Name: "本会话允许"},
		}
	}
	return app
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

// mobilecpTabView：一次取回的标签快照。
type mobilecpTabView struct {
	id, title, backend, status string
	projectID, cwd             string
	updatedAt                  int64
	messages                   []*util.Obj
	perms                      []harness.PendingPerm
}

// 编译期检查：适配器是门面的真相源，也实现了扩展窄端口。
var (
	_ mobilecp.SessionSource     = (*mobilecpSessionSource)(nil)
	_ mobilecpCancelExtensions   = (*mobilecpSessionSource)(nil)
	_ mobilecpApprovalExtensions = (*mobilecpSessionSource)(nil)
	_ mobilecpRuntimeExtensions  = (*mobilecpSessionSource)(nil)
	_ mainchatRegistryView       = (*mainchat.Registry)(nil)
	_ mainchatApproveDetailView  = (*mainchat.Registry)(nil)
)
