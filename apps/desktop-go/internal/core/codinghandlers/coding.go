package codinghandlers

// cli.registry/plugin*、cliUpdate.*、delegate.*、history.*：每个过程委派给服务的公开方法，
// 服务在调用时由 getter 读取，缺了报 UNAVAILABLE（= need('<name>')）。

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/delegate"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Plugins = CliPluginHost 的公开面
type Plugins interface {
	Snapshot() *util.Obj
}

// Updates = CliUpdateService 的公开面
type Updates interface {
	Inspect(refresh bool) *jsrt.Promise[[]*util.Obj]
	PreviewUpdate(kind, scope string) *jsrt.Promise[*util.Obj]
	Run(kind, scope string) *jsrt.Promise[*util.Obj]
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
	List(backend string, o cli.HistoryPageOpts) *jsrt.Promise[*util.Obj]
	Index(backend string, o cli.HistoryPageOpts) *jsrt.Promise[*util.Obj]
	Open(backend, sessionID string) *jsrt.Promise[*util.Obj]
	Remove(backend, sessionID string) *jsrt.Promise[*util.Obj]
	RemoveTab(id string) *jsrt.Promise[*util.Obj]
}

// LocalAuth = LocalAuthService 的公开面（仅管理支持本机官方登录的 localOnly CLI）
type LocalAuth interface {
	Status(kind string, probe bool) *jsrt.Promise[*util.Obj]
	StartLogin(kind string) *jsrt.Promise[*util.Obj]
	CancelLogin(id string) bool
	Logout(kind string) *jsrt.Promise[*util.Obj]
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
	Plugins         func() Plugins
	Updates         func() Updates
	Delegate        func() Delegate
	History         func() History
	LocalAuth       func() LocalAuth
	OnLauncherSaved func(kind string, prev, next cli.LauncherSettings)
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

func runInGIL[Out any](f func() (Out, error)) (Out, error) {
	var zero Out
	var cerr error
	p := jsrt.Call(func() *jsrt.Promise[Out] {
		return jsrt.Async(func() (v Out, e error) {
			defer func() {
				if x := recover(); x != nil {
					if ce, ok := x.(*contract.Error); ok {
						cerr = ce
						return
					}
					panic(x)
				}
			}()
			return f()
		})
	})
	v, err := jsrt.Block(p)
	if cerr != nil {
		return zero, cerr
	}
	return v, err
}

// gilFn：将强类型回调包装为在 jsrt.Async 帧内执行、由 jsrt.Block 等待结果的处理函数。
func gilFn[In, Out any](f func(in In) (Out, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return func(_ context.Context, _ contract.Caller, in In) (Out, error) {
		return runInGIL(func() (Out, error) { return f(in) })
	}
}

// gilRawFn：同 gilFn，额外透传原始 JSON 供需要区分键是否显式出现的接口使用。
func gilRawFn[In, Out any](f func(in In, raw json.RawMessage) (Out, error)) func(context.Context, contract.Caller, In, json.RawMessage) (Out, error) {
	return func(_ context.Context, _ contract.Caller, in In, raw json.RawMessage) (Out, error) {
		return runInGIL(func() (Out, error) { return f(in, raw) })
	}
}

// plainFn：不进 GIL 直接调用（DelegateService 是 goroutine + 锁实现；
// 它回调编排器时自己 jsrt.Call，若在 GIL 帧里调用会自锁）。panic(JSThrow) = 抛错。
func plainFn[In, Out any](f func(in In) (Out, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return plainCtxFn(func(_ context.Context, in In) (Out, error) { return f(in) })
}

// plainCtxFn：同 plainFn，另外把这次调用的 ctx 交给处理函数（视图中止请求时它会被取消）。
func plainCtxFn[In, Out any](f func(ctx context.Context, in In) (Out, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return func(ctx context.Context, _ contract.Caller, in In) (v Out, err error) {
		defer func() {
			if x := recover(); x != nil {
				var zero Out
				switch e := x.(type) {
				case *contract.Error:
					v, err = zero, e
				case jsrt.JSThrow:
					v, err = zero, errors.New(e.Message)
				case util.JSError:
					v, err = zero, errors.New(e.Message)
				case *util.JSError:
					if e != nil {
						v, err = zero, errors.New(e.Message)
					} else {
						v, err = zero, errors.New("js error")
					}
				default:
					panic(x)
				}
			}
		}()
		return f(ctx, in)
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
	contract.CallTyped(r, gen.ProcCliRegistry, gilFn(func(gen.CliRegistryInputT) (gen.CliRegistryOutputT, error) {
		return contract.Transcode[gen.CliRegistryOutputT](plugins().Snapshot())
	}))
	contract.CallTyped(r, gen.ProcCliLauncherGet, gilFn(func(gen.CliLauncherGetInputT) (gen.CliLauncherGetOutputT, error) {
		return contract.Transcode[gen.CliLauncherGetOutputT](cli.LaunchersView())
	}))
	contract.CallTyped(r, gen.ProcCliLauncherSet, gilFn(func(in gen.CliLauncherSetInputT) (gen.CliLauncherSetOutputT, error) {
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
	contract.CallTyped(r, gen.ProcCliLocalAuthStatus, gilFn(func(in gen.CliLocalAuthStatusInputT) (gen.CliLocalAuthStatusOutputT, error) {
		return contract.Transcode[gen.CliLocalAuthStatusOutputT](await(localAuth().Status(in.Kind, derefBool(in.Probe))))
	}))
	contract.CallTyped(r, gen.ProcCliLocalAuthLoginStart, gilFn(func(in gen.CliLocalAuthLoginStartInputT) (gen.CliLocalAuthLoginStartOutputT, error) {
		return contract.Transcode[gen.CliLocalAuthLoginStartOutputT](await(localAuth().StartLogin(in.Kind)))
	}))
	contract.CallTyped(r, gen.ProcCliLocalAuthLoginCancel, gilFn(func(in gen.CliLocalAuthLoginCancelInputT) (gen.CliLocalAuthLoginCancelOutputT, error) {
		return localAuth().CancelLogin(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcCliLocalAuthLogout, gilFn(func(in gen.CliLocalAuthLogoutInputT) (gen.CliLocalAuthLogoutOutputT, error) {
		return contract.Transcode[gen.CliLocalAuthLogoutOutputT](await(localAuth().Logout(in.Kind)))
	}))

	// ── cliUpdate：安装 / 更新 ──
	// inspect 的探测在独立 goroutine 里跑，IPC 用 Block 等结果，不经过
	// jsrt.Go / Await 回等 GIL。启动阶段若有其它工作占着锁，检测仍能在超时前完成。
	contract.CallTyped(r, gen.ProcCliUpdateInspect, plainFn(func(in gen.CliUpdateInspectInputT) (gen.CliUpdateInspectOutputT, error) {
		v, err := jsrt.Block(updates().Inspect(derefBool(in.Refresh)))
		throwIf(err)
		out, err := contract.Transcode[gen.CliUpdateInspectOutputT](v)
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}))
	contract.CallTyped(r, gen.ProcCliUpdatePreview, gilFn(func(in gen.CliUpdatePreviewInputT) (gen.CliUpdatePreviewOutputT, error) {
		var scope any
		if in.Scope != nil {
			scope = *in.Scope
		}
		return contract.Transcode[gen.CliUpdatePreviewOutputT](await(updates().PreviewUpdate(cli.ToUpdatable(in.Kind), cli.ToScope(scope))))
	}))
	contract.CallTyped(r, gen.ProcCliUpdateRun, gilFn(func(in gen.CliUpdateRunInputT) (gen.CliUpdateRunOutputT, error) {
		var scope any
		if in.Scope != nil {
			scope = *in.Scope
		}
		return contract.Transcode[gen.CliUpdateRunOutputT](await(updates().Run(cli.ToUpdatable(in.Kind), cli.ToScope(scope))))
	}))
	contract.CallTyped(r, gen.ProcCliUpdateJob, gilFn(func(in gen.CliUpdateJobInputT) (gen.CliUpdateJobOutputT, error) {
		return transcodeNullable[gen.CliUpdateJobOutput](updates().Job(cli.ToUpdatable(in.Kind)))
	}))
	contract.CallTyped(r, gen.ProcCliUpdateBusy, gilFn(func(gen.CliUpdateBusyInputT) (gen.CliUpdateBusyOutputT, error) {
		return contract.NonNilSlice(updates().BusyKinds()), nil
	}))
	contract.CallTyped(r, gen.ProcCliUpdateEnvironment, gilFn(func(gen.CliUpdateEnvironmentInputT) (gen.CliUpdateEnvironmentOutputT, error) {
		return contract.Transcode[gen.CliUpdateEnvironmentOutputT](updates().Environment())
	}))
	contract.CallTyped(r, gen.ProcCliUpdateDismiss, gilFn(func(in gen.CliUpdateDismissInputT) (gen.CliUpdateDismissOutputT, error) {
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
	contract.CallTyped(r, gen.ProcHistoryList, gilFn(func(in gen.HistoryListInputT) (gen.HistoryListOutputT, error) {
		var opts cli.HistoryPageOpts
		if in.Options != nil {
			opts = toHistoryPageOpts(in.Options.Offset, in.Options.Limit, in.Options.Force)
		}
		return contract.Transcode[gen.HistoryListOutputT](await(history().List(in.Backend, opts)))
	}))
	contract.CallTyped(r, gen.ProcHistoryIndex, gilFn(func(in gen.HistoryIndexInputT) (gen.HistoryIndexOutputT, error) {
		var opts cli.HistoryPageOpts
		if in.Options != nil {
			opts = toHistoryPageOpts(in.Options.Offset, in.Options.Limit, in.Options.Force)
		}
		return contract.Transcode[gen.HistoryIndexOutputT](await(history().Index(in.Backend, opts)))
	}))
	contract.CallTyped(r, gen.ProcHistoryOpen, gilFn(func(in gen.HistoryOpenInputT) (gen.HistoryOpenOutputT, error) {
		return contract.Transcode[gen.HistoryOpenOutputT](await(history().Open(in.Backend, in.SessionId)))
	}))
	contract.CallTyped(r, gen.ProcHistoryDeleteTab, gilFn(func(in gen.HistoryDeleteTabInputT) (gen.HistoryDeleteTabOutputT, error) {
		return contract.Transcode[gen.HistoryDeleteTabOutputT](await(history().RemoveTab(in.Id)))
	}))
	contract.CallTyped(r, gen.ProcHistoryDelete, gilFn(func(in gen.HistoryDeleteInputT) (gen.HistoryDeleteOutputT, error) {
		return contract.Transcode[gen.HistoryDeleteOutputT](await(history().Remove(in.Backend, in.SessionId)))
	}))
}
