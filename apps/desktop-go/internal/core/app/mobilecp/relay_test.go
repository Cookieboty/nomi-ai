package mobilecp

// relay_test.go：可选中继（切片 3）的桌面客户端。进程内的中继服务（internal/mobilecprelay）挂在
// httptest 上（ws://127.0.0.1:端口），手机关机那一侧用一个假的「手机」：按中继的规矩以 phone 角色连
// 同一个邮箱、握手、用 relayKey 加解密——电脑那一侧要做的事与真实手机完全一样。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp/relaycrypto"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/mobilecprelay"
)

// shortRelayBackoff：测试里把退避换成几十毫秒（结束前恢复默认）
func shortRelayBackoff(t *testing.T) {
	t.Helper()
	setRelayBackoff(20*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond)
	t.Cleanup(func() { setRelayBackoff(0, 0, 0) })
}

// startTestRelay：进程内的中继服务，返回 ws:// 地址与服务器
func startTestRelay(t *testing.T) (*httptest.Server, *mobilecprelay.Server) {
	t.Helper()
	srv := mobilecprelay.New(mobilecprelay.Config{})
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return hs, srv
}

func relayWSURL(hs *httptest.Server) string {
	return "ws" + strings.TrimPrefix(hs.URL, "http")
}

// relayDevice：起服务、配对一台手机、打开中继（默认关 → 这一步才连）
func relayDevice(t *testing.T, hs *httptest.Server) (*Service, PairResult) {
	t.Helper()
	s, _ := newTestService(t, true)
	startService(t, s)
	p := pair(t, s, decodeSecret(t, s))
	if err := s.SetRelay(true, relayWSURL(hs), nil); err != nil {
		t.Fatal(err)
	}
	return s, p
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---- 假手机：中继上的那次连接 ----

type fakePhone struct {
	t       *testing.T
	key     []byte
	mailbox string
	ws      *websocket.Conn
	sess    *relaycrypto.Session
	ctx     context.Context
}

// dialPhone：按中继的认证约定以 phone 角色连邮箱，发 'P' 握手帧，读 'D' 握手帧，建手机这一侧的会话
func dialPhone(t *testing.T, wsURL string, cred RelayCredential) *fakePhone {
	t.Helper()
	key, err := base64.RawURLEncoding.DecodeString(cred.Key)
	if err != nil {
		t.Fatal(err)
	}
	mailbox, auth, err := relaycrypto.Derive(key)
	if err != nil || mailbox != cred.Mailbox {
		t.Fatalf("derive: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL+mobilecprelay.PathPrefix+mailbox, &websocket.DialOptions{
		Subprotocols: []string{
			mobilecprelay.Protocol,
			"nomi-relay-role." + string(mobilecprelay.RolePhone),
			"nomi-relay-auth." + auth,
		},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		t.Fatalf("phone dial: %v", err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	ws.SetReadLimit(int64(maxRelayFrameBytes))
	ph := &fakePhone{t: t, key: key, mailbox: mailbox, ws: ws, ctx: context.Background()}

	frame, salt, err := relaycrypto.NewHandshake(relaycrypto.RolePhone)
	if err != nil {
		t.Fatal(err)
	}
	ph.write(frame)
	typ, dFrame, err := ph.read()
	if err != nil || typ != websocket.MessageBinary || !relaycrypto.IsHandshake(dFrame) {
		t.Fatalf("desktop handshake: %v (binary=%v)", err, typ == websocket.MessageBinary)
	}
	role, dSalt, err := relaycrypto.ParseHandshake(dFrame)
	if err != nil || role != relaycrypto.RoleDesktop {
		t.Fatalf("desktop handshake role = %#x, %v", role, err)
	}
	ph.sess, err = relaycrypto.NewSession(key, relaycrypto.RolePhone, dSalt, salt, mailbox)
	if err != nil {
		t.Fatal(err)
	}
	return ph
}

func (p *fakePhone) write(frame []byte) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.ws.Write(ctx, websocket.MessageBinary, frame); err != nil {
		p.t.Fatalf("phone write: %v", err)
	}
}

func (p *fakePhone) read() (websocket.MessageType, []byte, error) {
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	return p.ws.Read(ctx)
}

// req：封一条请求帧发出去
func (p *fakePhone) req(id, method string, params any) {
	p.t.Helper()
	frame := map[string]any{"v": 1, "id": id, "method": method}
	if params != nil {
		frame["params"] = params
	}
	b, _ := json.Marshal(frame)
	p.write(p.sess.Seal(b))
}

// resp：读一条响应（跳过服务端推的事件帧）
func (p *fakePhone) resp(id string) (json.RawMessage, string) {
	p.t.Helper()
	for {
		typ, frame, err := p.read()
		if err != nil {
			p.t.Fatalf("phone read (waiting for %q): %v", id, err)
		}
		if typ != websocket.MessageBinary {
			continue
		}
		plain, err := p.sess.Open(frame)
		if err != nil {
			p.t.Fatalf("open: %v", err)
		}
		var f struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code string `json:"code"`
			} `json:"error"`
			Event string `json:"event"`
		}
		if err := json.Unmarshal(plain, &f); err != nil {
			p.t.Fatalf("bad frame %s: %v", plain, err)
		}
		if f.Event != "" && f.ID == "" {
			continue
		}
		if f.ID != id {
			p.t.Fatalf("response id = %q, want %q (%s)", f.ID, id, plain)
		}
		if f.Error != nil {
			return nil, f.Error.Code
		}
		return f.Result, ""
	}
}

// call：发请求、读响应
func (p *fakePhone) call(id, method string, params any) (json.RawMessage, string) {
	p.t.Helper()
	p.req(id, method, params)
	return p.resp(id)
}

// event：等一条指定名字的事件帧（跳过其他事件；遇到响应则失败）。
func (p *fakePhone) event(name string) map[string]any {
	p.t.Helper()
	for {
		typ, frame, err := p.read()
		if err != nil {
			p.t.Fatalf("phone read (waiting for event %q): %v", name, err)
		}
		if typ != websocket.MessageBinary {
			continue
		}
		plain, err := p.sess.Open(frame)
		if err != nil {
			p.t.Fatalf("open: %v", err)
		}
		var f struct {
			ID    string         `json:"id"`
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal(plain, &f); err != nil {
			p.t.Fatalf("bad frame %s: %v", plain, err)
		}
		if f.ID != "" {
			p.t.Fatalf("got response %q while waiting for event %s (%s)", f.ID, name, plain)
		}
		if f.Event == name {
			return f.Data
		}
	}
}

func (p *fakePhone) hello() Hello {
	p.t.Helper()
	raw, code := p.call("hello", "hello", nil)
	if code != "" {
		p.t.Fatalf("hello: %s", code)
	}
	var h Hello
	if err := json.Unmarshal(raw, &h); err != nil {
		p.t.Fatal(err)
	}
	return h
}

// ---- 连接调度 ----

// 中继默认关：什么都不连。
func TestRelayDefaultOffNoDial(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, _ := newTestService(t, true)
	startService(t, s)
	pair(t, s, decodeSecret(t, s))

	// 配对完、开关开着，但中继没开：等一会儿也没有任何邮箱
	time.Sleep(100 * time.Millisecond)
	if n := rs.MailboxCount(); n != 0 {
		t.Fatalf("relay mailboxes = %d with the relay off, want 0", n)
	}
	if n := s.relayLive(); n != 0 {
		t.Fatalf("relay workers = %d with the relay off, want 0", n)
	}
	// 打开中继才连
	if err := s.SetRelay(true, relayWSURL(hs), nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the desktop to join its mailbox", func() bool { return s.relayLive() == 1 && rs.MailboxCount() == 1 })
}

// 中继上的整条链路：握手 → relay.auth → hello（reachability = relay）→ 方法可用。
func TestRelaySessionAuthAndHello(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	_, dev := relayDevice(t, hs)
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })

	ph := dialPhone(t, relayWSURL(hs), dev.Relay)
	// 认证之前除了 relay.auth 什么都不能用
	if _, code := ph.call("pre", "devices.list", nil); code != CodeUnauthorized {
		t.Fatalf("unauthenticated devices.list = %q, want UNAUTHORIZED", code)
	}
	if raw, code := ph.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth: %s", code)
	} else {
		var out struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || !out.OK {
			t.Fatalf("relay.auth result = %s (%v), want {ok:true}", raw, err)
		}
	}
	h := ph.hello()
	if h.Reachability != ReachabilityRelayForTest {
		t.Fatalf("hello.reachability = %q, want relay", h.Reachability)
	}
	if h.DeviceID != dev.Device.ID {
		t.Fatalf("hello.deviceId = %q, want %q", h.DeviceID, dev.Device.ID)
	}
	if _, code := ph.call("list", "devices.list", nil); code != "" {
		t.Fatalf("devices.list over relay: %s", code)
	}
	// 会话门面没接真相源：sessions.list 回它平时的 UNAVAILABLE（说明已经走进正常的分发）
	if _, code := ph.call("sessions", "sessions.list", nil); code != CodeUnavailable {
		t.Fatalf("sessions.list over relay = %q, want UNAVAILABLE", code)
	}
}

// ReachabilityRelayForTest：中继这条路在 hello 里的值
const ReachabilityRelayForTest = "relay"

// 错的 token / 别的设备的 token：UNAUTHORIZED，并且这条逻辑连接被断开。
func TestRelayAuthRejectsWrongAndForeignTokens(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, a := relayDevice(t, hs)
	b := pair(t, s, decodeSecret(t, s)) // 第二台：有自己的邮箱，不该能用 A 的邮箱
	waitFor(t, "both mailboxes", func() bool { d, _ := rs.Presence(a.Relay.Mailbox); return d && s.relayLive() == 2 })

	for name, token := range map[string]string{"wrong": DeviceTokenPrefix + strings.Repeat("0", 64), "foreign": b.Token} {
		ph := dialPhone(t, relayWSURL(hs), a.Relay)
		if _, code := ph.call("auth", relayAuthMethod, map[string]any{"token": token}); code != CodeUnauthorized {
			t.Fatalf("%s token: relay.auth = %q, want UNAUTHORIZED", name, code)
		}
		// 失败后这条逻辑连接就结束了：再发一帧不会有响应（等读超时）
		ph.req("again", "hello", nil)
		if _, _, err := ph.read(); err == nil {
			t.Fatalf("%s token: the logical connection must close after a failed relay.auth", name)
		}
	}
}

// 中继上不做配对：pair.complete / pair.offer 一律 FORBIDDEN（认证前后都是）。
func TestPairCompleteForbiddenOverRelay(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, dev := relayDevice(t, hs)
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })
	secret := decodeSecret(t, s)

	ph := dialPhone(t, relayWSURL(hs), dev.Relay)
	if _, code := ph.call("pair", "pair.complete", map[string]any{"secret": secret}); code != CodeForbidden {
		t.Fatalf("pair.complete over relay = %q, want FORBIDDEN", code)
	}
	if _, code := ph.call("offer", "pair.offer", map[string]any{"code": "22222222", "name": "x"}); code != CodeForbidden {
		t.Fatalf("pair.offer over relay = %q, want FORBIDDEN", code)
	}
	if _, code := ph.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth: %s", code)
	}
	b, _ := json.Marshal(map[string]any{"v": 1, "id": "pair2", "method": "pair.complete", "params": map[string]any{"secret": secret}})
	ph.write(ph.sess.Seal(b))
	var f struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	typ, frame, err := ph.read()
	if err != nil || typ != websocket.MessageBinary {
		t.Fatalf("read: %v", err)
	}
	plain, err := ph.sess.Open(frame)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(plain, &f); err != nil || f.Error == nil || f.Error.Code != CodeForbidden {
		t.Fatalf("pair.complete on an authenticated relay conn = %s", plain)
	}
	if !strings.Contains(f.Error.Message, "relay") {
		t.Fatalf("pair.complete refusal message = %q, want it to mention the relay", f.Error.Message)
	}
	// 配对密钥没有被用掉（没有发设备凭据）
	if n := len(s.devices.list()); n != 1 {
		t.Fatalf("devices after pair.complete over relay = %d, want 1", n)
	}
}

// 撤销设备：中继 worker 被叫停，邮箱从服务器上消失（3s 内）。
func TestRevokeDeviceStopsRelayWorker(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, dev := relayDevice(t, hs)
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })

	// 电脑上撤销：另一条路（局域网直连带这个 token）接着就该被拒
	if err := s.RevokeDevice(dev.Device.ID); err != nil {
		t.Fatal(err)
	}
	// 手机自己还连在中继上，邮箱不会消失；看的是桌面这一侧离开了
	waitFor(t, "the desktop to leave the mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return !d })
	if n := s.relayLive(); n != 0 {
		t.Fatalf("relay workers after revoke = %d, want 0", n)
	}
	// 撤销后这个 token 在直连上也不能用（握手阶段就 401）
	if c, _ := dial(t, s, dev.Token, ""); c != nil {
		t.Fatal("revoked device token still upgrades")
	}
	// 撤销后中继 worker 不会自己回来
	time.Sleep(100 * time.Millisecond)
	if n := rs.MailboxCount(); n != 0 {
		t.Fatalf("relay mailbox came back after revoke: %d", n)
	}
}

// 手机在中继上撤销自己：响应发出后中继 worker 也停掉。
func TestSelfRevokeOverRelayStopsWorker(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, dev := relayDevice(t, hs)
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })

	ph := dialPhone(t, relayWSURL(hs), dev.Relay)
	if _, code := ph.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth: %s", code)
	}
	if _, code := ph.call("revoke", "devices.revoke", map[string]any{"id": dev.Device.ID}); code != "" {
		t.Fatalf("devices.revoke: %s", code)
	}
	// 手机自己还连在中继上，邮箱不会消失；看的是桌面这一侧离开了
	waitFor(t, "the desktop to leave the mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return !d })
	if n := len(s.devices.list()); n != 0 {
		t.Fatalf("devices after self revoke = %d", n)
	}
}

// 关掉「允许手机连接」：发到中继的会话断开，worker 停掉；重新打开后连回来、照常认证。
func TestAllowPhoneOffStopsRelayWorkers(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, dev := relayDevice(t, hs)
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })

	ph := dialPhone(t, relayWSURL(hs), dev.Relay)
	if _, code := ph.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth: %s", code)
	}
	ph.hello()

	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	// 手机自己还连在中继上，邮箱不会消失；看的是桌面这一侧离开了
	waitFor(t, "the desktop to leave the mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return !d })
	if n := s.relayLive(); n != 0 {
		t.Fatalf("relay workers with phone access off = %d, want 0", n)
	}

	// 重新打开：worker 回来，手机（设备记录还在）照常在中继上认证
	if err := s.SetAllowPhone(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "desktop mailbox after re-enable", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })
	ph2 := dialPhone(t, relayWSURL(hs), dev.Relay)
	if _, code := ph2.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth after re-enable: %s", code)
	}
	if h := ph2.hello(); h.Reachability != ReachabilityRelayForTest {
		t.Fatalf("hello.reachability after re-enable = %q", h.Reachability)
	}
}

// 中继重启：worker 自己按退避连回来（手机上那条照常可用）。
func TestRelayReconnectsAfterServerRestart(t *testing.T) {
	shortRelayBackoff(t)
	// 固定端口的 httptest：同一个地址上先停再起，模拟中继重启
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	rs := mobilecprelay.New(mobilecprelay.Config{})
	hs := &httptest.Server{Listener: ln, Config: &http.Server{Handler: rs.Handler()}}
	hs.Start()
	wsURL := "ws://" + addr

	s, _ := newTestService(t, true)
	startService(t, s)
	dev := pair(t, s, decodeSecret(t, s))
	if err := s.SetRelay(true, wsURL, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })

	// 停掉（同样丢掉了内存里的邮箱）再在同一个端口上起一个新的中继
	// httptest.Server.Close 不会关已经升级的 WebSocket：连同中继自己的连接一起关
	rs.CloseAll()
	hs.Close()
	waitFor(t, "the worker to notice the relay is gone", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return !d })
	ln2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("port %s busy after close: %v", addr, err)
	}
	rs2 := mobilecprelay.New(mobilecprelay.Config{})
	hs2 := &httptest.Server{Listener: ln2, Config: &http.Server{Handler: rs2.Handler()}}
	hs2.Start()
	t.Cleanup(hs2.Close)

	waitFor(t, "the worker to reconnect", func() bool { d, _ := rs2.Presence(dev.Relay.Mailbox); return d })
	ph := dialPhone(t, wsURL, dev.Relay)
	if _, code := ph.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth after reconnect: %s", code)
	}
	if h := ph.hello(); h.Reachability != ReachabilityRelayForTest {
		t.Fatalf("hello.reachability after reconnect = %q", h.Reachability)
	}
}

// 灯：数据帧在会话建立前丢掉；连满之后再来一次握手 = 新的逻辑连接（旧的断开）。
func TestRelayNewHandshakeReplacesLogicalConn(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, dev := relayDevice(t, hs)
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })

	ph := dialPhone(t, relayWSURL(hs), dev.Relay)
	if _, code := ph.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth: %s", code)
	}
	ph.hello()

	// 同一条 socket 上再握手一次：电脑回新的 'D' 握手帧，旧逻辑连接被换掉
	frame, salt, err := relaycrypto.NewHandshake(relaycrypto.RolePhone)
	if err != nil {
		t.Fatal(err)
	}
	ph.write(frame)
	typ, dFrame, err := ph.read()
	if err != nil || typ != websocket.MessageBinary || !relaycrypto.IsHandshake(dFrame) {
		t.Fatalf("second handshake: %v", err)
	}
	role, dSalt, err := relaycrypto.ParseHandshake(dFrame)
	if err != nil || role != relaycrypto.RoleDesktop {
		t.Fatalf("second desktop handshake role %#x: %v", role, err)
	}
	sess2, err := relaycrypto.NewSession(ph.key, relaycrypto.RolePhone, dSalt, salt, ph.mailbox)
	if err != nil {
		t.Fatal(err)
	}
	// 新会话是新的逻辑连接：先认证再说话
	b, _ := json.Marshal(map[string]any{"v": 1, "id": "a2", "method": relayAuthMethod, "params": map[string]any{"token": dev.Token}})
	ph.write(sess2.Seal(b))
	typ, frame, err = ph.read()
	if err != nil || typ != websocket.MessageBinary {
		t.Fatalf("read after re-handshake: %v", err)
	}
	if _, err := sess2.Open(frame); err != nil {
		t.Fatalf("new session could not open the reply: %v", err)
	}
	waitFor(t, "exactly one relay conn in s.conns", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		n := 0
		for c := range s.conns {
			if c.relay {
				n++
			}
		}
		return n == 1
	})
}

// 灯：不会往日志里写任何密钥（这里只核对日志格式函数不回显错误文本）。
func TestRelayErrorClassHasNoDetails(t *testing.T) {
	if got := errorClass(errRelayAuth, 0); got != "auth rejected" {
		t.Fatalf("errorClass(errRelayAuth) = %q", got)
	}
	if got := errorClass(context.Canceled, 0); got != "canceled" {
		t.Fatalf("errorClass(canceled) = %q", got)
	}
	if got := mailboxPrefix("abcdefghij"); got != "abcdef" {
		t.Fatalf("mailboxPrefix = %q", got)
	}
}

// 灯：退避的抖动在 ±20% 内，且对同一个种子稳定。
func TestRelayBackoffJitterRange(t *testing.T) {
	for i := 0; i < 200; i++ {
		seed := string(rune('a'+i%26)) + string(rune('a'+i/26))
		d := jitterBackoff(10*time.Second, seed)
		if d < 8*time.Second || d > 12*time.Second {
			t.Fatalf("jitterBackoff(10s, %q) = %v, want within ±20%%", seed, d)
		}
		if d != jitterBackoff(10*time.Second, seed) {
			t.Fatal("jitterBackoff must be deterministic per seed")
		}
	}
}

// State.Relay：设置 + 连接状态；连上邮箱后 online，换到连不上的地址后报错误类别（不含对端文本）。
// 换地址会让 worker 断开旧中继、去连新的。
func TestRelayStateReportsStatusAndSwitchesURL(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, dev := relayDevice(t, hs)
	waitFor(t, "relay online in State", func() bool {
		r := s.State().Relay
		return r.Enabled && r.Workers == 1 && r.Online == 1 && r.LastError == ""
	})
	st := s.State().Relay
	if st.URL != relayWSURL(hs) || st.HasAccessSecret {
		t.Fatalf("State.Relay = %+v", st)
	}
	raw, _ := json.Marshal(s.State())
	// 邮箱名是公开给中继的（devices[].relayMailbox），relayKey 永远不能出现
	if strings.Contains(string(raw), dev.Relay.Key) {
		t.Fatalf("State leaks the relay key: %s", raw)
	}

	// 换到一个不存在的路径：旧邮箱里的桌面要离开，状态变成 http 404
	if err := s.SetRelay(true, relayWSURL(hs)+"/nowhere", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the desktop to leave the old mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return !d })
	waitFor(t, "a relay error in State", func() bool {
		r := s.State().Relay
		return r.Workers == 1 && r.Online == 0 && r.LastError == "http 404"
	})

	// 关掉中继：没有 worker、没有错误
	if err := s.SetRelay(false, relayWSURL(hs), nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "relay off in State", func() bool {
		r := s.State().Relay
		return !r.Enabled && r.Workers == 0 && r.Online == 0 && r.LastError == ""
	})
}

// relay.info：中继关着什么都不给；开着时给已认证的设备地址、口令与它自己的邮箱名（没有 relayKey）。
func TestRelayInfo(t *testing.T) {
	shortRelayBackoff(t)
	hs, _ := startTestRelay(t)
	s, _ := newTestService(t, true)
	startService(t, s)
	dev := pair(t, s, decodeSecret(t, s))
	c, _ := dial(t, s, dev.Token, "")
	raw, code := call(t, c, "1", "relay.info", nil)
	if code != "" || strings.TrimSpace(string(raw)) != `{"enabled":false}` {
		t.Fatalf("relay.info with the relay off = %s %q", raw, code)
	}
	secret := "op-secret"
	if err := s.SetRelay(true, relayWSURL(hs), &secret); err != nil {
		t.Fatal(err)
	}
	raw, code = call(t, c, "2", "relay.info", nil)
	if code != "" {
		t.Fatalf("relay.info: %s", code)
	}
	var info RelayInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatal(err)
	}
	if !info.Enabled || info.URL != relayWSURL(hs) || info.AccessSecret != secret || info.Mailbox != dev.Relay.Mailbox {
		t.Fatalf("relay.info = %+v", info)
	}
	if strings.Contains(string(raw), dev.Relay.Key) {
		t.Fatalf("relay.info leaks the relay key: %s", raw)
	}
	// 没认证：和其他方法一样拿不到
	anon, _ := dial(t, s, "", "")
	if _, code := call(t, anon, "3", "relay.info", nil); code != CodeUnauthorized {
		t.Fatalf("anonymous relay.info = %q, want UNAUTHORIZED", code)
	}
}

// 离开局域网后重连：手机在局域网里配对，之后电脑才填了自建通道地址——已经在中继上的已鉴权
// 会话会立刻收到 hello.advertised；之后再调 hello 也能拿到同一份地址。清空时事件和 hello 都不再带它。
func TestRelayAuthenticatedHelloCarriesAdvertisedHost(t *testing.T) {
	shortRelayBackoff(t)
	hs, rs := startTestRelay(t)
	s, dev := relayDevice(t, hs)
	waitFor(t, "desktop mailbox", func() bool { d, _ := rs.Presence(dev.Relay.Mailbox); return d })

	ph := dialPhone(t, relayWSURL(hs), dev.Relay)
	if _, code := ph.call("auth", relayAuthMethod, map[string]any{"token": dev.Token}); code != "" {
		t.Fatalf("relay.auth: %s", code)
	}
	h := ph.hello()
	if h.Reachability != ReachabilityRelayForTest {
		t.Fatalf("hello.reachability = %q, want relay", h.Reachability)
	}
	if h.AdvertisedHost != "" || h.Port != 0 {
		t.Fatalf("hello over relay before advertised host = advertised %q port %d, want none", h.AdvertisedHost, h.Port)
	}

	if err := s.SetAdvertisedHost("nomi-laptop.tailnet-name.ts.net"); err != nil {
		t.Fatal(err)
	}
	ev := ph.event(EventAdvertised)
	host, _ := ev["advertisedHost"].(string)
	port, _ := ev["port"].(float64)
	if host != "nomi-laptop.tailnet-name.ts.net" || int(port) != s.Port() || port <= 0 {
		t.Fatalf("live advertised event over relay = %v, want cleaned host and listening port %d", ev, s.Port())
	}
	h = ph.hello()
	if h.AdvertisedHost != "nomi-laptop.tailnet-name.ts.net" || h.Port != s.Port() || h.Port <= 0 {
		t.Fatalf("hello over relay = advertised %q port %d, want %q port %d", h.AdvertisedHost, h.Port, "nomi-laptop.tailnet-name.ts.net", s.Port())
	}

	// 电脑清空地址：同一条中继会话立刻收到事件，再调 hello 也不再带它（桌面 worker 不受影响）
	if err := s.SetAdvertisedHost(""); err != nil {
		t.Fatal(err)
	}
	ev = ph.event(EventAdvertised)
	if ev["advertisedHost"] != nil || ev["port"] != nil {
		t.Fatalf("cleared advertised event over relay = %v, want no host/port", ev)
	}
	if h := ph.hello(); h.AdvertisedHost != "" || h.Port != 0 {
		t.Fatalf("hello.advertisedHost after clearing = %q port %d, want none", h.AdvertisedHost, h.Port)
	}
}
