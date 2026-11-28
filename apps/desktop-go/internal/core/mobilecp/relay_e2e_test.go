package mobilecp

// relay_e2e_test.go：手机 → 中继 → 电脑的端到端（真实的三方）。
//
//   - 电脑：这个包的 Service（TLS 控制服务 + 中继 worker）；
//   - 中继：internal/mobilecprelay（与 cmd/mobilecp-relay 同一份代码），挂在 httptest 上；
//   - 手机：Node 里跑的 PWA 客户端代码本身（pwa/protocol.js、relaylink.js、relaycrypto.js），
//     用 Node 自带的 WebSocket（与浏览器同一套 API），见 testdata/pwa_relay_e2e.mjs。
//
// 机器上没有 Node 22+（全局 WebSocket）时跳过。这不是真机验收：真机上的浏览器证书信任、切后台、
// 移动网络都不在这里（见 docs/features/mobile-control-reachability.md 的验收缺口）。

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/mobilecprelay"
)

func nodeWithWebSocket(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "-e", "process.stdout.write(typeof WebSocket)").Output(); err != nil || string(out) != "function" {
		t.Skip("node has no global WebSocket (need Node 22+)")
	}
	return node
}

func deadPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestPWAOverRelayEndToEnd(t *testing.T) {
	node := nodeWithWebSocket(t)
	shortRelayBackoff(t)
	// 中继要求运营方访问口令：电脑与手机两边都得带上它才连得上
	secret := "op-e2e-secret"
	rs := mobilecprelay.New(mobilecprelay.Config{AccessSecret: secret})
	hs := httptest.NewServer(rs.Handler())
	t.Cleanup(func() { rs.CloseAll(); hs.Close() })
	s, _ := newTestService(t, true)
	startService(t, s)
	if err := s.SetRelay(true, relayWSURL(hs), &secret); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, s.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, filepath.Join("testdata", "pwa_relay_e2e.mjs"))
	cmd.Env = append(os.Environ(),
		"NODE_EXTRA_CA_CERTS="+ca,
		"NODE_NO_WARNINGS=1",
		"E2E_PORT="+itoa(s.Port()),
		"E2E_DEAD_PORT="+itoa(deadPort(t)),
		"E2E_SECRET="+decodeSecret(t, s),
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
		t.Fatalf("script output contains the relay access secret: %s", line)
	}
	var out struct {
		Steps             []string `json:"steps"`
		Error             string   `json:"error"`
		DeviceID          string   `json:"deviceId"`
		HasRelayKey       bool     `json:"hasRelayKey"`
		DirectReach       string   `json:"directReachability"`
		DirectVia         string   `json:"directVia"`
		RelayURL          string   `json:"relayUrl"`
		HasRelayAccess    bool     `json:"hasRelayAccess"`
		RelayVia          string   `json:"relayVia"`
		RelayReachability string   `json:"relayReachability"`
		RelayDeviceID     string   `json:"relayDeviceId"`
		Devices           []string `json:"devices"`
		SessionsList      string   `json:"sessionsList"`
		PairOverRelay     string   `json:"pairOverRelay"`
	}
	if err := json.Unmarshal([]byte(line), &out); err != nil {
		t.Fatalf("bad script output %q: %v", line, err)
	}
	t.Logf("PWA e2e: %s", line)
	if out.Error != "" || strings.Join(out.Steps, ",") != "paired,direct,relay" {
		t.Fatalf("PWA flow stopped: steps=%v error=%q", out.Steps, out.Error)
	}
	if out.DeviceID == "" || !out.HasRelayKey {
		t.Fatalf("pairing did not give a relay credential: %+v", out)
	}
	if out.DirectVia != "direct" || out.DirectReach == "relay" {
		t.Fatalf("direct connect = via %q reachability %q", out.DirectVia, out.DirectReach)
	}
	if out.RelayURL != relayWSURL(hs) || !out.HasRelayAccess {
		t.Fatalf("relay.info was not saved: url=%q access=%v", out.RelayURL, out.HasRelayAccess)
	}
	if out.RelayVia != "relay" || out.RelayReachability != "relay" || out.RelayDeviceID != out.DeviceID {
		t.Fatalf("relay connect = %+v", out)
	}
	if len(out.Devices) != 1 || out.Devices[0] != out.DeviceID {
		t.Fatalf("devices.list over the relay = %v", out.Devices)
	}
	// 测试服务没接会话真相源：走到了正常的分发（UNAVAILABLE），不是认证错误
	if out.SessionsList != CodeUnavailable {
		t.Fatalf("sessions.list over the relay = %q, want UNAVAILABLE", out.SessionsList)
	}
	if out.PairOverRelay != CodeForbidden {
		t.Fatalf("pair.complete over the relay = %q, want FORBIDDEN", out.PairOverRelay)
	}
	// 电脑这边：中继连着这台设备的邮箱
	if st := s.State().Relay; st.Workers != 1 || st.Online != 1 {
		t.Fatalf("State.Relay after the e2e = %+v", st)
	}
	if d, p := rs.Presence(s.devices.list()[0].RelayMailbox); !d {
		t.Fatalf("desktop not in its mailbox after the e2e (phone=%v)", p)
	}
}
