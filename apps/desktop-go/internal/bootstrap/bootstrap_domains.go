package bootstrap

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	blm "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/llm"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	aiproviders "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/providers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/aifacade"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/airouter"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/aisdk/mcpbridge"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/igtools"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/sdk/facade"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatassets"
	mainchathost "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/host"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/sidechat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/delegate"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/security"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/connections"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/extensions"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/local"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/knowledgehandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/migrate"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
)

func (a *bootstrapApp) initDomains() {
	// 知识库 / 记忆 / 定时 / 本地模型 / 导出 / 扩展；Desktop 与桌面工具共用同一个 DesktopService。
	// complete()：知识库 / 记忆 / 日程的 AI 补全，延迟绑定 ChatFacade（AI runtime 未就绪 → electron.common.ai-service-not-ready）
	complete := func(ctx context.Context, msgs []deps.Msg) (string, error) {
		chatFacade := a.chatFacadeRef.Load()
		if chatFacade == nil {
			return "", errors.New(i18n.T("electron.common.ai-service-not-ready"))
		}
		role := "chat"
		cm := make([]blm.ChatMessage, 0, len(msgs))
		for _, m := range msgs {
			cm = append(cm, blm.ChatMessage{Role: m.Role, Content: m.Content})
		}
		resp, err := chatFacade.SendMessage(ctx, &facade.ChatStreamOptions{Role: &role, Messages: cm, Signal: ctx.Done()})
		if err != nil {
			return "", err
		}
		return resp.Content, nil
	}
	// LocalModelService 的 gateway()（没有网关服务时为 null）；网关服务稍后创建，延迟取
	// aiRuntime 的 listProviders / providerCredentials 走网关；知识库与语音共用
	// AIClient 门面（client.memory）稍后创建，记忆服务用时再取
	a.b8 = knowledgehandlers.Wire(knowledgehandlers.WireDeps{
		Gateway: func() local.GatewayLike {
			if a.gatewaySvc == nil {
				return nil
			}
			return shellhandlers.LocalGateway(a.gatewaySvc)()
		},
		Complete:     complete,
		UserData:     a.userData,
		Router:       a.router,
		Secrets:      security.NewSecretBox("extensions"),
		OpenExternal: a.ports.OpenExternal,
		Desktop:      knowledgehandlers.DesktopAdapter{S: a.desktopSvc},
		LegacyReminders: func() []tasks.LegacyReminder {
			out := []tasks.LegacyReminder{}
			if a.desktopSvc.Reminders == nil {
				return out
			}
			for _, r := range a.desktopSvc.Reminders.List(false, 0) {
				out = append(out, tasks.LegacyReminder{ID: r.ID, Text: r.Text, DueAt: int64(r.DueAt), Status: r.Status, Repeat: r.Repeat})
			}
			return out
		},
		T:     i18n.T,
		Ports: a.ports,
		OpenChat: func() {
			if a.sh != nil {
				a.sh.Show(shell.Chat)
			}
		},
		Providers:    kbProviders(a.aiGateway),
		Credentials:  kbCredentials(a.aiGateway),
		ChatProvider: kbChatProvider(a.desktopSvc),
		MemoryFacade: aiMemory(&a.aiFacade),
		Confirm:      knowledgehandlers.ConfirmAdapter{B: a.desktopSvc.Broker},
	})
	closeContextMcp := wireContextMcp(a.userData, a.desktopSvc, a.b8.Mem, a.b8.KB)
	a.addCleanup(closeContextMcp)
	// 内存 ProviderStore + ProviderService（providers.* 契约过程 + providers.changed）
	providerBox := security.NewSecretBox("providers")
	// GatewayStore：userData/gateway/store.json（格式 / 迁移 / 归档见 gwstore）
	a.gatewaySvc = gwstore.NewServiceForUserData(a.userData, gwstore.NewCipher(providerBox), nil)
	a.gatewaySvc.Store.SetPresetDeps(gwstore.FindPresetDeps())
	// 开发版用系统分配的端口，避免占用正式版网关（默认 18721）。
	var gatewayPort *int
	if hostports.Development {
		port := 0
		gatewayPort = &port
	}
	a.gatewaySvc.AttachRuntime(gwstore.RuntimeDeps{
		Root: filepath.Join(a.userData, "gateway"), Port: gatewayPort, Lazy: true, Env: processEnv(),
		RouteListening: func() bool { return false },
		Broadcast:      func(ev string, p any) { a.router.Emit(ev, p) },
		EnvProviders:   func() []gwstore.EnvProvider { return shellhandlers.GatewayEnvProviders(processEnv()) },
		OnUsage:        qualityOnUsage,
		// longContextPrice = usage.longContextPrice（UsageService 晚绑定）
		LongContextPrice: usageLongContextPrice,
		// 请求正文追踪目录：跟随诊断日志开关（GatewayRequestLog 晚绑定；没接上时不追踪）
		TraceDir: func() string {
			if l := gatewayRequestsRef.Load(); l != nil {
				return l.TraceDir()
			}
			return ""
		},
	})
	// UsageService（构造 + start；网关 init 后 autoSync）
	a.addCleanup(wireUsage(a.router, a.userData, a.desktopSvc, a.gatewaySvc))
	// 2.0.4 密钥迁移屏障。窗口先出（page-loaded mascot），再迁密钥（唯一一次钥匙串授权框），
	// 之后才 gateway Init（含 EnsurePrivacyKey）+ Start；读密钥的契约过程先等它。被拒 = secretsFailed，当空。
	secretGate := migrate.StartSecrets(a.userData, security.NewSecretBox("migrate"), security.NewElectronSafeStorage(),
		firstWindowShown(), 10*time.Second, func(r migrate.Result) {
			if err := a.gatewaySvc.InitAfterMigration(r.SecretsMigrated > 0 || len(r.SecretsFailed) > 0); err != nil {
				log.Printf("[gateway] store init failed: %v", err)
			}
			a.gatewaySvc.Start()
			hostports.Stage("secrets-ready")
		})
	a.router.GateBefore(secretGatedPrefixes, secretGate.Wait)
	a.addCleanup(a.gatewaySvc.Dispose)
	providerSvc, llmRegistry := shellhandlers.NewProviderRuntime(providerBox, processEnv(), nomiUsageRecorder(), func(role string) *aiproviders.GatewayResolution {
		r := a.gatewaySvc.NomiRoute(role)
		if r == nil {
			return nil
		}
		return &aiproviders.GatewayResolution{BaseURL: r.BaseURL, Token: r.Token, Model: r.Model, Protocol: r.Protocol,
			Receiver: tools.ToolCallProvider{ID: r.ReceiverID, BaseURL: r.ReceiverBaseURL}, Client: r.Client}
	})
	a.providerSvc = providerSvc
	if providerBox == nil || !providerBox.CanEncrypt() {
		log.Printf("[ai-runtime] warn: 系统安全存储（safeStorage）不可用：provider token 仅做编码保存，未加密。面板中会提示用户。")
	}
	shellhandlers.InstallProviders(a.router, a.providerSvc)
	// ToolRegistry + MCP 桥（AiSdkMcpPlugin / McpBridgePlugin）+ 扩展的 ext.attach
	a.toolRegistry = tools.NewInMemory()
	// 画像落 userData/ai-chat/memory/user_profile.json；引导期 export() 同 createAiSdkBooter。
	nowMs := func() float64 { return float64(time.Now().UnixMilli()) }
	userProfile := aifacade.NewProfileStore(aifacade.ProfilePath(a.userData), nowMs)
	userProfile.Export()
	// 非 MCP 的 ig 工具：builtin → preference → companion → kb → mem → delegate → ext；
	// MCP 工具在异步 connect 后才注册，排在这些之后
	// Nomi 生图（对话的 image_generate 与素材库的「重新生成」共用一套依赖）
	imgDeps := imageToolDeps(a.gatewaySvc, filepath.Join(a.userData, "chat", "images"), a.chatAssetsLib)
	computerGW = a.gatewaySvc
	a.chatAssetsLib.SetGenerate(func(req chatassets.GenerateReq) (string, error) {
		r, err := imgDeps.GenerateAsset(context.Background(), igtools.GenerateReq{Prompt: req.Prompt, Aspect: req.Aspect,
			ModelRef: req.ModelRef, EditFrom: req.EditFrom, References: req.References})
		return r.File, err
	})
	wireAskUser(a.router)
	registerIgTools(a.toolRegistry, userProfile, &a.aiFacade, a.b8.KB, a.b8.Mem, a.b8.Ext, a.desktopSvc,
		imgDeps, a.b8.Tasks, a.b8.Conns)
	mcpLog := mcpLogger{}
	mcpSvc := mcpbridge.New(mcpbridge.Options{
		GetRegistry: func() tools.Registry { return a.toolRegistry },
		Logger:      mcpLog,
		GuardTool:   mcpbridge.GuardFromExt(a.b8.Ext),
	})
	mcpbridge.Apply(mcpSvc, mcpbridge.PluginConfig{
		Servers:     mcpbridge.ServersFromEnv(os.LookupEnv),
		AutoConnect: mcpbridge.AutoConnectFromEnv(os.LookupEnv),
	}, mcpLog)
	a.addCleanup(mcpSvc.Dispose)
	a.b8.Ext.Attach(func() extensions.McpRuntime { return mcpbridge.ExtRuntime{S: mcpSvc} }, mcpbridge.ExtRegistry{R: a.toolRegistry})
	// ChatFacade + AiContractRouter 的 ai.chat.*
	chatFacade := facade.NewChat(facade.Deps{
		LLM:   func() facade.Registry { return airouter.Routed{R: llmRegistry} },
		Tools: func() tools.Registry { return a.toolRegistry },
		Emit:  airouter.PublishAssistantMessage(a.router.Emit),
	})
	a.chatFacadeRef.Store(chatFacade)
	// desktop.attachRuntime（工具结果接收者 / 摘要补全）+ prepareChat（会话工作区 + 外发检查）
	a.desktopSvc.AttachRuntime(shellhandlers.DesktopRuntimeHooks(a.providerSvc, llmRegistry, a.gatewaySvc,
		func(ctx context.Context, role string, msgs []blm.ChatMessage) (string, error) {
			resp, err := chatFacade.SendMessage(ctx, &facade.ChatStreamOptions{Role: &role, Messages: msgs, Signal: ctx.Done()})
			if err != nil {
				return "", err
			}
			return resp.Content, nil
		}))
	a.chatHandlers = airouter.New(airouter.Options{IsManaged: a.bundle.Conversations.IsManaged, Chat: chatFacade, Logger: deps.StdLogger{Prefix: "[ai-runtime]"},
		ProjectForConversation: func(id string) string { return mainchathost.ConversationProjectID(a.bundle.Conversations, id) },
		BeforeTurnCapture:      captureConvCheckpoint,
		ManagedConfig: func(id string) airouter.ManagedAPIConfig {
			cfg := a.bundle.ConversationRuntime.ConfigFor(id, "api")
			effort, longModel, longOn, longTokens := mainchathost.ConversationNomiOverridesWithWindow(a.bundle.Conversations, id)
			eff := cfg.Effort
			if eff == "" {
				eff = effort
			}
			var lc *bool
			var ct *float64
			if longModel != "" && (longOn != nil || longTokens != nil) && a.gatewaySvc != nil {
				if cur := a.gatewaySvc.NomiContext("chat"); cur != nil {
					if pubModel, _ := cur.Get("model").(string); pubModel == longModel {
						lc = longOn
						ct = longTokens
					}
				}
			}
			if cfg.ContextLimit != nil && *cfg.ContextLimit > 0 {
				ct = cfg.ContextLimit
			}
			return airouter.ManagedAPIConfig{Model: cfg.Model, PermissionMode: cfg.PermissionMode, Effort: eff, LongContext: lc, ContextTokens: ct}
		},
		PrepareChat: func(options map[string]any, method string, signal <-chan struct{}) error {
			// 侧边聊天：只用 Nomi 的模型与只读工具、不挂会话（internal/core/sidechat）
			side := sidechat.Apply(options)
			// 上下文预算：按路由到的模型的窗口算（gwstore nomicontext），不再用固定的 8K
			if a.gatewaySvc != nil {
				gwstore.ApplyNomiContextWithTokens(options, method, a.gatewaySvc.NomiContextWithTokens)
			}
			prep := a.desktopSvc.ChatPrep()
			// 用户对话（带工具的一轮）：追加「现在做还是派出去」的判断规则（docs/features/scheduling-calendar.md）
			prep.AfterWorkspace = func(options map[string]any, method string) error {
				// 只在对话说到要派出去的事时带（和派出去的工具同一个门槛，见 igtools.DispatchRelevant）
				// 带过一次就一直带（tools.Sticky）：系统提示不变，前缀缓存不断
				conv := ""
				if extra, ok := options["extra"].(map[string]any); ok {
					conv, _ = extra["conversationId"].(string)
				}
				if !side && method == "agentStream" && options["role"] == "chat" && a.b8.Tasks != nil &&
					tools.Sticky(conv, "dispatch-hint", igtools.DispatchRelevantFor(options["messages"])) {
					_, err := delegate.ApplyDispatchHint(options)
					return err
				}
				return nil
			}
			return prep.PrepareChat(options, method, signal)
		}})
	a.chatHandlers.Register(a.router)
	a.bundle.ConversationRuntime.Register("api", a.chatHandlers.ManagedAgentTarget)
	a.addCleanup(a.bundle.ConversationRuntime.Close)
	computerChats = a.chatHandlers
	shellhandlers.OnConversationDeleted = func(id string) {
		a.chatHandlers.AbortConversation(id)
		if askBroker != nil {
			askBroker.CancelConversation(id)
		}
	}
	a.addCleanup(a.chatHandlers.Dispose)
	a.addCleanup(func() {
		if askBroker != nil {
			askBroker.CancelAll()
		}
	})
	// AIClient 门面：ai.sessions / tools / memory / asr / tts / avatar（32 个过程）。
	a.aiFacade = aifacade.New(aifacade.Options{Now: nowMs, Tools: a.toolRegistry, Profile: userProfile, Avatar: true,
		AvatarHost: func(cue *util.Obj) { a.router.Emit("avatar.event", cue) }, Emit: a.router.Emit})
	a.aiFacade.Register(a.router)
	// 持续任务的 Nomi 无界面执行（docs/features/scheduling-calendar.md）：工具白名单 + 不冒气泡；审批走 broker 的后台模式
	a.b8.Tasks.RegisterExecutor("nomi", tasks.NewNomiExecutor(tasks.NomiDeps{
		AgentStream: func(ctx context.Context, msgs []blm.ChatMessage, toolNames []string, extra map[string]any, emit func(blm.ChatChunk)) error {
			role := "agent-tools"
			if tm, ok := extra["taskModel"].(string); ok {
				if _, valid := sidechat.ModelRef(sidechat.ModelRolePrefix + tm); valid {
					role = sidechat.ModelRolePrefix + tm
				}
			}
			o := &facade.ChatStreamOptions{Role: &role, Messages: msgs, Signal: ctx.Done(), Tools: toolNames, Quiet: true, Extra: extra}
			// reqId 与 taskModel 不是给工具的上下文：剔除后再往下传
			if id, ok := extra["reqId"].(string); ok && id != "" {
				o.ReqID = &id
			}
			if _, hasReq := extra["reqId"]; hasReq || extra["taskModel"] != nil {
				rest := make(map[string]any, len(extra))
				for k, v := range extra {
					if k != "reqId" && k != "taskModel" {
						rest[k] = v
					}
				}
				o.Extra = rest
			}
			// 上下文预算按路由到的模型的窗口算（同对话的 PrepareChat）：裁历史，也让工具循环按真实用量守护上下文
			if a.gatewaySvc != nil {
				if info := a.gatewaySvc.NomiContext(role); info != nil {
					if b, ok := info.Get("budget").(float64); ok && b > 0 {
						mm := float64(gwstore.NomiMaxMessages)
						o.Context = &facade.ContextBudget{MaxTokens: &b, MaxMessages: &mm}
					}
				}
			}
			return chatFacade.AgentStream(ctx, o, emit)
		},
		WithBackground: func(ctx context.Context, level int, ask func(tool, summary, detail string) bool, conns []tasks.ConnectionGrant, tainted, trusted bool, external connections.ExternalJournal) context.Context {
			run := &desktop.BackgroundRun{Level: level, Ask: ask, Tainted: tainted, Trusted: trusted, External: external,
				// 授权到跑命令的等级就按风险自动判断（高风险的仍问人），不用用户再逐条批准
				AutoJudge: level >= 3,
				// 前台「全部自动」对后台任务生效（凭据 / 破坏性 / 高风险命令 / 事件触发读过外部内容仍问人）
				AutoAll: func() bool { return a.desktopSvc.Broker.AutoApprove() }}
			for _, g := range conns {
				run.Connections = append(run.Connections, desktop.ConnGrant{ConnectionID: g.ConnectionID, Capabilities: g.Capabilities, Resources: g.Resources})
			}
			return desktop.WithBackground(ctx, run)
		},
		LiveTask: func(id string) *tasks.Task {
			if rec := a.b8.Tasks.Runtime.Get(id); rec != nil {
				t := rec.Task
				return &t
			}
			return nil
		},
		LiveGrant: func(ctx context.Context, live func() (tasks.Grant, bool), trusted bool, extra func([]tasks.ConnectionGrant) []tasks.ConnectionGrant) {
			run := desktop.BackgroundFrom(ctx)
			if run == nil {
				return
			}
			run.Live = func() (desktop.LiveGrant, bool) {
				g, ok := live()
				if !ok {
					return desktop.LiveGrant{}, false
				}
				cs := g.Connections
				if extra != nil {
					cs = extra(cs)
				}
				// 没写 autoJudge 的（旧数据 / 默认授权）按开：L3 及以上按风险自动判断
				out := desktop.LiveGrant{Level: g.Level, Paths: g.Paths, AutoJudge: g.AutoJudge == nil || *g.AutoJudge}
				for _, c := range cs {
					out.Connections = append(out.Connections, desktop.ConnGrant{ConnectionID: c.ConnectionID, Capabilities: c.Capabilities, Resources: c.Resources})
				}
				return out, true
			}
		},
		Ready: func() bool {
			_, _, ok := airouter.Routed{R: llmRegistry}.Resolve("agent-tools")
			return ok
		},
		ReadyFor: func(role string) bool {
			if role == "" {
				role = "agent-tools"
			}
			_, _, ok := airouter.Routed{R: llmRegistry}.Resolve(role)
			return ok
		},
		Route: func() (string, string) {
			pid, model := "", ""
			if p := a.desktopSvc.ProviderFor("agent-tools"); p != nil {
				pid = p.ID
			}
			if _, m, ok := (airouter.Routed{R: llmRegistry}).Resolve("agent-tools"); ok && m != nil {
				model = *m
			}
			return pid, model
		},
		RouteFor: func(role string) (string, string) {
			if role == "" {
				role = "agent-tools"
			}
			pid, model := "", ""
			if p := a.desktopSvc.ProviderFor(desktop.Role(role)); p != nil {
				pid = p.ID
			}
			if _, m, ok := (airouter.Routed{R: llmRegistry}).Resolve(role); ok && m != nil {
				model = *m
			}
			return pid, model
		},
		CostOf: func(model string, in, out int64) (float64, bool) {
			s := usageSvcRef.Load()
			if s == nil {
				return 0, false
			}
			return s.CostOfTokens(model, usage.CostInput{Input: float64(in), Output: float64(out)})
		},
		Trace: func(taskID, attemptID string, line map[string]any) {
			if err := a.b8.Tasks.Store.AppendTrace(taskID, attemptID, line); err != nil {
				log.Printf("[tasks] trace: %v", err)
			}
		},
		EventsFor:       a.b8.Tasks.EventBatch,
		ExternalJournal: a.b8.Tasks.ExternalJournal,
		// 子任务侧栏：插话进正在跑的工具循环；实时事件（正文增量、工具步骤）推给界面
		Steer: chatFacade.Steer,
		Live: func(taskID, attemptID string, ev map[string]any) {
			a.router.Emit("tasks.live", map[string]any{"id": taskID, "attemptId": attemptID, "event": ev})
		},
		// 这次的执行协程退出了：被停下之后迟到的回报到运行时为止（取消 / 停止后不再落盘，#419）
		OnExit: func(taskID string, gen int) { a.b8.Tasks.Runtime.ExecutorExited(taskID, gen) },
		// 派给 Nomi 的执行用对话的工具集
		ToolNames: func() []string {
			defs := a.toolRegistry.List()
			names := make([]string, 0, len(defs))
			for _, d := range defs {
				names = append(names, d.Name)
			}
			return names
		},
	}))
	// 持续任务的 agent 执行（docs/features/scheduling-calendar.md）：后台标签，默认直接在代码目录里改
	// （别的分支做基线时用 worktree，验收时落地）；同一种任务复用会话；审批走任务收件箱
	b8Tasks = a.b8.Tasks
	taskCli := taskCliDeps(a.desktopSvc)
	taskCli.EventsFor = a.b8.Tasks.EventBatch
	a.b8.Tasks.RegisterExecutor("cli", tasks.NewCliExecutor(taskCli))
	// 事件源：web / folder / github / app；agent 的 tab-finished 在 wireHarness 之后接上
	registerTaskSources(a.b8)
	a.b8.ApplyWorktree = taskApplyWorktree(a.desktopSvc)
	a.b8.AbortChatReq = a.chatHandlers.Abort
	// 托管会话（内核单写者）里直接发后台任务：两条会话记录由内核写
	a.b8.ManagedHandoff = shellhandlers.ManagedHandoffRecorder(a.bundle.ConversationRuntime)
	a.b8.ResolveWorkspace = func(projectID any) (string, []string) {
		ws := a.desktopSvc.Broker.WorkspaceOf(projectID)
		return ws.Primary, ws.Roots()
	}
	// AI 运行时与门面就绪后再启动（记忆启动时把事实与摘要同步给门面）
	a.b8.Start()
	a.addCleanup(a.b8.Stop)
}

// mcpLogger：mcpbridge.Logger（ConsoleRuntimeLogger 的 [mcp] 前缀）
type mcpLogger struct{}

func (mcpLogger) Info(m string, kv ...any)  { log.Println(append([]any{"[mcp]", m}, kv...)...) }
func (mcpLogger) Warn(m string, kv ...any)  { log.Println(append([]any{"[mcp] WARN", m}, kv...)...) }
func (mcpLogger) Error(m string, kv ...any) { log.Println(append([]any{"[mcp] ERROR", m}, kv...)...) }

// 读 / 写密钥（网关 store、供应商 token、语音 key、AI 聊天）的契约过程：2.0.4 密钥迁移完成前先等
var secretGatedPrefixes = []string{"gateway.", "providers.", "ai.", "voice.", "tts.", "usage.", "harness.", "cli.", "cliAccount.", "delegate.", "local."}

// firstWindowShown：任一窗口页面加载完（桌面角色被设置隐藏时是主窗口）就关闭
func firstWindowShown() <-chan struct{} {
	out := make(chan struct{})
	go func() {
		select {
		case <-hostports.Reached("page-loaded mascot"):
		case <-hostports.Reached("page-loaded chat"):
		case <-hostports.Reached("page-loaded main"):
		}
		close(out)
	}()
	return out
}
