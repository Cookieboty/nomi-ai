package dshrt

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/dsh"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
	"github.com/google/uuid"
)

// Mutable adapter state is accessed under r.mu / w.mu. Product callbacks
// execute on the ordered consumer, NEVER under that lock or a factory lock.
type Runtime struct {
	mu            sync.Mutex
	config        Config
	identity      cr.NativeIdentity
	env           cr.CompatibilityKey
	worker        *worker
	token         cr.AttemptToken
	closed        bool
	titleMu       sync.Mutex
	onTitle       func(string)
	lastNativeSID string
}

type worker struct {
	mu        sync.Mutex
	child     *nodeproc.Child
	closed    chan struct{}
	closeOnce sync.Once
	stderr    string
	failure   string
	stopped   bool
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
		msg := strings.TrimSpace(err.Error())
		if failure == "" || (msg != "process exited" && msg != "signal: killed" && msg != "exit code -1") {
			add(msg)
		}
	}
	if trimmed := strings.TrimSpace(stderr); trimmed != "" && trimmed != "[truncated]" {
		compact := strings.Join(strings.Fields(trimmed), " ")
		runes := []rune(compact)
		if len(runes) > 400 {
			compact = string(runes[:400]) + "..."
		}
		add(compact)
	}
	if len(parts) == 0 {
		return fallback
	}
	return strings.Join(parts, "; ")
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

// NativeSessionMeta reports the latest dsh session id captured from stream output
// and isolated DSH_HOME config directory without mutating bound conversationruntime IDs.
func (r *Runtime) NativeSessionMeta() (sessionID, configDir string) {
	r.titleMu.Lock()
	sessionID = r.lastNativeSID
	r.titleMu.Unlock()
	configDir = r.config.ConfigDir
	return sessionID, configDir
}

func (r *Runtime) target() cr.Target {
	return cr.Target{Runtime: r, Identity: r.identity, Env: r.env, Effort: r.config.Effort}
}

func (r *Runtime) Capabilities() cr.Capabilities {
	name := builtin.FullName(r.config.BackendID)
	if name == "" {
		name = r.config.BackendID
	}
	return cr.Capabilities{
		Resume:          false,
		Cancel:          true,
		Approval:        false,
		PermissionModes: PermissionModes(r.config.BackendID),
		Budget:          60000,
		Degraded: []string{
			"Experimental headless " + name + " profile: executable present; version and provider configuration not probed",
			"Stateless per-turn exec (DSH_PERMISSION_MODE follows selected permission mode); history stays synced via bounded handoff",
			"No interactive approvals, subagents, Nomi computer/MCP/persona/memory/knowledge/skills/attachment bridge",
		},
		Bridges: &cr.CapabilityBridges{
			Computer:    cr.BridgeState{Status: "unsupported", Detail: name + " runs read-only headless without Nomi computer-use tools"},
			MCP:         cr.BridgeState{Status: "unsupported", Detail: "Nomi MCP servers are not mounted into headless " + name},
			Persona:     cr.BridgeState{Status: "degraded", Detail: "Headless " + name + " does not inject Nomi persona prompts"},
			Memory:      cr.BridgeState{Status: "degraded", Detail: "Conversation history is synced via bounded handoff; Nomi memory store is not shared"},
			Knowledge:   cr.BridgeState{Status: "unsupported", Detail: "Nomi knowledge base is not mounted into " + name},
			Skills:      cr.BridgeState{Status: "unsupported", Detail: "Nomi skills are not bridged into headless " + name},
			Attachments: cr.BridgeState{Status: "unsupported", Detail: "Image attachments are unsupported in " + name + " headless profile"},
		},
	}
}

func (r *Runtime) Recover(ctx context.Context, q cr.RecoveryRequest) cr.RecoveryResult {
	r.mu.Lock()
	r.token = q.Token
	closed := r.closed
	old := r.worker
	r.mu.Unlock()
	if closed || ctx.Err() != nil {
		return cr.RecoveryResult{Kind: cr.RecoveryError, Detail: builtin.FullName(r.config.BackendID) + " owner closed before preparation"}
	}
	if old != nil && !stop(ctx, old) {
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "previous headless process termination unconfirmed"}
	}
	return cr.RecoveryResult{
		Kind:            cr.RecoveryNew,
		NativeSessionID: "dsh-" + uuid.NewString(),
		Detail:          "stateless read-only headless session prepared with bounded handoff",
	}
}

func leadSpace(p string) string {
	if strings.HasPrefix(p, "-") {
		return " " + p
	}
	return p
}

func execEnv(cfg Config) []string {
	homeEnv := builtin.HomeEnv(cfg.BackendID)
	drop := map[string]bool{"DSH_PERMISSION_MODE": true}
	if homeEnv != "" && cfg.Source != "local" {
		drop[homeEnv] = true
	}
	for _, k := range cfg.StripEnv {
		drop[k] = true
	}
	for k := range cfg.ExtraEnv {
		drop[k] = true
	}
	env := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if drop[key] {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "DSH_PERMISSION_MODE="+dshPermissionEnv(cfg.PermissionMode))
	if homeEnv != "" && cfg.ConfigDir != "" && cfg.Source != "thirdParty" && cfg.Source != "local" {
		if _, ok := cfg.ExtraEnv[homeEnv]; !ok {
			env = append(env, homeEnv+"="+cfg.ConfigDir)
		}
	}
	for k, v := range cfg.ExtraEnv {
		env = append(env, k+"="+v)
	}
	return env
}

func (r *Runtime) Start(ctx context.Context, q cr.RuntimeRequest, accept func(cr.Event) error) cr.SubmitResult {
	cfg := r.config
	args := append(append([]string{"--profile", "headless"}, cfg.ExtraArgs...), "--json", leadSpace(q.Plan.Payload))
	env := execEnv(cfg)
	var w *worker
	events := make(chan cr.Event, 512)
	doneCh := make(chan error, 1)

	var (
		text            string
		completed       bool
		exitCode        *int
		procErr         error
		streamMu          sync.Mutex
		pendingText       string
		pendingThinking   string
		pendingThinkTrace *cr.TraceEntry
		thinkingActive    bool
		streamDirty       bool
		thinkSeq          int
		thinkID           string
		thinkText         string
		thinkStart        int64
		thinkTextAt       int
		turnModel         string
		turnUsage         *cr.TurnUsage
		ctxTokens         *int64
		ctxWindow         *int64
		costUsd           *float64
	)
	cloneTrace := func(tr *cr.TraceEntry) *cr.TraceEntry {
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
	streamWake := make(chan struct{}, 1)
	startedAt := time.Now()
	pushStream := func(textDelta, thinkingDelta string, thinking bool, thinkTrace ...*cr.TraceEntry) {
		streamMu.Lock()
		if textDelta != "" {
			pendingText += textDelta
		}
		if thinkingDelta != "" {
			pendingThinking += thinkingDelta
		}
		if len(thinkTrace) > 0 && thinkTrace[0] != nil {
			pendingThinkTrace = cloneTrace(thinkTrace[0])
		}
		thinkingActive = thinking
		streamDirty = true
		streamMu.Unlock()
		select {
		case streamWake <- struct{}{}:
		default:
		}
	}
	clearThinking := func(finalTrace ...*cr.TraceEntry) {
		streamMu.Lock()
		wake := false
		if len(finalTrace) > 0 && finalTrace[0] != nil {
			pendingThinkTrace = cloneTrace(finalTrace[0])
			streamDirty = true
			wake = true
		} else if pendingThinkTrace != nil {
			pendingThinkTrace = nil
		}
		if thinkingActive {
			thinkingActive = false
			streamDirty = true
			wake = true
		}
		streamMu.Unlock()
		if wake {
			select {
			case streamWake <- struct{}{}:
			default:
			}
		}
	}
	drainStream := func() (stText, stThink string, thActive bool, thTrace *cr.TraceEntry, ok bool) {
		streamMu.Lock()
		if !streamDirty {
			streamMu.Unlock()
			return "", "", false, nil, false
		}
		stText = pendingText
		stThink = pendingThinking
		thTrace = cloneTrace(pendingThinkTrace)
		pendingText = ""
		pendingThinking = ""
		pendingThinkTrace = nil
		thActive = thinkingActive
		streamDirty = false
		streamMu.Unlock()
		return stText, stThink, thActive, thTrace, true
	}
	consumeThinkingLocked := func() *cr.TraceEntry {
		var finalTrace *cr.TraceEntry
		if thinkID != "" && thinkText != "" {
			at := thinkTextAt
			finalTrace = &cr.TraceEntry{
				ID:      thinkID,
				Kind:    "thinking",
				Detail:  thinkText,
				At:      thinkStart,
				EndedAt: time.Now().UnixMilli(),
				TextAt:  &at,
			}
		}
		thinkID = ""
		thinkText = ""
		thinkStart = 0
		thinkTextAt = 0
		return finalTrace
	}

	r.mu.Lock()
	if r.closed || ctx.Err() != nil || r.token != q.Token {
		r.mu.Unlock()
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "headless runtime not ready"}
	}
	w = &worker{closed: make(chan struct{})}
	r.worker = w
	r.mu.Unlock()

	r.titleMu.Lock()
	r.lastNativeSID = ""
	r.titleMu.Unlock()

	splitter := &clisdk.LineSplitter{}
	parse := dsh.NewParser()
	handleLine := func(line string) {
		w.mu.Lock()
		failed := w.failure != ""
		w.mu.Unlock()
		if strings.TrimSpace(line) == "" || failed {
			return
		}
		for _, ev := range parse(line) {
			typ := util.Str(ev.Get("type"))
			switch typ {
			case "text", "text-delta":
				w.mu.Lock()
				prevLen := len(text)
				text = clisdk.AppendText(text, ev)
				newLen := len(text)
				var delta string
				var closedTrace *cr.TraceEntry
				if newLen > prevLen && newLen <= 2<<20 {
					delta = text[prevLen:]
					closedTrace = consumeThinkingLocked()
				}
				w.mu.Unlock()
				if newLen > 2<<20 {
					w.fail("native assistant output exceeds limit")
					return
				}
				if delta != "" {
					clearThinking(closedTrace)
					pushStream(delta, "", false)
				}
			case "thinking":
				if th := util.Str(ev.Get("text")); th != "" {
					now := time.Now().UnixMilli()
					w.mu.Lock()
					if thinkID == "" {
						thinkSeq++
						thinkID = fmt.Sprintf("th-%d", thinkSeq)
						thinkStart = now
						thinkTextAt = util.UTF16Len(text)
						thinkText = th
					} else {
						thinkText += th
					}
					if clisdk.Len(thinkText) > 20_000 {
						thinkText = clisdk.Slice0(thinkText, 20_000)
					}
					at := thinkTextAt
					tr := &cr.TraceEntry{
						ID:      thinkID,
						Kind:    "thinking",
						Detail:  thinkText,
						At:      thinkStart,
						EndedAt: now,
						TextAt:  &at,
					}
					w.mu.Unlock()
					pushStream("", th, true, tr)
				}
			case "context":
				streamMu.Lock()
				if f, ok := asNonNegFloat(ev.Get("tokens")); ok {
					v := int64(f)
					ctxTokens = &v
				}
				if f, ok := asPosFloat(ev.Get("window")); ok {
					v := int64(f)
					ctxWindow = &v
				}
				if f, ok := asNonNegFloat(ev.Get("costUsd")); ok {
					v := f
					costUsd = &v
				}
				if m := util.Str(ev.Get("model")); m != "" && m != "cli-default" {
					turnModel = m
				}
				streamMu.Unlock()
			case "tool":
				w.mu.Lock()
				closedTrace := consumeThinkingLocked()
				textAt := util.UTF16Len(text)
				w.mu.Unlock()
				clearThinking()
				if closedTrace != nil {
					select {
					case events <- cr.Event{
						Token:           q.Token,
						NativeSessionID: q.NativeSessionID,
						Kind:            cr.EventTrace,
						Trace:           closedTrace,
					}:
					default:
						w.fail("native event queue exceeds limit")
						return
					}
				}
				id := util.Str(ev.Get("detail"))
				name := util.Str(ev.Get("name"))
				status := util.Str(ev.Get("status"))
				if id == "" {
					id = name
				}
				if id != "" && name != "" {
					ta := textAt
					select {
					case events <- cr.Event{
						Token:           q.Token,
						NativeSessionID: q.NativeSessionID,
						Kind:            cr.EventTrace,
						Trace: &cr.TraceEntry{
							ID:      id,
							Kind:    "tool",
							Tool:    name,
							Summary: name,
							Detail:  util.Str(ev.Get("input")),
							Output:  util.Str(ev.Get("output")),
							Status:  status,
							At:      time.Now().UnixMilli(),
							TextAt:  &ta,
						},
					}:
					default:
						w.fail("native event queue exceeds limit")
						return
					}
				}
			case "session-info":
				if title := util.Str(ev.Get("title")); title != "" {
					r.emitTitle(title)
				}
			case "done":
				if sid := strings.TrimSpace(util.Str(ev.Get("sessionId"))); sid != "" {
					r.titleMu.Lock()
					r.lastNativeSID = sid
					r.titleMu.Unlock()
				}
				comp := dsh.Exec.Completes(ev)
				w.mu.Lock()
				closedTrace := consumeThinkingLocked()
				if comp {
					completed = true
				}
				if text == "" {
					text = util.Str(ev.Get("text"))
				}
				w.mu.Unlock()
				clearThinking(closedTrace)
				streamMu.Lock()
				if u := util.AsObj(ev.Get("usage")); u != nil {
					turnUsage = buildTurnUsage(u, ctxTokens, ctxWindow, costUsd, 0)
					if m := util.Str(u.Get("model")); m != "" && m != "cli-default" {
						turnModel = m
					}
				}
				if m := util.Str(ev.Get("model")); m != "" && m != "cli-default" {
					turnModel = m
				}
				streamMu.Unlock()
			case "error", "permission", "agent":
				w.fail("native error or unsupported capability: " + util.Str(ev.Get("message")))
				return
			}
		}
	}
	child := nodeproc.Spawn(cfg.Executable, args, nodeproc.Options{
		Cwd:          cfg.Cwd,
		Env:          env,
		Detached:     true,
		RawCallbacks: true,
		Setup: func(c *nodeproc.Child) {
			w.mu.Lock()
			w.child = c
			w.mu.Unlock()
			c.OnStdout(func(chunk string) {
				for _, line := range splitter.Push(chunk) {
					handleLine(line)
				}
			})
			c.OnStderr(func(chunk string) {
				w.mu.Lock()
				w.stderr = appendCappedStderr(w.stderr, chunk, 8192)
				w.mu.Unlock()
			})
			c.OnError(func(err error) {
				w.mu.Lock()
				procErr = err
				w.mu.Unlock()
			})
			c.OnClose(func(code *int, _ string) {
				w.mu.Lock()
				exitCode = code
				w.mu.Unlock()
				if rest := splitter.Take(); strings.TrimSpace(rest) != "" {
					handleLine(rest)
				}
				w.mu.Lock()
				ep := procErr
				w.mu.Unlock()
				w.closeOnce.Do(func() { close(w.closed) })
				select {
				case doneCh <- ep:
				default:
				}
			})
		},
	})
	child.Stdin.End()
	r.mu.Lock()
	abortNow := r.closed || ctx.Err() != nil || r.token != q.Token
	r.mu.Unlock()
	if abortNow {
		w.kill()
	}
	unwatch := context.AfterFunc(ctx, func() {
		w.kill()
	})
	go func() {
		defer unwatch()
		for {
			select {
			case e := <-events:
				if accept(e) != nil {
					w.fail("product rejected native event")
					return
				}
			case <-streamWake:
				if stText, stThink, thActive, thTrace, ok := drainStream(); ok {
					if accept(cr.Event{
						Token:           q.Token,
						NativeSessionID: q.NativeSessionID,
						Kind:            cr.EventStream,
						Text:            stText,
						Thinking:        stThink,
						ThinkingActive:  thActive,
					}) != nil {
						w.fail("product rejected native stream event")
						return
					}
					if thTrace != nil {
						if accept(cr.Event{
							Token:           q.Token,
							NativeSessionID: q.NativeSessionID,
							Kind:            cr.EventTrace,
							Trace:           thTrace,
						}) != nil {
							w.fail("product rejected native trace event")
							return
						}
					}
				}
			case err := <-doneCh:
				if stText, stThink, thActive, thTrace, ok := drainStream(); ok {
					if accept(cr.Event{
						Token:           q.Token,
						NativeSessionID: q.NativeSessionID,
						Kind:            cr.EventStream,
						Text:            stText,
						Thinking:        stThink,
						ThinkingActive:  thActive,
					}) != nil {
						w.fail("product rejected native stream event")
						return
					}
					if thTrace != nil {
						if accept(cr.Event{
							Token:           q.Token,
							NativeSessionID: q.NativeSessionID,
							Kind:            cr.EventTrace,
							Trace:           thTrace,
						}) != nil {
							w.fail("product rejected native trace event")
							return
						}
					}
				}
				for {
					select {
					case e := <-events:
						if accept(e) != nil {
							w.fail("product rejected native event")
							return
						}
					default:
						goto drained
					}
				}
			drained:
				var good bool
				var finalText, modelName, failure, stderr string
				var finalUsage *cr.TurnUsage
				durationMs := time.Since(startedAt).Milliseconds()
				w.mu.Lock()
				good = err == nil && w.failure == "" && ctx.Err() == nil && exitCode != nil && *exitCode == 0 && (completed || text != "")
				finalText = text
				failure = w.failure
				stderr = w.stderr
				w.mu.Unlock()
				if good {
					streamMu.Lock()
					modelName = turnModel
					if modelName == "" && cfg.Model != "" && cfg.Model != "cli-default" {
						modelName = cfg.Model
					}
					finalUsage = turnUsage
					if finalUsage == nil {
						finalUsage = buildTurnUsage(nil, ctxTokens, ctxWindow, costUsd, durationMs)
					} else {
						if finalUsage.ContextTokens == nil && ctxTokens != nil {
							v := *ctxTokens
							finalUsage.ContextTokens = &v
						}
						if finalUsage.ContextWindow == nil && ctxWindow != nil {
							v := *ctxWindow
							finalUsage.ContextWindow = &v
						}
						if finalUsage.CostUsd == nil && costUsd != nil {
							v := *costUsd
							finalUsage.CostUsd = &v
						}
						if finalUsage.DurationMs == nil && durationMs > 0 {
							v := durationMs
							finalUsage.DurationMs = &v
						}
					}
					streamMu.Unlock()
				}
				if good {
					d := cr.Event{
						Token:           q.Token,
						NativeSessionID: q.NativeSessionID,
						Kind:            cr.EventDelivered,
						Delivery:        cr.Delivery{PlanID: q.Plan.ID, NativeSessionID: q.NativeSessionID, Kind: cr.DeliveredFull},
					}
					if accept(d) != nil {
						return
					}
					if finalText != "" {
						te := cr.Event{Token: q.Token, NativeSessionID: q.NativeSessionID, Kind: cr.EventText, Text: finalText}
						if accept(te) != nil {
							return
						}
					}
					if !unwatch() && ctx.Err() != nil {
						if failure == "" {
							failure = ctx.Err().Error()
						}
					} else {
						_ = accept(cr.Event{
							Token:           q.Token,
							NativeSessionID: q.NativeSessionID,
							Kind:            cr.EventCompleted,
							Work:            cr.Activity{Known: true},
							Model:           modelName,
							DurationMs:      durationMs,
							Usage:           finalUsage,
						})
						return
					}
				}
				_ = accept(cr.Event{
					Token:           q.Token,
					NativeSessionID: q.NativeSessionID,
					Kind:            cr.EventFailed,
					Detail:          formatFailureDetail(failure, err, stderr, "headless native execution failed without validated completion"),
				})
				return
			}
		}
	}()
	return cr.SubmitResult{Kind: cr.SubmitAccepted}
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

func (r *Runtime) Cancel(ctx context.Context, token cr.AttemptToken) cr.CancelResult {
	r.mu.Lock()
	w := r.worker
	owns := r.token == token
	r.mu.Unlock()
	if !owns || w == nil {
		return cr.CancelResult{Kind: cr.CancelUnknown, Detail: "no owned native process stop evidence"}
	}
	if ctx.Err() != nil {
		ctx = context.Background()
	}
	if stop(ctx, w) {
		return cr.CancelResult{Kind: cr.CancelStopped, Work: cr.Activity{Known: true}}
	}
	return cr.CancelResult{Kind: cr.CancelUnknown, Detail: "native process group termination unconfirmed"}
}

func (r *Runtime) Approve(context.Context, cr.ApprovalDecision) error {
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

func (w *worker) kill() {
	w.mu.Lock()
	child := w.child
	w.mu.Unlock()
	if child != nil && child.ExitCode() == nil {
		killGroup(child.Pid)
	}
}

func (w *worker) fail(detail string) {
	w.mu.Lock()
	if w.failure == "" {
		w.failure = detail
	}
	w.mu.Unlock()
	w.kill()
}

func stop(ctx context.Context, w *worker) bool {
	if w == nil {
		return true
	}
	w.mu.Lock()
	child := w.child
	stopped := w.stopped
	w.mu.Unlock()
	var pid int
	if child != nil {
		pid = child.Pid
	}
	if !stopped {
		w.kill()
	}
	if pid <= 0 {
		return true
	}
	var exited bool
	select {
	case <-w.closed:
		exited = true
	default:
	}
	if stopped {
		return true
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-tick.C:
		}
		if !exited {
			select {
			case <-w.closed:
				exited = true
			default:
			}
		}
		if exited && groupGone(pid) {
			w.mu.Lock()
			w.stopped = true
			w.mu.Unlock()
			return true
		}
	}
}
