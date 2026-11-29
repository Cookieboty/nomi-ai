package usage

import (
	"math"
	"os"
	"path/filepath"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// UsageSettings = interface UsageSettings
type UsageSettings struct {
	Enabled            bool
	ReadToolLogs       bool
	ActiveQuotaRefresh bool
	Retention          Retention
	Currency           Currency
	CnyPerUsd          float64
	CustomPrices       []PriceEntry
	ClearedAt          float64
	DailyBudget        float64
	MonthlyBudget      float64
	TaskAlert          float64
	ModelsSyncAuto     bool
}

// MODELS_SYNC_INTERVAL_MS
const ModelsSyncIntervalMs = 12 * 60 * 60_000

func DefaultUsageSettings() UsageSettings {
	return UsageSettings{Enabled: true, ReadToolLogs: true, ActiveQuotaRefresh: true, Retention: "1y", Currency: "USD",
		CnyPerUsd: DefaultCnyPerUsd, CustomPrices: []PriceEntry{}, ModelsSyncAuto: true}
}

func customPriceObj(e PriceEntry) *util.Obj {
	o := util.NewObj("model", e.Model, "input", e.Input, "output", e.Output)
	if e.CacheRead != nil {
		o.Set("cacheRead", *e.CacheRead)
	}
	if e.CacheWrite != nil {
		o.Set("cacheWrite", *e.CacheWrite)
	}
	if e.CacheWrite1h != nil {
		o.Set("cacheWrite1h", *e.CacheWrite1h)
	}
	return o
}

// ToObj：sanitizeUsageSettings 字面量键序
func (s UsageSettings) ToObj() *util.Obj {
	cp := make([]any, len(s.CustomPrices))
	for i, e := range s.CustomPrices {
		cp[i] = customPriceObj(e)
	}
	return util.NewObj("enabled", s.Enabled, "readToolLogs", s.ReadToolLogs, "activeQuotaRefresh", s.ActiveQuotaRefresh,
		"retention", string(s.Retention), "currency", string(s.Currency), "cnyPerUsd", s.CnyPerUsd, "customPrices", cp,
		"clearedAt", s.ClearedAt, "dailyBudget", s.DailyBudget, "monthlyBudget", s.MonthlyBudget,
		"taskAlert", s.TaskAlert, "modelsSyncAuto", s.ModelsSyncAuto)
}

func (s UsageSettings) MarshalJSON() ([]byte, error) { return []byte(util.Stringify(s.ToObj())), nil }

// SanitizeUsageSettings = sanitizeUsageSettings(raw, base)
func SanitizeUsageSettings(raw any, base UsageSettings) UsageSettings {
	o, ok := raw.(*util.Obj)
	if !ok {
		o = util.NewObj()
	}
	b := func(k string, d bool) bool {
		if v, ok := o.Get(k).(bool); ok {
			return v
		}
		return d
	}
	out := base
	out.Enabled = b("enabled", base.Enabled)
	out.ReadToolLogs = b("readToolLogs", base.ReadToolLogs)
	out.ActiveQuotaRefresh = b("activeQuotaRefresh", base.ActiveQuotaRefresh)
	if r, ok := o.Get("retention").(string); ok && (r == "90d" || r == "1y" || r == "forever") {
		out.Retention = Retention(r)
	}
	if c, ok := o.Get("currency").(string); ok && (c == "CNY" || c == "USD") {
		out.Currency = Currency(c)
	}
	if v, ok := o.Get("cnyPerUsd").(float64); ok && v > 0 && v < 1000 {
		out.CnyPerUsd = v
	}
	if o.Has("customPrices") {
		out.CustomPrices = SanitizeCustomPrices(o.Get("customPrices"))
	}
	if v, ok := o.Get("clearedAt").(float64); ok && v >= 0 {
		out.ClearedAt = v
	}
	out.DailyBudget = amountOf(o.Get("dailyBudget"), base.DailyBudget)
	out.MonthlyBudget = amountOf(o.Get("monthlyBudget"), base.MonthlyBudget)
	out.TaskAlert = amountOf(o.Get("taskAlert"), base.TaskAlert)
	out.ModelsSyncAuto = b("modelsSyncAuto", base.ModelsSyncAuto)
	return out
}

// round2 = Math.round(v * 100) / 100（乘积显式取整，避免 FMA）
func round2(v float64) float64 { return jsRound(float64(v*100)) / 100 }

func amountOf(v any, d float64) float64 {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1e7 {
		return d
	}
	return round2(f)
}

// snapshot：任意 goroutine 读设置
func (s *UsageService) snapshot() UsageSettings {
	s.smu.RLock()
	defer s.smu.RUnlock()
	return s.settings
}

func (s *UsageService) setSettingsLocked(v UsageSettings, bumpPrices bool) {
	s.smu.Lock()
	s.settings = v
	if bumpPrices {
		s.pricesGen++
	}
	s.smu.Unlock()
}

func (s *UsageService) load() {
	b, err := os.ReadFile(s.settingsPath)
	var v any
	if err == nil {
		v, err = util.Parse(b)
	}
	if err != nil {
		v = util.NewObj()
	}
	s.setSettingsLocked(SanitizeUsageSettings(v, DefaultUsageSettings()), true)
}

func (s *UsageService) save() error {
	return WritePrivateFile(s.settingsPath, util.StringifyIndent(s.snapshot().ToObj(), "  "))
}

// GetSettings = getSettings()（任意 goroutine）
func (s *UsageService) GetSettings() UsageSettings { return s.snapshot() }

// Enabled = getSettings().enabled（任意 goroutine）
func (s *UsageService) Enabled() bool { return s.snapshot().Enabled }

// SetSettings = setSettings(patch)
func (s *UsageService) SetSettings(patch *util.Obj) (UsageSettings, error) {
	if patch == nil {
		patch = util.NewObj()
	}
	s.settingsOpMu.Lock()
	prev := s.snapshot()
	merged := prev.ToObj()
	for _, k := range patch.Keys() {
		merged.Set(k, patch.Get(k))
	}
	merged.Set("clearedAt", prev.ClearedAt)
	next := SanitizeUsageSettings(merged, prev)
	if next.Currency != prev.Currency {
		k := 1 / prev.CnyPerUsd
		if next.Currency == "CNY" {
			k = next.CnyPerUsd
		}
		conv := func(key string, pv, nv float64) float64 {
			if !patch.Has(key) {
				return jsRound(float64(float64(pv*k)*100)) / 100
			}
			return nv
		}
		next.DailyBudget = conv("dailyBudget", prev.DailyBudget, next.DailyBudget)
		next.MonthlyBudget = conv("monthlyBudget", prev.MonthlyBudget, next.MonthlyBudget)
		next.TaskAlert = conv("taskAlert", prev.TaskAlert, next.TaskAlert)
	}
	s.setSettingsLocked(next, true)

	s.tmu.Lock()
	if next.DailyBudget != prev.DailyBudget {
		s.alertState.DayLevel = 0
	}
	if next.MonthlyBudget != prev.MonthlyBudget {
		s.alertState.MonthLevel = 0
	}
	if next.TaskAlert != prev.TaskAlert {
		s.tasks = map[string]*taskState{}
		s.taskOrder = nil
	}
	alertsPayload := util.Stringify(s.alertState.toObj())
	s.tmu.Unlock()

	s.writeAlertsPayload(alertsPayload)
	if err := WritePrivateFile(s.settingsPath, util.StringifyIndent(next.ToObj(), "  ")); err != nil {
		s.settingsOpMu.Unlock()
		return next, err
	}
	s.settingsOpMu.Unlock()

	if next.Retention != prev.Retention {
		s.Ledger.Prune(next.Retention)
	}
	if !next.Enabled {
		s.stopTimers()
		s.stopBudgetTimer()
	} else {
		s.startBudgetTimer()
		if next.ReadToolLogs {
			s.Start()
		} else {
			s.stopTimers()
		}
	}
	s.scheduleCheck()
	s.changed()
	return next, nil
}

func (s *UsageService) priceOf() PriceOf {
	if al := s.priceAlias.Load(); al != nil {
		return MakePriceOf(s.snapshot().CustomPrices, s.PriceSync.Entries(), *al)
	}
	return MakePriceOf(s.snapshot().CustomPrices, s.PriceSync.Entries())
}

// SetPriceAlias = setPriceAlias：第三方供应商里「按哪个已知模型处理」（网关服务起来后接上）
func (s *UsageService) SetPriceAlias(fn PriceAlias) {
	if fn == nil {
		s.priceAlias.Store(nil)
		return
	}
	s.priceAlias.Store(&fn)
}

// LongContextPrice = longContextPrice(model)；nil = undefined（任意 goroutine）
func (s *UsageService) LongContextPrice(model string) *util.Obj {
	m := s.priceOf()(model)
	if m == nil || len(m.Price.Tiers) == 0 {
		return nil
	}
	top := m.Price.Tiers[0]
	for _, b := range m.Price.Tiers[1:] {
		if b.Size > top.Size {
			top = b
		}
	}
	return util.NewObj("size", top.Size, "input", m.Price.Input, "output", m.Price.Output, "tierInput", top.Input, "tierOutput", top.Output)
}

// CostOf = costOf(model, t)；ok=false = undefined（任意 goroutine）
func (s *UsageService) CostOf(model string, t *util.Obj) (float64, bool) {
	m := s.priceOf()(model)
	if m == nil {
		return 0, false
	}
	g := func(k string) float64 {
		if t == nil || t.Get(k) == nil {
			return 0
		}
		return jsNum(t.Get(k))
	}
	return CostUsd(CostInput{Input: g("input"), Output: g("output"), CacheRead: g("cacheRead"), CacheWrite: g("cacheWrite")}, m.Price), true
}

func (s *UsageService) labels() *Labels {
	return &Labels{ProviderName: func(id string) (string, bool) {
		if s.d.ProviderName == nil {
			return "", false
		}
		return s.d.ProviderName(id)
	}}
}

// State = state()
func (s *UsageService) State() *util.Obj {
	builtin := make([]any, len(BuiltinPrices))
	for i, p := range BuiltinPrices {
		builtin[i] = PriceEntryObj(p)
	}
	det := []any{}
	for _, d := range s.scanner.Detected() {
		det = append(det, d)
	}
	ps := s.Ledger.PersistState()
	sy := s.PriceSync.State()
	s.scanMu.Lock()
	lastScanAt := s.lastScanAt
	s.scanMu.Unlock()
	return util.NewObj("settings", s.snapshot().ToObj(), "detected", det, "records", float64(s.Ledger.Size()),
		"lastScanAt", lastScanAt,
		"persist", util.NewObj("degraded", ps.Degraded, "pendingRecords", float64(ps.PendingRecords), "cursorDirty", ps.CursorDirty),
		"pricing", util.NewObj("date", PricingTableDate, "builtin", builtin,
			"sync", util.NewObj("count", sy.Count, "fetchedAt", sy.FetchedAt, "checkedAt", sy.CheckedAt, "tableDate", sy.TableDate)))
}

func spread(dst, src *util.Obj) *util.Obj {
	for _, k := range src.Keys() {
		dst.Set(k, src.Get(k))
	}
	return dst
}

// SyncPrices = syncPrices()
func (s *UsageService) SyncPrices() (*util.Obj, error) {
	result := s.PriceSync.Sync()
	if result.OK {
		s.changed()
	}
	return spread(util.NewObj("result", result.Obj()), s.State()), nil
}

// AutoSync = autoSync()
func (s *UsageService) AutoSync() (struct{}, error) {
	if !s.snapshot().ModelsSyncAuto {
		return struct{}{}, nil
	}
	last := s.PriceSync.State().CheckedAt
	if jsTruthyNum(last) && s.now()-last < ModelsSyncIntervalMs && !(s.d.NeedsFullModelsData != nil && s.d.NeedsFullModelsData()) {
		return struct{}{}, nil
	}
	_, err := s.SyncPrices()
	return struct{}{}, err
}

// Clear = clear()
func (s *UsageService) Clear() error {
	s.settingsOpMu.Lock()
	next := s.snapshot()
	next.ClearedAt = s.now()
	s.setSettingsLocked(next, false)
	if err := WritePrivateFile(s.settingsPath, util.StringifyIndent(next.ToObj(), "  ")); err != nil {
		s.settingsOpMu.Unlock()
		return err
	}
	s.settingsOpMu.Unlock()
	s.Ledger.Clear()
	s.qmu.Lock()
	s.codexQuota = nil
	s.codexFp = ""
	s.claudeFp = ""
	s.quotaFloor = 0
	s.quotaEpoch++
	s.qmu.Unlock()
	s.dedupeMu.Lock()
	s.toolCore = map[string]*inflightCall[*ToolRefresh]{}
	s.toolRefreshing = map[string]*inflightCall[QuotaRefreshReport]{}
	s.refreshing = nil
	s.dedupeMu.Unlock()
	s.codexCache.Clear()
	s.claudeCache.Clear()
	s.grokCache.Clear()
	s.auth.ForgetKnown("")
	s.quotaSaveMu.Lock()
	_ = os.RemoveAll(s.quotaPath)
	_ = os.RemoveAll(filepath.Join(s.d.Root, StatuslineSnapshotFile))
	s.quotaSaveMu.Unlock()
	s.changed()
	return nil
}
