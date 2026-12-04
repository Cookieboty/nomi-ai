package shellhandlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
)

func boolVal(p *bool) bool {
	return p != nil && *p
}

func toUint64Ptr(p *int64) (*uint64, error) {
	if p == nil {
		return nil, nil
	}
	if *p < 0 {
		return nil, errors.New("generation must be non-negative")
	}
	v := uint64(*p)
	return &v, nil
}

func runtimeViewAs[Out any](r *mainchat.Registry, id string) (Out, error) {
	var zero Out
	view, err := RuntimeView(r, id)
	if err != nil {
		return zero, err
	}
	return contract.Transcode[Out](view)
}

func runtimeFail(err error) error {
	if err == nil {
		return nil
	}
	code := "RUNTIME_FAILED"
	var budgetErr *cr.ErrBudget
	switch {
	case errors.Is(err, mainchat.ErrUnavailable), errors.Is(err, convstore.ErrDurabilityUnsupported):
		code = "RUNTIME_UNAVAILABLE"
	case errors.Is(err, convstore.ErrNotFound):
		code = "CONVERSATION_NOT_FOUND"
	case errors.Is(err, cr.ErrBusy):
		code = "RUNTIME_BUSY"
	case errors.Is(err, cr.ErrUnresolved):
		code = "RUNTIME_UNRESOLVED"
	case errors.Is(err, cr.ErrStaleEvent), errors.Is(err, cr.ErrStaleBinding):
		code = "RUNTIME_STALE"
	case errors.As(err, &budgetErr):
		code = "RUNTIME_REQUEST_TOO_LARGE"
	case errors.Is(err, cr.ErrBadEdit), errors.Is(err, cr.ErrPermission), errors.Is(err, convstore.ErrBadID), errors.Is(err, mainchat.ErrSwitchForbidden), errors.Is(err, mainchat.ErrHandoffConflict):
		code = "BAD_INPUT"
	}
	return &contract.Error{Code: code, Message: err.Error()}
}
func runtimeToken(t cr.AttemptToken) map[string]any {
	return map[string]any{"conversationId": t.ConversationID, "attemptId": t.AttemptID, "generation": t.Generation}
}
func RuntimeView(r *mainchat.Registry, id string) (any, error) {
	s, err := r.State(id)
	if err != nil {
		return nil, runtimeFail(err)
	}
	approvals := s.Approvals
	if approvals == nil {
		approvals = []string{}
	}
	modes := s.Capabilities.PermissionModes
	if modes == nil {
		modes = []string{}
	}
	degraded := s.Capabilities.Degraded
	if degraded == nil {
		degraded = []string{}
	}
	recovery := string(s.Recovery.Kind)
	if recovery == "" {
		recovery = "none"
	}
	caps := map[string]any{
		"resume":          s.Capabilities.Resume,
		"cancel":          s.Capabilities.Cancel,
		"approval":        s.Capabilities.Approval,
		"attachments":     s.Capabilities.Attachments,
		"permissionModes": modes,
		"degraded":        degraded,
	}
	if s.Capabilities.Bridges != nil {
		caps["bridges"] = s.Capabilities.Bridges
	}
	out := map[string]any{"id": id, "backend": s.Backend, "generation": s.Generation, "phase": s.Phase, "queued": s.Queued, "partial": s.Partial, "detail": s.Detail, "approvals": approvals, "recovery": recovery,
		"capabilities": caps}
	if len(s.ApprovalDetails) > 0 {
		out["approvalDetails"] = s.ApprovalDetails
	}
	if len(s.Trace) > 0 {
		out["trace"] = s.Trace
	}
	if s.Thinking != "" {
		out["thinking"] = s.Thinking
	}
	if s.ThinkingActive {
		out["thinkingActive"] = true
	}
	if s.ContextTokens != nil {
		out["contextTokens"] = *s.ContextTokens
	}
	if s.ContextWindow != nil {
		out["contextWindow"] = *s.ContextWindow
	}
	if s.Status != nil {
		out["status"] = s.Status
	}
	if s.Notice != nil {
		out["notice"] = s.Notice
	}
	if len(s.Commands) > 0 {
		out["commands"] = s.Commands
	}
	if s.FailedRequest != nil {
		fr := map[string]any{"messageId": s.FailedRequest.MessageID, "turnId": s.FailedRequest.TurnID, "text": s.FailedRequest.Text}
		if len(s.FailedRequest.Images) > 0 {
			fr["images"] = s.FailedRequest.Images
		}
		out["failedRequest"] = fr
	}
	if s.Source != "" {
		out["source"] = s.Source
	}
	if s.Model != "" {
		out["model"] = s.Model
	}
	if s.AccountID != "" {
		out["accountId"] = s.AccountID
	}
	if s.PermissionMode != "" {
		out["permissionMode"] = s.PermissionMode
	}
	if s.Effort != "" {
		out["effort"] = s.Effort
	}
	cfgForBackend := r.ConfigFor(id, s.Backend)
	if cfgForBackend.LongContext != nil {
		out["longContext"] = *cfgForBackend.LongContext
	}
	if cfgForBackend.ContextLimit != nil && *cfgForBackend.ContextLimit > 0 {
		out["contextLimit"] = int64(*cfgForBackend.ContextLimit)
	}
	if s.PendingSwitch != nil {
		ps := map[string]any{
			"phase":       s.PendingSwitch.Phase,
			"fromBackend": s.PendingSwitch.From.Identity.DriverID,
			"toBackend":   s.PendingSwitch.To.Identity.DriverID,
		}
		if s.PendingSwitch.ExpectedStrategy != "" {
			ps["expectedStrategy"] = s.PendingSwitch.ExpectedStrategy
		}
		if s.PendingSwitch.PlannedEntries > 0 {
			ps["plannedEntries"] = s.PendingSwitch.PlannedEntries
		}
		if s.PendingSwitch.OmittedEntries > 0 {
			ps["omittedEntries"] = s.PendingSwitch.OmittedEntries
		}
		if s.PendingSwitch.Reason != "" {
			ps["reason"] = s.PendingSwitch.Reason
		}
		out["pendingSwitch"] = ps
	}
	if s.LastSwitch != nil {
		out["lastSwitch"] = s.LastSwitch
	}
	if s.Token.AttemptID != "" {
		out["token"] = runtimeToken(s.Token)
	}
	return out, nil
}

// RuntimeSignals：注册在主会话运行时上的两个变化回调（见 NewConversationRuntime）。
//
// 它们和推给对话窗口的 conversations.runtimeChanged / conversations.changed 是同一次调用：
// 电脑上只有这一个进程，别的消费者（手机控制面的会话适配器）在这里挂一份，不另起轮询
// （运行时装好之后才挂的订阅者用 RuntimeListeners）。
type RuntimeSignals struct {
	// Changed：这一轮的状态变了（开始 / 结束 / 批准卡出现或回收 / 标题与元信息变化）；
	// 流式更新合并成低频的一次（SetStreamNotify 没设时也走它）
	Changed func(id string)
	// Stream：流式更新（每 50ms 一次），只给「还要在界面上刷半截回答」的订阅者
	Stream func(id string)
}

// NewConversationRuntime：构造主会话运行时并挂上变化回调（只接信号，不注册契约过程）。
// 返回的 onOff 退掉所有信号（测试与非契约宿主用）。
func NewConversationRuntime(s *convstore.Store, sig RuntimeSignals) (*mainchat.Registry, func()) {
	var registry *mainchat.Registry
	registry = mainchat.New(s, func(id string) {
		if sig.Changed != nil {
			sig.Changed(id)
		}
	})
	if sig.Stream != nil {
		registry.SetStreamNotify(sig.Stream)
	}
	off := func() {
		registry.SetStreamNotify(nil)
	}
	return registry, off
}

// RuntimeListeners：主会话运行时的变化回调，运行时装好之后再挂的订阅者（手机控制面的会话适配器）。
//
// InstallConversationRuntime 在进程启动很早时跑（那时手机控制面还没构造），运行时本身只认一份
// RuntimeSignals；所以这里留一个可后挂的订阅表：变化先按原样推给对话窗口（行为不变），再按注册顺序
// 转给订阅者。subscribe 之后才发生变化，不做回放：新订阅者自己先 List / History 一次。
//
// 回调可能在运行时的任意 goroutine 或被合并成低频一次的后台 goroutine 上跑：订阅者不得阻塞，
// 也不要在回调里再改运行时（适配器只记下来、稍后统一读一次状态）。
type listenerEntry struct {
	id uint64
	fn func(id string)
}

type RuntimeListeners struct {
	mu       sync.Mutex
	nextID   uint64
	changed  []listenerEntry
	stream   []listenerEntry
	streamOn bool
}

// AddChanged：订阅「这一轮的状态变了」（开始 / 结束 / 批准卡出现或回收 / 标题与元信息变化）。
// 返回取消函数（按唯一 ID 移除，避免同模板闭包互相误删）。
func (l *RuntimeListeners) AddChanged(fn func(id string)) func() {
	if l == nil || fn == nil {
		return func() {}
	}
	l.mu.Lock()
	l.nextID++
	id := l.nextID
	l.changed = append(l.changed, listenerEntry{id: id, fn: fn})
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		l.changed = removeListener(l.changed, id)
		l.mu.Unlock()
	}
}

// AddStream：订阅流式更新（每 50ms 一次，只在第一个订阅者到来时打开 SetStreamNotify）。
// 返回取消函数；最后一个订阅者退订时关掉流式通知（回到「只有 Changed」）。
func (l *RuntimeListeners) AddStream(fn func(id string), setStreamNotify func(func(string))) func() {
	if l == nil || fn == nil {
		return func() {}
	}
	l.mu.Lock()
	l.nextID++
	id := l.nextID
	l.stream = append(l.stream, listenerEntry{id: id, fn: fn})
	first := !l.streamOn
	l.streamOn = true
	l.mu.Unlock()
	if first && setStreamNotify != nil {
		setStreamNotify(l.streamChanged)
	}
	return func() {
		l.mu.Lock()
		l.stream = removeListener(l.stream, id)
		last := l.streamOn && len(l.stream) == 0
		if last {
			l.streamOn = false
		}
		l.mu.Unlock()
		if last && setStreamNotify != nil {
			setStreamNotify(nil)
		}
	}
}

// changedNotify：一次变化的订阅者（先快照再调，回调里退订不会卡住）。
func (l *RuntimeListeners) changedNotify(id string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	fns := make([]func(string), len(l.changed))
	for i, e := range l.changed {
		fns[i] = e.fn
	}
	l.mu.Unlock()
	for _, fn := range fns {
		fn(id)
	}
}

// streamChanged：一次流式更新的订阅者。
func (l *RuntimeListeners) streamChanged(id string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	fns := make([]func(string), len(l.stream))
	for i, e := range l.stream {
		fns[i] = e.fn
	}
	l.mu.Unlock()
	for _, fn := range fns {
		fn(id)
	}
}

func removeListener(list []listenerEntry, id uint64) []listenerEntry {
	for i, e := range list {
		if e.id == id {
			copy(list[i:], list[i+1:])
			list[len(list)-1] = listenerEntry{}
			return list[:len(list)-1]
		}
	}
	return list
}

func InstallConversationRuntime(router *contract.Router, s *convstore.Store) *mainchat.Registry {
	return InstallConversationRuntimeWith(router, s, nil)
}

// InstallConversationRuntimeWith：同 InstallConversationRuntime，另把可后挂的订阅表交给调用方
// （Bundle.RuntimeListeners；nil = 不暴露）。
func InstallConversationRuntimeWith(router *contract.Router, s *convstore.Store, listeners *RuntimeListeners) *mainchat.Registry {
	if listeners == nil {
		listeners = &RuntimeListeners{} // 没人要后挂口：仍然有一个（nil 方法在 nil 接收者上是安全的，但这里不靠它）
	}
	var registry *mainchat.Registry
	registry, _ = NewConversationRuntime(s, RuntimeSignals{
		Changed: func(id string) {
			if view, err := RuntimeView(registry, id); err == nil {
				router.EmitTo("conversations.runtimeChanged", view, "chat")
			}
			router.EmitTo("conversations.changed", map[string]any{"source": "runtime", "ids": []string{id}, "index": true}, "chat")
			listeners.changedNotify(id)
		},
		Stream: func(id string) {
			if view, err := RuntimeView(registry, id); err == nil {
				router.EmitTo("conversations.runtimeChanged", view, "chat")
			}
			listeners.streamChanged(id)
		},
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeCapabilities, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeCapabilitiesInputT) (gen.ConversationsRuntimeCapabilitiesOutputT, error) {
		detail := "Experimental explicit opt-in; API mode supports Nomi tools and approvals with a configured provider; installed CLI backends have unverified login and declared capability limits"
		if !convstore.ManagedSupported() {
			detail = "Managed runtime persistence is unsupported on this platform; existing API conversations remain available"
		}
		choices := registry.Choices(strVal(in.Id))
		if choices == nil {
			choices = []mainchat.RuntimeChoice{}
		}
		out := []map[string]any{}
		for _, c := range choices {
			degraded := c.Degraded
			if degraded == nil {
				degraded = []string{}
			}
			item := map[string]any{"id": c.ID, "available": c.Available, "status": c.Status, "detail": c.Detail, "login": c.Login, "requiresProject": c.RequiresProject, "degraded": degraded}
			if len(c.Accounts) > 0 {
				item["accounts"] = c.Accounts
			}
			if len(c.Models) > 0 {
				item["models"] = c.Models
			}
			if len(c.PermissionModes) > 0 {
				item["permissionModes"] = c.PermissionModes
			}
			if c.HasLocalLogin != nil {
				item["hasLocalLogin"] = *c.HasLocalLogin
			}
			if c.Bridges != nil {
				item["bridges"] = c.Bridges
			}
			out = append(out, item)
		}
		res, err := contract.Transcode[gen.ConversationsRuntimeCapabilitiesOutputT](map[string]any{
			"supported": convstore.ManagedSupported(),
			"backends":  registry.Available(),
			"detail":    detail,
			"choices":   out,
		})
		if err != nil {
			return gen.ConversationsRuntimeCapabilitiesOutputT{}, err
		}
		res.Backends = contract.NonNilSlice(res.Backends)
		res.Choices = contract.NonNilSlice(res.Choices)
		return res, nil
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeState, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeStateInputT) (gen.ConversationsRuntimeStateOutputT, error) {
		return runtimeViewAs[gen.ConversationsRuntimeStateOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeAdopt, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeAdoptInputT) (gen.ConversationsRuntimeAdoptOutputT, error) {
		var ctxLimit *float64
		if in.ContextLimit != nil {
			v := float64(*in.ContextLimit)
			ctxLimit = &v
		}
		err := registry.AdoptWithOptions(in.Id, in.Backend, in.Confirm, mainchat.SwitchOptions{
			Source:         strVal(in.Source),
			Model:          strVal(in.Model),
			Effort:         strVal(in.Effort),
			PermissionMode: strVal(in.PermissionMode),
			AccountID:      strVal(in.AccountId),
			LongContext:    strVal(in.LongContext),
			ContextLimit:   ctxLimit,
		})
		if err != nil {
			return gen.ConversationsRuntimeAdoptOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeAdoptOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeSelect, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeSelectInputT) (gen.ConversationsRuntimeSelectOutputT, error) {
		if err := registry.Select(in.Id, in.Backend); err != nil {
			return gen.ConversationsRuntimeSelectOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeSelectOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeSwitch, func(ctx context.Context, _ contract.Caller, in gen.ConversationsRuntimeSwitchInputT) (gen.ConversationsRuntimeSwitchOutputT, error) {
		expectedGen, err := toUint64Ptr(in.ExpectedGeneration)
		if err != nil {
			return gen.ConversationsRuntimeSwitchOutputT{}, badInput(err)
		}
		var ctxLimit *float64
		if in.ContextLimit != nil {
			v := float64(*in.ContextLimit)
			ctxLimit = &v
		}
		_, err = registry.Switch(ctx, in.Id, mainchat.SwitchOptions{
			Backend:            in.Backend,
			Source:             strVal(in.Source),
			Model:              strVal(in.Model),
			Effort:             strVal(in.Effort),
			PermissionMode:     strVal(in.PermissionMode),
			AccountID:          strVal(in.AccountId),
			LongContext:        strVal(in.LongContext),
			ContextLimit:       ctxLimit,
			Confirm:            in.Confirm,
			ConfirmUnsafe:      boolVal(in.ConfirmUnsafe),
			ExpectedGeneration: expectedGen,
		})
		if err != nil {
			return gen.ConversationsRuntimeSwitchOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeSwitchOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeSend, func(ctx context.Context, _ contract.Caller, in gen.ConversationsRuntimeSendInputT) (gen.ConversationsRuntimeSendOutputT, error) {
		if in.ExpectedGeneration < 0 {
			return gen.ConversationsRuntimeSendOutputT{}, badInput(errors.New("generation must be non-negative"))
		}
		token, err := registry.Send(ctx, in.Id, cr.Request{
			MessageID: in.MessageId,
			TurnID:    in.TurnId,
			Text:      in.Text,
			Images:    in.Images,
			Retry:     boolVal(in.Retry),
		}, uint64(in.ExpectedGeneration))
		if err != nil {
			return gen.ConversationsRuntimeSendOutputT{}, runtimeFail(err)
		}
		return contract.Transcode[gen.ConversationsRuntimeSendOutputT](runtimeToken(token))
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeCancel, func(ctx context.Context, _ contract.Caller, in gen.ConversationsRuntimeCancelInputT) (gen.ConversationsRuntimeCancelOutputT, error) {
		beforeGen, err := toUint64Ptr(in.BeforeGeneration)
		if err != nil {
			return gen.ConversationsRuntimeCancelOutputT{}, badInput(err)
		}
		if beforeGen != nil {
			turnID := strVal(in.TurnId)
			if turnID == "" {
				return gen.ConversationsRuntimeCancelOutputT{}, badInput(errors.New("turnId required"))
			}
			_, err = registry.CancelTurn(ctx, in.Id, turnID, *beforeGen)
		} else {
			_, err = registry.Cancel(ctx, in.Id)
		}
		if err != nil {
			return gen.ConversationsRuntimeCancelOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeCancelOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeApprove, func(ctx context.Context, _ contract.Caller, in gen.ConversationsRuntimeApproveInputT) (gen.ConversationsRuntimeApproveOutputT, error) {
		if in.Token.Generation < 0 {
			return gen.ConversationsRuntimeApproveOutputT{}, badInput(errors.New("generation must be non-negative"))
		}
		err := registry.ApproveOption(ctx, in.Id, cr.AttemptToken{
			ConversationID: in.Token.ConversationId,
			AttemptID:      in.Token.AttemptId,
			Generation:     uint64(in.Token.Generation),
		}, in.ApprovalId, in.Allow, strVal(in.OptionId))
		if err != nil {
			return gen.ConversationsRuntimeApproveOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeApproveOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeEdit, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeEditInputT) (gen.ConversationsRuntimeEditOutputT, error) {
		if err := registry.Edit(in.Id, in.MessageId, in.Text); err != nil {
			return gen.ConversationsRuntimeEditOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeEditOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeRelease, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeReleaseInputT) (gen.ConversationsRuntimeReleaseOutputT, error) {
		return nil, registry.Release(in.Id)
	})
	contract.CallTypedWithRaw(router, gen.ProcConversationsRuntimeResolve, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeResolveInputT, raw json.RawMessage) (gen.ConversationsRuntimeResolveOutputT, error) {
		var check struct {
			ExpectedGeneration *uint64 `json:"expectedGeneration"`
		}
		if err := json.Unmarshal(raw, &check); err != nil {
			return gen.ConversationsRuntimeResolveOutputT{}, badInput(err)
		}
		if check.ExpectedGeneration == nil {
			return gen.ConversationsRuntimeResolveOutputT{}, badInput(errors.New("expectedGeneration required"))
		}
		if err := registry.Resolve(in.Id, in.Decision, in.Confirm, check.ExpectedGeneration); err != nil {
			return gen.ConversationsRuntimeResolveOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeResolveOutputT](registry, in.Id)
	})
	contract.CallTyped(router, gen.ProcConversationsRuntimeRewind, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeRewindInputT) (gen.ConversationsRuntimeRewindOutputT, error) {
		expectedGen, err := toUint64Ptr(in.ExpectedGeneration)
		if err != nil {
			return gen.ConversationsRuntimeRewindOutputT{}, badInput(err)
		}
		if err := registry.Rewind(in.Id, in.MessageId, expectedGen); err != nil {
			return gen.ConversationsRuntimeRewindOutputT{}, runtimeFail(err)
		}
		return runtimeViewAs[gen.ConversationsRuntimeRewindOutputT](registry, in.Id)
	})
	contract.CallTypedWithRaw(router, gen.ProcConversationsRuntimeUpdateMeta, func(_ context.Context, _ contract.Caller, in gen.ConversationsRuntimeUpdateMetaInputT, raw json.RawMessage) (gen.ConversationsRuntimeUpdateMetaOutputT, error) {
		var optFields struct {
			PinnedAt        json.RawMessage `json:"pinnedAt"`
			ArchivedAt      json.RawMessage `json:"archivedAt"`
			ReasoningEffort json.RawMessage `json:"reasoningEffort"`
			LongContext     json.RawMessage `json:"longContext"`
		}
		if err := json.Unmarshal(raw, &optFields); err != nil {
			return nil, badInput(err)
		}
		parseOptTimestamp := func(field json.RawMessage) (set bool, val *int64, err error) {
			trimmed := bytes.TrimSpace(field)
			if len(trimmed) == 0 {
				return false, nil, nil
			}
			if string(trimmed) == "null" {
				return true, nil, nil
			}
			var v int64
			if err := json.Unmarshal(trimmed, &v); err != nil || v < 0 {
				return false, nil, errors.New("invalid timestamp")
			}
			return true, &v, nil
		}
		parseOptString := func(field json.RawMessage) (set bool, val *string, err error) {
			trimmed := bytes.TrimSpace(field)
			if len(trimmed) == 0 {
				return false, nil, nil
			}
			if string(trimmed) == "null" {
				return true, nil, nil
			}
			var s string
			if err := json.Unmarshal(trimmed, &s); err != nil || len(bytes.TrimSpace([]byte(s))) == 0 {
				return false, nil, errors.New("invalid string")
			}
			return true, &s, nil
		}
		parseOptLongContext := func(field json.RawMessage) (set bool, val *mainchat.ManagedLongContext, err error) {
			trimmed := bytes.TrimSpace(field)
			if len(trimmed) == 0 {
				return false, nil, nil
			}
			if string(trimmed) == "null" {
				return true, nil, nil
			}
			var obj struct {
				Model  *string  `json:"model"`
				On     *bool    `json:"on"`
				Tokens *float64 `json:"tokens"`
			}
			if err := json.Unmarshal(trimmed, &obj); err != nil || obj.Model == nil || obj.On == nil || len(bytes.TrimSpace([]byte(*obj.Model))) == 0 {
				return false, nil, errors.New("invalid longContext")
			}
			var tok *float64
			if obj.Tokens != nil && *obj.Tokens > 0 {
				v := *obj.Tokens
				tok = &v
			}
			return true, &mainchat.ManagedLongContext{Model: *obj.Model, On: *obj.On, Tokens: tok}, nil
		}
		pinSet, pinVal, err := parseOptTimestamp(optFields.PinnedAt)
		if err != nil {
			return nil, badInput(err)
		}
		archSet, archVal, err := parseOptTimestamp(optFields.ArchivedAt)
		if err != nil {
			return nil, badInput(err)
		}
		effortSet, effortVal, err := parseOptString(optFields.ReasoningEffort)
		if err != nil {
			return nil, badInput(err)
		}
		longSet, longVal, err := parseOptLongContext(optFields.LongContext)
		if err != nil {
			return nil, badInput(err)
		}
		err = registry.UpdateMeta(in.Id, mainchat.ManagedMetaPatch{
			Name:               in.Name,
			AutoTitle:          boolVal(in.AutoTitle),
			PinnedAtSet:        pinSet,
			PinnedAt:           pinVal,
			ArchivedAtSet:      archSet,
			ArchivedAt:         archVal,
			ReasoningEffortSet: effortSet,
			ReasoningEffort:    effortVal,
			LongContextSet:     longSet,
			LongContext:        longVal,
		})
		if err != nil {
			return nil, runtimeFail(err)
		}
		return nil, nil
	})
	return registry
}
