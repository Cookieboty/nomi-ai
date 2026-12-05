package mobilecp

import (
	"bufio"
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
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/repotest"
)

// deadPort：一个此刻没人在听的本机端口（模拟「手机离开了局域网，保存的地址连不上」）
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

// dartForE2E：Flutter / Dart 工具链（NOMI_DART 或 PATH 上的 dart）。没有就跳过：桌面 CI 不要求装 Flutter。
func dartForE2E(t *testing.T) (string, string) {
	t.Helper()
	app := repotest.RepoPath("apps", "mobile")
	if _, err := os.Stat(filepath.Join(app, ".dart_tool", "package_config.json")); err != nil {
		t.Skip("apps/mobile has no resolved packages (run flutter pub get)")
	}
	dart := os.Getenv("NOMI_DART")
	if dart == "" {
		if p, err := exec.LookPath("dart"); err == nil {
			dart = p
		}
	}
	if dart == "" {
		t.Skip("no dart toolchain (set NOMI_DART)")
	}
	return dart, app
}

// Flutter App 的 Dart 客户端（apps/mobile/lib/core）+ 真实控制服务（自签 TLS，按 SPKI 固定）+ 真实中继
// （要求运营方口令、端到端加密）：配对 → 直连（批准一张卡、发一句话）→ 离开局域网后经自建通道地址连回
// （在线时经 hello.advertised 记下对外公布地址；电脑随后清空它，在线手机立刻丢掉）→ 再离开后经中继连回
// （实时事件、拒绝一张卡、发一句话）。
func TestDartClientEndToEnd(t *testing.T) {
	dart, app := dartForE2E(t)
	shortRelayBackoff(t)
	secret := "op-dart-secret"
	rs := mobilecprelay.New(mobilecprelay.Config{AccessSecret: secret})
	hs := httptest.NewServer(rs.Handler())
	t.Cleanup(func() { rs.CloseAll(); hs.Close() })

	s, _ := newTestService(t, true)
	// 开局不要对外公布地址（这样配对链接里是「局域网」地址）。自建通道地址是 127.0.0.2（回环网段的
	// 另一个地址）：电脑在它上面也听（by-IP 的 Host 照旧放行），手机「离开局域网」后只能经它连回来。
	s.lan = func() []string { return []string{"127.0.0.1"} }
	s.advertised = ""
	s.settings.SaveAdvertisedHost("")
	f := newFakeSource()
	f.sessions = []SessionSummary{
		{ID: convID("chat1"), Kind: KindConversation, Title: "计划", Status: StatusIdle, UpdatedAt: 1},
		{ID: tabID("tab1"), Kind: KindAgentTab, Title: "重构", Status: StatusWaitingApproval, Backend: "claude", UpdatedAt: 2},
	}
	f.history[tabID("tab1")] = []HistoryMessage{{ID: "u1", Role: "user", Text: "跑一下测试"}, {ID: "a1", Role: "assistant", Text: "好"}}
	f.approve[tabID("tab1")] = []PendingApproval{{ID: "ap-a", Kind: "tool", Tool: "Bash", Summary: "go test"}, {ID: "ap-b", Kind: "tool", Tool: "Edit"}}
	s.sessions.src = f
	startService(t, s)
	if err := s.SetRelay(true, relayWSURL(hs), &secret); err != nil {
		t.Fatal(err)
	}
	// 设置页二维码里的那条链接本身（nomi-phone://pair#…），Dart 端按它解析、固定证书、配对
	link, payload, _, err := s.PairingLink()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, "nomi-phone://pair#") {
		t.Fatalf("pairing link %q", link)
	}
	var pp PairPayload
	if err := json.Unmarshal(mustDecode(t, payload), &pp); err != nil {
		t.Fatal(err)
	}
	pairSecret := pp.Secret

	cmd := exec.Command(dart, "run", filepath.Join("tool", "e2e_client.dart"))
	cmd.Dir = app
	cmd.Env = append(os.Environ(),
		"E2E_PORT="+itoa(s.Port()),
		"E2E_DEAD_PORT="+itoa(deadPort(t)),
		"E2E_TUNNEL_PORT="+itoa(s.Port()),
		"E2E_LINK="+link,
		"E2E_PIN="+s.TLSPin(),
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	deadline := time.After(180 * time.Second) // 第一次 dart run 要编译
	var last string
loop:
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				break loop
			}
			if l == "paired" {
				// 配对之后（进行中的配对链接已作废），电脑才填自建通道地址：已经在线的手机
				// 在这条已鉴权连接上收到 hello.advertised，记下通道地址，配对时的局域网地址不变。
				if err := s.SetAdvertisedHost("127.0.0.2"); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if l == "tunnel" {
				// 手机现在经自建通道地址连着：电脑清空对外公布地址，在线手机会立刻丢掉已记的通道地址。
				if err := s.SetAdvertisedHost(""); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if l == "watching" {
				// 手机经中继订阅着 t:tab1：电脑上来一条新消息，必须实时到手机
				waitFor(t, "the relayed phone to watch t:tab1", func() bool { return s.phoneWatching(tabID("tab1")) })
				f.addEvent(t, s, tabID("tab1"), "assistant", "live-from-desktop")
				continue
			}
			if strings.HasPrefix(l, "{") {
				last = l
			}
		case <-deadline:
			_ = cmd.Process.Kill()
			t.Fatal("dart client timed out")
		}
	}
	_ = cmd.Wait()
	for _, leak := range []string{pairSecret, payload, secret} {
		if strings.Contains(last, leak) {
			t.Fatalf("client output leaks a secret: %s", last)
		}
	}
	var out struct {
		Steps             []string `json:"steps"`
		Error             string   `json:"error"`
		DirectRoute       string   `json:"directRoute"`
		DirectReach       string   `json:"directReachability"`
		Sessions          []string `json:"sessions"`
		HistoryDirect     []string `json:"historyDirect"`
		ApprovalsDirect   []string `json:"approvalsDirect"`
		TunnelRecorded    bool     `json:"tunnelRecorded"`
		TunnelRoute       string   `json:"tunnelRoute"`
		TunnelReach       string   `json:"tunnelReachability"`
		TunnelForgotten   bool     `json:"tunnelForgotten"`
		RelayRoute        string   `json:"relayRoute"`
		RelayReachability string   `json:"relayReachability"`
		LiveOverRelay     bool     `json:"liveOverRelay"`
		HasToken          bool     `json:"hasToken"`
		HasRelayKey       bool     `json:"hasRelayKey"`
		PinSaved          bool     `json:"pinSaved"`
		WrongPin          string   `json:"wrongPin"`
		LinkHost          string   `json:"linkHost"`
		LinkPinMatches    bool     `json:"linkPinMatches"`
		RecordedHost      string   `json:"recordedHost"`
		RecordedTunnel    string   `json:"recordedTunnel"`
	}
	if err := json.Unmarshal([]byte(last), &out); err != nil {
		t.Fatalf("output %q: %v", last, err)
	}
	if out.Error != "" || strings.Join(out.Steps, ",") != "paired,direct,tunnel,relay" {
		t.Fatalf("dart client flow: %s", last)
	}
	// 自建通道地址：已在线时从 hello.advertised 记下（配对地址仍是局域网），离开后经它连回来，电脑清空后丢掉。
	// 测试里用 127.0.0.2（本机回环网段里另一个地址）以便真的拨得通；hello.reachability 因此是 loopback，不是 tunnel。
	if !out.TunnelRecorded || out.TunnelRoute != "direct" || !out.TunnelForgotten || out.RecordedTunnel != "127.0.0.2:"+itoa(s.Port()) {
		t.Fatalf("tunnel address: %s", last)
	}
	if out.TunnelReach != ReachabilityLoopback && out.TunnelReach != ReachabilityTunnel {
		t.Fatalf("tunnel reachability: %s", last)
	}
	if out.RecordedHost != "127.0.0.1" {
		t.Fatalf("the advertised address must not replace the pairing address: %s", last)
	}
	if out.LinkHost != "127.0.0.1" || !out.LinkPinMatches {
		t.Fatalf("pairing link as parsed by the app: %s", last)
	}
	if out.DirectRoute != "direct" || (out.DirectReach != "lan" && out.DirectReach != "loopback") || out.RelayRoute != "relay" || out.RelayReachability != "relay" {
		t.Fatalf("routes: %s", last)
	}
	if strings.Join(out.Sessions, ",") != "t:tab1,c:chat1" {
		t.Fatalf("waiting session should sort first: %s", last)
	}
	if strings.Join(out.HistoryDirect, ",") != "跑一下测试,好" || strings.Join(out.ApprovalsDirect, ",") != "ap-a,ap-b" {
		t.Fatalf("history: %s", last)
	}
	if out.WrongPin != "PIN_MISMATCH" {
		t.Fatalf("a wrong certificate pin must be refused: %s", last)
	}
	if !out.LiveOverRelay || !out.HasToken || !out.HasRelayKey || !out.PinSaved {
		t.Fatalf("relay / credentials: %s", last)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.approval) != 2 || f.approval[0] != (approvalOp{id: tabID("tab1"), approval: "ap-a", allow: true}) ||
		f.approval[1] != (approvalOp{id: tabID("tab1"), approval: "ap-b", allow: false}) {
		t.Fatalf("approvals on the computer: %+v", f.approval)
	}
	want := []string{tabID("tab1") + "\x1ffrom-dart-direct", tabID("tab1") + "\x1ffrom-dart-relay"}
	if strings.Join(f.sent, "|") != strings.Join(want, "|") {
		t.Fatalf("messages on the computer: %q", f.sent)
	}
}
