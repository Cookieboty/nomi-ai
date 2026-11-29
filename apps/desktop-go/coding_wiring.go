package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/igtools"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/delegate"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/sandbox"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/codingcli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/codinghandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/gwstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
)

type historyLog struct{}

func (historyLog) Warn(m string, d ...any) { log.Println(append([]any{"[history] WARN", m}, d...)...) }

// delegateHarness：delegate.Harness ← HarnessOrchestrator。DelegateService 跑在自己的 goroutine 上，
// 每次进编排器都拿 GIL；SendTab 的 Promise 在锁外等。
type delegateHarness struct{ o *harness.Orchestrator }

func gilErr[T any](fn func() T) (T, error) {
	type res struct {
		v   T
		err error
	}
	r := jsrt.Call(func() (r res) {
		defer func() {
			if x := recover(); x != nil {
				if t, ok := x.(jsrt.JSThrow); ok {
					r.err = t
					return
				}
				panic(x)
			}
		}()
		return res{v: fn()}
	})
	return r.v, r.err
}

func (h delegateHarness) State() *util.Obj         { return jsrt.Call(h.o.State) }
func (h delegateHarness) ListTabs() *util.Obj      { return jsrt.Call(h.o.ListTabs) }
func (h delegateHarness) RecentCwds() []string     { return jsrt.Call(h.o.RecentCwds) }
func (h delegateHarness) AutoApproveEnabled() bool { return jsrt.Call(h.o.AutoApproveEnabled) }
func (h delegateHarness) CreateTab(opts *util.Obj) (*util.Obj, error) {
	return gilErr(func() *util.Obj { return h.o.CreateTab(opts) })
}
func (h delegateHarness) SendTab(id, prompt string) (*util.Obj, error) {
	p, err := gilErr(func() *jsrt.Promise[*util.Obj] { return h.o.SendTab(id, prompt, nil, false) })
	if err != nil {
		return nil, err
	}
	return jsrt.Block(p)
}
func (h delegateHarness) CancelTab(id string) { jsrt.Run(func() { h.o.CancelTab(id) }) }
func (h delegateHarness) RebindDelegation(id string, del *util.Obj) error {
	ok, err := gilErr(func() bool { return h.o.RebindDelegation(id, del) })
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("tab not reusable")
	}
	return nil
}
func (h delegateHarness) CloseTab(id string) error {
	_, err := gilErr(func() *util.Obj { return h.o.CloseTab(id) })
	return err
}
func (h delegateHarness) RecoverTab(id string, dropSession bool) {
	_, _ = gilErr(func() bool { return h.o.RecoverDelegatedTab(id, dropSession) })
}

// delegateDesktop：delegate.Desktop ← DesktopService（broker / audit / receiversFor）
type delegateDesktop struct{ s *desktop.Service }

func (d delegateDesktop) WorkspaceOf(projectID any) desktop.Workspace {
	return d.s.Broker.WorkspaceOf(projectID)
}
func (d delegateDesktop) Guard(p any, need string, allowMissing bool) desktop.GuardResult {
	return d.s.Broker.Guard(p, need, allowMissing)
}
func (d delegateDesktop) GuardIn(ws desktop.Workspace, p any, need string, allowMissing bool) desktop.GuardResult {
	return d.s.Broker.GuardIn(ws, p, need, allowMissing)
}
func (d delegateDesktop) Authorize(i desktop.AuthorizeInput) desktop.Decision {
	return d.s.Broker.Authorize(i)
}
func (d delegateDesktop) AuthorizeIn(i desktop.AuthorizeInput) desktop.Decision {
	return d.s.Broker.AuthorizeIn(i)
}
func (d delegateDesktop) PermissionMode() string          { return d.s.Broker.PermissionMode() }
func (d delegateDesktop) MarkRead(signal context.Context) { d.s.Broker.MarkRead(signal) }
func (d delegateDesktop) CheckSend(p *desktop.Provider, signal context.Context, what string) string {
	return d.s.Broker.CheckSend(p, signal, what)
}

// ReceiversFor = desktop.receiversFor：有 ctx.provider 用 receiverOf，否则取候选角色的 provider
func (d delegateDesktop) ReceiversFor(p *tools.ToolCallProvider, roles []string) []*desktop.Provider {
	if p != nil {
		return []*desktop.Provider{d.s.ReceiverOf(p.ID, p.BaseURL)}
	}
	return d.s.ReceiversFor(nil, roles)
}
func (d delegateDesktop) AuditAppend(e desktop.AuditEntry, rawArgs any) { d.s.Audit.Append(e, rawArgs) }

// delegateGateway：delegate.Gateway ← harnessGateway(gateway) 的 defaults / models（Pick<HarnessGateway, ...>）
type delegateGateway struct{ g *gwstore.Service }

func (h delegateGateway) Defaults(cli string) *util.Obj { return h.g.CliDefaults(cli) }
func (h delegateGateway) Models() []*util.Obj           { return h.g.CliModels() }

// delegateTasks：delegate.TaskPort ← tasks.Service（后台委派 = 持续任务，docs/features/scheduling-calendar.md）
type delegateTasks struct{ s *tasks.Service }

func (t delegateTasks) CreateDelegated(i tasks.DelegatedInput) (tasks.Task, error) {
	return t.s.CreateDelegated(i)
}
func (t delegateTasks) Get(id string) *tasks.Record { return t.s.Get(id) }
func (t delegateTasks) Command(id string, c tasks.Command) tasks.CmdResult {
	r, err := t.s.Command(id, c)
	if err != nil {
		return tasks.CmdResult{Reason: err.Error()}
	}
	return r
}
func (t delegateTasks) Announced(id, attemptID string) bool { return t.s.Announced(id, attemptID) }
func (t delegateTasks) MarkAnnounced(id, attemptID string)  { t.s.MarkAnnounced(id, attemptID) }
func (t delegateTasks) OnChange(fn func(id string)) func()  { return t.s.OnChange(fn) }

var _ delegate.TaskPort = delegateTasks{}
var _ delegate.Gateway = delegateGateway{}
var _ delegate.Desktop = delegateDesktop{}
var _ delegate.Harness = delegateHarness{}

// wireCoding：构造 CliUpdateService / DelegateService / SessionHistoryService，
// 注册 cli.registry/plugin*、cliUpdate.*、delegate.*、history.* 过程。
// 账号（AccountService）提供 history 的 accountLabel / sessionAccount；网关提供 delegate 的 harnessGateway（defaults / models）
// 与 history 的 gatewaySession = gateway.servedSession（gw 为 nil 时依赖为空，可选）；
// history.delete permanently removes validated native session files after process exit.
func wireCoding(router *contract.Router, userData string, plugins *cli.CliPluginHost, d *desktop.Service, gw *gwstore.Service, reg tools.Registry, taskSvc *tasks.Service, onCliUpdated ...func(string)) func() {
	o, acc := harnessOrch, harnessAccounts
	var updates *cli.CliUpdateService
	var err error
	var refreshManaged func(string)
	if len(onCliUpdated) > 0 {
		refreshManaged = onCliUpdated[0]
	}
	jsrt.Run(func() {
		updates, err = cli.NewCliUpdateService(cli.CliUpdateOptions{
			Root: filepath.Join(userData, "cli-update"), Logger: stdLogger{}, Events: hostEvents{router},
			// Windows 上先排空（拆空闲进程，最多等 30 秒让进行中的轮次结束）
			Drain: func(kind string) *jsrt.Promise[int] {
				return jsrt.Async(func() (int, error) {
					o.RestartForUpgrade(kind)
					for i := 0; i < 60 && o.BusyTurns(kind) > 0; i++ {
						jsrt.Sleep(500 * time.Millisecond)
					}
					return o.BusyTurns(kind), nil
				})
			},
			OnUpdated: func(kind, _ string) {
				plugins.RefreshVersions()
				if refreshManaged != nil {
					refreshManaged(kind)
				}
			},
		})
	})
	if err != nil {
		log.Printf("[desktop-go] cliUpdate: %v", err)
		updates = nil
	}
	hasOfficialAcc := func(k string) bool {
		return acc != nil && jsrt.Call(func() bool { return acc.HasSignedInAccount(k) })
	}
	defaultOfficialAcc := func(k string) string {
		if acc == nil {
			return ""
		}
		return jsrt.Call(func() string {
			list, err := acc.List(k)
			if err != nil {
				return ""
			}
			firstLoggedIn := ""
			for _, raw := range list {
				o, _ := raw.(*util.Obj)
				if o == nil || !util.Truthy(o.Get("loggedIn")) {
					continue
				}
				id := util.Str(o.Get("id"))
				if id == "" {
					continue
				}
				if util.Truthy(o.Get("active")) {
					return id
				}
				if firstLoggedIn == "" {
					firstLoggedIn = id
				}
			}
			return firstLoggedIn
		})
	}
	officialModels := func(k, src string) []string {
		if o == nil {
			return nil
		}
		return jsrt.Call(func() []string { return o.CachedModelIDs(k, src) })
	}
	dd := delegate.Deps{
		Root: filepath.Join(userData, "delegate"), Harness: delegateHarness{o}, Desktop: delegateDesktop{d},
		Events: hostEvents{router}, Claims: delegateClaims, Edits: delegateEdits,
		InPlaceTracker: delegate.SharedInPlaceTracker,
		ExternalBusy: func(realGitRoot, callerConvID, parentTaskID string) bool {
			return externalGitRepoBusy(realGitRoot, callerConvID, "", parentTaskID)
		},
		// 内存守护正扣着新的 agent 时：同步委派等缓解（后台 Nomi 里）或改成后台委派（前台对话里）
		MemoryCritical:           fleetHolding,
		HasOfficialAccount:       hasOfficialAcc,
		DefaultOfficialAccountID: defaultOfficialAcc,
		HasLocalLogin:            func(k string) bool { return cli.DetectLocalLogin(k, "") },
		OfficialModels:           officialModels,
		SandboxStatus: func() string {
			if harnessOrch != nil {
				return jsrt.Call(harnessOrch.SandboxStatus)
			}
			if !sandbox.Supported() {
				return "unsupported"
			}
			if d != nil && d.Broker.CliSandboxEnabled() {
				return "on"
			}
			return "off"
		},
	}
	// 后台委派 = 持续任务（docs/features/scheduling-calendar.md）：排队、重试、重启续跑、验收都走任务
	if taskSvc != nil {
		dd.Tasks = delegateTasks{taskSvc}
	}
	var gatewaySession func(backend, sessionID string) bool
	if gw != nil {
		dd.Gateway = delegateGateway{gw}
		dd.ThirdPartyMain = func(k string) string { return util.Str(gw.CliDefaults(k).Get("model")) }
		gatewaySession = gw.ServedSession
		// 旧版本「本机登录」在 cli-launcher.json 记作 accountSource:"local"：无损同步到 gwstore.newTabSource="local"
		for _, kind := range builtin.Ordered {
			if !builtin.WithAccounts(kind) || cli.LauncherFor(kind).AccountSource != "local" {
				continue
			}
			def := gw.CliDefaults(kind)
			if def != nil && def.Get("source") == "official" && !util.Truthy(def.Get("accountId")) && !hasOfficialAcc(kind) {
				_ = gw.SetAssignment(kind, util.NewObj("newTabSource", "local"))
			}
		}
	}
	dlg := delegate.New(dd)
	delegateSvc.Store(dlg)
	// 调度策略的上限是同步委派与持续任务（含后台委派）合计：两边判断时都把对方在跑的算进来，
	// 一边空出名额就让另一边再排一次队
	if taskSvc != nil {
		rt := taskSvc.Runtime
		dlg.SetSharedLoad(rt.Load)
		rt.SetSharedLoad(dlg.Load)
		dlg.SetOnFreed(rt.Tick)
		rt.SetOnFreed(dlg.WakeSlots)
	}
	// 委派之后在子任务里接着跑的轮次（用户对话、沙箱授权后继续）也回报到来源对话
	if harnessOrch != nil {
		jsrt.Run(func() {
			harnessOrch.Events().On("tab-finished", func(v any) {
				e, ok := v.(harness.TabFinished)
				if !ok {
					return
				}
				// 只回报用户自己发的、沙箱授权后续跑的轮次；委派 / 任务自己的轮次由 finalize 回报
				if e.Origin != "user" && e.Origin != "sandbox" {
					return
				}
				taskID := delegate.NomiTaskOf(harnessOrch.ListTabs(), e.TabID)
				if taskID == "" {
					return
				}
				go dlg.ReportFollowUp(taskID, e.TabID, e.Ok, e.Text, e.Error, e.DurationMs)
			})
		})
	}
	// 提示词与工具门控按「现在有没有能委派的 agent」走（没有时 Nomi 自己写代码、跑命令）
	codingcli.Set(dlg.CliAvailable)
	// DesktopToolsPlugin：delegate.tools() 覆盖 registerIgTools 的占位（保持插入位置），dangerous 未声明
	if reg != nil {
		for _, def := range igtools.WithDangerousUnset(dlg.Tools()) {
			reg.Register(igtools.WithGate(def))
		}
	}
	history := jsrt.Call(func() *cli.SessionHistoryService {
		return cli.NewSessionHistoryService(cli.SessionHistoryDeps{
			ImageStore:     &cli.MessageImageStore{ChatRoot: filepath.Join(userData, "chat"), DirOK: cliImageDirectoryAllowed},
			Logger:         historyLog{},
			GatewaySession: gatewaySession,
			RemovePath: func(p string) *jsrt.Promise[struct{}] {
				return jsrt.Async(func() (struct{}, error) { return struct{}{}, os.RemoveAll(p) })
			},
			OpenKeys: func() map[string]bool {
				m := map[string]bool{}
				for _, k := range o.OpenSessionKeys() {
					m[k] = true
				}
				return m
			},
			CloseSession: o.CloseHistorySession,
			TabSession:   o.HistoryTabSession,
			CloseTab:     o.CloseTabAndWait,
			OpenTitle:    func(b, id, title string) { o.SyncOpenSessionTitle(b, id, title) },
			Hidden:       o.IsDelegatedSession,
			OpenTab: func(x *util.Obj) cli.HistoryOpenTabResult {
				r := o.OpenHistorySession(x)
				return cli.HistoryOpenTabResult{Tab: r.Get("tab"), Reused: r.Get("reused") == true}
			},
			AccountLabel: func(b, id string) string {
				if acc == nil {
					return ""
				}
				v, err := acc.HistoryAccountLabel(b, id)
				if err != nil {
					panic(rethrow(err))
				}
				l, _ := v.(string)
				return l
			},
			SessionAccount: func(b, id string) *cli.HistoryAccount {
				if acc == nil {
					return nil
				}
				a, err := acc.HistorySessionAccount(b, id)
				if err != nil {
					panic(rethrow(err))
				}
				if a == nil {
					return nil
				}
				id2, _ := a.Get("id").(string)
				l, _ := a.Get("label").(string)
				return &cli.HistoryAccount{ID: id2, Label: l}
			},
			SessionModel: func(b, id string) string {
				m, _ := o.SessionModel(b, id)
				return m
			},
			ClaudeConfigDirs: func() []string {
				if s := usageRef.Load(); s != nil {
					return s.ClaudeConfigDirs()
				}
				return nil
			},
		})
	})
	localAuth := cli.NewLocalAuthService(cli.LocalAuthDeps{
		ResolveBin: harness.ResolveEffectiveHarnessBin,
		Emit:       func(e *util.Obj) { router.Emit("cli.localAuthEvent", e) },
		OnChanged: func(kind string) {
			if o != nil {
				o.InvalidateModelCatalog(kind)
			}
			if refreshManaged != nil {
				go refreshManaged(kind)
			}
			router.EmitTo("cli.launcherChanged", cli.LaunchersView(), "chat")
		},
	})
	svc := codinghandlers.CodingServices{
		Plugins:   func() codinghandlers.Plugins { return plugins },
		Delegate:  func() codinghandlers.Delegate { return dlg },
		History:   func() codinghandlers.History { return history },
		LocalAuth: func() codinghandlers.LocalAuth { return localAuth },
		Updates: func() codinghandlers.Updates {
			if updates == nil {
				return nil
			}
			return updates
		},
		OnLauncherSaved: func(kind string, prev, next cli.LauncherSettings) {
			if o != nil {
				o.LauncherChanged(kind, prev, next)
			}
		},
	}
	codinghandlers.RegisterCoding(router, svc)
	return func() {
		jsrt.Run(localAuth.Dispose)
	}
}

// rethrow：账号服务的 JS 异常原样抛回
func rethrow(err error) any {
	if t, ok := err.(jsrt.JSThrow); ok {
		return t
	}
	return jsrt.JSThrow{Name: "Error", Message: err.Error()}
}
