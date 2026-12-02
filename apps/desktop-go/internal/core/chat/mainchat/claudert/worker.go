package claudert

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/claude"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
	"github.com/google/uuid"
)

type worker struct {
	mu                            sync.Mutex
	last                          *turn
	notify                        func(cr.Event) error
	onTitle                       func(string)
	child                         *nodeproc.Child
	driver                        *drivers.StreamJsonDriver
	sid, lastID, stderr, failure  string
	permissionMode                string
	expectedNativeMode            string
	closed                        chan struct{}
	closeOnce                     sync.Once
	active                        *turn
	confirmed, completed, stopped bool
	// shellTasks：已按普通工具调用接受的前台 local_bash 任务 id。Claude Code 会把
	// 跑得久的前台命令提升成任务并发 system.task_* 旁路事件；这些事件不能当成
	// 后台工作终止整轮。
	shellTasks map[string]struct{}
}

func (r *Runtime) spawn(sid string, resume bool) *worker {
	cfg := r.config
	permMode := effectivePermissionMode(cfg.PermissionMode)
	cliMode := toCliPermissionMode(permMode)
	nativeMode := effectiveNativeMode(permMode, cfg.Source)
	model := cfg.Model
	if model == "cli-default" {
		model = ""
	}
	var modelPtr *string
	if model != "" {
		modelPtr = &model
	}
	// --bare would DISABLE subscription login, so it must NOT be used here.
	// These documented flags preserve official login while removing discovery
	// and binding MCP / hooks strictly to product policy.
	mcpCfgRaw := `{"mcpServers":{}}`
	var mcpList []ComputerMcpConfig
	if cfg.ComputerMcp != nil && cfg.ComputerMcp.Name != "" && cfg.ComputerMcp.Command != "" {
		mcpList = append(mcpList, *cfg.ComputerMcp)
	}
	for _, m := range cfg.ExtraMcp {
		if m.Name != "" && m.Command != "" {
			mcpList = append(mcpList, m)
		}
	}
	if len(mcpList) > 0 {
		servers := make(map[string]any, len(mcpList))
		for _, m := range mcpList {
			servers[m.Name] = map[string]any{"type": "stdio", "command": m.Command, "args": m.Args}
		}
		mcpCfg, _ := json.Marshal(map[string]any{"mcpServers": servers})
		mcpCfgRaw = string(mcpCfg)
	}
	args := []string{"-p", "--output-format", "stream-json", "--input-format", "stream-json", "--verbose", "--permission-prompt-tool", "stdio", "--replay-user-messages", "--disable-slash-commands", "--setting-sources", "", "--settings", `{"disableAllHooks":true}`}
	if permMode == "deny" {
		args = append(args, "--tools", "Read,Glob,Grep")
	}
	args = append(args, "--strict-mcp-config", "--mcp-config", mcpCfgRaw)
	if len(mcpList) > 0 {
		for _, m := range mcpList {
			args = append(args, "--allowedTools", "mcp__"+m.Name)
		}
	} else {
		args = append(args, "--disallowedTools", "mcp__*")
	}
	stripped := map[string]bool{}
	for _, k := range cfg.StripEnv {
		stripped[k] = true
	}
	for k := range cfg.ExtraEnv {
		stripped[k] = true
	}
	var launchEnv *util.Obj
	if cfg.Source == "thirdParty" {
		args = append(args, "--permission-mode", nativeMode)
		args = append(args, cfg.ExtraArgs...)
		if model != "" && !cfg.ModelInConfig {
			args = append(args, "--model", model)
		}
	} else {
		var accountDir *string
		if cfg.Source != "local" && cfg.ConfigDir != "" {
			accountDir = &cfg.ConfigDir
		}
		launch := claude.OfficialLaunch(clisdk.LaunchContext{Cwd: cfg.Cwd, PermissionMode: cliMode, Model: modelPtr, AccountDir: accountDir})
		if cfg.Effort != "" {
			args = append(args, "--effort", cfg.Effort)
		}
		args = append(args, launch.Args...)
		args = append(args, cfg.ExtraArgs...)
		for _, k := range launch.Strip {
			stripped[k] = true
		}
		if launch.Env != nil {
			for _, k := range launch.Env.Keys() {
				stripped[k] = true
			}
			launchEnv = launch.Env
		}
	}
	if resume {
		args = append(args, "--resume", sid)
	} else {
		args = append(args, "--session-id", sid)
	}
	env := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !stripped[key] {
			env = append(env, entry)
		}
	}
	if launchEnv != nil {
		for _, k := range launchEnv.Keys() {
			if _, over := cfg.ExtraEnv[k]; !over {
				env = append(env, k+"="+util.Str(launchEnv.Get(k)))
			}
		}
	}
	for k, v := range cfg.ExtraEnv {
		env = append(env, k+"="+v)
	}
	w := &worker{sid: sid, permissionMode: permMode, expectedNativeMode: nativeMode, closed: make(chan struct{}), onTitle: r.emitTitle}
	parse := claude.NewParser()
	nodeproc.Spawn(cfg.Executable, args, nodeproc.Options{
		Cwd:      cfg.Cwd,
		Env:      env,
		Detached: true,
		Setup: func(c *nodeproc.Child) {
			w.mu.Lock()
			w.child = c
			w.mu.Unlock()
			c.OnStderr(func(chunk string) {
				w.mu.Lock()
				w.stderr = appendCappedStderr(w.stderr, chunk, 8192)
				w.mu.Unlock()
			})
			c.OnClose(func(*int, string) {
				w.closeOnce.Do(func() { close(w.closed) })
			})
			bounded := &boundedChild{ChildLike: clisdk.ProcChild{Child: c}, raw: c, fail: w.fail}
			drv := drivers.NewStreamJsonDriver(drivers.StreamJsonDriverOptions{
				Child:     bounded,
				ParseLine: parse,
				OnLine:    w.line,
				NewID: func() string {
					id := uuid.NewString()
					w.mu.Lock()
					w.lastID = id
					if w.active != nil && w.active.uuid == "" {
						w.active.uuid = id
					}
					w.mu.Unlock()
					return id
				},
				Kill: func(clisdk.ChildLike) { killGroup(c.Pid) },
			})
			drv.On(func(ev clisdk.SessionEvent) {
				if ev != nil && ev.Get("kind") == "harness" {
					w.parsed(util.AsObj(ev.Get("event")))
				}
			})
			w.mu.Lock()
			w.driver = drv
			w.mu.Unlock()
		},
	})
	return w
}
func (w *worker) kill() {
	w.mu.Lock()
	child := w.child
	drv := w.driver
	w.mu.Unlock()
	// Never signal a known-exited/reaped PID: its process-group number may
	// have been reused. Remaining descendants are conservatively unconfirmed.
	if child != nil && child.ExitCode() == nil && (drv == nil || !drv.Closed()) {
		killGroup(child.Pid)
	}
	if drv != nil {
		drv.Close()
	}
}
func (w *worker) fail(detail string) {
	w.mu.Lock()
	if w.failure == "" {
		w.failure = detail
		if w.completed && w.active == nil && w.last != nil && w.notify != nil {
			previous, notify := w.last, w.notify
			// Order after the completed transition, with its OLD generation token.
			// A switch/cancel has already fenced it; otherwise observed background
			// uncertainty must make even a completed conversation non-idle.
			go func() {
				<-previous.finished
				e := event(previous, cr.EventActivity)
				e.Work = cr.Activity{Background: 1}
				_ = notify(e)
			}()
		}
	}
	w.completed = false
	w.mu.Unlock()
	w.kill()
}
func (w *worker) queueLocked(e cr.Event) string {
	if w.active == nil {
		return ""
	}
	select {
	case w.active.events <- e:
		return ""
	default:
		return "native event queue exceeds limit"
	}
}
func (w *worker) ackLocked() string {
	t := w.active
	if t == nil || t.acked || !w.confirmed || !t.echoed {
		return ""
	}
	t.acked = true
	e := event(t, cr.EventDelivered)
	e.Delivery = cr.Delivery{PlanID: t.request.Plan.ID, NativeSessionID: w.sid, Kind: cr.DeliveredFull}
	return w.queueLocked(e)
}
func appendCappedStderr(cur, chunk string, limit int) string {
	const suffix = "\n[truncated]"
	if len(cur) >= limit || strings.HasSuffix(cur, suffix) {
		return cur
	}
	remain := limit - len(cur)
	if len(chunk) <= remain {
		return cur + chunk
	}
	cut := remain
	for cut > 0 && !utf8.ValidString(chunk[:cut]) {
		cut--
	}
	return cur + chunk[:cut] + suffix
}

func hasNonNullJSON(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null" && trimmed != "false" && trimmed != "[]" && trimmed != "{}"
}

func hasNonEmptyJSONList(items []json.RawMessage) bool {
	for _, item := range items {
		if hasNonNullJSON(item) {
			return true
		}
	}
	return false
}

// isActiveClaudeWorkEvent reports top-level Claude stream-json events that initiate
// or advance turn work/interactions (as opposed to system or passive lifecycle notices).
func isActiveClaudeWorkEvent(typ string) bool {
	switch typ {
	case "user", "assistant", "stream_event", "result", "control_request", "error":
		return true
	default:
		return false
	}
}

func extractClaudeJSONText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	v, err := util.Parse(raw)
	if err != nil || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case *util.Obj:
		for _, k := range []string{"message", "error", "text"} {
			if s := strings.TrimSpace(util.Str(x.Get(k))); s != "" {
				return s
			}
		}
	}
	return ""
}

func extractClaudeResultError(resultRaw json.RawMessage, errorsRaw []json.RawMessage, errRaw json.RawMessage, fallback string) string {
	var parts []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		parts = append(parts, s)
	}
	add(extractClaudeJSONText(resultRaw))
	for _, item := range errorsRaw {
		add(extractClaudeJSONText(item))
	}
	if len(parts) == 0 {
		add(extractClaudeJSONText(errRaw))
	}
	if len(parts) == 0 {
		add(fallback)
	}
	return strings.Join(parts, "; ")
}

func claudeNativeModeRank(mode string) (int, bool) {
	switch mode {
	case "plan":
		return 1, true
	case "default":
		return 2, true
	case "acceptEdits":
		return 3, true
	case "auto":
		return 4, true
	case "bypassPermissions":
		return 5, true
	default:
		return 0, false
	}
}

// isAllowedClaudeNativeMode 允许与请求相等或安全降级的模式，严格拒绝未知模式与提权。
func isAllowedClaudeNativeMode(requested, reported string) bool {
	if reported == "" {
		return true
	}
	reqRank, ok1 := claudeNativeModeRank(requested)
	repRank, ok2 := claudeNativeModeRank(reported)
	return ok1 && ok2 && repRank <= reqRank
}

func (w *worker) line(line string, final bool) bool {
	w.mu.Lock()
	stopRead, failDetail := w.lineLocked(line, final)
	w.mu.Unlock()
	if failDetail != "" {
		w.fail(failDetail)
	}
	return stopRead
}

func (w *worker) lineLocked(line string, _ bool) (bool, string) {
	if w.failure != "" {
		return true, ""
	} // Ignore the rest of an already-buffered stdout chunk after failure.
	if strings.TrimSpace(line) == "" {
		return true, ""
	}
	var j struct {
		Type, Subtype, UUID string
		PermissionMode      string            `json:"permissionMode"`
		SessionID           string            `json:"session_id"`
		IsError             bool              `json:"is_error"`
		Parent              any               `json:"parent_tool_use_id"`
		RequestID           string            `json:"request_id"`
		Request             json.RawMessage   `json:"request"`
		Message             json.RawMessage   `json:"message"`
		Result              json.RawMessage   `json:"result"`
		Errors              []json.RawMessage `json:"errors"`
		Error               json.RawMessage   `json:"error"`
		TaskID              string            `json:"task_id"`
		TaskType            string            `json:"task_type"`
		IsBackgrounded      *bool             `json:"is_backgrounded"`
		Patch               json.RawMessage   `json:"patch"`
	}
	if len(line) > 2<<20 || !utf8.ValidString(line) || json.Unmarshal([]byte(line), &j) != nil || j.Type == "" {
		return true, "malformed native event"
	}
	if j.PermissionMode != "" && !isAllowedClaudeNativeMode(w.expectedNativeMode, j.PermissionMode) {
		return true, "native effective permission mode differs from requested " + w.expectedNativeMode + ": " + j.PermissionMode
	}
	if j.SessionID != "" && j.SessionID != w.sid {
		return true, "native session identity changed"
	}
	if j.Parent != nil && j.Parent != "" {
		return true, "subagent events unsupported"
	}
	if j.Type == "system" && j.Subtype == "init" {
		if j.SessionID != w.sid {
			return true, "native init omitted identity"
		}
		w.confirmed = true
		if fd := w.ackLocked(); fd != "" {
			return true, fd
		}
	}
	if j.Type == "system" && strings.HasPrefix(j.Subtype, "task_") {
		if detail := w.noteTaskEventLocked(j.Subtype, j.TaskID, j.TaskType, j.IsBackgrounded, j.Patch); detail != "" {
			return true, detail
		}
		// 前台 shell 的旁路任务事件：跳过产品层解析（托管运行时没有 agent 卡片
		// 可展示），也不终止这一轮。
		return true, ""
	}
	if j.Type == "system" && strings.HasPrefix(j.Subtype, "hook_") {
		return true, "background work/hooks unsupported: " + j.Subtype
	}
	if j.Type != "control_request" && (j.RequestID != "" || hasNonNullJSON(j.Request)) {
		return true, "unsupported native request event: " + j.Type
	}
	isActive := isActiveClaudeWorkEvent(j.Type)
	t := w.active
	if t != nil && j.Type == "system" && j.Subtype == "api_retry" && len(j.Error) > 0 {
		if retryMsg := extractClaudeJSONText(j.Error); retryMsg != "" {
			t.lastRetryError = retryMsg
		}
	}
	if t == nil {
		if w.completed && isActive {
			return true, "unsolicited native work after completion: " + j.Type
		}
		if j.Type != "system" && isActive {
			return true, "unsolicited native event before turn: " + j.Type
		}
		return false, ""
	}
	if j.Type == "rate_limit_event" {
		return false, ""
	}
	if t.terminal {
		if isActive {
			return true, "native event after terminal result: " + j.Type
		}
		return false, ""
	}
	switch j.Type {
	case "user":
		var msg struct {
			Content json.RawMessage `json:"content"`
		}
		var content string
		if j.UUID == t.uuid && len(j.Message) > 0 && json.Unmarshal(j.Message, &msg) == nil &&
			json.Unmarshal(msg.Content, &content) == nil && content == t.request.Plan.Payload {
			t.echoed = true
			if fd := w.ackLocked(); fd != "" {
				return true, fd
			}
		}
	case "result":
		t.terminal = true
		switch {
		case j.IsError || j.Subtype != "success":
			detail := extractClaudeResultError(j.Result, j.Errors, j.Error, t.lastRetryError)
			if detail == "" {
				if j.Subtype != "" && j.Subtype != "success" {
					detail = "native terminal result failed: " + j.Subtype
				} else {
					detail = "native terminal result returned error"
				}
			} else if j.Subtype != "" && j.Subtype != "success" && !strings.Contains(detail, j.Subtype) {
				detail = j.Subtype + ": " + detail
			}
			return true, detail
		case j.SessionID != w.sid:
			return true, "native result session identity mismatch"
		case len(t.approvals) != 0 || len(t.tools) != 0:
			return true, "native terminal result arrived with pending approvals or tools"
		}
		w.confirmed = true
		t.success = true
	case "control_request":
		var req struct {
			Subtype string          `json:"subtype"`
			Tool    string          `json:"tool_name"`
			Input   json.RawMessage `json:"input"`
		}
		if len(j.Request) == 0 || json.Unmarshal(j.Request, &req) != nil ||
			req.Subtype != "can_use_tool" || req.Tool == "" || j.RequestID == "" ||
			(w.permissionMode == "deny" && !readTool(req.Tool)) {
			return true, "unsupported native approval/tool"
		}
		if _, exists := t.approvals[j.RequestID]; exists {
			return true, "duplicate native approval"
		}
		v, err := util.Parse(req.Input)
		input, ok := v.(*util.Obj)
		if err != nil || !ok {
			return true, "invalid native approval input"
		}
		t.approvals[j.RequestID] = input
		if t.approvalTools != nil {
			t.approvalTools[j.RequestID] = req.Tool
		}
	case "assistant", "stream_event", "system", "error":
	default:
		if j.IsError || hasNonNullJSON(j.Error) || hasNonEmptyJSONList(j.Errors) {
			return true, extractClaudeResultError(nil, j.Errors, j.Error, "native error event: "+j.Type)
		}
		return false, ""
	}
	return false, ""
}

// noteTaskEventLocked 处理 system.task_* 旁路事件（调用方持有 w.mu）。
//
// Claude Code 2.1.3x 会把运行超过阈值的前台 Bash 命令提升为 local_bash 任务，
// 依次发 task_started / task_progress / task_updated / task_notification；
// 其中 task_started 带 is_backgrounded=false。这类任务仍是普通工具调用的一部分，
// 命令结果照常走 tool_use / tool_result，运行时不能因此把整轮判失败——否则任何
// 跑慢命令（测试、构建）的一轮都会误报 background work/hooks unsupported。
//
// 只接受登记过的前台 shell 任务；子代理（local_agent）、真正的后台任务
// （is_backgrounded=true）、被移到后台的前台任务、hook 与未知任务 id 仍然 fail closed。
func (w *worker) noteTaskEventLocked(subtype, id, taskType string, backgrounded *bool, patch json.RawMessage) string {
	if w.shellTasks == nil {
		w.shellTasks = map[string]struct{}{}
	}
	if subtype == "task_started" {
		if id == "" || taskType != "local_bash" || backgrounded == nil || *backgrounded {
			return "background work/hooks unsupported: " + subtype
		}
		if len(w.shellTasks) >= 128 {
			w.shellTasks = map[string]struct{}{}
		}
		w.shellTasks[id] = struct{}{}
		return ""
	}
	if id == "" {
		return "background work/hooks unsupported: " + subtype
	}
	if _, ok := w.shellTasks[id]; !ok {
		return "background work/hooks unsupported: " + subtype
	}
	if subtype == "task_updated" && len(patch) > 0 {
		var p struct {
			IsBackgrounded *bool `json:"is_backgrounded"`
		}
		if json.Unmarshal(patch, &p) == nil && p.IsBackgrounded != nil && *p.IsBackgrounded {
			// 前台命令被移到后台：从这一刻起是真正的后台工作，保持 fail closed。
			delete(w.shellTasks, id)
			return "background work/hooks unsupported: " + subtype
		}
	}
	if subtype == "task_notification" {
		delete(w.shellTasks, id)
	}
	return ""
}

func readTool(name string) bool {
	return name == "Read" || name == "Glob" || name == "Grep" ||
		name == "mcp__nomi-context__memory_search" || name == "mcp__nomi-context__kb_search"
}
func (w *worker) parsed(ev *util.Obj) {
	if ev == nil {
		return
	}
	w.mu.Lock()
	title, onTitle, failDetail := w.parsedLocked(ev)
	w.mu.Unlock()
	if title != "" && onTitle != nil {
		onTitle(title)
	}
	if failDetail != "" {
		w.fail(failDetail)
	}
}

func (w *worker) clearTurnThinkingLocked(t *turn, flushToEvents bool) string {
	if t == nil {
		return ""
	}
	var finalTrace *cr.TraceEntry
	if t.thinkID != "" && t.thinkText != "" {
		textAt := t.thinkTextAt
		finalTrace = &cr.TraceEntry{
			ID:      t.thinkID,
			Kind:    "thinking",
			Detail:  t.thinkText,
			At:      t.thinkStart,
			EndedAt: time.Now().UnixMilli(),
			TextAt:  &textAt,
		}
	}
	t.thinkID = ""
	t.thinkText = ""
	t.thinkStart = 0
	t.thinkTextAt = 0
	if flushToEvents {
		t.clearThinking()
		if finalTrace != nil {
			te := event(t, cr.EventTrace)
			te.Trace = finalTrace
			return w.queueLocked(te)
		}
		return ""
	}
	t.clearThinking(finalTrace)
	return ""
}

func (w *worker) parsedLocked(ev *util.Obj) (title string, onTitle func(string), failDetail string) {
	if ev == nil || w.failure != "" {
		return "", nil, ""
	}
	typ := util.Str(ev.Get("type"))
	if typ == "session-info" {
		if t := strings.TrimSpace(util.Str(ev.Get("title"))); t != "" && w.onTitle != nil {
			return t, w.onTitle, ""
		}
		return "", nil, ""
	}
	t := w.active
	if t == nil {
		return "", nil, ""
	}
	switch typ {
	case "done":
		_ = w.clearTurnThinkingLocked(t, false)
		if t.text == "" {
			t.text = util.Str(ev.Get("text"))
		}
		if u := util.AsObj(ev.Get("usage")); u != nil {
			t.usage = buildTurnUsage(u, t.ctxTokens, t.ctxWindow, t.costUsd, 0)
			if m := util.Str(u.Get("model")); m != "" && m != "cli-default" {
				t.model = m
			}
			if rm := util.Str(u.Get("responseModel")); rm != "" {
				t.responseModel = rm
			}
		}
		if m := util.Str(ev.Get("model")); m != "" && m != "cli-default" {
			t.model = m
		}
		if rm := util.Str(ev.Get("responseModel")); rm != "" {
			t.responseModel = rm
		}
	case "text", "text-delta":
		prevLen := len(t.text)
		t.text = clisdk.AppendText(t.text, ev)
		if len(t.text) > 2<<20 {
			return "", nil, "native assistant output exceeds limit"
		}
		if len(t.text) > prevLen {
			_ = w.clearTurnThinkingLocked(t, false)
			t.pushStream(t.text[prevLen:], "", false)
		}
	case "thinking":
		if th := util.Str(ev.Get("text")); th != "" {
			now := time.Now().UnixMilli()
			if t.thinkID == "" {
				t.thinkSeq++
				t.thinkID = fmt.Sprintf("th-%d", t.thinkSeq)
				t.thinkStart = now
				t.thinkTextAt = util.UTF16Len(t.text)
				t.thinkText = th
			} else {
				t.thinkText += th
			}
			if clisdk.Len(t.thinkText) > 20_000 {
				t.thinkText = clisdk.Slice0(t.thinkText, 20_000)
			}
			textAt := t.thinkTextAt
			t.pushStream("", th, true, &cr.TraceEntry{
				ID:      t.thinkID,
				Kind:    "thinking",
				Detail:  t.thinkText,
				At:      t.thinkStart,
				EndedAt: now,
				TextAt:  &textAt,
			})
		}
	case "context":
		if f, ok := asNonNegFloat(ev.Get("tokens")); ok {
			v := int64(f)
			t.ctxTokens = &v
		}
		if f, ok := asPosFloat(ev.Get("window")); ok {
			v := int64(f)
			t.ctxWindow = &v
		}
		if f, ok := asNonNegFloat(ev.Get("costUsd")); ok {
			v := f
			t.costUsd = &v
		}
		if m := util.Str(ev.Get("model")); m != "" && m != "cli-default" {
			t.model = m
		}
	case "permission":
		id := util.Str(ev.Get("id"))
		rawInput, ok := t.approvals[id]
		if !ok {
			return "", nil, "permission lacks original native input"
		}
		toolName := t.approvalTools[id]
		preview := util.Stringify(rawInput)
		if len(preview) > 600 {
			preview = preview[:600]
		}
		danger := "destructive"
		if readTool(toolName) {
			danger = "read"
		}
		e := event(t, cr.EventApproval)
		e.ApprovalID = id
		e.ApprovalInfo = &cr.ApprovalInfo{
			ID:          id,
			Tool:        toolName,
			Summary:     toolName,
			ArgsPreview: preview,
			Danger:      danger,
		}
		return "", nil, w.queueLocked(e)
	case "tool":
		if fd := w.clearTurnThinkingLocked(t, true); fd != "" {
			return "", nil, fd
		}
		id := util.Str(ev.Get("detail"))
		name := util.Str(ev.Get("name"))
		status := util.Str(ev.Get("status"))
		if status == "start" {
			if name == "" || id == "" || (w.permissionMode == "deny" && !readTool(name)) {
				return "", nil, "unsupported native tool started"
			}
			t.tools[id] = true
		} else {
			delete(t.tools, id)
		}
		if id != "" && name != "" {
			textAt := util.UTF16Len(t.text)
			te := event(t, cr.EventTrace)
			te.Trace = &cr.TraceEntry{
				ID:      id,
				Kind:    "tool",
				Tool:    name,
				Summary: name,
				Detail:  util.Str(ev.Get("input")),
				Output:  util.Str(ev.Get("output")),
				Status:  status,
				At:      time.Now().UnixMilli(),
				TextAt:  &textAt,
			}
			return "", nil, w.queueLocked(te)
		}
	case "error":
		msg := strings.TrimSpace(util.Str(ev.Get("message")))
		if msg == "" {
			msg = "native error event"
		}
		return "", nil, msg
	case "question", "agent":
		return "", nil, "unsupported interactive/background capability: " + typ
	}
	return "", nil, ""
}

// Bound raw lines BEFORE the shared driver's splitter, and decode UTF-8
// incrementally. nodeproc's string callbacks intentionally replace split runes
// per chunk (legacy Buffer.toString semantics), which is NOT lossless here.
type boundedChild struct {
	clisdk.ChildLike
	mu      sync.Mutex
	raw     *nodeproc.Child
	partial int
	pending []byte
	failed  bool
	fail    func(string)
}

func (b *boundedChild) OnStdout(fn func(string)) {
	b.raw.OnStdoutBytes(func(chunk []byte) {
		var failDetail string
		var outStr string
		b.mu.Lock()
		if b.failed {
			b.mu.Unlock()
			return
		}
		for _, c := range chunk {
			b.partial++
			if b.partial > 2<<20 {
				b.failed = true
				failDetail = "native output line exceeds limit"
				b.mu.Unlock()
				b.fail(failDetail)
				return
			}
			if c == '\n' {
				b.partial = 0
			}
		}
		data := append(b.pending, chunk...)
		b.pending = nil
		end := 0
		for end < len(data) {
			if !utf8.FullRune(data[end:]) {
				b.pending = append([]byte(nil), data[end:]...)
				break
			}
			r, n := utf8.DecodeRune(data[end:])
			if r == utf8.RuneError && n == 1 {
				b.failed = true
				failDetail = "invalid native UTF-8"
				b.mu.Unlock()
				b.fail(failDetail)
				return
			}
			end += n
		}
		if end > 0 {
			outStr = string(data[:end])
		}
		b.mu.Unlock()
		if outStr != "" {
			fn(outStr)
		}
	})
	b.raw.OnClose(func(*int, string) {
		b.mu.Lock()
		shouldFail := len(b.pending) > 0 && !b.failed
		if shouldFail {
			b.failed = true
		}
		b.mu.Unlock()
		if shouldFail {
			b.fail("truncated native UTF-8 at EOF")
		}
	})
}
