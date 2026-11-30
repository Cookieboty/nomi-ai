package usage

import (
	"math"
	"sort"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	tr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// SessionUsage = interface SessionUsage
type SessionUsage struct {
	Tokens   JSV
	CostUsd  *float64
	Calls    float64
	Unpriced bool

	cost   exactSum // CostUsd 的精确和（finish 写回）
	priced bool
}

func (e *SessionUsage) ToObj() *util.Obj {
	var c any
	if e.CostUsd != nil {
		c = *e.CostUsd
	}
	return util.NewObj("tokens", e.Tokens.V, "costUsd", c, "calls", e.Calls, "unpriced", e.Unpriced)
}

func newSessionUsage() *SessionUsage { return &SessionUsage{Tokens: num0()} }

func accumulate(e *SessionUsage, r *UsageRecord, priceOf PriceOf) {
	accumulateRow(e, aggRow{r: r}, priceOf)
	e.finish()
}

type sessionCacheT struct {
	ver, pricesGen, priceVer int
	m                        map[string]*SessionUsage
}

type heatCacheT struct {
	ver, pricesGen, priceVer int
	today                    float64
	days                     []HeatDay
}

// sessionMap（任意 goroutine；cmu 保护缓存）
func (s *UsageService) sessionMap() map[string]*SessionUsage {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	ver := s.Ledger.Version()
	s.smu.RLock()
	gen := s.pricesGen
	s.smu.RUnlock()
	priceVer := s.PriceSync.Version()
	if c := s.sessionCache; c != nil && c.ver == ver && c.pricesGen == gen && c.priceVer == priceVer {
		return c.m
	}
	priceOf := s.priceOf()
	m := map[string]*SessionUsage{}
	for _, w := range s.Ledger.Rows(math.Inf(-1), math.Inf(1), math.Inf(1), priceOf) {
		sess := w.session()
		if !truthy(sess) {
			continue
		}
		key := w.source() + ":" + *sess
		e := m[key]
		if e == nil {
			e = newSessionUsage()
		}
		accumulateRow(e, w, priceOf)
		m[key] = e
	}
	for _, e := range m {
		e.finish()
	}
	s.sessionCache = &sessionCacheT{ver: ver, pricesGen: gen, priceVer: priceVer, m: m}
	return m
}

// SessionUsage = sessionUsage(source, session)；nil = null（任意 goroutine）
func (s *UsageService) SessionUsage(source, session string) *SessionUsage {
	if !s.snapshot().Enabled {
		return nil
	}
	return s.sessionMap()[source+":"+session]
}

// CostQuery = costSince / taskCostLine 的 q（Session "" = undefined）
type CostQuery struct {
	Source  string
	Since   float64
	Session string
}

// CostSince = costSince(q)
func (s *UsageService) CostSince(q CostQuery) *SessionUsage {
	if !s.snapshot().Enabled {
		return nil
	}
	priceOf := s.priceOf()
	e := newSessionUsage()
	for _, w := range s.Ledger.Rows(q.Since, s.now()+1, math.Inf(1), priceOf) {
		if w.source() != q.Source {
			continue
		}
		sess := w.session()
		if q.Session != "" && (sess == nil || *sess != q.Session) && !(w.via() == "route" && !truthy(sess)) {
			continue
		}
		accumulateRow(e, w, priceOf)
	}
	e.finish()
	if e.Calls == 0 {
		return nil
	}
	return e
}

// TaskCostLine = taskCostLine(q)；"" = null
func (s *UsageService) TaskCostLine(q CostQuery) string {
	u := s.CostSince(q)
	if u == nil || jsNum(u.Tokens.V) <= 0 {
		return ""
	}
	tokens := FormatTokens(u.Tokens.Num())
	if u.CostUsd == nil {
		return tr.T("electron.common.this-task-used-about-tokens-model-unpriced-cost", tokens)
	}
	st := s.snapshot()
	cost := FormatMoney(*u.CostUsd, st.Currency, st.CnyPerUsd)
	if u.Unpriced {
		return tr.T("electron.common.this-task-used-about-tokens-the-priced-part", tokens, cost)
	}
	return tr.T("electron.common.this-task-used-about-tokens-and-cost-about", tokens, cost)
}

func toAny[T any](xs []T) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func filterRecs(rs []*UsageRecord, f func(*UsageRecord) bool) []*UsageRecord {
	out := []*UsageRecord{}
	for _, r := range rs {
		if f(r) {
			out = append(out, r)
		}
	}
	return out
}

// Query = query(rangeId)
func (s *UsageService) Query(rangeID string) *util.Obj {
	now := s.now()
	rg := RangeOf(rangeID, now)
	priceOf := s.priceOf()
	return queryRows(s.Ledger, rg, priceOf, s.labels())
}

// queryRows：query 的计算部分（按行聚合；按小时分桶时当天给记录）
func queryRows(led *UsageLedger, rg RangeSpec, priceOf PriceOf, labels *Labels) *util.Obj {
	recFrom := math.Inf(1)
	if rg.Bucket == "hour" {
		recFrom = rg.From
	}
	rows := led.Rows(rg.PrevFrom, rg.To, recFrom, priceOf)
	cur := filterRows(rows, func(w aggRow) bool { return w.ts() >= rg.From })
	prev := filterRows(rows, func(w aggRow) bool { return w.ts() < rg.From })
	return util.NewObj("range", util.NewObj("id", rg.ID, "from", rg.From, "to", rg.To, "bucket", rg.Bucket),
		"summary", summarizeRows(cur, priceOf), "prev", summarizeRows(prev, priceOf), "series", toAny(seriesRows(cur, rg, priceOf)),
		"bySource", toAny(breakdownRows(cur, "source", priceOf, labels)),
		"byProvider", toAny(breakdownRows(cur, "provider", priceOf, labels)),
		"byModel", toAny(breakdownRows(cur, "model", priceOf, labels)))
}

// EndpointUsage = endpointUsage(source)
func (s *UsageService) EndpointUsage(source string) *util.Obj {
	now := s.now()
	priceOf := s.priceOf()
	week := RangeOf("7d", now)
	today := RangeOf("today", now)
	recs := filterRows(s.Ledger.Rows(week.From, week.To, math.Inf(1), priceOf), func(w aggRow) bool { return w.source() == source })
	todayRecs := filterRows(recs, func(w aggRow) bool { return w.ts() >= today.From })
	o := util.NewObj("source", source, "today", summarizeRows(todayRecs, priceOf), "week", summarizeRows(recs, priceOf),
		"series", toAny(seriesRows(recs, week, priceOf)), "byModel", toAny(breakdownRows(recs, "model", priceOf, s.labels())),
		"byProvider", toAny(breakdownRows(recs, "provider", priceOf, s.labels())))
	// lastActivityAt：number | null，键总在
	o.Set("lastActivityAt", nil)
	if last, ok := s.Ledger.LastTs(source); ok {
		o.Set("lastActivityAt", last)
	}
	return o
}

// Heatmap = heatmap()
func (s *UsageService) Heatmap() *util.Obj {
	now := s.now()
	today := StartOfDay(now)
	s.cmu.Lock()
	defer s.cmu.Unlock()
	ver := s.Ledger.Version()
	s.smu.RLock()
	gen := s.pricesGen
	s.smu.RUnlock()
	priceVer := s.PriceSync.Version()
	if c := s.heatCache; c != nil && c.ver == ver && c.pricesGen == gen && c.priceVer == priceVer && c.today == today {
		return util.NewObj("days", toAny(c.days), "today", DateKey(now))
	}
	priceOf := s.priceOf()
	days := heatmapRows(s.Ledger.Rows(AddDays(today, -364), AddDays(today, 1), math.Inf(1), priceOf), now, priceOf, 365)
	s.heatCache = &heatCacheT{ver: ver, pricesGen: gen, priceVer: priceVer, today: today, days: days}
	return util.NewObj("days", toAny(days), "today", DateKey(now))
}

// Details = details(q)
func (s *UsageService) Details(q DetailQuery) DetailResult {
	return Details(s.Ledger.Range(q.From, q.To), q, s.priceOf(), s.labels())
}

// Csv = csv(q)
func (s *UsageService) Csv(q DetailQuery) string {
	recs := filterRecs(s.Ledger.Range(q.From, q.To), func(r *UsageRecord) bool {
		return (q.Source == "" || r.Source == q.Source) && (q.Model == "" || r.Model == q.Model) &&
			(q.Session == "" || (r.Session != nil && *r.Session == q.Session))
	})
	rows := make([]DetailRow, len(recs))
	for i, r := range recs {
		rows[i] = ToRow(r, s.priceOf(), s.labels())
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[j].Ts-rows[i].Ts < 0 })
	st := s.snapshot()
	return ToCsv(rows, st.Currency, st.CnyPerUsd)
}

// DetailQueryInput 是 usage.details / usage.csv 的强类型查询参数。
type DetailQueryInput struct {
	From    *float64
	To      *float64
	Source  *string
	Model   *string
	Session *string
	Sort    *string
	Dir     *string
	Limit   *float64
	Offset  *float64
}

// BuildDetailQuery 将可选查询入参补全默认值后构造为 DetailQuery。
func (s *UsageService) BuildDetailQuery(in DetailQueryInput) DetailQuery {
	now := s.now()
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	q := DetailQuery{
		Source:  str(in.Source),
		Model:   str(in.Model),
		Session: str(in.Session),
		Sort:    str(in.Sort),
		Dir:     "desc",
	}
	if in.From != nil {
		q.From = *in.From
	} else {
		q.From = RangeOf("90d", now).From
	}
	if in.To != nil {
		q.To = *in.To
	} else {
		q.To = RangeOf("today", now).To
	}
	if in.Dir != nil && *in.Dir == "asc" {
		q.Dir = "asc"
	}
	lim, off := 100.0, 0.0
	if in.Limit != nil {
		lim = *in.Limit
	}
	if in.Offset != nil {
		off = *in.Offset
	}
	q.Limit, q.Offset = &lim, &off
	return q
}

// Read*：先等账本载入完成
func (s *UsageService) ReadState() (*util.Obj, error) {
	s.whenReady()
	return s.State(), nil
}

func (s *UsageService) ReadQuery(rangeID string) (*util.Obj, error) {
	s.whenReady()
	return s.Query(RangeIDOf(rangeID)), nil
}

func (s *UsageService) ReadHeatmap() (*util.Obj, error) {
	s.whenReady()
	return s.Heatmap(), nil
}

func (s *UsageService) ReadEndpoint(source string) (*util.Obj, error) {
	s.whenReady()
	return s.EndpointUsage(EndpointSourceOf(source)), nil
}

func (s *UsageService) ReadDetails(q DetailQuery) (DetailResult, error) {
	s.whenReady()
	return s.Details(q), nil
}

func (s *UsageService) ReadCsv(q DetailQuery) (string, error) {
	s.whenReady()
	return s.Csv(q), nil
}

// ScanWithState = scanWithState()
func (s *UsageService) ScanWithState() (*util.Obj, error) {
	r, err := s.Scan()
	if err != nil {
		return nil, err
	}
	return spread(util.NewObj("added", r.Added, "files", r.Files), s.State()), nil
}

// ClearWithState = clearWithState()
func (s *UsageService) ClearWithState() (*util.Obj, error) {
	if err := s.Clear(); err != nil {
		return nil, err
	}
	return s.State(), nil
}

// RangeIDOf = rangeIdOf
func RangeIDOf(id string) string {
	if id == "today" || id == "7d" || id == "30d" || id == "90d" {
		return id
	}
	return "7d"
}

// QuotaToolOf = quotaToolOf；"" = undefined
func QuotaToolOf(tool string) string {
	if builtin.WithQuota(tool) {
		return tool
	}
	return ""
}

// EndpointSourceOf = endpointSourceOf
func EndpointSourceOf(source string) string {
	if builtin.IsBuiltinCliID(source) {
		return source
	}
	return "nomi"
}
