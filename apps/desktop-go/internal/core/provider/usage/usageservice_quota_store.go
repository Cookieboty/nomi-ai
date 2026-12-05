package usage

import (
	"math"
	"os"
	"path/filepath"
	"regexp"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// OfficialAccount = officialAccount 的返回值 { dir, args }
type OfficialAccount struct {
	Dir  *string
	Args []string
}

// QuotaToolIDs：能查订阅额度的内置 agent（清单 usageQuota）
var QuotaToolIDs = builtin.Where(builtin.WithQuota)

// codexStore = type CodexStore（live：键序 ts, windows, plan?, origin；载入：ts, windows, origin, plan?）
type codexStore struct {
	Ts       float64
	Windows  []QuotaWindow
	HasPlan  bool
	Plan     string
	PlanKind JSPlanKind
	Origin   string
	loaded   bool
}

func (c *codexStore) planTruthy() bool {
	return c.HasPlan && (c.PlanKind != PlanString || c.Plan != "")
}

func (c *codexStore) toObj() *util.Obj {
	o := util.NewObj("ts", c.Ts, "windows", windowsAny(c.Windows))
	plan := func() {
		if c.HasPlan {
			setPlanKeep(o, c.Plan, c.PlanKind)
		}
	}
	if c.loaded {
		o.Set("origin", c.Origin)
		plan()
	} else {
		plan()
		o.Set("origin", c.Origin)
	}
	return o
}

// setPlanKeep：plan 键存在（含 ""）
func setPlanKeep(o *util.Obj, p string, k JSPlanKind) {
	if k == PlanString {
		o.Set("plan", p)
		return
	}
	setPlan(o, p, k)
}

var fp16Re = regexp.MustCompile(`^[0-9a-f]{16}$`)

func fpOf(v any) string {
	if s, ok := v.(string); ok && fp16Re.MatchString(s) {
		return s
	}
	return ""
}

// savedAuthModes：返回 Object.entries 顺序的 id 与结论
func savedAuthModes(v any) ([]string, map[string]AuthInfo) {
	out := map[string]AuthInfo{}
	ids := []string{}
	o, ok := v.(*util.Obj)
	if !ok {
		return ids, out
	}
	for _, id := range QuotaToolIDs {
		r, ok := o.Get(id).(*util.Obj)
		if !ok {
			continue
		}
		mode, _ := r.Get("mode").(string)
		if mode != "subscription" && mode != "api" {
			continue
		}
		info := AuthInfo{Mode: mode}
		if f := fpOf(r.Get("fp")); f != "" {
			info.FP = &f
		}
		if p, ok := r.Get("plan").(string); ok {
			v := util.UTF16Slice0(p, 64)
			info.Plan = &v
		}
		out[id] = info
		ids = append(ids, id)
	}
	return ids, out
}

// rawWindows：JSON 里的窗口数组（null 元素 = 读属性抛错）
func rawWindows(arr []any) ([]QuotaWindow, bool) {
	out := []QuotaWindow{}
	for _, x := range arr {
		if x == nil {
			return nil, false
		}
		o, ok := x.(*util.Obj)
		if !ok {
			continue
		}
		w := QuotaWindow{ID: util.JSString(o.Get("id")), UsedPercent: math.NaN()}
		if f, ok := o.Get("usedPercent").(float64); ok {
			w.UsedPercent = f
		}
		if f, ok := o.Get("resetAt").(float64); ok {
			w.ResetAt = &f
		}
		if f, ok := o.Get("windowMinutes").(float64); ok {
			w.WindowMinutes = &f
		}
		out = append(out, w)
	}
	return SanitizeWindows(out, 0), true
}

func (s *UsageService) loadQuota() {
	b, err := os.ReadFile(s.quotaPath)
	if err != nil {
		return
	}
	v, err := util.Parse(b)
	if err != nil || v == nil {
		return
	}
	o, ok := v.(*util.Obj)
	if !ok {
		o = util.NewObj()
	}
	s.codexFp = fpOf(o.Get("codexFp"))
	s.claudeFp = fpOf(o.Get("claudeFp"))
	s.codexCache.ObserveIdentity(strOrNil(s.codexFp))
	s.claudeCache.ObserveIdentity(strOrNil(s.claudeFp))
	if f, ok := o.Get("floor").(float64); ok && f > 0 {
		s.quotaFloor = f
	}
	if c, ok := o.Get("codex").(*util.Obj); ok {
		ts, tok := c.Get("ts").(float64)
		arr, aok := c.Get("windows").([]any)
		if tok && aok && ts >= s.quotaFloor {
			ws, ok := rawWindows(arr)
			if !ok {
				return
			}
			if len(ws) > 0 {
				cs := &codexStore{Ts: ts, Windows: ws, Origin: "session-log", loaded: true}
				if c.Get("origin") == "app-server" {
					cs.Origin = "app-server"
				}
				if p, ok := c.Get("plan").(string); ok {
					cs.HasPlan, cs.Plan = true, p
				}
				s.codexQuota = cs
			}
		}
	}
	claude, ok := s.savedReading(o.Get("claude"))
	if !ok {
		return
	}
	if claude != nil {
		s.claudeCache.Restore(strOrNil(s.claudeFp), claude)
	}
	grok, ok := s.savedReading(o.Get("grok"))
	if !ok {
		return
	}
	savedGrokFp := fpOf(o.Get("grokFp"))
	curGrokFp := s.currentGrokFp()
	if grok != nil && savedGrokFp != "" && (curGrokFp == "" || savedGrokFp == curGrokFp) {
		s.grokCache.Restore(&savedGrokFp, grok)
	}
	agy, ok := s.savedReading(o.Get("antigravity"))
	if !ok {
		return
	}
	if agy != nil {
		s.antigravityCache.Restore(nil, agy)
	}
	s.savedAuthIDs, s.savedAuth = savedAuthModes(o.Get("auth"))
}

// ForgetAccountQuota = forgetAccountQuota(kind)
func (s *UsageService) ForgetAccountQuota(kind string) {
	if builtin.WithQuota(kind) {
		s.auth.ForgetKnown(kind)
	}
	switch kind {
	case "claude":
		s.dropClaudeQuota()
		s.qmu.Lock()
		s.claudeFp = ""
		s.qmu.Unlock()
	case "codex":
		s.qmu.Lock()
		s.codexFp = ""
		s.qmu.Unlock()
		s.codexCache.Clear()
		s.dropCodexQuota(s.now())
	case "grok":
		s.grokCache.Clear()
	case "antigravity":
		s.antigravityCache.Clear()
	default:
		return
	}
	s.saveQuota()
	s.changed()
}

type launch struct {
	env  *util.Obj
	args []string
}

func (s *UsageService) accountEnv(kind string, prepare bool) *util.Obj {
	return s.officialAccountOf(kind, prepare).env
}

func (s *UsageService) accountLaunch(kind string) launch { return s.officialAccountOf(kind, true) }

func (s *UsageService) officialAccountOf(kind string, prepare bool) launch {
	env := s.d.Env
	if env == nil {
		env = ProcessEnv()
	}
	base := env
	if s.d.WithCliPath != nil {
		base = s.d.WithCliPath(env)
	}
	if !builtin.WithAccounts(kind) {
		return launch{env: base, args: []string{}}
	}
	var a *OfficialAccount
	if s.d.OfficialAccount != nil {
		func() {
			defer func() {
				if recover() != nil {
					a = nil
				}
			}()
			x, err := s.d.OfficialAccount(kind, prepare)
			if err == nil {
				a = x
			}
		}()
	}
	if a == nil {
		return launch{env: base, args: []string{}}
	}
	e := base
	if s.d.AccountEnv != nil {
		e = s.d.AccountEnv(kind, base, a.Dir)
	}
	args := a.Args
	if args == nil {
		args = []string{}
	}
	return launch{env: e, args: args}
}

func (s *UsageService) currentGrokFp() string {
	var key *string
	if s.d.GrokAccountKey != nil {
		func() {
			defer func() {
				if recover() != nil {
					key = nil
				}
			}()
			key = s.d.GrokAccountKey()
		}()
	}
	if !truthy(key) {
		return ""
	}
	g := "grok"
	fp, ok := Fingerprint(s.salt, []*string{&g, key})
	if !ok {
		return ""
	}
	return fp
}

// grokReading 在账号服务就绪后校验当前 Grok 账号指纹；切号自动清空，启动阶段未就绪则先保留恢复值。
func (s *UsageService) grokReading() *QuotaReading {
	if fp := s.currentGrokFp(); fp != "" {
		s.grokCache.ObserveIdentity(&fp)
	}
	return s.grokCache.Get()
}

// savedReading：(nil, true) = null；ok=false = 抛错
func (s *UsageService) savedReading(v any) (*QuotaReading, bool) {
	r, ok := v.(*util.Obj)
	if !ok {
		return nil, true
	}
	at, aok := r.Get("updatedAt").(float64)
	arr, wok := r.Get("windows").([]any)
	if !aok || !wok || at < s.quotaFloor {
		return nil, true
	}
	ws, ok := rawWindows(arr)
	if !ok {
		return nil, false
	}
	if len(ws) == 0 {
		return nil, true
	}
	out := &QuotaReading{Windows: ws, UpdatedAt: at, saved: &savedKeys{}}
	if p, ok := r.Get("plan").(string); ok {
		out.Plan, out.saved.plan = p, true
	}
	if p, ok := r.Get("origin").(string); ok {
		out.Origin, out.saved.origin = p, true
	}
	return out, true
}

func (s *UsageService) saveQuota() {
	s.quotaSaveMu.Lock()
	defer s.quotaSaveMu.Unlock()

	var known *util.Obj
	if s.auth != nil {
		known = s.auth.KnownSnapshot()
	} else {
		known = util.NewObj()
		for _, id := range s.savedAuthIDs {
			known.Set(id, s.savedAuth[id].ToObj())
		}
	}
	claudeSn := s.claudeCache.Snapshot()
	grokSn := s.grokCache.Snapshot()
	agySn := s.antigravityCache.Snapshot()

	s.qmu.Lock()
	codexQuota := s.codexQuota
	codexFp := s.codexFp
	claudeFp := s.claudeFp
	quotaFloor := s.quotaFloor
	s.qmu.Unlock()

	o := util.NewObj()
	if codexQuota != nil {
		o.Set("codex", codexQuota.toObj())
	}
	if codexFp != "" {
		o.Set("codexFp", codexFp)
	}
	if claudeFp != "" {
		o.Set("claudeFp", claudeFp)
	}
	if quotaFloor != 0 {
		o.Set("floor", quotaFloor)
	}
	if claudeSn != nil {
		o.Set("claude", claudeSn.Value.ToObj())
	}
	if known != nil && len(known.Keys()) > 0 {
		o.Set("auth", known)
	}
	if grokSn != nil {
		o.Set("grok", grokSn.Value.ToObj())
		if truthy(grokSn.Identity) {
			o.Set("grokFp", *grokSn.Identity)
		}
	}
	if agySn != nil {
		o.Set("antigravity", agySn.Value.ToObj())
	}
	if err := WritePrivateFile(s.quotaPath, util.Stringify(o)); err != nil {
		s.d.Logger.Warn("usage quota save failed", util.NewObj("e", err.Error()))
	}
}

func (s *UsageService) setCodexQuota(q *CodexRateLimits) {
	cs := &codexStore{Ts: q.Ts, Windows: q.Windows, Origin: "session-log"}
	if q.Plan != nil {
		cs.HasPlan, cs.Plan = true, *q.Plan
	}
	s.storeCodexQuota(cs)
}

func (s *UsageService) storeCodexQuota(q *codexStore) {
	s.qmu.Lock()
	if q.Ts < s.quotaFloor {
		s.qmu.Unlock()
		return
	}
	if s.codexQuota != nil && q.Ts < s.codexQuota.Ts {
		s.qmu.Unlock()
		return
	}
	s.codexQuota = q
	s.qmu.Unlock()
	s.saveQuota()
	s.changed()
}

func (s *UsageService) dropCodexQuota(floor float64) {
	s.qmu.Lock()
	s.codexQuota = nil
	s.quotaFloor = math.Max(s.quotaFloor, floor)
	s.qmu.Unlock()
	s.saveQuota()
}

func (s *UsageService) dropClaudeQuota() {
	s.claudeCache.Clear()
	_ = os.RemoveAll(filepath.Join(s.d.Root, StatuslineSnapshotFile))
}

func (s *UsageService) observeClaudeIdentity(fp *string) {
	if !truthy(fp) {
		return
	}
	s.qmu.Lock()
	prevFp := s.claudeFp
	changedFp := prevFp != *fp
	needDrop := prevFp != "" && changedFp
	if changedFp {
		s.claudeFp = *fp
	}
	s.qmu.Unlock()
	if needDrop {
		s.dropClaudeQuota()
	}
	if changedFp {
		s.saveQuota()
	}
	s.claudeCache.ObserveIdentity(fp)
}
