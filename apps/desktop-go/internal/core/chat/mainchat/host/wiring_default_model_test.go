package host

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestDefaultThirdPartyModelSkipsNonChatAndDisabledToolCalling(t *testing.T) {
	ud := t.TempDir()
	gw := gwstore.NewServiceForUserData(ud, nil, nil)
	port := 0
	gw.AttachRuntime(gwstore.RuntimeDeps{
		Root: filepath.Join(ud, "gateway"),
		Lazy: true,
		Port: &port,
		Env:  map[string]string{},
	})
	if err := gw.Init(); err != nil {
		t.Fatal(err)
	}

	if _, err := gw.UpsertProvider(u.NewObj(
		"name", "Mixed Provider",
		"urls", u.NewObj("chat", "https://example.test/v1"),
		"newKeys", []any{u.NewObj("value", "sk-test")},
		"models", []any{
			u.NewObj("id", "happyhorse-1.0", "enabled", true),
			u.NewObj("id", "custom-no-tools", "enabled", true, "toolCalling", false),
			u.NewObj("id", "kimi-k2.5", "enabled", true),
		},
	)); err != nil {
		t.Fatal(err)
	}

	got := defaultThirdPartyModel(gw, "kimi")
	if !strings.HasSuffix(got, "/kimi-k2.5") {
		t.Fatalf("defaultThirdPartyModel(kimi) = %q, want suffix /kimi-k2.5", got)
	}

	// Only non-chat models enabled -> returns empty string rather than picking a video model.
	ud2 := t.TempDir()
	gw2 := gwstore.NewServiceForUserData(ud2, nil, nil)
	port2 := 0
	gw2.AttachRuntime(gwstore.RuntimeDeps{
		Root: filepath.Join(ud2, "gateway"),
		Lazy: true,
		Port: &port2,
		Env:  map[string]string{},
	})
	if err := gw2.Init(); err != nil {
		t.Fatal(err)
	}
	if _, err := gw2.UpsertProvider(u.NewObj(
		"name", "Video Only",
		"urls", u.NewObj("chat", "https://example.test/v1"),
		"newKeys", []any{u.NewObj("value", "sk-test")},
		"models", []any{
			u.NewObj("id", "happyhorse-1.0", "enabled", true),
			u.NewObj("id", "kling-v2", "enabled", true),
		},
	)); err != nil {
		t.Fatal(err)
	}
	if got2 := defaultThirdPartyModel(gw2, "kimi"); got2 != "" {
		t.Fatalf("defaultThirdPartyModel(video-only) = %q, want empty", got2)
	}
}
