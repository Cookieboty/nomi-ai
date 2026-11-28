package mobilecp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zalando/go-keyring"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// fakeClock：测试时钟，不睡真时间就能让配对过期
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// newTestService：临时 userData + 进程内钥匙串 + 假局域网地址（198.51.100 = TEST-NET-2，不会碰真网卡）
func newTestService(t *testing.T, allow bool) (*Service, *fakeClock) {
	t.Helper()
	keyring.MockInit()
	dir := t.TempDir()
	if allow {
		f := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(f, []byte(`{"mobileCp":{"allowPhone":true}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	clk := &fakeClock{t: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
	s := New(Options{
		UserData:     dir,
		SettingsFile: filepath.Join(dir, "settings.json"),
		Now:          clk.Now,
		LANAddresses: func() []string { return []string{"198.51.100.23"} },
	})
	t.Cleanup(s.Stop)
	return s, clk
}

// startService 起服务并返回本机能连的地址（测试在本机回环上连 0.0.0.0 的监听，和局域网手机走同一个 handler）
func startService(t *testing.T, s *Service) string {
	t.Helper()
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	if s.Addr() == "" {
		t.Fatal("service not listening")
	}
	return net.JoinHostPort("127.0.0.1", itoa(s.Port()))
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// dial：模拟手机。带 token 时按设备凭据连；不带时只能配对。
func dial(t *testing.T, url, token, origin string) (*websocket.Conn, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	protos := []string{Protocol}
	if token != "" {
		protos = append(protos, tokenPrefix+token)
	}
	hdr := http.Header{}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	c, res, err := websocket.Dial(ctx, "ws://"+url+"/", &websocket.DialOptions{HTTPHeader: hdr, Subprotocols: protos})
	if err != nil {
		if res == nil {
			t.Fatalf("dial: %v", err)
		}
		return nil, res.StatusCode
	}
	t.Cleanup(func() { c.CloseNow() })
	return c, http.StatusSwitchingProtocols
}

// call：发一帧请求、读一帧响应；code 是错误码（成功时为空）
func call(t *testing.T, c *websocket.Conn, id, method string, params any) (json.RawMessage, string) {
	t.Helper()
	frame := map[string]any{"id": id, "method": method}
	if params != nil {
		frame["params"] = params
	}
	b, _ := json.Marshal(frame)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, raw, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var f struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("bad frame %s: %v", raw, err)
	}
	if f.ID != id {
		t.Fatalf("response id = %q, want %q (raw %s)", f.ID, id, raw)
	}
	if f.Error != nil {
		return nil, f.Error.Code
	}
	return f.Result, ""
}

// pair：用配对链接里的密钥换设备凭据
func pair(t *testing.T, url, secret string) PairResult {
	t.Helper()
	c, status := dial(t, url, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("pairing dial: status %d", status)
	}
	raw, code := call(t, c, "1", "pair.complete", map[string]any{"secret": secret, "name": "iPhone 17"})
	if code != "" {
		t.Fatalf("pair.complete failed: %s", code)
	}
	var out PairResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// decodeSecret：生成配对链接，返回里面的密钥（手机从 QR / 链接里读到的就是它）
func decodeSecret(t *testing.T, s *Service) string {
	t.Helper()
	_, payload, _, err := s.PairingLink()
	if err != nil {
		t.Fatal(err)
	}
	var p PairPayload
	if err := json.Unmarshal(mustDecode(t, payload), &p); err != nil {
		t.Fatal(err)
	}
	return p.Secret
}

// ---- 开关关闭 ----

func TestDefaultIsOffAndOutOfTheBoxSettingsAreUntouched(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "settings.json")
	s := New(Options{UserData: dir, SettingsFile: f, LANAddresses: func() []string { return []string{"198.51.100.23"} }})
	defer s.Stop()
	if s.Enabled() {
		t.Fatal("phone access must default to off")
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatal("reading the switch must not create settings.json")
	}
	url := startService(t, s)
	// 开关关着：只听回环
	if got := s.Addr(); !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("bind address = %q, want loopback", got)
	}
	if st := s.State(); st.Enabled || len(st.LANAddresses) != 0 {
		t.Fatalf("state %+v must not advertise LAN when off", st)
	}
	// 没有配对密钥、没有设备 token：带子协议也连不上、没有任何方法可用
	c, status := dial(t, url, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	if _, code := call(t, c, "1", "hello", nil); code != CodeUnauthorized {
		t.Fatalf("hello without token: %q, want UNAUTHORIZED", code)
	}
	// 拿着猜到的密钥也配不上：开关关着时配对本身就不可用
	if _, code := call(t, c, "2", "pair.complete", map[string]any{"secret": "00"}); code != CodeForbidden {
		t.Fatalf("pair while off: %q, want FORBIDDEN", code)
	}
}

func TestSwitchOffRejectsLanConnections(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	// 本机所有非回环 IPv4（任何能让局域网里别的机器连过来的地址）
	inbound := map[string]bool{}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() {
			inbound[ipn.IP.String()] = true
		}
	}
	_ = inbound
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	if got := s.Addr(); !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("after switching off bind address = %q, want loopback", got)
	}
	port := s.Port()
	// 同一端口在本机非回环地址上不可达（没有任何认证可放的「局域网口」）
	for ip := range inbound {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, itoa(port)), 500*time.Millisecond)
		if err == nil {
			conn.Close()
			t.Fatalf("control port reachable on LAN address %s while the switch is off", ip)
		}
	}
	// 旧的局域网连接在切关时被断开
	if st := s.State(); st.Listening != true || st.LANAddresses != nil {
		t.Fatalf("state after off: %+v", st)
	}
}

// ---- 配对 ----

func TestPairingIssuesDeviceCredentialAndInvalidatesSecret(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	if _, err := os.Stat(filepath.Join(s.dir, "devices.json")); !os.IsNotExist(err) {
		t.Fatal("no device file before pairing")
	}
	secret := decodeSecret(t, s)
	out := pair(t, url, secret)
	if !strings.HasPrefix(out.Token, DeviceTokenPrefix) || out.Device.ID == "" {
		t.Fatalf("bad credential %+v", out)
	}
	if out.Device.Name != "iPhone 17" || out.Device.LastSeenAt != 0 {
		t.Fatalf("device metadata %+v", out.Device)
	}
	// token 明文只进钥匙串，不进 devices.json
	raw, err := os.ReadFile(filepath.Join(s.dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), out.Token) {
		t.Fatal("device token written to devices.json")
	}
	if got, err := keyring.Get(hostports.GoProductName, keyringAccount(out.Device.ID)); err == nil && got != out.Token {
		t.Fatal("keychain holds a different token")
	}
	// 配对的这次连接已经结束
	if n := s.State(); len(n.Devices) != 1 {
		t.Fatalf("devices = %d, want 1", len(n.Devices))
	}
	// 同一个密钥再用：失败
	if _, status := dial(t, url, "", ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	c, _ := dial(t, url, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": secret}); code != CodeUnauthorized {
		t.Fatalf("reused secret: %q, want UNAUTHORIZED", code)
	}
	// 设备 token 能重连
	dc, status := dial(t, url, out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("device dial %d", status)
	}
	res, code := call(t, dc, "1", "hello", nil)
	if code != "" {
		t.Fatalf("hello %s", code)
	}
	var h Hello
	_ = json.Unmarshal(res, &h)
	if h.Protocol != ProtocolVersion || h.DeviceID != out.Device.ID || h.Reachability != "lan" {
		t.Fatalf("hello %+v", h)
	}
	for _, m := range []string{"sessions.list", "sessions.history", "sessions.subscribe", "sessions.send", "sessions.cancel", "sessions.approve", "sessions.reject"} {
		if h.Methods[m].(map[string]any)["status"] != StatusReady {
			t.Fatalf("%s must be ready in slice 2", m)
		}
	}
	if h.Methods["hello"].(map[string]any)["status"] != StatusReady {
		t.Fatal("hello must be ready")
	}
	if devs := s.Devices(); len(devs) != 1 || devs[0].LastSeenAt == 0 {
		t.Fatalf("last-seen not recorded: %+v", devs)
	}
}

func TestPairingWrongSecret(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	secret := decodeSecret(t, s)
	bad := "0000" + secret[4:]
	if bad == secret {
		bad = "1111" + secret[4:]
	}
	c, _ := dial(t, url, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": bad}); code != CodeUnauthorized {
		t.Fatalf("wrong secret: %q, want UNAUTHORIZED", code)
	}
	// 猜错一次，当前链接就作废：拿到真密钥的人也配不上，要重新生成
	c2, _ := dial(t, url, "", "")
	if _, code := call(t, c2, "1", "pair.complete", map[string]any{"secret": secret}); code != CodeUnauthorized {
		t.Fatalf("secret after a failed attempt: %q, want UNAUTHORIZED", code)
	}
	if n := len(s.Devices()); n != 0 {
		t.Fatalf("devices = %d after failed pairing", n)
	}
}

func TestPairingExpires(t *testing.T) {
	s, clk := newTestService(t, true)
	url := startService(t, s)
	secret := decodeSecret(t, s)
	clk.Advance(PairingTTL + time.Second)
	if st := s.State(); st.PairingOpen {
		t.Fatalf("pairing still open after expiry: %+v", st)
	}
	c, _ := dial(t, url, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": secret}); code != CodeUnauthorized {
		t.Fatalf("expired secret: %q, want UNAUTHORIZED", code)
	}
	// 过期后重新生成可以正常配对
	secret2 := decodeSecret(t, s)
	out := pair(t, url, secret2)
	if out.Token == "" {
		t.Fatal("no credential")
	}
}

func TestPairingCancelAndRegenerate(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	first := decodeSecret(t, s)
	s.CancelPairing()
	c, _ := dial(t, url, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": first}); code != CodeUnauthorized {
		t.Fatalf("cancelled secret: %q", code)
	}
	// 重新生成：旧的立刻失效，新的可用。
	// 先试新的：pair.complete 一旦被调用（哪怕密钥是错的）就作废当前链接（见 TestPairingWrongSecret），
	// 所以旧密钥必须放在它之后试。
	old := decodeSecret(t, s)
	fresh := decodeSecret(t, s)
	if old == fresh {
		t.Fatal("regenerated pairings must use a new secret")
	}
	if out := pair(t, url, fresh); out.Token == "" {
		t.Fatal("fresh secret did not pair")
	}
	c, _ = dial(t, url, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": old}); code != CodeUnauthorized {
		t.Fatalf("regenerated-over secret: %q, want UNAUTHORIZED", code)
	}
	if n := len(s.Devices()); n != 1 {
		t.Fatalf("devices = %d, want 1", n)
	}
}

func TestPairingCancelVoidsSecret(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	secret := decodeSecret(t, s)
	if st := s.State(); !st.PairingOpen {
		t.Fatalf("pairing must be open after PairingLink: %+v", st)
	}
	s.CancelPairing()
	if st := s.State(); st.PairingOpen || st.PairingSecs != 0 {
		t.Fatalf("cancel must close the pairing: %+v", st)
	}
	c, _ := dial(t, url, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": secret}); code != CodeUnauthorized {
		t.Fatalf("cancelled secret: %q, want UNAUTHORIZED", code)
	}
	if n := len(s.Devices()); n != 0 {
		t.Fatalf("devices = %d after cancelled pairing", n)
	}
}

func TestPairingLinkPayload(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	url, payload, ttl, err := s.PairingLink()
	if err != nil {
		t.Fatal(err)
	}
	if ttl != PairingTTL { // 计时用注入的时钟，看不到 time.Until
		t.Fatalf("ttl %v", ttl)
	}
	// 链接本身不带明文：fragment 里是 base64url
	if !strings.HasPrefix(url, "nomi-phone://pair#") || strings.Contains(url, "198.51.100") {
		t.Fatalf("link %q", url)
	}
	var p PairPayload
	if err := json.Unmarshal(mustDecode(t, payload), &p); err != nil {
		t.Fatal(err)
	}
	if p.Version != PairPayloadVersion || len(p.Secret) != pairingSecretBytes*2 || p.Host != "198.51.100.23" || p.Port != s.Port() || p.Hostname == "" {
		t.Fatalf("payload %+v", p)
	}
	// 链接里的密钥确实能配对
	if out := pair(t, url2(s), p.Secret); out.Token == "" {
		t.Fatal("payload secret did not pair")
	}
	// 配对链接 / 状态里都不出现密钥本身
	if st := s.State(); strings.Contains(stJSON(st), p.Secret) {
		t.Fatal("state leaks the pairing secret")
	}
}

// ---- 设备 token ----

func TestRevokedDeviceTokenRejected(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	a := pair(t, url, decodeSecret(t, s))
	b := pair(t, url, decodeSecret(t, s))
	// 两台都在
	if n := len(s.Devices()); n != 2 {
		t.Fatalf("devices = %d", n)
	}
	// 已连着的连接被撤销后立刻断开
	live, _ := dial(t, url, a.Token, "")
	if _, code := call(t, live, "0", "hello", nil); code != "" {
		t.Fatal(code)
	}
	if err := s.RevokeDevice(a.Device.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := live.Read(ctx); err == nil {
		t.Fatal("revoked device's live connection must be closed")
	}
	if _, status := dial(t, url, a.Token, ""); status != http.StatusUnauthorized {
		t.Fatalf("revoked token dial status %d, want 401", status)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringAccount(a.Device.ID)); err == nil {
		t.Fatal("revoked device's keychain entry must be deleted")
	}
	// 别的设备不受影响
	c, status := dial(t, url, b.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("other device dial %d", status)
	}
	raw, code := call(t, c, "1", "devices.list", nil)
	if code != "" {
		t.Fatal(code)
	}
	var list struct {
		Devices []Device `json:"devices"`
	}
	_ = json.Unmarshal(raw, &list)
	if len(list.Devices) != 1 || list.Devices[0].ID != b.Device.ID {
		t.Fatalf("list %+v", list.Devices)
	}
	// 手机只能撤掉自己：不存在的 id 回 FORBIDDEN（先判权限，不透露对方是否存在；
	// A 已经不存在也一样），自己的 id 照常成功
	if err := s.RevokeDevice("nope"); err == nil {
		t.Fatal("revoking an unknown device must fail")
	}
	if _, code := call(t, c, "2", "devices.revoke", map[string]any{"id": "nope"}); code != CodeForbidden {
		t.Fatalf("revoke a foreign/unknown id from a phone: %q, want FORBIDDEN", code)
	}
	if _, code := call(t, c, "3", "devices.revoke", map[string]any{"id": b.Device.ID}); code != "" {
		t.Fatalf("self revoke: %q", code)
	}
	if _, status := dial(t, url, b.Token, ""); status != http.StatusUnauthorized {
		t.Fatalf("self-revoked token dial %d", status)
	}
}

// TestPhoneCannotRevokeAnotherDevice：设备 token 只能撤销自己。B 撤 A → FORBIDDEN（A 确实存在，只是 B 没这个权限），
// A 的设备记录、钥匙串条目、正在用的连接都不受影响；B 自己照常在线。桌面（Service.RevokeDevice）仍是权威：
// B 连着的时候电脑也能撤掉 A。
func TestPhoneCannotRevokeAnotherDevice(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	a := pair(t, url, decodeSecret(t, s))
	b := pair(t, url, decodeSecret(t, s))

	// A 一直在连着（会话用的就是这条连接）
	connA, status := dial(t, url, a.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("A dial %d", status)
	}
	if _, code := call(t, connA, "a1", "hello", nil); code != "" {
		t.Fatalf("A hello: %q", code)
	}
	connB, status := dial(t, url, b.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("B dial %d", status)
	}
	if res, code := call(t, connB, "b1", "hello", nil); code != "" {
		t.Fatalf("B hello: %q", code)
	} else {
		var h Hello
		_ = json.Unmarshal(res, &h)
		if h.DeviceID != b.Device.ID {
			t.Fatalf("B hello device %q, want %q", h.DeviceID, b.Device.ID)
		}
	}

	// B 撤 A：FORBIDDEN（不是 NOT_FOUND——A 存在，B 只是不许）
	if _, code := call(t, connB, "b2", "devices.revoke", map[string]any{"id": a.Device.ID}); code != CodeForbidden {
		t.Fatalf("revoking another device: %q, want FORBIDDEN", code)
	}
	// 换个不存在的 id 也一样是 FORBIDDEN（先判权限再看存在性，不透露对方配没配对）
	if _, code := call(t, connB, "b3", "devices.revoke", map[string]any{"id": "nope"}); code != CodeForbidden {
		t.Fatalf("revoking an unknown id from a phone: %q, want FORBIDDEN", code)
	}
	// A 什么也没丢：两台都还在、钥匙串里还有 A 的 token
	if devs := s.Devices(); len(devs) != 2 {
		t.Fatalf("devices after a refused revoke = %+v, want both", devs)
	}
	if got, err := keyring.Get(hostports.GoProductName, keyringAccount(a.Device.ID)); err != nil || got != a.Token {
		t.Fatalf("A's keychain entry must remain: %v", err)
	}
	// A 的连接没被断开，还能继续用；也能用同一个 token 重新连
	if _, code := call(t, connA, "a2", "hello", nil); code != "" {
		t.Fatalf("A must stay connected after B's refused revoke: %q", code)
	}
	if _, status := dial(t, url, a.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("A re-dial after refused revoke: %d", status)
	}
	if _, code := call(t, connB, "b4", "hello", nil); code != "" {
		t.Fatalf("B must still works: %q", code)
	}

	// 电脑才是权威：B 连着的时候，设置页撤销 A 照常生效，B 不受影响
	if err := s.RevokeDevice(a.Device.ID); err != nil {
		t.Fatalf("desktop revoke: %v", err)
	}
	if _, status := dial(t, url, a.Token, ""); status != http.StatusUnauthorized {
		t.Fatalf("A's token after desktop revoke: %d, want 401", status)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringAccount(a.Device.ID)); err == nil {
		t.Fatal("A's keychain entry must be deleted by the desktop revoke")
	}
	if _, code := call(t, connB, "b5", "hello", nil); code != "" {
		t.Fatalf("B must survive the desktop revoking A: %q", code)
	}

	// B 撤自己照常成功；之后 B 的 token 被拒
	raw, code := call(t, connB, "b6", "devices.revoke", map[string]any{"id": b.Device.ID})
	if code != "" {
		t.Fatalf("self revoke: %q", code)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out["revoked"] != true {
		t.Fatalf("self revoke result %s", raw)
	}
	// self 只是服务端内部判断（响应后断开连接），不是协议字段：桌上的这一帧只有 revoked
	if _, ok := out["self"]; ok {
		t.Fatalf("self must not be sent on the wire: %s", raw)
	}
	if _, status := dial(t, url, b.Token, ""); status != http.StatusUnauthorized {
		t.Fatalf("self-revoked B's token: %d, want 401", status)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringAccount(b.Device.ID)); err == nil {
		t.Fatal("B's keychain entry must be deleted by self revoke")
	}
}

// TestDevicesListDoesNotLeakTokens：手机上的 devices.list 只给名字与时间，不给 token / 指纹。
func TestDevicesListDoesNotLeakTokens(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	a := pair(t, url, decodeSecret(t, s))
	b := pair(t, url, decodeSecret(t, s))
	connB, status := dial(t, url, b.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("B dial %d", status)
	}
	raw, code := call(t, connB, "1", "devices.list", nil)
	if code != "" {
		t.Fatal(code)
	}
	text := string(raw)
	for _, secret := range []string{a.Token, b.Token, strings.TrimPrefix(a.Token, DeviceTokenPrefix), strings.TrimPrefix(b.Token, DeviceTokenPrefix)} {
		if strings.Contains(text, secret) {
			t.Fatalf("devices.list leaks a device token: %s", text)
		}
	}
	for _, name := range []string{"token", "hash"} {
		if strings.Contains(strings.ToLower(text), name) {
			t.Fatalf("devices.list exposes %q: %s", name, text)
		}
	}
	var list struct {
		Devices []map[string]any `json:"devices"`
	}
	_ = json.Unmarshal(raw, &list)
	if len(list.Devices) != 2 {
		t.Fatalf("devices.list = %+v, want both paired phones", list.Devices)
	}
	for _, d := range list.Devices {
		for k := range d {
			switch k {
			case "id", "name", "createdAt", "lastSeenAt":
			default:
				t.Fatalf("devices.list exposes an unexpected field %q: %+v", k, d)
			}
		}
	}
}

func TestUnknownAndMalformedTokens(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	_ = pair(t, url, decodeSecret(t, s))
	for _, tok := range []string{
		DeviceTokenPrefix + strings.Repeat("ab", 32), // 形状对、没见过
		"nomi-token." + strings.Repeat("ab", 24),     // 契约的每窗口 token 不是设备凭据
		"short", strings.Repeat("0", 65),
	} {
		if _, status := dial(t, url, tok, ""); status != http.StatusUnauthorized {
			t.Fatalf("token %q: status %d, want 401", tok, status)
		}
	}
	// 只带子协议、不带 token 的连接什么也调不了
	c, _ := dial(t, url, "", "")
	for _, m := range []string{"hello", "devices.list", "sessions.list"} {
		if _, code := call(t, c, m, m, nil); code != CodeUnauthorized {
			t.Fatalf("%s without token: %q", m, code)
		}
	}
}

func TestDevicesPersistAcrossRestart(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	s.Stop()
	s2 := New(Options{UserData: filepath.Dir(s.dir), SettingsFile: filepath.Join(filepath.Dir(s.dir), "settings.json"),
		LANAddresses: func() []string { return []string{"198.51.100.23"} }})
	defer s2.Stop()
	if !s2.Enabled() {
		t.Fatal("switch must survive a restart")
	}
	if devs := s2.Devices(); len(devs) != 1 || devs[0].ID != out.Device.ID {
		t.Fatalf("devices after restart %+v", devs)
	}
	startService(t, s2)
	if _, status := dial(t, url2(s2), out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("token after restart: %d", status)
	}
}

func url2(s *Service) string { return net.JoinHostPort("127.0.0.1", itoa(s.Port())) }

// ---- 开关 / 绑定 ----

func TestSwitchOnBindsAllInterfacesAndBackToLoopback(t *testing.T) {
	s, _ := newTestService(t, false)
	url := startService(t, s)
	if got := s.Addr(); !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("off bind %q", got)
	}
	port := s.Port()
	if err := s.SetAllowPhone(true); err != nil {
		t.Fatal(err)
	}
	if got := s.Addr(); !strings.HasPrefix(got, "0.0.0.0:") {
		t.Fatalf("on bind %q, want all interfaces", got)
	}
	if s.Port() != port {
		t.Fatalf("port changed on rebind: %d -> %d (paired phones would lose the desktop)", port, s.Port())
	}
	if url2(s) != url {
		t.Fatalf("url changed %q -> %q", url, url2(s))
	}
	// 读回设置文件：保留了别的键
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(s.dir), "settings.json"))
	if !strings.Contains(string(raw), `"allowPhone": true`) {
		t.Fatalf("settings %s", raw)
	}
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	if got := s.Addr(); !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("off again bind %q", got)
	}
}

func TestSwitchOffClosesLivePhonesButKeepsCredentials(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	live, _ := dial(t, url, out.Token, "")
	if _, code := call(t, live, "0", "hello", nil); code != "" {
		t.Fatal(code)
	}
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := live.Read(ctx); err == nil {
		t.Fatal("switching off must disconnect phones")
	}
	if n := len(s.Devices()); n != 1 {
		t.Fatalf("devices kept = %d, want 1 (turning it back on must not need re-pairing)", n)
	}
	if err := s.SetAllowPhone(true); err != nil {
		t.Fatal(err)
	}
	if _, status := dial(t, url2(s), out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("token after re-enable: %d", status)
	}
}

func TestSwitchOnRebindsAndDropsOldLivePhones(t *testing.T) {
	// 从关到开也是换绑：旧监听上的连接不能留在旧地址上继续用，手机要重新连（token 仍然有效）
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Addr(), "127.0.0.1:") {
		t.Fatalf("off bind %q", s.Addr())
	}
	live, _ := dial(t, url, out.Token, "")
	if _, code := call(t, live, "0", "hello", nil); code != "" {
		t.Fatal(code)
	}
	if err := s.SetAllowPhone(true); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Addr(), "0.0.0.0:") {
		t.Fatalf("bind after switch on = %q", s.Addr())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := live.Read(ctx); err == nil {
		t.Fatal("connection from the old listener must be dropped on rebind")
	}
	if _, status := dial(t, url2(s), out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("token after rebind: %d", status)
	}
}

func TestServiceSurvivesWithoutAnyWindowToken(t *testing.T) {
	// 控制服务不依赖任何窗口 / 契约 token：只知道它自己的开关与设备存储
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	// 「窗口都关了」= 这里什么也没做；设备令牌照样能连
	if _, status := dial(t, url, out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
}

// ---- 传输层认证 ----

func TestUpgradeRequiresSubprotocolAndRejectsBrowserOrigins(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// 没有子协议（浏览器简单跨站请求的样子）：401
	_, res, err := websocket.Dial(ctx, "ws://"+url+"/", nil)
	if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no subprotocol: %v %v", err, res)
	}
	// 带 Origin（别人的网页）：403，即使是有效 token
	if _, status := dial(t, url, out.Token, "https://evil.example"); status != http.StatusForbidden {
		t.Fatalf("browser origin: %d, want 403", status)
	}
	// Host 不是 IP / localhost（DNS 重绑定）：401
	req, _ := http.NewRequest(http.MethodGet, "http://evil.example/", nil)
	req.Host = "evil.example"
	if s.hostsHeaderOK(req) {
		t.Fatal("non-IP Host accepted")
	}
	req.Host = "192.168.1.20:47800"
	if !s.hostsHeaderOK(req) {
		t.Fatal("IP Host rejected")
	}
	// 普通 HTTP GET 不是 WebSocket：给的是 PWA 界面（只是界面，没有任何口令）
	resp, err := http.Get("http://" + url + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") ||
		!strings.Contains(string(body), "Nomi") {
		t.Fatalf("plain GET: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

// TestOriginAllowlist：Origin 非空时只放行控制服务自己的来源（http:// + 已经校验过的 Host）；
// 空 Origin 照旧（原生客户端）；别人的网页、别的端口 / 主机、https、null 一律 403，哪怕 token 有效。
func TestOriginAllowlist(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	own := "http://" + url
	cases := []struct {
		origin string
		want   int
	}{
		{"", http.StatusSwitchingProtocols}, // 原生客户端
		{own, http.StatusSwitchingProtocols},
		{own + "0", http.StatusForbidden},                                         // 别人占用着别的端口
		{strings.Replace(own, "127.0.0.1", "localhost", 1), http.StatusForbidden}, // Host 是 127.0.0.1，Origin 写 localhost：不同来源
		{"https://evil.example", http.StatusForbidden},
		{"https://" + url, http.StatusForbidden}, // 控制服务只有 http
		{"null", http.StatusForbidden},           // 沙箱 / file: 页面
		{"http://127.0.0.1:1", http.StatusForbidden},
		{"http://" + url + "/pwa", http.StatusForbidden},
		{"http://127.0.0.1", http.StatusForbidden}, // 端口不同
	}
	for _, tc := range cases {
		if _, status := dial(t, url, out.Token, tc.origin); status != tc.want {
			t.Errorf("origin %q: %d, want %d", tc.origin, status, tc.want)
		}
	}
	// 偷到 token 的网页也一样挡：配对密钥同样不会从网页里漏出去
	if _, status := dial(t, url, "", "https://evil.example"); status != http.StatusForbidden {
		t.Fatalf("pairing attempt from a page: %d, want 403", status)
	}
	// 来源判断本身（知道端口默认值的等价写法）
	checks := []struct {
		origin, own string
		ok          bool
	}{
		{"http://192.168.1.20", "http://192.168.1.20", true},
		{"http://127.0.0.1:80", "http://localhost:80", false},
		{"http://192.168.1.20:47800", "http://192.168.1.20:47800", true},
		{"HTTP://192.168.1.20:47800", "http://192.168.1.20:47800", true},
		{"ws://192.168.1.20:47800", "http://192.168.1.20:47800", true},
		{"http://192.168.1.20:47801", "http://192.168.1.20:47800", false},
		{"https://192.168.1.20:47800", "http://192.168.1.20:47800", false},
		{"http://evil.example", "http://192.168.1.20:47800", false},
		{"http://user@192.168.1.20:47800", "http://192.168.1.20:47800", false},
		{"null", "http://192.168.1.20:47800", false},
	}
	for _, c := range checks {
		if got := originAllowed(c.origin, c.own); got != c.ok {
			t.Errorf("originAllowed(%q, %q) = %v, want %v", c.origin, c.own, got, c.ok)
		}
	}
}

// TestPWAServedFromOwnOrigin：PWA 就在控制服务自己的 HTTP 来源上：同源页面拿到的 Origin 是指向自己的
// WebSocket 握手唯一放行的来源（不用 "*"）；静态文件里没有任何口令，垃圾路径 404。
func TestPWAServedFromOwnOrigin(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	get := func(path string) (*http.Response, string) {
		t.Helper()
		resp, err := http.Get("http://" + url + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	resp, index := get("/")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("index: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, want := range []string{"protocol.js", "app.js", "manifest.webmanifest"} {
		if !strings.Contains(index, want) {
			t.Fatalf("index does not load %s", want)
		}
	}
	if strings.Contains(index, "serviceWorker") || strings.Contains(index, "nomi-phone://pair#") {
		t.Fatal("index should not register a service worker or embed a pairing link")
	}
	for path, ctype := range map[string]string{
		"/protocol.js":          "text/javascript",
		"/app.js":               "text/javascript",
		"/styles.css":           "text/css",
		"/manifest.webmanifest": "application/manifest+json",
		"/icon.svg":             "image/svg+xml",
	} {
		resp, body := get(path)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), ctype) || body == "" {
			t.Fatalf("%s: %d %q", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if resp.Header.Get("Etag") == "" {
			t.Fatalf("%s: no ETag", path)
		}
	}
	if _, js := get("/protocol.js"); !strings.Contains(js, "mobilecp.v1") {
		t.Fatal("protocol client does not speak mobilecp.v1")
	}
	// 测试文件不在嵌入的界面里：单元测试在 pwa/ 之外（pwa_protocol.test.mjs），
	// 即使有人把它放回 pwa/，pwaFile 也不会让它被服务出去。
	for _, path := range []string{
		"/../go.mod", "/pwa", "/nope.js", "/.env", "//etc/passwd",
		"/protocol.test.mjs", "/pwa_protocol.test.mjs", "/pwa/protocol.test.mjs",
		"/app.test.mjs", "/protocol.js.map",
	} {
		if resp, _ := get(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", path, resp.StatusCode)
		}
	}
	for name := range pwaFiles() {
		if strings.HasSuffix(name, ".test.mjs") || strings.HasSuffix(name, ".test.js") || strings.HasSuffix(name, ".map") {
			t.Errorf("pwaFiles serves a test / source map file: %s", name)
		}
	}
	// 页面只连自己的来源：CSP 的 connect-src 只有 'self'，不放 http: / ws: 这类通配
	for _, path := range []string{"/", "/protocol.js"} {
		resp, _ := get(path)
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "connect-src 'self';") {
			t.Fatalf("%s CSP: %q", path, csp)
		}
		if strings.Contains(csp, "ws:") || strings.Contains(csp, "http:") {
			t.Fatalf("%s CSP allows more than its own origin: %q", path, csp)
		}
	}
	if resp, _ := get("/%2e%2e/go.mod"); resp.StatusCode == http.StatusOK {
		t.Fatal("path traversal served a file")
	}
	// 非 GET：405（只读界面）
	resp, err := http.Post("http://"+url+"/", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", resp.StatusCode)
	}
	// Host 不是自己：401（与 WebSocket 同一规则）
	req, _ := http.NewRequest(http.MethodGet, "http://"+url+"/", nil)
	req.Host = "evil.example"
	rr := httptest.NewRecorder()
	s.serve(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("evil Host GET: %d", rr.Code)
	}
	// 从 PWA 自己的来源连回来：101；再从别人的网页连：403
	out := pair(t, url, decodeSecret(t, s))
	if _, status := dial(t, url, out.Token, "http://"+url); status != http.StatusSwitchingProtocols {
		t.Fatalf("own-origin dial: %d, want 101", status)
	}
	if _, status := dial(t, url, out.Token, "http://192.168.1.20:47800"); status != http.StatusForbidden {
		t.Fatalf("foreign-origin dial: %d, want 403", status)
	}
}

// TestPWALoopbackOnlyWhenSwitchOff：开关关着时，同一个 HTTP 服务（包括 PWA）只听回环。
func TestPWALoopbackOnlyWhenSwitchOff(t *testing.T) {
	s, _ := newTestService(t, false)
	url := startService(t, s)
	if !strings.HasPrefix(s.Addr(), "127.0.0.1:") {
		t.Fatalf("off bind %q", s.Addr())
	}
	resp, err := http.Get("http://" + url + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PWA on loopback: %d", resp.StatusCode)
	}
}

func TestSessionMethodsAreGated(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	c, _ := dial(t, url, out.Token, "")
	// 宿主没接会话真相源：会话方法是 ready（协议已知），但调用回 UNAVAILABLE（不是 NOT_FOUND）
	if _, code := call(t, c, "0", "sessions.list", nil); code != CodeUnavailable {
		t.Fatalf("sessions.list without a source: %q, want UNAVAILABLE", code)
	}
	for _, m := range []string{"sessions.history", "sessions.subscribe", "sessions.send", "sessions.cancel", "sessions.approve", "sessions.reject"} {
		// 没有会话 id：先过入参校验（不会去碰真相源）
		if _, code := call(t, c, m, m, nil); code != CodeBadInput {
			t.Fatalf("%s without params: %q, want BAD_INPUT", m, code)
		}
		if _, code := call(t, c, m, m, map[string]any{"sessionId": "c:nope", "text": "hi", "approvalId": "a1"}); code != CodeUnavailable {
			t.Fatalf("%s without a source: %q, want UNAVAILABLE", m, code)
		}
	}
	// 桌面契约的过程名不在这条协议上
	for _, m := range []string{"meta.version", "gateway.state", "startup.set", "conversations.runtimeSend", "theme.set"} {
		if _, code := call(t, c, m, m, nil); code != CodeNotFound {
			t.Fatalf("%s leaked onto the phone protocol: %q", m, code)
		}
	}
}

func TestBadFrames(t *testing.T) {
	s, _ := newTestService(t, true)
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	c, _ := dial(t, url, out.Token, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.Write(ctx, websocket.MessageText, []byte("{not json"))
	if _, code := call(t, c, "1", "hello", nil); code != "" {
		t.Fatalf("connection broken by a bad frame: %q", code)
	}
	// 协议版本不对
	b, _ := json.Marshal(map[string]any{"v": 99, "id": "2", "method": "hello"})
	_ = c.Write(ctx, websocket.MessageText, b)
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
}

// ---- 工具 ----

func mustDial(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	c, status := dial(t, url, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	return c
}

func mustDecode(t *testing.T, b64 string) []byte {
	t.Helper()
	out, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func stJSON(st State) string {
	b, _ := json.Marshal(st)
	return string(b)
}
