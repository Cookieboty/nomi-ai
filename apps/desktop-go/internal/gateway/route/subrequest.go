package route

import (
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/config"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

const (
	subrequestMaxOutputLimit = 512
	subrequestMaxMessages    = 6
	subrequestPatternMaxMsgs = 4
	subrequestMaxChars       = 12000
)

var auxiliaryPromptMarkers = []string{
	"generate a concise title",
	"generate a short title",
	"short title for this",
	"conversation title",
	"title for this conversation",
	"topic of this conversation",
	"isnewtopic",
	"is_new_topic",
	"command prefix",
	"command_prefix",
	"summarize this conversation",
	"summary of this conversation",
	"concise summary",
	"write a commit message",
	"generate a commit message",
}

// HelperModelOf returns the preferred helper model ref for the client/binding, falling back to cfg.HelperModel.
func HelperModelOf(cfg *config.GatewayConfig, client string, binding *config.ClientModels) string {
	var clientModels *config.ClientModels
	if cfg != nil && client != "" {
		if c := cfg.Clients[client]; c != nil {
			clientModels = &c.Models
		}
	}
	pick := func(m *config.ClientModels) string {
		if m == nil {
			return ""
		}
		if truthyStr(m.Summary) {
			return *m.Summary
		}
		if truthyStr(m.Small) {
			return *m.Small
		}
		if v := strings.TrimSpace(m.Tiers["haiku"]); v != "" {
			return v
		}
		return ""
	}
	if r := pick(binding); r != "" {
		return r
	}
	if r := pick(clientModels); r != "" {
		return r
	}
	if cfg != nil {
		return strings.TrimSpace(cfg.HelperModel)
	}
	return ""
}

// IsAuxiliarySubrequest classifies whether an incoming gateway request is a lightweight CLI auxiliary call
// (such as title naming, topic detection, command prefix extraction, or short summary) using only raw body fields.
func IsAuxiliarySubrequest(wire string, rawBody *u.Obj, _ string) bool {
	if rawBody == nil {
		return false
	}
	if hasNonEmptySlice(rawBody.Get("tools")) || hasNonEmptySlice(rawBody.Get("functions")) {
		return false
	}
	if hasHeavyReasoning(rawBody) {
		return false
	}

	msgCount, totalChars, combinedText := inspectRawPrompt(wire, rawBody)
	if msgCount == 0 || msgCount > subrequestMaxMessages || totalChars > subrequestMaxChars {
		return false
	}

	if hasSmallMaxTokens(rawBody) && msgCount <= subrequestPatternMaxMsgs {
		return true
	}

	if msgCount <= subrequestPatternMaxMsgs {
		lower := strings.ToLower(combinedText)
		for _, marker := range auxiliaryPromptMarkers {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}

func hasNonEmptySlice(v any) bool {
	arr, ok := v.([]any)
	return ok && len(arr) > 0
}

func hasHeavyReasoning(b *u.Obj) bool {
	if th, ok := b.Get("thinking").(*u.Obj); ok && th != nil {
		if t, _ := th.Get("type").(string); t == "enabled" {
			return true
		}
		if budget, ok := th.Get("budget_tokens").(float64); ok && budget > 0 {
			return true
		}
	}
	if r, ok := b.Get("reasoning").(*u.Obj); ok && r != nil {
		if eff := strings.ToLower(strings.TrimSpace(u.Str(r.Get("effort")))); eff != "" && eff != "none" && eff != "minimal" && eff != "low" {
			return true
		}
	}
	if eff := strings.ToLower(strings.TrimSpace(u.Str(b.Get("reasoning_effort")))); eff != "" && eff != "none" && eff != "minimal" && eff != "low" {
		return true
	}
	if gc, ok := b.Get("generationConfig").(*u.Obj); ok && gc != nil {
		if tc, ok := gc.Get("thinkingConfig").(*u.Obj); ok && tc != nil {
			if budget, ok := tc.Get("thinkingBudget").(float64); ok && budget > 0 {
				return true
			}
		}
	}
	return false
}

func hasSmallMaxTokens(b *u.Obj) bool {
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if n, ok := b.Get(key).(float64); ok && n > 0 && n <= subrequestMaxOutputLimit {
			return true
		}
	}
	if gc, ok := b.Get("generationConfig").(*u.Obj); ok && gc != nil {
		if n, ok := gc.Get("maxOutputTokens").(float64); ok && n > 0 && n <= subrequestMaxOutputLimit {
			return true
		}
	}
	return false
}

func inspectRawPrompt(wire string, b *u.Obj) (count int, chars int, text string) {
	var sb strings.Builder
	appendText := func(s string) {
		if s == "" {
			return
		}
		chars += len(s)
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(s)
	}
	collectContent := func(v any) {
		switch x := v.(type) {
		case string:
			appendText(x)
		case []any:
			for _, item := range x {
				if o, ok := item.(*u.Obj); ok && o != nil {
					if s, ok := o.Get("text").(string); ok {
						appendText(s)
					} else if s, ok := o.Get("content").(string); ok {
						appendText(s)
					} else if s, ok := o.Get("input_text").(string); ok {
						appendText(s)
					}
				} else if s, ok := item.(string); ok {
					appendText(s)
				}
			}
		case *u.Obj:
			if x != nil {
				if s, ok := x.Get("text").(string); ok {
					appendText(s)
				}
			}
		}
	}

	if sys := b.Get("system"); sys != nil {
		collectContent(sys)
	}
	if instr := b.Get("instructions"); instr != nil {
		collectContent(instr)
	}
	if si := b.Get("systemInstruction"); si != nil {
		if o, ok := si.(*u.Obj); ok && o != nil {
			collectContent(o.Get("parts"))
		} else {
			collectContent(si)
		}
	}

	var items []any
	switch wire {
	case "gemini":
		items, _ = b.Get("contents").([]any)
	case "responses":
		switch inp := b.Get("input").(type) {
		case string:
			appendText(inp)
			return 1, chars, sb.String()
		case []any:
			items = inp
		}
		if len(items) == 0 {
			items, _ = b.Get("messages").([]any)
		}
	default:
		items, _ = b.Get("messages").([]any)
	}

	for _, it := range items {
		count++
		if o, ok := it.(*u.Obj); ok && o != nil {
			if o.Has("content") {
				collectContent(o.Get("content"))
			}
			if o.Has("parts") {
				collectContent(o.Get("parts"))
			}
			if o.Has("text") {
				collectContent(o.Get("text"))
			}
		} else {
			collectContent(it)
		}
	}
	return count, chars, sb.String()
}
