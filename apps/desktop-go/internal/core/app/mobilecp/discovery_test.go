package mobilecp

// discovery_test.go：mDNS 广告（discovery.go）。全部经注入的 discoverFunc 观察，不碰真实组播：
// 每条广告只记下了名字与 TXT，测试断言「公布了什么、什么时候撤回」，以及「广告不是凭据」。

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeAdvertiser：替换 discoverFunc，记下每一条发出去的广告（名字 + TXT + 端口）与撤回次数。
type fakeAdvertiser struct {
	mu       sync.Mutex
	live     int // 现在有几条广告没撤回
	total    int // 发过几条
	stopped  int // 撤回了几条
	name     string
	port     int
	text     []string // 最近一条广告的原样 TXT
	err      error    // 非 nil：广告起不来（模拟没有局域网地址 / 组播起不来）
	shutdown int
}

func (f *fakeAdvertiser) advertise(name string, port int, text []string) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.total++
	f.live++
	f.name, f.port, f.text = name, port, slices.Clone(text)
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.live--
			f.stopped++
		})
	}, nil
}

// snapshot：一条广告的状态（没有广告时 text 为 nil）
func (f *fakeAdvertiser) snapshot() (live, total, stopped int, name string, port int, text []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live, f.total, f.stopped, f.name, f.port, slices.Clone(f.text)
}

// useFakeDiscovery：把这个服务的 mDNS 换成记录器（不轮询网络、不起组播），返回记录器。
func useFakeDiscovery(t *testing.T, s *Service) *fakeAdvertiser {
	t.Helper()
	f := &fakeAdvertiser{}
	s.discovery.mu.Lock()
	s.discovery.advertise = f.advertise
	s.discovery.watchNetwork = false
	s.discovery.mu.Unlock()
	return f
}

// advertisementText：一条广告里所有会离开这台电脑的字节（实例名 + TXT），用来查秘密。
func advertisementText(name string, text []string) string {
	return name + "\n" + strings.Join(text, "\n")
}

// TestDiscoveryTXTNeverCarriesSecrets：广告里没有配对密钥、设备 token、私钥，也没有配对链接。
// 拿真的生成一把配对密钥、配一台真的手机、读出真的私钥文件来比：实例名、TXT 与广告状态里一个都不能出现。
func TestDiscoveryTXTNeverCarriesSecrets(t *testing.T) {
	s, _ := newTestService(t, true)
	fake := useFakeDiscovery(t, s)
	startService(t, s)

	// 真的配对链接与设备 token
	_, payload, _, err := s.PairingLink()
	if err != nil {
		t.Fatal(err)
	}
	var p PairPayload
	if err := json.Unmarshal(mustDecode(t, payload), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Secret) < 16 {
		t.Fatalf("pairing secret too short to prove anything: %q", p.Secret)
	}
	res := pair(t, s, p.Secret)
	if !strings.HasPrefix(res.Token, DeviceTokenPrefix) || len(res.Token) < len(DeviceTokenPrefix)+16 {
		t.Fatalf("device token %q", res.Token)
	}

	live, total, _, name, port, text := fake.snapshot()
	if live != 1 || total != 1 {
		t.Fatalf("advertising live=%d total=%d, want one live advertisement", live, total)
	}
	if port != s.Port() || port <= 0 {
		t.Fatalf("advertised port = %d, want the control port %d", port, s.Port())
	}
	if name == "" || text == nil {
		t.Fatalf("advertisement name=%q text=%v", name, text)
	}
	// TXT 的形状：只有这几项（多一项就是新的公开信息，要写进文档与 discovery.go 的文件头）
	allowed := map[string]bool{"role": true, "proto": true, "instance": true, "host": true, "hostname": true, "pin": true}
	for _, kv := range text {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !allowed[k] || v == "" {
			t.Fatalf("unexpected TXT entry %q", kv)
		}
	}
	if !slices.Contains(text, "role="+discoveryRole) || !slices.Contains(text, "proto="+discoveryProto) ||
		!slices.Contains(text, "pin="+s.TLSPin()) {
		t.Fatalf("TXT %v, want role, proto and the public pin", text)
	}
	// 唯一允许出现的长 hex 是公钥固定值（公共信息，配对链接里本来就有）：把它拿掉之后不能再有 32 位以上的 hex
	rest := strings.ReplaceAll(advertisementText(name, text), s.TLSPin(), "")
	if hexRun(rest) >= 32 {
		t.Fatalf("advertisement carries a long hex run besides the pin: %q", rest)
	}

	// 秘密一个都不能出现：配对密钥（及其 SHA-256 的 hex）、设备 token（及其 SHA-256、钥匙串里的 keyring 账号不涉及），
	// 私钥（PEM 全文、DER 的 hex、私钥分量）。
	ad := advertisementText(name, text)
	state, err := json.Marshal(s.State())
	if err != nil {
		t.Fatal(err)
	}
	strHash := func(v string) string {
		sum := sha256.Sum256([]byte(v))
		return hex.EncodeToString(sum[:])
	}
	secrets := map[string]string{
		"pairing secret": p.Secret,
		"pairing digest": strHash(p.Secret),
		"device token":   res.Token,
		"device digest":  strHash(res.Token),
	}
	keyPEM, err := readTLSFile(s.certs.path(tlsKeyFile))
	if err != nil {
		t.Fatalf("read the private key file: %v", err)
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil || block.Type != "PRIVATE KEY" {
		t.Fatal("no private key in the tls dir")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	secrets["private key PEM"] = string(keyPEM)
	secrets["private key DER"] = strings.ToLower(hex.EncodeToString(block.Bytes))
	secrets["private key scalar"] = strings.ToLower(hex.EncodeToString(key.(*ecdsa.PrivateKey).D.Bytes()))
	for what, secret := range secrets {
		if secret == "" || len(secret) < 16 {
			t.Fatalf("secret %s is too short to prove anything: %q", what, secret)
		}
		if strings.Contains(ad, secret) {
			t.Fatalf("advertisement leaks the %s: name=%q text=%v", what, name, text)
		}
	}
	for _, what := range []string{p.Secret, res.Token, "nomi-phone://", "pair#"} {
		if strings.Contains(string(state), what) {
			t.Fatalf("state leaks %q: %s", what, state)
		}
	}
	// 广告状态本身（调试与测试用）：也没有秘密
	if st := s.discovery.State(); !st.Active || strings.Contains(st.Instance+strings.Join(st.Text, ""), p.Secret) {
		t.Fatalf("discovery state %+v", st)
	}

	// 换了配对链接 / 撤销了设备也还是同一份公开信息：广告不会因为一次配对而变
	_, payload2, _, err := s.PairingLink()
	if err != nil {
		t.Fatal(err)
	}
	var p2 PairPayload
	if err := json.Unmarshal(mustDecode(t, payload2), &p2); err != nil {
		t.Fatal(err)
	}
	s.refreshDiscovery()
	_, total, _, _, _, text2 := fake.snapshot()
	if total != 1 || !slices.Equal(text, text2) {
		t.Fatalf("advertisement changed after re-pairing: total=%d %v -> %v", total, text, text2)
	}
}

// hexRun：最长的一段连续小写 hex
func hexRun(s string) int {
	best, cur := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' {
			cur++
			if cur > best {
				best = cur
			}
			continue
		}
		cur = 0
	}
	return best
}

// TestDiscoveryFollowsSwitchAndSetting：(b) 「允许手机连接」关着、或「在局域网里被发现」关掉 → 不广告；
// 都开着才广告；任何一个关掉立刻撤回。
func TestDiscoveryFollowsSwitchAndSetting(t *testing.T) {
	t.Run("allowPhone off: no advert", func(t *testing.T) {
		s, _ := newTestService(t, false)
		fake := useFakeDiscovery(t, s)
		startService(t, s)
		if live, total, _, _, _, _ := fake.snapshot(); live != 0 || total != 0 {
			t.Fatalf("advertising while phone access is off: live=%d total=%d", live, total)
		}
		// 打开开关才广告
		if err := s.SetAllowPhone(true); err != nil {
			t.Fatal(err)
		}
		if live, total, _, _, _, _ := fake.snapshot(); live != 1 || total != 1 {
			t.Fatalf("after switching on: live=%d total=%d", live, total)
		}
		// 关掉开关 = 撤回
		if err := s.SetAllowPhone(false); err != nil {
			t.Fatal(err)
		}
		if live, _, _, _, _, _ := fake.snapshot(); live != 0 {
			t.Fatalf("advertisement survived switching phone access off: live=%d", live)
		}
		if s.discovery.Advertising() {
			t.Fatal("discovery still reports an advertisement")
		}
	})

	t.Run("discoverable off: no advert", func(t *testing.T) {
		s, _ := newTestService(t, false)
		fake := useFakeDiscovery(t, s)
		startService(t, s)
		if err := s.SetDiscoverable(false); err != nil {
			t.Fatal(err)
		}
		if err := s.SetAllowPhone(true); err != nil {
			t.Fatal(err)
		}
		if live, total, _, _, _, _ := fake.snapshot(); live != 0 || total != 0 {
			t.Fatalf("advertising with discoverable off: live=%d total=%d", live, total)
		}
		// 打开「被发现」：现在才广告
		if err := s.SetDiscoverable(true); err != nil {
			t.Fatal(err)
		}
		if live, total, _, _, _, _ := fake.snapshot(); live != 1 || total != 1 {
			t.Fatalf("after turning discovery on: live=%d total=%d", live, total)
		}
		// 再关掉 = 立刻撤回（不只是不重发）
		if err := s.SetDiscoverable(false); err != nil {
			t.Fatal(err)
		}
		if live, _, _, _, _, _ := fake.snapshot(); live != 0 {
			t.Fatalf("advertisement survived turning discovery off: live=%d", live)
		}
		// 再打开：按当下的公开信息重发一次
		if err := s.SetDiscoverable(true); err != nil {
			t.Fatal(err)
		}
		if live, total, _, _, _, _ := fake.snapshot(); live != 1 || total != 2 {
			t.Fatalf("after re-enabling: live=%d total=%d", live, total)
		}
	})

	t.Run("default is on when phone access is on", func(t *testing.T) {
		s, _ := newTestService(t, true)
		fake := useFakeDiscovery(t, s)
		startService(t, s)
		if live, _, _, _, _, _ := fake.snapshot(); live != 1 {
			t.Fatalf("no advertisement with the default settings: live=%d", live)
		}
		if !s.Discoverable() || !s.discovery.Advertising() {
			t.Fatalf("discoverable=%v advertising=%v", s.Discoverable(), s.discovery.Advertising())
		}
	})

	t.Run("no advert while phone access is off in settings", func(t *testing.T) {
		// 设置里 allowPhone=false 但 discoverable 开：进程起来仍然不广告
		s, _ := newTestService(t, false)
		fake := useFakeDiscovery(t, s)
		startService(t, s)
		if live, total, _, _, _, _ := fake.snapshot(); live != 0 || total != 0 {
			t.Fatalf("advertising: live=%d total=%d", live, total)
		}
	})
}

// TestDiscoveryStopWithdraws：(c) 停服务撤回广告，之后不再发。
func TestDiscoveryStopWithdraws(t *testing.T) {
	s, _ := newTestService(t, true)
	fake := useFakeDiscovery(t, s)
	startService(t, s)
	if live, _, _, _, _, _ := fake.snapshot(); live != 1 {
		t.Fatalf("not advertising before stop: live=%d", live)
	}
	s.Stop()
	live, _, stopped, _, _, _ := fake.snapshot()
	if live != 0 || stopped != 1 {
		t.Fatalf("after Stop: live=%d withdrawn=%d, want 0 live and one withdrawal", live, stopped)
	}
	if s.discovery.Advertising() || s.discovery.State().Active {
		t.Fatal("discovery still reports an advertisement after Stop")
	}
	// 停了之后任何「重新算一次目标」都不该再发（Stop 也可能重复调用）
	s.refreshDiscovery()
	s.discovery.SetDiscoverable(true)
	s.refreshDiscovery()
	s.Stop()
	if live, _, _, _, _, _ := fake.snapshot(); live != 0 {
		t.Fatalf("advertisement came back after Stop: live=%d", live)
	}
}

// TestDiscoveryAdvertiseFailureIsNotFatal：广告起不来（没有局域网地址 / 组播不可用）只影响发现：
// 控制服务照常在听，配对与连接不受影响，也不留下一条「还在广告」的记录。
func TestDiscoveryAdvertiseFailureIsNotFatal(t *testing.T) {
	s, _ := newTestService(t, true)
	fake := useFakeDiscovery(t, s)
	fake.err = errors.New("no LAN address to advertise")
	startService(t, s)
	if s.Addr() == "" || s.Port() == 0 {
		t.Fatal("control service should keep listening when mdns fails")
	}
	if s.discovery.Advertising() || s.discovery.State().Active {
		t.Fatal("a failed advertisement must not be reported as active")
	}
	// 网络回来了：重试能成功
	fake.mu.Lock()
	fake.err = nil
	fake.mu.Unlock()
	s.discovery.OnNetworkChange()
	if live, _, _, _, _, _ := fake.snapshot(); live != 1 {
		t.Fatalf("retry after the network came back: live=%d", live)
	}
}

// TestDiscoveryNotACredential：(d) 广告着的时候，不带 token 的连接照样被拒：配不了的调不了，
// 乖乖调 pair.complete 也要配对密钥。看得到广告 ≠ 连得上 ≠ 配得上。
func TestDiscoveryNotACredential(t *testing.T) {
	s, _ := newTestService(t, true)
	fake := useFakeDiscovery(t, s)
	startService(t, s)
	_, _, _, name, _, text := fake.snapshot()
	if name == "" || text == nil {
		t.Fatal("not advertising: the test would prove nothing")
	}
	// 广告里没有任何东西能当配对密钥：拿 TXT 里每一项的值去配对都被拒
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial without token: status %d, want 101 (upgrade, then every method needs auth)", status)
	}
	for _, kv := range append(text, name) {
		secret := kv
		if _, v, ok := strings.Cut(kv, "="); ok {
			secret = v
		}
		raw, code := call(t, c, "adv", "pair.complete", map[string]any{"secret": secret, "name": "attacker"})
		if code != CodeUnauthorized && code != CodeForbidden {
			t.Fatalf("pair.complete with advertisement value %q = %q (result %s), want Unauthorized", secret, code, raw)
		}
	}
	// 只带子协议、不带 token 的连接：每个方法都是 UNAUTHORIZED
	c2, _ := dial(t, s, "", "")
	for _, m := range []string{"hello", "devices.list", "sessions.list", "devices.revoke"} {
		if _, code := call(t, c2, m, m, map[string]any{"id": "x"}); code != CodeUnauthorized {
			t.Fatalf("%s without token while advertising: %q, want Unauthorized", m, code)
		}
	}
	// 不存在的 token 照样 401
	if _, status := dial(t, s, DeviceTokenPrefix+strings.Repeat("ab", 32), ""); status != http.StatusUnauthorized {
		t.Fatalf("unknown token while advertising: status %d, want 401", status)
	}
	// 广告本身没有打开任何「配对」口子：配对仍然要真的配对密钥
	if devs := s.Devices(); len(devs) != 0 {
		t.Fatalf("advertisement paired a device: %+v", devs)
	}
}

// TestDiscoverablePersistsInSettings：(e) mobileCp.discoverable 在 settings.json 里：缺键 = 开，
// 关掉写显式的 false（重启后仍是关），再打开删掉这个键；别的键原样保留。
func TestDiscoverablePersistsInSettings(t *testing.T) {
	// 缺键 = 开（整个文件都没有、mobileCp 分区都没有、分区里没有这个键）
	for _, seed := range []string{"", `{}`, `{"mobileCp":{"allowPhone":true}}`} {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.json")
		if seed != "" {
			if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := NewSettingsStore(path).Load().Discoverable; !got {
			t.Fatalf("seed %q: discoverable = %v, want true (missing key = on)", seed, got)
		}
		s := New(Options{UserData: dir, SettingsFile: path, LANAddresses: func() []string { return []string{"198.51.100.23"} }})
		if !s.Discoverable() {
			t.Fatalf("seed %q: service default discoverable = false", seed)
		}
		s.Stop()
	}

	// 写 false：显式的 false 落盘，别的键保留；重启后仍是关
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"mascot":{"enabled":true},"mobileCp":{"allowPhone":true,"advertisedHost":"studio.tail1abc.ts.net"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{UserData: dir, SettingsFile: path, LANAddresses: func() []string { return []string{"198.51.100.23"} }}
	s := New(opts)
	if err := s.SetDiscoverable(false); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := objectOf(raw)["mobileCp"].(map[string]any)
	if v, has := part["discoverable"]; !has || v != false {
		t.Fatalf("settings.json mobileCp = %#v, want discoverable:false persisted explicitly", part)
	}
	if part["allowPhone"] != true || part["advertisedHost"] != "studio.tail1abc.ts.net" || objectOf(raw)["mascot"] == nil {
		t.Fatalf("other keys were not preserved: %s", raw)
	}
	s2 := New(opts)
	if s2.Discoverable() || s2.settings.Load().Discoverable {
		t.Fatal("discoverable=false was not restored")
	}
	// 状态里也带着它（设置页看图标的那个布尔）
	if st := s2.State(); st.Discoverable {
		t.Fatalf("state.discoverable = %v", st.Discoverable)
	}
	// 再打开：删掉这个键（缺键 = 开）
	if err := s2.SetDiscoverable(true); err != nil {
		t.Fatal(err)
	}
	s2.Stop()
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if part, _ := objectOf(raw)["mobileCp"].(map[string]any); func() bool { _, has := part["discoverable"]; return has }() {
		t.Fatalf("turning discovery back on should remove the key: %s", raw)
	}
	if !New(opts).Discoverable() {
		t.Fatal("discoverable after re-enabling")
	}

	// 写坏的（不是 bool）按默认：开——只有字面量 false 才关（与 Load 的「只有 true 才算开」相反，
	// 因为这里默认是开，写坏的文件不能悄悄把「被发现」关掉，也不能把它变成别的意思）
	broken := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(broken, []byte(`{"mobileCp":{"discoverable":"no"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !NewSettingsStore(broken).Load().Discoverable {
		t.Fatal("a non-bool discoverable should fall back to on")
	}
}

func TestNormalizeMDNSHostAndFakeIPFilter(t *testing.T) {
	cases := map[string]string{
		"MacBook-cookie.local":  "MacBook-cookie.local.",
		"MacBook-cookie.local.": "MacBook-cookie.local.",
		"MacBook-cookie.LOCAL":  "MacBook-cookie.local.",
		"studio":                "studio.local.",
		"  ":                    "nomi-desktop.local.",
		"local":                 "nomi-desktop.local.",
	}
	for in, want := range cases {
		if got := normalizeMDNSHost(in, DiscoveryDomain); got != want {
			t.Fatalf("normalizeMDNSHost(%q) = %q, want %q", in, got, want)
		}
	}
	if !isBenchmarkFakeIP(net.ParseIP("198.18.0.1")) || !isBenchmarkFakeIP(net.ParseIP("198.19.255.254")) {
		t.Fatal("198.18.0.0/15 should be classified as fake-ip")
	}
	if isBenchmarkFakeIP(net.ParseIP("192.168.1.2")) || isBenchmarkFakeIP(net.ParseIP("198.51.100.23")) {
		t.Fatal("real LAN or TEST-NET-2 IP should not be classified as fake-ip")
	}
}
