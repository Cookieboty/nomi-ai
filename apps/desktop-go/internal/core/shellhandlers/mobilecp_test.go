package shellhandlers

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zalando/go-keyring"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
)

// 手机控制面的设置页过程（mobileCp.*）：临时 userData + 进程内钥匙串，假局域网地址（TEST-NET-2），
// 经 Router 的会话按界面调用（surfaces 由契约声明，这里只挂 chat / settings 能调的那份判定）。

const mobileCpTestLAN = "198.51.100.23"

type mobileCpFixture struct {
	t            *testing.T
	r            *contract.Router
	svc          *mobilecp.Service
	settingsFile string
	seq          int
	sessions     map[string]*mobileCpCaller // 按界面：chat / settings / mascot……
}

// mobileCpCaller：一个「窗口」：一份会话 + 收到的帧。
//
// 帧只经 pump 一个 goroutine 从 frames 取走（call 与 readEvents 不争同一通道）：
// 应答（res / err）按 id 交给对应用调用者，事件（mobileCp.changed）留在 events 里等 readEvents。
// 事件不能丢：处理函数里同步推的事件（changed() 在 res 之前发）先于应答到达。
type mobileCpCaller struct {
	surface string
	sess    *contract.Session
	frames  chan contract.ServerFrame

	// 由 pump 一个 goroutine 独占（call / readEvents 不碰 frames）
	mu      sync.Mutex
	waiters map[string]chan contract.ServerFrame
	events  []map[string]any       // 已收到、还没被 readEvents 读走的事件（按线上 JSON）
	errs    []contract.ServerFrame // 没有应答方（id 不对）的错误帧：交给路由给主 goroutine
	// fix：手工拼的会话（TestMobileCpUnavailable）不影响生产函数，异常经 errs 交给测试
	fix *mobileCpFixture
}

// pump：这个窗口唯一的读 frames 者（在拿到 sess 之前起，不会丢帧）。
func (c *mobileCpCaller) pump() {
	c.waiters = map[string]chan contract.ServerFrame{}
	go func() {
		for fr := range c.frames {
			switch fr.T {
			case "event":
				if fr.Event != "mobileCp.changed" {
					continue
				}
				c.mu.Lock()
				c.events = append(c.events, frameJSON(c.fix.t, fr.Data))
				c.mu.Unlock()
			case "res", "err":
				c.mu.Lock()
				w := c.waiters[fr.ID]
				delete(c.waiters, fr.ID)
				if w == nil && fr.T == "err" {
					c.errs = append(c.errs, fr)
				}
				c.mu.Unlock()
				if w != nil {
					w <- fr
				}
			}
		}
	}()
}

// frameJSON：事件数据按线上 JSON 读（State 结构体到了这里要再解一遍）。
func frameJSON(t *testing.T, data any) map[string]any {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("mobileCp.changed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("mobileCp.changed: %s", b)
	}
	return m
}

func newMobileCpFixture(t *testing.T, allow bool) *mobileCpFixture {
	t.Helper()
	keyring.MockInit()
	dir := t.TempDir()
	settingsFile := filepath.Join(dir, "settings.json")
	// 开关与别的设置共用 settings.json：写回时别的键要原样保留
	seed := `{"mascot":{"enabled":true},"mobileCp":{"allowPhone":false}}`
	if allow {
		seed = `{"mascot":{"enabled":true},"mobileCp":{"allowPhone":true}}`
	}
	if err := os.WriteFile(settingsFile, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &mobileCpFixture{t: t, r: contract.NewRouter(), settingsFile: settingsFile, sessions: map[string]*mobileCpCaller{}}
	f.svc = mobilecp.New(mobilecp.Options{
		UserData:     dir,
		SettingsFile: settingsFile,
		LANAddresses: func() []string { return []string{mobileCpTestLAN} },
	})
	InstallMobileCp(f.r, func() *mobilecp.Service { return f.svc })
	// Router 默认把 call 当 query（不发 res 帧）；按契约的 kind 声明，与生产过程表一致
	for name := range f.r.Registered() {
		f.r.Declare(name, "query", false)
	}
	for _, name := range []string{"mobileCp.setAllowPhone", "mobileCp.setAdvertisedHost", "mobileCp.setDiscoverable", "mobileCp.setRelay", "mobileCp.setPush", "mobileCp.testPush",
		"mobileCp.pairingLink", "mobileCp.cancelPairing", "mobileCp.shortCode", "mobileCp.cancelShortCode",
		"mobileCp.confirmPair", "mobileCp.rejectPair", "mobileCp.revokeDevice"} {
		f.r.Declare(name, "mutation", false)
	}
	// 契约里声明给 chat / settings；这里按契约的同一份清单限定（不必加载整份契约与生成代码）。
	// Restrict 传的是同一个切片：表里每一项各有一份，限定一个过程不会把别名带进别的过程。
	for name := range f.r.Registered() {
		f.r.Restrict(name, []string{"chat", "settings"})
	}
	t.Cleanup(f.svc.Stop)
	if err := f.svc.Start(); err != nil {
		t.Fatal(err)
	}
	f.caller("chat")
	return f
}

// chat：默认的对话窗口（第一个 caller("chat")）
func (f *mobileCpFixture) chat() *mobileCpCaller { return f.sessions["chat"] }

func (f *mobileCpFixture) caller(surface string) *mobileCpCaller {
	c := &mobileCpCaller{surface: surface, frames: make(chan contract.ServerFrame, 64)}
	if f.sessions == nil {
		f.sessions = map[string]*mobileCpCaller{}
	}
	f.sessions[surface] = c
	c.fix = f
	c.pump()
	c.sess = f.r.NewSession(context.Background(), contract.Caller{Surface: surface},
		func(fr contract.ServerFrame) { c.frames <- fr })
	f.t.Cleanup(c.sess.Close)
	return c
}

// call：走会话的请求路径（surfaces / 类型都按 Router 的判定），等这一条的应答。
func (f *mobileCpFixture) call(c *mobileCpCaller, name string, input any) (any, string) {
	f.t.Helper()
	f.seq++
	id := strconv.Itoa(f.seq)
	raw, err := json.Marshal(input)
	if err != nil {
		f.t.Fatal(err)
	}
	// 先登记这一条的应答通道再发：同步推的事件帧由 pump 收进 events，不在这里丢
	reply := make(chan contract.ServerFrame, 1)
	c.mu.Lock()
	c.waiters[id] = reply
	c.mu.Unlock()
	req, _ := json.Marshal(contract.ClientFrame{T: "req", ID: id, Kind: "call", Name: name, Input: raw})
	c.sess.Handle(req)
	select {
	case fr := <-reply:
		if fr.T == "err" || fr.Error != nil {
			if fr.Error == nil {
				return nil, "?" // 不会发生：err 帧都带 Error
			}
			return nil, fr.Error.Code
		}
		// 没有这一条应答的帧（手工拼的会话）：异常被路由成新 id 的错误帧交给主 goroutine（见 routes）
		c.mu.Lock()
		others := append([]contract.ServerFrame(nil), c.errs...)
		c.errs = nil
		c.mu.Unlock()
		if len(others) > 0 {
			f.t.Fatalf("%s: frame without a waiter: %s %s", name, others[0].T, others[0].Error)
		}
		return fr.Output, ""
	case <-time.After(10 * time.Second):
		f.t.Fatalf("timeout calling %s", name)
		return nil, ""
	}
}

func (f *mobileCpFixture) ok(c *mobileCpCaller, name string, input any) map[string]any {
	f.t.Helper()
	out, code := f.call(c, name, input)
	if code != "" {
		f.t.Fatalf("%s: %s", name, code)
	}
	// Router 把处理函数的返回值原样交给会话，到了这里可能还是结构体：按视图收到的同一份 JSON 比
	b, err := json.Marshal(out)
	if err != nil {
		f.t.Fatalf("%s: marshal output: %v", name, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		f.t.Fatalf("%s: output is not an object: %s", name, b)
	}
	return m
}

// mobileCpChangedWait：readEvents 等够事件的上限（正常是处理函数同步推完、pump 收进来就到了）。
const mobileCpChangedWait = 5 * time.Second

// readEvents：取这个窗口还没读过的事件（读走即清空，下一次只看这之后的新事件）。
// n > 0：等到至少 n 条新事件，不够则失败；n = 0：已经把收到的交出去就返回，不等。
//
// 要 n 条时等到「call 的应答已交付（没有在等的请求）且至少 n 条」：处理函数同步推的事件先于
// 应答发出，而 pump 与 call 并发；应答到了 pump 也可能还没读完事件帧，等它交付后再判。
func (f *mobileCpFixture) readEvents(c *mobileCpCaller, n int) []map[string]any {
	f.t.Helper()
	if n < 0 {
		f.t.Fatalf("readEvents(%d)", n)
	}
	deadline := time.Now().Add(mobileCpChangedWait)
	var out []map[string]any
	for {
		c.mu.Lock()
		out = append(out, c.events...)
		c.events = nil
		settled := len(c.waiters) == 0
		c.mu.Unlock()
		if n == 0 || (settled && len(out) >= n) {
			return out
		}
		if !time.Now().Before(deadline) {
			f.t.Fatalf("mobileCp.changed on %s: got %d event(s) in %s, want at least %d: %#v",
				c.surface, len(out), mobileCpChangedWait, n, out)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// wire：宿主的那条线（main.go 里 phoneCtl.OnChanged → router.EmitTo，按契约的 eventSurfaces 只推给
// chat / settings）。与 main.go 一样在处理函数里同步推（mobilecp.Service.OnChanged），不另起 goroutine。
// 返回「读事件」的函数（见 readEvents）；先订阅再触发。
func (f *mobileCpFixture) wire(sess string) func(n int) []map[string]any {
	f.svc.OnChanged(func() {
		for _, surface := range []string{"chat", "settings"} {
			f.r.EmitTo("mobileCp.changed", mobileCpStateJSON(f.t, f.svc), surface)
		}
	})
	c := f.chat()
	if sess != "" {
		c = f.sessions[sess]
	}
	c.sess.Handle([]byte(`{"t":"sub","event":"mobileCp.changed"}`))
	return func(n int) []map[string]any { return f.readEvents(c, n) }
}

func mobileCpEventsHaveDevice(events []map[string]any) bool {
	for _, ev := range events {
		if devs, _ := ev["devices"].([]any); len(devs) > 0 {
			return true
		}
	}
	return false
}

func mobileCpEventsHaveLastSeen(events []map[string]any) bool {
	for _, ev := range events {
		devs, _ := ev["devices"].([]any)
		for _, d := range devs {
			m, _ := d.(map[string]any)
			if m == nil {
				continue
			}
			if v, ok := m["lastSeenAt"].(float64); ok && v > 0 {
				return true
			}
		}
	}
	return false
}

// mobileCpStateJSON：线上 JSON（Router 与 WebSocket 都经 EncodeWire 把结构体编码再发）
func mobileCpStateJSON(t *testing.T, svc *mobilecp.Service) any {
	t.Helper()
	b, err := json.Marshal(svc.State())
	if err != nil {
		t.Fatal(err)
	}
	return json.RawMessage(b)
}

func pairingURLOf(t *testing.T, out map[string]any) string {
	t.Helper()
	u, _ := out["url"].(string)
	if !strings.HasPrefix(u, "nomi-phone://pair#") {
		t.Fatalf("url = %q, want a nomi-phone://pair# link", u)
	}
	return u
}

// phoneDial：像手机一样连控制服务：wss:// + 按配对载荷里的 tls.spkiSha256 固定公钥（PinnedTLSConfig）。
// 控制服务只在 TLS 上说话，拨号必须带回环上的地址（证书覆盖 127.0.0.1）。
func phoneDial(ctx context.Context, svc *mobilecp.Service, protos ...string) (*websocket.Conn, *http.Response, error) {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(svc.Port()))
	return websocket.Dial(ctx, "wss://"+addr+"/", &websocket.DialOptions{
		Subprotocols: protos,
		HTTPClient:   &http.Client{Transport: &http.Transport{TLSClientConfig: mobilecp.PinnedTLSConfig(svc.TLSPin())}},
	})
}

// pairPhone：按手机协议真配一台手机（链接里的密钥 + 电脑局域网地址），返回设备 id 与设备 token。
func pairPhone(t *testing.T, svc *mobilecp.Service, url string) (string, string) {
	t.Helper()
	payload := strings.TrimPrefix(url, "nomi-phone://pair#")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	var p mobilecp.PairPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Host != mobileCpTestLAN || p.Port != svc.Port() {
		t.Fatalf("pair payload host:port = %s:%d, want %s:%d", p.Host, p.Port, mobileCpTestLAN, svc.Port())
	}
	// 手机固定的公钥就是服务当前的公钥（第一次连上之前就知道该信谁）；控制服务只说 TLS。
	if p.TLS == nil || p.TLS.SPKISHA256 != svc.TLSPin() || svc.TLSPin() == "" {
		t.Fatalf("pair payload tls = %+v, want spkiSha256 %q", p.TLS, svc.TLSPin())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// 链接里广告的是电脑的局域网地址（TEST-NET-2，本机没有这个接口）：像本进程里的手机一样
	// 连回环上的同一个端口（开关打开时进程听在 0.0.0.0）
	c, _, err := phoneDial(ctx, svc, mobilecp.Protocol)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	req, _ := json.Marshal(map[string]any{"v": 1, "id": "pair-1", "method": "pair.complete",
		"params": map[string]any{"secret": p.Secret, "name": "Pixel"}})
	if err := c.Write(ctx, websocket.MessageText, req); err != nil {
		t.Fatal(err)
	}
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Result mobilecp.PairResult `json:"result"`
		Error  json.RawMessage     `json:"error"`
	}
	if err := json.Unmarshal(data, &frame); err != nil || frame.Result.Device.ID == "" || frame.Result.Token == "" {
		t.Fatalf("pair reply: %s", data)
	}
	return frame.Result.Device.ID, frame.Result.Token
}

// authConn：用设备 token 连上（撤销后这条连接必须被断开、再连必须 401）。
func authConn(t *testing.T, svc *mobilecp.Service, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := phoneDial(ctx, svc, mobilecp.Protocol, "mobilecp-token."+token)
	if err != nil {
		t.Fatalf("device token should authenticate: %v", err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

type shortOfferReply struct {
	raw  json.RawMessage
	code string
	err  error
}

func startShortOffer(t *testing.T, c *websocket.Conn, id, code, name string) <-chan shortOfferReply {
	t.Helper()
	ch := make(chan shortOfferReply, 1)
	req, _ := json.Marshal(map[string]any{"v": 1, "id": id, "method": "pair.offer",
		"params": map[string]any{"code": code, "name": name}})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	go func() {
		defer cancel()
		if err := c.Write(ctx, websocket.MessageText, req); err != nil {
			ch <- shortOfferReply{err: err}
			return
		}
		_, data, err := c.Read(ctx)
		if err != nil {
			ch <- shortOfferReply{err: err}
			return
		}
		var frame struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			ch <- shortOfferReply{err: err}
			return
		}
		if frame.Error != nil {
			ch <- shortOfferReply{code: frame.Error.Code}
			return
		}
		ch <- shortOfferReply{raw: frame.Result}
	}()
	return ch
}

func TestMobileCpDefaultOff(t *testing.T) {
	f := newMobileCpFixture(t, false)
	st := f.ok(f.chat(), "mobileCp.state", nil)
	if st["enabled"] != false {
		t.Fatalf("state.enabled = %v, want false by default", st["enabled"])
	}
	if st["pairingOpen"] != false {
		t.Fatalf("pairingOpen = %v", st["pairingOpen"])
	}
	if devs, ok := st["devices"].([]any); !ok || len(devs) != 0 {
		t.Fatalf("devices = %#v", st["devices"])
	}
	if u, _ := st["address"].(string); !strings.HasPrefix(u, "127.0.0.1:") {
		t.Fatalf("address = %q, want loopback while off", u)
	}
	if lans, ok := st["lanAddresses"].([]any); !ok || len(lans) != 0 {
		t.Fatalf("lanAddresses while off = %#v, want empty JSON array []", st["lanAddresses"])
	}
	// 关着：配对链接 FORBIDDEN
	if _, code := f.call(f.chat(), "mobileCp.pairingLink", nil); code != "FORBIDDEN" {
		t.Fatalf("pairingLink while off: %q, want FORBIDDEN", code)
	}
}

func TestMobileCpSetAllowPhone(t *testing.T) {
	f := newMobileCpFixture(t, false)
	events := f.wire("chat")

	on := f.ok(f.chat(), "mobileCp.setAllowPhone", map[string]any{"allow": true})
	if on["enabled"] != true {
		t.Fatalf("setAllowPhone(true).enabled = %v", on["enabled"])
	}
	if lans, _ := on["lanAddresses"].([]any); len(lans) != 1 || lans[0] != mobileCpTestLAN {
		t.Fatalf("lanAddresses = %#v", on["lanAddresses"])
	}
	got := events(1)
	if len(got) == 0 || got[len(got)-1]["enabled"] != true {
		t.Fatalf("mobileCp.changed after on: %#v", got)
	}

	off := f.ok(f.chat(), "mobileCp.setAllowPhone", map[string]any{"allow": false})
	if off["enabled"] != false {
		t.Fatalf("setAllowPhone(false).enabled = %v", off["enabled"])
	}
	// 每一步各自一条新事件（上一条已在上面读过）
	got = events(1)
	if len(got) == 0 || got[len(got)-1]["enabled"] != false {
		t.Fatalf("mobileCp.changed after off: %#v", got)
	}
	if _, code := f.call(f.chat(), "mobileCp.pairingLink", nil); code != "FORBIDDEN" {
		t.Fatalf("pairingLink after off: %q, want FORBIDDEN", code)
	}
	// 开关写进 settings.json（重启后仍生效），别的键保留
	// settings.json 里是关（重启后仍关着），文件里别的键原样保留
	raw, err := os.ReadFile(f.settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Mascot   map[string]any `json:"mascot"`
		MobileCp struct {
			AllowPhone *bool `json:"allowPhone"`
		} `json:"mobileCp"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("settings.json: %v\n%s", err, raw)
	}
	if settings.MobileCp.AllowPhone == nil || *settings.MobileCp.AllowPhone {
		t.Fatalf("settings.json mobileCp.allowPhone = %v, want false", settings.MobileCp.AllowPhone)
	}
	if settings.Mascot["enabled"] != true {
		t.Fatalf("settings.json lost other keys: %s", raw)
	}
	if f.svc.Enabled() {
		t.Fatal("service still enabled")
	}
	if _, code := f.call(f.chat(), "mobileCp.setAllowPhone", map[string]any{}); code != "BAD_INPUT" {
		t.Fatalf("missing allow: %q, want BAD_INPUT", code)
	}
}

func TestMobileCpPairingLinkWhenOn(t *testing.T) {
	f := newMobileCpFixture(t, true)
	events := f.wire("chat")
	st := f.ok(f.chat(), "mobileCp.state", nil)
	if st["enabled"] != true {
		t.Fatalf("state.enabled = %v, want true (settings.json)", st["enabled"])
	}

	out := f.ok(f.chat(), "mobileCp.pairingLink", nil)
	url := pairingURLOf(t, out)
	// 配对打开 = 一次 changed（开链接时同步推的）：紧跟着这一次调用读，别让后面的调用掺进来
	open := events(1)
	if len(open) != 1 || open[0]["pairingOpen"] != true {
		t.Fatalf("mobileCp.changed after pairingLink = %#v, want one pairingOpen:true", open)
	}
	for _, ev := range open {
		b, _ := json.Marshal(ev)
		if strings.Contains(string(b), "nomi-phone://") || strings.Contains(string(b), "secret") {
			t.Fatalf("mobileCp.changed leaks the pairing link: %s", b)
		}
	}
	if ttl, _ := out["expiresIn"].(float64); ttl <= 0 || ttl > 600 {
		t.Fatalf("expiresIn = %v", out["expiresIn"])
	}
	qr, _ := out["qrDataUrl"].(string)
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(qr, prefix) {
		t.Fatalf("qrDataUrl = %.40q…", qr)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(qr, prefix))
	if err != nil {
		t.Fatalf("qrDataUrl is not base64: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("qrDataUrl is not a PNG")
	}
	if img, err := png.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() < 200 {
		t.Fatalf("qr image: %v", err)
	}

	// 状态里也没有链接、没有密钥
	state := f.ok(f.chat(), "mobileCp.state", nil)
	if b, _ := json.Marshal(state); strings.Contains(string(b), "nomi-phone://") || strings.Contains(string(b), "pair#") {
		t.Fatalf("state leaks the pairing link: %s", b)
	}

	// 配一台手机：设备列表出现它；它的 token 能用（撤销后另见 TestMobileCpRevokeDevice）
	devID, token := pairPhone(t, f.svc, url)
	_ = authConn(t, f.svc, token)
	devs, _ := f.ok(f.chat(), "mobileCp.state", nil)["devices"].([]any)
	if len(devs) != 1 {
		t.Fatalf("devices = %#v, want one", devs)
	}
	dev, _ := devs[0].(map[string]any)
	if dev["id"] != devID || dev["name"] != "Pixel" {
		t.Fatalf("device = %#v", dev)
	}
	if _, ok := dev["token"]; ok {
		t.Fatal("state exposes device token")
	}
}

func TestMobileCpCancelPairing(t *testing.T) {
	f := newMobileCpFixture(t, true)
	events := f.wire("chat")
	_ = f.ok(f.chat(), "mobileCp.pairingLink", nil)
	if !f.svc.State().PairingOpen {
		t.Fatal("pairing should be open")
	}
	// 开链接推一次（开着）：紧跟这一次调用读，再取消
	if got := events(1); len(got) != 1 || got[0]["pairingOpen"] != true {
		t.Fatalf("mobileCp.changed after pairingLink = %#v, want one pairingOpen:true", got)
	}
	st := f.ok(f.chat(), "mobileCp.cancelPairing", nil)
	if st["pairingOpen"] != false {
		t.Fatalf("cancelPairing: pairingOpen = %v", st["pairingOpen"])
	}
	// 取消再推一次（关了）
	if got := events(1); len(got) != 1 || got[0]["pairingOpen"] != false {
		t.Fatalf("mobileCp.changed after cancel = %#v, want one pairingOpen:false", got)
	}
}

func TestMobileCpShortCodeConfirm(t *testing.T) {
	f := newMobileCpFixture(t, true)
	events := f.wire("chat")
	out := f.ok(f.chat(), "mobileCp.shortCode", nil)
	code, _ := out["code"].(string)
	if _, ok := mobilecp.NormalizeShortCode(code); !ok {
		t.Fatalf("shortCode.code = %q", code)
	}
	if !strings.Contains(code, "-") {
		t.Fatalf("short code should be formatted for the settings page: %q", code)
	}
	if ttl, _ := out["expiresIn"].(float64); ttl <= 0 || ttl > 600 {
		t.Fatalf("expiresIn = %v", out["expiresIn"])
	}
	open := events(1)
	if len(open) != 1 || open[0]["shortCodeOpen"] != true {
		t.Fatalf("mobileCp.changed after shortCode = %#v, want shortCodeOpen:true", open)
	}
	for _, ev := range append(open, f.ok(f.chat(), "mobileCp.state", nil)) {
		b, _ := json.Marshal(ev)
		canon, _ := mobilecp.NormalizeShortCode(code)
		if strings.Contains(string(b), code) || strings.Contains(string(b), canon) {
			t.Fatalf("state/event leaks the short code: %s", b)
		}
	}

	// 手机提交短码后，令牌还不能发；电脑 confirmPair 之后才发
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := phoneDial(ctx, f.svc, mobilecp.Protocol)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	replies := startShortOffer(t, c, "o", code, "Pixel 9")
	var pending map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := f.ok(f.chat(), "mobileCp.state", nil)
		if p, ok := st["pendingPair"].(map[string]any); ok && p["id"] != nil {
			pending = p
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending == nil {
		t.Fatal("pendingPair missing after pair.offer")
	}
	if pending["name"] != "Pixel 9" {
		t.Fatalf("pending name = %#v", pending["name"])
	}
	select {
	case r := <-replies:
		t.Fatalf("pair.offer returned before confirm: %+v", r)
	case <-time.After(150 * time.Millisecond):
	}
	devs, _ := f.ok(f.chat(), "mobileCp.state", nil)["devices"].([]any)
	if len(devs) != 0 {
		t.Fatalf("token issued before confirm: %#v", devs)
	}
	st := f.ok(f.chat(), "mobileCp.confirmPair", map[string]any{"id": pending["id"]})
	if st["shortCodeOpen"] != false || st["pendingPair"] != nil {
		t.Fatalf("after confirm: shortCodeOpen=%v pending=%v", st["shortCodeOpen"], st["pendingPair"])
	}
	devs, _ = st["devices"].([]any)
	if len(devs) != 1 {
		t.Fatalf("devices after confirm = %#v", devs)
	}
	r := <-replies
	if r.err != nil || r.code != "" {
		t.Fatalf("pair.offer after confirm: code=%s err=%v", r.code, r.err)
	}
	var result struct {
		Token  string `json:"token"`
		Device struct {
			Name string `json:"name"`
		} `json:"device"`
	}
	if err := json.Unmarshal(r.raw, &result); err != nil || result.Token == "" || result.Device.Name != "Pixel 9" {
		t.Fatalf("pair.offer result %s err=%v", r.raw, err)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), result.Token) {
		t.Fatalf("state leaks the device token: %s", b)
	}
}

func TestMobileCpShortCodeWhenOff(t *testing.T) {
	f := newMobileCpFixture(t, false)
	if _, code := f.call(f.chat(), "mobileCp.shortCode", nil); code != "FORBIDDEN" {
		t.Fatalf("shortCode while off: %q, want FORBIDDEN", code)
	}
}

func TestMobileCpRevokeDevice(t *testing.T) {
	f := newMobileCpFixture(t, true)
	events := f.wire("chat")
	url := pairingURLOf(t, f.ok(f.chat(), "mobileCp.pairingLink", nil))
	id, token := pairPhone(t, f.svc, url)
	c := authConn(t, f.svc, token)
	// 配对那一次推的事件（PairingOpen 仍是 true）先读掉；设备连上（握手 / lastSeenAt）也会再推一次。
	// 必须等 lastSeenAt 到齐：配对本身就会把设备写入名单，只看「有设备」会把连上那一次漏到撤销之后。
	paired := events(1)
	if len(paired) == 0 || paired[0]["pairingOpen"] != true {
		t.Fatalf("mobileCp.changed after pair = %#v, want pairingOpen:true first", paired)
	}
	hasSeen := mobileCpEventsHaveLastSeen(paired)
	deadline := time.Now().Add(mobileCpChangedWait)
	for !hasSeen && time.Now().Before(deadline) {
		more := events(0)
		if mobileCpEventsHaveLastSeen(more) {
			hasSeen = true
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !hasSeen {
		t.Fatalf("mobileCp.changed after pair never set lastSeenAt")
	}

	if _, code := f.call(f.chat(), "mobileCp.revokeDevice", map[string]any{"id": "nope"}); code != "NOT_FOUND" {
		t.Fatalf("revoke unknown: %q, want NOT_FOUND", code)
	}
	if _, code := f.call(f.chat(), "mobileCp.revokeDevice", map[string]any{"id": ""}); code != "BAD_INPUT" {
		t.Fatalf("revoke empty id: %q, want BAD_INPUT", code)
	}
	// 连上那一次可能在上面的失败调用期间才到达 pump；撤销前再读空，后面只看撤销那一次。
	events(0)
	st := f.ok(f.chat(), "mobileCp.revokeDevice", map[string]any{"id": id})
	if devs, _ := st["devices"].([]any); len(devs) != 0 {
		t.Fatalf("devices after revoke = %#v", devs)
	}
	got := events(1) // 撤销推一次（配对那一次已在上面读过）
	if len(got) != 1 {
		t.Fatalf("revoke should emit exactly one mobileCp.changed, got %#v", got)
	}
	if devs, _ := got[0]["devices"].([]any); len(devs) != 0 {
		t.Fatalf("mobileCp.changed after revoke devices = %#v", got[0]["devices"])
	}
	// 撤销后：这条手机连接被断开，再用同一个 token 连一律 401
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("revoked device connection should be closed")
	}
	_, _, err := phoneDial(ctx, f.svc, mobilecp.Protocol, "mobilecp-token."+token)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("revoked token dial: %v, want 401", err)
	}
}

// TestMobileCpRevokeDeviceWhileAnotherPhoneIsConnected：电脑撤销 A 时 B 正连着也用着：A 被撤、被断开，
// B 照常在线，只能看列表、只能撤自己（撤 A 回 FORBIDDEN），不能借手机协议撤别人。
func TestMobileCpRevokeDeviceWhileAnotherPhoneIsConnected(t *testing.T) {
	f := newMobileCpFixture(t, true)
	aID, aToken := pairPhone(t, f.svc, pairingURLOf(t, f.ok(f.chat(), "mobileCp.pairingLink", nil)))
	bID, bToken := pairPhone(t, f.svc, pairingURLOf(t, f.ok(f.chat(), "mobileCp.pairingLink", nil)))
	connA := authConn(t, f.svc, aToken)
	connB := authConn(t, f.svc, bToken)
	for _, c := range []*websocket.Conn{connA, connB} {
		if res := phoneCall(t, c, "hello", nil); res.Code != "" {
			t.Fatalf("hello: %s", res.Code)
		}
	}

	// B 撤 A：手机协议回 FORBIDDEN，A 不受影响
	if res := phoneCall(t, connB, "devices.revoke", map[string]any{"id": aID}); res.Code != mobilecp.CodeForbidden {
		t.Fatalf("phone revoking another device: %q, want FORBIDDEN", res.Code)
	}
	if res := phoneCall(t, connA, "hello", nil); res.Code != "" {
		t.Fatalf("A must stay connected: %s", res.Code)
	}

	// 电脑是权威：A 被撤、连接被断开、token 401；B 不受影响
	st := f.ok(f.chat(), "mobileCp.revokeDevice", map[string]any{"id": aID})
	devs, _ := st["devices"].([]any)
	if len(devs) != 1 {
		t.Fatalf("devices after revoke = %#v, want only B", devs)
	}
	if got, _ := devs[0].(map[string]any)["id"].(string); got != bID {
		t.Fatalf("remaining device = %q, want B (%q)", got, bID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := connA.Read(ctx); err == nil {
		t.Fatal("revoked device connection should be closed")
	}
	if _, _, err := phoneDial(ctx, f.svc, mobilecp.Protocol, "mobilecp-token."+aToken); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("revoked token dial: %v, want 401", err)
	}
	if res := phoneCall(t, connB, "devices.list", nil); res.Code != "" || len(res.Devices) != 1 || res.Devices[0].ID != bID {
		t.Fatalf("B after the desktop revoked A: code %q devices %+v", res.Code, res.Devices)
	}

	// B 撤自己：成功，之后的 token 401
	if res := phoneCall(t, connB, "devices.revoke", map[string]any{"id": bID}); res.Code != "" {
		t.Fatalf("self revoke: %s", res.Code)
	}
	if _, _, err := phoneDial(ctx, f.svc, mobilecp.Protocol, "mobilecp-token."+bToken); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("self-revoked token dial: %v, want 401", err)
	}
}

// phoneReply：手机协议一帧的应答（只取这里需要的：错误码、撤销结果、设备列表）。
type phoneReply struct {
	Code    string
	Revoked bool
	Devices []mobilecp.Device
}

// phoneCall：按 mobilecp.v1 发一帧并读一帧应答。
func phoneCall(t *testing.T, c *websocket.Conn, method string, params any) phoneReply {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	frame := map[string]any{"v": 1, "id": method + "-" + strconv.FormatInt(time.Now().UnixNano(), 10), "method": method}
	if params != nil {
		frame["params"] = params
	}
	b, _ := json.Marshal(frame)
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("%s write: %v", method, err)
	}
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("%s read: %v", method, err)
	}
	var f struct {
		Result struct {
			Revoked bool              `json:"revoked"`
			Devices []mobilecp.Device `json:"devices"`
		} `json:"result"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("%s bad frame %s: %v", method, data, err)
	}
	r := phoneReply{Revoked: f.Result.Revoked, Devices: f.Result.Devices}
	if f.Error != nil {
		r.Code = f.Error.Code
	}
	return r
}

func TestMobileCpUnavailable(t *testing.T) {
	r := contract.NewRouter()
	InstallMobileCp(r, func() *mobilecp.Service { return nil })
	f := &mobileCpFixture{t: t, r: r}
	c := &mobileCpCaller{surface: "chat", frames: make(chan contract.ServerFrame, 16), fix: f}
	c.pump()
	c.sess = r.NewSession(context.Background(), contract.Caller{Surface: "chat"},
		func(fr contract.ServerFrame) { c.frames <- fr })
	defer c.sess.Close()
	// 先限定 surface，否则（nil 服务之外）调用在表面检查后才会摸到服务：这里只验「没有服务 = UNAVAILABLE」
	for name := range r.Registered() {
		r.Restrict(name, []string{"chat", "settings"})
	}
	for _, name := range []string{"mobileCp.state", "mobileCp.setAllowPhone", "mobileCp.setAdvertisedHost",
		"mobileCp.setDiscoverable", "mobileCp.setRelay", "mobileCp.setPush", "mobileCp.testPush", "mobileCp.pairingLink", "mobileCp.cancelPairing",
		"mobileCp.shortCode", "mobileCp.cancelShortCode", "mobileCp.confirmPair", "mobileCp.rejectPair", "mobileCp.revokeDevice"} {
		if _, code := f.call(c, name, map[string]any{"allow": true, "id": "x", "host": "x.example", "on": true, "enabled": false, "url": ""}); code != "UNAVAILABLE" {
			t.Fatalf("%s with nil service: %q, want UNAVAILABLE", name, code)
		}
	}
}

func TestMobileCpSurfaces(t *testing.T) {
	f := newMobileCpFixture(t, false)
	mascot := f.caller("mascot")
	if _, code := f.call(mascot, "mobileCp.state", nil); code != "FORBIDDEN" {
		t.Fatalf("mascot: %q, want FORBIDDEN", code)
	}
	settings := f.caller("settings")
	if st := f.ok(settings, "mobileCp.state", nil); st["enabled"] != false {
		t.Fatalf("settings state = %#v", st)
	}
}

// ---- 用户自己搭的通道：配对链接对外公布的地址（docs/features/mobile-control-reachability.md）----

// pairingPayload：配对链接分片里的 JSON（手机扫到的就是它）
func pairingPayload(t *testing.T, url string) mobilecp.PairPayload {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(url, "nomi-phone://pair#"))
	if err != nil {
		t.Fatal(err)
	}
	var p mobilecp.PairPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// mobileCpSettingMobileCp：settings.json 里 mobileCp 分区（按线上 JSON 读）
func mobileCpSetting(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]any
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatalf("settings.json: %v\n%s", err, raw)
	}
	part, _ := all["mobileCp"].(map[string]any)
	return part
}

func TestMobileCpAdvertisedHost(t *testing.T) {
	f := newMobileCpFixture(t, true)
	events := f.wire("chat")
	st := f.ok(f.chat(), "mobileCp.state", nil)
	if st["advertisedHost"] != "" || st["pairingHost"] != mobileCpTestLAN || st["pairingReachability"] != "lan" {
		t.Fatalf("default state = %#v, want the LAN address with no advertised host", st)
	}
	// 空：配对链接照旧广告局域网 IPv4
	p := pairingPayload(t, pairingURLOf(t, f.ok(f.chat(), "mobileCp.pairingLink", nil)))
	if p.Host != mobileCpTestLAN {
		t.Fatalf("default pairing host = %q, want %q", p.Host, mobileCpTestLAN)
	}

	// 设一个 Tailscale 的 MagicDNS 名：之后的配对链接改用它，TLS 固定值不变（重签用同一把密钥）
	pinBefore := f.svc.TLSPin()
	on := f.ok(f.chat(), "mobileCp.setAdvertisedHost", map[string]any{"host": " Studio.Tail1abc.Ts.Net "})
	if on["advertisedHost"] != "studio.tail1abc.ts.net" || on["pairingHost"] != "studio.tail1abc.ts.net" ||
		on["pairingReachability"] != "tunnel" {
		t.Fatalf("state after setAdvertisedHost = %#v", on)
	}
	if f.svc.TLSPin() != pinBefore {
		t.Fatalf("tls pin changed across the advertised host: %s -> %s", pinBefore, f.svc.TLSPin())
	}
	if _, has := on["certUrl"]; has {
		t.Fatalf("state still offers a certificate download for browsers: %#v", on)
	}
	p = pairingPayload(t, pairingURLOf(t, f.ok(f.chat(), "mobileCp.pairingLink", nil)))
	if p.Host != "studio.tail1abc.ts.net" || p.Port != f.svc.Port() || p.TLS == nil || p.TLS.SPKISHA256 != pinBefore {
		t.Fatalf("pairing payload %+v, want host studio.tail1abc.ts.net and the same pin", p)
	}
	got := events(1)
	if len(got) == 0 || got[len(got)-1]["advertisedHost"] != "studio.tail1abc.ts.net" {
		t.Fatalf("mobileCp.changed after setAdvertisedHost = %#v", got)
	}
	// 写进 settings.json（重启后仍生效），别的键保留
	if part := mobileCpSetting(t, f.settingsFile); part["advertisedHost"] != "studio.tail1abc.ts.net" || part["allowPhone"] != true {
		t.Fatalf("settings.json mobileCp = %#v", part)
	}
	// 重启（新建服务读同一个文件）：地址还在
	if restarted := mobilecp.New(mobilecp.Options{UserData: filepath.Dir(f.settingsFile),
		SettingsFile: f.settingsFile, LANAddresses: func() []string { return []string{mobileCpTestLAN} }}); restarted.AdvertisedHost() != "studio.tail1abc.ts.net" {
		t.Fatalf("advertised host not restored: %q", restarted.AdvertisedHost())
	}

	// 清空 = 回到局域网 IPv4，并且把键删掉
	off := f.ok(f.chat(), "mobileCp.setAdvertisedHost", map[string]any{"host": ""})
	if off["advertisedHost"] != "" || off["pairingHost"] != mobileCpTestLAN || off["pairingReachability"] != "lan" {
		t.Fatalf("state after clearing = %#v", off)
	}
	if _, has := mobileCpSetting(t, f.settingsFile)["advertisedHost"]; has {
		t.Fatal("clearing the advertised host should remove the key")
	}
	if p := pairingPayload(t, pairingURLOf(t, f.ok(f.chat(), "mobileCp.pairingLink", nil))); p.Host != mobileCpTestLAN {
		t.Fatalf("pairing host after clearing = %q", p.Host)
	}
}

func TestMobileCpAdvertisedHostValidation(t *testing.T) {
	f := newMobileCpFixture(t, true)
	bad := []any{
		map[string]any{}, // 必须显式给 host（空字符串才是「自动」）
		map[string]any{"host": nil},
		map[string]any{"host": 7},
		map[string]any{"host": "https://studio.tail1abc.ts.net"},
		map[string]any{"host": "studio.tail1abc.ts.net:47800"},
		map[string]any{"host": "studio.tail1abc.ts.net/pair"},
		map[string]any{"host": "studio.tail1abc.ts.net?x=1"},
		map[string]any{"host": "user@studio.tail1abc.ts.net"},
		map[string]any{"host": "*.tail1abc.ts.net"},
		map[string]any{"host": "0.0.0.0"},
		map[string]any{"host": "::"},
		map[string]any{"host": "bad name"},
		map[string]any{"host": "studio.tail1abc.ts.net."},
		map[string]any{"host": "1.2.3.4.5"},
		map[string]any{"host": strings.Repeat("a", 64) + ".example"},
	}
	for _, in := range bad {
		if _, code := f.call(f.chat(), "mobileCp.setAdvertisedHost", in); code != "BAD_INPUT" {
			t.Fatalf("setAdvertisedHost(%#v) = %q, want BAD_INPUT", in, code)
		}
	}
	if f.svc.AdvertisedHost() != "" {
		t.Fatalf("a rejected value was stored: %q", f.svc.AdvertisedHost())
	}
	// 省事写法也能用：IP（IPv4 / 带方括号的 IPv6）、单段主机名
	for in, want := range map[string]string{
		"100.64.0.7":     "100.64.0.7",
		"[fd7a:115c::1]": "fd7a:115c::1",
		"studio":         "studio",
	} {
		if st := f.ok(f.chat(), "mobileCp.setAdvertisedHost", map[string]any{"host": in}); st["advertisedHost"] != want {
			t.Fatalf("setAdvertisedHost(%q).advertisedHost = %v, want %q", in, st["advertisedHost"], want)
		}
	}
}

func TestMobileCpAdvertisedHostOffKeepsLoopback(t *testing.T) {
	f := newMobileCpFixture(t, false)
	f.ok(f.chat(), "mobileCp.setAdvertisedHost", map[string]any{"host": "studio.tail1abc.ts.net"})
	// 开关关着：配对地址与可达路径仍只有回环（填了地址也不会声称能从别的路连上）
	st := f.ok(f.chat(), "mobileCp.state", nil)
	if st["pairingHost"] != "127.0.0.1" || st["pairingReachability"] != "loopback" || st["advertisedHost"] != "studio.tail1abc.ts.net" {
		t.Fatalf("state while off = %#v", st)
	}
	if _, code := f.call(f.chat(), "mobileCp.pairingLink", nil); code != "FORBIDDEN" {
		t.Fatalf("pairingLink while off = %q, want FORBIDDEN", code)
	}
	// 转开：地址就生效了
	on := f.ok(f.chat(), "mobileCp.setAllowPhone", map[string]any{"allow": true})
	if on["pairingHost"] != "studio.tail1abc.ts.net" || on["pairingReachability"] != "tunnel" {
		t.Fatalf("state after switching on = %#v", on)
	}
}

// ---- 在局域网里被发现（mDNS，docs/design/mobile-control-plane.md）----

// TestMobileCpSetDiscoverable：开关经契约改 mobileCp.discoverable，状态与 mobileCp.changed 跟着变；
// 缺键 = 开，关掉写显式的 false，再打开删掉这个键（文件里不留默认值），重启后仍然生效。
func TestMobileCpSetDiscoverable(t *testing.T) {
	f := newMobileCpFixture(t, true)
	events := f.wire("chat")
	if st := f.ok(f.chat(), "mobileCp.state", nil); st["discoverable"] != true {
		t.Fatalf("default discoverable = %v, want true (missing key = on)", st["discoverable"])
	}
	// 关：状态与事件都是 false，settings.json 写显式的 false，别的键保留
	off := f.ok(f.chat(), "mobileCp.setDiscoverable", map[string]any{"on": false})
	if off["discoverable"] != false || off["enabled"] != true {
		t.Fatalf("state after setDiscoverable(false) = %#v", off)
	}
	got := events(1)
	if len(got) == 0 || got[len(got)-1]["discoverable"] != false {
		t.Fatalf("mobileCp.changed after setDiscoverable(false) = %#v", got)
	}
	part := mobileCpSetting(t, f.settingsFile)
	if v, has := part["discoverable"]; !has || v != false || part["allowPhone"] != true {
		t.Fatalf("settings.json mobileCp = %#v, want discoverable:false kept with allowPhone", part)
	}
	if f.svc.Discoverable() {
		t.Fatal("service still reports discoverable after turning it off")
	}
	// 重启：读同一个文件，关着的仍然是关着的
	restarted := mobilecp.New(mobilecp.Options{UserData: filepath.Dir(f.settingsFile),
		SettingsFile: f.settingsFile, LANAddresses: func() []string { return []string{mobileCpTestLAN} }})
	defer restarted.Stop()
	if restarted.Discoverable() {
		t.Fatal("discoverable=false was not restored")
	}
	// 再打开：删掉这个键（缺键 = 开）
	on := f.ok(f.chat(), "mobileCp.setDiscoverable", map[string]any{"on": true})
	if on["discoverable"] != true {
		t.Fatalf("state after setDiscoverable(true) = %#v", on)
	}
	if _, has := mobileCpSetting(t, f.settingsFile)["discoverable"]; has {
		t.Fatal("turning discovery back on should remove the key")
	}
	// 参数不对：BAD_INPUT，状态不变
	for _, in := range []any{map[string]any{}, map[string]any{"on": nil}, map[string]any{"on": "no"}, map[string]any{"on": 1}} {
		if _, code := f.call(f.chat(), "mobileCp.setDiscoverable", in); code != "BAD_INPUT" {
			t.Fatalf("setDiscoverable(%#v) = %q, want BAD_INPUT", in, code)
		}
	}
	if !f.svc.Discoverable() {
		t.Fatal("a rejected value changed the setting")
	}
}

func TestMobileCpDiscoverableSurfaces(t *testing.T) {
	f := newMobileCpFixture(t, true)
	if _, code := f.call(f.caller("mascot"), "mobileCp.setDiscoverable", map[string]any{"on": false}); code != "FORBIDDEN" {
		t.Fatalf("mascot setDiscoverable = %q, want FORBIDDEN", code)
	}
	if !f.svc.Discoverable() {
		t.Fatal("a forbidden call changed the setting")
	}
}

// TestMobileCpAdvertisedHostCertificate：填了主机名之后证书用同一把密钥重签，主机名进 DNS SAN，
// 公钥固定值不变（已配对的手机不用重新配对）。
func TestMobileCpAdvertisedHostCertificate(t *testing.T) {
	f := newMobileCpFixture(t, true)
	pinBefore := f.svc.TLSPin()
	certBefore := string(f.svc.CertPEM())
	f.ok(f.chat(), "mobileCp.setAdvertisedHost", map[string]any{"host": "studio.tail1abc.ts.net"})
	certAfter := string(f.svc.CertPEM())
	if certBefore == certAfter {
		t.Fatal("certificate should cover the advertised hostname now")
	}
	if f.svc.TLSPin() != pinBefore {
		t.Fatal("re-issuing for the advertised host must keep the same key")
	}
	block, _ := pem.Decode(f.svc.CertPEM())
	if block == nil {
		t.Fatal("no certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(leaf.DNSNames, "studio.tail1abc.ts.net") || !slices.Contains(leaf.DNSNames, "localhost") {
		t.Fatalf("DNS SANs = %v", leaf.DNSNames)
	}
	var ips []string
	for _, ip := range leaf.IPAddresses {
		ips = append(ips, ip.String())
	}
	if !slices.Contains(ips, "127.0.0.1") || !slices.Contains(ips, mobileCpTestLAN) {
		t.Fatalf("IP SANs = %v, want loopback and the LAN address", ips)
	}
	// 清空之后主机名不再进证书
	f.ok(f.chat(), "mobileCp.setAdvertisedHost", map[string]any{"host": ""})
	block, _ = pem.Decode(f.svc.CertPEM())
	leaf, err = x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(leaf.DNSNames, "studio.tail1abc.ts.net") || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "localhost" {
		t.Fatalf("DNS SANs after clearing = %v", leaf.DNSNames)
	}
	if f.svc.TLSPin() != pinBefore {
		t.Fatal("pin changed after clearing the advertised host")
	}
}

// ---- 可选的自托管中继（默认关，只转发密文）----

func TestMobileCpSetRelay(t *testing.T) {
	f := newMobileCpFixture(t, true)
	events := f.wire("chat")
	st := f.ok(f.chat(), "mobileCp.state", nil)
	relay, _ := st["relay"].(map[string]any)
	if relay == nil || relay["enabled"] != false || relay["url"] != "" || relay["hasAccessSecret"] != false {
		t.Fatalf("default relay = %#v, want off", st["relay"])
	}
	// 打开必须给合法的 wss://；参数缺了 / 类型不对 / 地址不合法都是 BAD_INPUT，设置不变
	for _, in := range []any{
		map[string]any{}, map[string]any{"enabled": true}, map[string]any{"url": "wss://r.example"},
		map[string]any{"enabled": "yes", "url": "wss://r.example"},
		map[string]any{"enabled": true, "url": ""},
		map[string]any{"enabled": true, "url": "https://r.example"},
		map[string]any{"enabled": true, "url": "ws://r.example"},
		map[string]any{"enabled": true, "url": "wss://r.example", "accessSecret": "has space"},
	} {
		if _, code := f.call(f.chat(), "mobileCp.setRelay", in); code != "BAD_INPUT" {
			t.Fatalf("setRelay(%#v) = %q, want BAD_INPUT", in, code)
		}
	}
	if f.svc.RelayConfig().Enabled {
		t.Fatal("a rejected setRelay turned the relay on")
	}
	secret := "op-secret"
	on := f.ok(f.chat(), "mobileCp.setRelay", map[string]any{"enabled": true, "url": "wss://Relay.Example.com/", "accessSecret": secret})
	relay, _ = on["relay"].(map[string]any)
	if relay["enabled"] != true || relay["url"] != "wss://relay.example.com" || relay["hasAccessSecret"] != true {
		t.Fatalf("relay after setRelay = %#v", on["relay"])
	}
	if got := events(1); len(got) == 0 {
		t.Fatal("no mobileCp.changed after setRelay")
	}
	raw, err := os.ReadFile(f.settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("settings.json contains the relay access secret: %s", raw)
	}
	part := mobileCpSetting(t, f.settingsFile)
	if r, _ := part["relay"].(map[string]any); r["enabled"] != true || r["url"] != "wss://relay.example.com" {
		t.Fatalf("settings.json mobileCp.relay = %#v", part["relay"])
	}
	// accessSecret 不传 = 不改；空字符串 = 删掉
	keep := f.ok(f.chat(), "mobileCp.setRelay", map[string]any{"enabled": false, "url": "wss://relay.example.com"})
	if r, _ := keep["relay"].(map[string]any); r["enabled"] != false || r["hasAccessSecret"] != true {
		t.Fatalf("relay after turning off = %#v", keep["relay"])
	}
	cleared := f.ok(f.chat(), "mobileCp.setRelay", map[string]any{"enabled": false, "url": "", "accessSecret": ""})
	if r, _ := cleared["relay"].(map[string]any); r["hasAccessSecret"] != false || r["url"] != "" {
		t.Fatalf("relay after clearing = %#v", cleared["relay"])
	}
	if _, has := mobileCpSetting(t, f.settingsFile)["relay"]; has {
		t.Fatal("relay off with no url should remove mobileCp.relay")
	}
	if _, code := f.call(f.caller("mascot"), "mobileCp.setRelay", map[string]any{"enabled": false, "url": ""}); code != "FORBIDDEN" {
		t.Fatalf("mascot setRelay = %q, want FORBIDDEN", code)
	}
}

// ---- 可选的推送提醒（默认关，只发到用户自己的 ntfy）----

func TestMobileCpSetPushAndTestPush(t *testing.T) {
	f := newMobileCpFixture(t, true)
	var bodies []string
	var mu sync.Mutex
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
	}))
	defer ntfy.Close()
	st := f.ok(f.chat(), "mobileCp.state", nil)
	if p, _ := st["push"].(map[string]any); p == nil || p["enabled"] != false || p["hasToken"] != false {
		t.Fatalf("default push = %#v", st["push"])
	}
	if _, code := f.call(f.chat(), "mobileCp.testPush", nil); code != "BAD_INPUT" {
		t.Fatalf("testPush with push off = %q, want BAD_INPUT", code)
	}
	for _, in := range []any{
		map[string]any{}, map[string]any{"enabled": true},
		map[string]any{"enabled": true, "url": ""},
		map[string]any{"enabled": true, "url": "http://ntfy.example.com/t"},
		map[string]any{"enabled": true, "url": "https://ntfy.example.com"},
		map[string]any{"enabled": true, "url": "https://ntfy.example.com/t", "token": "bad token"},
	} {
		if _, code := f.call(f.chat(), "mobileCp.setPush", in); code != "BAD_INPUT" {
			t.Fatalf("setPush(%#v) = %q, want BAD_INPUT", in, code)
		}
	}
	on := f.ok(f.chat(), "mobileCp.setPush", map[string]any{"enabled": true, "url": ntfy.URL + "/nomi", "token": "tk_secret"})
	if p, _ := on["push"].(map[string]any); p["enabled"] != true || p["hasToken"] != true || p["url"] != ntfy.URL+"/nomi" {
		t.Fatalf("push after setPush = %#v", on["push"])
	}
	raw, _ := os.ReadFile(f.settingsFile)
	if strings.Contains(string(raw), "tk_secret") {
		t.Fatalf("settings.json contains the push token: %s", raw)
	}
	sent := f.ok(f.chat(), "mobileCp.testPush", nil)
	if p, _ := sent["push"].(map[string]any); p["lastSentAt"] == float64(0) || p["lastError"] != "" {
		t.Fatalf("push after testPush = %#v", sent["push"])
	}
	mu.Lock()
	n := len(bodies)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("ntfy got %d requests, want 1", n)
	}
	if _, code := f.call(f.caller("mascot"), "mobileCp.setPush", map[string]any{"enabled": false, "url": ""}); code != "FORBIDDEN" {
		t.Fatalf("mascot setPush = %q, want FORBIDDEN", code)
	}
}

// TestMobileCpStateEmptyLanIsJSONArray：默认关闭或无有效局域网 IPv4 时，
// 经契约编解码返回的 lanAddresses 必须是 JSON 空数组 [] 而非 null（前端 Zod schema 拒收 null）。
func TestMobileCpStateEmptyLanIsJSONArray(t *testing.T) {
	fOff := newMobileCpFixture(t, false)
	stOff := fOff.ok(fOff.chat(), "mobileCp.state", nil)
	if lans, ok := stOff["lanAddresses"].([]any); !ok || len(lans) != 0 {
		t.Fatalf("off lanAddresses = %#v, want []", stOff["lanAddresses"])
	}
	if rawOff, err := json.Marshal(stOff); err != nil || !bytes.Contains(rawOff, []byte(`"lanAddresses":[]`)) {
		t.Fatalf("off json = %s (err=%v), want \"lanAddresses\":[]", rawOff, err)
	}

	keyring.MockInit()
	dir := t.TempDir()
	settingsFile := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"mobileCp":{"allowPhone":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := mobilecp.New(mobilecp.Options{
		UserData:     dir,
		SettingsFile: settingsFile,
		LANAddresses: func() []string { return nil },
	})
	t.Cleanup(svc.Stop)
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	r := contract.NewRouter()
	InstallMobileCp(r, func() *mobilecp.Service { return svc })
	r.Declare("mobileCp.state", "query", false)
	r.Restrict("mobileCp.state", []string{"chat", "settings"})
	fNilLan := &mobileCpFixture{t: t, r: r, settingsFile: settingsFile, svc: svc, sessions: map[string]*mobileCpCaller{}}
	c := fNilLan.caller("chat")
	stNil := fNilLan.ok(c, "mobileCp.state", nil)
	if lans, ok := stNil["lanAddresses"].([]any); !ok || len(lans) != 0 {
		t.Fatalf("nil-lan lanAddresses = %#v, want []", stNil["lanAddresses"])
	}
	if rawNil, err := json.Marshal(stNil); err != nil || !bytes.Contains(rawNil, []byte(`"lanAddresses":[]`)) {
		t.Fatalf("nil-lan json = %s (err=%v), want \"lanAddresses\":[]", rawNil, err)
	}
}
