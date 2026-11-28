package mobilecp

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/mobilecprelay"
)

// 原生外壳的桥（apps/mobile/shared/native-bridge.js）+ 真实的 PWA 客户端 + 真实的控制服务与中继：
// 连接信息只在「钥匙串」里，直连按证书固定值校验，固定值不对时外壳不拨号。外壳一侧在 Node 里模拟
// （真机上的 Swift / Kotlin 没有在这里跑过，见 docs/features/mobile-control-acceptance-gaps.md）。
func TestNativeShellBridgeEndToEnd(t *testing.T) {
	node := nodeWithWebSocket(t)
	shortRelayBackoff(t)
	rs := mobilecprelay.New(mobilecprelay.Config{})
	hs := httptest.NewServer(rs.Handler())
	t.Cleanup(func() { rs.CloseAll(); hs.Close() })
	s, _ := newTestService(t, true)
	startService(t, s)
	if err := s.SetRelay(true, relayWSURL(hs), nil); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, s.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := decodeSecret(t, s)
	cmd := exec.Command(node, filepath.Join("testdata", "native_shell_e2e.mjs"))
	cmd.Env = append(os.Environ(),
		"NODE_EXTRA_CA_CERTS="+ca,
		"NODE_NO_WARNINGS=1",
		"E2E_PORT="+itoa(s.Port()),
		"E2E_DEAD_PORT="+itoa(deadPort(t)),
		"E2E_SECRET="+secret,
		"E2E_PIN="+s.TLSPin(),
	)
	done := make(chan struct{})
	var raw []byte
	var runErr error
	go func() {
		raw, runErr = cmd.Output()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("node script timed out")
	}
	if runErr != nil {
		t.Fatalf("node: %v (%s)", runErr, raw)
	}
	line := strings.TrimSpace(string(raw))
	if strings.Contains(line, secret) {
		t.Fatalf("script output contains the pairing secret: %s", line)
	}
	var out struct {
		Steps               []string       `json:"steps"`
		Error               string         `json:"error"`
		DirectVia           string         `json:"directVia"`
		RelayVia            string         `json:"relayVia"`
		RelayReachability   string         `json:"relayReachability"`
		Devices             int            `json:"devices"`
		KeychainHasToken    bool           `json:"keychainHasToken"`
		KeychainHasRelayKey bool           `json:"keychainHasRelayKey"`
		KeychainPin         bool           `json:"keychainPin"`
		LocalHasToken       bool           `json:"localHasToken"`
		LocalHasRelayKey    bool           `json:"localHasRelayKey"`
		LocalKeys           int            `json:"localKeys"`
		BadPin              string         `json:"badPin"`
		BadPinRefused       int            `json:"badPinRefused"`
		BadPinOpened        int            `json:"badPinOpened"`
		Counters            map[string]int `json:"counters"`
	}
	if err := json.Unmarshal([]byte(line), &out); err != nil {
		t.Fatalf("output %q: %v", line, err)
	}
	if out.Error != "" || strings.Join(out.Steps, ",") != "paired,direct,relay" {
		t.Fatalf("native shell flow: %s", line)
	}
	if out.DirectVia != "direct" || out.RelayVia != "relay" || out.RelayReachability != "relay" || out.Devices != 1 {
		t.Fatalf("routes: %s", line)
	}
	if !out.KeychainHasToken || !out.KeychainHasRelayKey || !out.KeychainPin {
		t.Fatalf("keychain is missing the connection: %s", line)
	}
	if out.LocalHasToken || out.LocalHasRelayKey || out.LocalKeys != 0 {
		t.Fatalf("credentials leaked into localStorage: %s", line)
	}
	if out.BadPin == "connected" || out.BadPinRefused < 1 || out.BadPinOpened != 0 {
		t.Fatalf("a wrong pin must be refused before any WebSocket opens: %s", line)
	}
	if out.Counters["pinned"] < 2 || out.Counters["unpinned"] < 1 {
		t.Fatalf("direct dials must be pinned, relay dials not: %s", line)
	}
}
