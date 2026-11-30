package codexrt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/codex"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
	"github.com/google/uuid"
)

type worker struct {
	mu                   sync.Mutex
	last                 *turn
	notify               func(cr.Event) error
	onTitle              func(string)
	child                *nodeproc.Child
	driver               *drivers.AppServerDriver
	sid, stderr, failure string
	permissionMode       string
	closed               chan struct{}
	closeOnce            sync.Once
	active               *turn
	completed, stopped   bool
	// methods records JSON-RPC methods the driver sent during recovery; ACK
	// evidence requires only initialize plus exactly one thread frame.
	methods map[string]bool
}

func appendCodexMcpArgs(args []string, servers []McpServerConfig) []string {
	for _, m := range servers {
		if m.Name == "" || m.Command == "" {
			continue
		}
		cmd, _ := json.Marshal(m.Command)
		mArgs, _ := json.Marshal(m.Args)
		k := "mcp_servers." + m.Name + "."
		args = append(args,
			"-c", k+"command="+string(cmd),
			"-c", k+"args="+string(mArgs),
			"-c", k+"startup_timeout_sec=20",
			"-c", k+"tool_timeout_sec=600",
		)
	}
	return args
}

func isReadOnlyContextMcpTool(server, tool string) bool {
	return server == "nomi-context" && (tool == "memory_search" || tool == "kb_search")
}

func isReadOnlyContextMcpToolName(name string) bool {
	return name == "nomi-context.memory_search" || name == "nomi-context.kb_search"
}

// officialArgs assembles the official app-server argv matching the selected permission policy.
// The subcommand "app-server" is always last.
func officialArgs(cfg Config) []string {
	permMode := effectivePermissionMode(cfg.PermissionMode)
	cliMode := toCliPermissionMode(permMode)
	prefix := []string{"-c", "analytics.enabled=false"}
	if permMode == "deny" {
		prefix = []string{"-s", "read-only", "-a", "never", "-c", "analytics.enabled=false"}
	}
	model := cfg.Model
	if model == "cli-default" {
		model = ""
	}
	if cfg.Source == "thirdParty" {
		args := append([]string{}, prefix...)
		if cfg.Effort != "" {
			args = append(args, "-c", `model_reasoning_effort="`+cfg.Effort+`"`)
		}
		permArgs, _ := codex.Permissions.Launch(cliMode, nil)
		args = append(args, permArgs...)
		args = append(args, cfg.ExtraArgs...)
		if model != "" && !cfg.ModelInConfig {
			args = append(args, "-c", `model="`+model+`"`)
		}
		args = appendCodexMcpArgs(args, cfg.McpServers)
		args = append(args, "app-server")
		return args
	}
	var modelPtr *string
	if model != "" {
		modelPtr = &model
	}
	var accountDir *string
	if cfg.Source != "local" && cfg.ConfigDir != "" {
		accountDir = &cfg.ConfigDir
	}
	launch := codex.OfficialLaunch(clisdk.LaunchContext{Cwd: cfg.Cwd, PermissionMode: cliMode, Model: modelPtr, AccountDir: accountDir})
	args := append([]string{}, prefix...)
	if cfg.Effort != "" {
		args = append(args, "-c", `model_reasoning_effort="`+cfg.Effort+`"`)
	}
	args = append(args, launch.Args...)
	args = append(args, cfg.ExtraArgs...)
	args = appendCodexMcpArgs(args, cfg.McpServers)
	args = append(args, "app-server")
	return args
}

// strippedEnv are credential/account overrides the official CLI must never
// inherit from the host environment. CODEX_HOME is re-set from OfficialLaunch.
var strippedEnv = []string{"OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_API_KEY", "CODEX_HOME"}

// officialEnv is the child environment: host env minus stripped keys, plus
// the OfficialLaunch env (CODEX_HOME = the bound config dir).
func officialEnv(cfg Config) []string {
	drop := map[string]bool{}
	for _, k := range cfg.StripEnv {
		drop[k] = true
	}
	for k := range cfg.ExtraEnv {
		drop[k] = true
	}
	var launchEnv *util.Obj
	if cfg.Source != "thirdParty" {
		model := cfg.Model
		if model == "cli-default" {
			model = ""
		}
		var modelPtr *string
		if model != "" {
			modelPtr = &model
		}
		var accountDir *string
		if cfg.Source != "local" && cfg.ConfigDir != "" {
			accountDir = &cfg.ConfigDir
		}
		launch := codex.OfficialLaunch(clisdk.LaunchContext{Cwd: cfg.Cwd, PermissionMode: toCliPermissionMode(effectivePermissionMode(cfg.PermissionMode)), Model: modelPtr, AccountDir: accountDir})
		for _, k := range strippedEnv {
			if cfg.Source == "local" && k == "CODEX_HOME" {
				continue
			}
			drop[k] = true
		}
		for _, k := range launch.Strip {
			drop[k] = true
		}
		if launch.Env != nil {
			for _, k := range launch.Env.Keys() {
				drop[k] = true
			}
			launchEnv = launch.Env
		}
	}
	env := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !drop[key] {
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
	return env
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

func (r *Runtime) spawn() *worker {
	cfg := r.config
	args := officialArgs(cfg)
	env := officialEnv(cfg)
	w := &worker{
		permissionMode: effectivePermissionMode(cfg.PermissionMode),
		closed:         make(chan struct{}),
		onTitle:        r.emitTitle,
	}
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
			c.OnClose(func(*int, string) { w.closeOnce.Do(func() { close(w.closed) }) })
			bounded := newBoundedChild(w, c)
			drv := drivers.NewAppServerDriver(drivers.AppServerDriverOptions{
				Child: bounded,
				Kill:  func(clisdk.ChildLike) { killGroup(c.Pid) },
				NewID: func() string { return uuid.NewString() },
				MapItem: func(phase string, item drivers.Json) []drivers.Json {
					w.inspectItem(phase, item)
					if item == nil {
						return nil
					}
					itemType, _ := item.Get("type").(string)
					isAgentMsg := itemType == "agentMessage"
					if isAgentMsg {
						if phase != "completed" {
							return nil
						}
						w.mu.Lock()
						hasText := w.active != nil && w.active.text != ""
						w.mu.Unlock()
						if hasText {
							return nil
						}
					}
					mapped := drivers.CodexExecItem(item)
					if mapped == nil {
						return nil
					}
					typ := "item.completed"
					if phase == "started" {
						typ = "item.started"
					}
					raw, err := json.Marshal(util.NewObj("type", typ, "item", mapped))
					if err != nil {
						return nil
					}
					evs := codex.ParseLine(string(raw))
					out := make([]drivers.Json, 0, len(evs))
					for _, ev := range evs {
						if ev.Get("type") == "done" {
							continue
						}
						out = append(out, ev)
					}
					return out
				},
			})
			drv.On(func(ev clisdk.SessionEvent) {
				if ev == nil {
					return
				}
				kind, _ := ev.Get("kind").(string)
				switch kind {
				case "harness":
					w.parsed(util.AsObj(ev.Get("event")))
				case "request":
					// Every JSON-RPC request id observed; recovery ACK requires that the
					// only frames sent were initialize followed by exactly one
					// thread/resume or thread/start.
					if m, _ := ev.Get("method").(string); m != "" {
						w.mu.Lock()
						if w.methods != nil {
							w.methods[m] = true
						}
						w.mu.Unlock()
					}
				case "permission":
					if w.permissionMode == "deny" {
						w.fail("unsupported native approval/question; never auto-approved")
						return
					}
					w.onPermission(ev)
				case "question":
					w.fail("unsupported native approval/question; never auto-approved")
				}
			})
			w.mu.Lock()
			w.driver = drv
			w.mu.Unlock()
		},
	})
	return w
}

func (w *worker) isFailed() bool {
	w.mu.Lock()
	failed := w.failure != ""
	w.mu.Unlock()
	return failed
}

func (w *worker) queueLocked(e cr.Event) string {
	t := w.active
	if t == nil {
		return ""
	}
	select {
	case t.events <- e:
		return ""
	default:
		return "native event queue exceeds limit"
	}
}

func codexApprovalToolName(method, summary string) string {
	switch method {
	case "item/commandExecution/requestApproval":
		return "bash"
	case "item/fileChange/requestApproval":
		return "apply_patch"
	default:
		if strings.TrimSpace(summary) != "" {
			return summary
		}
		return "codex"
	}
}

func (w *worker) onPermission(se clisdk.SessionEvent) {
	w.mu.Lock()
	failDetail := w.onPermissionLocked(se)
	w.mu.Unlock()
	if failDetail != "" {
		w.fail(failDetail)
	}
}

func (w *worker) onPermissionLocked(se clisdk.SessionEvent) string {
	t := w.active
	if t == nil || !t.started {
		return "unsolicited native permission outside active turn"
	}
	id := util.Str(se.Get("id"))
	if id == "" {
		return "native permission missing id"
	}
	if _, exists := t.approvals[id]; exists {
		return "duplicate native approval"
	}
	req := util.AsObj(se.Get("request"))
	summary := util.Str(req.Get("summary"))
	method := util.Str(req.Get("method"))
	if summary == "" {
		summary = "tool action"
	}
	toolName := codexApprovalToolName(method, summary)
	t.approvals[id] = req
	e := event(t, cr.EventApproval)
	e.ApprovalID = id
	e.ApprovalInfo = &cr.ApprovalInfo{
		ID:      id,
		Tool:    toolName,
		Summary: summary,
		Danger:  "destructive",
		Risk:    "high",
	}
	return w.queueLocked(e)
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
			// Order after the completed transition, with its OLD generation
			// token. A switch/cancel has already fenced it; otherwise observed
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

// inspectItem maps v2 ThreadItem types onto the official codex.ParseLine
// vocabulary and fails closed on tools that would need user approval.
func (w *worker) inspectItem(phase string, item drivers.Json) {
	if item == nil {
		return
	}
	var failDetail string
	w.mu.Lock()
	if w.failure == "" && w.active != nil {
		typ, _ := item.Get("type").(string)
		switch typ {
		case "userMessage":
			if phase == "completed" {
				if text, ok := item.Get("text").(string); ok && text == w.active.request.Plan.Payload {
					w.active.echoed = true
				}
			}
		case "collabAgentToolCall", "subAgentActivity", "subagent":
			failDetail = "unsupported native subagent/collab tool"
		case "commandExecution", "fileChange", "dynamicToolCall", "webSearch":
			if w.permissionMode == "deny" {
				failDetail = "unsupported native tool; never auto-approved"
			}
		case "mcpToolCall":
			if w.permissionMode == "deny" && !isReadOnlyContextMcpTool(util.Str(item.Get("server")), util.Str(item.Get("tool"))) {
				failDetail = "unsupported native tool; never auto-approved"
			}
		}
	}
	w.mu.Unlock()
	if failDetail != "" {
		w.fail(failDetail)
	}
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
	if util.Str(ev.Get("type")) == "session-info" {
		if t := strings.TrimSpace(util.Str(ev.Get("title"))); t != "" && w.onTitle != nil {
			return t, w.onTitle, ""
		}
		return "", nil, ""
	}
	t := w.active
	if t == nil || !t.started {
		// Idle-only select: events outside an active turn (late output after
		// cancel/switch/resolve) never mutate authority and never replay text.
		// During startup however, an explicit server error or a protocol-level
		// malformed line is a real failure and must not look like a timeout.
		if typ := util.Str(ev.Get("type")); typ == "error" || typ == "protocol-error" {
			return "", nil, "native server error before user input"
		}
		return "", nil, ""
	}
	typ := util.Str(ev.Get("type"))
	if t.terminal {
		return "", nil, ""
	}
	switch typ {
	case "error":
		msg := strings.TrimSpace(util.Str(ev.Get("message")))
		if msg == "" {
			msg = "native error event"
		}
		return "", nil, msg
	case "question", "agent":
		return "", nil, "native error or unsupported interactive/background capability"
	case "permission":
		t.unsupported = true
		return "", nil, "unsupported native approval/tool; never auto-approved"
	case "tool":
		name := util.Str(ev.Get("name"))
		if w.permissionMode == "deny" && !isReadOnlyContextMcpToolName(name) {
			t.unsupported = true
			return "", nil, "unsupported native approval/tool; never auto-approved"
		}
		if fd := w.clearTurnThinkingLocked(t, true); fd != "" {
			return "", nil, fd
		}
		id := util.Str(ev.Get("id"))
		if id == "" {
			id = util.Str(ev.Get("detail"))
		}
		if id == "" {
			id = name
		}
		if id != "" && name != "" {
			detail := util.Str(ev.Get("input"))
			if detail == "" {
				detail = util.Str(ev.Get("detail"))
			}
			textAt := util.UTF16Len(t.text)
			te := event(t, cr.EventTrace)
			te.Trace = &cr.TraceEntry{
				ID:      id,
				Kind:    "tool",
				Tool:    name,
				Summary: name,
				Detail:  detail,
				Output:  util.Str(ev.Get("output")),
				Status:  util.Str(ev.Get("status")),
				At:      time.Now().UnixMilli(),
				TextAt:  &textAt,
			}
			return "", nil, w.queueLocked(te)
		}
	case "done":
		_ = w.clearTurnThinkingLocked(t, false)
		t.terminal = true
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
	}
	return "", nil, ""
}

// boundedChild bounds raw output BEFORE the shared driver's splitter, decodes
// UTF-8 incrementally, and fails closed when startup answered with a JSON-RPC
// rejection (which the official transport would only see as a timeout). The
// wedged transport is never released: its queued requests must not reach the
// server. Pass-through never deadlocks (no uint8/string callbacks are
// registered on the raw child; only byte callbacks are).
type boundedChild struct {
	clisdk.ChildLike
	mu       sync.Mutex
	raw      *nodeproc.Child
	out      []byte
	outTotal int
	failed   bool
	w        *worker
}

func newBoundedChild(w *worker, raw *nodeproc.Child) *boundedChild {
	b := &boundedChild{ChildLike: clisdk.ProcChild{Child: raw}, raw: raw, w: w}
	raw.OnClose(func(*int, string) {
		b.mu.Lock()
		shouldFail := len(b.out) > 0 && !b.failed
		if shouldFail {
			b.failed = true
		}
		b.mu.Unlock()
		if shouldFail {
			w.fail("truncated native UTF-8 at EOF")
		}
	})
	return b
}

func (b *boundedChild) OnStdout(fn func(string)) {
	b.raw.OnStdoutBytes(func(chunk []byte) {
		b.mu.Lock()
		if b.failed {
			b.mu.Unlock()
			return
		}
		if b.out == nil {
			b.mu.Unlock()
			// Steady state: one pass-through per chunk, no extra copying.
			fn(string(chunk))
			return
		}
		// Buffered startup tail/remainder: re-examine complete lines only.
		b.out = append(b.out, chunk...)
		b.outTotal += len(chunk)
		if b.outTotal > 8<<20 {
			b.failed = true
			b.mu.Unlock()
			b.w.fail("native startup output exceeds limit")
			return
		}
		if completePrefix(b.out) < len(b.out) && !utf8.Valid(b.out) {
			// Let a split trailing rune arrive with the next chunk.
			if !utf8.Valid(b.out[:completePrefix(b.out)]) {
				b.failed = true
				b.mu.Unlock()
				b.w.fail("invalid native UTF-8")
				return
			}
		}
		var lines []string
		for {
			i := bytes.IndexByte(b.out, '\n')
			if i < 0 {
				break
			}
			lines = append(lines, string(b.out[:i]))
			b.out = b.out[i+1:]
		}
		if len(b.out) == 0 {
			b.outTotal = 0
		}
		b.mu.Unlock()

		for idx, line := range lines {
			if b.w.isFailed() {
				return
			}
			trimmed := strings.TrimSpace(line)
			leaving, failDetail := b.startupLineCheck(trimmed)
			if failDetail != "" {
				b.mu.Lock()
				b.failed = true
				b.mu.Unlock()
				b.w.fail(failDetail)
				return
			}
			if leaving || trimmed == "" || !strings.HasPrefix(trimmed, "{") {
				// Leaving startup or log/stub line: replay buffered frames
				// (driver splitter handles partial lines) and pass through from now on.
				var out []byte
				out = append(out, line...)
				out = append(out, '\n')
				for j := idx + 1; j < len(lines); j++ {
					out = append(out, lines[j]...)
					out = append(out, '\n')
				}
				b.mu.Lock()
				out = append(out, b.out...)
				b.out = nil
				b.outTotal = 0
				b.mu.Unlock()
				fn(string(out))
				return
			}
		}
	})
}

// completePrefix returns the length of the longest prefix that ends on a rune
// boundary (a trailing incomplete UTF-8 sequence is allowed to grow).
func completePrefix(data []byte) int {
	end := 0
	for end < len(data) {
		if !utf8.FullRune(data[end:]) {
			break
		}
		_, n := utf8.DecodeRune(data[end:])
		end += n
	}
	return end
}

// startupLineCheck validates one complete startup frame. Returns leaving=true when it
// is the first thread request frame (thread/resume or thread/start), or a non-empty failDetail.
func (b *boundedChild) startupLineCheck(trimmed string) (leaving bool, failDetail string) {
	if trimmed == "" {
		return false, ""
	}
	if strings.Contains(trimmed, `"method":"thread/resume"`) || strings.Contains(trimmed, `"method":"thread/start"`) {
		return true, ""
	}
	var msg struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if !strings.HasPrefix(trimmed, "{") || json.Unmarshal([]byte(trimmed), &msg) != nil {
		return false, "malformed native startup output"
	}
	if msg.Error != nil && msg.ID == nil && msg.Method != "" {
		return false, "native server rejected a startup frame: " + util.Str(msg.Error.Message)
	}
	return false, ""
}

func asNonNegFloat(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f >= 0
}

func asPosFloat(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f > 0
}

func buildTurnUsage(raw any, ctxTok, ctxWin *int64, costUsd *float64, durationMs int64) *cr.TurnUsage {
	u := util.AsObj(raw)
	out := &cr.TurnUsage{}
	hasMetric := false
	pickInt := func(dst **int64, keys ...string) {
		if u == nil {
			return
		}
		for _, k := range keys {
			if f, ok := asNonNegFloat(u.Get(k)); ok {
				v := int64(f)
				*dst = &v
				hasMetric = true
				return
			}
		}
	}
	pickInt(&out.InputTokens, "inputTokens", "input_tokens", "promptTokens", "prompt_tokens")
	pickInt(&out.OutputTokens, "outputTokens", "output_tokens", "completionTokens", "completion_tokens")
	pickInt(&out.CacheReadTokens, "cacheReadTokens", "cachedReadTokens", "cachedInputTokens", "cache_read_input_tokens", "cached_input_tokens", "cached_read_tokens")
	pickInt(&out.CacheWriteTokens, "cacheWriteTokens", "cachedWriteTokens", "cache_creation_input_tokens", "cache_write_tokens", "cached_write_tokens")
	pickInt(&out.ThoughtTokens, "thoughtTokens", "thought_tokens", "reasoningTokens", "reasoning_tokens")
	pickInt(&out.TotalTokens, "totalTokens", "total_tokens")
	pickInt(&out.ContextTokens, "contextTokens")
	if out.ContextTokens == nil && ctxTok != nil {
		v := *ctxTok
		out.ContextTokens = &v
		hasMetric = true
	}
	if u != nil {
		if f, ok := asPosFloat(u.Get("contextWindow")); ok {
			v := int64(f)
			out.ContextWindow = &v
			hasMetric = true
		}
	}
	if out.ContextWindow == nil && ctxWin != nil {
		v := *ctxWin
		out.ContextWindow = &v
		hasMetric = true
	}
	if u != nil {
		if f, ok := asNonNegFloat(u.Get("costUsd")); ok {
			v := f
			out.CostUsd = &v
			hasMetric = true
		}
	}
	if out.CostUsd == nil && costUsd != nil {
		v := *costUsd
		out.CostUsd = &v
		hasMetric = true
	}
	if !hasMetric {
		return nil
	}
	if durationMs > 0 {
		v := durationMs
		out.DurationMs = &v
	}
	return out
}
