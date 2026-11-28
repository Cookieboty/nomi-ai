package shellhandlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mainchat"
)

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
	case errors.Is(err, cr.ErrBadEdit), errors.Is(err, cr.ErrPermission), errors.Is(err, convstore.ErrBadID), errors.Is(err, mainchat.ErrSwitchForbidden):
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
	if lc := r.ConfigFor(id, s.Backend).LongContext; lc != nil {
		out["longContext"] = *lc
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
type RuntimeListeners struct {
	mu       sync.Mutex
	changed  []func(id string)
	stream   []func(id string)
	streamOn bool
}

// AddChanged：订阅「这一轮的状态变了」（开始 / 结束 / 批准卡出现或回收 / 标题与元信息变化）。
// 返回取消函数（进程运行期间一般不用退订）。
func (l *RuntimeListeners) AddChanged(fn func(id string)) func() {
	if l == nil || fn == nil {
		return func() {}
	}
	l.mu.Lock()
	l.changed = append(l.changed, fn)
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		l.changed = removeListener(l.changed, fn)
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
	l.stream = append(l.stream, fn)
	first := !l.streamOn
	l.streamOn = true
	l.mu.Unlock()
	if first && setStreamNotify != nil {
		setStreamNotify(l.streamChanged)
	}
	return func() {
		l.mu.Lock()
		l.stream = removeListener(l.stream, fn)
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
	fns := append([]func(string){}, l.changed...)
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
	fns := append([]func(string){}, l.stream...)
	l.mu.Unlock()
	for _, fn := range fns {
		fn(id)
	}
}

func removeListener(list []func(string), fn func(string)) []func(string) {
	// 函数值不可比较：按指针在同一个槽位上找（闭包 / 方法值都能认出来）
	want := reflect.ValueOf(fn).Pointer()
	out := list[:0]
	removed := false
	for _, f := range list {
		if !removed && reflect.ValueOf(f).Pointer() == want {
			removed = true
			continue
		}
		out = append(out, f)
	}
	return out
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
	router.Call("conversations.runtimeCapabilities", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct{ ID string }
		if len(bytes.TrimSpace(raw)) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, badInput(err)
			}
		}
		detail := "Experimental explicit opt-in; API mode supports Nomi tools and approvals with a configured provider; installed CLI backends have unverified login and declared capability limits"
		if !convstore.ManagedSupported() {
			detail = "Managed runtime persistence is unsupported on this platform; existing API conversations remain available"
		}
		choices := registry.Choices(in.ID)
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
		return map[string]any{"supported": convstore.ManagedSupported(), "backends": registry.Available(), "detail": detail, "choices": out}, nil
	})
	for _, name := range []string{"State", "Adopt", "Select", "Switch", "Send", "Cancel", "Approve", "Edit", "Release", "Resolve"} {
		op := name
		router.Call("conversations.runtime"+op, func(ctx context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				ID, Backend, MessageID, TurnID, Text, ApprovalID, Decision    string
				Source, Model, Effort, PermissionMode, AccountID, LongContext string
				Images                                                        []string
				ExpectedGeneration                                            *uint64
				BeforeGeneration                                              *uint64
				Confirm, ConfirmUnsafe, Retry, Allow                          bool
				Token                                                         struct {
					ConversationID, AttemptID string
					Generation                uint64
				}
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, badInput(err)
			}
			var err error
			switch op {
			case "Adopt":
				err = registry.AdoptWithOptions(in.ID, in.Backend, in.Confirm, mainchat.SwitchOptions{
					Source:         in.Source,
					Model:          in.Model,
					Effort:         in.Effort,
					PermissionMode: in.PermissionMode,
					AccountID:      in.AccountID,
					LongContext:    in.LongContext,
				})
			case "Select":
				err = registry.Select(in.ID, in.Backend)
			case "Switch":
				_, err = registry.Switch(ctx, in.ID, mainchat.SwitchOptions{
					Backend:            in.Backend,
					Source:             in.Source,
					Model:              in.Model,
					Effort:             in.Effort,
					PermissionMode:     in.PermissionMode,
					AccountID:          in.AccountID,
					LongContext:        in.LongContext,
					Confirm:            in.Confirm,
					ConfirmUnsafe:      in.ConfirmUnsafe,
					ExpectedGeneration: in.ExpectedGeneration,
				})
			case "Send":
				var expected uint64
				if in.ExpectedGeneration != nil {
					expected = *in.ExpectedGeneration
				}
				var token cr.AttemptToken
				token, err = registry.Send(ctx, in.ID, cr.Request{MessageID: in.MessageID, TurnID: in.TurnID, Text: in.Text, Images: in.Images, Retry: in.Retry}, expected)
				if err != nil {
					return nil, runtimeFail(err)
				}
				return runtimeToken(token), nil
			case "Cancel":
				if in.BeforeGeneration != nil {
					if in.TurnID == "" {
						return nil, badInput(errors.New("turnId required"))
					}
					_, err = registry.CancelTurn(ctx, in.ID, in.TurnID, *in.BeforeGeneration)
				} else {
					_, err = registry.Cancel(ctx, in.ID)
				}
			case "Approve":
				err = registry.Approve(ctx, in.ID, cr.AttemptToken{ConversationID: in.Token.ConversationID, AttemptID: in.Token.AttemptID, Generation: in.Token.Generation}, in.ApprovalID, in.Allow)
			case "Edit":
				err = registry.Edit(in.ID, in.MessageID, in.Text)
			case "Release":
				return nil, registry.Release(in.ID)
			case "Resolve":
				if in.ExpectedGeneration == nil {
					return nil, badInput(errors.New("expectedGeneration required"))
				}
				err = registry.Resolve(in.ID, in.Decision, in.Confirm, in.ExpectedGeneration)
			}
			if err != nil {
				return nil, runtimeFail(err)
			}
			return RuntimeView(registry, in.ID)
		})
	}
	router.Call("conversations.runtimeRewind", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			ID                 string  `json:"id"`
			MessageID          string  `json:"messageId"`
			ExpectedGeneration *uint64 `json:"expectedGeneration"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, badInput(err)
		}
		if err := registry.Rewind(in.ID, in.MessageID, in.ExpectedGeneration); err != nil {
			return nil, runtimeFail(err)
		}
		return RuntimeView(registry, in.ID)
	})
	router.Call("conversations.runtimeUpdateMeta", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			ID              string          `json:"id"`
			Name            *string         `json:"name"`
			AutoTitle       bool            `json:"autoTitle"`
			PinnedAt        json.RawMessage `json:"pinnedAt"`
			ArchivedAt      json.RawMessage `json:"archivedAt"`
			ReasoningEffort json.RawMessage `json:"reasoningEffort"`
			LongContext     json.RawMessage `json:"longContext"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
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
				Model *string `json:"model"`
				On    *bool   `json:"on"`
			}
			if err := json.Unmarshal(trimmed, &obj); err != nil || obj.Model == nil || obj.On == nil || len(bytes.TrimSpace([]byte(*obj.Model))) == 0 {
				return false, nil, errors.New("invalid longContext")
			}
			return true, &mainchat.ManagedLongContext{Model: *obj.Model, On: *obj.On}, nil
		}
		pinSet, pinVal, err := parseOptTimestamp(in.PinnedAt)
		if err != nil {
			return nil, badInput(err)
		}
		archSet, archVal, err := parseOptTimestamp(in.ArchivedAt)
		if err != nil {
			return nil, badInput(err)
		}
		effortSet, effortVal, err := parseOptString(in.ReasoningEffort)
		if err != nil {
			return nil, badInput(err)
		}
		longSet, longVal, err := parseOptLongContext(in.LongContext)
		if err != nil {
			return nil, badInput(err)
		}
		err = registry.UpdateMeta(in.ID, mainchat.ManagedMetaPatch{
			Name:               in.Name,
			AutoTitle:          in.AutoTitle,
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
