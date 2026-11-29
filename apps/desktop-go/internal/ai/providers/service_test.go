package providers

import (
	"errors"
	"testing"

	blm "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/llm"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type stubSafeStorage struct {
	available bool
	backend   string
}

func (s stubSafeStorage) IsEncryptionAvailable() bool       { return s.available }
func (s stubSafeStorage) GetSelectedStorageBackend() string { return s.backend }
func (s stubSafeStorage) EncryptString(plain string) ([]byte, error) {
	return []byte("enc:" + plain), nil
}
func (s stubSafeStorage) DecryptString(buf []byte) (string, error) {
	return string(buf), nil
}

func TestCipherAndBase64Decode(t *testing.T) {
	if c := CreateSafeStorageCipher(nil); c.Kind() != "none" {
		t.Fatalf("nil storage kind = %s", c.Kind())
	}
	if c := CreateSafeStorageCipher(stubSafeStorage{available: true, backend: "basic_text"}); c.Kind() != "none" {
		t.Fatalf("basic_text backend must fall back to none, got %s", c.Kind())
	}
	c := CreateSafeStorageCipher(stubSafeStorage{available: true})
	if c.Kind() != "safeStorage" {
		t.Fatalf("safeStorage kind = %s", c.Kind())
	}
	enc, err := c.Encrypt("sk-123")
	if err != nil {
		t.Fatal(err)
	}
	dec, err := c.Decrypt(enc)
	if err != nil || dec != "enc:sk-123" {
		t.Fatalf("decrypt = %q err=%v", dec, err)
	}
	if got := NodeBase64Decode("aGVsbG8"); got != "hello" {
		t.Fatalf("NodeBase64Decode = %q", got)
	}
}

func TestStoreAndServiceActiveLifecycle(t *testing.T) {
	var called any
	st := NewStore(StoreOptions{
		OnCall: func(e any) { called = e },
	})
	if st.Encryption() != "none" || len(st.Providers()) != 0 || len(st.List()) != 0 {
		t.Fatalf("unexpected initial store state")
	}

	events := 0
	off := st.OnChange(func() { events++ })
	entries := []blm.LLMProviderEntry{{ID: "openai", APIKey: "sk-test"}}
	reg := NewRoutedLLMRegistry(RoutedRegistryOptions{
		Store:        st,
		EnvProviders: []blm.LLMProvider{&fakeProv{id: "openai"}},
		OverrideID:   "openai",
	})
	svc := NewService(ServiceOptions{
		Store:       st,
		EnvEntries:  entries,
		GetRegistry: func() RoutedRegistry { return reg },
		OverrideID:  "openai",
	})

	if len(svc.Presets()) == 0 || FindPreset("openai") == nil || FindPreset(nil) != nil {
		t.Fatalf("presets lookup failed")
	}
	if meta := svc.Meta(); meta.Get("categories") == nil || meta.Get("protocols") == nil {
		t.Fatalf("meta incomplete: %v", meta)
	}

	if _, err := svc.SetActive("unknown", nil); err == nil {
		t.Fatalf("expected error for unknown provider")
	}
	state, err := svc.SetActive("openai", nil)
	if err != nil {
		t.Fatal(err)
	}
	if events != 1 || state.Get("activeProviderId") != "openai" || state.Get("overrideId") != "openai" {
		t.Fatalf("unexpected state after SetActive: %v events=%d", state, events)
	}

	off()
	if _, err := svc.SetActive(nil, nil); err != nil {
		t.Fatal(err)
	}
	if events != 1 || !isUndef(st.ActiveProviderID()) {
		t.Fatalf("unsubscribe or reset active failed: events=%d active=%v", events, st.ActiveProviderID())
	}

	st.RecordCall(u.NewObj("providerId", "openai"))
	if called == nil {
		t.Fatalf("expected RecordCall to forward to OnCall")
	}
	// OnCall panic must be swallowed
	stPanic := NewStore(StoreOptions{OnCall: func(any) { panic(errors.New("boom")) }})
	stPanic.RecordCall("x")
}

func TestMigrateStoreDataLegacy(t *testing.T) {
	raw, err := u.ParseString(`{
		"version": 1,
		"providers": [
			{"id": "p1", "backend": "anthropic", "presetId": "claude", "baseURL": "https://api.anthropic.com/", "defaultModel": "claude-3"},
			{"id": "p2", "backend": "google", "baseURL": "https://generativelanguage.googleapis.com/v1beta"}
		],
		"routes": {"chat": {"providerId": "p1", "model": "claude-sonnet"}}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	out, migrated, err := MigrateStoreData(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !migrated || out.Get("version") != 2.0 || out.Get("activeProviderId") != "p1" {
		t.Fatalf("unexpected migrated root: migrated=%v out=%v", migrated, out)
	}
	ps := out.Get("providers").([]any)
	p1 := ps[0].(*u.Obj)
	if p1.Get("presetId") != "anthropic" || p1.Get("protocol") != "anthropic" || p1.Get("defaultModel") != "claude-sonnet" {
		t.Fatalf("unexpected p1: %v", p1)
	}
	p2 := ps[1].(*u.Obj)
	if p2.Get("protocol") != "openai-chat" || p2.Get("baseURL") != "https://generativelanguage.googleapis.com/v1beta/openai" {
		t.Fatalf("unexpected p2: %v", p2)
	}
}
