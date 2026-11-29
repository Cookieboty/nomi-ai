package usage

import (
	"math"
	"os"
	"strconv"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	tr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// UsageAlert = interface UsageAlert
type UsageAlert struct{ Kind, Title, Text string }

// sourceLabel：用量来源的名称（内置 agent 取注册表的完整名称；其余是只读日志的工具）
var sourceLabel = func() map[string]string {
	m := map[string]string{
		"qwen": "Qwen Code", "opencode": "OpenCode", "copilot": "GitHub Copilot CLI", "kimi": "Kimi", "aider": "Aider",
		"cline": "Cline", "continue": "Continue", "cursor": "Cursor", "other": "other",
	}
	for _, id := range builtin.Ordered {
		m[id] = builtin.FullName(id)
	}
	return m
}()

// AppName = brand.appName
var AppName = "Nomi"

type budgetAlertState struct {
	Day        string
	DayLevel   float64
	Month      string
	MonthLevel float64
}

func (b budgetAlertState) toObj() *util.Obj {
	return util.NewObj("day", b.Day, "dayLevel", b.DayLevel, "month", b.Month, "monthLevel", b.MonthLevel)
}

// UsageInput = interface UsageInput（指针 / 零值 = undefined）
type UsageInput struct {
	Ts           float64
	Dur          *float64
	Source       string
	Via          string
	Provider     string
	Model        string
	PromptTokens float64
	OutputTokens float64
	CacheRead    *float64
	CacheWrite   *float64
	CacheWrite1h *float64
	Fast         bool
	Est          bool
	Session      string
	Project      string
	Key          *string
	Rid          string
}

type taskState struct {
	last     float64
	partKeys []string
	parts    map[string]float64
	alerted  bool
}

func (s *UsageService) loadAlerts() {
	b, err := os.ReadFile(s.alertsPath)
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
	lv := func(x any) float64 {
		if f, ok := x.(float64); ok && (f == 80 || f == 100) {
			return f
		}
		return 0
	}
	st := budgetAlertState{DayLevel: lv(o.Get("dayLevel")), MonthLevel: lv(o.Get("monthLevel"))}
	st.Day, _ = o.Get("day").(string)
	st.Month, _ = o.Get("month").(string)
	s.alertState = st
}

func (s *UsageService) writeAlertsPayload(payload string) {
	if err := WritePrivateFile(s.alertsPath, payload); err != nil {
		s.d.Logger.Warn("usage alert state save failed", err.Error())
	}
}

// Record = record(i)
func (s *UsageService) Record(i UsageInput) *UsageRecord {
	if !s.snapshot().Enabled {
		return nil
	}
	or0 := func(p *float64) float64 {
		if p == nil {
			return 0
		}
		return *p
	}
	cacheRead := math.Max(0, or0(i.CacheRead))
	cacheWrite := math.Max(0, or0(i.CacheWrite))
	rec := &UsageRecord{Ts: i.Ts, Source: i.Source, Via: i.Via, Model: i.Model}
	keys := []string{"key", "ts"}
	if i.Key != nil {
		rec.Key = *i.Key
	} else {
		n := s.seq.Add(1)
		rec.Key = i.Source + ":" + i.Via + ":" + util.FormatNumber(i.Ts) + ":" + strconv.FormatInt(n, 10)
	}
	if i.Dur != nil && jsTruthyNum(*i.Dur) {
		v := *i.Dur
		rec.Dur = &v
		keys = append(keys, "dur")
	}
	keys = append(keys, "source", "via")
	if i.Provider != "" {
		p := i.Provider
		rec.Provider = &p
		keys = append(keys, "provider")
	}
	if rec.Model == "" {
		rec.Model = "unknown"
	}
	rec.Input = math.Max(0, i.PromptTokens-cacheRead-cacheWrite)
	rec.Output = math.Max(0, i.OutputTokens)
	rec.CacheRead, rec.CacheWrite = cacheRead, cacheWrite
	keys = append(keys, "model", "input", "output", "cacheRead", "cacheWrite")
	if i.Session != "" {
		v := i.Session
		rec.Session = &v
		keys = append(keys, "session")
	}
	if i.Project != "" {
		v := i.Project
		rec.Project = &v
		keys = append(keys, "project")
	}
	if i.Est {
		t := true
		rec.Est = &t
		keys = append(keys, "est")
	}
	w1h := math.Min(math.Max(0, or0(i.CacheWrite1h)), cacheWrite)
	if jsTruthyNum(w1h) {
		rec.CacheWrite1h = &w1h
		keys = append(keys, "cacheWrite1h")
	}
	if i.Fast {
		t := true
		rec.Fast = &t
		keys = append(keys, "fast")
	}
	if i.Rid != "" {
		v := i.Rid
		rec.Rid = &v
		keys = append(keys, "rid")
	}
	rec.withKeys(keys)
	if !jsTruthyNum(rec.Input) && !jsTruthyNum(rec.Output) && !jsTruthyNum(rec.CacheRead) && !jsTruthyNum(rec.CacheWrite) {
		return nil
	}
	if !s.Ledger.Upsert(rec) {
		return nil
	}
	s.afterRecord(rec)
	return rec
}

// RouteBegin = routeBegin(source)（任意 goroutine）
func (s *UsageService) RouteBegin(source string) {
	s.rmu.Lock()
	s.routeInflight[source]++
	s.rmu.Unlock()
}

// RouteEndInput = routeEnd 的 r
type RouteEndInput struct {
	StartedAt float64
	Provider  string
	Model     string
	Usage     *SniffedUsage
}

// RouteEnd = routeEnd(source, r)
func (s *UsageService) RouteEnd(source string, r RouteEndInput) {
	s.rmu.Lock()
	n, ok := s.routeInflight[source]
	if !ok {
		n = 1
	}
	s.routeInflight[source] = math.Max(0, n-1)
	s.rmu.Unlock()
	if r.Usage == nil {
		return
	}
	u := r.Usage
	dur := math.Max(0, s.now()-r.StartedAt)
	in := UsageInput{Ts: r.StartedAt, Dur: &dur, Source: source, Via: "route", Provider: r.Provider, Model: r.Model,
		PromptTokens: u.Input + u.CacheRead + u.CacheWrite, OutputTokens: u.Output}
	if truthy(u.Model) {
		in.Model = *u.Model
	}
	cr, cw := u.CacheRead, u.CacheWrite
	in.CacheRead, in.CacheWrite = &cr, &cw
	if truthy(u.ID) {
		id := *u.ID
		key := "route:" + source + ":" + id
		if source == "claude" && len(id) >= 4 && id[:4] == "msg_" {
			key = "claude:" + id
		}
		in.Key, in.Rid = &key, id
	}
	if u.CacheWrite1h != nil && jsTruthyNum(*u.CacheWrite1h) {
		v := *u.CacheWrite1h
		in.CacheWrite1h = &v
	}
	if u.Fast != nil && *u.Fast {
		in.Fast = true
	}
	s.Record(in)
}

// OnRecord = onRecord(fn)
func (s *UsageService) OnRecord(fn func(*UsageRecord)) func() {
	p := &fn
	s.lmu.Lock()
	s.listeners = append(s.listeners, p)
	s.lmu.Unlock()
	return func() {
		s.lmu.Lock()
		defer s.lmu.Unlock()
		for i, l := range s.listeners {
			if l == p {
				s.listeners = append(s.listeners[:i:i], s.listeners[i+1:]...)
				return
			}
		}
	}
}

func (s *UsageService) afterRecord(rec *UsageRecord) {
	s.lmu.Lock()
	fns := append([]*func(*UsageRecord){}, s.listeners...)
	s.lmu.Unlock()
	for _, fn := range fns {
		func() {
			defer func() {
				if e := recover(); e != nil {
					s.d.Logger.Warn("usage listener failed", util.JSString(e))
				}
			}()
			(*fn)(rec)
		}()
	}
	s.trackTask(rec)
	s.scheduleCheck()
	s.changed()
}

// ObserveClaudeConfigDir is called after CLI initialization.
// Keep old roots too: changing launchers must not erase previously collected local usage.
func (s *UsageService) ObserveClaudeConfigDir(dir string) {
	added, err := s.logRoots.addClaude(dir)
	if err != nil {
		s.d.Logger.Warn("usage log root save failed", err.Error())
	}
	if added {
		_, _ = s.Scan()
	}
}

// ClaudeConfigDirs returns all remembered Claude Code configuration roots.
func (s *UsageService) ClaudeConfigDirs() []string {
	if s == nil || s.logRoots == nil {
		return nil
	}
	return s.logRoots.claudeDirs()
}

// Scan = scan()
func (s *UsageService) Scan() (res ScanResult, err error) {
	st := s.snapshot()
	if !st.Enabled || !st.ReadToolLogs {
		return ScanResult{}, nil
	}
	s.scanMu.Lock()
	if s.scanning {
		s.scanMu.Unlock()
		return ScanResult{}, nil
	}
	s.scanning = true
	s.scanMu.Unlock()
	defer func() {
		s.scanMu.Lock()
		s.scanning = false
		s.scanMu.Unlock()
	}()
	defer func() {
		if e := recover(); e != nil {
			t, ok := e.(util.JSError)
			if !ok {
				panic(e)
			}
			s.d.Logger.Warn("usage scan failed", t.Name+": "+t.Message)
			res, err = ScanResult{}, nil
		}
	}()
	s.whenReady()
	before := s.Ledger.Size()
	r := s.scanner.Scan()
	s.scanMu.Lock()
	s.lastScanAt = s.now()
	s.scanMu.Unlock()
	if r.Added != 0 || s.Ledger.Size() != before {
		s.changed()
	}
	return r, nil
}

func (s *UsageService) scheduleCheck() {
	if s.scanMs() <= 0 {
		return
	}
	s.timerMu.Lock()
	if s.stopped || s.checkTimer != nil {
		s.timerMu.Unlock()
		return
	}
	var t *time.Timer
	t = time.AfterFunc(3*time.Second, func() {
		s.timerMu.Lock()
		if s.checkTimer != t || s.stopped {
			s.timerMu.Unlock()
			return
		}
		s.checkTimer = nil
		s.timerMu.Unlock()
		s.CheckBudgets()
	})
	s.checkTimer = t
	s.timerMu.Unlock()
}

func rateOf(st UsageSettings) float64 {
	if st.Currency == "CNY" {
		return st.CnyPerUsd
	}
	return 1
}

func moneyOf(st UsageSettings, usd float64) string {
	return FormatMoney(usd, st.Currency, st.CnyPerUsd)
}

func (s *UsageService) alert(a UsageAlert) bool { return s.d.Alert != nil && s.d.Alert(a) }

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// CheckBudgets = checkBudgets()
func (s *UsageService) CheckBudgets() {
	st := s.snapshot()
	if !st.Enabled || (!(st.DailyBudget > 0) && !(st.MonthlyBudget > 0)) {
		return
	}
	if !s.Ledger.IsLoaded() {
		return
	}
	now := s.now()
	d := time.UnixMilli(int64(now)).Local()
	dayKey := DateKey(now)
	monthKey := strconv.Itoa(d.Year()) + "-" + pad2(int(d.Month()))
	s.tmu.Lock()
	if s.alertState.Day != dayKey {
		s.alertState.Day, s.alertState.DayLevel = dayKey, 0
	}
	if s.alertState.Month != monthKey {
		s.alertState.Month, s.alertState.MonthLevel = monthKey, 0
	}
	curDayLevel := s.alertState.DayLevel
	curMonthLevel := s.alertState.MonthLevel
	s.tmu.Unlock()
	todayStart := StartOfDay(now)
	monthStart := float64(time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.Local).UnixMilli())
	priceOf := s.priceOf()
	rows := s.Ledger.Rows(math.Min(todayStart, monthStart), now+1, math.Inf(1), priceOf)
	var dayAcc, monthAcc exactSum
	unpriced := false
	for _, w := range rows {
		if !w.addCost(&monthAcc, priceOf) {
			unpriced = true
			continue
		}
		if w.ts() >= todayStart {
			w.addCost(&dayAcc, priceOf)
		}
	}
	day, month := dayAcc.value(), monthAcc.value()
	k := rateOf(st)
	level := func(cost, budget float64) float64 {
		if !(budget > 0) {
			return 0
		}
		ratio := float64(cost*k) / budget
		if ratio >= 1 {
			return 100
		}
		if ratio >= 0.8 {
			return 80
		}
		return 0
	}
	dl := level(day, st.DailyBudget)
	ml := level(month, st.MonthlyBudget)
	type fireT struct {
		scope string
		level float64
		text  string
	}
	fire := []fireT{}
	text := func(period string, cost, budget, lv float64) string {
		key := "electron.common.spending-has-reached-80-of-the-budget"
		if lv == 100 {
			key = "electron.common.spending-has-exceeded-the-budget"
		}
		return tr.T(key, period, moneyOf(st, cost), FormatAmount(budget, st.Currency))
	}
	if dl > curDayLevel && dl > 0 {
		fire = append(fire, fireT{"day", dl, text(tr.T("electron.common.today-s"), day, st.DailyBudget, dl)})
	}
	if ml > curMonthLevel && ml > 0 {
		fire = append(fire, fireT{"month", ml, text(tr.T("electron.common.this-month-s"), month, st.MonthlyBudget, ml)})
	}
	if len(fire) == 0 {
		return
	}
	top := 80.0
	body := ""
	for i, f := range fire {
		if f.level == 100 {
			top = 100
		}
		if i > 0 {
			body += " "
		}
		body += f.text
	}
	if unpriced {
		body += tr.T("electron.common.unpriced-models-are-not-counted")
	}
	kind := "budget-80"
	if top == 100 {
		kind = "budget-100"
	}
	if !s.alert(UsageAlert{Kind: kind, Title: tr.T("electron.common.usage-budget-alert"), Text: body}) {
		return
	}
	levels := []any{}
	s.tmu.Lock()
	for _, f := range fire {
		if f.scope == "day" && f.level > s.alertState.DayLevel {
			s.alertState.DayLevel = f.level
		} else if f.scope == "month" && f.level > s.alertState.MonthLevel {
			s.alertState.MonthLevel = f.level
		}
		levels = append(levels, f.scope+":"+util.FormatNumber(f.level))
	}
	payload := util.Stringify(s.alertState.toObj())
	s.tmu.Unlock()
	s.writeAlertsPayload(payload)
	s.d.Logger.Info("usage budget alert", util.NewObj("levels", levels))
}

func (s *UsageService) trackTask(rec *UsageRecord) {
	st := s.snapshot()
	if !st.Enabled || !(st.TaskAlert > 0) || rec.Key == "" {
		return
	}
	now := s.now()
	if rec.Ts < now-taskFreshMs {
		return
	}
	cost := RecordCostOf(rec, s.priceOf())
	if cost == nil {
		return
	}
	key := rec.Source + ":" + rec.Via
	if truthy(rec.Session) {
		key = rec.Source + ":" + *rec.Session
	}
	s.tmu.Lock()
	t := s.tasks[key]
	if t == nil || rec.Ts-t.last > taskGapMs {
		if t == nil {
			s.taskOrder = append(s.taskOrder, key)
		}
		t = &taskState{last: rec.Ts, parts: map[string]float64{}}
		s.tasks[key] = t
	}
	t.last = math.Max(t.last, rec.Ts)
	if _, ok := t.parts[rec.Key]; !ok {
		t.partKeys = append(t.partKeys, rec.Key)
	}
	t.parts[rec.Key] = *cost
	keep := []string{}
	for _, k := range s.taskOrder {
		if now-s.tasks[k].last > 2*taskGapMs {
			delete(s.tasks, k)
		} else {
			keep = append(keep, k)
		}
	}
	s.taskOrder = keep
	if t.alerted {
		s.tmu.Unlock()
		return
	}
	total := 0.0
	for _, k := range t.partKeys {
		total += t.parts[k]
	}
	if float64(total*rateOf(st)) < st.TaskAlert {
		s.tmu.Unlock()
		return
	}
	t.alerted = true
	s.tmu.Unlock()

	label, ok := sourceLabel[rec.Source]
	if rec.Source == "nomi" {
		label, ok = AppName, true
	}
	if !ok {
		label = rec.Source
	}
	who := label
	if truthy(rec.Project) {
		who = label + "（" + *rec.Project + "）"
	}
	if !s.alert(UsageAlert{Kind: "task", Title: tr.T("electron.common.a-single-task-is-costing-a-lot"),
		Text: tr.T("electron.common.this-task-has-already-cost-about-alert-line", who, moneyOf(st, total), FormatAmount(st.TaskAlert, st.Currency))}) {
		s.tmu.Lock()
		if s.tasks[key] == t {
			t.alerted = false
		}
		s.tmu.Unlock()
	}
}
