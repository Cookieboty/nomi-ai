package usage

// antigravitysubscription.go：Antigravity 订阅额度读取
//
// 通过官方无头命令 `agy -p /usage --output-format json --print-timeout 15s` 获取额度
// （0 token / 0 turns，不接触凭据文件；Nomi 只保留窗口百分比、周期与重置时间）。
// 受限子进程：临时空目录当 cwd；超时 20 秒；stdout 上限 256KB；stderr 丢弃；
// Windows .cmd 垫片逐参引号；GUI PATH 补全（DefaultCliEnv = withCliPath）。

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop/reminders"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodefs"
)

var AntigravityUsageArgs = []string{
	"-p", "/usage", "--output-format", "json", "--print-timeout", "15s",
}

const (
	AntigravityUsageTimeoutMs = 20_000
	agyMinValidResetMs        = 86_400_000
)

var DefaultAntigravityBin func() (string, bool)

// AntigravityUsageParse 是 `agy -p /usage --output-format json` 的解析结果。
type AntigravityUsageParse struct {
	Windows     []QuotaWindow
	Plan        string
	Denied      bool
	IsError     bool
	Unsupported bool
}

var (
	agyDeniedHints = []string{
		"please log in", "login required", "unauthenticated", "sign in",
		"re-authenticate", "no credentials", "missing credentials",
	}
	agyUnsupportedHints = []string{
		"unknown flag", "unknown option", "flag provided but not defined",
		"unrecognized option", "invalid output format",
	}
	agyTSVPctRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)%$`)
)

func agyDenied(text string) bool {
	if cupDenied(text) {
		return true
	}
	lower := util.JSLower(text)
	for _, h := range agyDeniedHints {
		if strings.Contains(lower, h) {
			return true
		}
	}
	return false
}

func agyUnsupported(text string) bool {
	lower := util.JSLower(text)
	for _, h := range agyUnsupportedHints {
		if strings.Contains(lower, h) {
			return true
		}
	}
	for _, h := range cupUnsupportedHints {
		if strings.Contains(lower, h) {
			return true
		}
	}
	return false
}

func agyWindowMinutes(window, id string) *float64 {
	w := strings.ToLower(strings.TrimSpace(window))
	if w == "" {
		lowID := strings.ToLower(id)
		switch {
		case strings.HasSuffix(lowID, "-5h") || strings.Contains(lowID, "5-hour") || strings.Contains(lowID, "five"):
			w = "5h"
		case strings.HasSuffix(lowID, "-weekly") || strings.Contains(lowID, "weekly"):
			w = "weekly"
		}
	}
	var m float64
	switch w {
	case "5h":
		m = 300
	case "weekly":
		m = 10080
	default:
		return nil
	}
	return &m
}

func agyResetMs(raw any) *float64 {
	s, ok := raw.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return nil
	}
	ms, ok := reminders.DateParse(strings.TrimSpace(s))
	if !ok || !finite(ms) || ms <= agyMinValidResetMs {
		return nil
	}
	return &ms
}

func agyUsedFromRemaining(rem float64) float64 {
	clamped := math.Max(0, math.Min(1, rem))
	return math.Round((1-clamped)*100*100) / 100
}

func sortAgyGroupWindows(ws []QuotaWindow) {
	sort.SliceStable(ws, func(i, j int) bool {
		mi := math.MaxFloat64
		if ws[i].WindowMinutes != nil {
			mi = *ws[i].WindowMinutes
		}
		mj := math.MaxFloat64
		if ws[j].WindowMinutes != nil {
			mj = *ws[j].WindowMinutes
		}
		return mi < mj
	})
}

func parseAgyGroups(groups []any) []QuotaWindow {
	out := []QuotaWindow{}
	for _, g := range groups {
		goObj := recObj(g)
		if goObj == nil {
			continue
		}
		buckets, ok := goObj.Get("buckets").([]any)
		if !ok || len(buckets) == 0 {
			continue
		}
		groupWs := []QuotaWindow{}
		for _, b := range buckets {
			bo := recObj(b)
			if bo == nil {
				continue
			}
			id, _ := bo.Get("id").(string)
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			rem, ok := numFinite(bo.Get("remaining_fraction"))
			if !ok {
				continue
			}
			winStr, _ := bo.Get("window").(string)
			qw := QuotaWindow{
				ID:            id,
				UsedPercent:   agyUsedFromRemaining(rem),
				WindowMinutes: agyWindowMinutes(winStr, id),
				ResetAt:       agyResetMs(bo.Get("reset_time")),
			}
			groupWs = append(groupWs, qw)
		}
		sortAgyGroupWindows(groupWs)
		out = append(out, groupWs...)
	}
	return out
}

func parseAgyTSV(resp string) []QuotaWindow {
	type groupOrder struct {
		name string
		ws   []QuotaWindow
	}
	var order []*groupOrder
	byGroup := map[string]*groupOrder{}
	for _, rawLine := range strings.Split(resp, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		grpName := strings.TrimSpace(parts[0])
		winName := strings.TrimSpace(parts[1])
		pctStr := strings.TrimSpace(parts[2])
		m := agyTSVPctRe.FindStringSubmatch(pctStr)
		if m == nil {
			continue
		}
		remPct, err := strconv.ParseFloat(m[1], 64)
		if err != nil || !finite(remPct) {
			continue
		}
		prefix := "gemini"
		lowGrp := strings.ToLower(grpName)
		if strings.Contains(lowGrp, "claude") || strings.Contains(lowGrp, "gpt") || strings.Contains(lowGrp, "3p") {
			prefix = "3p"
		}
		lowWin := strings.ToLower(winName)
		winKey := "weekly"
		var mins *float64
		if strings.Contains(lowWin, "five") || strings.Contains(lowWin, "5") {
			winKey = "5h"
			v := 300.0
			mins = &v
		} else {
			v := 10080.0
			mins = &v
		}
		var resetAt *float64
		if len(parts) >= 4 {
			resetAt = agyResetMs(parts[3])
		}
		qw := QuotaWindow{
			ID:            prefix + "-" + winKey,
			UsedPercent:   agyUsedFromRemaining(remPct / 100.0),
			WindowMinutes: mins,
			ResetAt:       resetAt,
		}
		g := byGroup[grpName]
		if g == nil {
			g = &groupOrder{name: grpName}
			byGroup[grpName] = g
			order = append(order, g)
		}
		g.ws = append(g.ws, qw)
	}
	out := []QuotaWindow{}
	for _, g := range order {
		sortAgyGroupWindows(g.ws)
		out = append(out, g.ws...)
	}
	return out
}

func agyCollectErrorText(root *util.Obj) string {
	var parts []string
	for _, k := range []string{"response", "message", "error"} {
		switch v := root.Get(k).(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				parts = append(parts, s)
			}
		case *util.Obj:
			if msg, ok := v.Get("message").(string); ok && strings.TrimSpace(msg) != "" {
				parts = append(parts, strings.TrimSpace(msg))
			}
		}
	}
	return strings.Join(parts, "\n")
}

func agyExtractPlan(root *util.Obj) string {
	for _, k := range []string{"plan_tier", "plan"} {
		if s, ok := root.Get(k).(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if t := recObj(root.Get("tier")); t != nil {
		if s, ok := t.Get("name").(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func parseAgyJSON(trimmed string) *util.Obj {
	if v, err := util.ParseString(trimmed); err == nil {
		if o := recObj(v); o != nil {
			return o
		}
	}
	if idx := strings.LastIndex(trimmed, "\n"); idx >= 0 {
		tail := strings.TrimSpace(trimmed[idx+1:])
		if strings.HasPrefix(tail, "{") {
			if v, err := util.ParseString(tail); err == nil {
				if o := recObj(v); o != nil {
					return o
				}
			}
		}
	}
	return nil
}

// ParseAntigravityUsageResult 解析 `agy -p /usage --output-format json` 输出。
func ParseAntigravityUsageResult(stdout string, _ float64) AntigravityUsageParse {
	trimmed := strings.TrimSpace(cupStripAnsi(stdout))
	if trimmed == "" {
		return AntigravityUsageParse{IsError: true}
	}
	root := parseAgyJSON(trimmed)
	if root == nil {
		if agyDenied(trimmed) {
			return AntigravityUsageParse{Denied: true}
		}
		if agyUnsupported(trimmed) {
			return AntigravityUsageParse{Unsupported: true}
		}
		return AntigravityUsageParse{IsError: true}
	}

	status, _ := root.Get("status").(string)
	isErr := root.Get("is_error") == true || (status != "" && !strings.EqualFold(status, "SUCCESS"))
	errText := agyCollectErrorText(root)
	if isErr {
		if agyDenied(errText) {
			return AntigravityUsageParse{Denied: true}
		}
		if agyUnsupported(errText) {
			return AntigravityUsageParse{Unsupported: true}
		}
		return AntigravityUsageParse{IsError: true}
	}

	if agyDenied(errText) {
		return AntigravityUsageParse{Denied: true}
	}

	plan := agyExtractPlan(root)
	cmdObj := recObj(root.Get("command"))
	cmdName := ""
	var windows []QuotaWindow
	if cmdObj != nil {
		cmdName, _ = cmdObj.Get("name").(string)
		if dataObj := recObj(cmdObj.Get("data")); dataObj != nil {
			if groups, ok := dataObj.Get("groups").([]any); ok {
				windows = parseAgyGroups(groups)
			}
		}
	}
	if len(windows) == 0 {
		if resp, ok := root.Get("response").(string); ok && strings.TrimSpace(resp) != "" {
			if agyUnsupported(resp) {
				return AntigravityUsageParse{Unsupported: true}
			}
			windows = parseAgyTSV(resp)
		}
	}
	if len(windows) == 0 {
		if !strings.EqualFold(cmdName, "usage") {
			return AntigravityUsageParse{Unsupported: true}
		}
		return AntigravityUsageParse{IsError: true}
	}
	return AntigravityUsageParse{Windows: windows, Plan: plan}
}

// AntigravityUsageEnv 构建 `agy -p /usage` 的环境（复用 CLI PATH，不覆盖遥测）。
func AntigravityUsageEnv(base *util.Obj) *util.Obj {
	if base == nil {
		if DefaultCliEnv != nil {
			base = DefaultCliEnv()
		} else {
			base = ProcessEnv()
		}
	}
	o := base.Clone()
	o.Set("NO_COLOR", "1")
	return o
}

// AntigravityFetcherDeps 是 AntigravityUsageFetcher 的可注入依赖。
type AntigravityFetcherDeps struct {
	Invocation CliInvocation
	ResolveBin func() (string, bool)
	Run        func(cmd string, args []string, o RunOptions) (RunResult, error)
	Env        func() *util.Obj
	TmpRoot    string
	Now        func() float64
	TimeoutMs  int
	Platform   string
}

// AntigravityUsageFetcher 通过官方 `agy -p /usage --output-format json` 拉取额度。
type AntigravityUsageFetcher struct {
	d           AntigravityFetcherDeps
	mu          sync.Mutex
	unsupported bool
}

func NewAntigravityUsageFetcher(d AntigravityFetcherDeps) *AntigravityUsageFetcher {
	return &AntigravityUsageFetcher{d: d}
}

func (f *AntigravityUsageFetcher) IsUnsupported() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unsupported
}

func (f *AntigravityUsageFetcher) Fetch() (out FetchOutcome, retErr error) {
	if f.IsUnsupported() {
		return FetchOutcome{Kind: "transient", Reason: "unsupported"}, nil
	}
	bin := resolveBinSafe(f.d.ResolveBin, DefaultAntigravityBin)
	args := append([]string(nil), AntigravityUsageArgs...)
	if f.d.Invocation != nil {
		var err error
		bin, args, err = f.d.Invocation("antigravity", bin, args)
		if err != nil {
			return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
		}
	}
	if bin == "" {
		return FetchOutcome{Kind: "transient", Reason: "not-installed"}, nil
	}
	root := f.d.TmpRoot
	if root == "" {
		root = os.TempDir()
	}
	dir, err := NodeMkdtemp(filepath.Join(root, "nomi-agy-usage-"))
	if err != nil {
		return FetchOutcome{}, util.JSError{Name: "Error", Message: nodefs.Message(err, "mkdtemp", filepath.Join(root, "nomi-agy-usage-XXXXXX"))}
	}
	var now float64
	if f.d.Now != nil {
		now = f.d.Now()
	} else {
		now = nowMs()
	}
	defer func() { _ = nodefs.RmForce(dir) }()
	defer func() {
		if r := recover(); r != nil {
			out = FetchOutcome{Kind: "transient", Reason: "spawn-failed"}
			retErr = nil
		}
	}()
	run := f.d.Run
	if run == nil {
		run = RunLimited
	}
	envFn := f.d.Env
	if envFn == nil {
		envFn = func() *util.Obj { return AntigravityUsageEnv(nil) }
	}
	to := f.d.TimeoutMs
	if to == 0 {
		to = AntigravityUsageTimeoutMs
	}
	r, err := run(bin, args, RunOptions{Cwd: dir, Env: envFn(), TimeoutMs: to, MaxBytes: StdoutLimit, Platform: f.d.Platform})
	if err != nil {
		var pf *ProcessFailure
		if errors.As(err, &pf) {
			switch pf.Kind {
			case "timeout", "output-limit", "not-installed":
				return FetchOutcome{Kind: "transient", Reason: string(pf.Kind)}, nil
			}
		}
		return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
	}
	p := ParseAntigravityUsageResult(r.Stdout, now)
	if p.Unsupported {
		f.mu.Lock()
		f.unsupported = true
		f.mu.Unlock()
		return FetchOutcome{Kind: "transient", Reason: "unsupported"}, nil
	}
	if p.Denied {
		return FetchOutcome{Kind: "auth", Reason: "denied"}, nil
	}
	if r.Code == nil || *r.Code != 0 || p.IsError {
		return FetchOutcome{Kind: "transient", Reason: "bad-output"}, nil
	}
	if len(p.Windows) == 0 {
		return FetchOutcome{Kind: "transient", Reason: "no-limits"}, nil
	}
	return FetchOutcome{
		Kind:    "ok",
		Reading: &QuotaReading{Windows: p.Windows, UpdatedAt: now, Origin: "antigravity-usage", Plan: p.Plan},
	}, nil
}
