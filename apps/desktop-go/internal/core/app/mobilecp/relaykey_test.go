package mobilecp

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp/relaycrypto"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// 可选中继（默认关闭）切片 2：配对时生成每台设备的 relayKey。

func TestPairCompleteReturnsRelayCredential(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))

	if out.Relay.Key == "" || out.Relay.Mailbox == "" {
		t.Fatalf("pair.complete must return relay {key, mailbox}: %+v", out.Relay)
	}
	key, err := base64.RawURLEncoding.DecodeString(out.Relay.Key)
	if err != nil || len(key) != relaycrypto.KeySize {
		t.Fatalf("relay key must be %d base64url bytes: %v", relaycrypto.KeySize, err)
	}
	mailbox, auth, err := relaycrypto.Derive(key)
	if err != nil {
		t.Fatal(err)
	}
	if out.Relay.Mailbox != mailbox {
		t.Fatalf("mailbox = %q, want Derive(key) = %q", out.Relay.Mailbox, mailbox)
	}
	if out.Device.RelayMailbox != mailbox {
		t.Fatalf("device.relayMailbox = %q, want %q", out.Device.RelayMailbox, mailbox)
	}

	// relayKey 明文在钥匙串里，条目名 mobile-control-relay:<id>
	got, err := keyring.Get(hostports.GoProductName, keyringRelayAccount(out.Device.ID))
	if err != nil || got != out.Relay.Key {
		t.Fatalf("keychain relay entry: %q, %v", got, err)
	}

	// devices.json 只有公开的 relayMailbox：没有 relayKey、没有 relayAuth
	raw, err := os.ReadFile(filepath.Join(s.dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for name, secret := range map[string]string{"relayKey": out.Relay.Key, "relayAuth": auth, "token": out.Token} {
		if strings.Contains(text, secret) {
			t.Fatalf("devices.json leaks %s", name)
		}
		if b, _ := base64.RawURLEncoding.DecodeString(out.Relay.Key); len(b) > 0 && strings.Contains(text, string(b)) {
			t.Fatalf("devices.json leaks raw relayKey bytes")
		}
	}
	var f devicesFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Devices) != 1 || f.Devices[0].RelayMailbox != mailbox {
		t.Fatalf("devices.json relayMailbox = %+v, want %q", f.Devices, mailbox)
	}

	// 两台设备两把不同的 key
	other := pair(t, s, decodeSecret(t, s))
	if other.Relay.Key == out.Relay.Key {
		t.Fatal("each device must get its own relay key")
	}
}

func TestRevokeDeletesRelayKey(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	a := pair(t, s, decodeSecret(t, s))
	b := pair(t, s, decodeSecret(t, s))

	if err := s.RevokeDevice(a.Device.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringRelayAccount(a.Device.ID)); err == nil {
		t.Fatal("revoke must delete the relay key")
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringRelayAccount(b.Device.ID)); err != nil {
		t.Fatal("revoking A must keep B's relay key")
	}
	// 手机撤自己（devices.revoke）
	c, status := dial(t, s, b.Token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("B dial %d", status)
	}
	if _, code := call(t, c, "1", "devices.revoke", map[string]any{"id": b.Device.ID}); code != "" {
		t.Fatalf("self revoke: %q", code)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringRelayAccount(b.Device.ID)); err == nil {
		t.Fatal("self revoke must delete the relay key")
	}
}

func TestRevokeAllDeletesRelayKeys(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	a := pair(t, s, decodeSecret(t, s))
	b := pair(t, s, decodeSecret(t, s))

	s.devices.revokeAll()
	if n := len(s.devices.list()); n != 0 {
		t.Fatalf("devices after revokeAll = %d", n)
	}
	for _, dev := range []PairResult{a, b} {
		if _, err := keyring.Get(hostports.GoProductName, keyringRelayAccount(dev.Device.ID)); err == nil {
			t.Fatalf("revokeAll must delete device %s's relay key", dev.Device.ID)
		}
		if _, err := keyring.Get(hostports.GoProductName, keyringAccount(dev.Device.ID)); err == nil {
			t.Fatalf("revokeAll must delete device %s's token", dev.Device.ID)
		}
	}
}

// 本切片之前配的对：devices.json 里没有 relayMailbox（键都不存在），设备照常用 token 认证。
func TestOldDeviceRecordWithoutRelayMailboxStillAuthenticates(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	a := pair(t, s, decodeSecret(t, s))

	path := filepath.Join(s.dir, "devices.json")
	var f devicesFile
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	// 去掉 relayMailbox：模拟旧版本的 devices.json
	var old map[string]any
	_ = json.Unmarshal(raw, &old)
	recs := old["devices"].([]any)
	delete(recs[0].(map[string]any), "relayMailbox")
	rewritten, _ := json.Marshal(old)
	if err := os.WriteFile(path, rewritten, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(hostports.GoProductName, keyringAccount(a.Device.ID)); err != nil {
		t.Fatalf("token keychain entry: %v", err)
	}

	// 重新从磁盘加载（和重启一样）
	store := newDeviceStore(path, s.now)
	dev, ok := store.authenticate(a.Token)
	if !ok || dev.ID != a.Device.ID {
		t.Fatalf("old record must authenticate: %+v %v", dev, ok)
	}
	if dev.RelayMailbox != "" {
		t.Fatalf("old record has no mailbox: %q", dev.RelayMailbox)
	}
}
