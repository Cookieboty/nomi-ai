package gwstore

import (
	"path/filepath"
	"testing"

	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestCliModelsExcludesNonChatModelsWithoutToolCallingFlag(t *testing.T) {
	ud := t.TempDir()
	s := NewService(filepath.Join(ud, "gateway"), fakeCipher{}, nil, nil)
	port := 0
	s.AttachRuntime(RuntimeDeps{Root: filepath.Join(ud, "gateway"), Port: &port, Lazy: true, Env: map[string]string{}})
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}

	if _, err := s.UpsertProvider(u.NewObj(
		"name", "Media Mixed",
		"urls", u.NewObj("chat", "https://example.test/v1"),
		"newKeys", []any{u.NewObj("value", "sk-test")},
		"models", []any{
			u.NewObj("id", "happyhorse-1.0", "enabled", true),
			u.NewObj("id", "seedance-1-0", "enabled", true),
			u.NewObj("id", "kimi-k2.5", "enabled", true),
		},
	)); err != nil {
		t.Fatal(err)
	}

	cliModels := s.CliModels()
	if len(cliModels) != 1 {
		t.Fatalf("len(CliModels) = %d, want 1 (%s)", len(cliModels), u.Stringify(cliModels))
	}
	if got := cliModels[0].Get("ref"); !containsSuffix(got, "/kimi-k2.5") {
		t.Fatalf("CliModels()[0].ref = %v, want */kimi-k2.5", got)
	}
}

func containsSuffix(v any, suffix string) bool {
	s, _ := v.(string)
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}
