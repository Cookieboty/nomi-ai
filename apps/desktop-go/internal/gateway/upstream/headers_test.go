package upstream

import (
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/config"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 供应商声明 quirks.sessionHeader 时，把会话稳定 ID 放进该头；没有 quirk 或没有会话时不发。
func TestSessionHeaderQuirk(t *testing.T) {
	p := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	p.Quirks = config.QuirksFromObj(u.NewObj("sessionHeader", "x-opencode-session"))
	c := candOf(p, "m1", "chat")

	h := Headers(c, HeaderOpts{Stream: true, ClientHeaders: map[string]any{}, Session: "nomi:h:s1"})
	if got := h.Get("x-opencode-session"); got != "nomi:h:s1" {
		t.Fatalf("session header = %v", got)
	}

	h2 := Headers(c, HeaderOpts{Stream: true, ClientHeaders: map[string]any{}})
	if h2.Has("x-opencode-session") {
		t.Fatal("session header must be absent without a session")
	}

	plain := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	h3 := Headers(candOf(plain, "m1", "chat"), HeaderOpts{Stream: true, ClientHeaders: map[string]any{}, Session: "nomi:h:s1"})
	if h3.Has("x-opencode-session") {
		t.Fatal("session header must not be sent without the quirk")
	}

	// 前后空白会被清理；非法头名（如换行或冒号）会被丢弃
	trimmed := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	trimmed.Quirks = config.QuirksFromObj(u.NewObj("sessionHeader", "  x-opencode-session \t"))
	h4 := Headers(candOf(trimmed, "m1", "chat"), HeaderOpts{Stream: true, ClientHeaders: map[string]any{}, Session: "nomi:h:s1"})
	if got := h4.Get("x-opencode-session"); got != "nomi:h:s1" {
		t.Fatalf("trimmed session header = %v", got)
	}

	invalid := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	invalid.Quirks = &config.ProviderQuirks{SessionHeader: "bad: header\r\n"}
	h5 := Headers(candOf(invalid, "m1", "chat"), HeaderOpts{Stream: true, ClientHeaders: map[string]any{}, Session: "nomi:h:s1"})
	if h5.Has("bad: header\r\n") || h5.Has("bad") {
		t.Fatalf("invalid session header must not be sent: %s", u.Stringify(h5))
	}

	// 用户自定义 Provider.Headers 中存在不同大小写的同名头时，不重复写入另一份
	override := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	override.Quirks = config.QuirksFromObj(u.NewObj("sessionHeader", "x-opencode-session"))
	override.Headers = u.NewObj("X-Opencode-Session", "custom-session")
	h6 := Headers(candOf(override, "m1", "chat"), HeaderOpts{Stream: true, ClientHeaders: map[string]any{}, Session: "nomi:h:s1"})
	if h6.Has("x-opencode-session") {
		t.Fatalf("duplicate lowercase session header when Provider.Headers defines X-Opencode-Session: %s", u.Stringify(h6))
	}
	if got := h6.Get("X-Opencode-Session"); got != "custom-session" {
		t.Fatalf("custom X-Opencode-Session = %v", got)
	}
}

func TestNomiUserAgentDefaultAndIsolation(t *testing.T) {
	orig := hostports.AppVersion
	t.Cleanup(func() { hostports.AppVersion = orig })
	hostports.AppVersion = "2.5.12"

	base := relay(config.RuntimeModel{ID: "m1", Enabled: true})

	// 1. Nomi 底座：同协议与跨协议默认发送 nomi/<version>，覆盖入站旧 SDK UA
	for _, sameWire := range []bool{true, false} {
		h := Headers(candOf(base, "m1", "chat"), HeaderOpts{
			Client:        "nomi",
			Stream:        true,
			SameWire:      sameWire,
			ClientHeaders: map[string]any{"user-agent": "ai-sdk-openai-compatible/3.0.67 node.js/24"},
		})
		if got := h.Get("User-Agent"); got != "nomi/2.5.12" {
			t.Fatalf("nomi sameWire=%v User-Agent = %v, want nomi/2.5.12", sameWire, got)
		}
	}

	// 2. Nomi 底座：Provider.UserAgent > Provider.Headers["user-agent"] > Quirks.UserAgent > 默认值
	withUA := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	withUA.UserAgent = sp("custom-provider-ua/1.0")
	withUA.Headers = u.NewObj("user-agent", "header-ua/1.0")
	withUA.Quirks = config.QuirksFromObj(u.NewObj("userAgent", "quirk-ua/1.0"))
	if got := Headers(candOf(withUA, "m1", "chat"), HeaderOpts{Client: "nomi", SameWire: true, ClientHeaders: map[string]any{}}).Get("User-Agent"); got != "custom-provider-ua/1.0" {
		t.Fatalf("Provider.UserAgent = %v", got)
	}

	withHdr := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	withHdr.Headers = u.NewObj("user-agent", "header-ua/1.0")
	withHdr.Quirks = config.QuirksFromObj(u.NewObj("userAgent", "quirk-ua/1.0"))
	hHdr := Headers(candOf(withHdr, "m1", "chat"), HeaderOpts{Client: "nomi", SameWire: true, ClientHeaders: map[string]any{}})
	if hHdr.Has("User-Agent") {
		t.Fatalf("must not write duplicate User-Agent when lowercase user-agent is in Provider.Headers: %s", u.Stringify(hHdr))
	}
	if got := hHdr.Get("user-agent"); got != "header-ua/1.0" {
		t.Fatalf("Provider.Headers user-agent = %v", got)
	}

	withQuirk := relay(config.RuntimeModel{ID: "m1", Enabled: true})
	withQuirk.Quirks = config.QuirksFromObj(u.NewObj("userAgent", "quirk-ua/1.0"))
	if got := Headers(candOf(withQuirk, "m1", "chat"), HeaderOpts{Client: "nomi", SameWire: true, ClientHeaders: map[string]any{}}).Get("User-Agent"); got != "quirk-ua/1.0" {
		t.Fatalf("Quirks.UserAgent = %v", got)
	}

	// 3. 非 Nomi 底座（Claude / Codex）：完全保持原有逻辑，不注入 nomi-ai
	claudeUA := "claude-cli/2.1.89 (external, cli)"
	hClaudeSame := Headers(candOf(base, "m1", "messages"), HeaderOpts{
		Client:        "claude",
		SameWire:      true,
		ClientHeaders: map[string]any{"user-agent": claudeUA},
	})
	if got := hClaudeSame.Get("User-Agent"); got != claudeUA {
		t.Fatalf("claude sameWire User-Agent = %v, want %q", got, claudeUA)
	}
	hClaudeCross := Headers(candOf(base, "m1", "chat"), HeaderOpts{
		Client:        "claude",
		SameWire:      false,
		ClientHeaders: map[string]any{"user-agent": claudeUA},
	})
	if hClaudeCross.Has("User-Agent") {
		t.Fatalf("claude cross-wire must not inject User-Agent: %v", hClaudeCross.Get("User-Agent"))
	}

	codexUA := "codex_cli_rs/0.87.0 (Mac OS 26.2.0; arm64)"
	hCodexSame := Headers(candOf(base, "m1", "responses"), HeaderOpts{
		Client:        "codex",
		SameWire:      true,
		ClientHeaders: map[string]any{"user-agent": codexUA},
	})
	if got := hCodexSame.Get("User-Agent"); got != codexUA {
		t.Fatalf("codex sameWire User-Agent = %v, want %q", got, codexUA)
	}
	hCodexCross := Headers(candOf(base, "m1", "chat"), HeaderOpts{
		Client:        "codex",
		SameWire:      false,
		ClientHeaders: map[string]any{"user-agent": codexUA},
	})
	if hCodexCross.Has("User-Agent") {
		t.Fatalf("codex cross-wire must not inject User-Agent: %v", hCodexCross.Get("User-Agent"))
	}
}
