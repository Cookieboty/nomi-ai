package claudert

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/google/uuid"
)

// Mutable adapter state is accessed under r.mu / w.mu. Product callbacks
// execute on the ordered consumer, NEVER under that lock or a factory lock.
type Runtime struct {
	mu      sync.Mutex
	config  Config
	worker  *worker
	token   cr.AttemptToken
	closed  bool
	titleMu sync.Mutex
	onTitle func(string)
}
type turn struct {
	finished               chan struct{}
	request                cr.RuntimeRequest
	events                 chan cr.Event
	uuid                   string
	echoed, acked, success bool
	terminal               bool
	text                   string
	approvals              map[string]*util.Obj
	approvalTools          map[string]string
	tools                  map[string]bool
	fgBashTasks            map[string]bool
	startedAt              time.Time
	streamMu               sync.Mutex
	pendingText            string
	pendingThinking        string
	pendingThinkTrace      *cr.TraceEntry
	thinkingActive         bool
	streamDirty            bool
	streamWake             chan struct{}
	thinkSeq               int
	thinkID                string
	thinkText              string
	thinkStart             int64
	thinkTextAt            int
	model                  string
	responseModel          string
	usage                  *cr.TurnUsage
	ctxTokens              *int64
	ctxWindow              *int64
	costUsd                *float64
	lastRetryError         string
}

func cloneTraceEntry(tr *cr.TraceEntry) *cr.TraceEntry {
	if tr == nil {
		return nil
	}
	cp := *tr
	if tr.TextAt != nil {
		v := *tr.TextAt
		cp.TextAt = &v
	}
	return &cp
}

func (t *turn) pushStream(textDelta, thinkingDelta string, thinking bool, thinkTrace ...*cr.TraceEntry) {
	if t == nil {
		return
	}
	t.streamMu.Lock()
	if textDelta != "" {
		t.pendingText += textDelta
	}
	if thinkingDelta != "" {
		t.pendingThinking += thinkingDelta
	}
	if len(thinkTrace) > 0 && thinkTrace[0] != nil {
		t.pendingThinkTrace = cloneTraceEntry(thinkTrace[0])
	}
	t.thinkingActive = thinking
	t.streamDirty = true
	t.streamMu.Unlock()
	select {
	case t.streamWake <- struct{}{}:
	default:
	}
}

func (t *turn) clearThinking(finalTrace ...*cr.TraceEntry) {
	if t == nil {
		return
	}
	t.streamMu.Lock()
	wake := false
	if len(finalTrace) > 0 && finalTrace[0] != nil {
		t.pendingThinkTrace = cloneTraceEntry(finalTrace[0])
		t.streamDirty = true
		wake = true
	} else if t.pendingThinkTrace != nil {
		t.pendingThinkTrace = nil
	}
	if t.thinkingActive {
		t.thinkingActive = false
		t.streamDirty = true
		wake = true
	}
	t.streamMu.Unlock()
	if wake {
		select {
		case t.streamWake <- struct{}{}:
		default:
		}
	}
}

func (t *turn) drainStream() (text, thinking string, thinkingActive bool, thinkTrace *cr.TraceEntry, ok bool) {
	if t == nil {
		return "", "", false, nil, false
	}
	t.streamMu.Lock()
	if !t.streamDirty {
		t.streamMu.Unlock()
		return "", "", false, nil, false
	}
	text = t.pendingText
	thinking = t.pendingThinking
	thinkTrace = cloneTraceEntry(t.pendingThinkTrace)
	t.pendingText = ""
	t.pendingThinking = ""
	t.pendingThinkTrace = nil
	thinkingActive = t.thinkingActive
	t.streamDirty = false
	t.streamMu.Unlock()
	return text, thinking, thinkingActive, thinkTrace, true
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

func (r *Runtime) SetTitleHandler(fn func(string)) {
	r.titleMu.Lock()
	r.onTitle = fn
	r.titleMu.Unlock()
}

func (r *Runtime) emitTitle(raw string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	r.titleMu.Lock()
	fn := r.onTitle
	r.titleMu.Unlock()
	if fn != nil {
		go fn(trimmed)
	}
}

// NativeSessionMeta reports the active Claude session id and isolated CLAUDE_CONFIG_DIR
// outside runtime/worker locks.
func (r *Runtime) NativeSessionMeta() (sessionID, configDir string) {
	r.mu.Lock()
	w := r.worker
	configDir = r.config.ConfigDir
	r.mu.Unlock()
	if w != nil {
		w.mu.Lock()
		sessionID = w.sid
		w.mu.Unlock()
	}
	return sessionID, configDir
}

func (r *Runtime) Capabilities() cr.Capabilities {
	computerBridge := cr.BridgeState{Status: "unsupported", Detail: "Official Claude profile runs native tools via selected permission policy; Nomi computer-use tools disabled unless explicit computer bridge is attached"}
	mcpBridge := cr.BridgeState{Status: "unsupported", Detail: "Strict empty MCP config unless explicit computer bridge is attached"}
	if r.config.ComputerMcp != nil && r.config.ComputerMcp.Name != "" {
		computerBridge = cr.BridgeState{Status: "bridged", Detail: "Nomi computer-use MCP bridged with host permission broker"}
		mcpBridge = cr.BridgeState{Status: "bridged", Detail: "Only Nomi computer-use MCP server attached; user MCP settings remain isolated"}
	}
	return cr.Capabilities{
		Resume:          true,
		Cancel:          true,
		Approval:        true,
		PermissionModes: PermissionModes(),
		Budget:          cr.DefaultHandoffBudget,
		RequestBudget:   cr.DefaultStreamRequestBudget,
		Degraded: []string{
			"Experimental official Claude profile: executable present; version and login not probed",
			"Warm-process resume only; cold --resume has no proven pre-prompt context acknowledgement and fails closed",
			"Native permission mode matches selected product policy (default auto; read-only plan restricts tools to Read/Glob/Grep); interactive approvals route via Nomi",
			"No Nomi computer/MCP/persona/memory/knowledge/skills/attachment bridge; customization discovery disabled; managed policy may still apply",
			"Assistant text is buffered until a successful native result; no reasoning or native tool state is transferred",
		},
		Bridges: &cr.CapabilityBridges{
			Computer:    computerBridge,
			MCP:         mcpBridge,
			Persona:     cr.BridgeState{Status: "degraded", Detail: "Runs official CLI without injecting Nomi persona prompts"},
			Memory:      cr.BridgeState{Status: "degraded", Detail: "Conversation history is synced via delta/full handoff only; Nomi memory store is not shared"},
			Knowledge:   cr.BridgeState{Status: "unsupported", Detail: "Nomi knowledge base is not mounted into Claude Code"},
			Skills:      cr.BridgeState{Status: "degraded", Detail: "Host customization discovery (--setting-sources \"\") is disabled; Nomi skills are not bridged"},
			Attachments: cr.BridgeState{Status: "unsupported", Detail: "Image attachments cannot be bridged in official Claude profile"},
		},
	}
}
func (r *Runtime) Recover(ctx context.Context, q cr.RecoveryRequest) cr.RecoveryResult {
	r.mu.Lock()
	r.token = q.Token
	w := r.worker
	closed := r.closed
	r.mu.Unlock()
	if closed || ctx.Err() != nil {
		return cr.RecoveryResult{Kind: cr.RecoveryError, Detail: "Claude owner closed before preparation"}
	}
	var warm bool
	var warmSID string
	if w != nil {
		w.mu.Lock()
		completed := w.completed
		failure := w.failure
		drv := w.driver
		sid := w.sid
		w.mu.Unlock()
		warm = completed && failure == "" && drv != nil && !drv.Closed() && q.Previous.ID != "" && sid == q.Previous.NativeSessionID
		warmSID = sid
	}
	if warm {
		return cr.RecoveryResult{Kind: cr.RecoveryResumed, NativeSessionID: warmSID, Detail: "same confirmed native process and immutable binding"}
	}
	if w != nil && !stop(ctx, w) {
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "old native process termination unconfirmed"}
	}
	old := q.Previous.NativeSessionID
	sid := uuid.NewString()
	if old != "" {
		sid = old
	}
	w, err := r.prepare(ctx, sid, old != "")
	if old != "" {
		// Initialization/session_id alone can silently start a NEW context. Never
		// feed a delta or the current request to such an unproven cold resume.
		stopped := stop(ctx, w)
		var missing bool
		if w != nil {
			w.mu.Lock()
			child := w.child
			stderr := w.stderr
			w.mu.Unlock()
			if child != nil {
				code := child.ExitCode()
				missing = code != nil && *code == 1 && strings.TrimSpace(stderr) == "No conversation found with session ID: "+old
			}
		}
		if err == nil || !stopped || !missing {
			return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "cold native resumption not proven; NO user input sent; explicit stop/new decision required"}
		}
		sid = uuid.NewString()
		w, err = r.prepare(ctx, sid, false)
	}
	if err != nil {
		stopped := stop(ctx, w)
		var failure, stderr string
		if w != nil {
			w.mu.Lock()
			failure = w.failure
			stderr = w.stderr
			w.mu.Unlock()
		}
		if stopped {
			msg := "official CLI startup/initialization failed before user input"
			if detail := formatFailureDetail(failure, err, stderr, ""); detail != "" {
				msg += ": " + detail
			}
			return cr.RecoveryResult{Kind: cr.RecoveryError, Detail: msg}
		}
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "CLI startup termination unconfirmed"}
	}
	kind := cr.RecoveryNew
	if old != "" {
		kind = cr.RecoveryFallback
	}
	return cr.RecoveryResult{Kind: kind, NativeSessionID: sid, Detail: "initialized official transport; native identity will be checked before delivery ACK"}
}
func (r *Runtime) prepare(ctx context.Context, sid string, resume bool) (*worker, error) {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return nil, errors.New("owner closed")
	}
	w := r.spawn(sid, resume)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = stop(context.Background(), w)
		return nil, errors.New("owner closed")
	}
	r.worker = w
	r.mu.Unlock()
	w.mu.Lock()
	drv := w.driver
	w.mu.Unlock()
	if drv == nil {
		return w, errors.New("driver unavailable")
	}
	init := drv.Control(util.NewObj("subtype", "initialize"))
	if init == nil {
		return w, errors.New("driver unavailable")
	}
	select {
	case <-init.Done():
		_, err := init.Wait()
		if err != nil {
			return w, err
		}
	case <-ctx.Done():
		return w, ctx.Err()
	}
	w.mu.Lock()
	failure := w.failure
	w.mu.Unlock()
	if failure != "" {
		return w, errors.New("native protocol invalid")
	}
	return w, nil
}
func (r *Runtime) Start(ctx context.Context, q cr.RuntimeRequest, accept func(cr.Event) error) cr.SubmitResult {
	t := &turn{
		request:       q,
		events:        make(chan cr.Event, 256),
		finished:      make(chan struct{}),
		approvals:     map[string]*util.Obj{},
		approvalTools: map[string]string{},
		tools:         map[string]bool{},
		fgBashTasks:   map[string]bool{},
		streamWake:    make(chan struct{}, 1),
		startedAt:     time.Now(),
	}
	r.mu.Lock()
	closed := r.closed
	w := r.worker
	owns := r.token == q.Token
	cfgModel := r.config.Model
	r.mu.Unlock()
	if closed || ctx.Err() != nil || w == nil || !owns {
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native transport not ready; no user frame queued"}
	}
	w.mu.Lock()
	drv := w.driver
	failed := w.failure != ""
	busy := w.active != nil
	sidMatch := w.sid == q.NativeSessionID
	w.mu.Unlock()
	if failed || busy || !sidMatch || drv == nil || drv.Closed() {
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native transport not ready; no user frame queued"}
	}
	w.mu.Lock()
	if w.failure != "" || w.active != nil || w.sid != q.NativeSessionID || w.driver == nil {
		w.mu.Unlock()
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native transport not ready; no user frame queued"}
	}
	w.active = t
	w.last = t
	w.notify = nil
	w.completed = false
	drv = w.driver
	w.mu.Unlock()

	p := drv.Send(clisdk.TurnInput{Text: q.Plan.Payload})
	if p == nil {
		w.mu.Lock()
		if w.active == t {
			w.active = nil
		}
		w.mu.Unlock()
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native transport not ready; no user frame queued"}
	}
	// Cancellation closes the entire isolated process group, not merely the
	// driver's interrupt acknowledgement. Stop evidence is checked by Cancel.
	unwatch := context.AfterFunc(ctx, func() { w.kill() })
	go func() {
		defer close(t.finished)
		defer unwatch()
		for {
			select {
			case e := <-t.events:
				if err := accept(e); err != nil {
					w.fail("product rejected native event")
					return
				}
			case <-t.streamWake:
				if stText, stThink, thActive, thTrace, ok := t.drainStream(); ok {
					se := event(t, cr.EventStream)
					se.Text = stText
					se.Thinking = stThink
					se.ThinkingActive = thActive
					if accept(se) != nil {
						w.fail("product rejected native stream event")
						return
					}
					if thTrace != nil {
						te := event(t, cr.EventTrace)
						te.Trace = thTrace
						if accept(te) != nil {
							w.fail("product rejected native trace event")
							return
						}
					}
				}
			case <-p.Done():
				if stText, stThink, thActive, thTrace, ok := t.drainStream(); ok {
					se := event(t, cr.EventStream)
					se.Text = stText
					se.Thinking = stThink
					se.ThinkingActive = thActive
					if accept(se) != nil {
						w.fail("product rejected native stream event")
						return
					}
					if thTrace != nil {
						te := event(t, cr.EventTrace)
						te.Trace = thTrace
						if accept(te) != nil {
							w.fail("product rejected native trace event")
							return
						}
					}
				}
				// Drain earlier delivery/approval events before the terminal transition.
				for {
					select {
					case e := <-t.events:
						if accept(e) != nil {
							w.fail("product rejected native event")
							return
						}
					default:
						goto drained
					}
				}
			drained:
				res, err := p.Wait()
				var text, modelName, responseModel, failure, stderr, retryErr string
				var good, acked bool
				var usage *cr.TurnUsage
				durationMs := time.Since(t.startedAt).Milliseconds()
				w.mu.Lock()
				good = err == nil && w.failure == "" && ctx.Err() == nil && t.success && len(t.approvals) == 0 && len(t.tools) == 0
				text = t.text
				acked = t.acked
				failure = w.failure
				stderr = w.stderr
				retryErr = t.lastRetryError
				if good {
					modelName = t.model
					if modelName == "" && cfgModel != "" && cfgModel != "cli-default" {
						modelName = cfgModel
					}
					responseModel = t.responseModel
					usage = t.usage
					if usage == nil {
						var rawUsage any
						if res != nil {
							rawUsage = res.Get("usage")
						}
						usage = buildTurnUsage(rawUsage, t.ctxTokens, t.ctxWindow, t.costUsd, durationMs)
					} else {
						if usage.ContextTokens == nil && t.ctxTokens != nil {
							v := *t.ctxTokens
							usage.ContextTokens = &v
						}
						if usage.ContextWindow == nil && t.ctxWindow != nil {
							v := *t.ctxWindow
							usage.ContextWindow = &v
						}
						if usage.CostUsd == nil && t.costUsd != nil {
							v := *t.costUsd
							usage.CostUsd = &v
						}
						if usage.DurationMs == nil && durationMs > 0 {
							v := durationMs
							usage.DurationMs = &v
						}
					}
				}
				w.mu.Unlock()
				if failure == "" {
					if ctx.Err() != nil {
						failure = ctx.Err().Error()
					} else {
						failure = retryErr
					}
				}
				e := event(t, cr.EventFailed)
				e.Detail = formatFailureDetail(failure, err, stderr, "native turn failed/terminated without a validated success result; no automatic replay")
				if good {
					// A successful result is delivery evidence even when this CLI version
					// omits replay-user-messages. Never ACK just because stdin accepted bytes.
					if !acked {
						a := event(t, cr.EventDelivered)
						a.Delivery = cr.Delivery{PlanID: q.Plan.ID, NativeSessionID: q.NativeSessionID, Kind: cr.DeliveredFull}
						if accept(a) != nil {
							w.fail("product rejected delivery")
							return
						}
					}
					if text != "" {
						a := event(t, cr.EventText)
						a.Text = text
						if accept(a) != nil {
							w.fail("product rejected text")
							return
						}
					}
					// Session cancels an idle completed attempt context. Remove ONLY
					// this turn's watcher before publishing that transition;
					// factory ownership still closes the warm process on release.
					stoppedWatch := unwatch()
					var lateFailure, lateStderr string
					w.mu.Lock()
					if w.failure != "" {
						good = false
						lateFailure = w.failure
						lateStderr = w.stderr
					} else if !stoppedWatch && ctx.Err() != nil {
						good = false
						lateFailure = ctx.Err().Error()
						lateStderr = w.stderr
					} else {
						w.completed = true
						w.active = nil
					}
					w.mu.Unlock()
					if !good {
						e.Detail = formatFailureDetail(lateFailure, err, lateStderr, e.Detail)
					} else {
						e = event(t, cr.EventCompleted)
						e.Work = cr.Activity{Known: true}
						e.Model = modelName
						e.ResponseModel = responseModel
						e.DurationMs = durationMs
						e.Usage = usage
					}
				}
				accepted := accept(e) == nil
				if !good || !accepted {
					w.fail("native completion unconfirmed")
					return
				}
				w.mu.Lock()
				if w.failure == "" && w.active == nil && w.last == t && w.completed {
					w.notify = accept
				}
				w.mu.Unlock()
				return
			}
		}
	}()
	return cr.SubmitResult{Kind: cr.SubmitAccepted}
}
func event(t *turn, k cr.EventKind) cr.Event {
	return cr.Event{Token: t.request.Token, NativeSessionID: t.request.NativeSessionID, Kind: k}
}

func isKillFalloutErr(msg string) bool {
	return msg == "process exited" || msg == "signal: killed" || msg == "exit code -1"
}

func clipCompactStderr(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[truncated]" {
		return ""
	}
	compact := strings.Join(strings.Fields(trimmed), " ")
	runes := []rune(compact)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return compact
}

func formatFailureDetail(failure string, err error, stderr string, fallback string) string {
	var parts []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, prev := range parts {
			if prev == s || strings.Contains(prev, s) {
				return
			}
		}
		parts = append(parts, s)
	}
	add(failure)
	if err != nil {
		errMsg := strings.TrimSpace(err.Error())
		if failure == "" || !isKillFalloutErr(errMsg) {
			add(errMsg)
		}
	}
	add(clipCompactStderr(stderr, 400))
	if len(parts) == 0 {
		return fallback
	}
	return strings.Join(parts, "; ")
}
func (r *Runtime) Cancel(ctx context.Context, token cr.AttemptToken) cr.CancelResult {
	r.mu.Lock()
	w := r.worker
	owns := r.token == token
	r.mu.Unlock()
	if !owns || w == nil {
		return cr.CancelResult{Kind: cr.CancelUnknown, Detail: "no owned native process stop evidence"}
	}
	if stop(ctx, w) {
		return cr.CancelResult{Kind: cr.CancelStopped, Work: cr.Activity{Known: true}}
	}
	return cr.CancelResult{Kind: cr.CancelUnknown, Detail: "native process group termination unconfirmed"}
}
func (r *Runtime) Approve(ctx context.Context, a cr.ApprovalDecision) error {
	r.mu.Lock()
	closed := r.closed
	w := r.worker
	r.mu.Unlock()
	if ctx.Err() != nil || closed || w == nil {
		return cr.ErrStaleEvent
	}
	w.mu.Lock()
	if w.active == nil || w.active.request.Token != a.Token || w.sid != a.NativeSessionID || w.failure != "" || w.driver == nil {
		w.mu.Unlock()
		return cr.ErrStaleEvent
	}
	t := w.active
	input, ok := t.approvals[a.ApprovalID]
	if !ok {
		w.mu.Unlock()
		return cr.ErrStaleEvent
	}
	delete(t.approvals, a.ApprovalID)
	drv := w.driver
	w.mu.Unlock()
	answer := util.NewObj("decision", "deny")
	if fb := strings.TrimSpace(a.Feedback); fb != "" {
		answer.Set("message", fb)
	}
	if a.Allow {
		answer = util.NewObj("decision", "allow", "updatedInput", input)
	}
	if drv.RespondPermission(a.ApprovalID, answer) {
		return nil
	}
	w.mu.Lock()
	if w.active == t {
		t.approvals[a.ApprovalID] = input
	}
	w.mu.Unlock()
	return cr.ErrStaleEvent
}
func (r *Runtime) close() {
	r.titleMu.Lock()
	r.onTitle = nil
	r.titleMu.Unlock()
	r.mu.Lock()
	r.closed = true
	w := r.worker
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = stop(ctx, w)
}
func stop(ctx context.Context, w *worker) bool {
	if w == nil {
		return true
	}
	w.mu.Lock()
	child := w.child
	stopped := w.stopped
	w.mu.Unlock()
	if stopped {
		return true
	}
	w.kill()
	var pid int
	if child != nil {
		pid = child.Pid
	}
	if pid <= 0 {
		return true
	}
	closedCh := w.closed
	exited := false
	select {
	case <-closedCh:
		exited = true
		closedCh = nil
	default:
	}
	if exited && groupGone(pid) {
		w.mu.Lock()
		w.stopped = true
		w.mu.Unlock()
		return true
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-closedCh:
			exited = true
			closedCh = nil
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-tick.C:
		}
		if exited && groupGone(pid) {
			w.mu.Lock()
			w.stopped = true
			w.mu.Unlock()
			return true
		}
	}
}
