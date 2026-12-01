package bootstrap

import (
	"errors"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"

	aiproviders "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/providers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/agents"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/accounts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// wireGatewayRequests：GatewayRequestLog({ root, logger, traceOn, importLegacy })
// 旧「最近请求」requests.json 导入模型质量账本一次后删除；追踪目录跟随诊断日志开关
func wireGatewayRequests(userData string, sp *shellProcs) *usage.GatewayRequestLog {
	return usage.NewGatewayRequestLog(usage.GatewayRequestLogDeps{
		Root:         filepath.Join(userData, "gateway"),
		Logger:       qualityLogger{deps.StdLogger{Prefix: "[gateway-requests]"}},
		TraceOn:      func() bool { return sp.Diagnostics != nil && sp.Diagnostics.BodyTrace() },
		ImportLegacy: func(records []*util.Obj) error { return sp.Quality.ImportLegacy(records) },
	})
}

// gatewayRequestsRef：GatewayRequestLog（installShellProcs 之后构造）；网关 RuntimeConfig 的 traceDir 晚绑定读取
var gatewayRequestsRef atomic.Pointer[usage.GatewayRequestLog]

// usageRef：UsageService；quality / gateway / agents / accounts 的闭包晚绑定读取
var usageRef atomic.Pointer[usage.UsageService]

// accountsRef：AccountService（wireHarness 里构造）；usage 的 grokAccountKey / officialAccount 晚绑定读取
var accountsRef atomic.Pointer[accounts.AccountService]

// usageEnabled = quality 的 enabled: () => usage.getSettings().enabled ?? true
func usageEnabled() bool {
	if s := usageRef.Load(); s != nil {
		return s.Enabled()
	}
	return true
}

// usageCost = quality 的 cost: (model, tokens) => usage.costOf(model, tokens)
func usageCost(model string, tokens *util.Obj) (float64, bool) {
	if s := usageRef.Load(); s != nil {
		return s.CostOf(model, tokens)
	}
	return 0, false
}

// usageCostTokens 是强类型 CostOfTokens 晚绑定入口。
func usageCostTokens(model string, in usage.CostInput) (float64, bool) {
	if s := usageRef.Load(); s != nil {
		return s.CostOfTokens(model, in)
	}
	return 0, false
}

// usageLongContextPrice = gateway 的 longContextPrice: (model) => usage.longContextPrice(model)
func usageLongContextPrice(model string) *usage.LongContextPriceInfo {
	if s := usageRef.Load(); s != nil {
		return s.LongContextPrice(model)
	}
	return nil
}

// usageForgetAccountQuota = accounts.onDefaultChanged 里的 usage.forgetAccountQuota(kind)（持锁调用）
func usageForgetAccountQuota(kind string) {
	if s := usageRef.Load(); s != nil {
		s.ForgetAccountQuota(kind)
	}
}

// nomiUsageRecorder：ProviderStore onCall → usage.record({ source: 'nomi', via: 'chat', ... })。
// onCall 在调用方 goroutine 上触发；排进串行队列，由单个 goroutine 按序记账（不阻塞调用方）。
func nomiUsageRecorder() func(any) {
	q := make(chan *util.Obj, 1024)
	go func() {
		for e := range q {
			recordNomiCall(e)
		}
	}()
	return func(v any) {
		if e, ok := v.(*util.Obj); ok {
			q <- e
		}
	}
}

func recordNomiCall(e *util.Obj) {
	s := usageRef.Load()
	if s == nil {
		return
	}
	str := func(k string) string { x, _ := e.Get(k).(string); return x }
	num := func(k string) float64 { x, _ := e.Get(k).(float64); return x }
	// 经统一网关的调用由网关逐次记账（gatewayUsageRecorder → RecordGateway），这里跳过免得重复；
	// 只记不经网关的（NOMI_PROVIDER 锁定的供应商等）
	if str("providerId") == aiproviders.GatewayProviderID {
		return
	}
	at := num("at")
	provider, model := splitGatewayUsage(str("providerId"), str("model"))
	in := usage.UsageInput{Ts: at, Source: "nomi", Via: "chat", Provider: provider, Model: model,
		PromptTokens: num("inputTokens"), OutputTokens: num("outputTokens"), Est: e.Get("estimated") == true}
	if d, ok := e.Get("durationMs").(float64); ok {
		in.Dur = &d
	}
	if x, ok := e.Get("cacheReadTokens").(float64); ok {
		in.CacheRead = &x
	}
	if x, ok := e.Get("cacheWriteTokens").(float64); ok {
		in.CacheWrite = &x
	}
	if rid := str("reqId"); rid != "" {
		k := "nomi:" + rid + ":" + util.FormatNumber(at)
		in.Key = &k
	}
	s.Record(in)
}

// gatewayUsageQ：网关用量事件排队后按序记账（网关回调在自己的 goroutine）
var gatewayUsageQ = func() chan usage.GatewayUsageEvent {
	q := make(chan usage.GatewayUsageEvent, 1024)
	go func() {
		for ev := range q {
			if s := usageRef.Load(); s != nil {
				s.RecordGatewayEvent(ev)
			}
		}
	}()
	return q
}()

// recordGatewayUsage：Nomi 的费用按网关逐次记账（一轮里的每次模型调用一条，见 usage.RecordGatewayEvent）
func recordGatewayUsage(e *util.Obj) {
	ev := usage.GatewayUsageEventFromObj(e)
	select {
	case gatewayUsageQ <- ev:
	default: // 队列满（极端情况）：丢这一条，不阻塞网关
	}
}

// splitGatewayUsage：网关用量的 providerId / model 拆分
func splitGatewayUsage(providerID, model string) (string, string) {
	i := strings.Index(model, "/")
	if providerID != aiproviders.GatewayProviderID || i <= 0 {
		return providerID, model
	}
	return model[:i], model[i+1:]
}

// wireUsage：构造 UsageService 并 start；网关 init 之后 autoSync。返回 stop。
// usageSvcRef：用量服务（持续任务按模型价格算费用）
var usageSvcRef atomic.Pointer[usage.UsageService]

func wireUsage(router *contract.Router, userData string, desktopSvc *desktop.Service, gw *gwstore.Service) func() {
	onData, needsFull := gw.ModelsDataHooks()
	logger := qualityLogger{deps.StdLogger{Prefix: "[usage]"}}
	s := usage.NewUsageService(usage.ServiceDeps{
		Root:    filepath.Join(userData, "usage"),
		Logger:  logger,
		Publish: func(ev string, p any) { router.Emit(ev, p) },
		ProviderName: func(id string) (string, bool) {
			for _, x := range gw.ListOpenAiCompatible() {
				if p, ok := x.(*util.Obj); ok && p.Get("id") == id {
					n, ok := p.Get("name").(string)
					return n, ok
				}
			}
			return "", false
		},
		GrokAccountKey: func() *string {
			a := accountsRef.Load()
			if a == nil {
				return nil
			}
			k, err := a.IdentityKey("grok", nil)
			if err != nil {
				panic(util.JSError{Name: "Error", Message: err.Error()})
			}
			if v, ok := k.(string); ok {
				return &v
			}
			return nil
		},
		OnModelsData:        onData,
		NeedsFullModelsData: needsFull,
		CliInvocation:       cli.LauncherProbeInvocation,
		PreferCliAuth: func(kind string) bool {
			return (kind == "claude" || kind == "codex") && cli.LauncherFor(kind).Enabled
		},
		OfficialAccount: func(kind string, prepare bool) (*usage.OfficialAccount, error) {
			if !builtin.WithAccounts(kind) || cli.LauncherManagesLogin(kind) {
				return nil, nil // 无 Nomi 多账号隔离能力（如 Antigravity / dsh / nomi）或由启动器托管登录时，直接复用本机登录态
			}
			a := accountsRef.Load()
			if a == nil {
				return nil, errors.New("accounts not ready")
			}
			if !prepare {
				d, err := a.DefaultDir(kind)
				if err != nil {
					return nil, err
				}
				out := &usage.OfficialAccount{Args: []string{}}
				if v, ok := d.(string); ok {
					out.Dir = &v
				}
				return out, nil
			}
			l, err := a.OfficialLaunch(kind, nil)
			if err != nil {
				return nil, err
			}
			return &usage.OfficialAccount{Dir: l.Dir, Args: l.Args}, nil
		},
		Alert: func(al usage.UsageAlert) bool {
			if desktopSvc.NotifyPolicy != nil && desktopSvc.NotifyPolicy.Quiet() {
				return false
			}
			desktopSvc.Notify(desktop.DesktopNotice{Kind: "info", Status: "attention", Title: al.Title, Body: al.Text,
				Text: util.UTF16Slice0(al.Text, 140), Bubble: util.NewObj("voice", "none")})
			return true
		},
		WithCliPath: cli.WithCliPath,
		AccountEnv:  accounts.OfficialAccountEnv,
		ZstdDecode:  func(b []byte) (string, error) { return cli.ZstdDecode(b, cli.ZstdMaxOutputBytes) },
	})
	usageSvcRef.Store(s)
	usageRef.Store(s)
	// 第三方模型「按哪个已知模型处理」：计价也按它查
	s.SetPriceAlias(gw.PriceAlias)
	s.Start()
	// 启动时自动同步模型数据（cfg.autoSyncModels 缺省 = 开）
	go func() {
		if _, err := s.AutoSync(); err != nil {
			logger.Warn("models data auto sync failed", err.Error())
		}
		// models.dev api.json（约 6 MB）解析成 util.Obj 峰值约 55 MiB 堆，解析完即成垃圾；
		// Go 的 scavenger 要几分钟才把空闲页还给系统，空闲 USS 因此高约 60 MiB，这里立刻归还
		debug.FreeOSMemory()
	}()
	usage.Install(router, usageRef.Load)
	return func() { s.Stop() }
}

// usageOf / taskCost：AgentProgressService 的依赖
func agentsUsageOf(source, session string) *util.Obj {
	s := usageRef.Load()
	if s == nil {
		return nil
	}
	if u := s.SessionUsage(source, session); u != nil {
		return u.ToObj()
	}
	return nil
}

func agentsTaskCost(q agents.CostQuery) string {
	s := usageRef.Load()
	if s == nil {
		return ""
	}
	// 日志有延迟：先追平一次再算
	_, _ = s.Scan()
	return s.TaskCostLine(usage.CostQuery{Source: q.Source, Session: q.Session, Since: q.Since})
}
