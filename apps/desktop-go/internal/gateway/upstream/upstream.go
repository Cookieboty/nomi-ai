package upstream

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/cand"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/config"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/intent"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/ir"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models"
	mreq "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models/rules/request"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/providers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/request"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/route"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var reV1 = regexp.MustCompile(`/v1$`)

// URLOpts is upstreamUrl's opts.
type URLOpts struct{ Stream, CountTokens bool }

// URL is upstreamUrl.
func URL(wire, base, model string, opts URLOpts) string {
	b := trailingSlashes.ReplaceAllString(base, "")
	switch wire {
	case "messages":
		v1 := b
		if !reV1.MatchString(b) {
			v1 = b + "/v1"
		}
		if opts.CountTokens {
			return v1 + "/messages/count_tokens"
		}
		return v1 + "/messages"
	case "responses":
		return b + "/responses"
	case "chat":
		return b + "/chat/completions"
	case "gemini":
		op := "generateContent"
		if opts.CountTokens {
			op = "countTokens"
		} else if opts.Stream {
			op = "streamGenerateContent?alt=sse"
		}
		return b + "/models/" + GeminiModelPath(model) + ":" + op
	}
	return "undefined"
}

var defaultAuth = map[string]string{"messages": "x-api-key", "responses": "bearer", "chat": "bearer", "gemini": "x-goog-api-key"}

// HeaderOpts is upstreamHeaders' opts. ClientHeaders values are string or []string.
type HeaderOpts struct {
	Client        string
	Stream        bool
	ClientHeaders map[string]any
	SameWire      bool
	// Session 是会话稳定的亲和 ID；供应商的 quirks.sessionHeader 指定头名时发出去
	Session string
}

// standardClaudeWindow：超过这个窗口要 context-1m beta（Anthropic 的标准窗口）
const standardClaudeWindow = 200_000

// WantsContext1m = wantsContext1m(c)：给第三方 Messages 上游补 context-1m beta——Claude 系列（自己的名字，
// 或用户指定按哪个模型处理）、生效窗口超过 200K、这家没拒绝过（rectify 'beta'）；官方 Anthropic 不补
func WantsContext1m(c *cand.Candidate) bool {
	if c.Wire != "messages" || IsAnthropicOfficial(c) {
		return false
	}
	for _, f := range c.Rectify {
		if f == "beta" {
			return false
		}
	}
	name := c.UpstreamModel
	for i := range c.Provider.Models {
		m := &c.Provider.Models[i]
		if c.Provider.ID+"/"+m.ID == c.PublicModel && m.Like != nil && *m.Like != "" {
			name = *m.Like
			break
		}
	}
	fam := ""
	window := 0.0
	if c.Model != nil {
		fam, _ = c.Model.Get("family").(string)
		if lim, ok := c.Model.Get("limits").(*u.Obj); ok && lim != nil {
			if v, ok := lim.Get("input").(float64); ok {
				window = v
			} else if v, ok := lim.Get("context").(float64); ok {
				window = v
			}
		}
	}
	return claudeModel(fam, name) && window > standardClaudeWindow
}

// claudeModel：上游是 Claude 系列（族名或模型名）。跨协议时 client-default 的思考只留给它们。
func claudeModel(family, name string) bool {
	return strings.HasPrefix(strings.ToLower(family), "claude") || strings.HasPrefix(models.BareModelID(name), "claude")
}

func upstreamIsClaude(c *cand.Candidate) bool {
	fam, name := "", c.UpstreamModel
	if c.Model != nil {
		fam, _ = c.Model.Get("family").(string)
	}
	for i := range c.Provider.Models {
		m := &c.Provider.Models[i]
		if c.Provider.ID+"/"+m.ID == c.PublicModel && m.Like != nil && *m.Like != "" {
			name = *m.Like
			break
		}
	}
	return claudeModel(fam, name)
}

// shouldRenderReasoning：跨协议时，Claude Code 总会带的 thinking.budget_tokens 被标成
// client-default。那不是用户要开思考。非 Claude 上游不据此 RenderReasoning。
// 用户或标签明确设了档位（source 变成 binding / explicit）仍照常写。
func shouldRenderReasoning(eff *intent.Intent, c *cand.Candidate) bool {
	if eff == nil {
		return false
	}
	if eff.Source == "client-default" && !upstreamIsClaude(c) {
		return false
	}
	return true
}

func hasHeaderFold(h *u.Obj, name string) bool {
	if h == nil {
		return false
	}
	for _, k := range h.Keys() {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// Headers is upstreamHeaders: an ordered name → value object (JS key order).
func Headers(c *cand.Candidate, opts HeaderOpts) *u.Obj {
	h := u.NewObj("Content-Type", "application/json")
	if opts.Stream {
		h.Set("Accept", "text/event-stream")
	} else {
		h.Set("Accept", "application/json")
	}
	auth := defaultAuth[c.Wire]
	if d := c.Provider.Detected[c.Wire]; d != nil && d.Auth != "" {
		auth = d.Auth
	}
	if c.Key.Value != "" {
		switch auth {
		case "x-api-key":
			h.Set("x-api-key", c.Key.Value)
		case "x-goog-api-key":
			h.Set("x-goog-api-key", c.Key.Value)
		default:
			h.Set("Authorization", "Bearer "+c.Key.Value)
		}
	}
	header := func(name string) string {
		s, _ := opts.ClientHeaders[name].(string)
		return s
	}
	if c.Wire == "messages" {
		v := ""
		if opts.SameWire {
			v = header("anthropic-version")
		}
		if v == "" {
			v = "2023-06-01"
		}
		h.Set("anthropic-version", v)
		beta := ""
		if opts.SameWire {
			beta = header("anthropic-beta")
		}
		if beta != "" && !IsAnthropicOfficial(c) {
			beta = providers.FilterAnthropicBeta(beta)
		}
		// 声明了超过 200K 的 Claude 模型：补上 context-1m；上游拒绝时去掉重试并记住（rectify 'beta'）
		if WantsContext1m(c) {
			if beta != "" {
				beta += "," + route.Context1mBeta
			} else {
				beta = route.Context1mBeta
			}
		}
		if beta != "" {
			h.Set("anthropic-beta", beta)
		}
	}
	var ua string
	if c.Provider.UserAgent != nil {
		ua = *c.Provider.UserAgent
	} else if opts.Client == "nomi" {
		if !hasHeaderFold(c.Provider.Headers, "User-Agent") {
			if q := providers.QuirksOf(c.Provider, c.Wire); q != nil && q.UserAgent != "" {
				ua = q.UserAgent
			} else {
				ua = hostports.NomiUserAgent()
			}
		}
	} else if opts.SameWire {
		ua = header("user-agent")
	} else if q := providers.QuirksOf(c.Provider, c.Wire); q != nil {
		ua = q.UserAgent
	}
	if ua != "" {
		h.Set("User-Agent", ua)
	}
	if q := providers.QuirksOf(c.Provider, c.Wire); q != nil && opts.Session != "" {
		if name := config.SanitizeHeaderName(q.SessionHeader); name != "" && !hasHeaderFold(c.Provider.Headers, name) {
			h.Set(name, opts.Session)
		}
	}
	if c.Provider.Headers != nil {
		h.Assign(c.Provider.Headers)
	}
	return h
}

// BodyOpts is upstreamBody's opts.
type BodyOpts struct {
	Stream        bool
	IngressModel  *string
	Notes         *[]string
	Client        string
	BindingEffort *string
}

// spread is `{ ...v }` for any JSON value.
func spread(v any) *u.Obj {
	switch x := v.(type) {
	case *u.Obj:
		return x.Clone()
	case []any:
		o := u.NewObj()
		for i, e := range x {
			o.Set(strconv.Itoa(i), e)
		}
		return o
	case string:
		o := u.NewObj()
		for i, c := range utf16.Encode([]rune(x)) {
			o.Set(strconv.Itoa(i), string(utf16.Decode([]uint16{c})))
		}
		return o
	}
	return u.NewObj()
}

func needsAdaptiveRewrite(body any, m *u.Obj) bool {
	o, ok := body.(*u.Obj)
	if !ok || o == nil {
		return false
	}
	th, _ := o.Get("thinking").(*u.Obj)
	if th == nil {
		return false
	}
	typ, _ := th.Get("type").(string)
	control, _ := at(m, "reasoning", "control").(string)
	isEffortControl := control == "adaptive" || control == "effort"
	if isEffortControl && at(m, "reasoning", "budget") == nil && typ == "enabled" {
		return true
	}
	if isEffortControl && at(m, "reasoning", "canDisable") == false && typ == "disabled" {
		return true
	}
	return false
}

// Body is upstreamBody; the error is UnsupportedParamError (strict models).
func Body(ingress string, c *cand.Candidate, body any, opts BodyOpts) (any, error) {
	var out any
	m := CandidateSpec(c)
	in := intent.ReadIntent(ingress, body, opts.Client)
	if ingress == c.Wire {
		if c.Wire == "gemini" {
			out = body
		} else {
			out = spread(body).Set("model", c.UpstreamModel)
		}
		bound := intent.ApplyUserLevel(in, opts.BindingEffort)
		var efforts []string
		if xs, ok := at(m, "reasoning", "efforts").([]any); ok {
			for _, x := range xs {
				efforts = append(efforts, u.JSString(x))
			}
		}
		unsupported := in != nil && in.Source == "explicit" && in.Effort != "" && len(efforts) > 0 &&
			mreq.FitLevel(in.Effort, efforts) != in.Effort
		legacyThinking := c.Wire == "messages" && needsAdaptiveRewrite(out, m)
		if bound != nil && bound.Source == "binding" {
			out = mreq.RenderReasoning(c.Wire, out, bound, m, opts.Notes).Body
		} else if in != nil && (unsupported || legacyThinking) {
			out = mreq.RenderReasoning(c.Wire, out, in, m, opts.Notes).Body
		}
		if c.CustomToolsAsFunctions && c.Wire == "responses" {
			converted := CustomToolsToFunctions(out)
			if converted != out && opts.Notes != nil {
				*opts.Notes = append(*opts.Notes, "custom 工具已改成函数发出（上游不支持 custom 工具）")
			}
			out = converted
		}
	} else {
		q := providers.QuirksOf(c.Provider, c.Wire)
		passback := (q != nil && q.ReasoningPassback != nil && *q.ReasoningPassback) || at(m, "reasoning", "passback") == "required"
		um := c.UpstreamModel
		out = request.ConvertRequest(ir.Wire(ingress), ir.Wire(c.Wire), body, request.ConvertOptions{
			DecodeOptions: request.DecodeOptions{Model: opts.IngressModel, Stream: opts.Stream},
			EncodeOptions: request.EncodeOptions{ReasoningPassback: passback},
			UpstreamModel: &um,
		})
		if eff := intent.ApplyUserLevel(in, opts.BindingEffort); shouldRenderReasoning(eff, c) {
			out = mreq.RenderReasoning(c.Wire, out, eff, m, opts.Notes).Body
		}
	}
	if c.Wire == "chat" && opts.Stream && u.IsObj(out) {
		out = out.(*u.Obj).Clone().Set("stream", true).Set("stream_options", u.NewObj("include_usage", true))
	}
	out, err := ApplyRequestFixes(c, out, opts.Notes)
	if err != nil {
		return nil, err
	}
	if len(c.Rectify) > 0 {
		var mo *float64
		if f, ok := at(m, "limits", "maxOutput").(float64); ok {
			mo = &f
		}
		notes := opts.Notes
		if notes == nil {
			notes = &[]string{}
		}
		out = route.ApplyRectifiers(c.Wire, out, c.Rectify, mo, notes)
	}
	if len(c.DropParams) > 0 && u.IsObj(out) {
		o := out.(*u.Obj).Clone()
		for _, k := range c.DropParams {
			o.Delete(k)
		}
		out = o
	}
	return out, nil
}
