package quality

import (
	"math"
	"regexp"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/modelid"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/server"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Outcomes = OUTCOMES
var Outcomes = []string{"ok", "client-cancel", "auth", "rate-limit", "upstream-5xx", "first-byte-timeout",
	"pre-commit-error", "stream-break", "idle-timeout", "protocol-violation", "repetition-stop",
	"request-rejected", "gateway-error", "cli-error", "cli-exit"}

const (
	burstMaxGenMs  = 100
	burstMinOutput = 20
	// GatewayErrorMax = GATEWAY_ERROR_MAX
	GatewayErrorMax = 300
)

func pos(v any) float64 {
	if f, ok := numOf(v); ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f > 0 {
		return f
	}
	return 0
}

// msOf：非负有限数 → Math.round；否则 undefined
func msOf(v any) (float64, bool) {
	if f, ok := numOf(v); ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f >= 0 {
		return jsRound(f), true
	}
	return 0, false
}

func str(v any, max int) (string, bool) {
	if s, ok := strOf(v); ok && s != "" {
		return u.UTF16Slice0(s, max), true
	}
	return "", false
}

// IsOutcome = isOutcome
func IsOutcome(v any) bool {
	s, ok := strOf(v)
	if !ok {
		return false
	}
	for _, o := range Outcomes {
		if o == s {
			return true
		}
	}
	return false
}

func outcomeOf(v any) string { s, _ := v.(string); return s }

var (
	// JS /i（无 u 标志）只做 ASCII 大小写折叠（Go (?i) 还会把 ſ / K 折成 s / k）；JS 的 . 是一个 UTF-16 单元、不含行终止符
	jsDot        = `[^\n\r\x{2028}\x{2029}\x{10000}-\x{10FFFF}]`
	reFirstByte  = regexp.MustCompile(`首字|[Ff][Ii][Rr][Ss][Tt]` + jsDot + `?[Bb][Yy][Tt][Ee]|没有响应`)
	reIdle       = regexp.MustCompile(`没有任何输出|[Ii][Dd][Ll][Ee]`)
	reBreak      = regexp.MustCompile(`结束标记|上游中断|断开`)
	reRepetition = regexp.MustCompile(`复读|[Rr][Ee][Pp][Ee][Tt][Ii][Tt][Ii][Oo][Nn]`)
)

// DeriveOutcome = deriveOutcome(status, error, hasProvider)
func DeriveOutcome(status float64, err string, hasProvider bool) string {
	if status > 0 && status < 400 && err == "" {
		return "ok"
	}
	if status == 499 {
		return "client-cancel"
	}
	if status == 401 || status == 403 {
		return "auth"
	}
	if status == 429 {
		return "rate-limit"
	}
	if status == 504 || reFirstByte.MatchString(err) {
		return "first-byte-timeout"
	}
	if reIdle.MatchString(err) {
		return "idle-timeout"
	}
	if reBreak.MatchString(err) {
		return "stream-break"
	}
	if reRepetition.MatchString(err) {
		return "repetition-stop"
	}
	if status == 400 || status == 404 || status == 413 || status == 422 {
		return "request-rejected"
	}
	if status >= 500 {
		if hasProvider {
			return "upstream-5xx"
		}
		return "gateway-error"
	}
	if status > 0 && status < 400 {
		return "pre-commit-error"
	}
	if hasProvider {
		return "upstream-5xx"
	}
	return "gateway-error"
}

// CleanError = gatewayRequests.cleanError
func CleanError(msg string) (string, bool) {
	if msg == "" {
		return "", false
	}
	r := u.JSTrim(collapseWS(server.RedactText(msg, nil)))
	if u.UTF16Len(r) > GatewayErrorMax {
		return u.UTF16Slice0(r, GatewayErrorMax) + "…", true
	}
	return r, true
}

// nullish：a ?? b
func nullish(a, b any) any {
	if a == nil {
		return b
	}
	return a
}

type gatewayTiming struct {
	obj            *u.Obj
	hasFirst       bool
	firstContentMs float64
	hasLast        bool
	lastContentMs  float64
}

func timingOf(e *u.Obj) gatewayTiming {
	t := obj(get(e, "timing"))
	endMs, ok := msOf(get(t, "endMs"))
	if !ok {
		endMs, ok = msOf(get(e, "ms"))
		if !ok {
			endMs = 0
		}
	}
	out := u.NewObj("endMs", endMs)
	res := gatewayTiming{obj: out}
	set := func(k string, v any) (float64, bool) {
		if x, ok := msOf(v); ok && x <= math.Max(endMs, x) {
			out.Set(k, x)
			return x, true
		}
		return 0, false
	}
	set("headersMs", get(t, "headersMs"))
	res.firstContentMs, res.hasFirst = set("firstContentMs", nullish(get(t, "firstContentMs"), get(e, "firstByteMs")))
	set("firstTextMs", get(t, "firstTextMs"))
	res.lastContentMs, res.hasLast = set("lastContentMs", get(t, "lastContentMs"))
	return res
}

type gatewayTokens struct {
	obj        *u.Obj
	input      float64
	output     float64
	cacheRead  float64
	cacheWrite float64
	reasoning  float64
}

func tokensOf(e *u.Obj) gatewayTokens {
	us := obj(get(e, "usage"))
	cacheRead := pos(get(us, "cacheReadTokens"))
	raw := pos(get(us, "inputTokens"))
	input := raw
	if get(e, "wire") != "messages" {
		input = math.Max(0, raw-cacheRead)
	}
	output := pos(get(us, "outputTokens"))
	cacheWrite := pos(get(us, "cacheWriteTokens"))
	reasoning := pos(get(us, "reasoningTokens"))
	out := u.NewObj()
	if input != 0 {
		out.Set("input", input)
	}
	if output != 0 {
		out.Set("output", output)
	}
	if cacheRead != 0 {
		out.Set("cacheRead", cacheRead)
	}
	if cacheWrite != 0 {
		out.Set("cacheWrite", cacheWrite)
	}
	if reasoning != 0 {
		out.Set("reasoning", reasoning)
	}
	return gatewayTokens{
		obj:        out,
		input:      input,
		output:     output,
		cacheRead:  cacheRead,
		cacheWrite: cacheWrite,
		reasoning:  reasoning,
	}
}

func attemptsOf(v any) []any {
	list, ok := arr(v)
	if !ok {
		return nil
	}
	if len(list) > 16 {
		list = list[:16]
	}
	out := []any{}
	for _, raw := range list {
		a := obj(raw)
		if a == nil {
			continue
		}
		provider, ok1 := str(a.Get("provider"), 200)
		model, ok2 := str(a.Get("model"), 200)
		if !ok1 || !ok2 {
			continue
		}
		st, hasSt := numOf(a.Get("status"))
		st = math.Trunc(st)
		var outcome string
		if IsOutcome(a.Get("outcome")) {
			outcome = a.Get("outcome").(string)
		} else {
			es, _ := str(nullish(a.Get("error"), a.Get("errorKind")), 200)
			outcome = DeriveOutcome(st, es, true)
		}
		m, _ := msOf(a.Get("ms"))
		att := u.NewObj("provider", provider, "model", model, "outcome", outcome, "ms", m)
		if k, ok := str(a.Get("keyId"), 200); ok {
			att.Set("keyId", k)
		}
		if w, ok := str(nullish(a.Get("upstreamWire"), a.Get("wire")), 32); ok {
			att.Set("upstreamWire", w)
		}
		if hasSt {
			att.Set("status", st)
		}
		if h, ok := msOf(a.Get("headersMs")); ok {
			att.Set("headersMs", h)
		}
		if ek, ok := str(a.Get("errorKind"), 80); ok {
			att.Set("errorKind", ek)
		}
		out = append(out, att)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// CostFn：费用（USD）；未定价返回 false
type CostFn func(model string, tokens *u.Obj) (float64, bool)

// CostTokens 是强类型计价 token 入参。
type CostTokens struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
}

// CostTokensFn：强类型费用（USD）；未定价返回 false。
type CostTokensFn func(model string, tokens CostTokens) (float64, bool)

var (
	reTraceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	reTabID   = regexp.MustCompile(`^[A-Za-z0-9_:.-]{1,80}$`)
)

// FromGateway = fromGateway(e, { id, cost })
func FromGateway(e *u.Obj, id string, cost CostFn) *u.Obj {
	return fromGateway(e, id, cost, nil)
}

// FromGatewayTokens 使用强类型 CostTokensFn 构造网关质量记录。
func FromGatewayTokens(e *u.Obj, id string, cost CostTokensFn) *u.Obj {
	return fromGateway(e, id, nil, cost)
}

func fromGateway(e *u.Obj, id string, cost CostFn, costTokens CostTokensFn) *u.Obj {
	status := math.Trunc(pos(get(e, "status")))
	provider, hasProvider := str(get(e, "provider"), 200)
	es, _ := strOf(get(e, "error"))
	errText, hasErr := CleanError(es)
	var outcome string
	if IsOutcome(get(e, "outcome")) {
		outcome = get(e, "outcome").(string)
	} else {
		outcome = DeriveOutcome(status, errText, hasProvider)
	}
	timing := timingOf(e)
	tokens := tokensOf(e)
	client, ok := str(get(e, "client"), 32)
	if !ok {
		client = "unknown"
	}
	model, hasModel := str(get(e, "model"), 200)
	upstream, hasUp := str(get(e, "upstreamModel"), 200)
	stream := nullish(get(e, "stream"), false)
	source := "thirdParty"
	if client == "nomi" {
		source = "nomi"
	}
	rec := u.NewObj("id", id, "layer", "gateway", "ts", pos(get(e, "startedAt")), "client", client,
		"source", source, "stream", stream, "outcome", outcome, "status", status, "timing", timing.obj, "tokens", tokens.obj)
	if hasProvider {
		rec.Set("provider", provider)
	}
	if k, ok := str(get(e, "keyId"), 200); ok {
		rec.Set("keyId", k)
	}
	if hasModel {
		rec.Set("model", model)
	}
	if hasUp {
		rec.Set("upstreamModel", upstream)
	}
	if raw, ok := str(get(e, "responseModel"), 200); ok {
		asked := []string{}
		if hasModel {
			asked = append(asked, model)
		}
		if hasUp {
			asked = append(asked, upstream)
		}
		if m := modelid.Mismatch(asked, raw); m != "" {
			rec.Set("responseModel", m)
		}
	}
	famSrc := model
	if hasUp {
		famSrc = upstream
	}
	family, hasFam := ModelFamily(famSrc)
	if hasFam {
		rec.Set("modelFamily", family)
	}
	ingress, hasIn := str(get(e, "ingress"), 32)
	if hasIn {
		rec.Set("ingress", ingress)
	}
	wire, hasWire := str(get(e, "wire"), 32)
	if hasWire {
		rec.Set("wire", wire)
	}
	if m := get(e, "mode"); m == "passthrough" || m == "convert" {
		rec.Set("mode", m)
	} else if hasIn && hasWire {
		if ingress == wire {
			rec.Set("mode", "passthrough")
		} else {
			rec.Set("mode", "convert")
		}
	}
	if r, ok := str(get(e, "resolved"), 32); ok {
		rec.Set("resolved", r)
	}
	if b, ok := get(e, "reasoning").(bool); ok {
		rec.Set("reasoning", b)
	} else if tokens.reasoning != 0 {
		rec.Set("reasoning", true)
	}
	if outcome == "client-cancel" {
		cp := get(e, "cancelPhase")
		switch {
		case cp == "during" || cp == "before-first":
			rec.Set("cancelPhase", cp)
		case timing.hasFirst:
			rec.Set("cancelPhase", "during")
		default:
			rec.Set("cancelPhase", "before-first")
		}
	}
	if hasErr && outcome != "ok" {
		rec.Set("errorKind", u.UTF16Slice0(errText, 160))
	}
	if a := attemptsOf(get(e, "attemptsDetail")); a != nil {
		rec.Set("attempts", a)
	}
	var burst bool
	if b, ok := get(e, "burst").(bool); ok {
		burst = b
	} else {
		burst = truthy(stream) && tokens.output >= burstMinOutput && timing.hasFirst && timing.hasLast && timing.lastContentMs-timing.firstContentMs < burstMaxGenMs
	}
	if burst {
		rec.Set("burst", true)
	}
	if s, ok := strOf(get(e, "traceId")); ok && reTraceID.MatchString(s) {
		rec.Set("traceId", s)
	}
	if n := CleanNotes(get(e, "notes")); n != nil {
		rec.Set("notes", n)
	}
	if l := CleanLosses(get(e, "losses")); l != nil {
		rec.Set("losses", l)
	}
	if rq, ok := CleanRouteQuality(get(e, "routeQuality")); ok {
		rec.Set("routeQuality", rq)
	}
	if fp := CleanFingerprint(get(e, "fingerprint")); fp != nil {
		rec.Set("fingerprint", fp)
	}
	if s, ok := strOf(get(e, "tabId")); ok && reTabID.MatchString(s) {
		rec.Set("tabId", s)
	}
	if g, ok := numOf(get(e, "generation")); ok && g == math.Trunc(g) && !math.IsInf(g, 0) && g > 0 {
		rec.Set("generation", g)
	}
	price, hasPrice := upstream, hasUp
	if !hasPrice {
		price, hasPrice = family, hasFam
	}
	if !hasPrice {
		price, hasPrice = model, hasModel
	}
	if hasPrice {
		var c float64
		var ok bool
		if costTokens != nil {
			c, ok = costTokens(price, CostTokens{
				Input:      tokens.input,
				Output:     tokens.output,
				CacheRead:  tokens.cacheRead,
				CacheWrite: tokens.cacheWrite,
			})
		} else if cost != nil {
			c, ok = cost(price, tokens.obj)
		}
		if ok && !math.IsNaN(c) && !math.IsInf(c, 0) {
			rec.Set("cost", c)
		}
	}
	return rec
}

// SanitizeRecord = sanitizeRecord（会就地修正 routeQuality / losses）；坏记录返回 nil
func SanitizeRecord(v any) *u.Obj {
	r := obj(v)
	if r == nil {
		return nil
	}
	if _, ok := strOf(r.Get("id")); !ok {
		return nil
	}
	if l := r.Get("layer"); l != "gateway" && l != "cli" {
		return nil
	}
	if ts, ok := numOf(r.Get("ts")); !ok || math.IsNaN(ts) || math.IsInf(ts, 0) {
		return nil
	}
	if _, ok := strOf(r.Get("client")); !ok || !IsOutcome(r.Get("outcome")) {
		return nil
	}
	t := r.Get("timing")
	if !truthy(t) {
		return nil
	}
	if _, ok := numOf(get(obj(t), "endMs")); !ok {
		return nil
	}
	switch r.Get("tokens").(type) {
	case *u.Obj, []any:
	default:
		return nil
	}
	if s := r.Get("source"); s != "nomi" && s != "official" && s != "thirdParty" {
		return nil
	}
	if r.Has("routeQuality") {
		rq, ok := CleanRouteQuality(r.Get("routeQuality"))
		if !ok {
			return nil
		}
		r.Set("routeQuality", rq)
	}
	if r.Has("losses") {
		if l := CleanLosses(r.Get("losses")); l != nil {
			r.Set("losses", l)
		} else {
			r.Delete("losses")
		}
	}
	if r.Has("fingerprint") {
		if fp := CleanFingerprint(r.Get("fingerprint")); fp != nil {
			r.Set("fingerprint", fp)
		} else {
			r.Delete("fingerprint")
		}
	}
	return r
}

// CleanNotes = cleanNotes
func CleanNotes(v any) []any {
	list, ok := arr(v)
	if !ok {
		return nil
	}
	out := []any{}
	for _, x := range list {
		s, ok := strOf(x)
		if !ok || u.JSTrim(s) == "" {
			continue
		}
		if len(out) == 8 {
			break
		}
		out = append(out, u.UTF16Slice0(u.JSTrim(s), 120))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var knownLosses = map[string]bool{"sealed-reasoning": true, "signature": true, "thought-signature": true,
	"cache-control": true, "freeform-tools": true, "images": true, "passthrough": true, "reasoning-control": true}

// CleanLosses = cleanLosses
func CleanLosses(v any) []any {
	list, ok := arr(v)
	if !ok {
		return nil
	}
	if len(list) > 16 {
		list = list[:16]
	}
	out := []any{}
	seen := map[string]bool{}
	for _, x := range list {
		if s, ok := strOf(x); ok && knownLosses[s] && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// CleanRouteQuality = cleanRouteQuality
func CleanRouteQuality(v any) (string, bool) {
	if s, ok := strOf(v); ok && (s == "lossless" || s == "good" || s == "degraded") {
		return s, true
	}
	return "", false
}

var allowedFingerprintHeaders = func() map[string]bool {
	m := make(map[string]bool, len(server.FingerprintHeaderNames))
	for _, k := range server.FingerprintHeaderNames {
		m[k] = true
	}
	return m
}()

// CleanFingerprint normalizes and strips non-whitelist / secret values from model identity signals.
func CleanFingerprint(v any) *u.Obj {
	o := obj(v)
	if o == nil {
		return nil
	}
	out := u.NewObj()
	if s, ok := str(o.Get("responseModel"), 200); ok {
		out.Set("responseModel", s)
	}
	if s, ok := str(o.Get("responseId"), 120); ok {
		out.Set("responseId", s)
	}
	if s, ok := str(o.Get("systemFingerprint"), 120); ok {
		out.Set("systemFingerprint", s)
	}
	if s, ok := str(o.Get("serviceTier"), 40); ok {
		out.Set("serviceTier", s)
	}
	for _, bk := range []string{"hasThinkSig", "hasSealedReasoning", "hasReasoningText"} {
		if b, ok := o.Get(bk).(bool); ok && b {
			out.Set(bk, true)
		}
	}
	if hdrs := obj(o.Get("headers")); hdrs != nil {
		cleanHdrs := u.NewObj()
		count := 0
		for _, k := range hdrs.Keys() {
			if count >= 12 {
				break
			}
			lk := u.JSLower(u.JSTrim(k))
			if !allowedFingerprintHeaders[lk] {
				continue
			}
			if raw, ok := str(hdrs.Get(k), 120); ok {
				val := u.JSTrim(u.UTF16Slice0(server.RedactText(raw, nil), 120))
				if val != "" {
					cleanHdrs.Set(lk, val)
					count++
				}
			}
		}
		if cleanHdrs.Len() > 0 {
			out.Set("headers", cleanHdrs)
		}
	}
	if out.Len() == 0 {
		return nil
	}
	return out
}
