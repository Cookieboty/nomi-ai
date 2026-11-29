package usage

import (
	"strconv"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// GatewayTokenUsage 表示统一网关单次上游请求返回的 token 用量。
type GatewayTokenUsage struct {
	InputTokens      float64
	OutputTokens     float64
	CacheReadTokens  float64
	CacheWriteTokens float64
}

// GatewayUsageEvent 表示统一网关向用量服务上报的强类型请求事件。
type GatewayUsageEvent struct {
	Client        string
	Wire          string
	Provider      string
	Model         string
	UpstreamModel string
	Status        int
	StartedAt     float64
	Ms            float64
	Usage         GatewayTokenUsage
}

// GatewayUsageEventFromObj 将网关回调的动态 *util.Obj 解析为强类型 GatewayUsageEvent。
func GatewayUsageEventFromObj(e *util.Obj) GatewayUsageEvent {
	if e == nil {
		return GatewayUsageEvent{}
	}
	str := func(k string) string { x, _ := e.Get(k).(string); return x }
	num := func(v any) float64 {
		if x, ok := v.(float64); ok && x > 0 {
			return x
		}
		return 0
	}
	u, _ := e.Get("usage").(*util.Obj)
	return GatewayUsageEvent{
		Client:        str("client"),
		Wire:          str("wire"),
		Provider:      str("provider"),
		Model:         str("model"),
		UpstreamModel: str("upstreamModel"),
		Status:        int(num(e.Get("status"))),
		StartedAt:     num(e.Get("startedAt")),
		Ms:            num(e.Get("ms")),
		Usage: GatewayTokenUsage{
			InputTokens:      num(u.Get("inputTokens")),
			OutputTokens:     num(u.Get("outputTokens")),
			CacheReadTokens:  num(u.Get("cacheReadTokens")),
			CacheWriteTokens: num(u.Get("cacheWriteTokens")),
		},
	}
}

// RecordGatewayEvent 是经统一网关 Nomi 调用的强类型逐次记账入口。
// 一轮对话里模型可能被调多次（工具循环），AI SDK 一轮结束时的汇总在部分协议上不全，以网关为准。
// 输入口径与网关请求日志一致：Messages 上游的输入不含缓存读写，其它协议的输入含缓存读，要减掉。
func (s *UsageService) RecordGatewayEvent(ev GatewayUsageEvent) *UsageRecord {
	if ev.Client != "nomi" {
		return nil
	}
	if ev.Status < 200 || ev.Status >= 300 {
		return nil
	}
	pos := func(v float64) float64 {
		if v > 0 {
			return v
		}
		return 0
	}
	cacheRead, cacheWrite, raw := pos(ev.Usage.CacheReadTokens), pos(ev.Usage.CacheWriteTokens), pos(ev.Usage.InputTokens)
	uncached := raw
	if ev.Wire != "messages" {
		uncached = max(0, raw-cacheRead)
	}
	provider, model := ev.Provider, ev.UpstreamModel
	if model == "" {
		model = ev.Model
		if provider != "" && strings.HasPrefix(model, provider+"/") {
			model = model[len(provider)+1:]
		}
	}
	if model == "" {
		model = "unknown"
	}
	ts := pos(ev.StartedAt)
	dur := pos(ev.Ms)
	n := s.seq.Add(1)
	key := "nomi:gw:" + util.FormatNumber(ts) + ":" + provider + ":" + strconv.FormatInt(n, 10)
	return s.Record(UsageInput{Ts: ts, Dur: &dur, Source: "nomi", Via: "chat", Provider: provider, Model: model,
		PromptTokens: uncached + cacheRead + cacheWrite, OutputTokens: pos(ev.Usage.OutputTokens),
		CacheRead: &cacheRead, CacheWrite: &cacheWrite, Key: &key})
}

// RecordGateway = UsageService.recordGateway：兼容动态 *util.Obj 入参，内部解析为 GatewayUsageEvent 后转发。
func (s *UsageService) RecordGateway(e *util.Obj) *UsageRecord {
	return s.RecordGatewayEvent(GatewayUsageEventFromObj(e))
}
