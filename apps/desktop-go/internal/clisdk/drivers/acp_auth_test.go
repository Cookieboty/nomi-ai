package drivers

import (
	"slices"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestSelectSilentAcpAuthMethodAndInteractiveCheck(t *testing.T) {
	cases := []struct {
		name            string
		init            any
		wantMethod      string
		wantInteractive bool
	}{
		{
			name:            "nil init",
			init:            nil,
			wantMethod:      "",
			wantInteractive: false,
		},
		{
			name: "default cached_token",
			init: O(
				"authMethods", []any{O("id", "cached_token"), O("id", "grok.com")},
				"_meta", O("defaultAuthMethodId", "cached_token"),
			),
			wantMethod:      "cached_token",
			wantInteractive: false,
		},
		{
			name: "default oauth and api_key",
			init: O(
				"authMethods", []any{O("id", "oauth"), O("id", "api_key")},
				"_meta", O("defaultAuthMethodId", "oauth"),
			),
			wantMethod:      "oauth",
			wantInteractive: false,
		},
		{
			name: "default api_key",
			init: O(
				"authMethods", []any{O("id", "api_key")},
				"_meta", O("defaultAuthMethodId", "api_key"),
			),
			wantMethod:      "api_key",
			wantInteractive: false,
		},
		{
			name: "no defaultAuthMethodId prefers cached_token",
			init: O(
				"authMethods", []any{O("id", "grok.com"), O("id", "cached_token")},
			),
			wantMethod:      "cached_token",
			wantInteractive: false,
		},
		{
			name: "interactive only grok.com",
			init: O(
				"authMethods", []any{O("id", "cached_token"), O("id", "grok.com")},
				"_meta", O("defaultAuthMethodId", "grok.com"),
			),
			wantMethod:      "",
			wantInteractive: true,
		},
		{
			name: "interactive without default",
			init: O(
				"authMethods", []any{O("id", "grok.com")},
			),
			wantMethod:      "",
			wantInteractive: true,
		},
		{
			name: "null defaultAuthMethodId with interactive method",
			init: O(
				"authMethods", []any{O("id", "grok.com")},
				"_meta", O("defaultAuthMethodId", nil),
			),
			wantMethod:      "",
			wantInteractive: true,
		},
		{
			name: "null defaultAuthMethodId even with cached_token",
			init: O(
				"authMethods", []any{O("id", "cached_token"), O("id", "grok.com")},
				"_meta", O("defaultAuthMethodId", nil),
			),
			wantMethod:      "",
			wantInteractive: true,
		},
		{
			name: "antigravity 1.5.21 static authMethods allow session/new probe without silent authenticate",
			init: O(
				"authMethods", []any{
					O("id", "oauth-personal", "name", "Log in with Google"),
					O("id", "oauth-business", "name", "Log in with Gemini Enterprise"),
					O("id", "gemini-api-key", "name", "Gemini API key"),
					O("id", "agent-platform", "name", "Gemini Enterprise Agent Platform"),
				},
			),
			wantMethod:      "",
			wantInteractive: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectSilentAcpAuthMethod(tc.init); got != tc.wantMethod {
				t.Fatalf("SelectSilentAcpAuthMethod = %q, want %q", got, tc.wantMethod)
			}
			if got := IsInteractiveOnlyAcpAuth(tc.init); got != tc.wantInteractive {
				t.Fatalf("IsInteractiveOnlyAcpAuth = %v, want %v", got, tc.wantInteractive)
			}
		})
	}
}

func TestAcpDriverStartAuthenticatesBeforeNewSession(t *testing.T) {
	t.Run("sends authenticate methodId=cached_token before session/new", func(t *testing.T) {
		child := newFakeChild()
		var methods []string
		authedMethod := ""
		child.onLine = func(msg *util.Obj) {
			id := msg.Get("id")
			if id == nil {
				return
			}
			method, _ := msg.Get("method").(string)
			methods = append(methods, method)
			switch method {
			case "initialize":
				child.send(O("jsonrpc", "2.0", "id", id, "result", O(
					"protocolVersion", float64(1),
					"authMethods", []any{O("id", "cached_token"), O("id", "grok.com")},
					"_meta", O("defaultAuthMethodId", "cached_token"),
				)))
			case "authenticate":
				authedMethod, _ = getp(msg.Get("params"), "methodId").(string)
				if authedMethod == "" {
					child.send(O("jsonrpc", "2.0", "id", id, "error", O("code", float64(-32000), "message", "missing methodId")))
					return
				}
				child.send(O("jsonrpc", "2.0", "id", id, "result", O()))
			case "session/new":
				if authedMethod == "" {
					child.send(O("jsonrpc", "2.0", "id", id, "error", O("code", float64(-32000), "message", "Authentication required: no auth method id provided")))
					return
				}
				child.send(O("jsonrpc", "2.0", "id", id, "result", O("sessionId", "s-authed")))
			}
		}

		d := NewAcpDriver(AcpDriverOptions{Child: child})
		res, err := d.Start(clisdk.StartOptions{Cwd: "/w"}).Wait()
		if err != nil {
			t.Fatalf("Start failed: %v", err)
		}
		if res.Get("sessionId") != "s-authed" {
			t.Fatalf("sessionId = %v, want s-authed", res.Get("sessionId"))
		}
		if authedMethod != "cached_token" {
			t.Fatalf("authedMethod = %q, want cached_token", authedMethod)
		}
		wantOrder := []string{"initialize", "authenticate", "session/new"}
		if !slices.Equal(methods, wantOrder) {
			t.Fatalf("method order = %v, want %v", methods, wantOrder)
		}
	})

	t.Run("ignores -32601 method not found on older ACP agents", func(t *testing.T) {
		child := newFakeChild()
		child.onLine = func(msg *util.Obj) {
			id := msg.Get("id")
			if id == nil {
				return
			}
			method, _ := msg.Get("method").(string)
			switch method {
			case "initialize":
				child.send(O("jsonrpc", "2.0", "id", id, "result", O(
					"protocolVersion", float64(1),
					"authMethods", []any{O("id", "cached_token")},
					"_meta", O("defaultAuthMethodId", "cached_token"),
				)))
			case "authenticate":
				child.send(O("jsonrpc", "2.0", "id", id, "error", O("code", float64(-32601), "message", "Method not found")))
			case "session/new":
				child.send(O("jsonrpc", "2.0", "id", id, "result", O("sessionId", "s-legacy")))
			}
		}

		d := NewAcpDriver(AcpDriverOptions{Child: child})
		res, err := d.Start(clisdk.StartOptions{Cwd: "/w"}).Wait()
		if err != nil {
			t.Fatalf("Start failed: %v", err)
		}
		if res.Get("sessionId") != "s-legacy" {
			t.Fatalf("sessionId = %v, want s-legacy", res.Get("sessionId"))
		}
	})
}

func TestSelectInteractiveAcpAuthMethod(t *testing.T) {
	cases := []struct {
		name string
		init any
		want string
	}{
		{
			name: "nil init",
			init: nil,
			want: "",
		},
		{
			name: "empty authMethods",
			init: O("authMethods", []any{}),
			want: "",
		},
		{
			name: "antigravity 1.5.22 prefers oauth-personal",
			init: O(
				"authMethods", []any{
					O("id", "oauth-personal", "name", "Log in with Google"),
					O("id", "oauth-business", "name", "Log in with Gemini Enterprise"),
					O("id", "gemini-api-key", "name", "Gemini API key"),
					O("id", "agent-platform", "name", "Gemini Enterprise Agent Platform"),
				},
			),
			want: "oauth-personal",
		},
		{
			name: "oauth-business fallback when no oauth-personal",
			init: O(
				"authMethods", []any{
					O("id", "gemini-api-key", "name", "Gemini API key"),
					O("id", "oauth-business", "name", "Log in with Gemini Enterprise"),
				},
			),
			want: "oauth-business",
		},
		{
			name: "cached_token and grok.com selects grok.com",
			init: O(
				"authMethods", []any{O("id", "cached_token"), O("id", "grok.com")},
			),
			want: "grok.com",
		},
		{
			name: "silent methods only returns empty",
			init: O(
				"authMethods", []any{O("id", "cached_token"), O("id", "api_key")},
			),
			want: "",
		},
		{
			name: "prefers browser over terminal",
			init: O(
				"authMethods", []any{
					O("id", "cli-login", "type", "terminal"),
					O("id", "web-login", "type", "browser"),
				},
			),
			want: "web-login",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectInteractiveAcpAuthMethod(tc.init); got != tc.want {
				t.Fatalf("SelectInteractiveAcpAuthMethod = %q, want %q", got, tc.want)
			}
		})
	}
}
