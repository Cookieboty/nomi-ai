package drivers

import (
	"errors"
	"regexp"
	"strings"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var appApprovals = map[string]bool{
	"item/commandExecution/requestApproval": true,
	"item/fileChange/requestApproval":       true,
}

// AppServerDriverOptions：app-server 驱动选项。
type AppServerDriverOptions struct {
	Child              clisdk.ChildLike
	RPC                rpc.ConnectionOptions
	Kill               clisdk.KillFn
	PermissionIDPrefix *string
	ClientInfo         Json
	MapItem            func(phase string, item Json) []Json
	NewID              func() string
}

type appTurn struct {
	localID      string
	serverID     *string
	started      *util.Future[struct{}]
	text         string
	lastItem     *string
	totalsBefore *CodexTokenTotals
	lastError    *string
	settled      bool
	p            *util.Future[TurnResult]
}

// AppServerDriver：Codex app-server 会话驱动（并发安全，无全局锁）。
type AppServerDriver struct {
	Conn          *rpc.Connection
	o             AppServerDriverOptions
	hub           *clisdk.EventHub
	mu            sync.Mutex
	perms         map[string]*util.Future[Json]
	permOrder     []string
	questions     map[string]*util.Future[Json]
	questionOrder []string
	turn          *appTurn
	exited        bool
	ThreadID      *string
	SessionTitle  string
	Totals        *CodexTokenTotals
	Context       Json // nil = null
	// 压缩完成后还没收到新占用：旧 contextTokens 已作废。结束这一轮时在 usage 里写 contextTokens = 0，
	// 落盘的消息就带着「压缩后大小未知」的边界，视图不会回扫到压缩前的值（#217）
	contextStale bool
	// children：子代理线程（appserver_children.go）；forks：不收直接输入的子代理 → 它的 fork
	children map[string]*appChild
	forks    map[string]string
}

func NewAppServerDriver(o AppServerDriverOptions) *AppServerDriver {
	d := &AppServerDriver{
		o: o, hub: clisdk.NewEventHub(),
		perms: map[string]*util.Future[Json]{}, questions: map[string]*util.Future[Json]{},
	}
	d.Conn = rpc.NewConnection(o.Child, rpc.Handlers{OnNotification: d.onNotification, OnRequest: d.onRequest}, o.RPC)
	o.Child.OnClose(func(code *int, _ string) {
		d.mu.Lock()
		d.exited = true
		permFutures, qFutures := d.takeCancelledLocked()
		turn := d.turn
		d.turn = nil
		var rejectTurn error
		if turn != nil && !turn.settled {
			turn.settled = true
			msg := "app-server process exited"
			if turn.lastError != nil {
				msg = *turn.lastError
			}
			rejectTurn = errors.New(msg)
		}
		d.mu.Unlock()

		settleCancelled(permFutures, qFutures)
		if rejectTurn != nil {
			turn.p.Reject(rejectTurn)
		}
		var c any
		if code != nil {
			c = float64(*code)
		}
		d.hub.Emit(O("kind", "health", "state", "exited", "code", c))
		d.hub.End()
	})
	return d
}

func (d *AppServerDriver) Events() *clisdk.Iter            { return d.hub.Iterate() }
func (d *AppServerDriver) On(fn func(SessionEvent)) func() { return d.hub.On(fn) }
func (d *AppServerDriver) SessionID() *string {
	d.mu.Lock()
	tid := d.ThreadID
	d.mu.Unlock()
	return tid
}
func (d *AppServerDriver) Closed() bool {
	d.mu.Lock()
	exited := d.exited
	d.mu.Unlock()
	return exited || d.Conn.IsClosed()
}
func (d *AppServerDriver) InTurn() bool {
	d.mu.Lock()
	in := d.turn != nil
	d.mu.Unlock()
	return in
}
func (d *AppServerDriver) CurrentTurnID() *string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.turn == nil {
		return nil
	}
	return d.turn.serverID
}

// buildEmitLocked 须持有 d.mu。
func (d *AppServerDriver) buildEmitLocked(ev Json) SessionEvent {
	turn := d.turn
	if turn != nil {
		turn.text = clisdk.AppendText(turn.text, ev)
	}
	e := O("kind", "harness", "event", ev)
	if turn != nil {
		e.Set("turnId", turn.localID)
	}
	return e
}

// threadEqLocked：JS `params.threadId === this.threadId`（缺键 = undefined，不等于 null）。须持有 d.mu。
func (d *AppServerDriver) threadEqLocked(params Json) bool {
	if !params.Has("threadId") {
		return false
	}
	v := params.Get("threadId")
	if d.ThreadID == nil {
		return v == nil
	}
	s, ok := v.(string)
	return ok && s == *d.ThreadID
}

func extractAppServerThreadTitle(v any) string {
	pick := func(raw any) string {
		s, ok := raw.(string)
		if !ok {
			return ""
		}
		return strings.TrimSpace(s)
	}
	if s := pick(getp(getp(v, "thread"), "name")); s != "" {
		return s
	}
	if s := pick(getp(getp(v, "thread"), "title")); s != "" {
		return s
	}
	for _, k := range []string{"threadName", "name", "title"} {
		if s := pick(getp(v, k)); s != "" {
			return s
		}
	}
	return ""
}

func (d *AppServerDriver) onNotification(method string, params Json) {
	if method == "thread/tokenUsage/updated" {
		var ev SessionEvent
		d.mu.Lock()
		if d.threadEqLocked(params) {
			if t := CodexTokenTotalsOf(params.Get("tokenUsage")); t != nil {
				d.Totals = t
			}
			ctx := CodexLastContext(params.Get("tokenUsage"))
			if ctx != nil {
				d.Context = ctx
				if util.Truthy(ctx.Get("contextTokens")) {
					d.contextStale = false
				}
			}
			if d.turn != nil && ctx != nil && util.Truthy(ctx.Get("contextTokens")) {
				e := O("type", "context", "tokens", ctx.Get("contextTokens"))
				if util.Truthy(ctx.Get("contextWindow")) {
					e.Set("window", ctx.Get("contextWindow"))
				}
				ev = d.buildEmitLocked(e)
			}
			d.mu.Unlock()
			if ev != nil {
				d.hub.Emit(ev)
			}
			return
		}
		d.mu.Unlock()
		return
	}
	if method == "thread/name/updated" {
		tid := ""
		hasTid := false
		if params != nil {
			if params.Has("threadId") {
				hasTid = true
				tid, _ = params.Get("threadId").(string)
			} else if th := util.AsObj(params.Get("thread")); th != nil && th.Has("id") {
				hasTid = true
				tid, _ = th.Get("id").(string)
			}
		}
		var ev SessionEvent
		d.mu.Lock()
		matchesMain := !hasTid || (d.ThreadID != nil && tid == *d.ThreadID)
		if matchesMain && !d.knownChildLocked(tid) {
			if title := extractAppServerThreadTitle(params); title != "" {
				d.SessionTitle = title
				ev = d.buildEmitLocked(O("type", "session-info", "title", title))
			}
		}
		d.mu.Unlock()
		if ev != nil {
			d.hub.Emit(ev)
		}
		return
	}
	if method == "thread/started" {
		var ev SessionEvent
		d.mu.Lock()
		d.onThreadStartedLocked(params)
		if th, _ := params.Get("thread").(*util.Obj); th != nil {
			id, _ := th.Get("id").(string)
			parent, _ := th.Get("parentThreadId").(string)
			isMain := (d.ThreadID != nil && id == *d.ThreadID) || (d.ThreadID == nil && parent == "" && !d.knownChildLocked(id))
			if isMain {
				if title := extractAppServerThreadTitle(params); title != "" {
					d.SessionTitle = title
					if d.ThreadID != nil {
						ev = d.buildEmitLocked(O("type", "session-info", "title", title))
					}
				}
			}
		}
		d.mu.Unlock()
		if ev != nil {
			d.hub.Emit(ev)
		}
		return
	}

	// 子代理线程的通知：不管主线程这一轮在不在跑都转出去（直接对子代理说话时主线程是空闲的）
	if tid, ok := params.Get("threadId").(string); ok && params.Has("threadId") {
		d.mu.Lock()
		isMain := d.threadEqLocked(params)
		var c *appChild
		if !isMain {
			c = d.children[tid]
		}
		d.mu.Unlock()
		if !isMain {
			if c != nil {
				d.onChildNotification(tid, c, method, params)
			}
			return
		}
	}

	if method == "item/completed" {
		if item, ok := params.Get("item").(*util.Obj); ok {
			d.mu.Lock()
			d.noteSpawnLocked(item)
			d.mu.Unlock()
		}
	}

	d.mu.Lock()
	turn := d.turn
	if turn == nil || (params.Has("threadId") && !d.threadEqLocked(params)) {
		d.mu.Unlock()
		return
	}

	var emitEvs []SessionEvent
	switch method {
	case "turn/started":
		// thread/compact/start 的应答不带轮次 id：从 turn/started 取（停止、匹配 turn/completed 要用）
		if id, ok := getp(params.Get("turn"), "id").(string); ok && (turn.serverID == nil || *turn.serverID == "") {
			turn.serverID = &id
		}
		d.mu.Unlock()
		return
	case "item/agentMessage/delta":
		var itemID *string
		if s, ok := params.Get("itemId").(string); ok {
			itemID = &s
		}
		delta, _ := params.Get("delta").(string)
		if !eqStrPtr(itemID, turn.lastItem) && strings.TrimSpace(turn.text) != "" {
			emitEvs = append(emitEvs, d.buildEmitLocked(O("type", "text-delta", "text", "\n\n")))
		}
		turn.lastItem = itemID
		if delta != "" {
			emitEvs = append(emitEvs, d.buildEmitLocked(O("type", "text-delta", "text", delta)))
		}
		d.mu.Unlock()
	case "item/started", "item/completed":
		item, _ := params.Get("item").(*util.Obj)
		if params.Get("item") == nil {
			item = O()
		}
		// 上下文压缩（v2 ThreadItem contextCompaction）：开始 → 压缩中；完成 → 清状态，旧占用作废，
		// 等下一次 thread/tokenUsage/updated 带上压缩后的占用
		if item != nil && item.Get("type") == "contextCompaction" {
			if method == "item/started" {
				emitEvs = append(emitEvs, d.buildEmitLocked(O("type", "status", "kind", "compact")))
			} else {
				emitEvs = append(emitEvs, d.buildEmitLocked(O("type", "status", "kind", "clear")))
				emitEvs = append(emitEvs, d.buildEmitLocked(O("type", "context", "tokens", nil)))
				var window any
				if d.Context != nil {
					window = d.Context.Get("contextWindow")
				}
				d.Context = nil
				if util.Truthy(window) {
					d.Context = O("contextWindow", window)
				}
				d.contextStale = true
			}
			d.mu.Unlock()
		} else if d.o.MapItem != nil {
			d.mu.Unlock()
			phase := "completed"
			if method == "item/started" {
				phase = "started"
			}
			mapped := d.o.MapItem(phase, item)
			if len(mapped) > 0 {
				d.mu.Lock()
				for _, ev := range mapped {
					emitEvs = append(emitEvs, d.buildEmitLocked(ev))
				}
				d.mu.Unlock()
			}
		} else {
			d.mu.Unlock()
		}
	case "thread/compacted":
		// 旧版只发 thread/compacted（已弃用，新版改发 contextCompaction 条目）：只清状态
		emitEvs = append(emitEvs, d.buildEmitLocked(O("type", "status", "kind", "clear")))
		d.mu.Unlock()
	case "error":
		err := params.Get("error")
		message, ok := getp(err, "message").(string)
		if !ok {
			message = "app-server error"
		}
		if params.Get("willRetry") == true {
			emitEvs = append(emitEvs, d.buildEmitLocked(O("type", "status", "kind", "reconnect", "text", message)))
		} else {
			turn.lastError = &message
		}
		d.mu.Unlock()
	case "turn/completed":
		done := params.Get("turn")
		if done == nil {
			done = O()
		}
		if turn.serverID != nil && *turn.serverID != "" {
			if s, ok := getp(done, "id").(string); !ok || s != *turn.serverID {
				d.mu.Unlock()
				return
			}
		}
		permFutures, qFutures, result := d.finishLocked(turn, done)
		d.mu.Unlock()
		settleCancelled(permFutures, qFutures)
		if result != nil {
			turn.p.Resolve(result)
		}
		return
	default:
		d.mu.Unlock()
		return
	}

	for _, ev := range emitEvs {
		d.hub.Emit(ev)
	}
}

func eqStrPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// finishLocked 须持有 d.mu。
func (d *AppServerDriver) finishLocked(turn *appTurn, done any) ([]*util.Future[Json], []*util.Future[Json], TurnResult) {
	if d.turn == turn {
		d.turn = nil
	}
	permFutures, qFutures := d.takeCancelledLocked()
	if turn.settled {
		return permFutures, qFutures, nil
	}
	turn.settled = true
	status, ok := getp(done, "status").(string)
	if !ok {
		status = "completed"
	}
	turnUsage := CodexTurnUsage(turn.totalsBefore, d.Totals)
	usage := turnUsage
	if turnUsage != nil && d.Context != nil {
		usage = O()
		usage.Assign(turnUsage)
		usage.Assign(d.Context)
	}
	if d.contextStale && status == "completed" {
		next := O()
		if usage != nil {
			next.Assign(usage)
		}
		next.Set("contextTokens", 0)
		usage = next
		d.contextStale = false
	}
	var tid any
	if d.ThreadID != nil {
		tid = *d.ThreadID
	}
	r := O("turnId", turn.localID, "stopReason", status, "text", turn.text, "sessionId", tid)
	if turn.serverID != nil && *turn.serverID != "" {
		r.Set("cliTurnId", *turn.serverID)
	} else if turn.serverID == nil {
		if s, ok := getp(done, "id").(string); ok && s != "" {
			r.Set("cliTurnId", s)
		}
	}
	if status == "failed" {
		// `error: msg || lastError || undefined`；undefined 时键存在但 JSON 省略，这里不设（读值等价）
		if m, ok := getp(getp(done, "error"), "message").(string); ok && m != "" {
			r.Set("error", m)
		} else if turn.lastError != nil && *turn.lastError != "" {
			r.Set("error", *turn.lastError)
		}
	}
	if usage != nil && status == "completed" {
		r.Set("usage", usage)
	}
	r.Set("raw", done)
	return permFutures, qFutures, r
}

var rejectRe = regexp.MustCompile(`^reject|^decline|^deny`)

// errQuestionCancelled：用户取消、停止这一轮或进程退出时，request_user_input 没有「取消」结果体，
// 用 JSON-RPC 错误告诉 Codex 这次提问被取消了（空 answers 会让模型当成没选、继续往下做）。
var errQuestionCancelled = errors.New("cancelled")

func (d *AppServerDriver) onRequest(method string, params Json) *util.Future[any] {
	switch method {
	case "item/tool/requestUserInput":
		return d.beginQuestion(method, params)
	case "mcpServer/elicitation/request":
		mode, approval := codexElicitationKind(params)
		switch {
		case approval:
			return d.beginPermission(method, params, true)
		case mode == "form" || mode == "openai/form":
			return d.beginQuestion(method, params)
		default:
			// URL 和认不出的模式：不挂起这一轮。没有打开外部链接的界面，按取消回。
			return util.ResolvedFuture[any](O("action", "cancel", "content", nil))
		}
	}
	if !appApprovals[method] {
		return util.RejectedFuture[any](errors.New("unsupported client method " + method))
	}
	return d.beginPermission(method, params, false)
}

// codexElicitationKind：请求体在 params.request 上。工具审批（codex_approval_kind）走允许 / 拒绝。
func codexElicitationKind(params Json) (mode string, approval bool) {
	body := params
	if req, ok := params.Get("request").(*util.Obj); ok && req != nil &&
		(req.Has("mode") || req.Has("requestedSchema") || req.Has("message")) {
		body = req
	}
	mode, _ = body.Get("mode").(string)
	meta, _ := body.Get("_meta").(*util.Obj)
	if meta == nil {
		meta, _ = body.Get("meta").(*util.Obj)
	}
	if meta != nil && meta.Get("codex_approval_kind") == "mcp_tool_call" {
		approval = true
	}
	return mode, approval
}

func (d *AppServerDriver) beginQuestion(method string, params Json) *util.Future[any] {
	id := strOr(d.o.PermissionIDPrefix, "codex-perm-") + pick(d.o.NewID)()
	ap := util.NewFuture[Json]()

	d.mu.Lock()
	d.questions[id] = ap
	d.questionOrder = append(d.questionOrder, id)
	var turnID string
	if d.turn != nil {
		turnID = d.turn.localID
	}
	d.mu.Unlock()

	e := O("kind", "question", "id", id, "method", method, "params", params)
	if turnID != "" {
		e.Set("turnId", turnID)
	}
	d.hub.Emit(e)
	return util.AsyncFuture(func() (any, error) {
		answer, err := ap.Wait()
		d.mu.Lock()
		d.deleteQuestionLocked(id)
		d.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if answer == nil {
			answer = O()
		}
		return answer, nil
	})
}

func (d *AppServerDriver) beginPermission(method string, params Json, elicitation bool) *util.Future[any] {
	id := strOr(d.o.PermissionIDPrefix, "codex-perm-") + pick(d.o.NewID)()
	ap := util.NewFuture[Json]()

	d.mu.Lock()
	d.perms[id] = ap
	d.permOrder = append(d.permOrder, id)
	var turnID string
	if d.turn != nil {
		turnID = d.turn.localID
	}
	d.mu.Unlock()

	e := O("kind", "permission", "id", id, "request", O("summary", CodexApprovalSummary(method, params), "method", method))
	if turnID != "" {
		e.Set("turnId", turnID)
	}
	d.hub.Emit(e)
	return util.AsyncFuture(func() (any, error) {
		answer, _ := ap.Wait()
		d.mu.Lock()
		d.deletePermLocked(id)
		d.mu.Unlock()
		decision := permissionDecision(answer)
		if elicitation {
			action := "decline"
			switch decision {
			case "accept":
				action = "accept"
			case "cancel":
				action = "cancel"
			}
			return O("action", action, "content", nil), nil
		}
		return O("decision", decision), nil
	})
}

func permissionDecision(answer Json) string {
	if answer == nil {
		return "decline"
	}
	if answer.Has("optionId") {
		if rejectRe.MatchString(util.JSString(answer.Get("optionId"))) {
			return "decline"
		}
		return "accept"
	}
	switch answer.Get("decision") {
	case "cancel":
		return "cancel"
	case "allow":
		return "accept"
	default:
		return "decline"
	}
}

func (d *AppServerDriver) deletePermLocked(id string) {
	delete(d.perms, id)
	for i, x := range d.permOrder {
		if x == id {
			d.permOrder = append(d.permOrder[:i:i], d.permOrder[i+1:]...)
			return
		}
	}
}

func (d *AppServerDriver) RespondPermission(id string, answer Json) bool {
	d.mu.Lock()
	p := d.perms[id]
	d.mu.Unlock()
	if p == nil {
		return false
	}
	p.Resolve(answer)
	return true
}

func (d *AppServerDriver) HasPermission(id string) bool {
	d.mu.Lock()
	ok := d.perms[id] != nil
	d.mu.Unlock()
	return ok
}

func (d *AppServerDriver) deleteQuestionLocked(id string) {
	delete(d.questions, id)
	for i, x := range d.questionOrder {
		if x == id {
			d.questionOrder = append(d.questionOrder[:i:i], d.questionOrder[i+1:]...)
			return
		}
	}
}

// RespondQuestion：把问题卡的协议结果写回。cancel 为真时以错误结束（request_user_input 的取消）。
func (d *AppServerDriver) RespondQuestion(id string, body Json, cancel bool) bool {
	d.mu.Lock()
	p := d.questions[id]
	if p == nil {
		d.mu.Unlock()
		return false
	}
	d.deleteQuestionLocked(id)
	d.mu.Unlock()
	if cancel {
		p.Reject(errQuestionCancelled)
		return true
	}
	if body == nil {
		body = O()
	}
	p.Resolve(body)
	return true
}

// takeCancelledLocked 须持有 d.mu。
func (d *AppServerDriver) takeCancelledLocked() (permFutures []*util.Future[Json], qFutures []*util.Future[Json]) {
	for _, id := range append([]string{}, d.permOrder...) {
		if p := d.perms[id]; p != nil {
			permFutures = append(permFutures, p)
		}
	}
	for _, id := range append([]string{}, d.questionOrder...) {
		if q := d.questions[id]; q != nil {
			d.deleteQuestionLocked(id)
			qFutures = append(qFutures, q)
		}
	}
	return permFutures, qFutures
}

func settleCancelled(permFutures []*util.Future[Json], qFutures []*util.Future[Json]) {
	for _, p := range permFutures {
		p.Resolve(O("decision", "cancel"))
	}
	for _, q := range qFutures {
		q.Reject(errQuestionCancelled)
	}
}

func (d *AppServerDriver) cancelPermissions() {
	d.mu.Lock()
	permFutures, qFutures := d.takeCancelledLocked()
	d.mu.Unlock()
	settleCancelled(permFutures, qFutures)
}

func threadIDOf(r any) (string, bool) {
	s, ok := getp(getp(r, "thread"), "id").(string)
	return s, ok
}

func (d *AppServerDriver) Start(o clisdk.StartOptions) *util.Future[StartResult] {
	return util.AsyncFuture(func() (StartResult, error) {
		opts := sigOpts(o.Signal)
		ci := d.o.ClientInfo
		if ci == nil {
			ci = O("name", "nomi", "title", "Nomi", "version", "1")
		}
		init, err := d.Conn.Request("initialize", O("clientInfo", ci, "capabilities", nil), opts).Wait()
		if err != nil {
			return nil, err
		}
		d.Conn.Notify("initialized", O())
		resume := o.ResumeID != nil && *o.ResumeID != ""
		if resume {
			r, err := d.Conn.Request("thread/resume", O("threadId", *o.ResumeID, "cwd", o.Cwd), opts).Wait()
			if err != nil {
				return nil, err
			}
			// `r?.thread?.id ?? resumeId`：非字符串 id 原样保留
			d.mu.Lock()
			if v := getp(getp(r, "thread"), "id"); v != nil {
				s := util.JSString(v)
				d.ThreadID = &s
			} else {
				s := *o.ResumeID
				d.ThreadID = &s
			}
			if title := extractAppServerThreadTitle(r); title != "" {
				d.SessionTitle = title
			}
			d.mu.Unlock()
		}
		d.hub.Emit(O("kind", "health", "state", "ready"))
		d.mu.Lock()
		var sid any
		if d.ThreadID != nil {
			sid = *d.ThreadID
		}
		d.mu.Unlock()
		res := O("sessionId", sid)
		if resume {
			res.Set("resumed", true)
		}
		if ua, ok := getp(init, "userAgent").(string); ok {
			res.Set("version", ua)
		}
		res.Set("capabilities", O("loadSession", true, "images", true))
		return res, nil
	})
}

func (d *AppServerDriver) EnsureThread(cwd string) *util.Future[string] {
	return util.AsyncFuture(func() (string, error) {
		d.mu.Lock()
		if d.ThreadID != nil && *d.ThreadID != "" {
			tid := *d.ThreadID
			d.mu.Unlock()
			return tid, nil
		}
		d.mu.Unlock()

		r, err := d.Conn.Request("thread/start", O("cwd", cwd), rpc.RequestOptions{}).Wait()
		if err != nil {
			return "", err
		}
		d.mu.Lock()
		d.ThreadID = nil
		if v := getp(getp(r, "thread"), "id"); v != nil {
			s := util.JSString(v)
			d.ThreadID = &s
		}
		if d.ThreadID == nil || *d.ThreadID == "" {
			d.mu.Unlock()
			return "", errors.New("app-server returned no thread")
		}
		if title := extractAppServerThreadTitle(r); title != "" {
			d.SessionTitle = title
		}
		tid := *d.ThreadID
		d.mu.Unlock()
		return tid, nil
	})
}

func (d *AppServerDriver) Send(input TurnInput) *util.Future[TurnResult] {
	d.mu.Lock()
	if d.ThreadID == nil || *d.ThreadID == "" {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("app-server thread not started"))
	}
	tid := *d.ThreadID
	d.mu.Unlock()
	var in any
	if input.Blocks != nil {
		in = input.Blocks
	} else {
		in = []any{O("type", "text", "text", input.Text, "text_elements", []any{})}
	}
	params := O("threadId", tid, "input", in)
	if input.Params != nil {
		params.Assign(input.Params)
	}
	return d.startTurn("turn/start", params)
}

// Compact：手动压缩上下文（thread/compact/start，应答为空对象）。服务端把它当作一轮
// （turn/started → contextCompaction 条目 → turn/completed），结束方式与 Send 相同；轮次 id 从 turn/started 取。
func (d *AppServerDriver) Compact() *util.Future[TurnResult] {
	d.mu.Lock()
	if d.ThreadID == nil || *d.ThreadID == "" {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("app-server thread not started"))
	}
	tid := *d.ThreadID
	d.mu.Unlock()
	return d.startTurn("thread/compact/start", O("threadId", tid))
}

func (d *AppServerDriver) startTurn(method string, params Json) *util.Future[TurnResult] {
	d.mu.Lock()
	if d.turn != nil {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("previous turn still running"))
	}
	turn := &appTurn{localID: pick(d.o.NewID)(), started: util.NewFuture[struct{}](), totalsBefore: d.Totals, p: util.NewFuture[TurnResult]()}
	d.turn = turn
	d.mu.Unlock()

	req := d.Conn.Request(method, params, rpc.RequestOptions{})
	go func() {
		r, err := req.Wait()
		if err == nil {
			d.mu.Lock()
			if v := getp(getp(r, "turn"), "id"); v != nil {
				s := util.JSString(v)
				turn.serverID = &s
			}
			d.mu.Unlock()
			turn.started.Resolve(struct{}{})
			return
		}
		d.mu.Lock()
		if d.turn == turn {
			d.turn = nil
		}
		shouldReject := !turn.settled
		turn.settled = true
		d.mu.Unlock()
		turn.started.Resolve(struct{}{})
		if shouldReject {
			turn.p.Reject(errors.New(rpc.InnermostMessage(err.Error())))
		}
	}()
	return turn.p
}

func (d *AppServerDriver) Interrupt() *util.Future[struct{}] {
	return util.AsyncFuture(func() (struct{}, error) {
		d.cancelPermissions()
		d.mu.Lock()
		turn := d.turn
		d.mu.Unlock()
		if turn == nil {
			return struct{}{}, nil
		}
		turn.started.Wait()
		d.mu.Lock()
		if turn.settled || d.turn != turn || turn.serverID == nil || *turn.serverID == "" || d.ThreadID == nil || *d.ThreadID == "" {
			d.mu.Unlock()
			return struct{}{}, nil
		}
		tid := *d.ThreadID
		sid := *turn.serverID
		d.mu.Unlock()
		_, err := d.Conn.Request("turn/interrupt", O("threadId", tid, "turnId", sid), rpc.RequestOptions{}).Wait()
		return struct{}{}, err
	})
}

// Steer：turn/steer 把用户消息追加进正在进行的这一轮（expectedTurnId 不匹配时服务端拒绝，返回 false）。
// 实测 0.164：立刻应答，模型取走时发出一个 userMessage 条目，同一轮继续。turn/start 的应答没回来时先等它。
func (d *AppServerDriver) Steer(text string) *util.Future[bool] {
	d.mu.Lock()
	turn := d.turn
	if turn == nil || turn.settled || d.ThreadID == nil || *d.ThreadID == "" {
		d.mu.Unlock()
		return util.ResolvedFuture(false)
	}
	d.mu.Unlock()
	return util.AsyncFuture(func() (bool, error) {
		turn.started.Wait()
		d.mu.Lock()
		if turn.settled || d.turn != turn || turn.serverID == nil || *turn.serverID == "" || d.ThreadID == nil || *d.ThreadID == "" {
			d.mu.Unlock()
			return false, nil
		}
		tid := *d.ThreadID
		sid := *turn.serverID
		d.mu.Unlock()
		_, err := d.Conn.Request("turn/steer", O(
			"threadId", tid,
			"expectedTurnId", sid,
			"input", []any{O("type", "text", "text", text, "text_elements", []any{})},
		), rpc.RequestOptions{}).Wait()
		return err == nil, nil
	})
}

func (d *AppServerDriver) Close() *util.Future[struct{}] {
	d.cancelPermissions()
	clisdk.EndChild(d.o.Child, d.o.Kill)
	return util.ResolvedFuture(struct{}{})
}
