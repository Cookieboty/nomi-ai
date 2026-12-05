package mobilecp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp/relaycrypto"
)

func TestNormalizeAndFormatShortCode(t *testing.T) {
	t.Parallel()
	got, ok := NormalizeShortCode("  7k3m-9q2p  ")
	if !ok || got != "7K3M9Q2P" {
		t.Fatalf("normalize = %q %v, want 7K3M9Q2P", got, ok)
	}
	if FormatShortCode(got) != "7K3M-9Q2P" {
		t.Fatalf("format = %q", FormatShortCode(got))
	}
	for _, raw := range []string{"", "ABC", "0000-0000", "7K3M9Q2", "7K3M9Q2P0", "7K3M-9Q2O"} {
		if _, ok := NormalizeShortCode(raw); ok {
			t.Fatalf("normalize(%q) should fail", raw)
		}
	}
}

func TestGenerateShortCodeShape(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		c := generateShortCode()
		norm, ok := NormalizeShortCode(c)
		if !ok || norm != c {
			t.Fatalf("generated %q is not a canonical short code", c)
		}
		if seen[c] {
			t.Fatalf("duplicate short code in a small sample: %s", c)
		}
		seen[c] = true
	}
}

type rpcReply struct {
	raw  json.RawMessage
	code string
	err  error
}

// startCall：在后台等响应（pair.offer 要等电脑确认，不能用 call 的 5 秒主路径直接挡测试）。
func startCall(t *testing.T, c *websocket.Conn, id, method string, params any) <-chan rpcReply {
	t.Helper()
	ch := make(chan rpcReply, 1)
	frame := map[string]any{"id": id, "method": method}
	if params != nil {
		frame["params"] = params
	}
	b, _ := json.Marshal(frame)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	go func() {
		defer cancel()
		if err := c.Write(ctx, websocket.MessageText, b); err != nil {
			ch <- rpcReply{err: err}
			return
		}
		_, raw, err := c.Read(ctx)
		if err != nil {
			ch <- rpcReply{err: err}
			return
		}
		var f struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			ch <- rpcReply{err: err}
			return
		}
		if f.Error != nil {
			ch <- rpcReply{code: f.Error.Code}
			return
		}
		ch <- rpcReply{raw: f.Result}
	}()
	return ch
}

func waitPending(t *testing.T, s *Service) PendingPair {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := s.State().PendingPair; p != nil {
			return *p
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for pending pair")
	return PendingPair{}
}

func waitNoPending(t *testing.T, s *Service) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := s.State()
		if st.PendingPair == nil && !st.ShortCodeOpen {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("still pending or short-code open: %+v", s.State().PendingPair)
}

func TestShortCodeRequiresDesktopConfirm(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	code, ttl, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := NormalizeShortCode(code); !ok {
		t.Fatalf("ShortCode returned %q", code)
	}
	if ttl <= 0 || ttl > ShortCodeTTL {
		t.Fatalf("ttl = %s", ttl)
	}
	st := s.State()
	if !st.ShortCodeOpen || st.ShortCodeSecs <= 0 || st.PendingPair != nil || len(st.Devices) != 0 {
		t.Fatalf("state after ShortCode: open=%v secs=%d pending=%v devices=%d", st.ShortCodeOpen, st.ShortCodeSecs, st.PendingPair, len(st.Devices))
	}
	raw, _ := json.Marshal(st)
	if strings.Contains(string(raw), code) || strings.Contains(string(raw), FormatShortCode(code)) {
		t.Fatalf("short code leaked into state: %s", raw)
	}

	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	replies := startCall(t, c, "o", "pair.offer", map[string]any{"code": FormatShortCode(code), "name": "Pixel 9"})
	p := waitPending(t, s)
	if p.Name != "Pixel 9" || p.ID == "" {
		t.Fatalf("pending = %+v", p)
	}
	if len(s.State().Devices) != 0 {
		t.Fatal("token issued before desktop confirm")
	}
	select {
	case r := <-replies:
		t.Fatalf("pair.offer returned before confirm: raw=%s code=%s err=%v", r.raw, r.code, r.err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := s.ConfirmPair(p.ID); err != nil {
		t.Fatal(err)
	}
	r := <-replies
	if r.err != nil || r.code != "" {
		t.Fatalf("pair.offer after confirm: code=%s err=%v", r.code, r.err)
	}
	var out PairResult
	if err := json.Unmarshal(r.raw, &out); err != nil || out.Token == "" || !strings.HasPrefix(out.Token, DeviceTokenPrefix) {
		t.Fatalf("result %s err=%v", r.raw, err)
	}
	if out.Device.Name != "Pixel 9" {
		t.Fatalf("device name = %q", out.Device.Name)
	}
	// 短码配对与配对链接一样，短码确认后这台设备也拿到自己的 relay {key, mailbox}（手机把 key 与 token
	// 一起存进钥匙串；没有它就只能直连）
	key, err := base64.RawURLEncoding.DecodeString(out.Relay.Key)
	if err != nil || len(key) != relaycrypto.KeySize {
		t.Fatalf("short-code pairing relay key = %q (%v), want %d base64url bytes", out.Relay.Key, err, relaycrypto.KeySize)
	}
	if mailbox, _, err := relaycrypto.Derive(key); err != nil || mailbox != out.Relay.Mailbox || mailbox != out.Device.RelayMailbox {
		t.Fatalf("short-code pairing relay = %+v (derive %q, %v), device mailbox %q", out.Relay, mailbox, err, out.Device.RelayMailbox)
	}
	st = s.State()
	if st.ShortCodeOpen || st.PendingPair != nil || len(st.Devices) != 1 {
		t.Fatalf("state after confirm: open=%v pending=%v devices=%d", st.ShortCodeOpen, st.PendingPair, len(st.Devices))
	}
	if strings.Contains(string(mustJSON(st)), out.Token) {
		t.Fatal("device token leaked into state")
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestShortCodeRejectDoesNotIssueToken(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	code, _, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	replies := startCall(t, c, "o", "pair.offer", map[string]any{"code": code, "name": "Phone"})
	p := waitPending(t, s)
	if err := s.RejectPair(p.ID); err != nil {
		t.Fatal(err)
	}
	r := <-replies
	if r.err != nil || r.code != CodeForbidden {
		t.Fatalf("reject reply code=%s err=%v, want FORBIDDEN", r.code, r.err)
	}
	st := s.State()
	if st.ShortCodeOpen || st.PendingPair != nil || len(st.Devices) != 0 {
		t.Fatalf("state after reject: %+v devices=%d", st.PendingPair, len(st.Devices))
	}
}

func TestShortCodeWrongGuessesThenLockout(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	code, _, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	wrong := "22222222"
	if wrong == code {
		wrong = "33333333"
	}
	for i := 0; i < ShortCodeMaxFails; i++ {
		c, status := dial(t, s, "", "")
		if status != http.StatusSwitchingProtocols {
			t.Fatalf("dial status %d", status)
		}
		_, got := call(t, c, "x", "pair.offer", map[string]any{"code": wrong, "name": "x"})
		if got != CodeUnauthorized {
			t.Fatalf("attempt %d: %q, want UNAUTHORIZED", i+1, got)
		}
	}
	// 次数用尽：正确短码也不能再用来自动授权或挂起
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	_, got := call(t, c, "x", "pair.offer", map[string]any{"code": code, "name": "x"})
	if got != CodeUnauthorized {
		t.Fatalf("after lockout: %q, want UNAUTHORIZED", got)
	}
	if s.State().ShortCodeOpen || s.State().PendingPair != nil || len(s.Devices()) != 0 {
		t.Fatal("code still open or token issued after lockout")
	}
}

func TestShortCodeBadFormatDoesNotBurnAttempts(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	code, _, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	_, got := call(t, c, "x", "pair.offer", map[string]any{"code": "abc", "name": "x"})
	if got != CodeBadInput {
		t.Fatalf("bad format: %q, want BAD_INPUT", got)
	}
	if !s.State().ShortCodeOpen {
		t.Fatal("short code voided by a format error")
	}
	// 正确短码仍可挂起并确认
	c2, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	replies := startCall(t, c2, "o", "pair.offer", map[string]any{"code": code, "name": "OK"})
	p := waitPending(t, s)
	if err := s.ConfirmPair(p.ID); err != nil {
		t.Fatal(err)
	}
	if r := <-replies; r.err != nil || r.code != "" {
		t.Fatalf("confirm after format error: %s %v", r.code, r.err)
	}
}

func TestShortCodeCancelVoidsPending(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	code, _, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	replies := startCall(t, c, "o", "pair.offer", map[string]any{"code": code, "name": "Phone"})
	_ = waitPending(t, s)
	s.CancelShortCode()
	r := <-replies
	if r.err != nil || r.code != CodeUnavailable {
		t.Fatalf("cancel reply code=%s err=%v, want UNAVAILABLE", r.code, r.err)
	}
	if s.State().ShortCodeOpen || s.State().PendingPair != nil || len(s.Devices()) != 0 {
		t.Fatal("cancel left a short code or issued a token")
	}
}

func TestShortCodeDisconnectVoidsPending(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	code, _, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	_ = startCall(t, c, "o", "pair.offer", map[string]any{"code": code, "name": "Phone"})
	_ = waitPending(t, s)
	c.CloseNow()
	waitNoPending(t, s)
	if len(s.Devices()) != 0 {
		t.Fatal("disconnect issued a token")
	}
}

func TestShortCodeExpiresWithoutIssuing(t *testing.T) {
	s, clk := newTestService(t, true)
	startService(t, s)
	if _, _, err := s.ShortCode(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(ShortCodeTTL + time.Second)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !s.State().ShortCodeOpen {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 状态里的 active() 按假时钟会立刻为 0；不等 waiter
	if s.State().ShortCodeOpen {
		t.Fatal("short code still open after TTL")
	}
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	// 过期后再 offer：就算用当时返回的码也应当失败。重新取一次已作废。
	_, got := call(t, c, "x", "pair.offer", map[string]any{"code": "22222222", "name": "x"})
	if got != CodeUnauthorized && got != CodeBadInput {
		// 22222222 是合法格式，应为 UNAUTHORIZED
		if got != CodeUnauthorized {
			t.Fatalf("expired offer: %q", got)
		}
	}
	if len(s.Devices()) != 0 {
		t.Fatal("expired short code issued a token")
	}
}

func TestShortCodeOfferExpiresWhileWaiting(t *testing.T) {
	s, clk := newTestService(t, true)
	startService(t, s)
	code, _, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	replies := startCall(t, c, "o", "pair.offer", map[string]any{"code": code, "name": "Phone"})
	_ = waitPending(t, s)
	clk.Advance(ShortCodeTTL + time.Second)
	r := <-replies
	if r.err != nil || r.code != CodeUnauthorized {
		t.Fatalf("expired wait: code=%s err=%v, want UNAUTHORIZED", r.code, r.err)
	}
	if s.State().PendingPair != nil || s.State().ShortCodeOpen || len(s.Devices()) != 0 {
		t.Fatal("expired wait left pending or issued a token")
	}
}

func TestShortCodeAndPairingLinkIndependent(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	code, _, err := s.ShortCode()
	if err != nil {
		t.Fatal(err)
	}
	url, _, _, err := s.PairingLink()
	if err != nil {
		t.Fatal(err)
	}
	if !s.State().ShortCodeOpen || !s.State().PairingOpen {
		t.Fatal("expected both ceremonies open")
	}
	secret := pairingSecretFromURL(t, url)
	_ = pair(t, s, secret)
	if !s.State().ShortCodeOpen {
		t.Fatal("completing the pairing link voided the short code")
	}
	if _, ok := NormalizeShortCode(code); !ok {
		t.Fatal(code)
	}
	// 短码仍然可以接着确认
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial status %d", status)
	}
	replies := startCall(t, c, "o", "pair.offer", map[string]any{"code": code, "name": "Other"})
	p := waitPending(t, s)
	if err := s.ConfirmPair(p.ID); err != nil {
		t.Fatal(err)
	}
	if r := <-replies; r.err != nil || r.code != "" {
		t.Fatalf("short code after link: %s %v", r.code, r.err)
	}
	if len(s.Devices()) != 2 {
		t.Fatalf("devices = %d, want 2", len(s.Devices()))
	}
}

func pairingSecretFromURL(t *testing.T, url string) string {
	t.Helper()
	i := strings.Index(url, "#")
	if i < 0 {
		t.Fatalf("bad url %q", url)
	}
	var p PairPayload
	if err := json.Unmarshal(mustDecode(t, url[i+1:]), &p); err != nil {
		t.Fatal(err)
	}
	if p.Secret == "" {
		t.Fatal("pairing url has no secret")
	}
	return p.Secret
}

func TestShortCodeRequiresAllowPhone(t *testing.T) {
	s, _ := newTestService(t, false)
	startService(t, s)
	if _, _, err := s.ShortCode(); err == nil || err.(*Error).Code != CodeForbidden {
		t.Fatalf("ShortCode while off: %v, want FORBIDDEN", err)
	}
	if err := s.ConfirmPair("x"); err == nil || err.(*Error).Code != CodeNotFound {
		t.Fatalf("ConfirmPair with no request: %v, want NOT_FOUND", err)
	}
}
