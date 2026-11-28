package mobilecp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanRelayURL(t *testing.T) {
	ok := map[string]string{
		"":                                "",
		"wss://relay.example.com":         "wss://relay.example.com",
		"  WSS://Relay.Example.com:8443/": "wss://relay.example.com:8443",
		"wss://example.com/nomi/":         "wss://example.com/nomi",
		"ws://127.0.0.1:47910":            "ws://127.0.0.1:47910",
		"ws://localhost:47910":            "ws://localhost:47910",
		"ws://[::1]:47910":                "ws://[::1]:47910",
	}
	for in, want := range ok {
		got, err := CleanRelayURL(in)
		if err != nil || got != want {
			t.Errorf("CleanRelayURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"https://relay.example.com", "http://relay.example.com", "ws://relay.example.com",
		"ws://192.168.1.5:47910", "wss://user:pw@relay.example.com", "wss://relay.example.com/?x=1",
		"wss://relay.example.com/#f", "wss://", "relay.example.com", "wss://" + strings.Repeat("a", 600) + ".com",
	}
	for _, in := range bad {
		if _, err := CleanRelayURL(in); !errors.Is(err, ErrRelayURL) {
			t.Errorf("CleanRelayURL(%q) err = %v, want ErrRelayURL", in, err)
		}
	}
}

func TestRelayDefaultOff(t *testing.T) {
	s, _ := newTestService(t, true)
	if c := s.RelayConfig(); c.Enabled || c.URL != "" || c.HasAccessSecret {
		t.Fatalf("default relay config = %+v, want all off", c)
	}
}

func TestSetRelayValidationAndPersistence(t *testing.T) {
	s, _ := newTestService(t, true)
	if err := s.SetRelay(true, "", nil); !errors.Is(err, ErrRelayNeedsURL) {
		t.Fatalf("enable without url err = %v", err)
	}
	if err := s.SetRelay(true, "http://relay.example.com", nil); !errors.Is(err, ErrRelayURL) {
		t.Fatalf("enable with http url err = %v", err)
	}
	bad := "has space"
	if err := s.SetRelay(true, "wss://relay.example.com", &bad); !errors.Is(err, ErrRelayAccessSecret) {
		t.Fatalf("bad access secret err = %v", err)
	}
	if c := s.RelayConfig(); c.Enabled {
		t.Fatalf("a rejected SetRelay changed the config: %+v", c)
	}

	secret := "op-secret_1.2~3"
	if err := s.SetRelay(true, "wss://Relay.Example.com/", &secret); err != nil {
		t.Fatal(err)
	}
	c := s.RelayConfig()
	if !c.Enabled || c.URL != "wss://relay.example.com" || !c.HasAccessSecret {
		t.Fatalf("config = %+v", c)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(s.dir), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("settings.json contains the access secret: %s", raw)
	}
	if !strings.Contains(string(raw), `"relay"`) || !strings.Contains(string(raw), `"allowPhone": true`) {
		t.Fatalf("settings.json = %s", raw)
	}

	// 重启后还在；口令仍在钥匙串
	s2 := New(Options{UserData: filepath.Dir(s.dir), SettingsFile: filepath.Join(filepath.Dir(s.dir), "settings.json"),
		LANAddresses: func() []string { return []string{"198.51.100.23"} }})
	t.Cleanup(s2.Stop)
	if c2 := s2.RelayConfig(); c2 != c {
		t.Fatalf("after restart = %+v, want %+v", c2, c)
	}

	// nil = 不改口令；"" = 删掉
	if err := s.SetRelay(false, "wss://relay.example.com", nil); err != nil {
		t.Fatal(err)
	}
	if c := s.RelayConfig(); c.Enabled || !c.HasAccessSecret {
		t.Fatalf("disable keeps url + secret: %+v", c)
	}
	empty := ""
	if err := s.SetRelay(false, "", &empty); err != nil {
		t.Fatal(err)
	}
	if c := s.RelayConfig(); c.Enabled || c.URL != "" || c.HasAccessSecret {
		t.Fatalf("cleared = %+v", c)
	}
}

func TestRelaySettingsCorruptFileIsOff(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "settings.json")
	for _, body := range []string{
		`{"mobileCp":{"relay":{"enabled":true}}}`,
		`{"mobileCp":{"relay":{"enabled":true,"url":"http://x"}}}`,
		`{"mobileCp":{"relay":{"enabled":"yes","url":"wss://x.example"}}}`,
		`{"mobileCp":{"relay":"wss://x.example"}}`,
	} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := NewSettingsStore(f).Load().Relay; r.Enabled {
			t.Errorf("%s → relay enabled (%+v)", body, r)
		}
	}
}
