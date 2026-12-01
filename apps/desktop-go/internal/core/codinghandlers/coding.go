package codinghandlers

// cli.registry/plugin*、cliUpdate.*、delegate.*、history.*：每个过程委派给服务的公开方法，
// 服务在调用时由 getter 读取，缺了报 UNAVAILABLE（= need('<name>')）。

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/delegate"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Plugins = CliPluginHost 的公开面
type Plugins interface {
	Snapshot() *util.Obj
}

// Updates = CliUpdateService 的公开面
type Updates interface {
	Inspect(refresh bool) ([]*util.Obj, error)
	PreviewUpdate(kind, scope string) (*util.Obj, error)
	Run(kind, scope string) (*util.Obj, error)
	Job(kind string) *util.Obj
	BusyKinds() []string
	DismissJob(kind string) bool
	Environment() *util.Obj
}

// Delegate = DelegateService 的公开面（Pin 返回 "" = null）
type Delegate interface {
	Settings() *util.Obj
	SetSettings(raw any) (*util.Obj, error)
	Pin(name, turnID any) (string, error)
	ClearPin(turnID any)
	Dispatch(sig context.Context, in delegate.DispatchInput) (*util.Obj, error)
	StatusOf(taskID string) *util.Obj
}

// History = SessionHistoryService 的公开面
type History interface {
	List(backend string, o cli.HistoryPageOpts) (*util.Obj, error)
	Index(backend string, o cli.HistoryPageOpts) (*util.Obj, error)
	Open(backend, sessionID string) (*util.Obj, error)
	Remove(backend, sessionID string) (*util.Obj, error)
	RemoveTab(id string) (*util.Obj, error)
}

// LocalAuth = LocalAuthService 的公开面（仅管理支持本机官方登录的 localOnly CLI）
type LocalAuth interface {
	Status(kind string, probe bool) (*util.Obj, error)
	StartLogin(kind string) (*util.Obj, error)
	CancelLogin(id string) bool
	Logout(kind string) (*util.Obj, error)
}

var (
	_ Plugins   = (*cli.CliPluginHost)(nil)
	_ Updates   = (*cli.CliUpdateService)(nil)
	_ Delegate  = (*delegate.Service)(nil)
	_ History   = (*cli.SessionHistoryService)(nil)
	_ LocalAuth = (*cli.LocalAuthService)(nil)
)

// CodingServices：getter 返回 nil（无类型）= 服务不可用
type CodingServices struct {
	Plugins           func() Plugins
	Updates           func() Updates
	Delegate          func() Delegate
	History           func() History
	LocalAuth         func() LocalAuth
	OnLauncherSaved   func(kind string, prev, next cli.LauncherSettings)
	OnLocalAuthLogout func(kind string)
}

func need[T any](get func() T, name string) T {
	var v T
	if get != nil {
		v = get()
	}
	if any(v) == nil {
		panic(&contract.Error{Code: "UNAVAILABLE", Message: "Service '" + name + "' is not available"})
	}
	return v
}

func recoverHandlerErr(x any) error {
	switch e := x.(type) {
	case *contract.Error:
		return e
	case util.JSError:
		return errors.New(e.Message)
	case *util.JSError:
		if e != nil {
			return errors.New(e.Message)
		}
		return errors.New("js error")
	default:
		return nil
	}
}

// plainFn：将强类型回调包装为直接执行的处理函数。panic(util.JSError) = 抛错。
func plainFn[In, Out any](f func(in In) (Out, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return plainCtxFn(func(_ context.Context, in In) (Out, error) { return f(in) })
}

// plainCtxFn：同 plainFn，另外把这次调用的 ctx 交给处理函数（视图中止请求时它会被取消）。
func plainCtxFn[In, Out any](f func(ctx context.Context, in In) (Out, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return func(ctx context.Context, _ contract.Caller, in In) (v Out, err error) {
		defer func() {
			if x := recover(); x != nil {
				if re := recoverHandlerErr(x); re != nil {
					var zero Out
					v, err = zero, re
					return
				}
				panic(x)
			}
		}()
		return f(ctx, in)
	}
}

// plainRawFn：同 plainFn，额外透传原始 JSON 供需要区分键是否显式出现的接口使用。
func plainRawFn[In, Out any](f func(in In, raw json.RawMessage) (Out, error)) func(context.Context, contract.Caller, In, json.RawMessage) (Out, error) {
	return func(_ context.Context, _ contract.Caller, in In, raw json.RawMessage) (v Out, err error) {
		defer func() {
			if x := recover(); x != nil {
				if re := recoverHandlerErr(x); re != nil {
					var zero Out
					v, err = zero, re
					return
				}
				panic(x)
			}
		}()
		return f(in, raw)
	}
}

func throwIf(err error) {
	if err != nil {
		panic(util.JSError{Message: err.Error()})
	}
}

func derefBool(p *bool) bool {
	return p != nil && *p
}

func transcodeNullable[Out any](v *util.Obj) (*Out, error) {
	if v == nil {
		return nil, nil
	}
	out, err := contract.Transcode[Out](v)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func structToObj(v any) *util.Obj {
	b, err := json.Marshal(v)
	if err != nil {
		return util.NewObj()
	}
	parsed, _ := util.Parse(b)
	if o := util.AsObj(parsed); o != nil {
		return o
	}
	return util.NewObj()
}

func structToAnySlice[T any](items []T) []any {
	if items == nil {
		return nil
	}
	b, err := json.Marshal(items)
	if err != nil {
		return nil
	}
	parsed, _ := util.Parse(b)
	arr, _ := parsed.([]any)
	return arr
}

func stringsToAnyOrNil(s []string) any {
	if s == nil {
		return nil
	}
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func rawHasKey(raw json.RawMessage, key string) bool {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	_, ok := m[key]
	return ok
}

func toHistoryPageOpts(offset, limit *float64, force *bool) cli.HistoryPageOpts {
	return cli.HistoryPageOpts{Offset: offset, Limit: limit, Force: derefBool(force)}
}

// RegisterCoding 挂上 cli.registry、cliUpdate.*、delegate.*、history.*
func RegisterCoding(r *contract.Router, s CodingServices) {
	plugins := func() Plugins { return need(s.Plugins, "cliPlugins") }
	updates := func() Updates { return need(s.Updates, "cliUpdate") }
	dlg := func() Delegate { return need(s.Delegate, "delegate") }
	history := func() History { return need(s.History, "history") }
	localAuth := func() LocalAuth { return need(s.LocalAuth, "cliLocalAuth") }

	// ── cli：插件注册表 ──
	contract.CallTyped(r, gen.ProcCliRegistry, plainFn(func(gen.CliRegistryInputT) (gen.CliRegistryOutputT, error) {
		return contract.Transcode[gen.CliRegistryOutputT](plugins().Snapshot())
	}))
	contract.CallTyped(r, gen.ProcCliLauncherGet, plainFn(func(gen.CliLauncherGetInputT) (gen.CliLauncherGetOutputT, error) {
		return contract.Transcode[gen.CliLauncherGetOutputT](cli.LaunchersView())
	}))
	contract.CallTyped(r, gen.ProcCliLauncherSet, plainFn(func(in gen.CliLauncherSetInputT) (gen.CliLauncherSetOutputT, error) {
		prev := cli.LauncherFor(in.Kind)
		throwIf(cli.SaveLauncher(in.Kind, cli.LauncherSettings{
			Enabled:       in.Settings.Enabled,
			Command:       in.Settings.Command,
			AccountSource: derefOpt(in.Settings.AccountSource),
		}))
		next := cli.LauncherFor(in.Kind)
		if s.OnLauncherSaved != nil && prev != next {
			s.OnLauncherSaved(in.Kind, prev, next)
		}
		if prev != next {
			r.EmitTo("cli.launcherChanged", cli.LaunchersView(), "chat")
		}
		return contract.Transcode[gen.CliLauncherSetOutputT](cli.LauncherViewFor(in.Kind))
	}))
	contract.CallTyped(r, gen.ProcCliLauncherTest, plainFn(func(in gen.CliLauncherTestInputT) (gen.CliLauncherTestOutputT, error) {
		version, err := cli.TestLauncherVersion(in.Kind, in.Command)
		throwIf(err)
		return gen.CliLauncherTestOutput{Version: version}, nil
	}))
	contract.CallTyped(r, gen.ProcCliLocalAuthStatus, plainFn(func(in gen.CliLocalAuthStatusInputT) (gen.CliLocalAuthStatusOutputT, error) {
		v, err := localAuth().Status(in.Kind, derefBool(in.Probe))
		throwIf(err)
		return contract.Transcode[gen.CliLocalAuthStatusOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcCliLocalAuthLoginStart, plainFn(func(in gen.CliLocalAuthLoginStartInputT) (gen.CliLocalAuthLoginStartOutputT, error) {
		v, err := localAuth().StartLogin(in.Kind)
		throwIf(err)
		return contract.Transcode[gen.CliLocalAuthLoginStartOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcCliLocalAuthLoginCancel, plainFn(func(in gen.CliLocalAuthLoginCancelInputT) (gen.CliLocalAuthLoginCancelOutputT, error) {
		return localAuth().CancelLogin(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcCliLocalAuthLogout, plainFn(func(in gen.CliLocalAuthLogoutInputT) (gen.CliLocalAuthLogoutOutputT, error) {
		v, err := localAuth().Logout(in.Kind)
		throwIf(err)
		if s.OnLocalAuthLogout != nil {
			s.OnLocalAuthLogout(in.Kind)
		}
		return contract.Transcode[gen.CliLocalAuthLogoutOutputT](v)
	}))

	// ── cliUpdate：安装 / 更新 ──
	contract.CallTyped(r, gen.ProcCliUpdateInspect, plainFn(func(in gen.CliUpdateInspectInputT) (gen.CliUpdateInspectOutputT, error) {
		v, err := updates().Inspect(derefBool(in.Refresh))
		throwIf(err)
		out, err := contract.Transcode[gen.CliUpdateInspectOutputT](v)
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}))
	contract.CallTyped(r, gen.ProcCliUpdatePreview, plainFn(func(in gen.CliUpdatePreviewInputT) (gen.CliUpdatePreviewOutputT, error) {
		var scope any
		if in.Scope != nil {
			scope = *in.Scope
		}
		v, err := updates().PreviewUpdate(cli.ToUpdatable(in.Kind), cli.ToScope(scope))
		throwIf(err)
		return contract.Transcode[gen.CliUpdatePreviewOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcCliUpdateRun, plainFn(func(in gen.CliUpdateRunInputT) (gen.CliUpdateRunOutputT, error) {
		var scope any
		if in.Scope != nil {
			scope = *in.Scope
		}
		v, err := updates().Run(cli.ToUpdatable(in.Kind), cli.ToScope(scope))
		throwIf(err)
		return contract.Transcode[gen.CliUpdateRunOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcCliUpdateJob, plainFn(func(in gen.CliUpdateJobInputT) (gen.CliUpdateJobOutputT, error) {
		return transcodeNullable[gen.CliUpdateJobOutput](updates().Job(cli.ToUpdatable(in.Kind)))
	}))
	contract.CallTyped(r, gen.ProcCliUpdateBusy, plainFn(func(gen.CliUpdateBusyInputT) (gen.CliUpdateBusyOutputT, error) {
		return contract.NonNilSlice(updates().BusyKinds()), nil
	}))
	contract.CallTyped(r, gen.ProcCliUpdateEnvironment, plainFn(func(gen.CliUpdateEnvironmentInputT) (gen.CliUpdateEnvironmentOutputT, error) {
		return contract.Transcode[gen.CliUpdateEnvironmentOutputT](updates().Environment())
	}))
	contract.CallTyped(r, gen.ProcCliUpdateDismiss, plainFn(func(in gen.CliUpdateDismissInputT) (gen.CliUpdateDismissOutputT, error) {
		return updates().DismissJob(cli.ToUpdatable(in.Kind)), nil
	}))

	// ── delegate：委派 ──
	contract.CallTyped(r, gen.ProcDelegateSettings, plainFn(func(gen.DelegateSettingsInputT) (gen.DelegateSettingsOutputT, error) {
		return contract.Transcode[gen.DelegateSettingsOutputT](dlg().Settings())
	}))
	contract.CallTyped(r, gen.ProcDelegateSetSettings, plainFn(func(in gen.DelegateSetSettingsInputT) (gen.DelegateSetSettingsOutputT, error) {
		var raw any
		if in.Settings != nil {
			raw = structToObj(in.Settings)
		}
		v, err := dlg().SetSettings(raw)
		throwIf(err)
		return contract.Transcode[gen.DelegateSetSettingsOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcDelegatePin, plainFn(func(in gen.DelegatePinInputT) (gen.DelegatePinOutputT, error) {
		var target any
		if in.Cli != nil {
			target = *in.Cli
		}
		if in.PresetId != nil && *in.PresetId != "" && (in.Cli == nil || *in.Cli == "") {
			target = "preset:" + *in.PresetId
		}
		v, err := dlg().Pin(target, in.TurnId)
		throwIf(err)
		if v == "" {
			return nil, nil
		}
		return &v, nil
	}))
	contract.CallTyped(r, gen.ProcDelegateClearPin, plainFn(func(in gen.DelegateClearPinInputT) (gen.DelegateClearPinOutputT, error) {
		dlg().ClearPin(in.TurnId)
		return true, nil
	}))
	contract.CallTyped(r, gen.ProcDelegateDispatch, plainCtxFn(func(ctx context.Context, in gen.DelegateDispatchInputT) (gen.DelegateDispatchOutputT, error) {
		v, err := dlg().Dispatch(ctx, delegate.DispatchInput{
			Cli:             derefOpt(in.Cli),
			PresetID:        derefOpt(in.PresetId),
			Source:          derefOpt(in.Source),
			AccountID:       derefOpt(in.AccountId),
			Model:           derefOpt(in.Model),
			ReasoningEffort: derefOpt(in.ReasoningEffort),
			Goal:            in.Goal,
			Context:         derefOpt(in.Context),
			ConversationID:  derefOpt(in.ConversationId),
			ProjectID:       derefOpt(in.ProjectId),
			TurnID:          derefOpt(in.TurnId),
		})
		throwIf(err)
		return contract.Transcode[gen.DelegateDispatchOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcDelegateStatus, plainFn(func(in gen.DelegateStatusInputT) (gen.DelegateStatusOutputT, error) {
		return transcodeNullable[gen.DelegateStatusOutput](dlg().StatusOf(in.TaskId))
	}))

	// ── history：CLI 会话记录 ──
	contract.CallTyped(r, gen.ProcHistoryList, plainFn(func(in gen.HistoryListInputT) (gen.HistoryListOutputT, error) {
		var opts cli.HistoryPageOpts
		if in.Options != nil {
			opts = toHistoryPageOpts(in.Options.Offset, in.Options.Limit, in.Options.Force)
		}
		v, err := history().List(in.Backend, opts)
		throwIf(err)
		return contract.Transcode[gen.HistoryListOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcHistoryIndex, plainFn(func(in gen.HistoryIndexInputT) (gen.HistoryIndexOutputT, error) {
		var opts cli.HistoryPageOpts
		if in.Options != nil {
			opts = toHistoryPageOpts(in.Options.Offset, in.Options.Limit, in.Options.Force)
		}
		v, err := history().Index(in.Backend, opts)
		throwIf(err)
		return contract.Transcode[gen.HistoryIndexOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcHistoryOpen, plainFn(func(in gen.HistoryOpenInputT) (gen.HistoryOpenOutputT, error) {
		v, err := history().Open(in.Backend, in.SessionId)
		throwIf(err)
		return contract.Transcode[gen.HistoryOpenOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcHistoryDeleteTab, plainFn(func(in gen.HistoryDeleteTabInputT) (gen.HistoryDeleteTabOutputT, error) {
		v, err := history().RemoveTab(in.Id)
		throwIf(err)
		return contract.Transcode[gen.HistoryDeleteTabOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcHistoryDelete, plainFn(func(in gen.HistoryDeleteInputT) (gen.HistoryDeleteOutputT, error) {
		v, err := history().Remove(in.Backend, in.SessionId)
		throwIf(err)
		return contract.Transcode[gen.HistoryDeleteOutputT](v)
	}))
}
