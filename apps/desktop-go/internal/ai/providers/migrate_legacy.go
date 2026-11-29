package providers

// migrate_legacy.go：旧版 ai-providers.json（v1 → v2）数据结构迁移，供 gwstore/migrate.go 调用。

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/providers/protocol"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var (
	renamedPresets = map[string]string{"claude": "anthropic", "moonshot": "kimi"}
	openaiSuffix   = regexp.MustCompile(`/openai$`)
)

func orDefault(v, d any) any {
	if nullish(v) {
		return d
	}
	return v
}

func uniq(xs any) ([]any, error) {
	arr, ok := xs.([]any)
	if !ok {
		if nullish(xs) {
			return nil, fmt.Errorf("Cannot read properties of %s (reading 'map')", jsString(xs))
		}
		return nil, errors.New("xs.map is not a function")
	}
	seen := map[string]bool{}
	out := []any{}
	trimmed := make([]string, len(arr))
	for i, x := range arr {
		t, err := callTrim(x, "x")
		if err != nil {
			return nil, err
		}
		trimmed[i] = t
	}
	for _, t := range trimmed {
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}

// migrateProvider：v1 `backend` → v2 `protocol`
func migrateProvider(raw any) (*u.Obj, error) {
	if raw == nil || isUndef(raw) {
		return nil, fmt.Errorf("Cannot read properties of %s (reading 'backend')", jsString(raw))
	}
	r := func(k string) any { return prop(raw, k) }
	backend := jsString(orDefault(r("backend"), "openai-compatible"))
	var proto any
	switch {
	case protocol.IsProtocol(r("protocol")):
		proto = r("protocol")
	case backend == "anthropic":
		proto = "anthropic"
	default:
		proto = "openai-chat"
	}
	baseURL := jsString(orDefault(r("baseURL"), ""))
	if !protocol.IsProtocol(r("protocol")) && backend == "google" {
		proto = "openai-chat"
		if !openaiSuffix.MatchString(protocol.TrimBase(baseURL)) {
			baseURL = protocol.TrimBase(baseURL) + "/openai"
		}
	}
	presetID := jsString(orDefault(r("presetId"), "custom"))
	if n, ok := renamedPresets[presetID]; ok {
		presetID = n
	}
	defaultModel := u.JSTrim(jsString(orDefault(r("defaultModel"), "")))
	var models []any
	if arr, ok := r("models").([]any); ok {
		strs := []any{}
		for _, m := range arr {
			if s := jsString(m); s != "" {
				strs = append(strs, s)
			}
		}
		models, _ = uniq(strs)
	} else if defaultModel != "" {
		models = []any{defaultModel}
	} else {
		models = []any{}
	}
	if defaultModel != "" && !includes(models, defaultModel) {
		models = append([]any{defaultModel}, models...)
	}
	rest := spreadInto(u.NewObj(), raw)
	rest.Delete("backend")
	websiteURL := r("websiteUrl")
	if nullish(websiteURL) {
		websiteURL = prop(FindPreset(presetID), "websiteUrl")
	}
	keys, ok := r("keys").([]any)
	if !ok {
		keys = []any{}
	}
	return rest.
		Set("presetId", presetID).
		Set("protocol", proto).
		Set("baseURL", protocol.TrimBase(baseURL)).
		Set("fullUrl", truthy(r("fullUrl"))).
		Set("defaultModel", defaultModel).
		Set("models", models).
		Set("websiteUrl", websiteURL).
		Set("keys", keys).
		Set("enabled", !strictEq(r("enabled"), false)), nil
}

// MigrateStoreData：读入任意版本的 ai-providers.json → v2（raw 会被就地修改）
func MigrateStoreData(raw any) (*u.Obj, bool, error) {
	if raw == nil || isUndef(raw) {
		return nil, false, fmt.Errorf("Cannot read properties of %s (reading 'version')", jsString(raw))
	}
	version := jsNumber(orDefault(prop(raw, "version"), 1.0))
	providers := []any{}
	if arr, ok := prop(raw, "providers").([]any); ok {
		for _, p := range arr {
			mp, err := migrateProvider(p)
			if err != nil {
				return nil, false, err
			}
			providers = append(providers, mp)
		}
	}
	var routes any = u.NewObj()
	if rv := prop(raw, "routes"); truthy(rv) {
		switch rv.(type) {
		case *u.Obj, []any:
			routes = rv
		}
	}
	activeProviderID := prop(raw, "activeProviderId")
	if ro, ok := routes.(*u.Obj); ok && version < 2 && truthy(prop(ro, "chat")) {
		chat := prop(ro, "chat")
		if chat == nil {
			return nil, false, errors.New("Cannot read properties of null (reading 'providerId')")
		}
		activeProviderID = prop(chat, "providerId")
		for _, pv := range providers {
			p := pv.(*u.Obj)
			if strictEq(prop(p, "id"), prop(chat, "providerId")) {
				if m := prop(chat, "model"); truthy(m) {
					p.Set("defaultModel", m)
					models, _ := p.Get("models").([]any)
					if !includes(models, m) {
						p.Set("models", append([]any{m}, models...))
					}
				}
				break
			}
		}
		ro.Delete("chat")
	}
	var usage any = u.NewObj()
	if uv := prop(raw, "usage"); truthy(uv) {
		switch uv.(type) {
		case *u.Obj, []any:
			usage = uv
		}
	}
	return u.NewObj(
		"version", 2.0,
		"providers", providers,
		"activeProviderId", activeProviderID,
		"routes", routes,
		"usage", usage,
	), version < 2, nil
}
