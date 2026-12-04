package mobilecp

// sessions.go：会话门面（切片 2）。手机上的 list / history / subscribe / send / cancel / approve / reject
// 都落到宿主交进来的 SessionSource 上；电脑上的真相源（对话存储 convstore、运行时、CLI 标签转录）只有一个，
// 门面不存会话、不写文件、不转发契约过程。
//
// 门面自己的职责：
//   - 会话 id 的形状与命名空间：对话「c:<convstore id>」，CLI 标签「t:<harness tabId>」。
//     前缀同时挡住同名的对话与标签，也挡住 main 标签（它属于对话那一侧）。
//   - 水位（watermark）：每个会话一条单调递增的事件日志，手机用 after 拿到 it 之后再发生的事件。
//     水位与日志只在内存里（电脑是真相源；手机重连后重新拉 history 即可）。
//   - 审批卡：approve / reject 只把手机上那张卡片的结果转回电脑（allow true/false），
//     是不是该问、问完怎么执行都由电脑决定，这里没有第二套策略。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
)

// 会话类型：sessions.list 的 kind。
const (
	KindConversation = "conversation" // Nomi 对话（convstore / 运行时）
	KindAgentTab     = "agentTab"     // CLI 标签（harness 编排器）
)

// 粗粒度状态：手机只要知道「在跑 / 在等批准 / 出错了 / 闲着」。
const (
	StatusIdle            = "idle"
	StatusRunning         = "running"
	StatusWaitingApproval = "waitingApproval"
	StatusError           = "error"
)

// EventKind：事件帧的 event 名（serverFrame.Event；data 里的 type 字段是同一个值）。
const (
	// EventMessage：新消息 / 半截回答（data.message 是 HistoryMessage）。
	EventMessage = "session.message"
	// EventApproval：新出现一张批准卡（data.approval 是 PendingApproval）。
	EventApproval = "session.approval"
	// EventApprovalDone：某张批准卡已经有结果（data.approvalId，data.decision = allow / reject / expired）。
	EventApprovalDone = "session.approvalResolved"
	// EventUpdate：状态 / 标题变了（data 是 SessionSummary）。
	EventUpdate = "session.update"
	// EventReminder：电脑侧主动向在线手机下发的任务提醒（data = {sessionId, kind: "approval" | "turnDone"}）。
	EventReminder = "session.reminder"
	// EventError：这一轮出错（data.message）。
	EventError = "session.error"
)

// 水位日志与单帧的上限（一帧 256KB；更早的事件用 history 重新拉）。
const (
	maxLogEvents      = 500
	maxLogBytes       = 1 << 20
	maxEventBytes     = 32 << 10
	maxSendText       = 32 << 10
	maxHistoryMessage = 200
)

// SessionSummary：一个会话在列表里的样子（sessions.list 的一项，也是订阅推 update 的 data）。
type SessionSummary struct {
	ID string `json:"id"`
	// Kind：conversation（Nomi 对话）| agentTab（CLI 标签）
	Kind string `json:"kind"`
	// Title：会话标题 / 标签标题（电脑上的那一份，手机只显示）
	Title string `json:"title"`
	// Status：idle | running | waitingApproval | error
	Status string `json:"status"`
	// Backend：对话是运行时后端（api / claude / codex …），标签是 CLI（claude / codex / dsh …）；可为空
	Backend string `json:"backend,omitempty"`
	// Model / ModelLabel / Effort：当前生效的模型 ID、展示名与思考深度（可为空）
	Model      string `json:"model,omitempty"`
	ModelLabel string `json:"modelLabel,omitempty"`
	Effort     string `json:"effort,omitempty"`
	// ProjectID / ProjectName：会话关联的已授权项目（绝不含绝对路径）
	ProjectID   string `json:"projectId,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	// UpdatedAt：电脑上这一项最近变化的时间（毫秒时间戳；0 = 不知道）
	UpdatedAt int64 `json:"updatedAt,omitempty"`
	// PendingApprovals：还在等的批准卡数量
	PendingApprovals int `json:"pendingApprovals,omitempty"`
}

// HistoryMessage：history 里的一条消息。
type HistoryMessage struct {
	ID  string `json:"id,omitempty"`
	Seq int    `json:"seq,omitempty"`
	// Role：user | assistant | system | tool …
	Role string `json:"role,omitempty"`
	// Text：正文（无结构化支持时兜底展示）
	Text      string `json:"text"`
	Timestamp int64  `json:"timestamp,omitempty"`
	// Images：图片数量（向后兼容旧客户端计数）
	Images int `json:"images,omitempty"`
	// ImageItems：结构化图片附件（URL / Mime / 尺寸 / 缩略图）
	ImageItems []MessageImage `json:"imageItems,omitempty"`
	// Trace：结构化思维链 / 工具调用 / 计划 / 子代理轨迹
	Trace      []TraceItem `json:"trace,omitempty"`
	DurationMs int64       `json:"durationMs,omitempty"`
	Stopped    bool        `json:"stopped,omitempty"`
	// Partial：正在生成的这一轮（未完成时的半截回答）
	Partial bool `json:"partial,omitempty"`
}

// PendingApproval：等答案的一张批准卡。
type PendingApproval struct {
	ID string `json:"id"`
	// Kind：tool（允许 / 拒绝）| plan（批准计划）
	Kind            string           `json:"kind"`
	Summary         string           `json:"summary,omitempty"`
	Tool            string           `json:"toolName,omitempty"`
	CanApprovePlan  bool             `json:"canApprovePlan,omitempty"`
	CanAllowSession bool             `json:"canAllowSession,omitempty"`
	Options         []ApprovalOption `json:"options,omitempty"`
}

// SessionHistory：sessions.history 的结果。Events 按时间先后；Watermark 是拉完之后的水位，
// 下一次带 after=它 就只剩之后发生的事（见 sessions.subscribe 的 replay）。
type SessionHistory struct {
	Session   SessionSummary    `json:"session"`
	Events    []HistoryMessage  `json:"events"`
	Approvals []PendingApproval `json:"approvals"`
	Questions []PendingQuestion `json:"questions"`
	Watermark uint64            `json:"watermark"`
	// More：电脑上的消息比这一帧多（只给了最新的 maxHistoryMessage 条）
	More bool `json:"more,omitempty"`
}

// SubscribeResult：sessions.subscribe 的返回。
//
// 返回之后这条连接收到 event 帧：{event: "session.message" | …, data: {sessionId, seq, …}}。
// seq 单调递增：data.seq > 返回的 watermark（或 replay 里最大的 seq）的就是之后新发生的事；
// 小的已经包含在 replay 里，按 seq 去重。
type SubscribeResult struct {
	Session   SessionSummary    `json:"session"`
	Watermark uint64            `json:"watermark"`
	Approvals []PendingApproval `json:"approvals"`
	Questions []PendingQuestion `json:"questions"`
	// Replay：带 after 订阅时，after 之后、还留在日志里的事件（按 seq 升序，为空时是 []）
	Replay []map[string]any `json:"replay"`
}

// SourceEvent：真相源推上来的一件事。Type 是上面 Event* 之一。
//
// 约定（适配器负责压成这几种）：
//   - 消息要带稳定的 ID：同一轮里流式更新用同一个 ID，它在日志里占同一个位置，不重复占水位。
//   - Message.SessionID 可以空（门面按订阅的会话补上，适配器也从它自己那边筛）。
type SourceEvent struct {
	Type string
	// SessionID：适配器在推送时带上，门面用它筛到对应的会话
	SessionID string
	Message   HistoryMessage
	Approval  PendingApproval
	Question  PendingQuestion
	// Decision：EventApprovalDone 的结果：allow | reject | expired
	Decision  string
	Summary   SessionSummary
	ErrorText string
}

// SessionSource：电脑侧会话的窄接口（由宿主的适配器实现，见 apps/desktop-go/mobilecp_sessions.go）。
//
// 所有方法都可能并发调用；id 已由门面校验过（「c:」/「t:」前缀 + 字符集）。
// history / cancel / approval 返回 ErrSessionNotFound 表示电脑上已经没有这个会话（手机拿到 NOT_FOUND）。
type SessionSource interface {
	List(ctx context.Context) ([]SessionSummary, error)
	History(ctx context.Context, id string) (SessionHistory, error)
	// Send：手机发一句话。运行时需要的 expectedGeneration / messageId / turnId 由适配器当场填。
	Send(ctx context.Context, id, text string) error
	Cancel(ctx context.Context, id string) error
	// Approval：allow = true 是 approve，false 是 reject。只能回答已经列出来的那张卡。
	Approval(ctx context.Context, id, approvalID string, allow bool) error
}

// approvalExtensions：真相源可选的窄扩展：批准卡是哪种（tool 普通工具 / plan 批准计划）。
//
// 没实现的真相源不受影响：所有卡都按 tool。plan 卡在手机上只能拒绝（见 SessionSource.Approval
// 与 docs/design/mobile-control-plane.md）；这里只让宿主知道该画成什么、怎么提示。
type approvalExtensions interface {
	ApprovalKind(sessionID, approvalID string) string
}

// RuntimeOption：电脑端当前可用的底座选项。
type RuntimeOption struct {
	ID              string `json:"id"`
	Available       bool   `json:"available"`
	RequiresProject bool   `json:"requiresProject,omitempty"`
	InteractiveOnly bool   `json:"interactiveOnly,omitempty"`
	Status          string `json:"status,omitempty"`
	Detail          string `json:"detail,omitempty"`
	LockedReason    string `json:"lockedReason,omitempty"`
}

// ProjectOption：电脑端已授权的项目选项（不含绝对路径，仅显示名称与末级文件夹名）。
type ProjectOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Folder string `json:"folder,omitempty"`
}

// SessionRuntimes：当前会话（或新建会话）可用的底座与已授权项目列表。
type SessionRuntimes struct {
	SessionID  string          `json:"sessionId,omitempty"`
	Current    string          `json:"current,omitempty"`
	ProjectID  string          `json:"projectId,omitempty"`
	CanSwitch  bool            `json:"canSwitch"`
	LockReason string          `json:"lockReason,omitempty"`
	Runtimes   []RuntimeOption `json:"runtimes"`
	Projects   []ProjectOption `json:"projects"`
}

// runtimeExtensions：真相源可选的窄扩展：查询底座、切换底座与新建会话。
type runtimeExtensions interface {
	Runtimes(ctx context.Context, sessionID string) (SessionRuntimes, error)
	SwitchRuntime(ctx context.Context, sessionID, backend, projectID string) (SessionSummary, error)
	CreateSession(ctx context.Context, backend, projectID, title string) (SessionSummary, error)
}

// ErrSessionNotFound：会话（或那张批准卡）在电脑上已经不存在。
var ErrSessionNotFound = errors.New("session not found")

func nowMs() int64 { return time.Now().UnixMilli() }

// ---- 会话 id ----

const (
	convPrefix = "c:"
	tabPrefix  = "t:"
)

func convID(id string) string { return convPrefix + id }
func tabID(id string) string  { return tabPrefix + id }

// validSessionID：只认门面发出去的形状（「c:<id>」/「t:<id>」，id 是字母数字下划线横线）。
func validSessionID(id string) bool {
	var rest string
	switch {
	case strings.HasPrefix(id, convPrefix):
		rest = id[len(convPrefix):]
	case strings.HasPrefix(id, tabPrefix):
		rest = id[len(tabPrefix):]
	default:
		return false
	}
	if rest == "" || len(rest) > 128 {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// ---- 事件日志（水位） ----

type logEntry struct {
	seq  uint64
	kind string
	size int
	data any
}

// liveLog：一个会话的事件日志。seq 来自门面的计数器（全局单调），按会话回放「seq > after」。
type liveLog struct {
	mu      sync.Mutex
	entries []logEntry
	bytes   int
	subs    map[*conn]struct{}
	maxSeq  uint64
}

const maxLiveLogs = 256

// liveHub：门面的订阅表与 seq 计数器。conn 断开时由 conn.loop 收掉（unsubscribe）。
type liveHub struct {
	mu   sync.Mutex
	seq  uint64
	logs map[string]*liveLog
}

func newLiveHub() *liveHub { return &liveHub{logs: map[string]*liveLog{}} }

func (h *liveHub) log(id string) *liveLog {
	h.mu.Lock()
	defer h.mu.Unlock()
	l := h.logs[id]
	if l == nil {
		if len(h.logs) >= maxLiveLogs {
			h.pruneIdleLocked()
		}
		l = &liveLog{subs: map[*conn]struct{}{}}
		h.logs[id] = l
	}
	return l
}

func (h *liveHub) pruneIdleLocked() {
	var victim string
	var minSeq uint64
	for id, l := range h.logs {
		l.mu.Lock()
		empty := len(l.subs) == 0
		m := l.maxSeq
		l.mu.Unlock()
		if empty && (victim == "" || m < minSeq) {
			victim = id
			minSeq = m
		}
	}
	if victim != "" {
		delete(h.logs, victim)
	}
}

// append：分配下一个 seq、记进日志，再推给订阅者（锁外推，慢连接不能卡住真相源）。
func (h *liveHub) append(id, kind string, data any, size int) uint64 {
	l := h.log(id)
	h.mu.Lock()
	h.seq++
	seq := h.seq
	h.mu.Unlock()
	partialID := ""
	if kind == EventMessage {
		if hm, ok := data.(HistoryMessage); ok && hm.Partial && hm.ID != "" {
			partialID = hm.ID
		}
	}
	l.mu.Lock()
	l.maxSeq = seq
	if partialID != "" {
		// 同一条半截流式消息只占一个槽位：移除旧的再补新水位，避免高频推流冲爆 maxLogEvents
		for i := len(l.entries) - 1; i >= 0; i-- {
			e := l.entries[i]
			if e.kind == EventMessage {
				if old, ok := e.data.(HistoryMessage); ok && old.Partial && old.ID == partialID {
					l.bytes -= e.size
					l.entries = append(l.entries[:i], l.entries[i+1:]...)
					break
				}
			}
		}
	}
	l.entries = append(l.entries, logEntry{seq: seq, kind: kind, size: size, data: data})
	l.bytes += size
	for len(l.entries) > maxLogEvents || l.bytes > maxLogBytes {
		l.bytes -= l.entries[0].size
		l.entries = l.entries[1:]
	}
	subs := make([]*conn, 0, len(l.subs))
	for c := range l.subs {
		subs = append(subs, c)
	}
	l.mu.Unlock()
	for _, c := range subs {
		// 帧名 = data.type = 事件类型；data.seq 是水位（心跳式去重与补拉都靠它）
		d := withSession(id, data)
		d["type"] = kind
		d["seq"] = seq
		c.push(serverFrame{Event: kind, Data: d})
	}
	return seq
}

// after：回放 seq > mark 的事件（已经被容量丢掉的就不回放了——手机重新 history）。
func (h *liveHub) after(id string, mark uint64) []logEntry {
	l := h.log(id)
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]logEntry, 0, len(l.entries))
	for _, e := range l.entries {
		if e.seq > mark {
			out = append(out, e)
		}
	}
	return out
}

func (l *liveLog) mark() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.maxSeq
}

func (l *liveLog) addSub(c *conn) {
	l.mu.Lock()
	l.subs[c] = struct{}{}
	l.mu.Unlock()
}

func (l *liveLog) removeSub(c *conn) {
	l.mu.Lock()
	delete(l.subs, c)
	l.mu.Unlock()
}

// unsubscribe：这条连接不再订阅任何会话（断开时调用）。
func (h *liveHub) unsubscribe(c *conn) {
	h.mu.Lock()
	all := make([]*liveLog, 0, len(h.logs))
	for _, l := range h.logs {
		all = append(all, l)
	}
	h.mu.Unlock()
	for _, l := range all {
		l.removeSub(c)
	}
}

// keepOnly：一条连接只订阅一个会话（先退掉别的）。
func (h *liveHub) keepOnly(c *conn, id string) {
	h.mu.Lock()
	all := make([]string, 0, len(h.logs))
	for k := range h.logs {
		all = append(all, k)
	}
	h.mu.Unlock()
	for _, k := range all {
		if k == id {
			continue
		}
		h.log(k).removeSub(c)
	}
}

// withSession：事件 data 里补上 sessionId（手机按会话分流）。
func withSession(id string, data any) map[string]any {
	var out map[string]any
	switch v := data.(type) {
	case map[string]any:
		out = make(map[string]any, len(v)+1)
		for k, x := range v {
			out[k] = x
		}
	case HistoryMessage:
		out = map[string]any{"message": v}
	case SessionSummary:
		s := sanitizeSummary(v)
		s.ID = id
		b, _ := json.Marshal(s)
		out = map[string]any{}
		_ = json.Unmarshal(b, &out)
	case PendingApproval:
		out = map[string]any{"approval": v}
	case PendingQuestion:
		out = map[string]any{"question": v}
	case string:
		out = map[string]any{"message": v}
	default:
		out = map[string]any{"data": v}
	}
	out["sessionId"] = id
	return out
}

// ---- 门面 ----

// sessionFacade：Service 上会话方法的那一半。
type sessionFacade struct {
	src SessionSource
	hub *liveHub
}

// SourceApprovalKind：宿主的真相源说一张批准卡是什么（"tool" | "plan" | "none"；
// 见 sessionFacade 里的 approvalKind）。不在手机协议上，只给宿主画卡片用。
func (s *Service) SourceApprovalKind(sessionID, approvalID string) string {
	if s == nil || s.sessions == nil || s.sessions.src == nil {
		return "none"
	}
	return s.sessions.approvalKind(sessionID, approvalID)
}

// approvalKind：真相源实现了 ApprovalSource（approvalExtensions）就问它，否则一律按 tool。
func (f *sessionFacade) approvalKind(sessionID, approvalID string) string {
	if f == nil || f.src == nil {
		return "none"
	}
	if ext, ok := f.src.(approvalExtensions); ok {
		return ext.ApprovalKind(sessionID, approvalID)
	}
	return "tool"
}

// sourceEvent：把电脑上的一件事交给门面——toSession 的会话记进水位、推给订阅了它的手机。
// 其它会话上的事直接丢掉（一条连接一个会话；不在订阅列表里的不占水位）。
// 会话不存在 / 门面没有真相源时什么也不做（入口见 Service.SourceEvent）。
func (f *sessionFacade) sourceEvent(toSession string, ev SourceEvent) {
	if f == nil || f.hub == nil || !validSessionID(toSession) {
		return
	}
	var kind string
	var data any
	var size int
	switch ev.Type {
	case EventMessage:
		msg := sanitizeMessage(ev.Message)
		kind = EventMessage
		data = msg
		size = estimateMessageSize(msg)
	case EventApproval:
		ap := sanitizeApproval(ev.Approval)
		kind = EventApproval
		data = ap
		size = len(ap.Summary) + 160
	case EventApprovalDone:
		decision := ev.Decision
		if decision != "reject" && decision != "expired" {
			decision = "allow"
		}
		kind = EventApprovalDone
		data = map[string]any{"approvalId": ev.Approval.ID, "decision": decision}
		size = 96
	case EventQuestion:
		q := sanitizeQuestion(ev.Question)
		kind = EventQuestion
		data = q
		size = 512
	case EventQuestionDone:
		kind = EventQuestionDone
		data = map[string]any{"questionId": clipText(ev.Question.ID, 128)}
		size = 96
	case EventUpdate:
		kind = EventUpdate
		data = ev.Summary
		size = 512
	case EventError:
		kind = EventError
		data = clipText(ev.ErrorText, 2048)
		size = len(ev.ErrorText) + 64
	default:
		return
	}
	f.hub.append(toSession, kind, data, size)
}

func (s *Service) source() (SessionSource, error) {
	if s.sessions == nil || s.sessions.src == nil {
		return nil, errCode(CodeUnavailable, "sessions: desktop session source is not wired")
	}
	return s.sessions.src, nil
}

// mapSourceErr：真相源的错误 → 协议错误码（只暴露「不存在」与粗粒度原因，不透传内部细节）。
func mapSourceErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrSessionNotFound) {
		return errCode(CodeNotFound, "session not found")
	}
	// 真相源用门面自己的码报的错：原样回去（适配器只在这几种码里选）
	var pe *Error
	if errors.As(err, &pe) {
		switch pe.Code {
		case CodeBadInput, CodeForbidden, CodeNotFound, CodeUnavailable:
			return errCode(pe.Code, pe.Message)
		}
		return errCode(CodeInternal, pe.Message)
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		switch ce.Code {
		case "NOT_FOUND", "CONVERSATION_NOT_FOUND":
			return errCode(CodeNotFound, "session not found")
		case "BAD_INPUT", "RUNTIME_REQUEST_TOO_LARGE":
			return errCode(CodeBadInput, ce.Message)
		case "RUNTIME_BUSY", "RUNTIME_STALE", "RUNTIME_UNRESOLVED":
			return errCode(CodeForbidden, ce.Message)
		case "UNAVAILABLE", "RUNTIME_UNAVAILABLE":
			return errCode(CodeUnavailable, "the desktop cannot run this session right now")
		}
		return errCode(CodeInternal, ce.Message)
	}
	return errCode(CodeInternal, "session operation failed")
}

// ---- 入参 ----

type sessionIDParams struct {
	SessionID string `json:"sessionId"`
}

type sessionHistoryParams struct {
	SessionID string `json:"sessionId"`
	// After：上一次拿到的水位（会话事件 seq）。0 / 不传 = 从头拉
	After     uint64 `json:"after"`
	BeforeSeq *int   `json:"beforeSeq,omitempty"`
	BeforeID  string `json:"beforeId,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type sessionSubscribeParams struct {
	SessionID string `json:"sessionId"`
	// After：有则把 after 之后、还没推过的事件放进 replay 一起回来（不重复占水位）
	After *uint64 `json:"after"`
}

type sessionSendParams struct {
	SessionID string            `json:"sessionId"`
	Text      string            `json:"text"`
	Images    []json.RawMessage `json:"images"`
}

type sessionApprovalParams struct {
	SessionID  string `json:"sessionId"`
	ApprovalID string `json:"approvalId"`
	OptionID   string `json:"optionId,omitempty"`
	Choice     string `json:"choice,omitempty"`
	Feedback   string `json:"feedback,omitempty"`
}

type sessionRuntimesParams struct {
	SessionID string `json:"sessionId"`
}

type sessionSwitchRuntimeParams struct {
	SessionID string `json:"sessionId"`
	Backend   string `json:"backend"`
	ProjectID string `json:"projectId"`
}

type sessionCreateParams struct {
	Backend   string `json:"backend"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
}

func decodeParams(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return errCode(CodeBadInput, "params are required")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errCode(CodeBadInput, "bad params")
	}
	return nil
}

// requireSessionID：没给 = BAD_INPUT；形状不对 = NOT_FOUND（和「电脑上没有这个会话」一样，不泄露命名规则）。
func requireSessionID(id string) error {
	if id == "" {
		return errCode(CodeBadInput, "sessionId is required")
	}
	if !validSessionID(id) {
		return errCode(CodeNotFound, "unknown session")
	}
	return nil
}

func sanitizeSummary(it SessionSummary) SessionSummary {
	if it.Kind != KindAgentTab {
		it.Kind = KindConversation
	}
	switch it.Status {
	case StatusRunning, StatusWaitingApproval, StatusError:
	default:
		it.Status = StatusIdle
	}
	it.Title = clipText(it.Title, 200)
	it.Backend = clipText(it.Backend, 40)
	it.Model = clipText(it.Model, 160)
	it.ModelLabel = clipText(it.ModelLabel, 160)
	it.Effort = clipText(it.Effort, 32)
	it.ProjectID = clipText(it.ProjectID, 128)
	it.ProjectName = clipText(it.ProjectName, 120)
	return it
}

// ---- 方法 ----

func (s *Service) doList(ctx context.Context) (any, error) {
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	all, lerr := src.List(ctx)
	if lerr != nil {
		return nil, mapSourceErr(lerr)
	}
	out := make([]SessionSummary, 0, len(all))
	for _, it := range all {
		if !validSessionID(it.ID) {
			continue // 门面发不出去的 id 不列（手机也调不了它）
		}
		out = append(out, sanitizeSummary(it))
	}
	return map[string]any{"sessions": out}, nil
}

func (s *Service) doHistory(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionHistoryParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	// 先读水位再拉历史：窗口期内的新事件由后续订阅按 seq > Watermark 补回，不漏事件
	wm := s.sessions.hub.log(in.SessionID).mark()
	var h SessionHistory
	wantPage := in.BeforeSeq != nil || in.BeforeID != "" || in.Limit > 0
	if wantPage {
		if in.BeforeSeq != nil && *in.BeforeSeq < 0 {
			return nil, errCode(CodeBadInput, "beforeSeq is invalid")
		}
		limit := in.Limit
		if limit <= 0 || limit > maxHistoryMessage {
			limit = maxHistoryMessage
		}
		if ext, ok := src.(historyPaginationExtensions); ok {
			h, err = ext.HistoryPage(ctx, in.SessionID, in.BeforeSeq, strings.TrimSpace(in.BeforeID), limit)
		} else {
			h, err = src.History(ctx, in.SessionID)
		}
	} else {
		h, err = src.History(ctx, in.SessionID)
	}
	if err != nil {
		return nil, mapSourceErr(err)
	}
	out := SessionHistory{
		Session:   sanitizeSummary(h.Session),
		Approvals: sanitizeApprovals(h.Approvals),
		Questions: sanitizeQuestions(h.Questions),
		More:      h.More,
	}
	out.Session.ID = in.SessionID
	limit := maxHistoryMessage
	if in.Limit > 0 && in.Limit < limit {
		limit = in.Limit
	}
	if n := len(h.Events); n > limit {
		out.More = true
		h.Events = h.Events[n-limit:]
	}
	out.Events = make([]HistoryMessage, 0, len(h.Events))
	for _, m := range h.Events {
		out.Events = append(out.Events, sanitizeMessage(m))
	}
	if in.After > wm {
		wm = in.After
	}
	out.Watermark = wm
	return out, nil
}

// doSubscribe：这条连接从此订阅这个会话的实时事件（一条连接同一时间只有一个会话）。
func (s *Service) doSubscribe(ctx context.Context, c *conn, raw json.RawMessage) (any, error) {
	var in sessionSubscribeParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	hub := s.sessions.hub
	log := hub.log(in.SessionID)
	// 先挂订阅并记录当前水位再取历史：中间来的事件最多重复，不会丢（手机按 seq 去重）
	log.addSub(c)
	mark := log.mark()
	h, err := src.History(ctx, in.SessionID)
	if err != nil {
		log.removeSub(c)
		return nil, mapSourceErr(err)
	}
	hub.keepOnly(c, in.SessionID)
	c.subscribe(in.SessionID)
	approvals := sanitizeApprovals(h.Approvals)
	questions := sanitizeQuestions(h.Questions)
	sum := sanitizeSummary(h.Session)
	sum.ID = in.SessionID
	out := SubscribeResult{Session: sum, Watermark: mark, Approvals: approvals, Questions: questions, Replay: []map[string]any{}}
	if in.After != nil {
		for _, e := range hub.after(in.SessionID, *in.After) {
			out.Replay = append(out.Replay, eventData(e, in.SessionID))
		}
	}
	return out, nil
}

func eventData(e logEntry, id string) map[string]any {
	m := withSession(id, e.data)
	m["seq"] = e.seq
	m["type"] = e.kind
	return m
}

func (s *Service) doSend(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionSendParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	imgs, perr := parseSendImages(in.Images)
	if perr != nil {
		return nil, perr
	}
	text := strings.TrimSpace(in.Text)
	if text == "" && len(imgs) == 0 {
		return nil, errCode(CodeBadInput, "text or images is required")
	}
	if len(text) > maxSendText {
		return nil, errCode(CodeBadInput, "text is too long")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	if len(imgs) > 0 {
		ext, ok := src.(imageSendExtensions)
		if !ok {
			return nil, errCode(CodeBadInput, "images are not supported by this session source")
		}
		if err := ext.SendWithImages(ctx, in.SessionID, text, imgs); err != nil {
			return nil, mapSourceErr(err)
		}
		return map[string]any{"sessionId": in.SessionID, "accepted": true}, nil
	}
	if err := src.Send(ctx, in.SessionID, text); err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{"sessionId": in.SessionID, "accepted": true}, nil
}

func (s *Service) doCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionIDParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	if err := src.Cancel(ctx, in.SessionID); err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{"sessionId": in.SessionID, "cancelled": true}, nil
}

func (s *Service) doApproval(ctx context.Context, raw json.RawMessage, allow bool) (any, error) {
	var in sessionApprovalParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	if in.ApprovalID == "" || len(in.ApprovalID) > 128 {
		return nil, errCode(CodeBadInput, "approvalId is required")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	optID := strings.TrimSpace(in.OptionID)
	choice := strings.TrimSpace(in.Choice)
	feedback := clipText(strings.TrimSpace(in.Feedback), 2000)
	if choice != "" && choice != "manual" && choice != "acceptEdits" && choice != "deny" {
		return nil, errCode(CodeBadInput, "invalid approval choice")
	}
	if optID != "" || choice != "" || feedback != "" {
		if ext, ok := src.(approvalOptionsExtensions); ok {
			if err := ext.ApprovalWithOptions(ctx, in.SessionID, in.ApprovalID, ApprovalAnswer{
				Allow:    allow,
				OptionID: optID,
				Choice:   choice,
				Feedback: feedback,
			}); err != nil {
				return nil, mapSourceErr(err)
			}
		} else {
			if err := src.Approval(ctx, in.SessionID, in.ApprovalID, allow); err != nil {
				return nil, mapSourceErr(err)
			}
		}
	} else {
		if err := src.Approval(ctx, in.SessionID, in.ApprovalID, allow); err != nil {
			return nil, mapSourceErr(err)
		}
	}
	decision := "reject"
	if allow {
		decision = "allow"
	}
	return map[string]any{"sessionId": in.SessionID, "approvalId": in.ApprovalID, "decision": decision}, nil
}

func (s *Service) doRuntimes(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionRuntimesParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errCode(CodeBadInput, "bad params")
		}
	}
	if in.SessionID != "" {
		if err := requireSessionID(in.SessionID); err != nil {
			return nil, err
		}
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(runtimeExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "runtime switching is not available")
	}
	res, err := ext.Runtimes(ctx, in.SessionID)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	return sanitizeRuntimes(res), nil
}

func (s *Service) doSwitchRuntime(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionSwitchRuntimeParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	backend := strings.TrimSpace(in.Backend)
	if backend == "" || len(backend) > 64 {
		return nil, errCode(CodeBadInput, "backend is required")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(runtimeExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "runtime switching is not available")
	}
	res, err := ext.SwitchRuntime(ctx, in.SessionID, backend, strings.TrimSpace(in.ProjectID))
	if err != nil {
		return nil, mapSourceErr(err)
	}
	sum := sanitizeSummary(res)
	s.SourceEvent(sum.ID, SourceEvent{Type: EventUpdate, Summary: sum})
	return map[string]any{"session": sum}, nil
}

func (s *Service) doCreateSession(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionCreateParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errCode(CodeBadInput, "bad params")
		}
	}
	backend := strings.TrimSpace(in.Backend)
	if backend == "" {
		backend = "api"
	}
	if len(backend) > 64 {
		return nil, errCode(CodeBadInput, "backend is invalid")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(runtimeExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "session creation is not available")
	}
	title := clipText(strings.TrimSpace(in.Title), 120)
	res, err := ext.CreateSession(ctx, backend, strings.TrimSpace(in.ProjectID), title)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	sum := sanitizeSummary(res)
	s.SourceEvent(sum.ID, SourceEvent{Type: EventUpdate, Summary: sum})
	return map[string]any{"session": sum}, nil
}

func sanitizeRuntimes(in SessionRuntimes) SessionRuntimes {
	out := SessionRuntimes{
		SessionID:  clipText(in.SessionID, 128),
		Current:    clipText(in.Current, 64),
		ProjectID:  clipText(in.ProjectID, 128),
		CanSwitch:  in.CanSwitch,
		LockReason: clipText(in.LockReason, 512),
		Runtimes:   make([]RuntimeOption, 0, len(in.Runtimes)),
		Projects:   make([]ProjectOption, 0, len(in.Projects)),
	}
	for _, rt := range in.Runtimes {
		out.Runtimes = append(out.Runtimes, RuntimeOption{
			ID:              clipText(rt.ID, 64),
			Available:       rt.Available,
			RequiresProject: rt.RequiresProject,
			InteractiveOnly: rt.InteractiveOnly,
			Status:          clipText(rt.Status, 64),
			Detail:          clipText(rt.Detail, 512),
			LockedReason:    clipText(rt.LockedReason, 512),
		})
	}
	for _, p := range in.Projects {
		out.Projects = append(out.Projects, ProjectOption{
			ID:     clipText(p.ID, 128),
			Name:   clipText(p.Name, 120),
			Folder: clipText(p.Folder, 256),
		})
	}
	return out
}

func sanitizeMessage(m HistoryMessage) HistoryMessage {
	return HistoryMessage{
		ID:         clipText(m.ID, 128),
		Seq:        m.Seq,
		Role:       clipText(m.Role, 32),
		Text:       clipText(m.Text, maxEventBytes),
		Timestamp:  m.Timestamp,
		Images:     m.Images,
		ImageItems: sanitizeMessageImages(m.ImageItems),
		Trace:      sanitizeTraceItems(m.Trace),
		DurationMs: m.DurationMs,
		Stopped:    m.Stopped,
		Partial:    m.Partial,
	}
}

// clipText：门面只往外给有界的文本（一帧 256KB，历史更要省）。按 rune 边界截。
func clipText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
