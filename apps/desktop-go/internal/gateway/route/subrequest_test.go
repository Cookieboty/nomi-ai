package route

import (
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/clients"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/config"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func parseRawObj(t *testing.T, s string) *u.Obj {
	t.Helper()
	v, err := u.ParseString(s)
	if err != nil {
		t.Fatal(err)
	}
	o, _ := v.(*u.Obj)
	return o
}

func TestIsAuxiliarySubrequest(t *testing.T) {
	pos := []struct {
		name, wire, json string
	}{
		{
			name: "small max_tokens title request",
			wire: "messages",
			json: `{"model":"claude-sonnet-4-5","max_tokens":128,"messages":[{"role":"user","content":"Summarize"}]}`,
		},
		{
			name: "concise title prompt without max_tokens",
			wire: "chat",
			json: `{"model":"gpt-5","messages":[{"role":"system","content":"Generate a concise title for this conversation."},{"role":"user","content":"How do I sort a slice?"}]}`,
		},
		{
			name: "isNewTopic helper prompt",
			wire: "messages",
			json: `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"Please return isNewTopic and title in JSON."}]}`,
		},
		{
			name: "gemini maxOutputTokens small",
			wire: "gemini",
			json: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":256}}`,
		},
		{
			name: "responses max_output_tokens small",
			wire: "responses",
			json: `{"model":"gpt-5","max_output_tokens":100,"input":"command prefix for ls -la"}`,
		},
	}
	for _, tc := range pos {
		if !IsAuxiliarySubrequest(tc.wire, parseRawObj(t, tc.json), "claude") {
			t.Errorf("%s: want auxiliary=true, got false", tc.name)
		}
	}

	neg := []struct {
		name, wire, json string
	}{
		{
			name: "has tools even with small max_tokens",
			wire: "messages",
			json: `{"model":"claude-sonnet-4-5","max_tokens":256,"tools":[{"name":"bash","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"Generate a concise title"}]}`,
		},
		{
			name: "thinking enabled",
			wire: "messages",
			json: `{"model":"claude-sonnet-4-5","max_tokens":256,"thinking":{"type":"enabled","budget_tokens":4096},"messages":[{"role":"user","content":"Summarize this conversation"}]}`,
		},
		{
			name: "high reasoning effort",
			wire: "chat",
			json: `{"model":"gpt-5","max_completion_tokens":256,"reasoning":{"effort":"high"},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "normal coding turn without small token limit",
			wire: "chat",
			json: `{"model":"gpt-5","messages":[{"role":"user","content":"Fix the race condition in internal/gateway/server/affinity.go"}]}`,
		},
		{
			name: "too many messages",
			wire: "chat",
			json: `{"model":"gpt-5","max_tokens":256,"messages":[{},{},{},{},{},{},{}]}`,
		},
		{
			name: "prompt exceeds char budget",
			wire: "chat",
			json: `{"model":"gpt-5","max_tokens":256,"messages":[{"role":"user","content":"` + strings.Repeat("x", subrequestMaxChars+1) + `"}]}`,
		},
	}
	for _, tc := range neg {
		if IsAuxiliarySubrequest(tc.wire, parseRawObj(t, tc.json), "claude") {
			t.Errorf("%s: want auxiliary=false, got true", tc.name)
		}
	}
}

func TestHelperModelOfAndClients(t *testing.T) {
	main := "p/main"
	summary := "p/summary"
	small := "p/small"
	cfg := &config.GatewayConfig{
		HelperModel: "p/global-helper",
		Clients: map[string]*config.ClientRuntime{
			"claude": {Models: config.ClientModels{Main: &main, Small: &small, Tiers: map[string]string{"haiku": "p/haiku"}}},
			"codex":  {Models: config.ClientModels{Main: &main}},
		},
	}
	if got := HelperModelOf(cfg, "claude", &config.ClientModels{Summary: &summary, Small: &small}); got != summary {
		t.Fatalf("binding summary priority = %q", got)
	}
	if got := HelperModelOf(cfg, "claude", nil); got != small {
		t.Fatalf("client small fallback = %q", got)
	}
	if got := HelperModelOf(cfg, "codex", nil); got != "p/global-helper" {
		t.Fatalf("global HelperModel fallback = %q", got)
	}

	grokSpec := clients.ClientSpecOf("grok")
	if hit := clients.BuiltinSlot(grokSpec, "grok-3-mini-fast"); hit == nil || hit.How != "helper" {
		t.Fatalf("grok mini/fast slot = %+v", hit)
	}
	geminiSpec := clients.ClientSpecOf("gemini")
	if hit := clients.BuiltinSlot(geminiSpec, "gemini-2.5-flash"); hit == nil || hit.How != "helper" {
		t.Fatalf("gemini flash slot = %+v", hit)
	}
}
