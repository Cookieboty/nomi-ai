package usage

// UsageService。
// 线程模型：全方法均为原生并发安全（不再依赖 jsrt GIL）；内存状态使用细粒度互斥锁/读写锁/原子操作保护，
// 且严禁持锁调用外部回调、HTTP 请求、文件持久化或等待子进程。

import (
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ServiceDeps = type Deps
type ServiceDeps struct {
	Root    string
	Logger  Logger
	Publish func(ev string, payload any)
	Home    *string
	DshHome *string
	Now     func() float64
	// ScanMs：nil = 60s；<=0 = 不自动扫描
	ScanMs                 *float64
	LedgerSyncLoadMaxBytes *int64
	ProviderName           func(id string) (string, bool)
	Alert                  func(a UsageAlert) bool
	AuthRun                func(kind string) (string, bool)
	CliInvocation          CliInvocation
	PreferCliAuth          func(kind string) bool
	Platform               string
	Env                    *util.Obj
	ClaudeUsage            *ClaudeFetcherDeps
	CodexRPC               *CodexRPCDeps
	GrokBilling            *GrokBillingDeps
	AntigravityUsage       *AntigravityFetcherDeps
	GrokAccountKey         func() *string
	OfficialAccount        func(kind string, prepare bool) (*OfficialAccount, error)
	PriceFetch             PriceFetch
	OnModelsData           func(api any) error
	NeedsFullModelsData    func() bool
	// 注入（避免 cli → usage 的循环依赖）：withCliPath / officialAccountEnv / zstd
	WithCliPath func(env *util.Obj) *util.Obj
	AccountEnv  func(kind string, base *util.Obj, dir *string) *util.Obj
	ZstdDecode  func(b []byte) (string, error)
}

const (
	QuotaFreshMs        = 5 * 60_000
	QuotaAutoMs         = 30 * 60_000
	quotaViewWindowMs   = 2 * 60_000
	quotaAutoActiveMs   = 24 * 3600_000
	quotaAutoCheckMs    = 5 * 60_000
	taskGapMs           = 10 * 60_000
	taskFreshMs         = 30 * 60_000
	budgetCheckMs       = 5 * 60_000
	broadcastDebounceMs = 1500
)

type UsageService struct {
	d                  ServiceDeps
	priceAlias         atomic.Pointer[PriceAlias]
	Ledger             *UsageLedger
	smu                sync.RWMutex
	settingsOpMu       sync.Mutex
	settings           UsageSettings
	pricesGen          int
	settingsPath       string
	scanner            *UsageLogScanner
	logRoots           *usageLogRoots
	timerMu            sync.Mutex
	stopped            bool
	scanInitTimer      *time.Timer
	scanStop           chan struct{}
	pruneStop          chan struct{}
	budgetStop         chan struct{}
	quotaAutoStop      chan struct{}
	checkTimer         *time.Timer
	broadcast          *time.Timer
	scanMu             sync.Mutex
	lastScanAt         float64
	scanning           bool
	rmu                sync.Mutex
	routeInflight      map[string]float64
	seq                atomic.Int64
	lmu                sync.Mutex
	listeners          []*func(*UsageRecord)
	alertsPath         string
	tmu                sync.Mutex
	alertState         budgetAlertState
	tasks              map[string]*taskState
	taskOrder          []string
	qmu                sync.Mutex
	quotaSaveMu        sync.Mutex
	lastQuotaView      float64
	quotaAutoAt        map[string]float64
	quotaPath          string
	codexQuota         *codexStore
	quotaFloor         float64
	codexFp            string
	claudeFp           string
	salt               string
	PriceSync          *PriceSync
	claudeCache        *IdentityQuotaCache
	codexCache         *IdentityQuotaCache
	claudeFetcher      *ClaudeUsageFetcher
	codexReader        *CodexRateLimitReader
	grokFetcher        *GrokBillingFetcher
	grokCache          *IdentityQuotaCache
	antigravityFetcher *AntigravityUsageFetcher
	antigravityCache   *IdentityQuotaCache
	quotaEpoch         int
	dedupeMu           sync.Mutex
	refreshing         *inflightCall[QuotaRefreshReport]
	toolRefreshing     map[string]*inflightCall[QuotaRefreshReport]
	toolCore           map[string]*inflightCall[*ToolRefresh]
	scanShared         *inflightCall[struct{}]
	QuotaSources       *QuotaRegistry
	auth               *AuthModeDetector
	savedAuthIDs       []string
	savedAuth          map[string]AuthInfo
	cmu                sync.Mutex
	sessionCache       *sessionCacheT
	heatCache          *heatCacheT
}

// NewUsageService = new UsageService(d)。
func NewUsageService(d ServiceDeps) *UsageService {
	s := &UsageService{d: d, routeInflight: map[string]float64{}, quotaAutoAt: map[string]float64{}, tasks: map[string]*taskState{},
		toolRefreshing: map[string]*inflightCall[QuotaRefreshReport]{}, toolCore: map[string]*inflightCall[*ToolRefresh]{},
		QuotaSources: NewQuotaRegistry(), savedAuth: map[string]AuthInfo{}}
	s.settings = DefaultUsageSettings()
	_ = os.MkdirAll(d.Root, 0o777)
	s.settingsPath = filepath.Join(d.Root, "settings.json")
	s.alertsPath = filepath.Join(d.Root, "alerts.json")
	s.quotaPath = filepath.Join(d.Root, "quota.json")
	s.logRoots = loadUsageLogRoots(filepath.Join(d.Root, "log-roots.json"))
	s.PriceSync = NewPriceSync(PriceSyncDeps{Root: d.Root, Now: d.Now, FetchImpl: d.PriceFetch, Logger: d.Logger,
		OnData: d.OnModelsData, NeedsFull: d.NeedsFullModelsData})
	s.load()
	s.loadAlerts()
	s.salt = LoadSalt(d.Root)
	s.claudeCache = NewIdentityQuotaCache(s.now, 0)
	s.codexCache = NewIdentityQuotaCache(s.now, 0)
	s.grokCache = NewIdentityQuotaCache(s.now, 0)
	s.antigravityCache = NewIdentityQuotaCache(s.now, 0)
	s.loadQuota()
	s.claudeCache.SetOnChange(s.saveQuota)
	s.grokCache.SetOnChange(s.saveQuota)
	s.antigravityCache.SetOnChange(s.saveQuota)
	cd := ClaudeFetcherDeps{Invocation: d.CliInvocation, Now: d.Now, Env: func() *util.Obj { return ClaudeUsageEnv(s.accountLaunch("claude").env) }}
	if d.ClaudeUsage != nil {
		// { now, env, ...d.claudeUsage }：只覆盖调用方给了的字段
		o := *d.ClaudeUsage
		if o.Invocation == nil {
			o.Invocation = cd.Invocation
		}
		if o.Now == nil {
			o.Now = cd.Now
		}
		if o.Env == nil {
			o.Env = cd.Env
		}
		cd = o
	}
	s.claudeFetcher = NewClaudeUsageFetcher(cd)
	xd := CodexRPCDeps{Invocation: d.CliInvocation, Now: d.Now, Salt: func() string { return s.salt },
		Env: func() *util.Obj { return s.accountLaunch("codex").env }, ExtraArgs: func() []string { return s.accountLaunch("codex").args }}
	if d.CodexRPC != nil {
		xd = mergeCodexRPC(xd, *d.CodexRPC)
	}
	s.codexReader = NewCodexRateLimitReader(xd)
	gd := GrokBillingDeps{Now: d.Now, Env: func() *util.Obj { return s.accountLaunch("grok").env }}
	if d.GrokBilling != nil {
		// { now, env, ...d.grokBilling }
		o := *d.GrokBilling
		if o.Now == nil {
			o.Now = gd.Now
		}
		if o.Env == nil {
			o.Env = gd.Env
		}
		gd = o
	}
	s.grokFetcher = NewGrokBillingFetcher(gd)
	ad := AntigravityFetcherDeps{Invocation: d.CliInvocation, Now: d.Now, Env: func() *util.Obj { return AntigravityUsageEnv(d.Env) }}
	if d.AntigravityUsage != nil {
		o := *d.AntigravityUsage
		if o.Invocation == nil {
			o.Invocation = ad.Invocation
		}
		if o.Now == nil {
			o.Now = ad.Now
		}
		if o.Env == nil {
			o.Env = ad.Env
		}
		ad = o
	}
	s.antigravityFetcher = NewAntigravityUsageFetcher(ad)
	home := ""
	if d.Home != nil {
		home = *d.Home
	}
	s.auth = NewAuthModeDetector(AuthDeps{Home: home, Env: d.Env, Now: d.Now, Run: d.AuthRun, Salt: func() string { return s.salt },
		Invocation: d.CliInvocation, PreferCli: d.PreferCliAuth,
		EnvFor: func(id string) *util.Obj {
			if s.d.OfficialAccount != nil {
				return s.accountEnv(id, false)
			}
			return nil
		},
		HasSubscriptionData: func(id string) bool {
			switch id {
			case "codex":
				s.qmu.Lock()
				c := s.codexQuota
				s.qmu.Unlock()
				return c != nil && c.planTruthy()
			case "claude":
				return ReadStatuslineSnapshot(d.Root) != nil
			case "grok":
				g := s.grokCache.Get()
				return g != nil && len(g.Windows) > 0
			case "antigravity":
				a := s.antigravityCache.Get()
				return a != nil && len(a.Windows) > 0
			}
			return false
		}})
	s.auth.RestoreKnown(s.savedAuthIDs, s.savedAuth)
	s.auth.SetOnKnownChange(s.saveQuota)
	s.QuotaSources.Register(QuotaSource{ID: "codex", Label: "Codex", Read: func(float64) *QuotaReading {
		st := s.snapshot()
		s.qmu.Lock()
		c := s.codexQuota
		s.qmu.Unlock()
		if !(st.Enabled && c != nil && (c.Origin == "app-server" || st.ReadToolLogs)) {
			return nil
		}
		r := &QuotaReading{Windows: c.Windows, UpdatedAt: c.Ts, Origin: c.Origin}
		if c.HasPlan {
			r.Plan, r.PlanKind = c.Plan, c.PlanKind
		}
		if c.Origin == "app-server" && s.codexCache.IsStale() {
			r.Stale = true
		}
		return r
	}})
	s.QuotaSources.Register(QuotaSource{ID: "claude", Label: "Claude Code", Read: func(float64) *QuotaReading {
		if !s.snapshot().Enabled {
			return nil
		}
		var snapR *QuotaReading
		if snap := ReadStatuslineSnapshot(s.d.Root); snap != nil {
			c := *snap
			c.Origin = "statusline"
			snapR = &c
		}
		cmd := s.claudeCache.Get()
		if snapR != nil && cmd != nil {
			if snapR.UpdatedAt >= cmd.UpdatedAt {
				return snapR
			}
			return cmd
		}
		if snapR != nil {
			return snapR
		}
		return cmd
	}})
	s.QuotaSources.Register(QuotaSource{ID: "grok", Label: "Grok", Read: func(float64) *QuotaReading {
		if !s.snapshot().Enabled {
			return nil
		}
		return s.grokCache.Get()
	}})
	s.QuotaSources.Register(QuotaSource{ID: "antigravity", Label: "Antigravity CLI", Read: func(float64) *QuotaReading {
		if !s.snapshot().Enabled {
			return nil
		}
		return s.antigravityCache.Get()
	}})
	s.Ledger = NewUsageLedger(LedgerDeps{Root: d.Root, Logger: d.Logger, Now: d.Now,
		OnPersistChange:  func(bool) { s.changed() },
		SyncLoadMaxBytes: d.LedgerSyncLoadMaxBytes,
		PriceOf:          s.priceOf,
		OnChanged:        func() { s.changed() },
		OnLoaded: func() {
			s.changed()
			s.scheduleCheck()
		}})
	s.scanner = NewUsageLogScanner(ScannerDeps{Ledger: s.Ledger, Home: d.Home, DshHome: d.DshHome, Env: d.Env,
		Now: d.Now, Logger: d.Logger, ZstdDecode: d.ZstdDecode, ClaudeConfigDirs: s.logRoots.claudeDirs,
		Retention: func() Retention { return s.snapshot().Retention },
		ClearedAt: func() float64 { return s.snapshot().ClearedAt },
		RouteBusy: func(src string) bool { s.rmu.Lock(); defer s.rmu.Unlock(); return s.routeInflight[src] > 0 },
		OnNew:     func(r *UsageRecord) { s.afterRecord(r) },
		OnQuota:   func(q *CodexRateLimits) { s.setCodexQuota(q) },
	})
	s.Ledger.Prune(s.snapshot().Retention)
	return s
}

// mergeCodexRPC = { ...defaults, ...d.codexRpc }（零值 = 未给）
func mergeCodexRPC(xd, p CodexRPCDeps) CodexRPCDeps {
	if p.Invocation == nil {
		p.Invocation = xd.Invocation
	}
	if p.Env != nil {
		xd.Env = p.Env
	}
	if p.ExtraArgs != nil {
		xd.ExtraArgs = p.ExtraArgs
	}
	if p.Now != nil {
		xd.Now = p.Now
	}
	if p.Salt != nil {
		xd.Salt = p.Salt
	}
	o := p
	o.Env, o.ExtraArgs, o.Now, o.Salt = xd.Env, xd.ExtraArgs, xd.Now, xd.Salt
	return o
}

func (s *UsageService) now() float64 {
	if s.d.Now != nil {
		return s.d.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (s *UsageService) scanMs() float64 {
	if s.d.ScanMs == nil {
		return 60_000
	}
	return *s.d.ScanMs
}

func strOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func truthy(p *string) bool { return p != nil && *p != "" }

func (s *UsageService) whenReady() {
	s.Ledger.WhenReady()
}

func jsTruthyNum(f float64) bool { return f != 0 && !math.IsNaN(f) }

func startTicker(d time.Duration, fn func()) chan struct{} {
	stop := make(chan struct{})
	tk := time.NewTicker(d)
	go func() {
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
				fn()
			case <-stop:
				return
			}
		}
	}()
	return stop
}

func stopTicker(ch *chan struct{}) {
	if *ch != nil {
		close(*ch)
		*ch = nil
	}
}

// Start = start()
func (s *UsageService) Start() {
	st := s.snapshot()
	if !st.Enabled {
		return
	}
	s.startBudgetTimer()
	s.startQuotaAutoTimer()
	if !st.ReadToolLogs {
		return
	}
	ms := s.scanMs()
	if ms <= 0 {
		return
	}
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.stopped || s.scanStop != nil {
		return
	}
	s.scanInitTimer = time.AfterFunc(5*time.Second, func() {
		s.timerMu.Lock()
		stopped := s.stopped
		s.timerMu.Unlock()
		if !stopped {
			_, _ = s.Scan()
		}
	})
	s.scanStop = startTicker(time.Duration(ms)*time.Millisecond, func() { _, _ = s.Scan() })
	if s.pruneStop == nil {
		s.pruneStop = startTicker(6*time.Hour, func() { s.Ledger.Prune(s.snapshot().Retention) })
	}
}

func (s *UsageService) startBudgetTimer() {
	if s.scanMs() <= 0 {
		return
	}
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.stopped || s.budgetStop != nil {
		return
	}
	s.budgetStop = startTicker(budgetCheckMs*time.Millisecond, s.CheckBudgets)
}

func (s *UsageService) startQuotaAutoTimer() {
	if s.scanMs() <= 0 {
		return
	}
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.stopped || s.quotaAutoStop != nil {
		return
	}
	s.quotaAutoStop = startTicker(quotaAutoCheckMs*time.Millisecond, func() { _, _ = s.AutoRefreshQuota() })
}

func (s *UsageService) stopBudgetTimer() {
	s.timerMu.Lock()
	stopTicker(&s.budgetStop)
	s.timerMu.Unlock()
}

func (s *UsageService) stopTimers() {
	s.timerMu.Lock()
	if s.scanInitTimer != nil {
		s.scanInitTimer.Stop()
		s.scanInitTimer = nil
	}
	stopTicker(&s.scanStop)
	s.timerMu.Unlock()
}

// Stop = stop()
func (s *UsageService) Stop() {
	s.timerMu.Lock()
	s.stopped = true
	if s.scanInitTimer != nil {
		s.scanInitTimer.Stop()
		s.scanInitTimer = nil
	}
	stopTicker(&s.scanStop)
	stopTicker(&s.budgetStop)
	stopTicker(&s.quotaAutoStop)
	stopTicker(&s.pruneStop)
	if s.checkTimer != nil {
		s.checkTimer.Stop()
		s.checkTimer = nil
	}
	if s.broadcast != nil {
		s.broadcast.Stop()
		s.broadcast = nil
	}
	s.timerMu.Unlock()
	s.Ledger.Close()
}

func (s *UsageService) changed() {
	s.timerMu.Lock()
	if s.stopped || s.broadcast != nil {
		s.timerMu.Unlock()
		return
	}
	var t *time.Timer
	t = time.AfterFunc(broadcastDebounceMs*time.Millisecond, func() {
		s.timerMu.Lock()
		if s.broadcast != t || s.stopped {
			s.timerMu.Unlock()
			return
		}
		s.broadcast = nil
		s.timerMu.Unlock()
		if s.d.Publish != nil {
			s.d.Publish("usage.changed", nil)
		}
	})
	s.broadcast = t
	s.timerMu.Unlock()
}
