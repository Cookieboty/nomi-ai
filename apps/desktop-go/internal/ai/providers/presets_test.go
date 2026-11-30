package providers

import (
	"testing"

	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestFindPresetRouterOne(t *testing.T) {
	p := FindPreset("routerone")
	if p == nil {
		t.Fatal("routerone preset not found")
	}
	if got := p.Get("id"); got != "routerone" {
		t.Fatalf("id = %v", got)
	}
	if got := p.Get("protocol"); got != "openai-chat" {
		t.Fatalf("protocol = %v", got)
	}
	if got := p.Get("baseURL"); got != "https://gateway.routerone.ai/v1" {
		t.Fatalf("baseURL = %v", got)
	}
	urls, ok := p.Get("urls").(*u.Obj)
	if !ok {
		t.Fatalf("urls = %T", p.Get("urls"))
	}
	if got := urls.Get("chat"); got != "https://gateway.routerone.ai/v1" {
		t.Fatalf("urls.chat = %v", got)
	}
	if got := urls.Get("responses"); got != "https://gateway.routerone.ai/v1" {
		t.Fatalf("urls.responses = %v", got)
	}
	if got := urls.Get("messages"); got != "https://gateway.routerone.ai" {
		t.Fatalf("urls.messages = %v", got)
	}
	if got := p.Get("modelsEndpoint"); got != true {
		t.Fatalf("modelsEndpoint = %v", got)
	}
	if got := p.Get("icon"); got != "routerone" {
		t.Fatalf("icon = %v", got)
	}
	if got := p.Get("requiresApiKey"); got != true {
		t.Fatalf("requiresApiKey = %v", got)
	}
}

// RouterOne is findable by keyword: 2.5.5 没有 SearchPresets，预设列表按 keywords 做关键词匹配，
// 这里守住 routerone 的 keywords 里有用户会输入的写法。
func TestRouterOnePresetKeywords(t *testing.T) {
	p := FindPreset("routerone")
	if p == nil {
		t.Fatal("routerone preset not found")
	}
	raw, ok := p.Get("keywords").([]any)
	if !ok {
		t.Fatalf("keywords = %T", p.Get("keywords"))
	}
	keywords := make(map[string]bool, len(raw))
	for _, k := range raw {
		if s, ok := k.(string); ok {
			keywords[s] = true
		}
	}
	for _, q := range []string{"routerone", "router one"} {
		if !keywords[q] {
			t.Fatalf("routerone keywords %v do not contain %q", raw, q)
		}
	}
}

// Amux is unchanged by the RouterOne preset.
func TestFindPresetAmuxUnchanged(t *testing.T) {
	p := FindPreset("amux")
	if p == nil {
		t.Fatal("amux preset not found")
	}
	if got := p.Get("baseURL"); got != "https://gateway.amux.ai/v1" {
		t.Fatalf("baseURL = %v", got)
	}
	urls, ok := p.Get("urls").(*u.Obj)
	if !ok {
		t.Fatalf("urls = %T", p.Get("urls"))
	}
	for _, w := range []string{"chat", "responses", "messages"} {
		if got := urls.Get(w); got != "https://gateway.amux.ai/v1" {
			t.Fatalf("urls.%s = %v", w, got)
		}
	}
}
