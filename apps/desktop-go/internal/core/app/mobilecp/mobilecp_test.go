package mobilecp

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
		FileRoot:     filepath.Join(dir, "Nomi Mobile"),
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
// 控制服务只说 TLS（见 tls.go）：连 wss://，按服务当前的证书公钥固定（PinnedTLSConfig(s.TLSPin())，
// 正是配对载荷里 tls.spkiSha256 那个值）。status 是握手后的 HTTP 状态（101 = 连上了）；
// TLS 本身没通过（错误固定值 / 明文连 TLS 口）时返回 0。
func dial(t *testing.T, s *Service, token, origin string) (*websocket.Conn, int) {
	t.Helper()
	return dialWith(t, s, s.TLSPin(), "wss", token, origin)
}

// dialWith：按给定的证书固定值与 URL 前缀连（测试用错的固定值 / 明文 http 时用）。
// scheme 是 "wss" 或 "ws"；固定值为空 = 不固定（错误的写法，测试里用来证明它连不上）。
func dialWith(t *testing.T, s *Service, pin, scheme, token, origin string) (*websocket.Conn, int) {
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
	opts := &websocket.DialOptions{HTTPHeader: hdr, Subprotocols: protos}
	if pin != "" {
		opts.HTTPClient = &http.Client{Transport: &http.Transport{TLSClientConfig: PinnedTLSConfig(pin)}}
	}
	c, res, err := websocket.Dial(ctx, scheme+"://"+url2(s)+"/", opts)
	if err != nil {
		if res == nil {
			return nil, 0 // TLS 没过（错的固定值 / 明文打到 TLS 口）：没有 HTTP 状态
		}
		return nil, res.StatusCode
	}
	t.Cleanup(func() { c.CloseNow() })
	return c, http.StatusSwitchingProtocols
}

// pinnedClient：像手机 App 那样按证书固定值连（https + PinnedTLSConfig）；用来确认普通 HTTP 请求一律 404。
func pinnedClient(s *Service) *http.Client {
	return &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: PinnedTLSConfig(s.TLSPin())},
	}
}

// httpsURL：控制服务的地址（https://127.0.0.1:端口）
func httpsURL(s *Service) string { return "https://" + url2(s) }

// call：发一帧请求、读一帧响应；code 是错误码（成功时为空）。读的时候跳过服务端推的事件帧
// （例如电脑改对外公布地址时的 hello.advertised），避免正好碰上推送把响应读错。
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
	for {
		_, raw, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var f struct {
			ID     string          `json:"id"`
			Event  string          `json:"event"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("bad frame %s: %v", raw, err)
		}
		if f.Event != "" && f.ID == "" {
			continue
		}
		if f.ID != id {
			t.Fatalf("response id = %q, want %q (raw %s)", f.ID, id, raw)
		}
		if f.Error != nil {
			return nil, f.Error.Code
		}
		return f.Result, ""
	}
}

// pair：用配对链接里的密钥换设备凭据
func pair(t *testing.T, s *Service, secret string) PairResult {
	t.Helper()
	c, status := dial(t, s, "", "")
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
	startService(t, s)
	// 开关关着：只听回环
	if got := s.Addr(); !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("bind address = %q, want loopback", got)
	}
	if st := s.State(); st.Enabled || len(st.LANAddresses) != 0 {
		t.Fatalf("state %+v must not advertise LAN when off", st)
	}
	// 没有配对密钥、没有设备 token：带子协议也连不上、没有任何方法可用
	c, status := dial(t, s, "", "")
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
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() && !isBenchmarkFakeIP(ipn.IP) {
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
	// 旧的局域网连接在切关时被断开（LANAddresses 为非 nil 空切片，保证 JSON 序列化为 [] 而非 null）
	if st := s.State(); st.Listening != true || st.LANAddresses == nil || len(st.LANAddresses) != 0 {
		t.Fatalf("state after off: %+v", st)
	}
}

// ---- 配对 ----

func TestPairingIssuesDeviceCredentialAndInvalidatesSecret(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	if _, err := os.Stat(filepath.Join(s.dir, "devices.json")); !os.IsNotExist(err) {
		t.Fatal("no device file before pairing")
	}
	secret := decodeSecret(t, s)
	out := pair(t, s, secret)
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
	if _, status := dial(t, s, "", ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	c, _ := dial(t, s, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": secret}); code != CodeUnauthorized {
		t.Fatalf("reused secret: %q, want UNAUTHORIZED", code)
	}
	// 设备 token 能重连
	dc, status := dial(t, s, out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("device dial %d", status)
	}
	res, code := call(t, dc, "1", "hello", nil)
	if code != "" {
		t.Fatalf("hello %s", code)
	}
	var h Hello
	_ = json.Unmarshal(res, &h)
	// 测试在本机回环上连（Host 是 127.0.0.1）：hello 如实说这是本机路径；同一局域网（Host 是电脑的
	// 局域网 IP）时是 "lan"，见 TestAdvertisedHostPairingAndHostAllowlist
	if h.Protocol != ProtocolVersion || h.DeviceID != out.Device.ID || h.Reachability != ReachabilityLoopback {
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
	startService(t, s)
	secret := decodeSecret(t, s)
	bad := "0000" + secret[4:]
	if bad == secret {
		bad = "1111" + secret[4:]
	}
	c, _ := dial(t, s, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": bad}); code != CodeUnauthorized {
		t.Fatalf("wrong secret: %q, want UNAUTHORIZED", code)
	}
	// 猜错一次，当前链接就作废：拿到真密钥的人也配不上，要重新生成
	c2, _ := dial(t, s, "", "")
	if _, code := call(t, c2, "1", "pair.complete", map[string]any{"secret": secret}); code != CodeUnauthorized {
		t.Fatalf("secret after a failed attempt: %q, want UNAUTHORIZED", code)
	}
	if n := len(s.Devices()); n != 0 {
		t.Fatalf("devices = %d after failed pairing", n)
	}
}

func TestPairingExpires(t *testing.T) {
	s, clk := newTestService(t, true)
	startService(t, s)
	secret := decodeSecret(t, s)
	clk.Advance(PairingTTL + time.Second)
	if st := s.State(); st.PairingOpen {
		t.Fatalf("pairing still open after expiry: %+v", st)
	}
	c, _ := dial(t, s, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": secret}); code != CodeUnauthorized {
		t.Fatalf("expired secret: %q, want UNAUTHORIZED", code)
	}
	// 过期后重新生成可以正常配对
	secret2 := decodeSecret(t, s)
	out := pair(t, s, secret2)
	if out.Token == "" {
		t.Fatal("no credential")
	}
}

func TestPairingCancelAndRegenerate(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	first := decodeSecret(t, s)
	s.CancelPairing()
	c, _ := dial(t, s, "", "")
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
	if out := pair(t, s, fresh); out.Token == "" {
		t.Fatal("fresh secret did not pair")
	}
	c, _ = dial(t, s, "", "")
	if _, code := call(t, c, "1", "pair.complete", map[string]any{"secret": old}); code != CodeUnauthorized {
		t.Fatalf("regenerated-over secret: %q, want UNAUTHORIZED", code)
	}
	if n := len(s.Devices()); n != 1 {
		t.Fatalf("devices = %d, want 1", n)
	}
}

func TestPairingCancelVoidsSecret(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	secret := decodeSecret(t, s)
	if st := s.State(); !st.PairingOpen {
		t.Fatalf("pairing must be open after PairingLink: %+v", st)
	}
	s.CancelPairing()
	if st := s.State(); st.PairingOpen || st.PairingSecs != 0 {
		t.Fatalf("cancel must close the pairing: %+v", st)
	}
	c, _ := dial(t, s, "", "")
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
	// 载荷里带 TLS 固定值：就是服务当前证书公钥的 SPKI SHA-256（手机据此固定，连接只说 TLS）
	if p.TLS == nil || p.TLS.SPKISHA256 != s.TLSPin() || len(p.TLS.SPKISHA256) != 64 {
		t.Fatalf("payload tls = %+v, want spkiSha256 %q", p.TLS, s.TLSPin())
	}
	// 状态里同一个固定值（设置页显示给用户核对）
	if st := s.State(); st.TLSPin != p.TLS.SPKISHA256 {
		t.Fatalf("state tls = %q, want pin %q", st.TLSPin, p.TLS.SPKISHA256)
	}
	// 链接里的密钥确实能配对；hello 里也是同一个固定值（原生外壳连上后核对）
	out := pair(t, s, p.Secret)
	if out.Token == "" {
		t.Fatal("payload secret did not pair")
	}
	hc, _ := dial(t, s, out.Token, "")
	raw, code := call(t, hc, "1", "hello", nil)
	if code != "" {
		t.Fatalf("hello: %s", code)
	}
	var h Hello
	_ = json.Unmarshal(raw, &h)
	if h.TLS.SPKISHA256 != p.TLS.SPKISHA256 {
		t.Fatalf("hello tls %+v, want %q", h.TLS, p.TLS.SPKISHA256)
	}
	// 配对链接 / 状态里都不出现密钥本身
	if st := s.State(); strings.Contains(stJSON(st), p.Secret) {
		t.Fatal("state leaks the pairing secret")
	}
}

// ---- 设备 token ----

func TestRevokedDeviceTokenRejected(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	a := pair(t, s, decodeSecret(t, s))
	b := pair(t, s, decodeSecret(t, s))
	// 两台都在
	if n := len(s.Devices()); n != 2 {
		t.Fatalf("devices = %d", n)
	}
	// 已连着的连接被撤销后立刻断开
	live, _ := dial(t, s, a.Token, "")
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
	if _, status := dial(t, s, a.Token, ""); status != http.StatusUnauthorized {
		t.Fatalf("revoked token dial status %d, want 401", status)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringAccount(a.Device.ID)); err == nil {
		t.Fatal("revoked device's keychain entry must be deleted")
	}
	// 别的设备不受影响
	c, status := dial(t, s, b.Token, "")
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
	if _, status := dial(t, s, b.Token, ""); status != http.StatusUnauthorized {
		t.Fatalf("self-revoked token dial %d", status)
	}
}

// TestPhoneCannotRevokeAnotherDevice：设备 token 只能撤销自己。B 撤 A → FORBIDDEN（A 确实存在，只是 B 没这个权限），
// A 的设备记录、钥匙串条目、正在用的连接都不受影响；B 自己照常在线。桌面（Service.RevokeDevice）仍是权威：
// B 连着的时候电脑也能撤掉 A。
func TestPhoneCannotRevokeAnotherDevice(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	a := pair(t, s, decodeSecret(t, s))
	b := pair(t, s, decodeSecret(t, s))

	// A 一直在连着（会话用的就是这条连接）
	connA, status := dial(t, s, a.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("A dial %d", status)
	}
	if _, code := call(t, connA, "a1", "hello", nil); code != "" {
		t.Fatalf("A hello: %q", code)
	}
	connB, status := dial(t, s, b.Token, "")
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
	if _, status := dial(t, s, a.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("A re-dial after refused revoke: %d", status)
	}
	if _, code := call(t, connB, "b4", "hello", nil); code != "" {
		t.Fatalf("B must still works: %q", code)
	}

	// 电脑才是权威：B 连着的时候，设置页撤销 A 照常生效，B 不受影响
	if err := s.RevokeDevice(a.Device.ID); err != nil {
		t.Fatalf("desktop revoke: %v", err)
	}
	if _, status := dial(t, s, a.Token, ""); status != http.StatusUnauthorized {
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
	if _, status := dial(t, s, b.Token, ""); status != http.StatusUnauthorized {
		t.Fatalf("self-revoked B's token: %d, want 401", status)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringAccount(b.Device.ID)); err == nil {
		t.Fatal("B's keychain entry must be deleted by self revoke")
	}
}

// TestDevicesListDoesNotLeakTokens：手机上的 devices.list 只给名字与时间，不给 token / 指纹。
func TestDevicesListDoesNotLeakTokens(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	a := pair(t, s, decodeSecret(t, s))
	b := pair(t, s, decodeSecret(t, s))
	connB, status := dial(t, s, b.Token, "")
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
	mailboxes := map[string]string{a.Device.ID: a.Relay.Mailbox, b.Device.ID: b.Relay.Mailbox}
	for _, d := range list.Devices {
		for k := range d {
			switch k {
			case "id", "name", "createdAt", "lastSeenAt",
				"relayMailbox": // 可选中继的公开邮箱名（relaycrypto.Derive(key) 的 mailboxId），不是机密
			default:
				t.Fatalf("devices.list exposes an unexpected field %q: %+v", k, d)
			}
		}
		if mb, _ := d["relayMailbox"].(string); mb == "" || mb != mailboxes[d["id"].(string)] {
			t.Fatalf("devices.list relayMailbox = %q, want the device's public mailbox: %+v", mb, d)
		}
	}
}

func TestUnknownAndMalformedTokens(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	_ = pair(t, s, decodeSecret(t, s))
	for _, tok := range []string{
		DeviceTokenPrefix + strings.Repeat("ab", 32), // 形状对、没见过
		"nomi-token." + strings.Repeat("ab", 24),     // 契约的每窗口 token 不是设备凭据
		"short", strings.Repeat("0", 65),
	} {
		if _, status := dial(t, s, tok, ""); status != http.StatusUnauthorized {
			t.Fatalf("token %q: status %d, want 401", tok, status)
		}
	}
	// 只带子协议、不带 token 的连接什么也调不了
	c, _ := dial(t, s, "", "")
	for _, m := range []string{"hello", "devices.list", "sessions.list"} {
		if _, code := call(t, c, m, m, nil); code != CodeUnauthorized {
			t.Fatalf("%s without token: %q", m, code)
		}
	}
}

func TestDevicesPersistAcrossRestart(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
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
	// 重启不换密钥：配对时固定的公钥在重启后照旧有效
	if s2.TLSPin() != s.TLSPin() {
		t.Fatalf("pin changed across restart: %q -> %q", s.TLSPin(), s2.TLSPin())
	}
	if _, status := dial(t, s2, out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("token after restart: %d", status)
	}
}

func url2(s *Service) string { return net.JoinHostPort("127.0.0.1", itoa(s.Port())) }

// ---- 开关 / 绑定 ----

func TestSwitchOnBindsAllInterfacesAndBackToLoopback(t *testing.T) {
	s, _ := newTestService(t, false)
	startService(t, s)
	url := url2(s) // 开关切换前后手机用的同一个地址（https://127.0.0.1:端口，见 httpsURL）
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
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	live, _ := dial(t, s, out.Token, "")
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
	if _, status := dial(t, s, out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("token after re-enable: %d", status)
	}
}

func TestSwitchOnRebindsAndDropsOldLivePhones(t *testing.T) {
	// 从关到开也是换绑：旧监听上的连接不能留在旧地址上继续用，手机要重新连（token 仍然有效）
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Addr(), "127.0.0.1:") {
		t.Fatalf("off bind %q", s.Addr())
	}
	live, _ := dial(t, s, out.Token, "")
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
	if _, status := dial(t, s, out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("token after rebind: %d", status)
	}
}

func TestServiceSurvivesWithoutAnyWindowToken(t *testing.T) {
	// 控制服务不依赖任何窗口 / 契约 token：只知道它自己的开关与设备存储
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	// 「窗口都关了」= 这里什么也没做；设备令牌照样能连
	if _, status := dial(t, s, out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
}

// ---- 传输层认证 ----

func TestUpgradeRequiresSubprotocolAndRejectsBrowserOrigins(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// 没有子协议（浏览器简单跨站请求的样子）：401（TLS 先过：按固定值连）
	_, res, err := websocket.Dial(ctx, "wss://"+url2(s)+"/", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &http.Transport{TLSClientConfig: PinnedTLSConfig(s.TLSPin())}},
	})
	if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no subprotocol: %v %v", err, res)
	}
	// 带 Origin（别人的网页）：403，即使是有效 token
	if _, status := dial(t, s, out.Token, "https://evil.example"); status != http.StatusForbidden {
		t.Fatalf("browser origin: %d, want 403", status)
	}
	// Host 不是 IP / localhost（DNS 重绑定）：401
	req, _ := http.NewRequest(http.MethodGet, "https://evil.example/", nil)
	req.Host = "evil.example"
	if s.hostsHeaderOK(req) {
		t.Fatal("non-IP Host accepted")
	}
	req.Host = "192.168.1.20:47800"
	if !s.hostsHeaderOK(req) {
		t.Fatal("IP Host rejected")
	}
	// 普通 HTTPS GET 不是 WebSocket：没有网页，404
	resp, err := pinnedClient(s).Get(httpsURL(s) + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("plain GET: %d, want 404", resp.StatusCode)
	}
}

// TestBrowserOriginsRejected：手机只有原生 App，它不带 Origin。带了 Origin 的握手都来自浏览器里的网页，
// 一律 403，哪怕 token 有效、哪怕 Origin 写的就是控制服务自己的地址（这里不再提供网页）。
func TestBrowserOriginsRejected(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	if _, status := dial(t, s, out.Token, ""); status != http.StatusSwitchingProtocols {
		t.Fatalf("native client (no Origin): %d, want 101", status)
	}
	for _, origin := range []string{
		httpsURL(s), "wss://" + url2(s), "https://evil.example", "http://" + url2(s), "null", "https://127.0.0.1",
	} {
		if _, status := dial(t, s, out.Token, origin); status != http.StatusForbidden {
			t.Errorf("origin %q: %d, want 403", origin, status)
		}
	}
	// 网页也拿不到配对：没有 token 的握手带 Origin 同样 403
	if _, status := dial(t, s, "", "https://evil.example"); status != http.StatusForbidden {
		t.Fatalf("pairing attempt from a page: %d, want 403", status)
	}
}

// TestNoBrowserPages：控制服务不提供网页、静态文件或证书下载（以前的 PWA 路由都没了）：
// 任何普通 HTTP 请求都是 404，没有 CSP / 页面缓存头那一套；开关关着时同样只听回环。
func TestNoBrowserPages(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	for _, path := range []string{"/", "/index.html", "/app.js", "/protocol.js", "/sw.js",
		"/manifest.webmanifest", "/icon.svg", "/styles.css", "/cert.pem", "/../go.mod", "/pwa"} {
		resp, err := pinnedClient(s).Get(httpsURL(s) + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", path, resp.StatusCode)
		}
		if resp.Header.Get("Content-Security-Policy") != "" || resp.Header.Get("Etag") != "" {
			t.Errorf("GET %s still sends page headers: %v", path, resp.Header)
		}
	}
	resp, err := pinnedClient(s).Post(httpsURL(s)+"/", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("POST: %d, want 404", resp.StatusCode)
	}

	off, _ := newTestService(t, false)
	startService(t, off)
	if !strings.HasPrefix(off.Addr(), "127.0.0.1:") {
		t.Fatalf("off bind %q", off.Addr())
	}
}

// ---- TLS（见 tls.go）----

// TestServicePresentsTLS：两种监听（开关关 = 回环，开 = 0.0.0.0）的第一个字节都是 TLS：
// 按配对载荷里固定的公钥能握手，拿到的就是控制服务自己的自签证书（SAN 覆盖回环与 localhost，
// 开关开着时还有本机局域网地址），hello 里的固定值与之一致。
func TestServicePresentsTLS(t *testing.T) {
	for _, allow := range []bool{false, true} {
		s, _ := newTestService(t, allow)
		startService(t, s)
		raw, err := tls.Dial("tcp", url2(s), PinnedTLSConfig(s.TLSPin()))
		if err != nil {
			t.Fatalf("allowPhone=%v: TLS handshake: %v", allow, err)
		}
		leaf := raw.ConnectionState().PeerCertificates[0]
		raw.Close()
		if leaf.Subject.CommonName == "" || !leaf.NotAfter.After(time.Now()) || !leaf.NotBefore.Before(time.Now()) {
			t.Fatalf("allowPhone=%v: odd certificate %+v", allow, leaf)
		}
		if SPKIPin(leaf) != s.TLSPin() {
			t.Fatalf("allowPhone=%v: served key %s, pin %s", allow, SPKIPin(leaf), s.TLSPin())
		}
		dns := strings.Join(leaf.DNSNames, ",")
		if dns != "localhost" {
			t.Fatalf("allowPhone=%v: DNS SANs = %q, want localhost only", allow, dns)
		}
		var ips []string
		for _, ip := range leaf.IPAddresses {
			ips = append(ips, ip.String())
		}
		if !slices.Contains(ips, "127.0.0.1") {
			t.Fatalf("allowPhone=%v: certificate does not cover 127.0.0.1: %v", allow, ips)
		}
		if allow != slices.Contains(ips, "198.51.100.23") {
			t.Fatalf("allowPhone=%v: certificate IPs = %v", allow, ips)
		}
		// 开关关着时配对链接是 FORBIDDEN；开着时链接里的固定值就是握手时拿到的公钥
		_, payload, _, err := s.PairingLink()
		if !allow {
			if err == nil {
				t.Fatal("pairing link while off must fail")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var p PairPayload
		if err := json.Unmarshal(mustDecode(t, payload), &p); err != nil {
			t.Fatal(err)
		}
		if p.TLS == nil || p.TLS.SPKISHA256 != SPKIPin(leaf) {
			t.Fatalf("payload pin %+v, served key %s", p.TLS, SPKIPin(leaf))
		}
	}
}

// TestPairingPinStableAcrossSANRefresh：局域网地址变了 → 用同一把密钥重签证书（SAN 变了），
// 但公钥不变，所以配对载荷里的 tls.spkiSha256 纹丝不动：已经固定的手机不受影响；
// 新地址也进了新证书。
func TestPairingPinStableAcrossSANRefresh(t *testing.T) {
	s, _ := newTestService(t, true)
	lan := []string{"198.51.100.23"}
	s.lan = func() []string { return append([]string(nil), lan...) }
	startService(t, s)
	pinOf := func() string {
		t.Helper()
		_, payload, _, err := s.PairingLink()
		if err != nil {
			t.Fatal(err)
		}
		var p PairPayload
		if err := json.Unmarshal(mustDecode(t, payload), &p); err != nil {
			t.Fatal(err)
		}
		if p.TLS == nil || len(p.TLS.SPKISHA256) != 64 {
			t.Fatalf("payload without a pin: %+v", p)
		}
		return p.TLS.SPKISHA256
	}
	before := pinOf()
	certBefore := s.CertPEM()
	lan = []string{"198.51.100.99"}
	if err := s.RefreshCert(); err != nil {
		t.Fatal(err)
	}
	certAfter := s.CertPEM()
	if string(certBefore) == string(certAfter) {
		t.Fatal("certificate was not re-issued after the LAN address changed")
	}
	if after := pinOf(); after != before {
		t.Fatalf("pin changed across a SAN refresh: %s -> %s", before, after)
	}
	// 新证书覆盖新地址、公钥还是那一把：旧 pin 照样能连
	raw, err := tls.Dial("tcp", url2(s), PinnedTLSConfig(before))
	if err != nil {
		t.Fatalf("old pin after the re-issue: %v", err)
	}
	leaf := raw.ConnectionState().PeerCertificates[0]
	raw.Close()
	var ips []string
	for _, ip := range leaf.IPAddresses {
		ips = append(ips, ip.String())
	}
	if !slices.Contains(ips, "198.51.100.99") || slices.Contains(ips, "198.51.100.23") {
		t.Fatalf("re-issued certificate IPs = %v", ips)
	}
}

// TestWrongPinRejectedAndPlaintextFails：错固定值（别的密钥）= 握手失败，没有任何 HTTP 状态；
// 正确固定值 = 101。明文 http / ws 打到 TLS 口：拿不到 WebSocket 升级。
func TestWrongPinRejectedAndPlaintextFails(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))

	// 另一把密钥的固定值（另一个 store，模拟别的机器 / 中间人）
	other := newCertStore(filepath.Join(t.TempDir(), TLSDir), "elsewhere", time.Now)
	if _, err := other.load(nil); err != nil {
		t.Fatal(err)
	}
	wrong := other.pin()
	if wrong == "" || wrong == s.TLSPin() {
		t.Fatalf("bad fixture pin %q", wrong)
	}
	if c, status := dialWith(t, s, wrong, "wss", out.Token, ""); c != nil || status != 0 {
		t.Fatalf("wrong pin: conn %v status %d, want TLS failure", c, status)
	}
	// 不固定（空固定值）也一样连不上：TLS 配置里 pin 形状不对，VerifyPeerCertificate 直接拒
	if c, status := dialWith(t, s, "", "wss", out.Token, ""); c != nil || status != 0 {
		t.Fatalf("unpinned: conn %v status %d, want TLS failure", c, status)
	}
	if _, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: PinnedTLSConfig(wrong)}}).Get(httpsURL(s) + "/"); err == nil {
		t.Fatal("https GET with a wrong pin must fail")
	}
	// 正确固定值：能连、能用
	c, status := dialWith(t, s, s.TLSPin(), "wss", out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("correct pin: status %d", status)
	}
	if _, code := call(t, c, "1", "hello", nil); code != "" {
		t.Fatalf("hello with the correct pin: %q", code)
	}

	// 明文 WebSocket（ws://）打到 TLS 口：没有 101
	if c, status := dialWith(t, s, "", "ws", out.Token, ""); c != nil || status == http.StatusSwitchingProtocols {
		t.Fatalf("plaintext ws got %v %d", c, status)
	}
	// 明文 HTTP GET：TLS 层就断了（Go 的 TLS 服务器回 400，随后关闭连接）
	resp, err := http.Get("http://" + url2(s) + "/")
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("plaintext HTTP got %d", resp.StatusCode)
		}
	}
	// 明文 POST 到 /pair 一类的方式同样进不来：直接往监听上写 HTTP 请求，读到的是 TLS 报警 / 400，不是 101
	conn, err := net.Dial("tcp", url2(s))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: " + url2(s) + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"))
	reply, _ := io.ReadAll(conn)
	if strings.Contains(string(reply), "101") || strings.Contains(string(reply), "Switching Protocols") {
		t.Fatalf("plaintext upgrade accepted: %q", reply)
	}
}

func TestSessionMethodsAreGated(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	c, _ := dial(t, s, out.Token, "")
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
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	c, _ := dial(t, s, out.Token, "")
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

func mustDial(t *testing.T, s *Service) *websocket.Conn {
	t.Helper()
	c, status := dial(t, s, "", "")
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

// ---- 用户自己搭的通道：mobileCp.advertisedHost（docs/features/mobile-control-reachability.md）----

// dialHost：像手机一样连控制服务，但 Host 头写成 host（隧道里常见的 Host 重写：frp / Cloudflare Tunnel
// 把外部主机名转给本机端口）。本进程里连的是回环上的同一个端口。
func dialHost(t *testing.T, s *Service, host, token, origin string) (*websocket.Conn, *http.Response, error) {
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
	// Go 的 http 客户端不认 Header["Host"]：Host 来自 URL。URL 写成要模拟的主机名，
	// 实际连接一律拨到本机回环上的控制端口（像隧道把这个名字送到电脑上），按固定值校验公钥。
	target := host
	if _, _, err := net.SplitHostPort(host); err != nil {
		target = net.JoinHostPort(host, itoa(s.Port()))
	}
	loop := url2(s)
	return websocket.Dial(ctx, "wss://"+target+"/", &websocket.DialOptions{
		HTTPHeader:   hdr,
		Subprotocols: protos,
		HTTPClient: &http.Client{Transport: &http.Transport{
			TLSClientConfig: PinnedTLSConfig(s.TLSPin()),
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, loop)
			},
		}},
	})
}

// reachabilityOfConn：在这条连接上问 hello，拿到 hello.reachability
func helloReachability(t *testing.T, c *websocket.Conn) string {
	t.Helper()
	raw, code := call(t, c, "hello-1", "hello", nil)
	if code != "" {
		t.Fatalf("hello: %s", code)
	}
	var h Hello
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	return h.Reachability
}

func TestCleanAdvertisedHost(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"", "", true},
		{"   ", "", true},
		{"100.64.0.7", "100.64.0.7", true}, // Tailscale 地址
		{" 100.64.0.7 ", "100.64.0.7", true},
		{"10.0.0.5", "10.0.0.5", true}, // WireGuard 对端
		{"[fd7a:115c:a1e0::1]", "fd7a:115c:a1e0::1", true},
		{"fd7a:115c:a1e0::1", "fd7a:115c:a1e0::1", true},
		{"studio.tail1abc.ts.net", "studio.tail1abc.ts.net", true}, // MagicDNS
		{"Studio.Tail1ABC.ts.net", "studio.tail1abc.ts.net", true},
		{"nomi.example.com", "nomi.example.com", true}, // Cloudflare Tunnel
		{"frp-7f3a.somehost.net", "frp-7f3a.somehost.net", true},
		{"studio", "studio", true},               // 单段名字
		{"my-box.tail-scale.ts.net.", "", false}, // 结尾的点
		{"localhost", "localhost", true},         // 合法但对手机没用（只警告，不在这里拦）
		{"https://nomi.example.com", "", false},  // 协议
		{"nomi.example.com:8443", "", false},     // 端口
		{"nomi.example.com/pair", "", false},     // 路径
		{"nomi.example.com?x=1", "", false},
		{"nomi.example.com#frag", "", false},
		{"user@nomi.example.com", "", false}, // 用户信息
		{"*.nomi.example.com", "", false},    // 通配符
		{"0.0.0.0", "", false},
		{"::", "", false},
		{"999.1.1.1", "", false}, // 写坏的 IP 不当主机名
		{"1.2.3.4.5", "", false},
		{"bad_name.example.com", "", false},
		{"-lead.example.com", "", false},
		{"trail-.example.com", "", false},
		{"a..b", "", false},
		{strings.Repeat("a", 64) + ".example.com", "", false},
		{strings.Repeat("a.", 130) + "com", "", false},
	}
	for _, c := range cases {
		got, ok := CleanAdvertisedHost(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("CleanAdvertisedHost(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestAdvertisedHostPairingAndHostAllowlist：Host 白名单只放开「用户填的那一个名字」——
// 回环、IP 字面量照旧；填了主机名之后那个名字可以（大小写不敏感、带端口也行），随机域名仍然不行；
// 开关关着时只认回环（填了名字也不认）。
func TestAdvertisedHostPairingAndHostAllowlist(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	ok := func(host string) bool {
		req, _ := http.NewRequest(http.MethodGet, "https://"+url2(s)+"/", nil)
		req.Host = host
		return s.hostsHeaderOK(req)
	}
	// 没填：和以前一样
	for host, want := range map[string]bool{
		"":                       true,
		"localhost":              true,
		"LOCALHOST:47800":        true,
		"127.0.0.1":              true,
		"[::1]:47800":            true,
		"192.168.1.20:47800":     true,
		"198.51.100.23":          true,
		"studio.tail1abc.ts.net": false, // 随机的 / 没填过的域名
		"evil.example":           false,
		"nomi.example.com:8443":  false,
	} {
		if got := ok(host); got != want {
			t.Fatalf("without an advertised host, Host %q accepted = %v, want %v", host, got, want)
		}
	}
	if err := s.SetAdvertisedHost("Studio.Tail1abc.ts.net"); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{
		"studio.tail1abc.ts.net":       true,
		"STUDIO.tail1abc.ts.net":       true,
		"studio.tail1abc.ts.net:47800": true,
		"other.tail1abc.ts.net":        false, // 同一个域下的别的名字也不行
		"tail1abc.ts.net":              false,
		"evil.example":                 false,
		"127.0.0.1":                    true,
		"192.168.1.20":                 true,
	} {
		if got := ok(host); got != want {
			t.Fatalf("with advertised host, Host %q accepted = %v, want %v", host, got, want)
		}
	}
	// IP 形态的地址：照旧（IP 字面量本来就都认得）
	if err := s.SetAdvertisedHost("100.64.0.7"); err != nil {
		t.Fatal(err)
	}
	if !s.hostsHeaderOK(&http.Request{Host: "100.64.0.7:47800"}) || ok("evil.example") {
		t.Fatal("IP advertised host must keep the IP rule and still reject hostnames")
	}
	// 关掉开关：只认回环（局域网 IP 也不再是「服务器自己的地址」——它已经不听了）
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdvertisedHost("studio.tail1abc.ts.net"); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{
		"127.0.0.1:4711":              true,
		"localhost":                   true,
		"studio.tail1abc.ts.net":      false,
		"studio.tail1abc.ts.net:4711": false,
		"other.tail1abc.ts.net":       false,
	} {
		if got := ok(host); got != want {
			t.Fatalf("while off, Host %q accepted = %v, want %v", host, got, want)
		}
	}
}

// TestAdvertisedHostPairingPayloadAndReachability：配对链接改用填的地址（空 = 局域网 IPv4）；
// 用它连回来时 hello.reachability = "tunnel"，走局域网 IP 是 "lan"，本机回环是 "loopback"。
// 认证不变：同一个设备 token、同一个子协议、同一个公钥固定值。
func TestAdvertisedHostPairingPayloadAndReachability(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	pin := s.TLSPin()

	payloadHost := func() PairPayload {
		t.Helper()
		_, payload, _, err := s.PairingLink()
		if err != nil {
			t.Fatal(err)
		}
		var p PairPayload
		if err := json.Unmarshal(mustDecode(t, payload), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// 默认：局域网 IPv4
	if p := payloadHost(); p.Host != "198.51.100.23" {
		t.Fatalf("default pairing host = %q", p.Host)
	}
	if st := s.State(); st.AdvertisedHost != "" || st.PairingHost != "198.51.100.23" || st.PairingReachability != ReachabilityLAN {
		t.Fatalf("default state = %+v", st)
	}
	if _, _, _, err := s.PairingLink(); err != nil { // 先开一条配对链接
		t.Fatal(err)
	}
	if err := s.SetAdvertisedHost("nomi.example.com"); err != nil {
		t.Fatal(err)
	}
	// 地址变了：进行中的配对链接作废（它广告的是旧地址）
	if s.pairing.active(s.now()) != 0 {
		t.Fatal("an open pairing link must be voided when the advertised host changes")
	}
	p := payloadHost()
	if p.Host != "nomi.example.com" || p.TLS == nil || p.TLS.SPKISHA256 != pin {
		t.Fatalf("pairing payload after set = %+v, want host nomi.example.com and the same pin", p)
	}
	st := s.State()
	if st.AdvertisedHost != "nomi.example.com" || st.PairingHost != "nomi.example.com" ||
		st.PairingReachability != ReachabilityTunnel {
		t.Fatalf("state after set = %+v", st)
	}
	out := pair(t, s, p.Secret)
	// 同一个 token、同一个公钥固定值：从隧道主机名连回来
	c, res, err := dialHost(t, s, "nomi.example.com", out.Token, "")
	if err != nil {
		t.Fatalf("tunnel host dial: %v (%v)", err, res)
	}
	if got := helloReachability(t, c); got != ReachabilityTunnel {
		t.Fatalf("hello.reachability over the advertised host = %q, want tunnel", got)
	}
	// 同一个 token 从局域网 IP / 本机回环连：照常，reachability 如实报告
	lc, res, err := dialHost(t, s, "198.51.100.23:"+itoa(s.Port()), out.Token, "")
	if err != nil {
		t.Fatalf("LAN host dial: %v (%v)", err, res)
	}
	if got := helloReachability(t, lc); got != ReachabilityLAN {
		t.Fatalf("hello.reachability over the LAN address = %q, want lan", got)
	}
	back, status := dial(t, s, out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("loopback dial %d", status)
	}
	if got := helloReachability(t, back); got != ReachabilityLoopback {
		t.Fatalf("hello.reachability on loopback = %q, want loopback", got)
	}
	// 随机的域名：Host 被挡（401），哪怕 token 有效
	if _, res, err := dialHost(t, s, "evil.example", out.Token, ""); err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("random host dial: %v %v, want 401", err, res)
	}
	// Origin 用别的名字也一样挡
	if _, res, err := dialHost(t, s, "nomi.example.com", out.Token, "https://evil.example"); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin over the advertised host: %v %v, want 403", err, res)
	}
	// 写的是隧道主机名自己的地址也一样挡：控制服务不提供网页，任何带 Origin 的握手都 403
	if _, res, err := dialHost(t, s, "nomi.example.com:"+itoa(s.Port()), out.Token, "https://nomi.example.com:"+itoa(s.Port())); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("own-origin dial over the advertised host: %v %v, want 403", err, res)
	}
	// 手机 App（不带 Origin）经隧道主机名照常连
	if _, res, err := dialHost(t, s, "nomi.example.com:"+itoa(s.Port()), out.Token, ""); err != nil {
		t.Fatalf("app dial over the advertised host: %v (%v)", err, res)
	}
}

// TestAdvertisedHostReissuesCertWithSameKey：填了主机名之后证书用同一把密钥重签（主机名进 DNS SAN），
// 公钥固定值不变；清空后主机名从证书里去掉，固定值仍然不变。
func TestAdvertisedHostReissuesCertWithSameKey(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	before := s.TLSPin()
	certBefore := string(s.CertPEM())
	if err := s.SetAdvertisedHost("studio.tail1abc.ts.net"); err != nil {
		t.Fatal(err)
	}
	certAfter := string(s.CertPEM())
	if certBefore == certAfter {
		t.Fatal("certificate should be re-issued to cover the advertised host")
	}
	if s.TLSPin() != before {
		t.Fatalf("pin changed across the re-issue: %s -> %s", before, s.TLSPin())
	}
	raw, err := tls.Dial("tcp", url2(s), PinnedTLSConfig(before))
	if err != nil {
		t.Fatalf("old pin after the re-issue: %v", err)
	}
	leaf := raw.ConnectionState().PeerCertificates[0]
	raw.Close()
	if !slices.Contains(leaf.DNSNames, "studio.tail1abc.ts.net") {
		t.Fatalf("DNS SANs = %v, want the advertised host", leaf.DNSNames)
	}
	if err := s.SetAdvertisedHost(""); err != nil {
		t.Fatal(err)
	}
	if s.TLSPin() != before {
		t.Fatal("pin changed after clearing the advertised host")
	}
	raw, err = tls.Dial("tcp", url2(s), PinnedTLSConfig(before))
	if err != nil {
		t.Fatal(err)
	}
	leaf = raw.ConnectionState().PeerCertificates[0]
	raw.Close()
	if slices.Contains(leaf.DNSNames, "studio.tail1abc.ts.net") {
		t.Fatalf("DNS SANs after clearing = %v", leaf.DNSNames)
	}
	// 不合法的值：BAD_INPUT，地址不变，证书也不重签
	if err := s.SetAdvertisedHost("https://evil.example"); err == nil {
		t.Fatal("a URL must be rejected")
	}
	if s.AdvertisedHost() != "" {
		t.Fatalf("rejected value was stored: %q", s.AdvertisedHost())
	}
}

// TestAdvertisedHostPersistsAcrossRestart：settings.json 的 mobileCp.advertisedHost 重启后仍然生效；
// 文件里写坏的值当没设（不报错、不放宽 Host 白名单）。
func TestAdvertisedHostPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(f, []byte(`{"mascot":{"enabled":true},"mobileCp":{"allowPhone":true,"advertisedHost":"Studio.Tail1abc.ts.net"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(Options{UserData: dir, SettingsFile: f, LANAddresses: func() []string { return []string{"198.51.100.23"} }})
	defer s.Stop()
	if s.AdvertisedHost() != "studio.tail1abc.ts.net" {
		t.Fatalf("advertised host = %q", s.AdvertisedHost())
	}
	if s.PreferredHost() != "studio.tail1abc.ts.net" {
		t.Fatalf("preferred host = %q", s.PreferredHost())
	}
	// 写回开关时保留 advertisedHost
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]any
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	part, _ := all["mobileCp"].(map[string]any)
	// 文件里保留用户原来的写法（大小写），读的时候再规范化
	if h, _ := part["advertisedHost"].(string); !strings.EqualFold(h, "studio.tail1abc.ts.net") || part["allowPhone"] != false {
		t.Fatalf("settings.json mobileCp = %#v", part)
	}
	if all["mascot"] == nil {
		t.Fatal("other settings were dropped")
	}
	// 真的「重启」：同一个文件重新 New 一次，地址仍然生效（此时开关是关的：配对地址退回回环）
	s2 := New(Options{UserData: dir, SettingsFile: f, LANAddresses: func() []string { return []string{"198.51.100.23"} }})
	defer s2.Stop()
	if s2.AdvertisedHost() != "studio.tail1abc.ts.net" || s2.Enabled() {
		t.Fatalf("after restart: advertised = %q, enabled = %v", s2.AdvertisedHost(), s2.Enabled())
	}
	if s2.PreferredHost() != Loopback {
		t.Fatalf("preferred host while off = %q", s2.PreferredHost())
	}

	broken := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(broken, []byte(`{"mobileCp":{"allowPhone":true,"advertisedHost":"https://x.example/pair"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{UserData: filepath.Dir(broken), SettingsFile: broken, LANAddresses: func() []string { return []string{"198.51.100.23"} }})
	defer b.Stop()
	if b.AdvertisedHost() != "" {
		t.Fatalf("a broken advertised host must be ignored, got %q", b.AdvertisedHost())
	}
	if b.hostsHeaderOK(&http.Request{Host: "x.example"}) {
		t.Fatal("a broken advertised host must not widen the Host allowlist")
	}
	// 写一个合法的值进去会把它修好（保留别的键）
	if err := b.SetAdvertisedHost("nomi.example.com"); err != nil {
		t.Fatal(err)
	}
	if b.AdvertisedHost() != "nomi.example.com" || b.settings.Load().AdvertisedHost != "nomi.example.com" {
		t.Fatal("advertised host not stored")
	}
}

func TestMobilecpRestartPreservesPortForPairedPhone(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	settingsFile := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"mobileCp":{"allowPhone":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
	newSvc := func() *Service {
		return New(Options{
			UserData:     dir,
			SettingsFile: settingsFile,
			Now:          clk.Now,
			LANAddresses: func() []string { return []string{"198.51.100.23"} },
			FileRoot:     filepath.Join(dir, "Nomi Mobile"),
		})
	}

	s1 := newSvc()
	startService(t, s1)
	port1 := s1.Port()
	if port1 <= 0 {
		t.Fatalf("unexpected initial port %d", port1)
	}
	out := pair(t, s1, decodeSecret(t, s1))
	pin1 := s1.TLSPin()
	s1.Stop()

	// 模拟桌面端重启（如 pnpm dev 重新编译重启）：Port 传 0，但从 settings.json 复用上次端口。
	s2 := newSvc()
	t.Cleanup(s2.Stop)
	startService(t, s2)
	if s2.Port() != port1 {
		t.Fatalf("restart changed port from %d to %d", port1, s2.Port())
	}
	if s2.TLSPin() != pin1 {
		t.Fatalf("restart changed TLS pin from %s to %s", pin1, s2.TLSPin())
	}
	c2, status := dial(t, s2, out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("reconnect dial status %d", status)
	}
	if _, code := call(t, c2, "h1", "hello", nil); code != "" {
		t.Fatalf("reconnect hello error=%q", code)
	}
}

func TestDeviceConnectBroadcastsLastSeenUpdate(t *testing.T) {
	s, clk := newTestService(t, true)
	var changes int
	s.OnChanged(func() { changes++ })
	startService(t, s)

	out := pair(t, s, decodeSecret(t, s))
	if devs := s.Devices(); len(devs) != 1 || devs[0].LastSeenAt != 0 {
		t.Fatalf("expected paired device with LastSeenAt=0 before connect, got %+v", devs)
	}

	changes = 0
	clk.Advance(10 * time.Second)
	c, status := dial(t, s, out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	if _, code := call(t, c, "h1", "hello", nil); code != "" {
		t.Fatalf("hello code=%q", code)
	}
	if changes == 0 {
		t.Fatal("expected OnChanged to fire when authenticated phone connects")
	}
	devs := s.State().Devices
	if len(devs) != 1 || devs[0].LastSeenAt <= 0 {
		t.Fatalf("expected updated LastSeenAt in state after connect, got %+v", devs)
	}
}

// readAdvertisedEvent：等一条 hello.advertised（电脑改对外公布地址时推给已认证连接）。
func readAdvertisedEvent(t *testing.T, c *websocket.Conn) (host string, port int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, raw, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read hello.advertised: %v", err)
	}
	var f struct {
		Event string         `json:"event"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.Event != EventAdvertised {
		t.Fatalf("not hello.advertised: %s", raw)
	}
	if ty, _ := f.Data["type"].(string); ty != EventAdvertised {
		t.Fatalf("data.type = %v, want %s (raw %s)", f.Data["type"], EventAdvertised, raw)
	}
	host, _ = f.Data["advertisedHost"].(string)
	if p, ok := f.Data["port"].(float64); ok {
		port = int(p)
	}
	return host, port
}

// TestAdvertisedHostPushedToLiveConnection：已经在线的已配对手机（不必重连、不必再调 hello）
// 在电脑 SetAdvertisedHost 之后立刻收到 hello.advertised；清空时事件里不再带地址。
func TestAdvertisedHostPushedToLiveConnection(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	c, status := dial(t, s, out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("device dial %d", status)
	}
	if _, code := call(t, c, "h", "hello", nil); code != "" {
		t.Fatalf("hello: %s", code)
	}
	if err := s.SetAdvertisedHost("Nomi-Laptop.Tailnet-Name.ts.net"); err != nil {
		t.Fatal(err)
	}
	host, port := readAdvertisedEvent(t, c)
	if host != "nomi-laptop.tailnet-name.ts.net" || port != s.Port() || port <= 0 {
		t.Fatalf("live advertised event = %q:%d, want cleaned host and listening port %d", host, port, s.Port())
	}
	if err := s.SetAdvertisedHost(""); err != nil {
		t.Fatal(err)
	}
	host, port = readAdvertisedEvent(t, c)
	if host != "" || port != 0 {
		t.Fatalf("cleared advertised event = %q:%d, want empty", host, port)
	}
}

// TestHelloAdvertisedHostAndPort：hello 在已认证的连接上带上「对外公布的地址」与当前控制端口——
// 已配对的手机在局域网里配对之后，电脑才填了自建通道地址，手机靠这个在已鉴权连接上记下通道地址；
// 清空地址后 hello 不再给（手机下次同步时丢掉）；端口永远是控制服务当前在监听的端口。
// 未认证的连接调不到 hello（只有配对方法），拿不到这个地址。
// 已经在线的手机会另外收到 hello.advertised（见 TestAdvertisedHostPushedToLiveConnection）；
// 本测试里的 call 会跳过这些事件帧。
func TestHelloAdvertisedHostAndPort(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	c, status := dial(t, s, out.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("device dial %d", status)
	}
	hello := func() (Hello, string) {
		t.Helper()
		raw, code := call(t, c, "h", "hello", nil)
		if code != "" {
			t.Fatalf("hello: %s", code)
		}
		var h Hello
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
		return h, string(raw)
	}
	// 配对时没填地址：不给（手机据此丢掉之前记下的通道地址）
	if h, _ := hello(); h.AdvertisedHost != "" || h.Port != 0 {
		t.Fatalf("hello before an advertised host = %+v, want no advertised endpoint", h)
	}
	// 局域网配对之后才填自建通道地址：同一条已认证连接上下一次 hello 就带上它（大小写规范化）
	if err := s.SetAdvertisedHost("Nomi-Laptop.Tailnet-Name.ts.net"); err != nil {
		t.Fatal(err)
	}
	h, raw := hello()
	if h.AdvertisedHost != "nomi-laptop.tailnet-name.ts.net" {
		t.Fatalf("hello.advertisedHost = %q, want the cleaned advertised host", h.AdvertisedHost)
	}
	if h.Port != s.Port() || h.Port <= 0 {
		t.Fatalf("hello.port = %d, want the listening control port %d", h.Port, s.Port())
	}
	// 地址本身不是凭据：hello 里没有 token、没有 relayKey
	if strings.Contains(raw, out.Token) || strings.Contains(raw, out.Relay.Key) {
		t.Fatalf("hello leaks a credential: %s", raw)
	}
	// IP 形态也照旧（IPv6 去方括号）
	if err := s.SetAdvertisedHost("[fd7a:115c:a1e0::1]"); err != nil {
		t.Fatal(err)
	}
	h, raw = hello()
	if h.AdvertisedHost != "fd7a:115c:a1e0::1" {
		t.Fatalf("hello.advertisedHost = %q, want the IPv6 literal", h.AdvertisedHost)
	}
	if !strings.Contains(raw, `"advertisedHost"`) || !strings.Contains(raw, `"port"`) {
		t.Fatalf("hello JSON must carry advertisedHost and port: %s", raw)
	}
	// 清空：下次同步就没有了
	if err := s.SetAdvertisedHost(""); err != nil {
		t.Fatal(err)
	}
	h, clearRaw := hello()
	if h.AdvertisedHost != "" || h.Port != 0 || strings.Contains(clearRaw, "advertisedHost") {
		t.Fatalf("hello after clearing = %s, want the advertised endpoint gone", clearRaw)
	}
	// 控制服务没在监听：没有端口（手机不会拿它去连）
	s.Stop()
	if p := s.listenPort(); p != 0 {
		t.Fatalf("listenPort after Stop = %d, want 0", p)
	}
}

// TestHelloAdvertisedEndpointNeedsAuth：未认证的连接只能配对，hello（含对外公布地址）回 UNAUTHORIZED；
// 地址也不进 mDNS 广告以外的任何广播（配对结果里没有它）。
func TestHelloAdvertisedEndpointNeedsAuth(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	if err := s.SetAdvertisedHost("nomi.example.com"); err != nil {
		t.Fatal(err)
	}
	anon, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("anonymous dial %d", status)
	}
	if raw, code := call(t, anon, "1", "hello", nil); code != CodeUnauthorized || raw != nil {
		t.Fatalf("anonymous hello = %s %q, want UNAUTHORIZED", raw, code)
	}
	// 配对结果里只有设备凭据与中继密钥：没有对外公布地址（它不是配对载荷）
	out := pair(t, s, decodeSecret(t, s))
	if b := mustJSON(out); strings.Contains(b, "nomi.example.com") {
		t.Fatalf("pair.complete leaks the advertised host: %s", b)
	}
}
