package grok

import (
	"regexp"
	"strings"

	sh "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/shared"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var grokAnsiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func coalesce(vs ...any) any {
	for _, v := range vs {
		if !sh.IsUndef(v) {
			return v
		}
	}
	return nil
}

func strCo(vs ...any) any {
	for _, v := range vs {
		if s, ok := sh.AsStr(v); ok {
			return s
		}
	}
	return sh.Undef
}

// ParseModels：从会话结果解析模型列表。
func ParseModels(sessionResult any) *util.Obj {
	root := sh.AsObj(sessionResult)
	rawModels := root.Get("models")
	ms := sh.AsObj(rawModels)
	var available []any
	if a, ok := ms.Get("availableModels").([]any); ok {
		available = a
	} else if a, ok := rawModels.([]any); ok {
		available = a
	} else {
		for _, key := range ms.Keys() {
			info := sh.AsObj(sh.AsObj(ms.Get(key)).Get("info"))
			o := info.Clone()
			mid := strCo(info.Get("id"), info.Get("model"))
			if sh.IsUndef(mid) {
				mid = key
			}
			o.Set("modelId", mid)
			o.Set("name", strCo(info.Get("name"), info.Get("display_name")))
			o.Set("_meta", info)
			available = append(available, o)
		}
	}
	models := []any{}
	for _, item := range available {
		o := sh.AsObj(item)
		id := strCo(o.Get("modelId"), o.Get("id"), o.Get("model"))
		if sh.IsUndef(id) {
			continue
		}
		meta := sh.AsObj(o.Get("_meta"))
		rawEfforts := coalesce(meta.Get("reasoningEfforts"), meta.Get("reasoning_efforts"), o.Get("reasoningEfforts"))
		ra, _ := rawEfforts.([]any)
		list := make([]sh.Json, len(ra))
		vals := make([]any, len(ra))
		for i, e := range ra {
			list[i] = sh.AsObj(e)
			vals[i] = coalesce(list[i].Get("value"), list[i].Get("id"))
		}
		efforts := clisdk.NormalizeEfforts(vals)
		var defaultEffort any
		found := false
		for _, e := range list {
			if e.Get("default") == true {
				defaultEffort = coalesce(e.Get("value"), e.Get("id"))
				found = true
				break
			}
		}
		if !found {
			defaultEffort = coalesce(meta.Get("reasoningEffort"), meta.Get("reasoning_effort"), o.Get("reasoningEffort"))
		}
		m := util.NewObj("id", id, "label", strCo(o.Get("name"), o.Get("displayName"), o.Get("display_name")),
			"description", sh.AsStrV(o.Get("description")),
			"reasoning", coalesce(meta.Get("supportsReasoningEffort"), meta.Get("supports_reasoning_effort")) != false && len(efforts) > 0,
			"efforts", sh.StrsAny(efforts))
		if clisdk.IsReasoningEffort(defaultEffort) {
			m.Set("defaultEffort", defaultEffort)
		}
		models = append(models, m)
	}
	if len(models) == 0 {
		if fallback := sh.ParseAcpSessionModels("grok", root); fallback != nil {
			if fbModels, _ := fallback.Get("models").([]any); len(fbModels) > 0 {
				return fallback
			}
		}
	}
	cur := strCo(ms.Get("currentModelId"), root.Get("currentModelId"), root.Get("defaultModel"), root.Get("default_model"))
	var def any
	if !sh.IsUndef(cur) {
		for _, x := range models {
			if x.(*util.Obj).Get("id") == cur {
				def = x
				break
			}
		}
	}
	return sh.CatalogOut("grok", models, def, sessionResult)
}

// ParseInitModels extracts the model catalog embedded in Grok ACP initialize._meta.modelState.
func ParseInitModels(initResult any) *util.Obj {
	root := sh.AsObj(initResult)
	if root == nil {
		return nil
	}
	meta := sh.AsObj(root.Get("_meta"))
	if meta == nil {
		return nil
	}
	modelState := sh.AsObj(meta.Get("modelState"))
	if modelState == nil || modelState.Len() == 0 {
		return nil
	}
	cat := ParseModels(util.NewObj("models", modelState))
	if cat == nil {
		return nil
	}
	models, _ := cat.Get("models").([]any)
	if len(models) == 0 {
		return nil
	}
	return cat
}

func cleanGrokCLILine(line string) string {
	line = strings.TrimRight(line, "\r")
	if idx := strings.LastIndexByte(line, '\r'); idx >= 0 {
		line = line[idx+1:]
	}
	line = grokAnsiRe.ReplaceAllString(line, "")
	return strings.TrimSpace(line)
}

// IsUnauthenticatedCLIOutput reports whether `grok models` output indicates the CLI is not signed in.
func IsUnauthenticatedCLIOutput(stdout string) bool {
	cleaned := strings.ToLower(grokAnsiRe.ReplaceAllString(stdout, ""))
	return strings.Contains(cleaned, "you are not authenticated")
}

// ParseModelsCLI parses plain-text `grok models` output into a normalized model catalog.
func ParseModelsCLI(stdout string) *util.Obj {
	if IsUnauthenticatedCLIOutput(stdout) {
		return sh.CatalogOut("grok", []any{}, nil, nil)
	}
	models := []any{}
	seen := map[string]bool{}
	defaultID := ""
	starredDefaultID := ""

	for _, rawLine := range strings.Split(stdout, "\n") {
		line := cleanGrokCLILine(rawLine)
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if strings.HasPrefix(low, "default model:") {
			rest := strings.TrimSpace(line[len("default model:"):])
			if fields := strings.Fields(rest); len(fields) > 0 && clisdk.IsValidModelID(fields[0]) {
				defaultID = fields[0]
			}
			continue
		}
		if !strings.HasPrefix(line, "* ") && !strings.HasPrefix(line, "- ") {
			continue
		}
		isStar := strings.HasPrefix(line, "* ")
		rest := strings.TrimSpace(line[2:])
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		id := fields[0]
		if !clisdk.IsValidModelID(id) {
			continue
		}
		if (isStar || strings.Contains(low, "(default)")) && starredDefaultID == "" {
			starredDefaultID = id
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, util.NewObj(
			"id", id,
			"label", id,
			"description", sh.Undef,
			"reasoning", false,
			"efforts", []any{},
		))
	}

	if defaultID == "" {
		defaultID = starredDefaultID
	}
	var def any
	if defaultID != "" {
		for _, x := range models {
			if x.(*util.Obj).Get("id") == defaultID {
				def = x
				break
			}
		}
	}
	return sh.CatalogOut("grok", models, def, nil)
}

func ModelArgs(o sh.ModelArgsIn) []string {
	out := []string{}
	if m := sh.TrimModel(o.Model); m != "" {
		out = append(out, "-m", m)
	}
	if o.Effort != "" {
		out = append(out, "--reasoning-effort", o.Effort)
	}
	return out
}
