package usage

// groksubscription.go：Grok 账户额度
//
// Grok 账户额度：官方 Grok CLI 在 ACP 中提供 `_x.ai/billing` 扩展。让 CLI 自己读取登录态，
// 只保留账户周期的百分比、周期时间和套餐名；Nomi 不读 auth.json，也不把 billing 原始响应写入日志或磁盘。

import (
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop/reminders"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodefs"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

var GrokBillingArgs = []string{"agent", "stdio"}

const GrokBillingTimeoutMs = 15_000

func grokDateMs(v any) (float64, bool) {
	s, ok := v.(string)
	if !ok || util.JSTrim(s) == "" {
		return 0, false
	}
	n, ok := reminders.DateParse(s)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

// ParseGrokBilling = parseGrokBilling（nil = null）。
func ParseGrokBilling(raw any, now float64) *QuotaReading {
	root := recObj(raw)
	var config, period *util.Obj
	if root != nil {
		config = recObj(root.Get("config"))
	}
	if config != nil {
		period = recObj(config.Get("currentPeriod"))
	}
	used := math.NaN()
	if config != nil {
		switch u := config.Get("creditUsagePercent").(type) {
		case float64:
			used = u
		case string:
			if util.JSTrim(u) != "" {
				used = util.ToNumber(u)
			}
		}
	}
	if math.IsNaN(used) || math.IsInf(used, 0) || used < 0 {
		return nil
	}
	usedPercent := math.Min(100, used)
	var ps, pe, pt any
	if period != nil {
		ps, pe, pt = period.Get("start"), period.Get("end"), period.Get("type")
	}
	start, ok1 := grokDateMs(ps)
	end, ok2 := grokDateMs(pe)
	if !ok1 || !ok2 || end <= start {
		return nil
	}
	typ, _ := pt.(string)
	id := typ
	if id == "" {
		id = "current-period"
	}
	wm := math.Max(1, jsRound((end-start)/60_000))
	tier := ""
	if root != nil {
		if s, ok := root.Get("subscription_tier").(string); ok {
			tier = util.JSTrim(s)
		}
	}
	return &QuotaReading{
		Windows:   []QuotaWindow{{ID: id, UsedPercent: usedPercent, WindowMinutes: f64p(wm), ResetAt: f64p(end)}},
		UpdatedAt: now, Origin: "grok-acp", Plan: tier,
	}
}

// GrokBillingDeps = GrokBillingDeps（零值字段 = 默认）。
type GrokBillingDeps struct {
	ResolveBin func() (string, bool)
	SpawnFn    func(file string, args []string, o nodeproc.Options) *nodeproc.Child
	Env        func() *util.Obj
	TmpRoot    string
	Now        func() float64
	TimeoutMs  int
	Platform   string
}

// GrokBillingFetcher = class GrokBillingFetcher。
type GrokBillingFetcher struct {
	d           GrokBillingDeps
	mu          sync.Mutex
	unsupported bool
}

func NewGrokBillingFetcher(d GrokBillingDeps) *GrokBillingFetcher { return &GrokBillingFetcher{d: d} }

// Fetch = fetch()。
func (g *GrokBillingFetcher) Fetch() (FetchOutcome, error) {
	return g.fetch()
}

type grokBillingError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func (e *grokBillingError) toObj() *util.Obj {
	if e == nil {
		return nil
	}
	o := util.NewObj()
	if e.Code != "" {
		o.Set("code", e.Code)
	}
	if e.Message != "" {
		o.Set("message", e.Message)
	}
	return o
}

func parseGrokBillingError(e any) *grokBillingError {
	eObj := isJSObject(e)
	if !util.Truthy(e) || eObj == nil {
		return nil
	}
	var out grokBillingError
	if c, ok := eObj.Get("code").(float64); ok {
		out.Code = util.FormatNumber(c)
	}
	if msg, ok := eObj.Get("message").(string); ok {
		out.Message = msg
	}
	return &out
}

type grokBillingResult struct {
	raw      any
	hasRaw   bool
	err      *grokBillingError
	timedOut bool
}

func (g *GrokBillingFetcher) fetch() (out FetchOutcome, retErr error) {
	g.mu.Lock()
	unsup := g.unsupported
	g.mu.Unlock()
	if unsup {
		return FetchOutcome{Kind: "transient", Reason: "unsupported"}, nil
	}
	bin := resolveBinSafe(g.d.ResolveBin, DefaultGrokBin)
	if bin == "" {
		return FetchOutcome{Kind: "transient", Reason: "not-installed"}, nil
	}
	root := g.d.TmpRoot
	if root == "" {
		root = os.TempDir()
	}
	dir, err := NodeMkdtemp(filepath.Join(root, "nomi-grok-billing-"))
	if err != nil {
		return FetchOutcome{}, util.JSError{Name: "Error", Message: nodefs.Message(err, "mkdtemp", filepath.Join(root, "nomi-grok-billing-XXXXXX"))}
	}
	var env *util.Obj
	switch {
	case g.d.Env != nil:
		env = g.d.Env()
	case DefaultCliEnv != nil:
		env = DefaultCliEnv()
	default:
		env = ProcessEnv()
	}
	platform := g.d.Platform
	if platform == "" {
		platform = Platform()
	}
	launch := ResolveCliLaunch(bin, GrokBillingArgs, env, platform, UnwrapCmdDeps{})
	if launch == nil {
		_ = nodefs.RmForce(dir)
		return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
	}
	var child *nodeproc.Child
	defer func() {
		if child != nil {
			KillTree(child, 200)
		}
		_ = nodefs.RmForce(dir)
	}()
	defer func() {
		if r := recover(); r != nil {
			out = FetchOutcome{Kind: "transient", Reason: "spawn-failed"}
			retErr = nil
		}
	}()
	sp := g.d.SpawnFn
	if sp == nil {
		sp = nodeproc.Spawn
	}
	childEnv := env.Clone()
	childEnv.Set("NO_COLOR", "1")

	resCh := make(chan grokBillingResult, 1)
	var mu sync.Mutex
	settled := false
	bytesCount := 0
	buf := ""
	billingSent := false
	var timer *time.Timer
	finish := func(v grokBillingResult) {
		mu.Lock()
		if settled {
			mu.Unlock()
			return
		}
		settled = true
		t := timer
		timer = nil
		mu.Unlock()
		if t != nil {
			t.Stop()
		}
		resCh <- v
	}
	send := func(ch *nodeproc.Child, m *util.Obj) {
		if ch != nil && ch.Stdin != nil {
			ch.Stdin.Write(util.Stringify(m) + "\n")
		}
	}
	setupCalled := false
	setup := func(ch *nodeproc.Child) {
		ch.OnError(func(error) { finish(grokBillingResult{}) })
		ch.OnClose(func(*int, string) { finish(grokBillingResult{}) })
		ch.OnStdout(func(s string) {
			mu.Lock()
			if settled {
				mu.Unlock()
				return
			}
			bytesCount += len(s) // Buffer.byteLength
			if bytesCount > StdoutLimit {
				mu.Unlock()
				finish(grokBillingResult{})
				return
			}
			buf += s
			var lines []string
			for {
				i := indexByteStr(buf, '\n')
				if i < 0 {
					break
				}
				lines = append(lines, buf[:i])
				buf = buf[i+1:]
			}
			mu.Unlock()

			for _, line := range lines {
				v, err := util.ParseString(line)
				if err != nil {
					continue
				}
				m, _ := v.(*util.Obj) // message?.id 对数组 / 原始值都是 undefined
				if m == nil {
					continue
				}
				id, hasID := m.Get("id").(float64)
				e := m.Get("error")
				if hasID && id == 1 {
					if be := parseGrokBillingError(e); be != nil {
						finish(grokBillingResult{err: be})
						return
					}
				}
				if hasID && id == 1 && util.Truthy(m.Get("result")) {
					mu.Lock()
					shouldSend := !billingSent && !settled
					if shouldSend {
						billingSent = true
					}
					mu.Unlock()
					if shouldSend {
						send(ch, util.NewObj("jsonrpc", "2.0", "method", "initialized", "params", util.NewObj()))
						send(ch, util.NewObj("jsonrpc", "2.0", "id", float64(2), "method", "_x.ai/billing", "params", util.NewObj()))
					}
				} else if hasID && id == 2 {
					if be := parseGrokBillingError(e); be != nil {
						finish(grokBillingResult{err: be})
					} else {
						finish(grokBillingResult{raw: m.Get("result"), hasRaw: true})
					}
					return
				}
			}
		})
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				child = nil
			}
		}()
		child = sp(launch.File, launch.Args, nodeproc.Options{
			Cwd: dir, Env: EnvSlice(childEnv), IgnoreStderr: true, Verbatim: launch.Via == ViaCmdShim, RawCallbacks: true,
			Setup: func(ch *nodeproc.Child) {
				setupCalled = true
				setup(ch)
			},
		})
	}()
	if child == nil {
		return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
	}
	if !setupCalled {
		setup(child)
	}
	var now float64
	if g.d.Now != nil {
		now = g.d.Now()
	} else {
		now = nowMs()
	}
	to := g.d.TimeoutMs
	if to == 0 {
		to = GrokBillingTimeoutMs
	}
	t := time.AfterFunc(time.Duration(to)*time.Millisecond, func() { finish(grokBillingResult{timedOut: true}) })
	mu.Lock()
	if settled {
		mu.Unlock()
		t.Stop()
	} else {
		timer = t
		mu.Unlock()
	}
	send(child, util.NewObj("jsonrpc", "2.0", "id", float64(1), "method", "initialize", "params",
		util.NewObj("protocolVersion", float64(1),
			"clientInfo", util.NewObj("name", "nomi_usage", "title", "Nomi", "version", "1.0.0"),
			"clientCapabilities", util.NewObj())))
	result := <-resCh
	if result.timedOut {
		return FetchOutcome{Kind: "transient", Reason: "timeout"}, nil
	}
	if result.err != nil {
		if result.err.Code == "-32601" {
			g.mu.Lock()
			g.unsupported = true
			g.mu.Unlock()
			return FetchOutcome{Kind: "transient", Reason: "unsupported"}, nil
		}
		return FetchOutcome{Kind: "transient", Reason: "network"}, nil
	}
	if reading := ParseGrokBilling(result.raw, now); reading != nil {
		return FetchOutcome{Kind: "ok", Reading: reading}, nil
	}
	return FetchOutcome{Kind: "transient", Reason: "no-limits"}, nil
}

// isJSObject：typeof v === 'object' 且非 null（数组也算；数组没有 .code，结果同普通对象）。
func isJSObject(v any) *util.Obj {
	switch x := v.(type) {
	case *util.Obj:
		return x
	case []any:
		return util.NewObj()
	}
	return nil
}
