package mobilecprelay

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp/relaycrypto"
	"github.com/coder/websocket"
)

const (
	testWait = 5 * time.Second
	// testIdle 只给不转发帧的握手/HTTP 用例，或专门测空闲断开的用例。
	// 转发测试不要用它：writeTimeout = min(IdleTimeout, 30s)，会被压到 150ms，
	// CI 上 Ping/转发会被误判为空闲断开。
	testIdle = 150 * time.Millisecond
)

// logSink 收集日志文本（断言密钥材料没进日志）。
type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logSink) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func newTestServer(t *testing.T, cfg Config) (*Server, *httptest.Server, *logSink) {
	t.Helper()
	sink := &logSink{}
	cfg.Logger = slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := New(cfg)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	t.Cleanup(s.CloseAll)
	return s, ts, sink
}

// newTestServerWithIdle：短空闲超时。不要用在会 send/read 转发帧的测试里。
func newTestServerWithIdle(t *testing.T) (*Server, *httptest.Server, *logSink) {
	t.Helper()
	return newTestServer(t, Config{IdleTimeout: testIdle})
}

// keyFor 用 relaycrypto 派生一对邮箱（同 relaycrypto 测试的做法：中继只拿到 mailboxId 与 relayAuth）。
func keyFor(t *testing.T) (mailboxID, relayAuth string, relayKey []byte) {
	t.Helper()
	key, err := relaycrypto.NewRelayKey()
	if err != nil {
		t.Fatalf("NewRelayKey: %v", err)
	}
	id, auth, err := relaycrypto.Derive(key)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	return id, auth, key
}

func wsURL(ts *httptest.Server, id string) string {
	return "ws" + strings.TrimPrefix(ts.URL, "http") + PathPrefix + id
}

// dial 用子协议连接；返回的错误是 *websocket.DialError 之类，调用方用 StatusCode / resp 判断。
func dial(ctx context.Context, ts *httptest.Server, id string, subprotocols ...string) (*websocket.Conn, *http.Response, error) {
	c, resp, err := websocket.Dial(ctx, wsURL(ts, id), &websocket.DialOptions{Subprotocols: subprotocols})
	return c, resp, err
}

// dialRole：用 relayAuth 与角色连接。
func dialRole(t *testing.T, ctx context.Context, ts *httptest.Server, id, auth string, role Role) *websocket.Conn {
	t.Helper()
	c, resp, err := dial(ctx, ts, id, Protocol, subprotocolRolePrefix+string(role), subprotocolAuthPrefix+auth)
	requireStatusOK(t, resp, err)
	c.SetReadLimit(DefaultMaxFrame)
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func requireStatusOK(t *testing.T, resp *http.Response, err error) {
	t.Helper()
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("dial: %v (http %d)", err, code)
	}
}

// readMsg：等对端转来的一条消息（data 是副本）。
func readMsg(t *testing.T, ctx context.Context, c *websocket.Conn) (websocket.MessageType, []byte) {
	t.Helper()
	rctx, cancel := context.WithTimeout(ctx, testWait)
	defer cancel()
	typ, data, err := c.Read(rctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return typ, append([]byte(nil), data...)
}

// send：发一条二进制消息。
func send(t *testing.T, ctx context.Context, c *websocket.Conn, data []byte) {
	t.Helper()
	if err := c.Write(ctx, websocket.MessageBinary, data); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// expectClose：等这条连接被以 code 关闭。
func expectClose(t *testing.T, ctx context.Context, c *websocket.Conn, code websocket.StatusCode) string {
	t.Helper()
	rctx, cancel := context.WithTimeout(ctx, testWait)
	defer cancel()
	for {
		_, _, err := c.Read(rctx)
		if err == nil {
			continue // 被顶掉之前可能还有帧在路上
		}
		if got := websocket.CloseStatus(err); got != code {
			t.Fatalf("close status = %v, want %v (err: %v)", got, code, err)
		}
		var ce websocket.CloseError
		if errors.As(err, &ce) {
			return ce.Reason
		}
		return ""
	}
}

// waitFor 轮询直到 cond 成立。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testWait)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitMailboxCount(t *testing.T, s *Server, want int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("mailbox count %d", want), func() bool { return s.MailboxCount() == want })
}

// waitPresence 等到服务端已经把对应角色放进邮箱槽位。
// 客户端 Dial 返回只表示握手完成，activate 还在 Accept 之后几行，此时转发会把帧当对端缺席丢掉。
func waitPresence(t *testing.T, s *Server, id string, wantDesk, wantPhone bool) {
	t.Helper()
	waitFor(t, fmt.Sprintf("presence desktop=%v phone=%v", wantDesk, wantPhone), func() bool {
		d, p := s.Presence(id)
		return d == wantDesk && p == wantPhone
	})
}

// joinBoth：同一个邮箱上一对桌面 / 手机，并等到两边都已进入槽位。
func joinBoth(t *testing.T, ctx context.Context, s *Server, ts *httptest.Server, id, auth string) (desktop, phone *websocket.Conn) {
	t.Helper()
	desktop = dialRole(t, ctx, ts, id, auth, RoleDesktop)
	phone = dialRole(t, ctx, ts, id, auth, RolePhone)
	waitPresence(t, s, id, true, true)
	return desktop, phone
}

func TestForwardBothDirections(t *testing.T) {
	ctx := context.Background()
	// 中继 API 上没有密钥：它只拿到 mailboxId / relayAuth（Config 里没有 relayKey 之类的字段），
	// relayKey 只用来在这里派生这两个值。
	// 不用短空闲超时：testIdle 会把写超时压到 150ms，CI 上 Ping/转发会被误判为空闲断开。
	s, ts, _ := newTestServer(t, Config{})
	id, auth, _ := keyFor(t)
	d, p := joinBoth(t, ctx, s, ts, id, auth)
	if got := d.Subprotocol(); got != Protocol {
		t.Fatalf("desktop subprotocol = %q, want %q (只回 nomi-relay.v1)", got, Protocol)
	}
	if got := p.Subprotocol(); got != Protocol {
		t.Fatalf("phone subprotocol = %q, want %q", got, Protocol)
	}

	for _, size := range []int{1, 34, 4096} {
		up := make([]byte, size)
		for i := range up {
			up[i] = byte(i * 7)
		}
		send(t, ctx, d, up)
		typ, got := readMsg(t, ctx, p)
		if typ != websocket.MessageBinary {
			t.Fatalf("phone got %v, want binary", typ)
		}
		if !bytes.Equal(got, up) {
			t.Fatalf("desktop→phone %d bytes changed", size)
		}

		down := make([]byte, size)
		for i := range down {
			down[i] = byte(255 - i*3)
		}
		send(t, ctx, p, down)
		if _, got = readMsg(t, ctx, d); !bytes.Equal(got, down) {
			t.Fatalf("phone→desktop %d bytes changed", size)
		}
	}
	// 一次读走。
	if s.MailboxCount() != 1 {
		t.Fatalf("mailbox count = %d, want 1", s.MailboxCount())
	}
}

// TestSealedFramesAreOpaque：用 relaycrypto 封出来的帧经中继后逐字节不变，且浏览器端能解开；
// 中继这边看不到任何明文（它只转发字节，没有密钥）。
func TestSealedFramesAreOpaque(t *testing.T) {
	ctx := context.Background()
	s, ts, sink := newTestServer(t, Config{})
	id, auth, relayKey := keyFor(t)

	_, ds, err := relaycrypto.NewHandshake(relaycrypto.RoleDesktop)
	if err != nil {
		t.Fatal(err)
	}
	_, ps, err := relaycrypto.NewHandshake(relaycrypto.RolePhone)
	if err != nil {
		t.Fatal(err)
	}
	deskSess, err := relaycrypto.NewSession(relayKey, relaycrypto.RoleDesktop, ds, ps, id)
	if err != nil {
		t.Fatal(err)
	}
	phoneSess, err := relaycrypto.NewSession(relayKey, relaycrypto.RolePhone, ds, ps, id)
	if err != nil {
		t.Fatal(err)
	}

	d, p := joinBoth(t, ctx, s, ts, id, auth)
	plain := []byte(`{"id":"9","method":"hello","v":1}`)
	for i := 0; i < 5; i++ {
		frame := deskSess.Seal(plain)
		if bytes.Contains(frame, plain) {
			t.Fatal("sealed frame contains plaintext (relaycrypto broke)")
		}
		send(t, ctx, d, frame)
		_, got := readMsg(t, ctx, p)
		if !bytes.Equal(got, frame) {
			t.Fatalf("frame %d changed in transit", i)
		}
		out, err := phoneSess.Open(got)
		if err != nil {
			t.Fatalf("phone open: %v", err)
		}
		if !bytes.Equal(out, plain) {
			t.Fatalf("phone got %q", out)
		}
	}
	// 日志里没有密钥材料、口令、明文。
	logs := sink.String()
	for _, secret := range []string{auth, base64.RawURLEncoding.EncodeToString(relayKey), string(plain), "hello"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("logs contain sensitive material %q:\n%s", secret, logs)
		}
	}
	if !strings.Contains(logs, prefix(id)) {
		t.Fatalf("logs should show the mailbox prefix %q:\n%s", prefix(id), logs)
	}
}

func TestWrongRelayAuthSecondJoin(t *testing.T) {
	ctx := context.Background()
	id, auth, _ := keyFor(t)
	_, other, _ := keyFor(t) // 别的 relayKey 派生的 auth（形状合法，但不是这个邮箱的）

	s := New(Config{})
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	t.Cleanup(s.CloseAll)
	d := dialRole(t, ctx, ts, id, auth, RoleDesktop)
	c, resp, err := dial(ctx, ts, id, Protocol, subprotocolRolePrefix+string(RolePhone), subprotocolAuthPrefix+other)
	if err == nil {
		_ = c.CloseNow()
		t.Fatal("wrong relayAuth was accepted")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong relayAuth status = %v, want 403", resp)
	}
	// 原来的桌面连接不受影响：之后手机用对的 relayAuth 连上，桌面照常收发。
	p := dialRole(t, ctx, ts, id, auth, RolePhone)
	waitPresence(t, s, id, true, true)
	send(t, ctx, d, []byte("still fine"))
	if _, got := readMsg(t, ctx, p); string(got) != "still fine" {
		t.Fatalf("phone got %q", got)
	}
}

func TestAuthShapeRejected(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServerWithIdle(t)
	id, _, _ := keyFor(t)
	cases := map[string][]string{
		"no protocol":    {subprotocolRolePrefix + "desktop", subprotocolAuthPrefix + strings.Repeat("A", 43)},
		"no role":        {Protocol, subprotocolAuthPrefix + strings.Repeat("A", 43)},
		"bad role":       {Protocol, subprotocolRolePrefix + "tablet", subprotocolAuthPrefix + strings.Repeat("A", 43)},
		"short auth":     {Protocol, subprotocolRolePrefix + "phone", subprotocolAuthPrefix + strings.Repeat("A", 42)},
		"padded auth":    {Protocol, subprotocolRolePrefix + "phone", subprotocolAuthPrefix + strings.Repeat("A", 42) + "="},
		"nothing at all": nil,
		"conflicting auth": {Protocol, subprotocolRolePrefix + "phone",
			subprotocolAuthPrefix + strings.Repeat("A", 43), subprotocolAuthPrefix + strings.Repeat("B", 43)},
	}
	for name, subs := range cases {
		t.Run(name, func(t *testing.T) {
			c, resp, err := dial(ctx, ts, id, subs...)
			if err == nil {
				_ = c.CloseNow()
				t.Fatal("bad handshake accepted")
			}
			if resp == nil || resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %v, want 401", resp)
			}
		})
	}
	if s.MailboxCount() != 0 {
		t.Fatalf("rejected handshakes created mailboxes")
	}
}

func TestMailboxIDShape(t *testing.T) {
	_, ts, _ := newTestServerWithIdle(t)
	for _, bad := range []string{"short", strings.Repeat("A", 21), strings.Repeat("!", 22), strings.Repeat("A", 22) + "="} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+PathPrefix+bad, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%q: %v", bad, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%q: status %d, want 404", bad, resp.StatusCode)
		}
	}
}

func TestAccessSecret(t *testing.T) {
	ctx := context.Background()
	secret := "s3cret-" + strings.Repeat("x", 20)
	_, ts, sink := newTestServer(t, Config{AccessSecret: secret})
	id, auth, _ := keyFor(t)
	base := []string{Protocol, subprotocolRolePrefix + "desktop", subprotocolAuthPrefix + auth}

	// 没带 → 401。
	if c, resp, err := dial(ctx, ts, id, base...); err == nil {
		_ = c.CloseNow()
		t.Fatal("accepted without access secret")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing access: status %v, want 401", resp)
	}
	// 错了 → 401，响应里不回显口令。
	c, resp, err := dial(ctx, ts, id, append(append([]string{}, base...), subprotocolAccessPrefix+"wrong")...)
	if err == nil {
		_ = c.CloseNow()
		t.Fatal("accepted wrong access secret")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong access: status %v, want 401", resp)
	}
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), "wrong") || strings.Contains(string(b), auth) {
		t.Fatalf("rejection echoed secrets: %q", b)
	}
	// 对了 → 升级。
	subs := append(append([]string{}, base...), subprotocolAccessPrefix+secret)
	c, resp, err = dial(ctx, ts, id, subs...)
	requireStatusOK(t, resp, err)
	t.Cleanup(func() { _ = c.CloseNow() })
	if c.Subprotocol() != Protocol {
		t.Fatalf("subprotocol = %q", c.Subprotocol())
	}
	if strings.Contains(sink.String(), secret) || strings.Contains(sink.String(), auth) {
		t.Fatalf("logs contain the access secret or relayAuth:\n%s", sink.String())
	}
}

// TestAccessSecretNotConfigured：没配口令时，带了错的 access 子协议也只是被忽略（不影响连接）。
func TestAccessSecretNotConfigured(t *testing.T) {
	ctx := context.Background()
	_, ts, _ := newTestServerWithIdle(t)
	id, auth, _ := keyFor(t)
	c, resp, err := dial(ctx, ts, id, Protocol, subprotocolRolePrefix+"phone", subprotocolAuthPrefix+auth, subprotocolAccessPrefix+"anything")
	requireStatusOK(t, resp, err)
	_ = c.CloseNow()
}

func TestTextFrameRejected(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServer(t, Config{})
	id, auth, _ := keyFor(t)
	d, p := joinBoth(t, ctx, s, ts, id, auth)

	// 注意：coder/websocket 的 Read 一旦因 ctx 超时返回就会关掉连接，所以这里不用「读超时」来证明
	// 「没收到东西」，而是最后让新的桌面发一帧二进制，手机收到的第一条必须就是它。
	if err := d.Write(ctx, websocket.MessageText, []byte(`{"hello":1}`)); err != nil {
		t.Fatalf("write text: %v", err)
	}
	reason := expectClose(t, ctx, d, websocket.StatusPolicyViolation)
	if !strings.Contains(reason, "text") {
		t.Fatalf("close reason = %q", reason)
	}
	// 手机没被牵连，也没收到那条文本：新桌面上线后发的二进制帧是手机收到的第一条消息。
	d2 := dialRole(t, ctx, ts, id, auth, RoleDesktop)
	waitPresence(t, s, id, true, true)
	want := []byte{0x01, 0x00, 0x01, 0x02}
	send(t, ctx, d2, want)
	typ, got := readMsg(t, ctx, p)
	if typ != websocket.MessageBinary || !bytes.Equal(got, want) {
		t.Fatalf("phone got %v %q, want the binary frame from the new desktop", typ, got)
	}
}

func TestOversizeFrameRejected(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServer(t, Config{MaxFrame: 1024})
	id, auth, _ := keyFor(t)
	d, _ := joinBoth(t, ctx, s, ts, id, auth)
	big := bytes.Repeat([]byte{0x42}, 4096)
	if err := d.Write(ctx, websocket.MessageBinary, big); err != nil {
		t.Fatalf("write: %v", err)
	}
	expectClose(t, ctx, d, websocket.StatusMessageTooBig)
}

func TestEmptyFrameRejected(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServer(t, Config{})
	id, auth, _ := keyFor(t)
	d, _ := joinBoth(t, ctx, s, ts, id, auth)
	if err := d.Write(ctx, websocket.MessageBinary, nil); err != nil {
		t.Fatalf("write: %v", err)
	}
	expectClose(t, ctx, d, websocket.StatusPolicyViolation)
}

func TestSameRoleReplacement(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServer(t, Config{})
	id, auth, _ := keyFor(t)
	old := dialRole(t, ctx, ts, id, auth, RoleDesktop)
	phone := dialRole(t, ctx, ts, id, auth, RolePhone)
	waitPresence(t, s, id, true, true)

	updated := dialRole(t, ctx, ts, id, auth, RoleDesktop)
	reason := expectClose(t, ctx, old, CloseReplaced)
	if !strings.Contains(reason, "newer") {
		t.Fatalf("replace reason = %q", reason)
	}
	waitPresence(t, s, id, true, true)
	// 新桌面接上了：手机 → 新桌面通，旧桌面收不到。
	send(t, ctx, phone, []byte("to-new-desktop"))
	if _, got := readMsg(t, ctx, updated); string(got) != "to-new-desktop" {
		t.Fatalf("new desktop got %q", got)
	}
	// 旧桌面的读循环已经结束；再往手机发，只有新桌面收得到。
	send(t, ctx, updated, []byte("from-new-desktop"))
	if _, got := readMsg(t, ctx, phone); string(got) != "from-new-desktop" {
		t.Fatalf("phone got %q", got)
	}

	// 同角色连两次：替换的也按同样规则。
	oldPhone := phone
	newPhone := dialRole(t, ctx, ts, id, auth, RolePhone)
	expectClose(t, ctx, oldPhone, CloseReplaced)
	waitPresence(t, s, id, true, true)
	send(t, ctx, updated, []byte("hi"))
	if _, got := readMsg(t, ctx, newPhone); string(got) != "hi" {
		t.Fatalf("new phone got %q", got)
	}
}

func TestPeerAbsentDropsFrames(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServer(t, Config{})
	id, auth, _ := keyFor(t)

	d := dialRole(t, ctx, ts, id, auth, RoleDesktop)
	for i := 0; i < 5; i++ {
		send(t, ctx, d, []byte("no phone yet"))
	}
	// 客户端 Write 成功只表示帧进了套接字；服务端 readLoop 可能还没读到。
	// 等这 5 帧都按「对端缺席」丢掉后，再让手机连上，避免把还在途的帧误判为缓冲补发。
	waitFor(t, "absent-peer frames dropped", func() bool { return s.framesDropped.Load() == 5 })
	// 手机后连上来：不会收到之前丢掉的帧（不排队、不存储）。
	p := dialRole(t, ctx, ts, id, auth, RolePhone)
	waitPresence(t, s, id, true, true)
	// 让帧有机会「被补发」（如果实现错了）。
	send(t, ctx, d, []byte("fresh"))
	if _, got := readMsg(t, ctx, p); string(got) != "fresh" {
		t.Fatalf("phone first message = %q, want only the fresh frame (no buffering)", got)
	}
	// 手机走了：桌面再发，手机不在，帧丢掉，桌面不受影响。
	_ = p.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "phone detached", func() bool { desk, ph := s.Presence(id); return desk && !ph })
	send(t, ctx, d, []byte("phone gone"))
	send(t, ctx, d, []byte("still dropped"))
	// 桌面还活着（读到的是超时，不是关闭）。
	rctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	_, _, err := d.Read(rctx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("desktop read = %v, want timeout", err)
	}
}

func TestMailboxRemovedWhenBothLeave(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServer(t, Config{})
	id, auth, _ := keyFor(t)
	d, p := joinBoth(t, ctx, s, ts, id, auth)
	if s.MailboxCount() != 1 {
		t.Fatalf("count = %d", s.MailboxCount())
	}
	send(t, ctx, d, []byte("x"))
	readMsg(t, ctx, p)
	_ = d.Close(websocket.StatusNormalClosure, "bye")
	waitFor(t, "desktop detached", func() bool { _, ph := s.Presence(id); return ph })
	if s.MailboxCount() != 1 {
		t.Fatalf("mailbox should stay while the phone is connected")
	}
	_ = p.Close(websocket.StatusNormalClosure, "")
	waitMailboxCount(t, s, 0)
	if desk, ph := s.Presence(id); desk || ph {
		t.Fatal("presence should be empty")
	}
	// 删掉以后可以用原来的 relayAuth 重新加入（新的首次信任）。
	d2 := dialRole(t, ctx, ts, id, auth, RoleDesktop)
	waitPresence(t, s, id, true, false)
	send(t, ctx, d2, []byte("again"))
	if s.MailboxCount() != 1 {
		t.Fatal("rejoined mailbox missing")
	}
}

func TestHealth(t *testing.T) {
	_, ts, _ := newTestServerWithIdle(t)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+HealthPath, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(b) != "ok" {
		t.Fatalf("health = %d %q", resp.StatusCode, b)
	}
	req, _ = http.NewRequest(http.MethodPost, ts.URL+HealthPath, nil)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("health POST = %d", resp2.StatusCode)
	}
}

func TestPlainHTTPToMailboxRejected(t *testing.T) {
	_, ts, _ := newTestServerWithIdle(t)
	id, _, _ := keyFor(t)
	resp, err := http.Get(ts.URL + PathPrefix + id)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("plain GET mailbox = %d, want 426", resp.StatusCode)
	}
}

func TestMailboxCapacity(t *testing.T) {
	ctx := context.Background()
	s, ts, _ := newTestServer(t, Config{MaxMailboxes: 1})
	id1, auth1, _ := keyFor(t)
	d := dialRole(t, ctx, ts, id1, auth1, RoleDesktop)

	id2, auth2, _ := keyFor(t)
	c, resp, err := dial(ctx, ts, id2, Protocol, subprotocolRolePrefix+"desktop", subprotocolAuthPrefix+auth2)
	if err == nil {
		_ = c.CloseNow()
		t.Fatal("mailbox over the cap was accepted")
	}
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("over cap status = %v, want 503", resp)
	}
	// 已有的邮箱照样能加入。
	p := dialRole(t, ctx, ts, id1, auth1, RolePhone)
	waitPresence(t, s, id1, true, true)
	send(t, ctx, d, []byte("ok"))
	readMsg(t, ctx, p)
	if s.MailboxCount() != 1 {
		t.Fatalf("count = %d", s.MailboxCount())
	}
}

func TestRateLimit(t *testing.T) {
	ctx := context.Background()
	// 每秒 1 帧、突发 3：发满 3 条后就会被关。
	s, ts, _ := newTestServer(t, Config{RatePerSecond: 1, RateBurst: 3})
	id, auth, _ := keyFor(t)
	d, p := joinBoth(t, ctx, s, ts, id, auth)
	for i := 0; i < 3; i++ {
		send(t, ctx, d, []byte{byte(i)})
		if _, got := readMsg(t, ctx, p); len(got) != 1 || got[0] != byte(i) {
			t.Fatalf("frame %d = %v", i, got)
		}
	}
	// 第 4 条会被限速断开；写本身可能成功（服务器已经关了），所以不检查写错误。
	_ = d.Write(ctx, websocket.MessageBinary, []byte{9})
	expectClose(t, ctx, d, CloseRateLimited)
	// 手机照常连着（被关的是桌面）：给它一个上限，别用无超时的 Read 等到 test 超时。
	rctx, cancel := context.WithTimeout(ctx, testWait)
	defer cancel()
	if _, _, err := p.Read(rctx); err == nil {
		t.Fatal("phone should not see the rate-limited frame")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("phone read = %v, want timeout (手机不该被连带关掉)", err)
	}
}

func TestTokenBucket(t *testing.T) {
	b := newTokenBucket(2, 4)
	now := b.last
	for i := 0; i < 4; i++ {
		if !b.allow(now) {
			t.Fatalf("burst %d denied", i)
		}
	}
	if b.allow(now) {
		t.Fatal("over burst allowed")
	}
	now = now.Add(500 * time.Millisecond) // 1 个令牌
	if !b.allow(now) {
		t.Fatal("refill denied")
	}
	if b.allow(now) {
		t.Fatal("second token without refill")
	}
	now = now.Add(time.Hour) // 封顶在 burst
	for i := 0; i < 4; i++ {
		if !b.allow(now) {
			t.Fatalf("capped refill %d denied", i)
		}
	}
	if b.allow(now) {
		t.Fatal("cap exceeded")
	}
}

func TestIdleTimeout(t *testing.T) {
	ctx := context.Background()
	_, ts, _ := newTestServer(t, Config{IdleTimeout: 50 * time.Millisecond})
	id, auth, _ := keyFor(t)
	// 客户端一直不读、也不回 pong：空闲 3×Idle 后服务器断开（CloseIdle）。
	// 用普通拨号（不是 dialRole，避免 t.Cleanup 重复关）。
	c, resp, err := websocket.Dial(ctx, wsURL(ts, id), &websocket.DialOptions{
		Subprotocols: []string{Protocol, subprotocolRolePrefix + "desktop", subprotocolAuthPrefix + auth},
	})
	requireStatusOK(t, resp, err)
	defer c.CloseNow()
	c.SetReadLimit(DefaultMaxFrame)
	start := time.Now()
	for {
		rctx, cancel := context.WithTimeout(ctx, testWait)
		_, _, err := c.Read(rctx)
		cancel()
		if err != nil {
			break
		}
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("idle drop after %v, too early", elapsed)
	}
}

// TestNoKeyMaterialAccepted 守住 API 面：Server 的配置与构造不接收任何密钥——只有访问口令
// （比较后即丢）与数量 / 时限参数。这一条编译期就保证了，这里再把语义说清楚并用反射挡回归。
func TestNoKeyMaterialAccepted(t *testing.T) {
	var cfg Config
	cfg = Config{AccessSecret: "op-secret", MaxFrame: 1, IdleTimeout: time.Second, MaxMailboxes: 1, RatePerSecond: 1, RateBurst: 1}
	s := New(cfg)
	if s.opt.maxFrame != 1 {
		t.Fatal("config not applied")
	}
	// 配置里没有任何叫 key / token / plaintext 的字段。
	for _, f := range configFieldNames() {
		lower := strings.ToLower(f)
		for _, banned := range []string{"key", "token", "plaintext"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("Config field %q suggests the relay takes key material", f)
			}
		}
	}
}

// configFieldNames 是 Config 的字段名。
func configFieldNames() []string {
	var out []string
	rt := reflect.TypeOf(Config{})
	for i := 0; i < rt.NumField(); i++ {
		out = append(out, rt.Field(i).Name)
	}
	return out
}
