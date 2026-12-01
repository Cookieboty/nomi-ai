package harness

// Gemini / Grok / 其余内置 ACP 助手的长驻会话。

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/shared"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/gemini"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// acpTurn = AcpTurn。
type acpTurn struct {
	denied bool
	events []*util.Obj
	text   string
	breaks []float64
}

// acpLiveSession = AcpLiveSession。
type acpLiveSession struct {
	launchSig          string
	backend            string // gemini | grok | 其余内置 ACP 助手
	model, effort      *string
	effectiveModel     string
	child              *gatedChild
	driver             *drivers.AcpDriver
	sessionID          *string
	resumed            *bool
	cwd                string
	permissionMode     string
	turn               *acpTurn
	perms              map[string]func(allow *bool, optionID string)
	permOrder          []string
	questions          map[string]func(*util.Obj, bool)
	commands           []any
	lastActivityAt     float64
	ready              *util.Future[struct{}]
	modeChange         *modeChange
	unsupportedModeIDs map[string]bool
	recycleAfterTurn   bool
	used               bool
}

func (l *acpLiveSession) setPermLocked(id string, f func(*bool, string)) {
	if _, ok := l.perms[id]; !ok {
		l.permOrder = append(l.permOrder, id)
	}
	l.perms[id] = f
}
func (l *acpLiveSession) delPermLocked(id string) {
	delete(l.perms, id)
	l.permOrder = delOrder(l.permOrder, id)
}

// takePermsLocked 取出并保留待在锁外取消的权限回调。
func (l *acpLiveSession) takePermsLocked() []func() {
	var out []func()
	for _, id := range append([]string{}, l.permOrder...) {
		if f := l.perms[id]; f != nil {
			fn := f
			out = append(out, func() { fn(nil, "") })
		}
	}
	return out
}

func (l *acpLiveSession) setQuestionLocked(id string, f func(*util.Obj, bool)) {
	if l.questions == nil {
		l.questions = map[string]func(*util.Obj, bool){}
	}
	l.questions[id] = f
}
func (l *acpLiveSession) delQuestionLocked(id string) { delete(l.questions, id) }

// acpUnavailableError = AcpUnavailableError（如带 fallbackTransport 的 CLI 退回 exec）。
type acpUnavailableError struct {
	msg   string
	cause error
}

func (e *acpUnavailableError) Error() string { return e.msg }
func (e *acpUnavailableError) Unwrap() error { return e.cause }

// causeError = new Error(msg, { cause })。
type causeError struct {
	msg   string
	cause error
}

func (e *causeError) Error() string { return e.msg }
func (e *causeError) Unwrap() error { return e.cause }

func withCause(msg string, cause error) error { return &causeError{msg, cause} }

// acpAuthRequiredRe：ACP 建会话时 CLI 说还没登录（Kimi Code、MiniMax Code 都回 -32000 "Authentication required"）
var acpAuthRequiredRe = regexp.MustCompile(`(?i)authentication required|auth_required|run .* login`)

// acpDisplayName：内置助手的显示名（没有时统称 CLI）。
func acpDisplayName(backend string) string {
	return cli.AcpDisplayName(backend)
}

func acpUntrustedModeErr(backend, cwd string, err error) error {
	if err == nil {
		return nil
	}
	cap := builtin.Acp(backend)
	if cap != nil && cap.IsUntrustedModeError != nil && cap.IsUntrustedModeError(err.Error()) {
		return gemini.NewUntrustedError(cwd, err)
	}
	return nil
}

func acpUntrustedExitErr(backend, cwd string, exitCode *int, stderr string, err error) error {
	cap := builtin.Acp(backend)
	if cap != nil && cap.IsUntrustedExit != nil && cap.IsUntrustedExit(exitCode, stderr) {
		return gemini.NewUntrustedError(cwd, err)
	}
	return nil
}

func strsOf(v any) []string {
	out := []string{}
	if a, ok := v.([]any); ok {
		for _, x := range a {
			out = append(out, util.JSString(x))
		}
	} else if a, ok := v.([]string); ok {
		out = append(out, a...)
	}
	return out
}

func (o *Orchestrator) ensureAcpLive(tab *util.Obj, signal *util.AbortSignal) *util.Future[*acpLiveSession] {
	return util.AsyncFuture(func() (*acpLiveSession, error) {
		id := str(tab, "id")
		o.mu.Lock()
		var mc *modeChange
		if l := o.live.acp[id]; l != nil {
			mc = l.modeChange
		}
		o.mu.Unlock()
		if mc != nil {
			_, _ = mc.done.Wait()
		}

		o.mu.Lock()
		existing := o.live.acp[id]
		curTab := o.tabLocked(id)
		var tabSnap *util.Obj
		if curTab != nil {
			tabSnap = curTab.Clone()
		} else {
			tabSnap = tab.Clone()
		}
		var existingCwd, existingSig string
		var existingReady *util.Future[struct{}]
		var existingDrv *drivers.AcpDriver
		if existing != nil {
			existingCwd = existing.cwd
			existingSig = existing.launchSig
			existingReady = existing.ready
			existingDrv = existing.driver
		}
		o.mu.Unlock()

		launch := o.launchFor(tabSnap)
		if existing != nil && existingCwd == str(tabSnap, "cwd") && existingSig == launch.sig && !existingDrv.Closed() {
			if _, err := existingReady.Wait(); err != nil {
				return nil, err
			}
			if _, err := o.syncTabBinding(tabSnap).Wait(); err != nil {
				return nil, err
			}
			return o.confirmAcpMode(tabSnap, existing).Wait()
		}
		if existing != nil {
			o.teardownAcpLive(id)
		}
		spawnLaunch, err := o.bindTabLaunch(tabSnap, launch).Wait()
		if err != nil {
			return nil, err
		}
		backend := str(tabSnap, "backend")
		if !builtin.UsesAcp(backend) {
			return nil, errors.New(i18n.T("electron.common.cli-not-found-set-nomi-use-mock", builtin.FullName(backend)))
		}
		name := acpDisplayName(backend)
		var bin string
		var argv []string
		var prefix []string
		{
			found, leading := resolveSessionBin(backend, launch.official)
			prefix = leading
			if found == "" {
				throw(i18n.T("electron.common.cli-not-found-set-nomi-use-mock", builtin.FullName(backend)))
			}
			bin = found
			argv = builtin.AcpArgs(backend)
			argv = append(argv, cli.AcpExtraArgs(backend, o.extraDirs(tabSnap))...)
		}
		useNode := IsScript(bin)
		tabCwd := str(tabSnap, "cwd")
		o.checkCwd(tabCwd)
		cmd, args := bin, append(prefix, argv...)
		if useNode {
			cmd, args = nodeExecPath(), append([]string{bin}, args...)
		}
		child := gate(o.spawnCLI(tabSnap, cmd, args, tabCwd, o.taskEnv(tabSnap, o.childEnv(useNode, spawnLaunch, nil))))
		o.watchTabRelease(tabSnap, child)
		var stderrMu sync.Mutex
		stderrTail := ""
		child.OnStderr(func(c string) {
			stderrMu.Lock()
			stderrTail = clisdk.SliceFrom(stderrTail+c, -4000)
			stderrMu.Unlock()
			o.d.Logger.Warn("harness "+backend+" stderr", clisdk.Slice0(c, 500))
		})
		idle := geminiPromptIdleMs
		if o.d.GeminiPromptIdleMs != nil {
			idle = int(*o.d.GeminiPromptIdleMs)
		}
		driverOpts := drivers.AcpDriverOptions{
			Child:              child,
			PermissionIDPrefix: sp("acp-perm-"),
			PromptIdleMs:       &idle,
			RPC:                rpc.ConnectionOptions{TimeoutMessage: cli.AcpTimeoutMessageFor(backend)},
			Kill:               killTree,
		}
		cli.ApplyAcpCapability(&driverOpts, backend)
		driver := drivers.NewAcpDriver(driverOpts)
		readyFuture := util.NewFuture[struct{}]()
		live := &acpLiveSession{
			backend: backend, launchSig: spawnLaunch.sig, child: child, driver: driver, cwd: tabCwd,
			permissionMode: str(tabSnap, "permissionMode"), perms: map[string]func(*bool, string){},
			questions: map[string]func(*util.Obj, bool){}, unsupportedModeIDs: map[string]bool{},
			lastActivityAt: nowMs(), ready: readyFuture,
		}
		driver.On(func(e clisdk.SessionEvent) {
			o.mu.Lock()
			live.lastActivityAt = nowMs()
			o.mu.Unlock()
			if e.Get("kind") == "commands" {
				cmds, _ := e.Get("commands").([]any)
				if cmds == nil {
					cmds = []any{}
				}
				o.mu.Lock()
				live.commands = cmds
				o.mu.Unlock()
				o.emitEvent(id, util.NewObj("type", "commands", "commands", cmds))
				return
			}
			if e.Get("kind") == "harness" {
				ev := util.AsObj(e.Get("event"))
				if ev == nil {
					return
				}
				evTyp := ev.Get("type")
				if evTyp == "session-info" {
					if title := util.JSTrim(jsStr(ev.Get("title"))); title != "" {
						o.applyAcpSessionTitle(id, live, title)
					}
					return
				}
				if evTyp == "config-update" {
					if m := util.JSTrim(jsStr(ev.Get("model"))); m != "" && m != "cli-default" {
						o.mu.Lock()
						live.effectiveModel = m
						o.mu.Unlock()
					}
					o.emitEvent(id, ev)
					return
				}
				if evTyp == "agent" || evTyp == "agent-text" || evTyp == "agent-text-delta" {
					o.mu.Lock()
					hasTurn := live.turn != nil
					o.mu.Unlock()
					if hasTurn {
						o.onAcpEvents(id, live, []*util.Obj{ev})
					} else {
						o.emitEvent(id, ev)
					}
					return
				}
				if truthy(e.Get("turnId")) {
					o.mu.Lock()
					hasTurn := live.turn != nil
					o.mu.Unlock()
					if hasTurn {
						o.onAcpEvents(id, live, []*util.Obj{ev})
					}
				}
				return
			}
			if e.Get("kind") == "question" {
				pid := jsStr(e.Get("id"))
				qfn := func(body *util.Obj, cancel bool) {
					o.mu.Lock()
					live.delQuestionLocked(pid)
					o.mu.Unlock()
					driver.RespondQuestion(pid, body, cancel)
				}
				o.mu.Lock()
				live.setQuestionLocked(pid, qfn)
				o.mu.Unlock()
				if o.QuestionHook != nil {
					o.QuestionHook(id, util.NewObj("type", "question", "protocol", "acp",
						"id", pid, "method", e.Get("method"), "params", e.Get("params")))
					return
				}
				qfn(nil, true)
				return
			}
			if e.Get("kind") != "permission" {
				return
			}
			pid := jsStr(e.Get("id"))
			o.mu.Lock()
			live.setPermLocked(pid, func(allow *bool, optionID string) {
				o.mu.Lock()
				live.delPermLocked(pid)
				if allow != nil && !*allow && live.turn != nil {
					live.turn.denied = true
				}
				o.mu.Unlock()
				if optionID != "" {
					ans := util.NewObj("optionId", optionID)
					if allow != nil {
						ans.Set("allow", *allow)
					}
					driver.RespondPermission(pid, ans)
					return
				}
				dec := "cancel"
				if allow != nil {
					dec = "deny"
					if *allow {
						dec = "allow"
					}
				}
				driver.RespondPermission(pid, util.NewObj("decision", dec))
			})
			o.mu.Unlock()
			req := util.AsObj(e.Get("request"))
			var summary, toolName, opts any
			if req != nil {
				summary = req.Get("summary")
				toolName = req.Get("toolName")
				opts = req.Get("options")
			}
			pev := util.NewObj("type", "permission", "id", pid, "summary", summary)
			if toolName != nil && util.Str(toolName) != "" {
				pev.Set("toolName", toolName)
			}
			if opts != nil {
				pev.Set("options", opts)
			}
			o.onAcpEvents(id, live, []*util.Obj{
				WithPermissionExpiry(pev, o.PermissionTimeoutMs(id)),
			})
		})
		child.OnClose(func(*int, string) {
			o.mu.Lock()
			if o.live.acp[id] == live {
				o.live.delAcp(id)
			}
			var act teardownActions
			o.collectClearPermissionTimeoutsLocked(id, &act)
			act.acpPerms = append(act.acpPerms, live.takePermsLocked()...)
			o.mu.Unlock()
			act.run(o)
		})
		o.mu.Lock()
		o.live.setAcp(id, live)
		delete(o.dormant, id)
		o.startIdleSweepLocked()
		var resume *string
		if s, ok := tabSnap.Get("cliSessionId").(string); ok {
			resume = &s
		}
		o.mu.Unlock()

		startErr := func() error {
			var sid *string
			var modeNow any
			mcpServers := o.acpComputerServers(tabSnap)
			if builtin.InteractiveOnly(backend) {
				mcpServers = []any{}
			}
			r, err := driver.Start(clisdk.StartOptions{Cwd: tabCwd, ResumeID: resume, Signal: signal, AdditionalDirectories: o.extraDirs(tabSnap),
				McpServers: mcpServers}).Wait()
			if err == nil {
				if cli.LocalAuthSupported(backend) {
					cli.SetLocalAuthCache(backend, true)
				}
				if s, ok := r.Get("sessionId").(string); ok {
					sid = &s
				}
				if v, ok := r.Get("resumed").(bool); ok {
					o.mu.Lock()
					live.resumed = &v
					o.mu.Unlock()
				}
				if why, _ := r.Get("resumeError").(string); why != "" {
					o.d.Logger.Warn("harness ACP resume failed, started a new session", errors.New(why))
				}
				modeNow = r.Get("currentModeId")
			} else if err.Error() != "ACP agent returned no session" {
				// 没登录（ACP 的 auth_required）：内置的告诉用户去哪里登录，别只给一句英文报错
				if acpAuthRequiredRe.MatchString(err.Error()) && builtin.WithAccounts(backend) {
					return errors.New(i18n.T("electron.common.cli-needs-sign-in", name))
				}
				if acpAuthRequiredRe.MatchString(err.Error()) && builtin.LocalOnly(backend) {
					if cli.LocalAuthSupported(backend) {
						cli.SetLocalAuthCache(backend, false)
					}
					binName := backend
					if bins := builtin.Binaries(backend); len(bins) > 0 && bins[0] != "" {
						binName = bins[0]
					}
					if cli.LocalAuthSupported(backend) {
						return errors.New(i18n.T("electron.common.cli-local-auth-needs-sign-in", name, binName))
					}
					return errors.New(i18n.T("electron.common.cli-local-needs-sign-in", name, binName))
				}
				if acpAuthRequiredRe.MatchString(err.Error()) {
					if cap := builtin.Acp(backend); cap != nil && cap.AuthRequiredKey != "" {
						return errors.New(i18n.T(cap.AuthRequiredKey))
					}
				}
				return err
			}
			if sid == nil || *sid == "" {
				return errors.New(i18n.T("electron.common.didn-t-return-a-session", name))
			}
			o.mu.Lock()
			stillAlive := !signal.Aborted() && o.tabLocked(id) != nil && o.live.acp[id] == live
			if stillAlive {
				live.sessionID = sid
				live.effectiveModel = currentAcpSessionModel(driver.SessionRaw)
				if driver.SessionRaw != nil {
					if cat := cli.ParseAcpSessionCatalog(backend, driver.SessionRaw); cat != nil {
						if live.effectiveModel == "" {
							if dm := util.AsObj(cat.Get("defaultModel")); dm != nil {
								if mid := strings.TrimSpace(util.Str(dm.Get("id"))); mid != "" && mid != "cli-default" {
									live.effectiveModel = mid
								}
							}
						}
						if models, _ := cat.Get("models").([]any); len(models) > 0 && cli.SupportsModelOverride(backend) {
							if src := o.sourceOf(o.tabLocked(id)); src != "thirdParty" {
								cacheKey := modelCatalogCacheKey(backend, src)
								o.modelCatalogs[cacheKey] = catalogEntry{at: nowMs(), catalog: cat}
								o.saveModelCatalogsLocked()
							}
						}
					}
				}
			}
			o.mu.Unlock()
			if !stillAlive {
				return errors.New(i18n.T("electron.common.aborted"))
			}
			if title := util.JSTrim(driver.SessionTitle); title != "" {
				o.applyAcpSessionTitle(id, live, title)
			}
			o.noteLiveSession(id, backend, tabCwd, *sid)

			sbxStatus := o.SandboxStatus()
			o.mu.Lock()
			cur := o.tabLocked(id)
			initMode := str(tabSnap, "permissionMode")
			adoptedHistoryMode := false
			var chEff *changedEffect
			if cur != nil {
				initMode = str(cur, "permissionMode")
				if cur.Get("permissionModeSource") == "history-cli" {
					if m, ok := modeNow.(string); ok {
						cliMode := cli.FromCliPermissionMode(backend, m)
						if cliMode == "" {
							cur.Delete("permissionModeSource")
							ce := o.prepareChangedLocked(sbxStatus)
							chEff = &ce
						} else if cliMode != "bypass" {
							initMode = cliMode
							cur.Set("permissionMode", cliMode)
							cur.Delete("permissionModeSource")
							adoptedHistoryMode = true
							ce := o.prepareChangedLocked(sbxStatus)
							chEff = &ce
						} else {
							cur.Delete("permissionModeSource")
							ce := o.prepareChangedLocked(sbxStatus)
							chEff = &ce
						}
					}
				}
				if adoptedHistoryMode {
					cur.Delete("permissionModeCli")
				}
			}
			o.mu.Unlock()
			if chEff != nil {
				o.flushChanged(*chEff)
			}

			if !adoptedHistoryMode && cli.AcpModeID(backend, initMode) != "" {
				appliedModeID, e := o.applyAcpSessionMode(live, initMode, modeNow, signal).Wait()
				if e != nil {
					why := rpc.InnermostMessage(e.Error())
					if ue := acpUntrustedModeErr(backend, tabCwd, e); ue != nil {
						return ue
					}
					return withCause(i18n.T("electron.common.cli-did-not-confirm-the-permission-mode-so", name, why), e)
				}
				o.mu.Lock()
				updateAcpPermissionModeCli(o.tabLocked(id), backend, initMode, appliedModeID)
				o.mu.Unlock()
			}
			o.mu.Lock()
			live.permissionMode = initMode
			o.mu.Unlock()
			return nil
		}()

		readyFuture.Settle(struct{}{}, startErr)
		if startErr != nil {
			o.teardownAcpLive(id)
			if signal.Aborted() {
				return nil, withCause(i18n.T("electron.common.aborted"), startErr)
			}
			exited := startErr.Error() == rpc.RPCExited
			if exited {
				stderrMu.Lock()
				tailRaw := stderrTail
				stderrMu.Unlock()
				if ue := acpUntrustedExitErr(backend, tabCwd, child.ExitCode(), tailRaw, startErr); ue != nil {
					return nil, ue
				}
				if builtin.FallbackTransport(backend) != "" {
					return nil, &acpUnavailableError{i18n.T("electron.common.couldn-t-start-an-acp-session", name, i18n.T("electron.common.the-process-exited")), startErr}
				}
				tail := clisdk.SliceFrom(util.JSTrim(tailRaw), -300)
				if tail == "" {
					tail = i18n.T("electron.common.the-process-exited")
				}
				return nil, withCause(i18n.T("electron.common.couldn-t-start-an-acp-session", name, tail), startErr)
			}
			return nil, startErr
		}
		o.mu.Lock()
		latest := o.tabLocked(id)
		if latest != nil {
			tabSnap = latest.Clone()
		}
		o.mu.Unlock()
		return o.confirmAcpMode(tabSnap, live).Wait()
	})
}

// isUnsupportedAcpModeError：ACP 对端因不支持目标 modeId 返回了 Invalid params(-32602) 或同类提示。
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
		strings.Contains(lower, "invalid mode")
}

// updateAcpPermissionModeCli：当实际下发给 ACP 的模式退回到 default（对应 manual）而标签处于更高档位时，
// 在 permissionModeCli 里记下实际下发档，防止对端推回 current_mode_update 时把标签的 permissionMode 顶掉。
func updateAcpPermissionModeCli(tab *util.Obj, backend, tabMode, appliedModeID string) {
	if tab == nil {
		return
	}
	if appliedModeID == "" || appliedModeID == cli.AcpModeID(backend, tabMode) {
		tab.Delete("permissionModeCli")
		return
	}
	if mapped := cli.FromCliPermissionMode(backend, appliedModeID); mapped != "" && mapped != tabMode {
		tab.Set("permissionModeCli", mapped)
		return
	}
	tab.Delete("permissionModeCli")
}

// applyAcpSessionMode：下发 ACP session/set_mode；非只读（非 plan）且非 default 模式遇到不支持的 modeId
// （如 Grok 1.0.89 仅接受 plan/default/agent/ask 而拒收 bypassPermissions/acceptEdits）时回退到 default
// （非 bypass 工具权限由宿主审批回调接管）。plan 档绝不降级。
func (o *Orchestrator) applyAcpSessionMode(live *acpLiveSession, mode string, modeNow any, signal *util.AbortSignal) *util.Future[string] {
	return util.AsyncFuture(func() (string, error) {
		want := cli.AcpModeID(live.backend, mode)
		if want == "" {
			return "", nil
		}
		if modeNow == want {
			return want, nil
		}
		canFallback := mode != "plan" && want != "default"
		o.mu.Lock()
		unsupported := live.unsupportedModeIDs[want]
		o.mu.Unlock()
		shouldFallbackDirectly := canFallback && (unsupported ||
			(len(live.driver.AvailableModes) > 0 &&
				!slices.Contains(live.driver.AvailableModes, want) &&
				slices.Contains(live.driver.AvailableModes, "default")))
		if !shouldFallbackDirectly {
			if _, e := live.driver.SetPermissionModeSignal(want, signal).Wait(); e == nil {
				return want, nil
			} else {
				if ue := acpUntrustedModeErr(live.backend, live.cwd, e); ue != nil {
					return "", e
				}
				if !canFallback || !isUnsupportedAcpModeError(e) {
					return "", e
				}
				o.mu.Lock()
				live.unsupportedModeIDs[want] = true
				o.mu.Unlock()
			}
		}
		if modeNow != "default" {
			if _, e := live.driver.SetPermissionModeSignal("default", signal).Wait(); e != nil {
				return "", e
			}
		}
		o.d.Logger.Warn("harness acp mode unsupported, fell back to default", util.NewObj("backend", live.backend, "mode", mode, "want", want))
		return "default", nil
	})
}

// confirmAcpMode：发送前确认档位（#72）。
func (o *Orchestrator) confirmAcpMode(tab *util.Obj, live *acpLiveSession) *util.Future[*acpLiveSession] {
	return util.AsyncFuture(func() (*acpLiveSession, error) {
		id := str(tab, "id")
		var failure error
		for i := 0; i < 4; i++ {
			o.mu.Lock()
			if o.live.acp[id] != live {
				o.mu.Unlock()
				break
			}
			mc := live.modeChange
			if mc != nil {
				o.mu.Unlock()
				if _, e := mc.done.Wait(); e != nil {
					failure = e
				}
				continue
			}
			curTab := o.tabLocked(id)
			wantMode := str(tab, "permissionMode")
			if curTab != nil {
				wantMode = str(curTab, "permissionMode")
			}
			if live.permissionMode == wantMode {
				o.mu.Unlock()
				return live, nil
			}
			req := o.switchAcpModeLocked(id, live, wantMode)
			o.mu.Unlock()
			if req != nil {
				o.runAcpModeChange(*req)
			}
		}
		if failure != nil {
			return nil, failure
		}
		return nil, errors.New(i18n.T("electron.common.the-cli-session-ended-this-message-was-not", acpDisplayName(live.backend)))
	})
}

func (o *Orchestrator) onAcpEvents(tabID string, live *acpLiveSession, evs []*util.Obj) {
	sbxStatus := o.SandboxStatus()
	for _, raw := range evs {
		ev := WithPermissionExpiry(clisdk.StampEvent(raw, nowMs()), o.PermissionTimeoutMs(tabID))
		if ev.Get("type") == "user-message" {
			o.receiveUserImages(tabID, ev)
			continue
		}
		ev = o.normalizeImageEvent(tabID, ev)
		var chEff *changedEffect
		o.mu.Lock()
		if turn := live.turn; turn != nil {
			turn.text, turn.breaks, ev = cli.FoldAssistantEvent(turn.text, turn.breaks, ev)
			if ev.Get("type") != "text-delta" {
				turn.events = append(turn.events, ev)
			}
		}
		if ev.Get("type") == "permission" {
			ev = MarkApprovePlanIfExit(ev)
		}
		if ev.Get("type") == "status" && truthy(ev.Get("permissionMode")) {
			chEff = o.applyCliPermissionModeLocked(tabID, jsStr(ev.Get("permissionMode")), sbxStatus)
		}
		o.mu.Unlock()
		if chEff != nil {
			o.flushChanged(*chEff)
		}

		o.emitEvent(tabID, ev)
		if ev.Get("type") == "permission" {
			reqID := jsStr(ev.Get("id"))
			o.mu.Lock()
			o.armPermissionTimeoutLocked(tabID, reqID)
			tab := o.tabLocked(tabID)
			var tabSnap *util.Obj
			if tab != nil {
				tabSnap = tab.Clone()
			}
			active := o.activeTabID
			bypass := o.bypassInEffectLocked(tabID)
			hasTask := o.hasManagedTask(tabSnap)
			o.mu.Unlock()
			pev := ev
			notify := func() {
				title := any(acpDisplayName(live.backend))
				if tabSnap != nil && tabSnap.Get("title") != nil {
					title = tabSnap.Get("title")
				}
				o.events.Emit("permission-needed", util.NewObj(
					"tabId", tabID, "title", title, "backend", live.backend, "summary", pev.Get("summary"),
					"background", active != tabID || !o.appFocused()))
			}
			if pev.Get("kind") == "approve-plan" {
				notify()
			} else if !bypass && hasTask {
				time.AfterFunc(120*time.Millisecond, func() {
					o.mu.Lock()
					m := o.pendingPerms.Get(tabID)
					has := !o.disposed && m != nil && m[reqID] != nil
					o.mu.Unlock()
					if has {
						notify()
					}
				})
			} else {
				o.allowIfBypass(tabID, reqID, notify)
			}
		}
	}
}

func (o *Orchestrator) runAcp(tab *util.Obj, prompt string, signal *util.AbortSignal, images []cli.NormalizedImage) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		id := str(tab, "id")
		live, err := o.ensureAcpLive(tab, signal).Wait()
		if err != nil {
			return nil, err
		}
		ok, err := o.syncAcpOverrides(tab, live).Wait()
		if err != nil {
			return nil, err
		}
		if !ok {
			o.teardownAcpLive(id)
			if live, err = o.ensureAcpLive(tab, signal).Wait(); err != nil {
				return nil, err
			}
		}
		if signal.Aborted() {
			return nil, errors.New(i18n.T("electron.common.aborted"))
		}
		compactMethod := ""
		if cap := builtin.Acp(live.backend); cap != nil {
			compactMethod = cap.CompactMethod
		}
		compact := compactMethod != "" && isCompactCommand(prompt) && len(images) == 0

		o.mu.Lock()
		if live.turn != nil {
			o.mu.Unlock()
			return nil, errors.New(i18n.T("electron.common.previous-turn-still-running"))
		}
		// 新会话还没发过消息：没有可压缩的内容
		if compact && str(tab, "cliSessionId") == "" && !live.used {
			o.mu.Unlock()
			return nil, errors.New(i18n.T("electron.common.nothing-to-compact-yet"))
		}
		turn := &acpTurn{events: []*util.Obj{}, breaks: []float64{}}
		live.turn = turn
		live.used = true
		live.lastActivityAt = nowMs()
		o.mu.Unlock()

		defer func() {
			o.mu.Lock()
			if live.turn == turn {
				live.turn = nil
			}
			live.lastActivityAt = nowMs()
			shouldTeardown := live.recycleAfterTurn && o.live.acp[id] == live
			o.mu.Unlock()
			if shouldTeardown {
				o.teardownAcpLive(id)
			}
		}()
		in := clisdk.TurnInput{Text: prompt, OnTimeout: func() {
			o.mu.Lock()
			perms := live.takePermsLocked()
			live.recycleAfterTurn = true
			o.mu.Unlock()
			for _, fn := range perms {
				fn()
			}
		}}
		if len(images) > 0 {
			in.Blocks = cli.AcpPromptParts(prompt, images)
		}
		var sent clisdk.TurnResult
		if compact {
			sent, err = live.driver.Compact(compactMethod, clisdk.TurnInput{OnTimeout: in.OnTimeout}).Wait()
			// 这个版本没有压缩扩展方法：退回原样发 /compact（CLI 自己的命令）
			var re *rpc.Error
			if errors.As(err, &re) && util.JSString(re.Code) == "-32601" {
				sent, err = live.driver.Send(in).Wait()
			}
		} else {
			sent, err = live.driver.Send(in).Wait()
		}
		if err != nil {
			return nil, err
		}
		r := util.AsObj(sent.Get("raw"))
		var stop any
		var meta *util.Obj
		if r != nil {
			stop = r.Get("stopReason")
			meta = util.AsObj(r.Get("_meta"))
		}
		o.mu.Lock()
		denied := turn.denied
		stopReq := o.stopRequested[id]
		turnText := turn.text
		turnBreaks := append([]float64{}, turn.breaks...)
		turnEvents := append([]*util.Obj{}, turn.events...)
		liveSID := live.sessionID
		effLiveModel := live.effectiveModel
		o.mu.Unlock()

		if stop == "cancelled" && !(denied && !stopReq) {
			return nil, errors.New(i18n.T("electron.common.aborted"))
		}
		if stop == "cancelled" && util.JSTrim(turnText) == "" {
			turnText = i18n.T("electron.common.you-denied-this-tool-call-so-this-turn")
		}
		var tc *util.Obj
		var metaUsage, metaAny any
		if meta != nil {
			metaAny = meta
			tc = util.AsObj(util.AsObj(meta.Get("quota")).Get("token_count"))
			metaUsage = meta.Get("usage")
		}
		ctx := shared.AcpMetaContext(metaAny).Clone()
		if u := util.AsObj(sent.Get("usage")); u != nil {
			ctx.Assign(u)
		}
		var topUsage any
		if r != nil {
			topUsage = r.Get("usage")
		}
		var turnUsage *util.Obj
		if tu := shared.ParseUsage(topUsage, nil, nil); tu != nil {
			turnUsage = tu
		} else if tc != nil && (tc.Has("input_tokens") || tc.Has("output_tokens")) {
			turnUsage = util.NewObj()
			if tc.Has("input_tokens") {
				turnUsage.Set("inputTokens", tc.Get("input_tokens"))
			}
			if tc.Has("output_tokens") {
				turnUsage.Set("outputTokens", tc.Get("output_tokens"))
			}
		} else {
			turnUsage = shared.ParseUsage(metaUsage, nil, nil)
		}
		var usageObj *util.Obj
		if turnUsage != nil || ctx.Len() > 0 {
			usageObj = util.NewObj()
			if turnUsage != nil {
				usageObj.Assign(turnUsage)
			}
			usageObj.Assign(ctx)
		}
		done := util.NewObj("type", "done", "text", turnText)
		if liveSID != nil {
			done.Set("sessionId", *liveSID)
		}
		if effModel := extractAcpTabResponseModel(r, meta, ctx); effModel != "" {
			done.Set("model", effModel)
		} else if effLiveModel != "" && effLiveModel != "cli-default" {
			done.Set("model", effLiveModel)
		} else if live.driver != nil {
			if curModel := currentAcpSessionModel(live.driver.SessionRaw); curModel != "" {
				done.Set("model", curModel)
			}
		}
		if usageObj != nil {
			done.Set("usage", usageObj)
		}
		turnEvents = append(turnEvents, done)
		o.mu.Lock()
		turn.events = turnEvents
		turn.text = turnText
		o.mu.Unlock()
		o.emitEvent(id, done)
		text := turnText
		if text == "" {
			if compact {
				text = i18n.T("electron.common.context-compacted")
			} else {
				text = i18n.T("electron.common.no-text-output")
			}
		}
		res := util.NewObj("text", text, "sessionId", ptrAny(liveSID), "events", evsAny(turnEvents))
		if len(turnBreaks) > 0 {
			res.Set("textBreaks", breaksAny(turnBreaks))
		}
		return res, nil
	})
}

// syncAcpOverrides：Grok / Antigravity 等支持原地选模型的 ACP 助手模型与思考深度同步；false = 换新进程。
func (o *Orchestrator) syncAcpOverrides(tab *util.Obj, live *acpLiveSession) *util.Future[bool] {
	return util.AsyncFuture(func() (bool, error) {
		o.mu.Lock()
		sid := live.sessionID
		liveModel := live.model
		liveEffort := live.effort
		o.mu.Unlock()
		if !builtin.UsesAcp(live.backend) || !cli.SupportsModelOverride(live.backend) || sid == nil || *sid == "" {
			return true, nil
		}
		if o.sourceOf(tab) == "thirdParty" {
			return true, nil
		}
		want := o.effectiveOverrides(tab)
		if eqStrP(liveModel, want.model) && eqStrP(liveEffort, want.effort) {
			return true, nil
		}
		catalog := o.cachedCatalog(live.backend)
		if catalog == nil && live.driver != nil && live.driver.SessionRaw != nil {
			if c := cli.ParseAcpSessionCatalog(live.backend, live.driver.SessionRaw); c != nil {
				if ms, ok := c.Get("models").([]any); ok && len(ms) > 0 {
					catalog = c
				}
			}
		}
		fail := func(what string, e error) error {
			return withCause(i18n.T("electron.common.cli-did-not-switch-the", acpDisplayName(live.backend), what, rpc.InnermostMessage(e.Error())), e)
		}
		wantModel := derefStr(want.model)
		wantEffort := derefStr(want.effort)
		if ov, hasCustom := cli.ResolveAcpOverride(live.backend, catalog, wantModel, wantEffort); hasCustom {
			wireModel, wireEffort, cfgID := ov.ModelID, ov.Effort, ov.EffortConfigID
			if want.model != nil && wireModel == "" {
				return false, nil
			}
			if want.model == nil && liveModel != nil && wireModel == "" {
				return false, nil
			}
			needsModelSync := !eqStrP(liveModel, want.model) || (wireEffort == "" && !eqStrP(liveEffort, want.effort))
			if needsModelSync && wireModel != "" {
				if _, e := live.driver.SetSessionModel(wireModel).Wait(); e != nil {
					return false, fail(i18n.T("electron.common.model"), e)
				}
				o.mu.Lock()
				live.effectiveModel = wireModel
				live.model = want.model
				if wireEffort == "" {
					live.effort = want.effort
				} else {
					live.effort = nil
				}
				liveEffort = live.effort
				o.mu.Unlock()
			}
			if !eqStrP(liveEffort, want.effort) {
				if wireEffort != "" && cfgID != "" {
					if _, e := live.driver.SetConfigOption(cfgID, wireEffort).Wait(); e != nil {
						return false, fail(i18n.T("electron.common.reasoning-effort"), e)
					}
				}
				o.mu.Lock()
				live.effort = want.effort
				o.mu.Unlock()
			}
			return true, nil
		}
		defaultID := func() *string {
			if want.model != nil {
				return want.model
			}
			if catalog != nil {
				if s, ok := util.AsObj(catalog.Get("defaultModel")).Get("id").(string); ok {
					return &s
				}
			}
			return nil
		}
		if !eqStrP(liveModel, want.model) {
			modelID := defaultID()
			if modelID == nil || *modelID == "" {
				return false, nil
			}
			if _, e := live.driver.SetSessionModel(*modelID).Wait(); e != nil {
				return false, fail(i18n.T("electron.common.model"), e)
			}
			o.mu.Lock()
			live.effectiveModel = *modelID
			live.model = want.model
			live.effort = nil
			liveEffort = nil
			o.mu.Unlock()
		}
		if !eqStrP(liveEffort, want.effort) {
			modelID := defaultID()
			var value any
			if want.effort != nil {
				value = *want.effort
			} else if catalog != nil {
				models, _ := catalog.Get("models").([]any)
				for _, m := range models {
					mo := util.AsObj(m)
					if modelID != nil && mo.Get("id") == *modelID {
						value = mo.Get("defaultEffort")
						break
					}
				}
			}
			if !truthy(value) {
				return want.effort == nil, nil
			}
			cfgID := "reasoning_effort"
			if catalog != nil {
				if id, ok := catalog.Get("effortConfigId").(string); ok && id != "" {
					cfgID = id
				}
			}
			if _, e := live.driver.SetConfigOption(cfgID, value).Wait(); e != nil {
				return false, fail(i18n.T("electron.common.reasoning-effort"), e)
			}
			o.mu.Lock()
			live.effort = want.effort
			o.mu.Unlock()
		}
		return true, nil
	})
}

func (o *Orchestrator) cancelAcpTurn(live *acpLiveSession) {
	o.mu.Lock()
	var tabID string
	for id, gl := range o.live.acp {
		if gl == live {
			tabID = id
			break
		}
	}
	perms := live.takePermsLocked()
	o.mu.Unlock()
	// Interrupt 会把还没答的提问直接拒绝掉；先按协议写回取消，卡片也收起来
	if o.OnQuestionsCleared != nil && tabID != "" {
		o.OnQuestionsCleared(tabID)
	}
	live.driver.Interrupt()
	for _, fn := range perms {
		fn()
	}
}

func (o *Orchestrator) collectTeardownAcpLiveLocked(tabID string, act *teardownActions) {
	live := o.live.acp[tabID]
	if live == nil {
		return
	}
	o.live.delAcp(tabID)
	act.acpPerms = append(act.acpPerms, live.takePermsLocked()...)
	if live.driver != nil {
		closeSess := !o.disposed && !live.driver.Closed() && live.driver.SupportsCloseSession() && live.driver.SessionID() != nil
		act.acpCloses = append(act.acpCloses, acpCloseReq{drv: live.driver, closeSession: closeSess})
	}
}

func (o *Orchestrator) teardownAcpLive(tabID string) {
	o.mu.Lock()
	var act teardownActions
	o.collectTeardownAcpLiveLocked(tabID, &act)
	o.mu.Unlock()
	act.run(o)
}

func currentAcpSessionModel(sessionRaw *util.Obj) string {
	if sessionRaw == nil {
		return ""
	}
	if ms := util.AsObj(sessionRaw.Get("models")); ms != nil {
		if cur, ok := ms.Get("currentModelId").(string); ok {
			cur = strings.TrimSpace(cur)
			if cur != "" && cur != "cli-default" {
				return cur
			}
		}
	}
	if opts, ok := sessionRaw.Get("configOptions").([]any); ok {
		for _, item := range opts {
			o := util.AsObj(item)
			if o == nil {
				continue
			}
			if util.Str(o.Get("id")) == "model" || strings.EqualFold(util.Str(o.Get("category")), "model") {
				for _, key := range []string{"currentValue", "current_value"} {
					if cur, ok := o.Get(key).(string); ok {
						cur = strings.TrimSpace(cur)
						if cur != "" && cur != "cli-default" {
							return cur
						}
					}
				}
			}
		}
	}
	return ""
}

func extractAcpTabResponseModel(r, meta, ctx *util.Obj) string {
	pick := func(v any) string {
		if s, ok := v.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" && s != "cli-default" {
				return s
			}
		}
		return ""
	}
	if r != nil {
		if m := pick(r.Get("model")); m != "" {
			return m
		}
		if u := util.AsObj(r.Get("usage")); u != nil {
			if m := pick(u.Get("model")); m != "" {
				return m
			}
		}
	}
	if meta != nil {
		if m := pick(meta.Get("model")); m != "" {
			return m
		}
	}
	if ctx != nil {
		if m := pick(ctx.Get("model")); m != "" {
			return m
		}
	}
	return ""
}

func (o *Orchestrator) applyTabNativeTitleLocked(tabID, rawTitle string, sbxStatus string) *changedEffect {
	tab := o.tabLocked(tabID)
	if tab == nil {
		return nil
	}
	next := clisdk.Slice0(util.JSTrim(rawTitle), 60)
	if next == "" || str(tab, "title") == next {
		return nil
	}
	if _, pending := o.autoTitlePending[tabID]; !pending && !isGeneratedTabTitle(str(tab, "title"), str(tab, "backend")) {
		return nil
	}
	tab.Set("title", next)
	delete(o.autoTitlePending, tabID)
	eff := o.prepareChangedLocked(sbxStatus)
	return &eff
}

func (o *Orchestrator) applyTabNativeTitle(tabID, rawTitle string) {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	eff := o.applyTabNativeTitleLocked(tabID, rawTitle, sbxStatus)
	o.mu.Unlock()
	if eff != nil {
		o.flushChanged(*eff)
	}
}

func (o *Orchestrator) applyAcpSessionTitle(tabID string, live *acpLiveSession, rawTitle string) {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	if live == nil || o.live.acp[tabID] != live {
		o.mu.Unlock()
		return
	}
	eff := o.applyTabNativeTitleLocked(tabID, rawTitle, sbxStatus)
	o.mu.Unlock()
	if eff != nil {
		o.flushChanged(*eff)
	}
}

func envMap(e *util.Obj) map[string]string {
	m := map[string]string{}
	for _, k := range e.Keys() {
		if s, ok := e.Get(k).(string); ok {
			m[k] = s
		}
	}
	return m
}

// TabCommands 返回指定标签已缓存的 ACP 动态斜杠命令。
func (o *Orchestrator) TabCommands(tabID string) []any {
	o.mu.Lock()
	defer o.mu.Unlock()
	if gl := o.live.acp[tabID]; gl != nil && len(gl.commands) > 0 {
		return append([]any{}, gl.commands...)
	}
	return []any{}
}

// ListAcpSessions 按需经 ACP session/list 列举对端历史会话（不触发 prewarm）。
func (o *Orchestrator) ListAcpSessions(backend, cwd, cursor string) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		if !builtin.UsesAcp(backend) || strings.TrimSpace(cwd) == "" {
			return util.NewObj("sessions", []any{}, "supported", false), nil
		}
		o.mu.Lock()
		var liveDrivers []*drivers.AcpDriver
		for _, id := range o.live.acpOrder {
			live := o.live.acp[id]
			if live == nil || live.backend != backend || live.driver == nil {
				continue
			}
			if cwd != "" && live.cwd != cwd {
				continue
			}
			liveDrivers = append(liveDrivers, live.driver)
		}
		o.mu.Unlock()

		for _, drv := range liveDrivers {
			if drv.Closed() {
				continue
			}
			if !drv.SupportsListSessions() {
				return util.NewObj("sessions", []any{}, "supported", false), nil
			}
			res, err := drv.ListSessions(cwd, cursor, nil).Wait()
			if err != nil {
				return nil, err
			}
			out := res.Clone()
			out.Set("supported", true)
			return out, nil
		}
		bin, prefix := resolveSessionBin(backend, true)
		if bin == "" {
			return util.NewObj("sessions", []any{}, "supported", false), nil
		}
		useNode := IsScript(bin)
		argv := builtin.AcpArgs(backend)
		cmd, args := bin, append(prefix, argv...)
		if useNode {
			cmd, args = nodeExecPath(), append([]string{bin}, args...)
		}
		// 临时进程不属于任何标签：spawnCLI 要求已注册的标签（否则报「标签已关闭」），这里与模型目录探测一样直接起
		child := gate(SpawnHarness(cmd, args, cwd, o.childEnv(useNode, &tabLaunch{sig: "list-sessions", official: true}, nil), "list-sessions:"+backend))
		driverOpts := drivers.AcpDriverOptions{
			Child:              child,
			Kill:               killTree,
			RPC:                rpc.ConnectionOptions{TimeoutMessage: cli.AcpTimeoutMessageFor(backend)},
			DisableElicitation: true,
		}
		cli.ApplyAcpCapability(&driverOpts, backend)
		driverOpts.DisableElicitation = true
		driver := drivers.NewAcpDriver(driverOpts)
		defer driver.Close()
		ac := util.NewAbortController()
		timer := time.AfterFunc(5*time.Second, func() { ac.Abort() })
		defer timer.Stop()
		if _, err := driver.Initialize(ac.Signal).Wait(); err != nil {
			return nil, err
		}
		if !driver.SupportsListSessions() {
			return util.NewObj("sessions", []any{}, "supported", false), nil
		}
		res, err := driver.ListSessions(cwd, cursor, ac.Signal).Wait()
		if err != nil {
			return nil, err
		}
		out := res.Clone()
		out.Set("supported", true)
		return out, nil
	})
}
