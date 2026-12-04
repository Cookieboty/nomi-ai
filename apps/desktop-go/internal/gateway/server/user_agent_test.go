package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/config"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func userAgentTestConfig() *config.GatewayConfig {
	p := u.NewObj(
		"id", "p1",
		"name", "P1",
		"enabled", true,
		"urls", u.NewObj(
			"chat", "http://127.0.0.1:18904/v1",
			"responses", "http://127.0.0.1:18904/v1",
			"messages", "http://127.0.0.1:18904",
		),
		"keys", []any{u.NewObj("id", "k1", "value", "sk-1", "enabled", true)},
		"models", []any{u.NewObj("id", "m1", "enabled", true)},
	)
	clients := u.NewObj(
		"nomi", u.NewObj("token", "tok-nomi", "models", u.NewObj("main", "p1/m1")),
		"claude", u.NewObj("token", "tok-claude", "models", u.NewObj("main", "p1/m1")),
		"codex", u.NewObj("token", "tok-codex", "models", u.NewObj("main", "p1/m1")),
	)
	root := u.NewObj(
		"host", "127.0.0.1",
		"port", 18723.0,
		"failoverEnabled", false,
		"providers", []any{p},
		"clients", clients,
		"allowedPrivateHosts", []any{"127.0.0.1:18904"},
	)
	var cfg config.GatewayConfig
	if err := json.Unmarshal([]byte(u.Stringify(root)), &cfg); err != nil {
		panic(err)
	}
	return &cfg
}

func TestGatewayUserAgentPerClient(t *testing.T) {
	orig := hostports.AppVersion
	t.Cleanup(func() { hostports.AppVersion = orig })
	hostports.AppVersion = "2.5.12"

	var mu sync.Mutex
	var seen []string
	g := CreateGateway(userAgentTestConfig(), GatewayHooks{
		FetchImpl: func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			seen = append(seen, req.Header.Get("User-Agent"))
			mu.Unlock()
			var reply string
			switch {
			case strings.HasSuffix(req.URL.Path, "/messages/count_tokens"):
				reply = `{"input_tokens":5}`
			case strings.HasSuffix(req.URL.Path, "/messages"):
				reply = `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
			case strings.HasSuffix(req.URL.Path, "/responses"):
				reply = `{"id":"resp_1","object":"response","model":"m1","status":"completed","output":[{"type":"message","id":"m_1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
			default:
				reply = `{"id":"c1","object":"chat.completion","created":1,"model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(reply)),
				Request:    req,
			}, nil
		},
	})
	defer g.Stop()

	call := func(path, authHeader, authVal, ua, body string) {
		t.Helper()
		req := httptest.NewRequest("POST", "http://127.0.0.1:18723"+path, bytes.NewReader([]byte(body)))
		req.Host = "127.0.0.1:18723"
		req.RequestURI = path
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(authHeader, authVal)
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s failed: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// Nomi：chat、messages、count_tokens 全部发送 nomi/2.5.12
	call("/v1/chat/completions", "Authorization", "Bearer tok-nomi", "ai-sdk-openai-compatible/3.0.67 node.js/24",
		`{"model":"p1/m1","messages":[{"role":"user","content":"hi"}]}`)
	call("/v1/messages", "x-api-key", "tok-nomi", "ai-sdk-anthropic/4.0.78 node.js/24",
		`{"model":"p1/m1","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	call("/v1/messages/count_tokens", "x-api-key", "tok-nomi", "ai-sdk-anthropic/4.0.78 node.js/24",
		`{"model":"p1/m1","messages":[{"role":"user","content":"hi"}]}`)

	// Claude Code：原样透传 claude-cli UA
	claudeUA := "claude-cli/2.1.89 (external, cli)"
	call("/v1/messages", "x-api-key", "tok-claude", claudeUA,
		`{"model":"claude-sonnet-4-6","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)

	// Codex：原样透传 codex_cli_rs UA
	codexUA := "codex_cli_rs/0.87.0 (Mac OS 26.2.0; arm64)"
	call("/v1/responses", "Authorization", "Bearer tok-codex", codexUA,
		`{"model":"gpt-5.4","input":"hi"}`)

	want := []string{"nomi/2.5.12", "nomi/2.5.12", "nomi/2.5.12", claudeUA, codexUA}
	if len(seen) != len(want) {
		t.Fatalf("seen=%v want=%v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("req[%d] User-Agent = %q, want %q", i, seen[i], want[i])
		}
	}
}
