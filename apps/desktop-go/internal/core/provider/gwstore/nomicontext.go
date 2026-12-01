package gwstore

import (
	"math"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/sidechat"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Nomi 对话的上下文预算（按路由到的模型的窗口算）

const (
	// CompactRatio：自动压缩阈值（输入预算的比例）
	CompactRatio     = 0.95
	maxOutputReserve = 32_000
	// NomiMaxMessages：每轮最多带的历史条数（只防极端情况；主要按 token 预算裁）
	NomiMaxMessages = 1000
)

// 用户上下文档位（设置里的硬上限）。0 = 不额外封顶，按模型标准窗口 / 长上下文。
const (
	ContextTier64k   = 65_536
	ContextTier128k  = 128_000
	ContextTier128Ki = 131_072
	ContextTier200k  = 200_000
	ContextTier256k  = DefaultCtx
	ContextTier512k  = 524_288
	ContextTier1M    = 1_000_000
	ContextTier1Mi   = 1_048_576
	ContextTier2M    = 2_000_000
	ContextTier2Mi   = 2_097_152
	minCustomContext = 16_384
)

// AllowedContextTier：设置里可选的档位。0 表示「跟模型」（不额外封顶）。
func AllowedContextTier(n float64) bool {
	switch n {
	case ContextTier64k, ContextTier128k, ContextTier128Ki, ContextTier200k, ContextTier256k,
		ContextTier512k, ContextTier1M, ContextTier1Mi, ContextTier2M, ContextTier2Mi:
		return true
	}
	return false
}

// ClampContextTokens：把用户滑杆选定的 token 数限制在 [16K, modelMax] 之间。
func ClampContextTokens(tokens, fullCtx float64) float64 {
	hi := math.Max(minCustomContext, math.Floor(fullCtx))
	v := math.Floor(tokens)
	if v < minCustomContext {
		return minCustomContext
	}
	if v > hi {
		return hi
	}
	return v
}

// ApplyContextTier：有效窗口 = min(模型生效窗口, 用户档位)。档位无效或为 0 时不封顶。
func ApplyContextTier(window, tier float64) float64 {
	if AllowedContextTier(tier) && tier > 0 && tier < window {
		return tier
	}
	return window
}

// NomiContextBudget = nomiContextBudget({ ctx, maxOutput })：window / outputReserve / budget / compactAt
func NomiContextBudget(ctx, maxOutput float64) (window, outputReserve, budget, compactAt float64) {
	window = math.Max(1, math.Floor(ctx))
	mo := maxOutput
	if mo == 0 || math.IsNaN(mo) {
		mo = maxOutputReserve
	}
	outputReserve = math.Max(0, math.Min(math.Min(mo, maxOutputReserve), math.Floor(window/4)))
	budget = window - outputReserve
	return window, outputReserve, budget, math.Floor(budget * CompactRatio)
}

// ContextTier：用户设的上下文档位；0 = 不额外封顶。
func (s *Service) ContextTier() float64 {
	if s == nil || s.Store == nil {
		return 0
	}
	f, _ := s.Store.View().Snapshot().Get("contextTier").(float64)
	if !AllowedContextTier(f) {
		return 0
	}
	return f
}

// NomiContext = GatewayService.nomiContext(role)：没配模型时 nil
func (s *Service) NomiContext(role string) *u.Obj { return s.NomiContextWith(role, nil) }

// NomiContextWith：同 NomiContext，但支持会话级长上下文覆盖（nil = 跟随模型默认）。
func (s *Service) NomiContextWith(role string, longContext *bool) *u.Obj {
	return s.NomiContextWithTokens(role, longContext, nil)
}

// NomiContextWithTokens：支持会话级精确上下文窗口（优先于 longContext 布尔值，受模型物理上限与全局 contextTier 约束）。
func (s *Service) NomiContextWithTokens(role string, longContext *bool, contextTokens *float64) *u.Obj {
	picked := s.nomiPick(role)
	if picked == nil {
		return nil
	}
	ctx, maxOut, src := float64(DefaultCtx), float64(DefaultMaxOutput), "default"
	m := s.ModelMetaOf(picked.PublicModel, longContext)
	if m != nil {
		ctx, maxOut, src = m.Ctx, m.MaxOutput, m.Source
	}
	if contextTokens != nil && *contextTokens > 0 && !math.IsNaN(*contextTokens) && !math.IsInf(*contextTokens, 0) {
		maxFull := ctx
		if m != nil && m.LongContext != nil && m.LongContext.Full > maxFull {
			maxFull = m.LongContext.Full
		}
		ctx = ClampContextTokens(*contextTokens, maxFull)
	}
	ctx = ApplyContextTier(ctx, s.ContextTier())
	w, r, b, c := NomiContextBudget(ctx, maxOut)
	return u.NewObj("model", picked.PublicModel, "window", w, "outputReserve", r, "budget", b, "compactAt", c, "source", src)
}

// ChatRoleOf = chatRoleOf(role, method)
func ChatRoleOf(role any, method string) string {
	if r, ok := role.(string); ok && sidechat.KnownRole(r) {
		return r
	}
	if strings.HasPrefix(method, "agent") {
		return "agent-tools"
	}
	return "chat"
}

// ExtraLongContext 读取请求 extra.longContext（bool）；缺省或非布尔时返回 nil。
func ExtraLongContext(options map[string]any) *bool {
	extra, _ := options["extra"].(map[string]any)
	if extra == nil {
		return nil
	}
	b, ok := extra["longContext"].(bool)
	if !ok {
		return nil
	}
	return &b
}

// ExtraContextTokens 读取请求 extra.contextTokens（正有限数）；缺省或无效时返回 nil。
func ExtraContextTokens(options map[string]any) *float64 {
	extra, _ := options["extra"].(map[string]any)
	if extra == nil {
		return nil
	}
	switch v := extra["contextTokens"].(type) {
	case float64:
		if v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
			return &v
		}
	case int:
		if v > 0 {
			f := float64(v)
			return &f
		}
	case int64:
		if v > 0 {
			f := float64(v)
			return &f
		}
	}
	return nil
}

// ApplyNomiContext = applyNomiContext(options, method, contextOf)：没带预算、也没指定 provider 时就地写入
func ApplyNomiContext(options map[string]any, method string, contextOf func(role string) *u.Obj) {
	ApplyNomiContextWith(options, method, func(role string, _ *bool) *u.Obj { return contextOf(role) })
}

// ApplyNomiContextWith：同 ApplyNomiContext，但把请求 extra.longContext 传给 contextOf。
func ApplyNomiContextWith(options map[string]any, method string, contextOf func(role string, longContext *bool) *u.Obj) {
	ApplyNomiContextWithTokens(options, method, func(role string, lc *bool, _ *float64) *u.Obj { return contextOf(role, lc) })
}

// ApplyNomiContextWithTokens：同时传递 extra.longContext 与 extra.contextTokens。
func ApplyNomiContextWithTokens(options map[string]any, method string, contextOf func(role string, longContext *bool, contextTokens *float64) *u.Obj) {
	if _, ok := options["context"]; ok {
		return
	}
	if p, ok := options["provider"]; ok && u.Truthy(p) {
		return
	}
	info := contextOf(ChatRoleOf(options["role"], method), ExtraLongContext(options), ExtraContextTokens(options))
	if info == nil {
		return
	}
	options["context"] = map[string]any{"maxTokens": info.Get("budget"), "maxMessages": float64(NomiMaxMessages)}
}
