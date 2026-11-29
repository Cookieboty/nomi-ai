package acprt

import (
	"context"
	"errors"
	"math"
	"slices"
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
)

// Mutable adapter state is accessed under r.mu / w.mu. Product callbacks
// execute on the ordered consumer, NEVER under that lock or a factory lock.
type Runtime struct {
	mu       sync.Mutex
	config   Config
	identity cr.NativeIdentity
	env      cr.CompatibilityKey
	worker   *worker
	token    cr.AttemptToken
	closed   bool

	titleMu      sync.Mutex
	onTitle      func(string)
	modeMu       sync.Mutex
	onMode       func(string)
	availModesMu sync.Mutex
	onAvailModes func([]string)
	cmdMu        sync.Mutex
	onCommands   func([]cr.SlashCommandInfo)
	modelMu      sync.Mutex
	onModel      func(string, string)
}

type turn struct {
	finished          chan struct{}
	request           cr.RuntimeRequest
	events            chan cr.Event
	acked, success    bool
	started, terminal bool
	text              string
	approvals         map[string]string
	startedAt         time.Time
	streamMu          sync.Mutex
	pendingText       string
	pendingThinking   string
	thinkingActive    bool
	streamDirty       bool
	streamWake        chan struct{}
	ctxTokens         *int64
	ctxWindow         *int64
	costUsd           *float64
	thinkSeq          int
	thinkID           string
	thinkText         string
	thinkStart        int64
	thinkTextAt       int
}

func (t *turn) pushStream(textDelta, thinkingDelta string, thinking bool) {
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
	t.thinkingActive = thinking
	t.streamDirty = true
	t.streamMu.Unlock()
	select {
	case t.streamWake <- struct{}{}:
	default:
	}
}

func (t *turn) clearThinking() {
	if t == nil {
		return
	}
	t.streamMu.Lock()
	wake := false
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

func (t *turn) drainStream() (text, thinking string, thinkingActive, ok bool) {
	if t == nil {
		return "", "", false, false
	}
	t.streamMu.Lock()
	if !t.streamDirty {
		t.streamMu.Unlock()
		return "", "", false, false
	}
	text = t.pendingText
	thinking = t.pendingThinking
	t.pendingText = ""
	t.pendingThinking = ""
	thinkingActive = t.thinkingActive
	t.streamDirty = false
	t.streamMu.Unlock()
	return text, thinking, thinkingActive, true
}

func (r *Runtime) setEffort(effort string) {
	r.mu.Lock()
	r.config.Effort = effort
	r.mu.Unlock()
}

// SetTitleHandler registers a callback invoked asynchronously when the ACP agent
// reports a session title via handshake or session_info_update.
func (r *Runtime) SetTitleHandler(fn func(string)) {
	r.titleMu.Lock()
	r.onTitle = fn
	r.titleMu.Unlock()
}

func (r *Runtime) emitTitle(title string) {
	trimmed := strings.TrimSpace(title)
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

// SetModeHandler registers a callback invoked asynchronously when ACP pushes current_mode_update.
func (r *Runtime) SetModeHandler(fn func(string)) {
	r.modeMu.Lock()
	r.onMode = fn
	r.modeMu.Unlock()
}

func (r *Runtime) emitMode(mode string) {
	trimmed := strings.TrimSpace(mode)
	if trimmed == "" {
		return
	}
	r.modeMu.Lock()
	fn := r.onMode
	r.modeMu.Unlock()
	if fn != nil {
		go fn(trimmed)
	}
}

// SetAvailableModesHandler registers a callback invoked asynchronously when ACP handshake
// reports native availableModes.
func (r *Runtime) SetAvailableModesHandler(fn func([]string)) {
	r.availModesMu.Lock()
	r.onAvailModes = fn
	r.availModesMu.Unlock()
}

func (r *Runtime) emitAvailableModes(rawModes []string) {
	if len(rawModes) == 0 {
		return
	}
	r.availModesMu.Lock()
	fn := r.onAvailModes
	r.availModesMu.Unlock()
	if fn == nil {
		return
	}
	seen := map[string]bool{}
	for _, raw := range rawModes {
		mapped := toManagedPermissionMode(cli.FromCliPermissionMode(r.config.BackendID, raw))
		if mapped != "" {
			seen[mapped] = true
		}
	}
	if len(seen) == 0 {
		return
	}
	ordered := make([]string, 0, len(seen))
	for _, canonical := range []string{"deny", "ask", "acceptEdits", "auto", "bypass"} {
		if seen[canonical] {
			ordered = append(ordered, canonical)
		}
	}
	if len(ordered) > 0 {
		go fn(ordered)
	}
}

// SetCommandsHandler registers a callback invoked asynchronously when ACP pushes available_commands_update.
func (r *Runtime) SetCommandsHandler(fn func([]cr.SlashCommandInfo)) {
	r.cmdMu.Lock()
	r.onCommands = fn
	r.cmdMu.Unlock()
}

func (r *Runtime) emitCommands(cmds []cr.SlashCommandInfo) {
	r.cmdMu.Lock()
	fn := r.onCommands
	r.cmdMu.Unlock()
	if fn != nil {
		copied := append([]cr.SlashCommandInfo(nil), cmds...)
		go fn(copied)
	}
}

// SetModelHandler registers a callback invoked asynchronously when ACP pushes config_option_update for model/effort.
func (r *Runtime) SetModelHandler(fn func(string, string)) {
	r.modelMu.Lock()
	r.onModel = fn
	r.modelMu.Unlock()
}

func (r *Runtime) emitModel(model, effort string) {
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	if model == "" && effort == "" {
		return
	}
	r.modelMu.Lock()
	fn := r.onModel
	r.modelMu.Unlock()
	if fn != nil {
		go fn(model, effort)
	}
}

// NativeSessionMeta reports the active ACP session id and isolated config directory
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

func (r *Runtime) target() cr.Target {
	r.mu.Lock()
	effort := r.config.Effort
	r.mu.Unlock()
	return cr.Target{Runtime: r, Identity: r.identity, Env: r.env, Effort: effort}
}

func (r *Runtime) Capabilities() cr.Capabilities {
	name := builtin.FullName(r.config.BackendID)
	if name == "" {
		name = r.config.BackendID
	}
	memoryDetail := "Conversation history is synced via delta/full handoff only; Nomi memory store is not shared"
	if builtin.InteractiveOnly(r.config.BackendID) {
		memoryDetail = name + " owns its own native conversation history; cross-model context replay is disabled"
	}
	attachState := cr.BridgeState{Status: "unsupported", Detail: "Image attachments are not bridged in managed " + name + " profile"}
	attachSupported := cli.ImageSupportFor(r.config.BackendID) != "none"
	if attachSupported {
		attachState = cr.BridgeState{Status: "bridged", Detail: "Current-turn image attachments supported via ACP content blocks"}
	}
	return cr.Capabilities{
		Resume:          true,
		Cancel:          true,
		Approval:        true,
		Attachments:     attachSupported,
		PermissionModes: PermissionModes(r.config.BackendID),
		Budget:          cr.DefaultHandoffBudget,
		RequestBudget:   cr.DefaultStreamRequestBudget,
		Degraded: []string{
			"Experimental official " + name + " ACP profile: executable present; version and login not probed",
			"Warm-process resume or explicit ACP session/load; unproven cold resumes fail closed as unknown",
			"No Nomi computer/MCP/persona/memory/knowledge/skills bridge",
		},
		Bridges: &cr.CapabilityBridges{
			Computer:    cr.BridgeState{Status: "unsupported", Detail: name + " ACP runs without Nomi computer-use tools"},
			MCP:         cr.BridgeState{Status: "unsupported", Detail: "Strict empty MCP list; Nomi MCP servers not attached"},
			Persona:     cr.BridgeState{Status: "degraded", Detail: "Official " + name + " profile does not inject Nomi persona prompts"},
			Memory:      cr.BridgeState{Status: "degraded", Detail: memoryDetail},
			Knowledge:   cr.BridgeState{Status: "unsupported", Detail: "Nomi knowledge base is not mounted into " + name},
			Skills:      cr.BridgeState{Status: "degraded", Detail: "Nomi skills are not bridged into " + name + " ACP"},
			Attachments: attachState,
		},
	}
}

// Recover prepares native ACP transport without sending user input.
func (r *Runtime) Recover(ctx context.Context, q cr.RecoveryRequest) cr.RecoveryResult {
	r.mu.Lock()
	r.token = q.Token
	w := r.worker
	closed := r.closed
	cfgModel := r.config.Model
	cfgEffort := r.config.Effort
	r.mu.Unlock()
	if closed || ctx.Err() != nil {
		return cr.RecoveryResult{Kind: cr.RecoveryError, Detail: builtin.FullName(r.config.BackendID) + " owner closed before preparation"}
	}
	var warm, needSync bool
	var warmSID string
	if w != nil {
		w.mu.Lock()
		completed := w.completed
		failure := w.failure
		drv := w.driver
		sid := w.sid
		appliedModel := w.appliedModel
		appliedEffort := w.appliedEffort
		w.mu.Unlock()
		warm = completed && failure == "" && drv != nil && !drv.Closed() && q.Previous.ID != "" && sid == q.Previous.NativeSessionID
		warmSID = sid
		needSync = cfgModel != appliedModel || cfgEffort != appliedEffort
	}
	if warm {
		if needSync {
			if serr := r.applySessionSettings(ctx, w); serr != nil {
				halt(w)
				return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "ACP warm session configuration rejected: " + serr.Error()}
			}
		}
		return cr.RecoveryResult{Kind: cr.RecoveryResumed, NativeSessionID: warmSID, Detail: "same confirmed native ACP process and immutable binding"}
	}
	if w != nil && !stop(ctx, w) {
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "old native process termination unconfirmed"}
	}
	w, loadSupported, resumeSupported, err := r.initializeWorker(ctx)
	if ctx.Err() != nil {
		halt(w)
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "preparation interrupted before ACP handshake; no user input sent"}
	}
	if err != nil {
		if w != nil && stop(ctx, w) {
			return cr.RecoveryResult{Kind: cr.RecoveryError, Detail: "official ACP startup/initialize failed before user input: " + err.Error()}
		}
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "ACP startup termination unconfirmed"}
	}

	old := q.Previous.NativeSessionID
	if old != "" {
		if !loadSupported && !resumeSupported {
			halt(w)
			return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: builtin.FullName(r.config.BackendID) + " agent did not advertise ACP loadSession/resume; cold resumption unproven"}
		}
		if loadSupported {
			err = r.loadExisting(ctx, w, old)
			if ctx.Err() != nil {
				halt(w)
				return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "ACP session/load interrupted; no user input sent"}
			}
			if err != nil && resumeSupported && isMethodNotFoundErr(err) {
				err = r.resumeExisting(ctx, w, old)
			}
		} else {
			err = r.resumeExisting(ctx, w, old)
		}
		if ctx.Err() != nil {
			halt(w)
			return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "ACP session resumption interrupted; no user input sent"}
		}
		if err == nil {
			if serr := r.applySessionSettings(ctx, w); serr != nil {
				halt(w)
				return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "ACP resumed session configuration rejected: " + serr.Error()}
			}
			return cr.RecoveryResult{Kind: cr.RecoveryResumed, NativeSessionID: old, Detail: "official ACP session/load confirmed exact previous session id"}
		}
		if officialMissingSession(err) {
			var usable bool
			if w != nil {
				w.mu.Lock()
				failure := w.failure
				drv := w.driver
				w.mu.Unlock()
				usable = failure == "" && drv != nil && !drv.Closed()
			}
			if !usable {
				if w != nil && !stop(ctx, w) {
					return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "missing-session fallback process termination unconfirmed"}
				}
				return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "official missing-session process exited; no new session started"}
			}
			nsid, nerr := r.startNewSession(ctx, w)
			if nerr == nil && nsid != "" && nsid != old {
				if serr := r.applySessionSettings(ctx, w); serr != nil {
					halt(w)
					return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Lost: true, Detail: "ACP fallback session configuration rejected: " + serr.Error()}
				}
				return cr.RecoveryResult{Kind: cr.RecoveryFallback, NativeSessionID: nsid, Detail: "official ACP session/load reported missing session; started a fresh session"}
			}
			stopped := false
			if explicitRefusal(nerr) {
				stopped = stop(context.Background(), w)
			} else {
				stopped = stop(ctx, w)
			}
			if !stopped || ctx.Err() != nil || nsid == old || !explicitRefusal(nerr) {
				return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Lost: true, Detail: "official missing-session fallback could not start a new session; previous native session is stale"}
			}
			return cr.RecoveryResult{Kind: cr.RecoveryError, Lost: true, Detail: "official ACP session/new explicitly refused before user input; previous native session is stale"}
		}
		halt(w)
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "cold ACP session/load not proven (" + err.Error() + "); NO user input sent"}
	}

	sid, err := r.startNewSession(ctx, w)
	if err != nil || sid == "" {
		if ctx.Err() == nil && err != nil && explicitRefusal(err) && w != nil && stop(context.Background(), w) {
			return cr.RecoveryResult{Kind: cr.RecoveryError, Detail: "official ACP session/new explicitly refused before user input"}
		}
		if w != nil && stop(ctx, w) {
			return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "official ACP session/new failed before user input"}
		}
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "ACP startup termination unconfirmed"}
	}
	if serr := r.applySessionSettings(ctx, w); serr != nil {
		if stop(ctx, w) {
			return cr.RecoveryResult{Kind: cr.RecoveryError, Detail: "official ACP session settings rejected before user input: " + serr.Error()}
		}
		return cr.RecoveryResult{Kind: cr.RecoveryUnknown, Detail: "ACP session configuration failed and process stop unconfirmed"}
	}
	return cr.RecoveryResult{Kind: cr.RecoveryNew, NativeSessionID: sid, Detail: "initialized official ACP session"}
}

func (r *Runtime) initializeWorker(ctx context.Context) (*worker, bool, bool, error) {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return nil, false, false, errors.New("owner closed")
	}
	w := r.spawn()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = stop(context.Background(), w)
		return nil, false, false, errors.New("owner closed")
	}
	r.worker = w
	r.mu.Unlock()
	w.mu.Lock()
	drv := w.driver
	w.mu.Unlock()
	if drv == nil {
		return w, false, false, errors.New("owner closed")
	}
	p := drv.Initialize(nil)
	if p == nil {
		return w, false, false, errors.New("owner closed")
	}
	if _, err := awaitFuture(ctx, p); err != nil {
		return w, false, false, err
	}
	w.mu.Lock()
	failure := w.failure
	w.mu.Unlock()
	var loadSupported, resumeSupported bool
	if drv.AgentCapabilities != nil {
		loadSupported = drv.AgentCapabilities.Get("loadSession") == true
		if !loadSupported {
			if sc := util.AsObj(drv.AgentCapabilities.Get("sessionCapabilities")); sc != nil && sc.Get("load") != nil {
				b, ok := sc.Get("load").(bool)
				loadSupported = !ok || b
			}
		}
		resumeSupported = drv.SupportsResumeSession()
	}
	if failure != "" {
		return w, false, false, errors.New("native protocol invalid")
	}
	return w, loadSupported, resumeSupported, nil
}

func isMethodNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	return errors.As(err, &re) && util.JSString(re.Code) == "-32601"
}

func isAcpAuthError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "authentication required") ||
		strings.Contains(lower, "auth_required") ||
		strings.Contains(lower, "not authenticated") ||
		strings.Contains(lower, "-32000")
}

func (r *Runtime) mcpServerObjs() []any {
	if builtin.InteractiveOnly(r.config.BackendID) || len(r.config.McpServers) == 0 {
		return []any{}
	}
	out := make([]any, 0, len(r.config.McpServers))
	for _, m := range r.config.McpServers {
		if m.Name == "" || m.Command == "" {
			continue
		}
		args := make([]any, len(m.Args))
		for i, a := range m.Args {
			args[i] = a
		}
		out = append(out, util.NewObj("name", m.Name, "command", m.Command, "args", args, "env", []any{}))
	}
	if len(out) == 0 {
		return []any{}
	}
	return out
}

func (r *Runtime) loadExisting(ctx context.Context, w *worker, previous string) error {
	mcpServers := r.mcpServerObjs()
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed || w == nil {
		return errors.New("owner closed")
	}
	w.mu.Lock()
	drv := w.driver
	w.mu.Unlock()
	if drv == nil {
		return errors.New("owner closed")
	}
	p := drv.LoadSession(previous, r.config.Cwd, mcpServers, r.config.ExtraDirs, nil)
	if p == nil {
		return errors.New("owner closed")
	}
	if _, err := awaitFuture(ctx, p); err != nil {
		if cli.LocalAuthSupported(r.config.BackendID) && isAcpAuthError(err) {
			cli.SetLocalAuthCache(r.config.BackendID, false)
		}
		return err
	}
	var ok bool
	var initTitle string
	var initCmds []cr.SlashCommandInfo
	var initAvailModes []string
	w.mu.Lock()
	failed := w.failure != ""
	w.mu.Unlock()
	if ctx.Err() == nil && !failed {
		sid := drv.SessionID()
		if sid != nil && *sid == previous {
			w.mu.Lock()
			w.sid = *sid
			w.mu.Unlock()
			initTitle = strings.TrimSpace(drv.SessionTitle)
			if len(drv.AvailableCommands) > 0 {
				initCmds = parseSlashCommands(drv.AvailableCommands)
			}
			if len(drv.AvailableModes) > 0 {
				initAvailModes = append([]string(nil), drv.AvailableModes...)
			}
			ok = true
		}
	}
	if !ok {
		return errors.New("ACP session/load did not confirm exact session id")
	}
	if cli.LocalAuthSupported(r.config.BackendID) {
		cli.SetLocalAuthCache(r.config.BackendID, true)
	}
	if initTitle != "" {
		r.emitTitle(initTitle)
	}
	if len(initCmds) > 0 {
		r.emitCommands(initCmds)
	}
	if len(initAvailModes) > 0 {
		r.emitAvailableModes(initAvailModes)
	}
	return nil
}

func (r *Runtime) resumeExisting(ctx context.Context, w *worker, previous string) error {
	mcpServers := r.mcpServerObjs()
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed || w == nil {
		return errors.New("owner closed")
	}
	w.mu.Lock()
	drv := w.driver
	w.mu.Unlock()
	if drv == nil {
		return errors.New("owner closed")
	}
	p := drv.ResumeSession(previous, r.config.Cwd, mcpServers, r.config.ExtraDirs, nil)
	if p == nil {
		return errors.New("owner closed")
	}
	if _, err := awaitFuture(ctx, p); err != nil {
		if cli.LocalAuthSupported(r.config.BackendID) && isAcpAuthError(err) {
			cli.SetLocalAuthCache(r.config.BackendID, false)
		}
		return err
	}
	var ok bool
	var initTitle string
	var initCmds []cr.SlashCommandInfo
	var initAvailModes []string
	w.mu.Lock()
	failed := w.failure != ""
	w.mu.Unlock()
	if ctx.Err() == nil && !failed {
		sid := drv.SessionID()
		if sid != nil && *sid == previous {
			w.mu.Lock()
			w.sid = *sid
			w.mu.Unlock()
			initTitle = strings.TrimSpace(drv.SessionTitle)
			if len(drv.AvailableCommands) > 0 {
				initCmds = parseSlashCommands(drv.AvailableCommands)
			}
			if len(drv.AvailableModes) > 0 {
				initAvailModes = append([]string(nil), drv.AvailableModes...)
			}
			ok = true
		}
	}
	if !ok {
		return errors.New("ACP session/resume did not confirm exact session id")
	}
	if cli.LocalAuthSupported(r.config.BackendID) {
		cli.SetLocalAuthCache(r.config.BackendID, true)
	}
	if initTitle != "" {
		r.emitTitle(initTitle)
	}
	if len(initCmds) > 0 {
		r.emitCommands(initCmds)
	}
	if len(initAvailModes) > 0 {
		r.emitAvailableModes(initAvailModes)
	}
	return nil
}

func (r *Runtime) startNewSession(ctx context.Context, w *worker) (string, error) {
	mcpServers := r.mcpServerObjs()
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed || w == nil {
		return "", errors.New("owner closed")
	}
	w.mu.Lock()
	drv := w.driver
	w.mu.Unlock()
	if drv == nil {
		return "", errors.New("owner closed")
	}
	p := drv.NewSession(r.config.Cwd, mcpServers, r.config.ExtraDirs, nil)
	if p == nil {
		return "", errors.New("owner closed")
	}
	if _, err := awaitFuture(ctx, p); err != nil {
		if cli.LocalAuthSupported(r.config.BackendID) && isAcpAuthError(err) {
			cli.SetLocalAuthCache(r.config.BackendID, false)
		}
		return "", err
	}
	var sid, initTitle string
	var initCmds []cr.SlashCommandInfo
	var initAvailModes []string
	w.mu.Lock()
	failed := w.failure != ""
	w.mu.Unlock()
	if ctx.Err() == nil && !failed {
		if id := drv.SessionID(); id != nil && *id != "" {
			sid = *id
			w.mu.Lock()
			w.sid = sid
			w.mu.Unlock()
			initTitle = strings.TrimSpace(drv.SessionTitle)
			if len(drv.AvailableCommands) > 0 {
				initCmds = parseSlashCommands(drv.AvailableCommands)
			}
			if len(drv.AvailableModes) > 0 {
				initAvailModes = append([]string(nil), drv.AvailableModes...)
			}
		}
	}
	if sid == "" {
		return "", errors.New("ACP agent returned no session")
	}
	if cli.LocalAuthSupported(r.config.BackendID) {
		cli.SetLocalAuthCache(r.config.BackendID, true)
	}
	if initTitle != "" {
		r.emitTitle(initTitle)
	}
	if len(initCmds) > 0 {
		r.emitCommands(initCmds)
	}
	if len(initAvailModes) > 0 {
		r.emitAvailableModes(initAvailModes)
	}
	return sid, nil
}

// isUnsupportedAcpModeError 判断 ACP 对端是否明确拒绝目标权限模式 ID。
func isUnsupportedAcpModeError(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	if errors.As(err, &re) && util.JSString(re.Code) == "-32602" {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unknown mode id") ||
		strings.Contains(lower, "unsupported mode") ||
		strings.Contains(lower, "invalid mode") ||
		strings.Contains(lower, "not available")
}

func (r *Runtime) applySessionMode(ctx context.Context, w *worker) error {
	if w == nil {
		return nil
	}
	cliMode := toCliPermissionMode(r.config.PermissionMode)
	w.mu.Lock()
	drv := w.driver
	var unsupported map[string]bool
	if w.unsupportedModes != nil {
		unsupported = make(map[string]bool, len(w.unsupportedModes))
		for k, v := range w.unsupportedModes {
			unsupported[k] = v
		}
	}
	w.mu.Unlock()
	if drv == nil || drv.Closed() {
		return nil
	}
	impl := builtin.Impl(r.config.BackendID)
	if impl == nil || impl.Permissions == nil || impl.Permissions.ModeID == nil {
		return nil
	}
	wantMode := impl.Permissions.ModeID(cliMode)
	if wantMode == "" {
		return nil
	}
	var editMode string
	if cliMode == "auto" {
		editMode = impl.Permissions.ModeID("acceptEdits")
	}
	var modeNow string
	if drv.ModeID != nil {
		modeNow = *drv.ModeID
	}
	availModes := append([]string(nil), drv.AvailableModes...)
	trySetMode := func(targetModeID string) (ok bool, err error) {
		if targetModeID == "" {
			return false, nil
		}
		if modeNow == targetModeID {
			return true, nil
		}
		if unsupported[targetModeID] || (len(availModes) > 0 && !slices.Contains(availModes, targetModeID)) {
			return false, nil
		}
		if drv.Closed() {
			return true, nil
		}
		modeFuture := drv.SetPermissionMode(targetModeID)
		if modeFuture == nil {
			return true, nil
		}
		if _, err := awaitFuture(ctx, modeFuture); err != nil {
			if cliMode == "plan" && targetModeID == wantMode {
				return false, err
			}
			if acpCap := builtin.Acp(r.config.BackendID); acpCap != nil && acpCap.IsUntrustedModeError != nil && acpCap.IsUntrustedModeError(err.Error()) {
				return false, err
			}
			if !isUnsupportedAcpModeError(err) {
				return false, err
			}
			w.mu.Lock()
			if w.unsupportedModes == nil {
				w.unsupportedModes = map[string]bool{}
			}
			w.unsupportedModes[targetModeID] = true
			w.mu.Unlock()
			return false, nil
		}
		return true, nil
	}
	ok, err := trySetMode(wantMode)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	// 只读计划（plan）与默认模式（default）不做权限放宽或越级回退。
	if cliMode == "plan" || wantMode == "default" {
		return nil
	}
	// 当 auto 模式不可用或未在对端放行时，优先回退到最接近自动的 acceptEdits，其次才回退到 default。
	type fallbackCandidate struct {
		modeID      string
		managedMode string
	}
	var candidates []fallbackCandidate
	if editMode != "" && editMode != wantMode && editMode != "default" {
		candidates = append(candidates, fallbackCandidate{modeID: editMode, managedMode: "acceptEdits"})
	}
	candidates = append(candidates, fallbackCandidate{modeID: "default", managedMode: "ask"})
	for _, cand := range candidates {
		ok, err := trySetMode(cand.modeID)
		if err != nil {
			return err
		}
		if ok {
			r.emitMode(cand.managedMode)
			return nil
		}
	}
	return nil
}

func (r *Runtime) applySessionSettings(ctx context.Context, w *worker) error {
	if err := r.applySessionMode(ctx, w); err != nil {
		return err
	}
	if w == nil {
		return nil
	}
	defer func() {
		w.mu.Lock()
		w.modeSyncReady = true
		w.mu.Unlock()
	}()
	r.mu.Lock()
	cfgModel := r.config.Model
	cfgEffort := r.config.Effort
	r.mu.Unlock()

	w.mu.Lock()
	drv := w.driver
	w.mu.Unlock()

	if r.config.Source == "thirdParty" {
		eff := currentSessionModel(drv)
		w.mu.Lock()
		w.appliedModel = cfgModel
		w.appliedEffort = cfgEffort
		if eff != "" {
			w.effectiveModel = eff
		}
		w.mu.Unlock()
		return nil
	}
	model := cfgModel
	if model == "cli-default" {
		model = ""
	}
	effort := cfgEffort
	if model == "" && effort == "" {
		eff := currentSessionModel(drv)
		if eff == "" && drv != nil && drv.SessionRaw != nil {
			eff = catalogDefaultModel(cli.ParseAcpSessionCatalog(r.config.BackendID, drv.SessionRaw))
		}
		w.mu.Lock()
		w.appliedModel = cfgModel
		w.appliedEffort = cfgEffort
		if eff != "" {
			w.effectiveModel = eff
		}
		w.mu.Unlock()
		return nil
	}
	if drv == nil || drv.Closed() {
		w.mu.Lock()
		w.appliedModel = cfgModel
		w.appliedEffort = cfgEffort
		if model != "" && model != "cli-default" {
			w.effectiveModel = model
		}
		w.mu.Unlock()
		return nil
	}
	var parsedCatalog *util.Obj
	if drv.SessionRaw != nil {
		if c := cli.ParseAcpSessionCatalog(r.config.BackendID, drv.SessionRaw); c != nil {
			if ms, ok := c.Get("models").([]any); ok && len(ms) > 0 {
				parsedCatalog = c
			}
		}
	}
	ov, hasCustom := cli.ResolveAcpOverride(r.config.BackendID, parsedCatalog, model, effort)
	if !hasCustom && effort == "" {
		// 标准 ACP 未显式指定 effort 时不额外触发 session/set_config_option
		ov.Effort = ""
	}
	if ov.ModelID == "" && model != "" {
		ov.ModelID = model
	}
	fallbackEff := currentSessionModel(drv)
	if fallbackEff == "" {
		fallbackEff = catalogDefaultModel(parsedCatalog)
	}
	if ov.ModelID != "" {
		if modelFuture := drv.SetSessionModel(ov.ModelID); modelFuture != nil {
			if _, err := awaitFuture(ctx, modelFuture); err != nil {
				return err
			}
		}
	}
	if ov.Effort != "" {
		cfgID := ov.EffortConfigID
		if cfgID == "" {
			cfgID = "reasoning_effort"
		}
		if !drv.Closed() {
			if effortFuture := drv.SetConfigOption(cfgID, ov.Effort); effortFuture != nil {
				if _, err := awaitFuture(ctx, effortFuture); err != nil {
					return err
				}
			}
		}
	}
	eff := ov.ModelID
	if eff == "" {
		eff = currentSessionModel(drv)
	}
	if eff == "" {
		eff = fallbackEff
	}
	if eff == "" {
		eff = model
	}
	w.mu.Lock()
	w.appliedModel = cfgModel
	w.appliedEffort = cfgEffort
	if eff != "" && eff != "cli-default" {
		w.effectiveModel = eff
	}
	w.mu.Unlock()
	return nil
}

func currentSessionModel(drv *drivers.AcpDriver) string {
	if drv == nil || drv.SessionRaw == nil {
		return ""
	}
	if ms := util.AsObj(drv.SessionRaw.Get("models")); ms != nil {
		if cur, ok := ms.Get("currentModelId").(string); ok && cur != "" && cur != "cli-default" {
			return cur
		}
	}
	if opts, ok := drv.SessionRaw.Get("configOptions").([]any); ok {
		for _, item := range opts {
			o := util.AsObj(item)
			if o == nil {
				continue
			}
			if util.Str(o.Get("id")) == "model" || strings.EqualFold(util.Str(o.Get("category")), "model") {
				for _, key := range []string{"currentValue", "current_value"} {
					if cur, ok := o.Get(key).(string); ok && cur != "" && cur != "cli-default" {
						return cur
					}
				}
			}
		}
	}
	return ""
}

func extractAcpResponseModel(res *util.Obj) string {
	if res == nil {
		return ""
	}
	pickModel := func(o *util.Obj) string {
		if o == nil {
			return ""
		}
		if m, ok := o.Get("model").(string); ok {
			m = strings.TrimSpace(m)
			if m != "" && m != "cli-default" {
				return m
			}
		}
		if meta := util.AsObj(o.Get("_meta")); meta != nil {
			if m, ok := meta.Get("model").(string); ok {
				m = strings.TrimSpace(m)
				if m != "" && m != "cli-default" {
					return m
				}
			}
		}
		if u := util.AsObj(o.Get("usage")); u != nil {
			if m, ok := u.Get("model").(string); ok {
				m = strings.TrimSpace(m)
				if m != "" && m != "cli-default" {
					return m
				}
			}
		}
		return ""
	}
	if raw := util.AsObj(res.Get("raw")); raw != nil {
		if m := pickModel(raw); m != "" {
			return m
		}
	}
	return pickModel(res)
}

func catalogDefaultModel(catalog *util.Obj) string {
	if catalog == nil {
		return ""
	}
	if dm := util.AsObj(catalog.Get("defaultModel")); dm != nil {
		if id, ok := dm.Get("id").(string); ok && id != "" && id != "cli-default" {
			return id
		}
	}
	return ""
}

func (r *Runtime) Start(ctx context.Context, q cr.RuntimeRequest, accept func(cr.Event) error) cr.SubmitResult {
	t := &turn{
		request:    q,
		events:     make(chan cr.Event, 512),
		finished:   make(chan struct{}),
		approvals:  map[string]string{},
		streamWake: make(chan struct{}, 1),
		startedAt:  time.Now(),
	}
	r.mu.Lock()
	closed := r.closed
	w := r.worker
	owns := r.token == q.Token
	cfgModel := r.config.Model
	cfgEffort := r.config.Effort
	r.mu.Unlock()
	if closed || ctx.Err() != nil || w == nil || !owns {
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native ACP transport not ready; no user frame queued"}
	}
	w.mu.Lock()
	drv := w.driver
	failed := w.failure != ""
	busy := w.active != nil
	sidMatch := w.sid == q.NativeSessionID
	w.mu.Unlock()
	if failed || busy || !sidMatch || drv == nil || drv.Closed() {
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native ACP transport not ready; no user frame queued"}
	}
	if builtin.InteractiveOnly(r.config.BackendID) && q.Plan.Handoff != "" {
		return cr.SubmitResult{
			Kind:   cr.SubmitNotSent,
			Detail: builtin.FullName(r.config.BackendID) + " sessions do not allow replaying conversation history; please start a new conversation",
		}
	}
	w.mu.Lock()
	if w.failure != "" || w.active != nil || w.sid != q.NativeSessionID || w.driver == nil {
		w.mu.Unlock()
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native ACP transport not ready; no user frame queued"}
	}
	w.active = t
	w.last = t
	w.notify = accept
	w.completed = false
	t.started = true
	drv = w.driver
	w.mu.Unlock()

	payload := q.Plan.Payload
	if builtin.InteractiveOnly(r.config.BackendID) {
		payload = q.Plan.RequestBody
	}
	in := clisdk.TurnInput{Text: payload}
	if len(q.Images) > 0 {
		var imgs []cli.NormalizedImage
		for _, rawImg := range q.Images {
			if im, ok := parseManagedDataImage(rawImg); ok {
				imgs = append(imgs, im)
			}
		}
		if len(imgs) > 0 {
			in.Blocks = cli.AcpPromptParts(payload, imgs)
		}
	}
	p := drv.Send(in)
	if p == nil {
		w.mu.Lock()
		if w.active == t {
			w.active = nil
		}
		w.mu.Unlock()
		return cr.SubmitResult{Kind: cr.SubmitNotSent, Detail: "native ACP transport not ready; no user frame queued"}
	}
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
				if stText, stThink, thActive, ok := t.drainStream(); ok {
					se := event(t, cr.EventStream)
					se.Text = stText
					se.Thinking = stThink
					se.ThinkingActive = thActive
					if accept(se) != nil {
						w.fail("product rejected native stream event")
						return
					}
				}
			case <-p.Done():
				if stText, stThink, thActive, ok := t.drainStream(); ok {
					se := event(t, cr.EventStream)
					se.Text = stText
					se.Thinking = stThink
					se.ThinkingActive = thActive
					if accept(se) != nil {
						w.fail("product rejected native stream event")
						return
					}
				}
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
				var text, modelName, respModel, effortName, failure, stderr, stopReason string
				var good, acked, denied bool
				var pendingApprovals int
				var usage *cr.TurnUsage
				durationMs := time.Since(t.startedAt).Milliseconds()
				w.mu.Lock()
				if res != nil {
					stopReason, _ = res.Get("stopReason").(string)
					denied = res.Get("denied") == true
				}
				pendingApprovals = len(t.approvals)
				good = err == nil && w.failure == "" && pendingApprovals == 0 && w.sid == q.NativeSessionID && !denied && stopReason != "cancelled" && stopReason != "error"
				text = t.text
				if text == "" && res != nil {
					text, _ = res.Get("text").(string)
					t.text = text
				}
				acked = t.acked
				failure = w.failure
				stderr = w.stderr
				if good {
					t.success = true
					modelName = w.effectiveModel
					effortName = cfgEffort
					var rawUsage any
					if res != nil {
						rawUsage = res.Get("usage")
					}
					usage = buildTurnUsage(rawUsage, t.ctxTokens, t.ctxWindow, t.costUsd, durationMs)
				}
				w.mu.Unlock()
				if good {
					if modelName == "" {
						modelName = currentSessionModel(drv)
					}
					if modelName == "" && cfgModel != "" && cfgModel != "cli-default" {
						modelName = cfgModel
					}
					respModel = extractAcpResponseModel(res)
					if modelName == "" && respModel != "" {
						modelName = respModel
					}
				}
				if !good && failure == "" && err == nil {
					switch {
					case denied:
						failure = "native ACP permission denied"
					case stopReason == "error" || stopReason == "cancelled":
						failure = "native ACP turn ended with stopReason: " + stopReason
					case pendingApprovals > 0:
						failure = "native ACP turn ended with unresolved approval"
					}
				}
				e := event(t, cr.EventFailed)
				e.Detail = formatFailureDetail(failure, err, stderr, "native ACP turn failed/terminated without a validated success result; no automatic replay")
				if good {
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
					unwatch()
					var lateFailure, lateStderr string
					w.mu.Lock()
					if w.failure != "" {
						good = false
						lateFailure = w.failure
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
						if respModel != "" && respModel != modelName {
							e.ResponseModel = respModel
						}
						e.Effort = effortName
						e.DurationMs = durationMs
						e.Usage = usage
					}
				}
				accepted := accept(e) == nil
				if !good || !accepted {
					w.fail("native completion unconfirmed")
				}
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

func event(t *turn, k cr.EventKind) cr.Event {
	return cr.Event{Token: t.request.Token, NativeSessionID: t.request.NativeSessionID, Kind: k}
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

func parseManagedDataImage(raw string) (cli.NormalizedImage, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "data:") {
		return cli.NormalizedImage{}, false
	}
	rest := strings.TrimPrefix(s, "data:")
	semi := strings.Index(rest, ";base64,")
	if semi <= 0 {
		return cli.NormalizedImage{}, false
	}
	mime := strings.TrimSpace(strings.ToLower(rest[:semi]))
	data := strings.TrimSpace(rest[semi+len(";base64,"):])
	if mime == "" || data == "" {
		return cli.NormalizedImage{}, false
	}
	return cli.NormalizedImage{Mime: mime, Data: data}, true
}

func (r *Runtime) Cancel(ctx context.Context, token cr.AttemptToken) cr.CancelResult {
	if r.config.OnQuestionsCleared != nil {
		r.config.OnQuestionsCleared()
	}
	r.mu.Lock()
	w := r.worker
	owns := r.token == token
	r.mu.Unlock()
	if !owns || w == nil {
		return cr.CancelResult{Kind: cr.CancelUnknown, Detail: "no owned native process stop evidence"}
	}
	w.mu.Lock()
	drv := w.driver
	w.mu.Unlock()
	if drv != nil && !drv.Closed() {
		drv.Interrupt()
	}
	if ctx.Err() != nil {
		ctx = context.Background()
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
	summary, ok := t.approvals[a.ApprovalID]
	if !ok {
		w.mu.Unlock()
		return cr.ErrStaleEvent
	}
	delete(t.approvals, a.ApprovalID)
	drv := w.driver
	w.mu.Unlock()
	var ans *util.Obj
	if optionID := strings.TrimSpace(a.OptionID); optionID != "" {
		allow := a.Allow
		if _, cerr := drv.CheckPermissionOption(a.ApprovalID, optionID, &allow); cerr != nil {
			w.mu.Lock()
			if w.active == t {
				t.approvals[a.ApprovalID] = summary
			}
			w.mu.Unlock()
			return cerr
		}
		ans = util.NewObj("optionId", optionID, "allow", a.Allow)
	} else {
		dec := "deny"
		if a.Allow {
			dec = "allow"
		}
		ans = util.NewObj("decision", dec)
	}
	if drv.RespondPermission(a.ApprovalID, ans) {
		return nil
	}
	w.mu.Lock()
	if w.active == t {
		t.approvals[a.ApprovalID] = summary
	}
	w.mu.Unlock()
	return cr.ErrStaleEvent
}

func (r *Runtime) close() {
	r.titleMu.Lock()
	r.onTitle = nil
	r.titleMu.Unlock()
	r.modeMu.Lock()
	r.onMode = nil
	r.modeMu.Unlock()
	r.availModesMu.Lock()
	r.onAvailModes = nil
	r.availModesMu.Unlock()
	r.cmdMu.Lock()
	r.onCommands = nil
	r.cmdMu.Unlock()
	r.modelMu.Lock()
	r.onModel = nil
	r.modelMu.Unlock()
	if r.config.OnQuestionsCleared != nil {
		r.config.OnQuestionsCleared()
	}
	r.mu.Lock()
	r.closed = true
	w := r.worker
	r.mu.Unlock()
	var closeSession *util.Future[struct{}]
	if w != nil {
		w.mu.Lock()
		drv := w.driver
		w.mu.Unlock()
		if drv != nil && !drv.Closed() && drv.SupportsCloseSession() && drv.SessionID() != nil {
			closeSession = drv.CloseSession(1500)
		}
	}
	if closeSession != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_, _ = awaitFuture(closeCtx, closeSession)
		closeCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = stop(ctx, w)
}

func halt(w *worker) {
	if w == nil {
		return
	}
	w.mu.Lock()
	stopped := w.stopped
	w.mu.Unlock()
	if !stopped {
		w.kill()
	}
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

func explicitRefusal(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	return errors.As(err, &re) && re.Msg != "" && re.Msg != rpc.RPCExited
}

func officialMissingSession(err error) bool {
	if !explicitRefusal(err) {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(rpc.InnermostMessage(err.Error())))
	return strings.Contains(lower, "session not found") || strings.Contains(lower, "unknown session")
}

func awaitFuture[T any](ctx context.Context, f *util.Future[T]) (T, error) {
	var zero T
	if f == nil {
		return zero, errors.New("missing future")
	}
	select {
	case <-f.Done():
		return f.Wait()
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
