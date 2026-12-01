package usage

import (
	"math"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ToolRefresh：nil = undefined
type ToolRefresh struct {
	State      string
	Reason     string
	RetryInSec float64
	Stale      bool
}

func (t ToolRefresh) ToObj() *util.Obj {
	o := util.NewObj("state", t.State)
	switch t.State {
	case "throttled":
		o.Set("retryInSec", t.RetryInSec)
	case "transient":
		o.Set("reason", t.Reason).Set("stale", t.Stale)
	case "auth", "skipped":
		o.Set("reason", t.Reason)
	}
	return o
}

type toolResult struct {
	id string
	r  *ToolRefresh
}

// QuotaRefreshReport = interface QuotaRefreshReport
type QuotaRefreshReport struct {
	Entries []QuotaEntry
	Tools   []toolResult
}

func (r QuotaRefreshReport) ToObj() *util.Obj {
	es := make([]any, len(r.Entries))
	for i, e := range r.Entries {
		es[i] = e.ToObj()
	}
	t := util.NewObj()
	for _, x := range r.Tools {
		t.Set(x.id, x.r.ToObj())
	}
	return util.NewObj("entries", es, "tools", t)
}

type inflightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

// Quota = quota()
func (s *UsageService) Quota() []QuotaEntry {
	return s.QuotaSources.Collect(s.now(), []QuotaPlaceholder{{ID: "claude", Label: "Claude Code"}, {ID: "codex", Label: "Codex"},
		{ID: "dsh", Label: "dsh"}, {ID: "grok", Label: "Grok"}, {ID: "antigravity", Label: "Antigravity CLI"}, {ID: "nomi", Label: AppName}})
}

// QuotaView = quotaView()
func (s *UsageService) QuotaView() ([]QuotaEntry, error) {
	return s.quotaEntries(), nil
}

// QuotaViewed = quotaViewed()
func (s *UsageService) QuotaViewed() ([]QuotaEntry, error) {
	s.qmu.Lock()
	s.lastQuotaView = s.now()
	s.qmu.Unlock()
	return s.QuotaView()
}

// AutoRefreshQuota = autoRefreshQuota()
func (s *UsageService) AutoRefreshQuota() (struct{}, error) {
	st := s.snapshot()
	if !(st.Enabled && st.ActiveQuotaRefresh) {
		return struct{}{}, nil
	}
	s.whenReady()
	now := s.now()
	s.qmu.Lock()
	lastView := s.lastQuotaView
	s.qmu.Unlock()
	if now-lastView > quotaViewWindowMs {
		return struct{}{}, nil
	}
	due := []string{}
	for _, tool := range QuotaToolIDs {
		s.qmu.Lock()
		at, ok := s.quotaAutoAt[tool]
		s.qmu.Unlock()
		if ok && now-at < QuotaAutoMs {
			continue
		}
		last, ok := s.Ledger.LastTs(tool)
		if !ok || now-last > quotaAutoActiveMs {
			continue
		}
		if s.auth.DetectPassive(tool).Mode == "subscription" {
			due = append(due, tool)
		}
	}
	if len(due) == 0 {
		return struct{}{}, nil
	}
	s.qmu.Lock()
	for _, t := range due {
		s.quotaAutoAt[t] = now
	}
	s.qmu.Unlock()
	var wg sync.WaitGroup
	for _, t := range due {
		wg.Add(1)
		go func(tool string) {
			defer wg.Done()
			_, _ = s.runToolRefresh(tool)
		}(t)
	}
	wg.Wait()
	s.changed()
	return struct{}{}, nil
}

func (s *UsageService) quotaEntries() []QuotaEntry {
	modes := map[string]string{}
	for _, id := range []string{"claude", "codex", "dsh", "grok", "antigravity", "nomi"} {
		info := s.auth.DetectPassive(id)
		modes[id] = info.Mode
		if id == "claude" && info.SignedOut {
			s.qmu.Lock()
			hasFp := s.claudeFp != ""
			s.qmu.Unlock()
			if hasFp || s.claudeCache.Get() != nil || ReadStatuslineSnapshot(s.d.Root) != nil {
				s.applySignedOut("claude")
			}
			continue
		}
		if id == "claude" {
			s.observeClaudeIdentity(info.FP)
		}
	}
	det := map[string]bool{}
	for _, d := range s.scanner.Detected() {
		det[d] = true
	}
	return ApplyAuthModes(s.Quota(), modes, det)
}

func runSingleflight[T any](mu *sync.Mutex, get func() *inflightCall[T], set func(*inflightCall[T]), fn func() (T, error)) (T, error) {
	mu.Lock()
	if hit := get(); hit != nil {
		mu.Unlock()
		<-hit.done
		return hit.val, hit.err
	}
	call := &inflightCall[T]{done: make(chan struct{})}
	set(call)
	mu.Unlock()

	defer func() {
		mu.Lock()
		if get() == call {
			set(nil)
		}
		mu.Unlock()
		close(call.done)
	}()

	call.val, call.err = fn()
	return call.val, call.err
}

// RefreshQuota = refreshQuota(tool?)；tool "" = 全部
func (s *UsageService) RefreshQuota(tool string) (QuotaRefreshReport, error) {
	if tool != "" {
		return runSingleflight(&s.dedupeMu, func() *inflightCall[QuotaRefreshReport] { return s.toolRefreshing[tool] },
			func(p *inflightCall[QuotaRefreshReport]) {
				if p == nil {
					delete(s.toolRefreshing, tool)
				} else {
					s.toolRefreshing[tool] = p
				}
			}, func() (QuotaRefreshReport, error) { return s.doRefreshTool(tool) })
	}
	return runSingleflight(&s.dedupeMu, func() *inflightCall[QuotaRefreshReport] { return s.refreshing },
		func(p *inflightCall[QuotaRefreshReport]) { s.refreshing = p }, s.doRefreshQuota)
}

func (s *UsageService) doRefreshTool(tool string) (QuotaRefreshReport, error) {
	res, err := s.runToolRefresh(tool)
	if err != nil {
		return QuotaRefreshReport{}, err
	}
	s.changed()
	entries, err := s.QuotaView()
	if err != nil {
		return QuotaRefreshReport{}, err
	}
	rep := QuotaRefreshReport{Entries: entries}
	if res != nil {
		rep.Tools = []toolResult{{tool, res}}
	}
	return rep, nil
}

func (s *UsageService) fresh(r *QuotaReading) bool {
	if r == nil {
		return false
	}
	now := s.now()
	if now-r.UpdatedAt > QuotaFreshMs {
		return false
	}
	for _, w := range SanitizeWindows(r.Windows, now) {
		if w.Expired != nil && *w.Expired {
			return false
		}
	}
	return true
}

func (s *UsageService) mapRefresh(r RefreshResult, cache *IdentityQuotaCache) *ToolRefresh {
	switch r.State {
	case "ok":
		return &ToolRefresh{State: "ok"}
	case "throttled":
		return &ToolRefresh{State: "throttled", RetryInSec: math.Max(1, math.Ceil(cache.RetryInMs()/1000))}
	case "superseded":
		return &ToolRefresh{State: "transient", Reason: "superseded", Stale: false}
	case "transient":
		return &ToolRefresh{State: "transient", Reason: r.Reason, Stale: r.Stale}
	}
	return &ToolRefresh{State: "auth", Reason: r.Reason}
}

func (s *UsageService) doRefreshQuota() (QuotaRefreshReport, error) {
	results := make([]*ToolRefresh, len(QuotaToolIDs))
	errs := make([]error, len(QuotaToolIDs))
	var wg sync.WaitGroup
	for i, id := range QuotaToolIDs {
		wg.Add(1)
		go func(idx int, tool string) {
			defer wg.Done()
			results[idx], errs[idx] = s.runToolRefresh(tool)
		}(i, id)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return QuotaRefreshReport{}, err
		}
	}
	tools := []toolResult{}
	for i, id := range QuotaToolIDs {
		if results[i] != nil {
			tools = append(tools, toolResult{id, results[i]})
		}
	}
	s.changed()
	entries, err := s.QuotaView()
	if err != nil {
		return QuotaRefreshReport{}, err
	}
	return QuotaRefreshReport{Entries: entries, Tools: tools}, nil
}

func (s *UsageService) runToolRefresh(tool string) (*ToolRefresh, error) {
	return runSingleflight(&s.dedupeMu, func() *inflightCall[*ToolRefresh] { return s.toolCore[tool] },
		func(p *inflightCall[*ToolRefresh]) {
			if p == nil {
				delete(s.toolCore, tool)
			} else {
				s.toolCore[tool] = p
			}
		}, func() (*ToolRefresh, error) { return s.coreToolRefresh(tool), nil })
}

func (s *UsageService) coreToolRefresh(tool string) *ToolRefresh {
	_, _ = s.scanForRefresh()
	st := s.snapshot()
	active := st.Enabled && st.ActiveQuotaRefresh
	if active {
		s.auth.Invalidate(tool)
	}
	switch tool {
	case "claude":
		return s.refreshClaude(active)
	case "codex":
		return s.refreshCodex(active)
	case "antigravity":
		return s.refreshAntigravity(active)
	}
	return s.refreshGrok(active)
}

func (s *UsageService) scanForRefresh() (struct{}, error) {
	st := s.snapshot()
	if !(st.Enabled && st.ReadToolLogs) {
		return struct{}{}, nil
	}
	return runSingleflight(&s.dedupeMu, func() *inflightCall[struct{}] { return s.scanShared },
		func(p *inflightCall[struct{}]) { s.scanShared = p },
		func() (struct{}, error) { _, _ = s.Scan(); return struct{}{}, nil })
}

func (s *UsageService) applySignedOut(tool string) *ToolRefresh {
	switch tool {
	case "claude":
		s.dropClaudeQuota()
		s.qmu.Lock()
		hadFp := s.claudeFp != ""
		s.claudeFp = ""
		s.qmu.Unlock()
		if hadFp {
			s.saveQuota()
		}
	case "antigravity":
		s.antigravityCache.Clear()
		s.saveQuota()
	default:
		s.qmu.Lock()
		s.codexFp = ""
		s.qmu.Unlock()
		s.codexCache.Clear()
		s.dropCodexQuota(s.now())
	}
	return &ToolRefresh{State: "auth", Reason: "not-signed-in"}
}

func (s *UsageService) inactiveRefresh(tool, mode string) *ToolRefresh {
	if mode == "api" {
		return &ToolRefresh{State: "skipped", Reason: "not-subscription"}
	}
	if mode == "subscription" {
		return &ToolRefresh{State: "skipped", Reason: "disabled"}
	}
	for _, d := range s.scanner.Detected() {
		if d == tool {
			return &ToolRefresh{State: "skipped", Reason: "disabled"}
		}
	}
	return nil
}

func (s *UsageService) detectFull(id string) *AuthInfo {
	v, err := s.auth.DetectFull(id)
	if err != nil {
		return nil
	}
	return &v
}

func (s *UsageService) refreshClaude(active bool) *ToolRefresh {
	if !active {
		cl := s.auth.DetectPassive("claude")
		s.observeClaudeIdentity(cl.FP)
		return s.inactiveRefresh("claude", cl.Mode)
	}
	cl := s.detectFull("claude")
	if cl != nil && cl.SignedOut {
		return s.applySignedOut("claude")
	}
	if cl != nil {
		s.observeClaudeIdentity(cl.FP)
	}
	if cl != nil && cl.Mode == "subscription" {
		if s.fresh(ReadStatuslineSnapshot(s.d.Root)) || s.fresh(s.claudeCache.Get()) {
			return &ToolRefresh{State: "fresh-local"}
		}
		s.qmu.Lock()
		epoch := s.quotaEpoch
		s.qmu.Unlock()
		plan := "" // fetch(plan) 只看真值：nil / "" 同为无
		if cl.Plan != nil {
			plan = *cl.Plan
		}
		r, _ := s.claudeCache.Refresh(cl.FP, func() (FetchOutcome, error) { return s.claudeFetcher.Fetch(plan) })
		s.qmu.Lock()
		curEpoch := s.quotaEpoch
		s.qmu.Unlock()
		if r.State == "auth" && epoch == curEpoch {
			s.dropClaudeQuota()
		}
		return s.mapRefresh(r, s.claudeCache)
	} else if cl != nil {
		return &ToolRefresh{State: "skipped", Reason: "not-subscription"}
	}
	return nil
}

func (s *UsageService) refreshCodex(active bool) *ToolRefresh {
	if !active {
		return s.inactiveRefresh("codex", s.auth.DetectPassive("codex").Mode)
	}
	cx := s.detectFull("codex")
	if cx != nil && cx.SignedOut {
		return s.applySignedOut("codex")
	}
	if cx != nil && cx.Mode == "subscription" {
		s.qmu.Lock()
		c := s.codexQuota
		epoch := s.quotaEpoch
		s.qmu.Unlock()
		if c != nil && s.fresh(&QuotaReading{Windows: c.Windows, UpdatedAt: c.Ts}) {
			return &ToolRefresh{State: "fresh-local"}
		}
		r, _ := s.codexCache.Refresh(nil, s.codexReader.Fetch)
		s.qmu.Lock()
		curEpoch := s.quotaEpoch
		s.qmu.Unlock()
		if r.State == "superseded" || epoch != curEpoch {
			return s.mapRefresh(RefreshResult{State: "superseded"}, s.codexCache)
		}
		if r.State == "auth" {
			s.qmu.Lock()
			s.codexFp = ""
			s.qmu.Unlock()
			s.codexCache.Clear()
			s.dropCodexQuota(s.now())
		} else if r.State == "ok" {
			fp := s.codexCache.CurrentIdentity()
			v := s.codexCache.Get()
			s.qmu.Lock()
			needDrop := s.codexFp != "" && truthy(fp) && s.codexFp != *fp
			if needDrop {
				s.codexFp = ""
			}
			s.qmu.Unlock()
			if needDrop {
				f := s.now()
				if v != nil {
					f = v.UpdatedAt
				}
				s.dropCodexQuota(f)
			}
			s.qmu.Lock()
			if truthy(fp) {
				s.codexFp = *fp
			}
			if v != nil {
				s.codexQuota = nil
			}
			s.qmu.Unlock()
			if v != nil {
				cs := &codexStore{Ts: v.UpdatedAt, Windows: v.Windows, Origin: "app-server"}
				if v.PlanKind != PlanString || v.Plan != "" {
					cs.HasPlan, cs.Plan, cs.PlanKind = true, v.Plan, v.PlanKind
				}
				s.storeCodexQuota(cs)
			}
		}
		return s.mapRefresh(r, s.codexCache)
	} else if cx != nil {
		return &ToolRefresh{State: "skipped", Reason: "not-subscription"}
	}
	return nil
}

func (s *UsageService) refreshGrok(active bool) *ToolRefresh {
	if !active {
		return s.inactiveRefresh("grok", s.auth.DetectPassive("grok").Mode)
	}
	gx := s.detectFull("grok")
	if gx != nil && gx.Mode == "subscription" {
		if s.fresh(s.grokCache.Get()) {
			return &ToolRefresh{State: "fresh-local"}
		}
		r, _ := s.grokCache.Refresh(strOrNil(s.currentGrokFp()), s.grokFetcher.Fetch)
		return s.mapRefresh(r, s.grokCache)
	} else if gx != nil {
		return &ToolRefresh{State: "skipped", Reason: "not-subscription"}
	}
	return nil
}

func (s *UsageService) refreshAntigravity(active bool) *ToolRefresh {
	if !active {
		return s.inactiveRefresh("antigravity", s.auth.DetectPassive("antigravity").Mode)
	}
	home := Homedir()
	if s.d.Home != nil && *s.d.Home != "" {
		home = *s.d.Home
	}
	env := s.d.Env
	if env == nil {
		env = ProcessEnv()
	}
	if AntigravityAuthFromConfig(home, env) == AuthAPI {
		return &ToolRefresh{State: "skipped", Reason: "not-subscription"}
	}
	if s.fresh(s.antigravityCache.Get()) {
		return &ToolRefresh{State: "fresh-local"}
	}
	r, _ := s.antigravityCache.Refresh(nil, s.antigravityFetcher.Fetch)
	if r.State == "auth" {
		s.antigravityCache.Clear()
		s.auth.ForgetKnown("antigravity")
		s.saveQuota()
		return &ToolRefresh{State: "auth", Reason: "not-signed-in"}
	}
	if r.State == "ok" {
		s.auth.Invalidate("antigravity")
	}
	return s.mapRefresh(r, s.antigravityCache)
}

func (s *UsageService) hookDeps() HookDeps {
	home := ""
	if s.d.Home != nil {
		home = *s.d.Home
	}
	return HookDeps{Root: s.d.Root, Home: home, Env: s.d.Env, Platform: s.d.Platform}
}

// QuotaHookStatus = quotaHookStatus()
func (s *UsageService) QuotaHookStatus() HookStatus { return HookStatusOf(s.hookDeps()) }

// SetQuotaHook = setQuotaHook(enabled)
func (s *UsageService) SetQuotaHook(enabled bool) (HookStatus, error) {
	var st HookStatus
	var err error
	if enabled {
		st, err = EnableHook(s.hookDeps())
	} else {
		st, err = DisableHook(s.hookDeps())
	}
	if err != nil {
		return st, err
	}
	s.auth.Invalidate("")
	s.changed()
	return st, nil
}
