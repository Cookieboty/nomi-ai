package tasks

// nomi 执行者：无界面跑一轮 Nomi 的 agent 循环（docs/features/scheduling-calendar.md）。
// 每次执行一个 goroutine；工具审批经 broker 的后台模式（WithBackground 挂在 ctx 上），需要人时阻塞在通道上
// 等 Resume 送来的回答。
//
// 对话里派给 Nomi 的（toolset: conversation）：工具用对话的工具集（去掉 ConversationExcluded），
// 在发起对话的工作区里做；工具调用期间（生图、同步等 agent）自己发心跳，不被看守判成崩溃。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	blm "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/llm"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/sidechat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/codingcli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/prompts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/connections"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ToolClassTools：工具类 → Nomi 工具名
var ToolClassTools = map[string][]string{
	"read": {"fs_list", "fs_stat", "fs_read_text", "fs_search", "fs_summarize", "kb_search", "memory_search",
		"skill_load", "skill_read_file", "time_now", "plan_update", "list_user_preferences", "get_user_preferences", "reminder_list"},
	"web":             {"http_get_readonly"},
	"knowledge_write": {},
	"memory_write":    {"memory_remember", "set_user_preferences"},
	"file_write":      {"fs_write_text", "fs_edit", "fs_mkdir", "fs_copy", "fs_move", "fs_trash", "undo_last"},
	"shell":           {"workspace_run", "code_run"},
	"delegate":        {},
}

// connTools：经连接的能力 → 工具名（授权里给了才提供）
var connTools = []struct{ cap, tool string }{
	{"github.read", "github_read"}, {"github.comment", "github_comment"}, {"github.pr.create", "github_pr_create"},
}

// AllowedTools：工具类 → 工具名；经连接的能力（docs/features/scheduling-calendar.md）授权里给了才提供：github.read → github_read，
// github.comment / github.pr.create → github_comment / github_pr_create（对外能力 L4 另由授权检查与副作用日志把关），
// 本机 MCP 工具按注册名 `<服务器>__<工具>` 只给授权里逐个列出的
func AllowedTools(classes []string, conns ...ConnectionGrant) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, ct := range connTools {
		for _, g := range conns {
			if slices.Contains(g.Capabilities, ct.cap) {
				add(ct.tool)
				break
			}
		}
	}
	for _, g := range conns {
		if server := connections.McpServerOf(g.ConnectionID); server != "" {
			for _, tool := range g.Resources {
				add(server + "__" + tool)
			}
		}
	}
	for _, c := range classes {
		for _, t := range ToolClassTools[c] {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// ConversationExcluded：派给 Nomi 的后台执行里不提供的工具：再派 Nomi、建任务、要弹窗问人的、桌面角色动作
var ConversationExcluded = []string{
	"delegate_to_nomi",
	"task_propose",
	"desktop_request_scope",
	"avatar_emotion",
	"avatar_gesture",
	"ask_user",
}

// ToolHeartbeatMs：工具调用进行中时的心跳间隔（看守超时默认 5 分钟）
const ToolHeartbeatMs = 60_000

// McpGrantsFor：派给 Nomi 的执行（高级权限）：已注册的 MCP 工具全部授权（只读的按只读跑，其它按对外动作）。
// 按执行时的工具表算，派出后新装的 MCP 服务器也能用；服务器按首次出现的顺序
func McpGrantsFor(tools []string) []ConnectionGrant {
	out := []ConnectionGrant{}
	idx := map[string]int{}
	for _, n := range tools {
		server, tool, ok := connections.SplitMcpTool(n)
		if !ok {
			continue
		}
		i, seen := idx[server]
		if !seen {
			i = len(out)
			idx[server] = i
			out = append(out, ConnectionGrant{ConnectionID: connections.McpConnectionID(server),
				Capabilities: []string{"mcp.read", "mcp.call"}, Resources: []string{}})
		}
		out[i].Resources = append(out[i].Resources, tool)
	}
	return out
}

// ToolsForTask：这次执行可用的工具名
func ToolsForTask(t Task, registered []string) []string {
	if t.Executor.Kind != "nomi" {
		return []string{}
	}
	if t.Executor.Toolset != nil && *t.Executor.Toolset == "conversation" {
		out := []string{}
		for _, n := range registered {
			if !slices.Contains(ConversationExcluded, n) {
				out = append(out, n)
			}
		}
		return out
	}
	if t.Executor.Tools == nil {
		return []string{}
	}
	return AllowedTools(*t.Executor.Tools, t.Grant.Connections...)
}

type NomiDeps struct {
	// AgentStream：client.chat.AgentStream，tools 白名单、quiet
	AgentStream func(ctx context.Context, messages []blm.ChatMessage, tools []string, extra map[string]any, emit func(blm.ChatChunk)) error
	// WithBackground：把后台执行登记到 ctx（desktop.WithBackground）；tainted = 事件触发，读过外部内容；
	// trusted = 高级权限（派给 Nomi 的执行）；
	// external = 这次执行的副作用日志（对外工具执行前写 intent、成功后写 done），可为 nil
	WithBackground func(ctx context.Context, level int, ask func(tool, summary, detail string) bool, conns []ConnectionGrant, tainted, trusted bool, external connections.ExternalJournal) context.Context
	// LiveGrant：把任务「当前」的授权接到后台登记上（运行中收窄立即生效，#232；文件夹范围 #231）。
	// 参数是本次登记的上下文（WithBackground 的返回值）与读当前授权的函数；可为空
	LiveGrant func(ctx context.Context, live func() (Grant, bool), trusted bool, extraConns func([]ConnectionGrant) []ConnectionGrant)
	// LiveTask：任务当前状态（LiveGrant 用）；可为空
	LiveTask func(taskID string) *Task
	// ExternalJournal：这次执行的副作用日志（Service.ExternalJournal）；nil = 不登记
	ExternalJournal func(taskID, attemptID string) connections.ExternalJournal
	// EventsFor：这次执行要处理的事件（事件触发时；Service.EventBatch）
	EventsFor func(taskID string, eventKey *string) []SourceEvent
	Ready     func() bool
	// ReadyFor：按模型角色检查是否就绪（未配置时回退 Ready）；role 为 "agent-tools" 或 "model:<p>/<m>"
	ReadyFor func(role string) bool
	// Route：「带工具的 Nomi」当前路由到的供应商与模型（记进执行快照）；可为空
	Route func() (providerID, model string)
	// RouteFor：按模型角色解析供应商与模型（未配置时回退 Route）
	RouteFor func(role string) (providerID, model string)
	CostOf   func(model string, input, output int64) (float64, bool)
	Trace    func(taskID, attemptID string, line map[string]any)
	Now      func() int64
	// ToolNames：Nomi 已注册的全部工具名（派给 Nomi 的执行用对话的工具集）
	ToolNames func() []string
	// Every：周期定时器（测试注入）；返回取消函数
	Every func(ms int64, fn func()) func()
	// ApprovalTimeout：无人值守时等批准的上限，超时按拒绝处理并把任务标成 approval_timeout；0 = 用默认值
	ApprovalTimeout time.Duration
	// Steer：把一条用户消息插进正在跑的工具循环（client.chat.Steer，按 reqId）；可为空 = 不支持插话
	Steer func(reqID, text string) bool
	// Live：这次执行的实时事件（正文增量、思考、工具开始 / 结束、插话），子任务侧栏按它实时刷新；可为空
	Live func(taskID, attemptID string, ev map[string]any)
	// Log：转后台带过来的原图首轮读不回来时记一条（#414）；可为空
	Log Logger
	// OnExit：这次执行的协程要退出了（运行时据此知道之后的回报都不会再来）；服务里接上 Runtime.ExecutorExited
	OnExit func(taskID string, gen int)
}

// DefaultApprovalTimeout：后台任务等人批准的默认上限（无人值守不永久卡在「等你批准」）
const DefaultApprovalTimeout = 10 * time.Minute

func defaultEvery(ms int64, fn func()) func() {
	t := time.NewTicker(time.Duration(ms) * time.Millisecond)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-t.C:
				fn()
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { t.Stop(); close(done) }) }
}

type nomiRun struct {
	cancel  context.CancelFunc
	gen     int
	ctx     AttemptContext
	seq     int
	waiting map[string]chan bool
	// reqID：这次执行的流式请求 id（插话按它找到工具循环）
	reqID string
	// live：正在写的正文与进行中的工具（侧栏中途打开时用 tasks.trace 拿到同一份快照）
	live liveBuf
}

// liveBuf：一次执行的实时快照。字段由 nomiExecutor.mu 保护。
type liveBuf struct {
	text      strings.Builder
	reasoning strings.Builder
	tools     []liveTool
}

type liveTool struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Input  string `json:"input,omitempty"`
	At     int64  `json:"at"`
	TextAt int    `json:"textAt"`
}

type nomiExecutor struct {
	d        NomiDeps
	mu       sync.Mutex
	runs     map[string]*nomiRun
	progress map[string]string
}

func NewNomiExecutor(d NomiDeps) Executor {
	if d.Now == nil {
		d.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if d.Every == nil {
		d.Every = defaultEvery
	}
	if d.ApprovalTimeout <= 0 {
		d.ApprovalTimeout = DefaultApprovalTimeout
	}
	return &nomiExecutor{d: d, runs: map[string]*nomiRun{}, progress: map[string]string{}}
}

func shortN(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

var (
	permanentRE = regexp.MustCompile(`(?i)\b(401|403)\b|unauthorized|invalid[_ -]?api[_ -]?key|authentication[_ -]?(failed|required)|auth_required|not logged in|needs sign-in|please run /login|需要登录|尚未登录|先登录|insufficient[_ -]?quota|credit balance is too low|billing|model[_ -]?not[_ -]?found|untrusted`)
	transientRE = regexp.MustCompile(`(?i)\b(408|409|425|429|5\d\d)\b|rate.?limit|overloaded|timeout|timed? ?out|too many requests|temporarily unavailable|try again|请求超时`)
	networkRE   = regexp.MustCompile(`(?i)ECONNRESET|ECONNREFUSED|ENOTFOUND|EAI_AGAIN|EPIPE|\bEOF\b|broken pipe|socket hang up|network|connection reset|connection refused|no such host|stream (disconnected|closed|ended)|incomplete chunked|reconnect|rpc connection closed`)
	cliExecRE   = regexp.MustCompile(`(?i)error_during_execution|error_max_turns|process exited|进程已退出|app-server error|(codex|claude|dsh|grok)-error|(codex|claude|dsh|grok) 出错|turn\.failed|exit code|exited with code|退出码|couldn't start an acp session|无法启动.*acp 会话|acp session ended|会话已结束|internal error|empty_result|auto mode can't check actions|自动模式在这个会话里校验不了动作|auto_mode_no_check_in_session`)
)

// ClassifyError：上游 / 网络 / CLI 执行异常归类成可重试的码；确定性的认证 / 账单错误不重试
func ClassifyError(msg string) TaskError {
	if permanentRE.MatchString(msg) {
		return TaskError{Code: "executor_failed", Message: msg}
	}
	switch {
	case transientRE.MatchString(msg):
		return TaskError{Code: "upstream_transient", Message: msg}
	case networkRE.MatchString(msg):
		return TaskError{Code: "network", Message: msg}
	case cliExecRE.MatchString(msg):
		return TaskError{Code: "executor_crashed", Message: msg}
	}
	return TaskError{Code: "executor_failed", Message: msg}
}

// EventsSection：触发这次执行的事件：外部内容，只当数据；最多 6000 字（prompts/text/task-events.md）
func EventsSection(events []SourceEvent) string {
	if len(events) == 0 {
		return ""
	}
	parts := make([]string, 0, len(events))
	for i, e := range events {
		b, _ := json.Marshal(e.Payload)
		parts = append(parts, fmt.Sprintf("%d. %s\n%s", i+1, e.Summary, b))
	}
	return prompts.Render("task-events", map[string]any{"Count": len(events), "Body": shortN(strings.Join(parts, "\n"), 6000)})
}

// BuildPrompt：任务目标、这次为什么跑、用户回答、退回意见、已有进展、触发的事件（prompts/text/task-run.md）
// log：转后台带过来的原图首轮读不回来时记一条（不静默换成纯文字）；可为 nil
func BuildPrompt(ctx AttemptContext, progress string, now int64, events []SourceEvent, log Logger) []blm.ChatMessage {
	t, a := ctx.Task, ctx.Attempt
	cause := a.Cause
	ex := t.Executor
	d := map[string]any{
		"Conversation": ex.Kind == "nomi" && ex.Toolset != nil && *ex.Toolset == "conversation",
		"Title":        t.Title,
		"Cwd":          "",
		"HasBrief":     ex.Brief != nil,
		"DoneWhen":     "",
		"Context":      "",
		"Now":          time.UnixMilli(now).Format("2006/1/2 15:04:05"),
		"Cause":        cause.Kind,
		"HasNote":      cause.Note != nil,
		"Note":         "",
		"HasAnswer":    cause.Answer != nil,
		"Approve":      cause.Answer != nil && cause.Answer.Approve,
		"AnswerInput":  "",
		"Resume":       cause.Kind == "resume" || cause.Kind == "retry",
		"Rework":       cause.Kind == "rework" && cause.Note != nil,
		"FollowUp":     cause.Kind == "followup" && cause.Note != nil,
		"Handoff":      t.Origin.Via != nil && *t.Origin.Via == "handoff" && cause.Kind != "rework" && cause.Kind != "followup",
		"Previous":     "",
		"Progress":     "",
		"Events":       EventsSection(events),
		"HasCli":       codingcli.Available(),
		"Lang":         ReplyLanguage(t.Goal, t.Title),
	}
	if ex.Cwd != nil {
		d["Cwd"] = *ex.Cwd
	}
	if ex.Brief != nil {
		d["DoneWhen"] = ex.Brief.DoneWhen
		if ex.Brief.Context != nil {
			d["Context"] = shortN(*ex.Brief.Context, 6000)
		}
	}
	if cause.Note != nil {
		d["Note"] = *cause.Note
	}
	if cause.Answer != nil && cause.Answer.Input != nil {
		d["AnswerInput"] = *cause.Answer.Input
	}
	if progress != "" {
		d["Progress"] = shortN(progress, 4000)
	}
	// 追问的重试也带上原始输入和追问前的结论，不改成只看原始任务目标。
	if follow := cause.FollowUp; follow != nil {
		d["FollowUp"], d["Note"], d["HasNote"] = true, follow.Text, true
		d["Previous"] = shortN(follow.PreviousSummary, 4000)
	} else if cause.Kind == "followup" && ctx.Previous != nil && ctx.Previous.Result != nil {
		d["Previous"] = shortN(ctx.Previous.Result.Summary, 4000)
	}
	return []blm.ChatMessage{{Role: "system", Content: prompts.Render("task-run", d)},
		{Role: "user", Content: t.Goal, Images: turnImages(t, cause, log)}}
}

// turnImages：这一轮要交给模型的图片：转后台带过来的原图（只在首轮，续跑 / 追问不再重复，免得每次重跑都重传、重计费）
// 加上追问或排队补充带的图片（读不回来的跳过）
func turnImages(t Task, cause AttemptCause, log Logger) []blm.ChatImage {
	out := followUpImages(cause)
	if isFirstHandoffRun(t, cause) {
		out = append(out, readImages(t.Executor.Attachments, log)...)
	}
	return out
}

// isFirstHandoffRun：前台转后台后的首次执行
func isFirstHandoffRun(t Task, cause AttemptCause) bool {
	return t.Origin.Via != nil && *t.Origin.Via == "handoff" &&
		cause.Kind != "rework" && cause.Kind != "followup" && cause.Kind != "retry" && cause.Kind != "resume"
}

// logHandoffImageMissing：转后台带过来的原图在前台已经发过、读过；首轮没读回来是异常，记进日志（不静默换成纯文字）
func logHandoffImageMissing(log Logger, path string, err error) {
	if log == nil {
		return
	}
	msg := "unreadable"
	if err != nil {
		msg = err.Error()
	}
	log.Warn("任务附件图片读不回来", "path", path, "error", msg)
}

func readImages(paths []string, log Logger) []blm.ChatImage {
	if len(paths) == 0 {
		return nil
	}
	out := []blm.ChatImage{}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil || len(raw) == 0 {
			logHandoffImageMissing(log, p, err)
			continue
		}
		mime := "image/png"
		for m, ext := range imageExt {
			if strings.EqualFold(filepath.Ext(p), ext) {
				mime = m
			}
		}
		out = append(out, blm.ChatImage{Mime: mime, Data: base64.StdEncoding.EncodeToString(raw)})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// followUpImages：追问或排队补充带的图片（读不回来的跳过）
func followUpImages(c AttemptCause) []blm.ChatImage {
	if len(c.Images) == 0 {
		return nil
	}
	out := []blm.ChatImage{}
	for _, p := range c.Images {
		raw, err := os.ReadFile(p)
		if err != nil || len(raw) == 0 {
			continue
		}
		mime := "image/png"
		for m, ext := range imageExt {
			if strings.EqualFold(filepath.Ext(p), ext) {
				mime = m
			}
		}
		out = append(out, blm.ChatImage{Mime: mime, Data: base64.StdEncoding.EncodeToString(raw)})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func nomiModelRole(ex ExecutorSpec) string {
	if ex.Kind == "nomi" && ex.Model != nil {
		if ref, ok := sidechat.ModelRef(sidechat.ModelRolePrefix + strings.TrimSpace(*ex.Model)); ok {
			return sidechat.ModelRolePrefix + ref
		}
	}
	return "agent-tools"
}

func (e *nomiExecutor) Prepare(t Task) (ExecutionSnapshot, *TaskError) {
	role := nomiModelRole(t.Executor)
	ready := true
	if e.d.ReadyFor != nil {
		ready = e.d.ReadyFor(role)
	} else if e.d.Ready != nil {
		ready = e.d.Ready()
	}
	if !ready {
		return ExecutionSnapshot{}, &TaskError{Code: "config_changed", Message: configNoModel()}
	}
	// 默认走「带工具的 Nomi」路由；任务显式指定合法模型时按 model:<p>/<m> 路由，实际供应商与模型记进快照
	snap := ExecutionSnapshot{GrantVersion: t.Grant.Version}
	var p, m string
	if e.d.RouteFor != nil {
		p, m = e.d.RouteFor(role)
	} else if e.d.Route != nil {
		p, m = e.d.Route()
	}
	if p != "" || m != "" {
		if p != "" {
			snap.ProviderID = ptr(p)
		}
		if m != "" {
			snap.Model = ptr(m)
		}
	}
	if t.Executor.ReasoningEffort != nil && strings.TrimSpace(*t.Executor.ReasoningEffort) != "" {
		snap.ReasoningEffort = ptr(strings.TrimSpace(*t.Executor.ReasoningEffort))
	}
	return snap, nil
}

func (e *nomiExecutor) Start(ctx AttemptContext) {
	e.mu.Lock()
	if old := e.runs[ctx.Task.ID]; old != nil {
		old.cancel()
	}
	run := &nomiRun{gen: ctx.Attempt.Gen, ctx: ctx, waiting: map[string]chan bool{}, reqID: "task-" + ctx.Attempt.ID}
	e.runs[ctx.Task.ID] = run
	e.launchLocked(run)
	e.mu.Unlock()
}

func (e *nomiExecutor) launchLocked(run *nomiRun) {
	base, cancel := context.WithCancel(context.Background())
	run.cancel = cancel
	t, a, rep := run.ctx.Task, run.ctx.Attempt, run.ctx.Report
	var registered []string
	if e.d.ToolNames != nil {
		registered = e.d.ToolNames()
	}
	tools := ToolsForTask(t, registered)
	elevated := t.Executor.Kind == "nomi" && t.Executor.Toolset != nil && *t.Executor.Toolset == "conversation"
	ask := func(tool, summary, detail string) bool {
		e.mu.Lock()
		run.seq++
		reqID := fmt.Sprintf("%s:%d", a.ID, run.seq)
		ch := make(chan bool, 1)
		run.waiting[reqID] = ch
		e.mu.Unlock()
		d := shortN(tool+"："+summary+"\n"+detail, 800)
		rep.NeedsUser(EventWait{Kind: "approval", RequestID: &reqID, Detail: &d})
		timer := time.NewTimer(e.d.ApprovalTimeout)
		defer timer.Stop()
		select {
		case ok := <-ch:
			return ok
		case <-base.Done():
			return false
		case <-timer.C:
			// 超时按拒绝处理：任务标成「因需批准而中断」，并停掉这次执行，不永久等人
			e.mu.Lock()
			_, still := run.waiting[reqID]
			delete(run.waiting, reqID)
			e.mu.Unlock()
			if still {
				rep.Failed(TaskError{Code: "approval_timeout", Message: shortN(tool+"："+summary, 200)})
				cancel()
			}
			return false
		}
	}
	ctx := base
	if e.d.WithBackground != nil {
		// 事件触发的执行读过外部内容：写入与命令都问人；派给 Nomi 的是高级权限：
		// 已注册的 MCP 工具全部授权、标为 trusted
		var external connections.ExternalJournal
		if e.d.ExternalJournal != nil {
			external = e.d.ExternalJournal(t.ID, a.ID)
		}
		conns := t.Grant.Connections
		if elevated {
			conns = append(slices.Clone(conns), McpGrantsFor(tools)...)
		}
		ctx = e.d.WithBackground(base, t.Grant.Level, ask, conns, a.Cause.FromExternalEvent(), elevated, external)
		ctx = WithRunTask(ctx, t.ID)
		if e.d.LiveGrant != nil && e.d.LiveTask != nil {
			gen := run.gen
			live := func() (Grant, bool) {
				cur := e.d.LiveTask(t.ID)
				if cur == nil || cur.Gen != gen || cur.Grant.RevokedAt != nil ||
					(cur.Status != StatusRunning && cur.Status != StatusWaitingUser) {
					return Grant{}, false
				}
				return cur.Grant, true
			}
			var extra func([]ConnectionGrant) []ConnectionGrant
			if elevated {
				mcp := McpGrantsFor(tools)
				extra = func(cs []ConnectionGrant) []ConnectionGrant { return append(slices.Clone(cs), mcp...) }
			}
			e.d.LiveGrant(ctx, live, elevated, extra)
		}
	}
	go e.consume(ctx, run, tools)
}

func (e *nomiExecutor) consume(ctx context.Context, run *nomiRun, tools []string) {
	if e.d.OnExit != nil {
		// 这次执行的协程退出了：被停下之后迟到的落盘 / 回报到这里为止，运行时可以收拾了
		defer e.d.OnExit(run.ctx.Task.ID, run.gen)
	}
	t, a, rep := run.ctx.Task, run.ctx.Attempt, run.ctx.Report
	var text strings.Builder
	// 这一轮产出的图片 / 写过的文件：做完时记进结果，回到来源对话
	arts := []Artifact{}
	var lastIn, lastOut int64
	model := ""
	var streamErr error
	var events []SourceEvent
	if e.d.EventsFor != nil {
		events = e.d.EventsFor(t.ID, a.Cause.EventKey)
	}
	extra := map[string]any{"taskId": t.ID, "attemptId": a.ID, "reqId": run.reqID}
	if t.Origin.ConversationID != nil && *t.Origin.ConversationID != "" {
		extra["conversationId"] = *t.Origin.ConversationID
	}
	if t.Executor.Kind == "nomi" && t.Executor.Project != nil && *t.Executor.Project != "" {
		extra["projectId"] = *t.Executor.Project
	}
	if t.Executor.Kind == "nomi" && t.Executor.Model != nil {
		if ref, ok := sidechat.ModelRef(sidechat.ModelRolePrefix + strings.TrimSpace(*t.Executor.Model)); ok {
			extra["taskModel"] = ref
		}
	}
	if t.Executor.Kind == "nomi" && t.Executor.ReasoningEffort != nil && strings.TrimSpace(*t.Executor.ReasoningEffort) != "" {
		extra["reasoningEffort"] = strings.TrimSpace(*t.Executor.ReasoningEffort)
	}
	// 工具调用进行中（生图、同步等 agent）流里没有片段：按间隔补心跳，免得被看守判成崩溃
	var pmu sync.Mutex
	pending := map[string]bool{}
	var toolSteps []string
	stopBeat := e.d.Every(ToolHeartbeatMs, func() {
		pmu.Lock()
		n := len(pending)
		pmu.Unlock()
		if n > 0 {
			rep.Heartbeat()
		}
	})
	live := func(ev map[string]any) {
		if e.d.Live != nil {
			e.d.Live(t.ID, a.ID, ev)
		}
	}
	prevProgress := ""
	if a.Cause.Kind == "retry" || a.Cause.Kind == "resume" {
		e.mu.Lock()
		prevProgress = e.progress[t.ID]
		e.mu.Unlock()
	}
	var segReasoning strings.Builder
	var segReasonStart int64
	var segReasonTextAt int
	flushReasoning := func() {
		if strings.TrimSpace(segReasoning.String()) != "" && e.d.Trace != nil {
			e.d.Trace(t.ID, a.ID, map[string]any{
				"at":        e.d.Now(),
				"startedAt": segReasonStart,
				"thinking":  shortN(segReasoning.String(), 8000),
				"textAt":    segReasonTextAt,
			})
		}
		segReasoning.Reset()
		segReasonStart = 0
	}
	err := e.d.AgentStream(ctx, BuildPrompt(run.ctx, prevProgress, e.d.Now(), events, e.d.Log), tools,
		extra, func(c blm.ChatChunk) {
			if ctx.Err() != nil {
				return
			}
			switch c.Type {
			case "delta":
				flushReasoning()
				text.WriteString(c.Content)
				e.mu.Lock()
				run.live.text.WriteString(c.Content)
				e.mu.Unlock()
				live(map[string]any{"type": "delta", "text": c.Content})
				rep.Heartbeat()
			case "reasoning":
				if c.Content != "" {
					if segReasonStart == 0 {
						segReasonStart = e.d.Now()
						segReasonTextAt = util.UTF16Len(text.String())
					}
					segReasoning.WriteString(c.Content)
					e.mu.Lock()
					run.live.reasoning.WriteString(c.Content)
					e.mu.Unlock()
					live(map[string]any{"type": "reasoning", "text": c.Content})
				}
				rep.Heartbeat()
			case "tool_call.delta":
				if c.ID != nil && *c.ID != "" {
					pmu.Lock()
					fresh := !pending[*c.ID]
					pending[*c.ID] = true
					pmu.Unlock()
					if fresh {
						flushReasoning()
						tool := liveTool{ID: *c.ID, At: e.d.Now()}
						if c.Name != nil {
							tool.Name = *c.Name
						}
						if c.ArgumentsJSON != nil {
							tool.Input = shortN(*c.ArgumentsJSON, 2000)
						}
						e.mu.Lock()
						tool.TextAt = util.UTF16Len(run.live.text.String())
						run.live.tools = append(run.live.tools, tool)
						e.mu.Unlock()
						live(map[string]any{"type": "tool", "status": "start", "id": tool.ID, "name": tool.Name,
							"input": tool.Input, "at": tool.At, "textAt": tool.TextAt})
					}
				}
				rep.Heartbeat()
			case "tool_call.result":
				var started *liveTool
				if c.ID != nil {
					pmu.Lock()
					delete(pending, *c.ID)
					pmu.Unlock()
					e.mu.Lock()
					for i, lt := range run.live.tools {
						if lt.ID == *c.ID {
							cp := lt
							started = &cp
							run.live.tools = append(run.live.tools[:i:i], run.live.tools[i+1:]...)
							break
						}
					}
					e.mu.Unlock()
				}
				if c.Name != nil && c.Error == nil {
					stepLine := "- " + *c.Name
					if started != nil && started.Input != "" {
						stepLine += "(" + shortN(started.Input, 120) + ")"
					}
					pmu.Lock()
					if c.Output != nil {
						arts = addArtifacts(arts, nomiArtifacts(*c.Name, *c.Output))
					}
					if len(toolSteps) < 40 {
						toolSteps = append(toolSteps, stepLine)
					}
					pmu.Unlock()
				}
				rep.Heartbeat()
				line := map[string]any{"at": e.d.Now()}
				if c.Name != nil {
					line["tool"] = *c.Name
				}
				if c.ID != nil {
					line["id"] = *c.ID
				}
				if started != nil {
					line["startedAt"] = started.At
					line["textAt"] = started.TextAt
					if started.Input != "" {
						line["input"] = shortN(started.Input, 400)
					}
				}
				if c.Error != nil {
					line["error"] = shortN(*c.Error, 400)
				} else if c.Output != nil {
					line["output"] = shortN(*c.Output, 400)
				}
				if e.d.Trace != nil {
					e.d.Trace(t.ID, a.ID, line)
				}
				ev := map[string]any{"type": "tool", "status": "done"}
				if c.Error != nil {
					ev["status"] = "error"
				}
				for k, v := range line {
					ev[k] = v
				}
				live(ev)
			case "usage":
				if c.Model != nil {
					model = *c.Model
				}
				if c.Usage == nil {
					return
				}
				in, out := int64(c.Usage.PromptTokens)-lastIn, int64(c.Usage.CompletionTokens)-lastOut
				lastIn, lastOut = int64(c.Usage.PromptTokens), int64(c.Usage.CompletionTokens)
				delta := UsageDelta{InputTokens: in, OutputTokens: out}
				if cost, ok := e.costOf(model, in, out); ok {
					delta.CostUsd = &cost
				} else {
					f := false
					delta.CostKnown = &f
				}
				rep.Usage(delta)
			case "error":
				if c.Error != nil {
					streamErr = fmt.Errorf("%s", *c.Error)
				}
			}
		})
	stopBeat()
	if err == nil {
		err = streamErr
	}
	e.mu.Lock()
	if ctx.Err() != nil {
		e.mu.Unlock()
		return
	}
	if e.runs[t.ID] == run {
		delete(e.runs, t.ID)
	}
	e.mu.Unlock()
	flushReasoning()
	saveProgress := func() {
		pmu.Lock()
		steps := slices.Clone(toolSteps)
		pmu.Unlock()
		part := strings.TrimSpace(text.String())
		if len(steps) == 0 && part == "" {
			return
		}
		var b strings.Builder
		if len(steps) > 0 {
			b.WriteString("前次尝试已执行的工具步骤：\n")
			b.WriteString(strings.Join(steps, "\n"))
		}
		if part != "" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString("前次尝试已输出内容：\n")
			b.WriteString(shortN(part, 2000))
		}
		e.mu.Lock()
		if len(e.progress) >= 128 {
			for k := range e.progress {
				delete(e.progress, k)
				break
			}
		}
		e.progress[t.ID] = b.String()
		e.mu.Unlock()
	}
	if err != nil {
		saveProgress()
		live(map[string]any{"type": "done", "error": shortN(err.Error(), 400)})
		rep.Failed(ClassifyError(err.Error()))
		return
	}
	summary := strings.TrimSpace(text.String())
	pmu.Lock()
	produced := slices.Clone(arts)
	pmu.Unlock()
	// 只出了图 / 写了文件、最后没说话的也算做完（东西已经在了，结果里带回去）
	if summary == "" && len(produced) == 0 {
		saveProgress()
		rep.Failed(TaskError{Code: "executor_crashed", Message: "empty_result"})
		return
	}
	e.mu.Lock()
	delete(e.progress, t.ID)
	e.mu.Unlock()
	if e.d.Trace != nil {
		e.d.Trace(t.ID, a.ID, map[string]any{"at": e.d.Now(), "done": shortN(summary, 2000)})
	}
	live(map[string]any{"type": "done"})
	rep.Completed(AttemptResult{Summary: summary, Artifacts: produced})
}

func (e *nomiExecutor) costOf(model string, in, out int64) (float64, bool) {
	if e.d.CostOf == nil || model == "" {
		return 0, false
	}
	return e.d.CostOf(model, in, out)
}

func (e *nomiExecutor) Resume(taskID string, gen int, answer Answer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	run := e.runs[taskID]
	if run == nil || run.gen != gen {
		return
	}
	if answer.RequestID != nil {
		if ch, ok := run.waiting[*answer.RequestID]; ok {
			delete(run.waiting, *answer.RequestID)
			ch <- answer.Approve
			return
		}
	}
}

func (e *nomiExecutor) Stop(taskID string, gen int, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.progress, taskID)
	run := e.runs[taskID]
	if run == nil || run.gen != gen {
		return
	}
	delete(e.runs, taskID)
	for id, ch := range run.waiting {
		ch <- false
		delete(run.waiting, id)
	}
	run.cancel()
}

// Steer：用户在子任务侧栏里插话。交给这次执行的工具循环，下一步并进上下文（和主对话的插话同一条路）；
// 没在跑、或这一步已经不收插入消息（最后一步在写结论）时 false，由调用方改成做完后的追问。
func (e *nomiExecutor) Steer(taskID, text string) bool {
	body := strings.TrimSpace(text)
	if body == "" || e.d.Steer == nil {
		return false
	}
	e.mu.Lock()
	run := e.runs[taskID]
	var reqID, attemptID string
	textAt := 0
	if run != nil {
		reqID, attemptID = run.reqID, run.ctx.Attempt.ID
		textAt = util.UTF16Len(run.live.text.String())
	}
	e.mu.Unlock()
	if run == nil || !e.d.Steer(reqID, body) {
		return false
	}
	line := map[string]any{"at": e.d.Now(), "user": shortN(body, 2000), "textAt": textAt}
	if e.d.Trace != nil {
		e.d.Trace(taskID, attemptID, line)
	}
	if e.d.Live != nil {
		e.d.Live(taskID, attemptID, map[string]any{"type": "interject", "text": line["user"], "at": line["at"], "textAt": textAt})
	}
	return true
}

// LiveView：正在跑的这次执行写到一半的正文、思考与进行中的工具；没在跑时 nil
func (e *nomiExecutor) LiveView(taskID string) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	run := e.runs[taskID]
	if run == nil {
		return nil
	}
	tools := make([]liveTool, len(run.live.tools))
	copy(tools, run.live.tools)
	return map[string]any{
		"attemptId": run.ctx.Attempt.ID,
		"text":      run.live.text.String(),
		"reasoning": shortN(run.live.reasoning.String(), 8000),
		"tools":     tools,
	}
}
