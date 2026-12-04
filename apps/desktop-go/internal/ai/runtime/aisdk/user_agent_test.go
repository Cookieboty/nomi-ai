package aisdk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/llm"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestExactUserAgentAllProtocolsAndModes(t *testing.T) {
	orig := hostports.AppVersion
	t.Cleanup(func() { hostports.AppVersion = orig })
	hostports.AppVersion = "2.5.12"

	for _, tc := range []struct {
		proto string
		gen   string
		sse   string
	}{
		{
			proto: "openai-chat",
			gen:   `{"id":"c1","object":"chat.completion","created":1,"model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
			sse: sse(
				`{"id":"c1","choices":[{"index":0,"delta":{"content":"ok"}}]}`,
				`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`{"id":"c1","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
			),
		},
		{
			proto: "openai-responses",
			gen:   `{"id":"r1","created_at":1700000000,"model":"m1","output":[{"type":"message","id":"m_1","role":"assistant","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`,
			sse: "data: " + `{"type":"response.created","sequence_number":0,"response":{"id":"r1","created_at":1700000000,"model":"m1"}}` + "\n\n" +
				"data: " + `{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"m_1","role":"assistant","status":"in_progress","content":[]}}` + "\n\n" +
				"data: " + `{"type":"response.output_text.delta","sequence_number":2,"item_id":"m_1","output_index":0,"content_index":0,"delta":"ok"}` + "\n\n" +
				"data: " + `{"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":{"type":"message","id":"m_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}}` + "\n\n" +
				"data: " + `{"type":"response.completed","sequence_number":4,"response":{"id":"r1","incomplete_details":null,"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}` + "\n\n",
		},
		{
			proto: "anthropic",
			gen:   `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
			sse: "event: message_start\ndata: " + `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}` + "\n\n" +
				"event: content_block_start\ndata: " + `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
				"event: content_block_delta\ndata: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}` + "\n\n" +
				"event: message_delta\ndata: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}` + "\n\n" +
				"event: message_stop\ndata: " + `{"type":"message_stop"}` + "\n\n",
		},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			var mu sync.Mutex
			var uas []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				uas = append(uas, r.Header.Get("User-Agent"))
				n := len(uas)
				mu.Unlock()
				if n == 1 {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.gen))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(tc.sse))
			}))
			t.Cleanup(srv.Close)

			p, err := NewProvider(Options{
				ID:             "gw",
				Protocol:       tc.proto,
				BaseURL:        srv.URL + "/v1",
				APIKey:         "sk-1",
				DefaultModel:   "m1",
				ExactUserAgent: hostports.NomiUserAgent(),
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Chat(context.Background(), &llm.ChatRequest{
				ReqID:    "c1",
				Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}},
			}); err != nil {
				t.Fatal(err)
			}
			if err := p.Stream(context.Background(), &llm.ChatRequest{
				ReqID:    "s1",
				Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}},
			}, func(llm.ChatChunk) {}); err != nil {
				t.Fatal(err)
			}
			if len(uas) != 2 || uas[0] != "nomi/2.5.12" || uas[1] != "nomi/2.5.12" {
				t.Fatalf("got UAs = %v, want both nomi/2.5.12", uas)
			}
		})
	}
}

func TestExactUserAgentRespectsCustomOverridesAndEnvConfig(t *testing.T) {
	orig := hostports.AppVersion
	t.Cleanup(func() { hostports.AppVersion = orig })
	hostports.AppVersion = "2.5.12"

	envOpts := EnvProviderConfig(llm.LLMProviderEntry{ID: "deepseek", APIKey: "sk-1"})
	if envOpts.ExactUserAgent != "nomi/2.5.12" {
		t.Fatalf("EnvProviderConfig ExactUserAgent = %q, want nomi/2.5.12", envOpts.ExactUserAgent)
	}

	for _, tc := range []struct {
		name    string
		ua      string
		headers *u.Obj
		want    string
	}{
		{name: "custom UserAgent field", ua: "custom-ua/1.0", want: "custom-ua/1.0 ai-sdk-openai-compatible/"},
		{name: "custom lowercase user-agent header", headers: u.NewObj("user-agent", "hdr-ua/2.0"), want: "hdr-ua/2.0 ai-sdk-openai-compatible/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotUA string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotUA = r.Header.Get("User-Agent")
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sse(
					`{"id":"c1","choices":[{"index":0,"delta":{"content":"ok"}}]}`,
					`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				)))
			}))
			t.Cleanup(srv.Close)

			p, err := NewProvider(Options{
				ID:             "gw",
				Protocol:       "openai-chat",
				BaseURL:        srv.URL + "/v1",
				APIKey:         "sk-1",
				DefaultModel:   "m1",
				UserAgent:      tc.ua,
				Headers:        tc.headers,
				ExactUserAgent: hostports.NomiUserAgent(),
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Stream(context.Background(), &llm.ChatRequest{
				ReqID:    "s1",
				Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}},
			}, func(llm.ChatChunk) {}); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(gotUA, tc.want) {
				t.Fatalf("got UA = %q, want prefix %q", gotUA, tc.want)
			}
		})
	}
}
