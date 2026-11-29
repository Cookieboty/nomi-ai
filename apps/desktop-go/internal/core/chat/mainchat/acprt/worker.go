package acprt

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
	"github.com/google/uuid"
)

// CliTrap hooks spawned ACP subprocesses (nil disables tracing).
var CliTrap func(child clisdk.ChildLike, command string, args []string, tabID string)

type worker struct {
	mu                   sync.Mutex
	last                 *turn
	notify               func(cr.Event) error
	onTitle              func(string)
	onMode               func(string)
	onCommands           func([]cr.SlashCommandInfo)
	onModel              func(string, string)
	backendID            string
	child                *nodeproc.Child
	driver               *drivers.AcpDriver
	sid, stderr, failure string
	appliedModel         string
	appliedEffort        string
	effectiveModel       string
	unsupportedModes     map[string]bool
	closed               chan struct{}
	closeOnce            sync.Once
	active               *turn
	completed, stopped   bool
	modeSyncReady        bool
}

func officialLaunchFor(cfg Config) clisdk.AgentLaunch {
	impl := builtin.Impl(cfg.BackendID)
	if impl == nil || impl.Launch.Official == nil {
		return clisdk.AgentLaunch{Env: util.NewObj(), Strip: []string{}}
	}
	var accountDir *string
	if cfg.Source != "local" && (cfg.Source == "official" || builtin.WithAccounts(cfg.BackendID)) && cfg.ConfigDir != "" {
		dir := cfg.ConfigDir
		accountDir = &dir
	}
	var modelPtr *string
	if cfg.Model != "" && cfg.Model != "cli-default" {
		m := cfg.Model
		modelPtr = &m
	}
	return impl.Launch.Official(clisdk.LaunchContext{
		Cwd:            cfg.Cwd,
		PermissionMode: toCliPermissionMode(cfg.PermissionMode),
		Model:          modelPtr,
		AccountDir:     accountDir,
	})
}

func officialArgs(cfg Config) []string {
	args := append([]string{}, builtin.AcpArgs(cfg.BackendID)...)
	args = append(args, cli.AcpExtraArgs(cfg.BackendID, cfg.ExtraDirs)...)
	if len(cfg.ExtraArgs) > 0 {
		args = append(args, cfg.ExtraArgs...)
	}
	return args
}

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
		launch := officialLaunchFor(cfg)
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

func (r *Runtime) spawn() *worker {
	r.mu.Lock()
	cfg := r.config
	convID := r.token.ConversationID
	r.mu.Unlock()
	args := officialArgs(cfg)
	env := officialEnv(cfg)
	w := &worker{
		closed:           make(chan struct{}),
		onTitle:          r.emitTitle,
		onMode:           r.emitMode,
		onCommands:       r.emitCommands,
		onModel:          r.emitModel,
		backendID:        cfg.BackendID,
		unsupportedModes: map[string]bool{},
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
				if len(w.stderr)+len(chunk) > 8192 {
					w.stderr = "[truncated]"
				} else {
					w.stderr += chunk
				}
				w.mu.Unlock()
			})
			c.OnClose(func(*int, string) { w.closeOnce.Do(func() { close(w.closed) }) })
			child := clisdk.ProcChild{Child: c}
			if CliTrap != nil {
				tab := "managed:" + cfg.BackendID
				if convID != "" {
					tab = "managed:" + convID
				}
				CliTrap(child, cfg.Executable, args, tab)
			}
			driverOpts := drivers.AcpDriverOptions{
				Child:              child,
				Kill:               func(clisdk.ChildLike) { killGroup(c.Pid) },
				NewID:              func() string { return uuid.NewString() },
				RPC:                rpc.ConnectionOptions{TimeoutMessage: cli.AcpTimeoutMessageFor(cfg.BackendID)},
				DisableElicitation: cfg.OnQuestion == nil,
			}
			cli.ApplyAcpCapability(&driverOpts, cfg.BackendID)
			if cfg.OnQuestion == nil {
				driverOpts.DisableElicitation = true
			}
			drv := drivers.NewAcpDriver(driverOpts)
			drv.On(func(ev clisdk.SessionEvent) {
				if ev == nil {
					return
				}
				w.mu.Lock()
				failed := w.failure != ""
				onCommands := w.onCommands
				w.mu.Unlock()
				if failed {
					return
				}
				kind, _ := ev.Get("kind").(string)
				switch kind {
				case "harness":
					w.parsed(util.AsObj(ev.Get("event")))
				case "commands":
					if onCommands != nil {
						onCommands(parseSlashCommands(ev.Get("commands")))
					}
				case "permission":
					w.onPermission(ev)
				case "question":
					qid := util.Str(ev.Get("id"))
					if cfg.OnQuestion != nil && qid != "" {
						params := util.AsObj(ev.Get("params"))
						cfg.OnQuestion(qid, params, func(body *util.Obj, cancel bool) {
							drv.RespondQuestion(qid, body, cancel)
						})
						return
					}
					if qid != "" {
						drv.RespondQuestion(qid, nil, true)
					}
					w.fail("unsupported native question/elicitation")
				}
			})
			w.mu.Lock()
			w.driver = drv
			w.mu.Unlock()
		},
	})
	return w
}

func parseSlashCommands(raw any) []cr.SlashCommandInfo {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]cr.SlashCommandInfo, 0, len(arr))
	for _, item := range arr {
		o := util.AsObj(item)
		if o == nil {
			continue
		}
		name := strings.TrimSpace(util.Str(o.Get("name")))
		if name == "" {
			continue
		}
		out = append(out, cr.SlashCommandInfo{
			Name:        name,
			Description: strings.TrimSpace(util.Str(o.Get("description"))),
			Hint:        strings.TrimSpace(util.Str(o.Get("hint"))),
		})
	}
	return out
}

func briefApprovalTitle(kind, summary string) string {
	line := summary
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	line = strings.Join(strings.Fields(line), " ")
	runes := []rune(line)
	if len(runes) > 48 {
		return string(runes[:48]) + "…"
	}
	if line != "" {
		return line
	}
	if kind != "" {
		return kind
	}
	return "tool"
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
	if t == nil {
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
	toolName := strings.TrimSpace(util.Str(req.Get("toolName")))
	argsPreview := util.Str(req.Get("argsPreview"))
	if summary == "" {
		summary = "tool action"
	}
	if toolName == "" {
		toolName = briefApprovalTitle(strings.TrimSpace(util.Str(req.Get("kind"))), summary)
	}
	if strings.TrimSpace(argsPreview) == strings.TrimSpace(summary) {
		argsPreview = ""
	}
	var opts []cr.ApprovalOption
	if rawOpts, ok := req.Get("options").([]any); ok {
		for _, rawOpt := range rawOpts {
			o := util.AsObj(rawOpt)
			if o == nil {
				continue
			}
			oid := strings.TrimSpace(util.Str(o.Get("id")))
			if oid == "" {
				continue
			}
			opts = append(opts, cr.ApprovalOption{
				ID:   oid,
				Kind: strings.TrimSpace(util.Str(o.Get("kind"))),
				Name: strings.TrimSpace(util.Str(o.Get("name"))),
			})
		}
	}
	permKind := ""
	lowerTool := strings.ToLower(toolName)
	lowerSum := strings.ToLower(summary)
	if lowerTool == "exit_plan_mode" || lowerTool == "exitplanmode" || strings.Contains(lowerSum, "exit_plan_mode") || strings.Contains(lowerSum, "exit plan mode") {
		permKind = "approve-plan"
	}
	t.approvals[id] = summary
	e := event(t, cr.EventApproval)
	e.ApprovalID = id
	e.ApprovalInfo = &cr.ApprovalInfo{
		ID:          id,
		Kind:        permKind,
		Tool:        toolName,
		Summary:     summary,
		ArgsPreview: argsPreview,
		Risk:        "high",
		Options:     opts,
	}
	return w.queueLocked(e)
}

type parsedEffects struct {
	title      string
	onTitle    func(string)
	mode       string
	onMode     func(string)
	model      string
	effort     string
	onModel    func(string, string)
	failDetail string
}

func (w *worker) clearTurnThinkingLocked(t *turn) {
	if t == nil {
		return
	}
	t.clearThinking()
	t.thinkID = ""
	t.thinkText = ""
	t.thinkStart = 0
	t.thinkTextAt = 0
}

func (w *worker) parsed(ev *util.Obj) {
	if ev == nil {
		return
	}
	w.mu.Lock()
	eff := w.parsedLocked(ev)
	w.mu.Unlock()
	if eff.title != "" && eff.onTitle != nil {
		eff.onTitle(eff.title)
	}
	if eff.mode != "" && eff.onMode != nil {
		eff.onMode(eff.mode)
	}
	if (eff.model != "" || eff.effort != "") && eff.onModel != nil {
		eff.onModel(eff.model, eff.effort)
	}
	if eff.failDetail != "" {
		w.fail(eff.failDetail)
	}
}

func (w *worker) parsedLocked(ev *util.Obj) parsedEffects {
	var eff parsedEffects
	if ev == nil || w.failure != "" {
		return eff
	}
	typ := util.Str(ev.Get("type"))
	if typ == "session-info" {
		if title := strings.TrimSpace(util.Str(ev.Get("title"))); title != "" && w.onTitle != nil {
			eff.title = title
			eff.onTitle = w.onTitle
		}
		return eff
	}
	if typ == "status" {
		if pm := strings.TrimSpace(util.Str(ev.Get("permissionMode"))); pm != "" && w.onMode != nil && w.modeSyncReady {
			if mapped := toManagedPermissionMode(cli.FromCliPermissionMode(w.backendID, pm)); mapped != "" {
				eff.mode = mapped
				eff.onMode = w.onMode
			}
		}
	}
	if typ == "config-update" {
		m := strings.TrimSpace(util.Str(ev.Get("model")))
		ef := strings.TrimSpace(util.Str(ev.Get("effort")))
		if m != "" && m != "cli-default" {
			w.effectiveModel = m
		}
		if ef != "" {
			w.appliedEffort = ef
		}
		if (m != "" || ef != "") && w.onModel != nil {
			eff.model = m
			eff.effort = ef
			eff.onModel = w.onModel
		}
		return eff
	}
	t := w.active
	if t == nil {
		if w.completed && typ != "" && typ != "context" && typ != "thinking" && typ != "done" && typ != "status" && typ != "session-info" && typ != "plan" && typ != "plan-removed" && typ != "config-update" && typ != "notice" && typ != "agent-state" && typ != "agent" && typ != "agent-text" && typ != "agent-text-delta" {
			eff.failDetail = "unsolicited native output after completion"
		}
		return eff
	}
	if t.terminal {
		return eff
	}
	switch typ {
	case "text", "text-delta":
		prevLen := len(t.text)
		t.text = clisdk.AppendText(t.text, ev)
		if len(t.text) > 2<<20 {
			eff.failDetail = "native assistant output exceeds limit"
			return eff
		}
		if len(t.text) > prevLen {
			w.clearTurnThinkingLocked(t)
			t.pushStream(t.text[prevLen:], "", false)
		}
	case "thinking":
		if th := util.Str(ev.Get("text")); th != "" {
			t.pushStream("", th, true)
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
			te := event(t, cr.EventTrace)
			te.Trace = &cr.TraceEntry{
				ID:      t.thinkID,
				Kind:    "thinking",
				Detail:  t.thinkText,
				At:      t.thinkStart,
				EndedAt: now,
				TextAt:  &textAt,
			}
			eff.failDetail = w.queueLocked(te)
		}
	case "context":
		var tokPtr, winPtr *int64
		var costPtr *float64
		if f, ok := asNonNegFloat(ev.Get("tokens")); ok {
			v := int64(f)
			t.ctxTokens = &v
			tokPtr = &v
		}
		if f, ok := asPosFloat(ev.Get("window")); ok {
			v := int64(f)
			t.ctxWindow = &v
			winPtr = &v
		}
		if f, ok := asNonNegFloat(ev.Get("costUsd")); ok {
			v := f
			t.costUsd = &v
			costPtr = &v
		}
		if tokPtr != nil || winPtr != nil {
			ce := event(t, cr.EventContext)
			ce.ContextTokens = tokPtr
			ce.ContextWindow = winPtr
			ce.CostUsd = costPtr
			eff.failDetail = w.queueLocked(ce)
		}
	case "status":
		stKind := strings.TrimSpace(util.Str(ev.Get("kind")))
		if stKind == "compact" || stKind == "clear" || stKind == "working" || stKind == "blocked" || stKind == "retry" || stKind == "reconnect" {
			me := event(t, cr.EventMeta)
			me.Status = &cr.RuntimeStatus{
				Kind: stKind,
				Text: strings.TrimSpace(util.Str(ev.Get("text"))),
			}
			eff.failDetail = w.queueLocked(me)
		}
	case "notice":
		if txt := strings.TrimSpace(util.Str(ev.Get("text"))); txt != "" {
			tag := strings.TrimSpace(util.Str(ev.Get("tag")))
			if tag == "" {
				tag = "info"
			}
			me := event(t, cr.EventMeta)
			me.Notice = &cr.RuntimeNotice{
				Tag:  tag,
				Text: txt,
				At:   time.Now().UnixMilli(),
			}
			eff.failDetail = w.queueLocked(me)
		}
	case "session-info", "agent-state", "agent-text", "agent-text-delta":
	case "plan":
		w.clearTurnThinkingLocked(t)
		planID := strings.TrimSpace(util.Str(ev.Get("planId")))
		id := "plan:default"
		if planID != "" {
			id = "plan:" + planID
		}
		payload := util.NewObj()
		if entries := ev.Get("entries"); entries != nil {
			payload.Set("entries", entries)
		} else {
			payload.Set("entries", []any{})
		}
		if planID != "" {
			payload.Set("planId", planID)
		}
		if md := strings.TrimSpace(util.Str(ev.Get("markdown"))); md != "" {
			payload.Set("markdown", md)
		}
		if uri := strings.TrimSpace(util.Str(ev.Get("uri"))); uri != "" {
			payload.Set("uri", uri)
		}
		textAt := util.UTF16Len(t.text)
		te := event(t, cr.EventTrace)
		te.Trace = &cr.TraceEntry{
			ID:     id,
			Kind:   "plan",
			Detail: util.Stringify(payload),
			At:     time.Now().UnixMilli(),
			TextAt: &textAt,
		}
		eff.failDetail = w.queueLocked(te)
	case "plan-removed":
		planID := strings.TrimSpace(util.Str(ev.Get("planId")))
		id := "plan:default"
		if planID != "" {
			id = "plan:" + planID
		}
		te := event(t, cr.EventTrace)
		te.Trace = &cr.TraceEntry{
			ID:   id,
			Kind: "plan-removed",
			At:   time.Now().UnixMilli(),
		}
		eff.failDetail = w.queueLocked(te)
	case "agent":
		w.clearTurnThinkingLocked(t)
		aid := strings.TrimSpace(util.Str(ev.Get("id")))
		if aid != "" {
			st := strings.TrimSpace(util.Str(ev.Get("status")))
			if st == "" {
				st = "running"
			}
			summary := strings.TrimSpace(util.Str(ev.Get("label")))
			if summary == "" {
				summary = strings.TrimSpace(util.Str(ev.Get("agentType")))
			}
			detail := strings.TrimSpace(util.Str(ev.Get("summary")))
			if detail == "" {
				detail = strings.TrimSpace(util.Str(ev.Get("progress")))
			}
			textAt := util.UTF16Len(t.text)
			te := event(t, cr.EventTrace)
			te.Trace = &cr.TraceEntry{
				ID:      "agent:" + aid,
				Kind:    "agent",
				Tool:    "subagent",
				Summary: summary,
				Status:  st,
				Detail:  detail,
				At:      time.Now().UnixMilli(),
				TextAt:  &textAt,
			}
			eff.failDetail = w.queueLocked(te)
		}
	case "tool":
		w.clearTurnThinkingLocked(t)
		id := util.Str(ev.Get("detail"))
		name := util.Str(ev.Get("name"))
		status := util.Str(ev.Get("status"))
		if id == "" {
			id = name
		}
		if id != "" && name != "" {
			summary := util.Str(ev.Get("title"))
			if summary == "" {
				summary = name
			}
			textAt := util.UTF16Len(t.text)
			te := event(t, cr.EventTrace)
			te.Trace = &cr.TraceEntry{
				ID:      id,
				Kind:    "tool",
				Tool:    name,
				Summary: summary,
				Detail:  util.Str(ev.Get("input")),
				Output:  util.Str(ev.Get("output")),
				Status:  status,
				At:      time.Now().UnixMilli(),
				TextAt:  &textAt,
			}
			eff.failDetail = w.queueLocked(te)
		}
	case "done":
		w.clearTurnThinkingLocked(t)
		t.terminal = true
		if t.text == "" {
			t.text = util.Str(ev.Get("text"))
		}
	case "error":
		eff.failDetail = "native error or unsupported background capability"
	}
	return eff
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

func (w *worker) kill() {
	w.mu.Lock()
	child := w.child
	drv := w.driver
	w.mu.Unlock()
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
