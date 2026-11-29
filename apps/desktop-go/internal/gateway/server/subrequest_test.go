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
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/modelid"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/route"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func subrequestTestConfig(subrequestRouting *bool) *config.GatewayConfig {
	pMain := u.NewObj(
		"id", "p-main",
		"name", "MainProvider",
		"enabled", true,
		"urls", u.NewObj("chat", "http://127.0.0.1:18911/main/v1"),
		"keys", []any{u.NewObj("id", "k-main", "value", "key-main", "enabled", true)},
		"models", []any{u.NewObj("id", "opus-big", "enabled", true, "reasoning", true)},
	)
	pHelp := u.NewObj(
		"id", "p-help",
		"name", "HelpProvider",
		"enabled", true,
		"urls", u.NewObj("chat", "http://127.0.0.1:18911/help/v1"),
		"keys", []any{u.NewObj("id", "k-help", "value", "key-help", "enabled", true)},
		"models", []any{u.NewObj("id", "haiku-fast", "enabled", true)},
	)
	clients := u.NewObj(
		"codex", u.NewObj("token", "tok-codex", "models", u.NewObj("main", "p-main/opus-big")),
	)
	root := u.NewObj(
		"host", "127.0.0.1",
		"port", 18721.0,
		"helperModel", "p-help/haiku-fast",
		"providers", []any{pMain, pHelp},
		"clients", clients,
		"allowedPrivateHosts", []any{"127.0.0.1:18911"},
	)
	if subrequestRouting != nil {
		root.Set("subrequestRouting", *subrequestRouting)
	}
	var cfg config.GatewayConfig
	if err := json.Unmarshal([]byte(u.Stringify(root)), &cfg); err != nil {
		panic(err)
	}
	return &cfg
}

func TestSubrequestTieredRoutingAndSideEffectIsolation(t *testing.T) {
	type recorded struct {
		path, model, effort string
	}
	var mu sync.Mutex
	var calls []recorded

	cfg := subrequestTestConfig(nil) // SubrequestRouting nil => enabled by default
	bindings := route.NewBindingTable()
	g := CreateGateway(cfg, GatewayHooks{
		Bindings: bindings,
		FetchImpl: func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			obj, _ := u.Parse(raw)
			o, _ := obj.(*u.Obj)
			rec := recorded{
				path:   req.URL.Path,
				model:  u.Str(o.Get("model")),
				effort: u.Str(o.Get("reasoning_effort")),
			}
			mu.Lock()
			calls = append(calls, rec)
			mu.Unlock()

			respModel := "opus-big-actual"
			if strings.HasPrefix(req.URL.Path, "/help/") {
				respModel = "haiku-fast-actual"
			}
			reply := `{"id":"c1","object":"chat.completion","created":1,"model":"` + respModel + `",` +
				`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
				`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(reply)),
				Request:    req,
			}, nil
		},
	})
	defer g.Stop()

	high := "high"
	mainModel := "p-main/opus-big"
	helperModel := "p-help/haiku-fast"
	tok1 := "nomi-tab-subreq1-0123456789abcdefghijklmnopqrstuvwxyz"
	if err := bindings.Add(&route.TabBinding{
		TokenHash:  route.HashTabToken(tok1),
		Client:     "codex",
		TabID:      "tab-subreq-1",
		Generation: 1,
		Effort:     &high,
		Models:     &config.ClientModels{Main: &mainModel, Summary: &helperModel},
	}); err != nil {
		t.Fatal(err)
	}

	send := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1:18721/v1/chat/completions", bytes.NewReader([]byte(body)))
		req.Host = "127.0.0.1:18721"
		req.RequestURI = "/v1/chat/completions"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok1)
		req.Header.Set("x-claude-code-session-id", "sess-iso-1")
		req.Header.Set("prompt_cache_key", "owner-iso-1")
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		return rec
	}

	// 1. 主请求进入 p-main/opus-big，建立 affinity、sessions、TabKey 观测与 Effort
	mainRec := send(`{"model":"opus-big","messages":[{"role":"user","content":"Implement feature X"}]}`)
	if mainRec.Code != 200 {
		t.Fatalf("main request status = %d body=%s", mainRec.Code, mainRec.Body.String())
	}

	// 2. 轻量标题子请求（同一 session）应改派到 p-help/haiku-fast，且严格隔离四大影响面
	subRec := send(`{"model":"opus-big","max_tokens":128,"messages":[{"role":"user","content":"Generate a concise title for this conversation"}]}`)
	if subRec.Code != 200 {
		t.Fatalf("subrequest status = %d body=%s", subRec.Code, subRec.Body.String())
	}

	mu.Lock()
	gotCalls := append([]recorded(nil), calls...)
	mu.Unlock()
	if len(gotCalls) != 2 {
		t.Fatalf("expected 2 upstream calls, got %+v", gotCalls)
	}
	if !strings.HasPrefix(gotCalls[1].path, "/help/") || gotCalls[1].model != "haiku-fast" {
		t.Fatalf("subrequest should route to helper model, got %+v", gotCalls[1])
	}
	if gotCalls[1].effort != "" {
		t.Fatalf("subrequest must strip binding.Effort, got effort=%q", gotCalls[1].effort)
	}

	// 隔离检查 1：affinity 仍指向主供应商 p-main
	if aff := g.affinity.Get("codex:cc:sess-iso-1"); aff == nil || aff.ProviderID != "p-main" {
		t.Fatalf("affinity polluted by subrequest: %+v", aff)
	}
	// 隔离检查 2：sessions 未被 p-help 覆写
	if !g.sessions.CanKeep("codex:cc:sess-iso-1", "p-main", "k-main", "chat") {
		t.Fatalf("session owner polluted by subrequest")
	}
	// 隔离检查 3：TabKey 观测到的模型名仍为主模型 opus-big-actual
	if obs, ok := modelid.Latest(modelid.TabKey("tab-subreq-1")); !ok || obs.Response != "opus-big-actual" {
		t.Fatalf("TabKey model display polluted by subrequest: ok=%v obs=%+v", ok, obs)
	}

	// 3. 显式关闭 subrequestRouting 后，相同子请求走主模型
	off := false
	g.Update(subrequestTestConfig(&off))
	tok2 := "nomi-tab-subreq2-0123456789abcdefghijklmnopqrstuvwxyz"
	if err := bindings.Add(&route.TabBinding{
		TokenHash:  route.HashTabToken(tok2),
		Client:     "codex",
		TabID:      "tab-subreq-2",
		Generation: 1,
		Effort:     &high,
		Models:     &config.ClientModels{Main: &mainModel, Summary: &helperModel},
	}); err != nil {
		t.Fatal(err)
	}
	reqOff := httptest.NewRequest("POST", "http://127.0.0.1:18721/v1/chat/completions", bytes.NewReader([]byte(`{"model":"opus-big","max_tokens":128,"messages":[{"role":"user","content":"Generate a concise title"}]}`)))
	reqOff.Host = "127.0.0.1:18721"
	reqOff.RequestURI = "/v1/chat/completions"
	reqOff.Header.Set("Content-Type", "application/json")
	reqOff.Header.Set("Authorization", "Bearer "+tok2)
	recOff := httptest.NewRecorder()
	g.ServeHTTP(recOff, reqOff)
	if recOff.Code != 200 {
		t.Fatalf("disabled subrequest status = %d", recOff.Code)
	}
	mu.Lock()
	third := calls[2]
	mu.Unlock()
	if !strings.HasPrefix(third.path, "/main/") || third.model != "opus-big" {
		t.Fatalf("subrequestRouting=false must keep main model, got %+v", third)
	}
}
