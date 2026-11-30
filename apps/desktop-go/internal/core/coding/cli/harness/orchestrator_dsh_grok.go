package harness

// dsh / grok -p / spawnCollect（每轮一个进程）。

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	dshp "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/dsh"
	grokp "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/grok"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// execRules：插件的 execRules（Session.Exec）
func execRules(kind string) *clisdk.ExecRules {
	if m := builtin.Impl(kind); m != nil && m.Session != nil {
		return m.Session.Exec
	}
	return nil
}

// collectOpts = spawnCollect 的 opts。
type collectOpts struct {
	cmd       string
	argv      []string
	parseLine func(line string) []clisdk.Ev
	kind      string
	env       *util.Obj
	launch    *tabLaunch
	asNode    bool
	keepStdin bool
}

func leadSpace(p string) string {
	if strings.HasPrefix(p, "-") {
		return " " + p
	}
	return p
}

func (o *Orchestrator) runDsh(tab *util.Obj, prompt string) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		bin := ResolveHarnessBin("dsh")
		if bin == "" {
			return nil, errors.New(i18n.T("electron.common.dsh-not-found-set-nomi-use-mock-cli"))
		}
		useNode := IsScript(bin)
		launch := o.launchFor(tab)
		// 旧版本留下的空 cordis.patch.yml 会让 dsh 启动即退出：发之前修好
		if cli.RepairDshPatchFile(cli.DshPatchPath(o.home)) {
			o.d.Logger.Info("dsh: repaired empty cordis.patch.yml", nil)
		}
		argv := append(append([]string{"--profile", "headless"}, launch.args...), "--json")
		if sid, ok := tab.Get("cliSessionId").(string); ok && sid != "" {
			argv = append(argv, "--session-id", sid)
		}
		if tab.Get("permissionMode") == "plan" {
			p, _ := cli.PlanPromptPrefix("dsh")
			prompt = p + prompt
		}
		argv = append(argv, leadSpace(prompt))
		cmd, args := bin, argv
		if useNode {
			cmd, args = nodeExecPath(), append([]string{bin}, argv...)
		}
		return o.spawnCollect(tab, collectOpts{
			cmd: cmd, argv: args, parseLine: dshp.NewParser(), kind: "dsh",
			env:    cli.PermissionLaunchFor("dsh", str(tab, "permissionMode"), nil).Env,
			launch: launch, asNode: useNode,
		}).Wait()
	})
}

func (o *Orchestrator) runGrokTurn(tab *util.Obj, prompt string, signal *util.AbortSignal, images []cli.NormalizedImage) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		if o.usesGrokAcp() {
			r, err := o.runAcp(tab, prompt, signal, images).Wait()
			if err == nil {
				return r, nil
			}
			ua, ok := err.(*acpUnavailableError)
			if !ok || ua == nil || signal.Aborted() {
				return nil, err
			}
			o.mu.Lock()
			o.live.grokAcpUnavailable = true
			o.mu.Unlock()
			o.d.Logger.Warn("harness grok ACP unavailable, falling back to grok -p", err)
		}
		return o.runGrok(tab, prompt, images).Wait()
	})
}

// promptImageDir：标签的提示图片目录。
func (o *Orchestrator) promptImageDir(tabID string) string {
	return filepath.Join(o.d.Root, "prompt-images", nonWordDash.ReplaceAllString(tabID, "_"))
}

func (o *Orchestrator) runGrok(tab *util.Obj, prompt string, images []cli.NormalizedImage) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		launch := o.launchFor(tab)
		bin, prefix := resolveSessionBin("grok", launch.official)
		if bin == "" {
			return nil, errors.New(i18n.T("electron.common.grok-not-found-set-nomi-use-mock-cli"))
		}
		useNode := IsScript(bin)
		var argv []string
		if len(images) > 0 {
			a, err := cli.GrokPromptFileArgv(o.promptImageDir(str(tab, "id")), prompt, images)
			if err != nil {
				return nil, err
			}
			argv = a
		} else {
			argv = []string{"-p", leadSpace(prompt)}
		}
		argv = append(argv, "--output-format", "streaming-json", "--no-auto-update")
		argv = append(argv, cli.PermissionLaunchFor("grok", str(tab, "permissionMode"), nil).Args...)
		if !launch.modelInConfig {
			ov := o.effectiveOverrides(tab)
			argv = append(argv, cli.OverrideArgs("grok", ov.model, ptrAny(ov.effort))...)
		}
		if sid, ok := tab.Get("cliSessionId").(string); ok && sid != "" {
			argv = append(argv, "--resume", sid)
		}
		if cwd := str(tab, "cwd"); cwd != "" {
			argv = append(argv, "--cwd", cwd)
		}
		cmd, args := bin, append(prefix, argv...)
		if useNode {
			cmd, args = nodeExecPath(), append([]string{bin}, args...)
		}
		return o.spawnCollect(tab, collectOpts{cmd: cmd, argv: args, parseLine: grokp.NewParser(), kind: "grok", launch: launch, asNode: useNode}).Wait()
	})
}

func (o *Orchestrator) spawnCollect(tab *util.Obj, opts collectOpts) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		id := str(tab, "id")
		var stateMu sync.Mutex
		events := []*util.Obj{}
		text := ""
		breaks := []float64{}
		var sessionID any
		if s, ok := tab.Get("cliSessionId").(string); ok {
			sessionID = s
		}
		chatRoot := filepath.Join(filepath.Dir(o.d.Root), "chat")
		imageAliases := LoadImageAliases(chatRoot)
		rules := execRules(opts.kind)
		base := opts.launch
		if base == nil {
			base = officialLaunch
		}
		cwd := str(tab, "cwd")
		if err := o.cwdErr(cwd); err != nil {
			return nil, err
		}
		launch, err := o.bindTabLaunch(tab, base).Wait()
		if err != nil {
			return nil, err
		}
		var resume *string
		if s, ok := tab.Get("cliSessionId").(string); ok {
			resume = &s
		}
		aborted := i18n.T("electron.common.aborted")
		do := drivers.ExecDriverOptions{
			Spawn: func(cmd string, argv []string, spawnCwd string) clisdk.ChildLike {
				child := o.spawnCLI(tab, cmd, argv, spawnCwd, o.taskEnv(tab, o.childEnv(opts.asNode, launch, opts.env)))
				o.watchTabRelease(tab, child)
				o.mu.Lock()
				o.children.Set(id, child)
				o.mu.Unlock()
				return child
			},
			Command:        opts.cmd,
			Cwd:            cwd,
			Args:           func(clisdk.TurnInput, *string) []string { return opts.argv },
			Parser:         func() func(string) []clisdk.Ev { return opts.parseLine },
			ResumeID:       resume,
			KeepStdin:      opts.keepStdin,
			Completes:      rules.Completes,
			StopRequested:  func() bool { o.mu.Lock(); v := o.stopRequested[id]; o.mu.Unlock(); return v },
			AbortedMessage: &aborted,
			ExitMessage:    func(code *int) string { return i18n.T("electron.common.exit-code", opts.kind, intOrNull(code)) },
			OnStderr:       func(c string) { o.d.Logger.Warn("harness "+opts.kind+" stderr", clisdk.Slice0(c, 500)) },
		}
		if rules.SilentExitIsError {
			do.SilentExit = func() *string {
				v := cli.ReadPathNodeVersion()
				var va any = v
				if v == "" {
					va = i18n.T("electron.common.not-found")
				}
				s := i18n.T("electron.common.dsh-produced-no-output-it-needs-node-the", cli.DshMinNodeMajor, va)
				return &s
			}
		}
		driver := drivers.NewExecDriver(do)
		take := func(rawEv *util.Obj, live bool) {
			o.mu.Lock()
			tabExists := o.tabLocked(id) != nil
			o.mu.Unlock()
			if !tabExists {
				return
			}
			if sid := str(rawEv, "sessionId"); sid != "" {
				o.bindRunningSession(tab, sid)
			}
			if rawEv.Get("type") == "session-info" {
				if live {
					if title := util.JSTrim(jsStr(rawEv.Get("title"))); title != "" {
						o.applyTabNativeTitle(id, title)
					}
				}
				return
			}
			if rawEv.Get("type") == "user-message" {
				if live {
					o.receiveUserImages(id, rawEv)
				}
				return
			}
			ev := o.normalizeImageEvent(id, rawEv)
			stateMu.Lock()
			if ev.Get("type") == "tool" && truthy(ev.Get("output")) {
				MaterializeGeneratedImages(jsStr(ev.Get("output")), o.home, chatRoot, imageAliases)
				text = RewriteGeneratedImageLinks(text, imageAliases)
			}
			if t := ev.Get("type"); t == "text-delta" || t == "text" || t == "done" {
				old := jsStr(ev.Get("text"))
				if nt := RewriteGeneratedImageLinks(old, imageAliases); nt != old {
					ev = ev.Clone()
					ev.Set("text", nt)
				}
			}
			ev = WithPermissionExpiry(clisdk.StampEvent(ev, nowMs()), o.PermissionTimeoutMs(id))
			text, breaks, ev = cli.FoldAssistantEvent(text, breaks, ev)
			if ev.Get("type") != "text-delta" {
				events = append(events, ev)
			}
			if ev.Get("type") == "done" && truthy(ev.Get("sessionId")) {
				sessionID = ev.Get("sessionId")
			}
			stateMu.Unlock()

			if ev.Get("type") == "permission" {
				ev = MarkApprovePlanIfExit(ev)
			}
			if live {
				o.emitEvent(id, ev)
			}
			if ev.Get("type") == "permission" {
				reqID := jsStr(ev.Get("id"))
				o.mu.Lock()
				o.armPermissionTimeoutLocked(id, reqID)
				curTab := o.tabLocked(id)
				var tabTitle, tabBackend any
				if curTab != nil {
					tabTitle = curTab.Get("title")
					tabBackend = curTab.Get("backend")
				} else {
					tabTitle = tab.Get("title")
					tabBackend = tab.Get("backend")
				}
				active := o.activeTabID
				o.mu.Unlock()

				pev := ev
				notify := func() {
					o.events.Emit("permission-needed", util.NewObj(
						"tabId", id, "title", tabTitle, "backend", tabBackend, "summary", pev.Get("summary"),
						"background", active != id || !o.appFocused()))
				}
				if pev.Get("kind") == "approve-plan" {
					notify()
				} else {
					o.allowIfBypass(id, reqID, notify)
				}
			}
		}
		driver.On(func(se clisdk.SessionEvent) {
			if se.Get("kind") == "harness" {
				take(util.AsObj(se.Get("event")), !truthy(se.Get("tail")))
			}
		})
		_, sendErr := driver.Send(clisdk.TurnInput{Text: ""}).Wait()
		o.mu.Lock()
		o.children.Delete(id)
		var act teardownActions
		o.collectClearPermissionTimeoutsLocked(id, &act)
		o.mu.Unlock()
		act.run(o)
		driver.Close()
		if sendErr != nil {
			return nil, sendErr
		}
		stateMu.Lock()
		out := RewriteGeneratedImageLinks(text, imageAliases)
		if out == "" {
			out = i18n.T("electron.common.no-text-output")
		}
		res := util.NewObj("text", out, "sessionId", sessionID, "events", evsAny(events))
		if len(breaks) > 0 {
			res.Set("textBreaks", breaksAny(breaks))
		}
		stateMu.Unlock()
		return res, nil
	})
}

// intOrNull：模板里 code 为 null 时插值为 "null"。
func intOrNull(c *int) any {
	if c == nil {
		return nil
	}
	return float64(*c)
}
