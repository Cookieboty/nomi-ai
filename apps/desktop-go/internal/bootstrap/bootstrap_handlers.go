package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"sync/atomic"
	"time"

	blm "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/llm"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/sdk/facade"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/browserwindow"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/tabwindows"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatassets"
	mainchathost "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/host"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/accounts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/sideterminal"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/character"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/island"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/media/voice"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mediahandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/providerlink"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/resourcepreview"
	gwnet "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/net"
	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/procs"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
)

func (a *bootstrapApp) initHandlers() {
	shellhandlers.InstallGateway(a.router, a.gatewaySvc)
	// 第三方供应商链接 nomi://provider/*（docs/integrations/provider-link.md）：宿主经 OnURL 转来，确认框在对话窗口
	a.providerLinks = providerlink.New(providerlink.Deps{
		Gateway: func() providerlink.Gateway {
			if a.gatewaySvc == nil {
				return nil
			}
			return a.gatewaySvc
		},
		OpenExternal: a.ports.OpenExternal,
		Publish:      func(o []providerlink.Offer) { a.router.Emit("providerLink.changed", o) },
		Reveal: func() {
			if a.sh != nil {
				a.sh.Show(shell.Chat)
			}
		},
		// 与网关连上游同一套规则：拒绝本机 / 局域网，代理软件的 fake-ip（198.18/15）对域名放行
		AssertPublic: func(u string) error {
			if _, _, err := gwnet.ResolveUpstreamAddresses(context.Background(), u, gwnet.GuardOpts{}); err != nil {
				var blocked *gwnet.UpstreamBlockedError
				if errors.As(err, &blocked) {
					return &providerlink.Error{Code: "private_host"}
				}
				return &providerlink.Error{Code: "network"}
			}
			return nil
		},
		Logger: deps.StdLogger{Prefix: "[provider-link]"},
	})
	shellhandlers.InstallProviderLink(a.router, a.providerLinks)
	shellhandlers.InstallTerminal(a.router, shellhandlers.NewGatewayTerminal(a.userData, a.gatewaySvc, deps.StdLogger{Prefix: "[gateway]"}))
	// 语音输入（voice.*）/ 朗读（tts.*）/ nav.openVoiceSettings
	mediahandlers.Wire(mediahandlers.WireDeps{
		Providers:   mediahandlers.GatewayProviders(a.aiGateway),
		Credentials: mediahandlers.GatewayCredentials(a.aiGateway),
		UserData:    a.userData,
		Router:      a.router,
		Config:      a.bundle.Config,
		Env:         processEnv(),
		T:           i18n.T,
		Logf:        log.Printf,
		LocalOnly:   func() bool { return a.desktopSvc.Broker.View().LocalOnly },
		Audit: func(e voice.AuditEvent) {
			a.desktopSvc.Audit.Append(desktop.AuditEntry{Tool: e.Tool, Decision: e.Decision, Result: e.Result, Ms: e.Ms,
				Source: "voice", Provider: e.Provider}, json.RawMessage(util.Stringify(e.Args)))
		},
		OpenChat: func() {
			if a.sh != nil {
				a.sh.Show(shell.Chat)
			}
		},
		OpenChatOnceLoaded: func() func(func()) {
			if l, ok := a.sh.(interface {
				ShowOnceLoaded(shell.WindowKind) func(func())
			}); ok {
				return l.ShowOnceLoaded(shell.Chat)
			}
			if a.sh != nil {
				a.sh.Show(shell.Chat)
			}
			return nil
		},
		DefaultWakePhrase: func() string {
			for _, p := range []*character.Pack{a.charSvc.Resolved(), a.charSvc.Builtin()} {
				if p != nil {
					if w := util.JSTrim(p.Locales["zh"].WakePhrase); w != "" {
						return w
					}
				}
			}
			return ""
		},
	})
	a.shellP = installShellProcs(a.router, a.userData, &a.sh, a.gatewaySvc)
	a.addCleanup(a.shellP.Diagnostics.CliTrace.FlushSync)
	a.addCleanup(a.shellP.Quality.Dispose)
	gatewayRequests := wireGatewayRequests(a.userData, a.shellP)
	gatewayRequestsRef.Store(gatewayRequests)
	a.addCleanup(gatewayRequests.Dispose)
	projs := wireProjects(a.router, a.userData, a.desktopSvc.Broker)
	a.previewResources = resourcepreview.New(a.userData)
	a.previewResources.ProjectRoots = projectRootsOf(projs)
	a.previewResources.OpenExternal = a.ports.OpenExternal
	a.previewResources.OpenFile = func(path string) error {
		if message := a.ports.OpenPath(path); message != "" {
			return errors.New(message)
		}
		return nil
	}
	a.addCleanup(a.previewResources.Shutdown)
	cliPlugins, disposeHarness := wireHarness(a.router, a.userData, a.home, a.ports, a.gatewaySvc, a.shellP.Quality,
		a.desktopSvc.Broker.CheckCliWorkspace, a.desktopSvc.Broker.CliEnvAllow, sandboxDeps(a.desktopSvc.Broker), projs)
	refreshManagedCLI := mainchathost.WireManagedCLIs(a.bundle.ConversationRuntime, a.bundle.Conversations, projs, mainchathost.Deps{
		Gateway:             a.gatewaySvc,
		Accounts:            harnessAccounts,
		AskBroker:           askBroker,
		ContextMcp:          mainchatContextMcp(a.bundle.ConversationRuntime),
		ContextBridgeStatus: mainchatContextBridgeStatus,
		OnModelCatalog: func(backend, source string, catalog *util.Obj) {
			if harnessOrch != nil {
				harnessOrch.CacheOfficialModelCatalog(backend, source, catalog)
			}
		},
	})
	a.registerShellPathHook(func() {
		for _, id := range builtin.Ordered {
			refreshManagedCLI(id)
		}
		a.router.EmitTo("cli.launcherChanged", cli.LaunchersView(), "chat")
	})
	worktreeMainchatRef.Store(a.bundle.ConversationRuntime)
	a.bundle.ConversationRuntime.SetBeforeTurnCapture(func(convID, turnID, cwd string) {
		captureConvCheckpoint(context.Background(), convID, turnID, cwd)
	})
	harnessOrch.AttachPreview(a.previewResources)
	wireNomiBroker(a.desktopSvc.Broker, harnessOrch)
	wireComputerHarness(harnessOrch)
	wireContextHarness(harnessOrch)
	migrateToProjects(projs, a.userData, a.bundle.Conversations, harnessOrch, taskRuntime(a.b8.Tasks))
	watchSandboxPolicy(a.desktopSvc.Broker, harnessOrch)
	taskCliFinished.attach(harnessOrch)
	// 委派 / 任务直接改同一仓库：按文件、按优先级裁决；启动时清理没人认领的委派 worktree
	wireDelegateClaims(harnessOrch)
	go func() {
		sweepDelegateWorktrees(harnessOrch, a.b8.Tasks)
		closeStaleDelegatedTabs(harnessOrch)
	}()
	// 命令自动审核：交给 Nomi 的辅助模型（摘要角色，没设时跟主模型）判风险。没配模型、或这个模型在云端
	// 且用户还没同意过发送（不为审核额外弹窗）时不审，照旧交给人确认
	a.desktopSvc.Broker.AIReview = harnessOrch.AiReviewEnabled
	a.desktopSvc.Broker.Reviewer = func(ctx context.Context, in desktop.CommandReviewInput) *desktop.CommandReview {
		if !a.desktopSvc.Broker.CanSendQuietly(a.desktopSvc.ProviderFor("summary")) {
			return nil
		}
		return desktop.ReviewCommand(ctx, in, func(c context.Context, msgs []map[string]string) (string, error) {
			chatFacade := a.chatFacadeRef.Load()
			if chatFacade == nil {
				return "", errors.New(i18n.T("electron.common.ai-service-not-ready"))
			}
			role := "summary"
			cm := make([]blm.ChatMessage, 0, len(msgs))
			for _, m := range msgs {
				cm = append(cm, blm.ChatMessage{Role: m["role"], Content: m["content"]})
			}
			resp, err := chatFacade.SendMessage(c, &facade.ChatStreamOptions{Role: &role, Messages: cm, Signal: c.Done()})
			if err != nil {
				return "", err
			}
			return resp.Content, nil
		}, 0)
	}
	// 素材库：新生成的图按提示词让辅助模型（摘要角色）分类；同命令审核一样，没配模型、或模型在云端而用户还没同意
	// 发送时不分（留着关键词规则的结果）
	a.chatAssetsLib.SetClassify(func(prompt string) (string, error) {
		chatFacade := a.chatFacadeRef.Load()
		if chatFacade == nil || !a.desktopSvc.Broker.CanSendQuietly(a.desktopSvc.ProviderFor("summary")) {
			return "", nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		role := "summary"
		resp, err := chatFacade.SendMessage(ctx, &facade.ChatStreamOptions{Role: &role, Signal: ctx.Done(),
			Messages: []blm.ChatMessage{
				{Role: "system", Content: chatassets.ClassifyInstruction},
				{Role: "user", Content: prompt},
			}})
		if err != nil {
			return "", err
		}
		return chatassets.ParseCategory(resp.Content), nil
	})
	a.desktopSvc.Broker.OnReviewed = func(tool string, r *desktop.CommandReview) {
		log.Printf("[desktop] command reviewed tool=%s risk=%s authorization=%s outcome=%s", tool, r.Risk, r.Authorization, r.Outcome)
	}
	a.addCleanup(wireCoding(a.router, a.userData, cliPlugins, a.desktopSvc, a.gatewaySvc, a.toolRegistry, a.b8.Tasks, refreshManagedCLI))
	a.addCleanup(wireAgents(a.router, a.userData, a.desktopSvc))
	a.addCleanup(wireFleet(a.router, a.userData, a.b8.Tasks, a.chatHandlers, a.toolRegistry))
	a.addCleanup(wireIslandPending(a.isl, islandPendingSources{orch: harnessOrch, tasks: a.b8.Tasks, desktop: a.desktopSvc,
		open:   func(target, id string) { islandOpenItem(a.sh, a.router, target, id) },
		screen: func() island.Screen { return islandScreenOf(a.sh) }}))
	wireScreenAndPending(a.router, a.userData, a.rootLog, a.desktopSvc)
	a.addCleanup(disposeHarness)
	// 对话标签弹到独立窗口（chatWindow.*）：外壳在后面才建，按需取
	tw := tabwindows.New(func() tabwindows.Opener {
		if o, ok := a.sh.(tabwindows.Opener); ok {
			return o
		}
		return nil
	}, func(event string, data any) { a.router.EmitTo(event, data, "chat") })
	tw.SetCallerEmitter(a.router.EmitToCaller)
	tabwindows.Register(a.router, tw)
	// 内置浏览器窗口（browserWindow.*）：网页放在独立原生窗口里（不是 iframe，见 shell.BrowserHost）；
	// 外壳没实现时 show 返回 unsupported，视图退到「在系统浏览器打开」
	browserwindow.Register(a.router, browserwindow.New(func() shell.BrowserHost {
		if h, ok := a.sh.(shell.BrowserHost); ok {
			return h
		}
		return nil
	}, func(event string, data any) { a.router.EmitTo(event, data, "chat") }))
	sideTermMgr := sideterminal.New(sideterminal.Deps{
		ProjectPrimary: func(id string) string { return projs.Roots(id).Primary },
		FindProjectPrimary: func(dir string) string {
			if p, ok := projs.FindContaining(dir); ok {
				return projs.Roots(p.ID).Primary
			}
			return ""
		},
		IsDeniedDir: a.desktopSvc.Broker.CheckProtectedDir,
		Emit:        func(event string, data any) { a.router.EmitTo(event, data, "chat") },
	})
	a.addCleanup(sideTermMgr.CloseAll)
	sideterminal.Register(a.router, sideTermMgr)
	// 手机控制面（internal/core/app/mobilecp，见 docs/design/mobile-control-plane.md）：默认关闭。
	// phoneCtl 要等会话适配器，在 procs.Install 之后才构造，所以这里只登记过程，
	// 用 getter 拿到稍后填好的实例（没填好时回 UNAVAILABLE）。
	var phoneCtlHolder atomic.Pointer[mobilecp.Service]
	shellhandlers.InstallMobileCp(a.router, func() *mobilecp.Service { return phoneCtlHolder.Load() })
	log.Printf("[desktop-go] %d contract procedures stubbed (not implemented yet)", procs.Install(a.router))

	// 开关是 settings.json 的 mobileCp.allowPhone。关着也只听 127.0.0.1；不依赖任何窗口，
	// 也不与契约 WebSocket 共用端口。设置页（mobileCp.*）读写同一个开关；状态变化经
	// mobileCp.changed 推给对话窗口与设置页（只带状态：没有配对链接、没有 token）。
	// 会话真相源：对话 = convstore + 主会话运行时，CLI = harness 标签。
	sessions := newMobilecpSessionSource(a.bundle.Conversations, a.bundle.ConversationRuntime,
		func() *harness.Orchestrator { return harnessOrch })
	sessions.SetWorkspace(projs, func(ids []string) {
		a.router.EmitTo("conversations.changed", map[string]any{"source": "mobilecp", "ids": ids, "index": true}, "chat")
	})
	sessions.SetChatAssets(a.chatAssetsLib, filepath.Join(a.userData, "chat", "images"))
	sessions.SetModelsAndQuota(a.gatewaySvc, func() *usage.UsageService { return usageRef.Load() }, func() *accounts.AccountService { return accountsRef.Load() })
	sessions.SetAskAndWorkspaceGuard(askBroker, a.desktopSvc.Broker.CheckProtectedDir, a.desktopSvc.Broker.CheckProjectFolder)
	phoneCtl := mobilecp.New(mobilecp.Options{
		UserData:     a.userData,
		SettingsFile: filepath.Join(a.userData, "settings.json"),
		Sessions:     sessions,
	})
	phoneCtlHolder.Store(phoneCtl)
	phoneCtl.OnChanged(func() {
		a.router.EmitTo("mobileCp.changed", phoneCtl.State(), "chat")
		a.router.EmitTo("mobileCp.changed", phoneCtl.State(), "settings")
	})
	wireMobilecpSessions(sessions, phoneCtl, a.bundle.RuntimeListeners, harnessOrch)
	if err := phoneCtl.Start(); err != nil {
		log.Printf("[mobilecp] start failed: %v", err)
	}
	a.addCleanup(phoneCtl.Stop)
}
