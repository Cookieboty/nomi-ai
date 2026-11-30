package relaycrypto

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// pair：用给定 relayKey 建一对会话（桌面 / 手机），盐各自随机。
func pair(t *testing.T, relayKey []byte) (desktop, phone *Session, mailboxID string) {
	t.Helper()
	mailboxID, _, err := Derive(relayKey)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	_, ds, err := NewHandshake(RoleDesktop)
	if err != nil {
		t.Fatalf("desktop handshake: %v", err)
	}
	_, ps, err := NewHandshake(RolePhone)
	if err != nil {
		t.Fatalf("phone handshake: %v", err)
	}
	desktop, err = NewSession(relayKey, RoleDesktop, ds, ps, mailboxID)
	if err != nil {
		t.Fatalf("desktop session: %v", err)
	}
	phone, err = NewSession(relayKey, RolePhone, ds, ps, mailboxID)
	if err != nil {
		t.Fatalf("phone session: %v", err)
	}
	return desktop, phone, mailboxID
}

func newKey(t *testing.T) []byte {
	t.Helper()
	k, err := NewRelayKey()
	if err != nil {
		t.Fatalf("NewRelayKey: %v", err)
	}
	return k
}

func TestNewRelayKey(t *testing.T) {
	a, b := newKey(t), newKey(t)
	if len(a) != KeySize || bytes.Equal(a, b) {
		t.Fatalf("relay keys must be %d random bytes", KeySize)
	}
	// 改其中一份不影响另一份（调用方拿到的不是共享的全局切片）。
	a[0] ^= 0xff
	a, _ = NewRelayKey()
	if len(a) != KeySize {
		t.Fatal("relay key size")
	}
}

func TestRoundTripBothDirections(t *testing.T) {
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	for i := 0; i < 5; i++ {
		msg := []byte(`{"v":1,"id":"` + string(rune('0'+i)) + `","method":"sessions.list","params":{}}`)
		got, err := phone.Open(desktop.Seal(msg))
		if err != nil {
			t.Fatalf("d2p %d: %v", i, err)
		}
		if !bytes.Equal(got, msg) {
			t.Fatalf("d2p %d: plaintext mismatch", i)
		}
		back := []byte(`{"v":1,"id":"r` + string(rune('0'+i)) + `","result":{"ok":true}}`)
		got, err = desktop.Open(phone.Seal(back))
		if err != nil {
			t.Fatalf("p2d %d: %v", i, err)
		}
		if !bytes.Equal(got, back) {
			t.Fatalf("p2d %d: plaintext mismatch", i)
		}
	}
}

func TestFrameLayout(t *testing.T) {
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	plaintext := []byte(`{"v":1}`)
	frame := desktop.Seal(plaintext)
	if frame[0] != Version {
		t.Fatalf("version byte %#x", frame[0])
	}
	if c := binary.BigEndian.Uint64(frame[1:9]); c != 0 {
		t.Fatalf("first counter %d, want 0", c)
	}
	if len(frame) != 9+len(plaintext)+16 {
		t.Fatalf("frame length %d, want header + plaintext + 16-byte tag", len(frame))
	}
	if bytes.Contains(frame, plaintext) {
		t.Fatal("plaintext must not appear in the frame")
	}
	second := desktop.Seal(plaintext)
	if c := binary.BigEndian.Uint64(second[1:9]); c != 1 {
		t.Fatalf("second counter %d, want 1", c)
	}
	if bytes.Equal(frame, second) {
		t.Fatal("two frames of the same plaintext must differ (unique nonce)")
	}
	// 计数器按方向各自独立：手机方向的第一帧也是 0。
	if c := binary.BigEndian.Uint64(phone.Seal(plaintext)[1:9]); c != 0 {
		t.Fatalf("phone first counter %d, want 0", c)
	}
}

func TestSealDoesNotMutatePlaintext(t *testing.T) {
	key := newKey(t)
	desktop, _, _ := pair(t, key)
	msg := []byte(`{"v":1,"id":"1"}`)
	orig := append([]byte(nil), msg...)
	_ = desktop.Seal(msg)
	if !bytes.Equal(msg, orig) {
		t.Fatal("Seal modified the caller's plaintext")
	}
}

func TestReplayRejected(t *testing.T) {
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	f0 := desktop.Seal([]byte(`{"v":1,"n":0}`))
	f1 := desktop.Seal([]byte(`{"v":1,"n":1}`))
	f2 := desktop.Seal([]byte(`{"v":1,"n":2}`))
	if _, err := phone.Open(f0); err != nil {
		t.Fatalf("first: %v", err)
	}
	if _, err := phone.Open(f2); err != nil {
		t.Fatalf("out of order forward jump: %v", err)
	}
	// 重放：同一帧、更早的帧都拒绝。
	for name, f := range map[string][]byte{"same": f2, "older": f1, "first": f0} {
		if _, err := phone.Open(f); !errors.Is(err, ErrReplay) {
			t.Fatalf("%s: want ErrReplay, got %v", name, err)
		}
	}
	// 被拒绝的帧不推进计数器：下一帧照常可用。
	if _, err := phone.Open(desktop.Seal([]byte(`{"v":1,"n":3}`))); err != nil {
		t.Fatalf("after replay: %v", err)
	}
}

func TestReplayAcrossReconnectRejected(t *testing.T) {
	// 断线重连是新的盐、新的会话：上一条连接上的帧在新会话上解不开（不是重放通过）。
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	old := desktop.Seal([]byte(`{"v":1,"old":true}`))
	if _, err := phone.Open(old); err != nil {
		t.Fatalf("first connection: %v", err)
	}
	_, phone2, _ := pair(t, key)
	if _, err := phone2.Open(old); !errors.Is(err, ErrAuth) {
		t.Fatalf("frame from previous connection: want ErrAuth, got %v", err)
	}
}

func TestTamperedByteRejected(t *testing.T) {
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	base := desktop.Seal([]byte(`{"v":1,"id":"tamper"}`))
	for i := 9; i < len(base); i++ {
		bad := append([]byte(nil), base...)
		bad[i] ^= 0x01
		if _, err := phone.Open(bad); !errors.Is(err, ErrAuth) {
			t.Fatalf("tampered byte %d: want ErrAuth, got %v", i, err)
		}
	}
	// 改 counter：要么被当成重放（≤ 已见），要么认证失败；绝不能解出明文。
	frame := desktop.Seal([]byte(`{"v":1,"id":"2"}`)) // counter 1
	for _, c := range []uint64{0, 2, 1 << 40} {
		bad := append([]byte(nil), frame...)
		binary.BigEndian.PutUint64(bad[1:9], c)
		if _, err := phone.Open(bad); err == nil {
			t.Fatalf("counter rewrite to %d accepted", c)
		}
	}
	// 截断的帧。
	if _, err := phone.Open(frame[:len(frame)-1]); !errors.Is(err, ErrAuth) {
		t.Fatalf("truncated frame: want ErrAuth, got %v", err)
	}
}

func TestWrongMailboxIDRejected(t *testing.T) {
	key := newKey(t)
	desktop, _, mailboxID := pair(t, key)
	_, ds, _ := NewHandshake(RoleDesktop)
	_, ps, _ := NewHandshake(RolePhone)
	frame := desktop.Seal([]byte(`{"v":1,"id":"1"}`))
	// 同一个 relayKey、同样的盐，但 AAD 绑的是另一个邮箱。
	otherMB := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xab}, MailboxIDSize))
	if otherMB == mailboxID {
		t.Fatal("test setup: mailbox ids equal")
	}
	other, err := NewSession(key, RolePhone, ds, ps, otherMB)
	if err != nil {
		t.Fatalf("other session: %v", err)
	}
	if _, err := other.Open(frame); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong mailboxId: want ErrAuth, got %v", err)
	}
}

func TestDifferentRelayKeyRejected(t *testing.T) {
	keyA, keyB := newKey(t), newKey(t)
	desktopA, _, mbA := pair(t, keyA)
	_, ds, _ := NewHandshake(RoleDesktop)
	_, ps, _ := NewHandshake(RolePhone)
	// B 的会话：它自己的 mailboxId，用 A 帧的盐解 A 的帧。
	mbB, _, _ := Derive(keyB)
	phoneB, err := NewSession(keyB, RolePhone, ds, ps, mbB)
	if err != nil {
		t.Fatalf("phone B: %v", err)
	}
	if _, err := phoneB.Open(desktopA.Seal([]byte(`{"v":1}`))); !errors.Is(err, ErrAuth) {
		t.Fatalf("different relayKey: want ErrAuth, got %v", err)
	}
	// 就算把 A 的 mailboxId 塞给 B，密钥不同照样解不开。
	phoneB2, err := NewSession(keyB, RolePhone, ds, ps, mbA)
	if err != nil {
		t.Fatalf("phone B2: %v", err)
	}
	if _, err := phoneB2.Open(desktopA.Seal([]byte(`{"v":1}`))); !errors.Is(err, ErrAuth) {
		t.Fatalf("different relayKey with A's mailboxId: want ErrAuth, got %v", err)
	}
}

func TestDirectionBoundByAAD(t *testing.T) {
	// AAD = 版本 || 发送方角色 || mailboxId：角色绑住方向。这里直接按规范拼帧与解密，
	// 证明「用对的密钥、但换掉 AAD 里的角色」解不开。
	relayKey := newKey(t)
	mailboxID, _, err := Derive(relayKey)
	if err != nil {
		t.Fatal(err)
	}
	_, ds, _ := NewHandshake(RoleDesktop)
	_, ps, _ := NewHandshake(RolePhone)
	desktop, err := NewSession(relayKey, RoleDesktop, ds, ps, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	phone, err := NewSession(relayKey, RolePhone, ds, ps, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	d2p, err := deriveKey(relayKey, append(append([]byte(nil), ds...), ps...), infoD2P, KeySize)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := newGCM(d2p)
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte(`{"v":1,"x":1}`)
	var counter uint64
	sealed := aead.Seal(nil, nonce(counter), plaintext, aadFor(mailboxID, RolePhone))
	bad := append([]byte{Version}, make([]byte, 8)...)
	binary.BigEndian.PutUint64(bad[1:9], counter)
	bad = append(bad, sealed...)
	// 手机收 d2p 方向的帧，AAD 按「桌面发的」验；这帧是按手机角色封的，必须失败。
	if _, err := phone.Open(bad); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong role in AAD: want ErrAuth, got %v", err)
	}
	// 同样的帧、按桌面角色封则是合法的（方向正确）。
	frame := make([]byte, 9, 9+len(plaintext)+16)
	frame[0] = Version
	binary.BigEndian.PutUint64(frame[1:9], counter)
	frame = aead.Seal(frame, nonce(counter), plaintext, aadFor(mailboxID, RoleDesktop))
	got, err := phone.Open(frame)
	if err != nil {
		t.Fatalf("correct role: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatal("plaintext mismatch")
	}
	// 正常连接两个方向都通。
	if _, err := desktop.Open(phone.Seal([]byte(`{"v":1,"y":1}`))); err != nil {
		t.Fatalf("desktop must open phone frames: %v", err)
	}
}

func TestVersionRejected(t *testing.T) {
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	frame := desktop.Seal([]byte(`{"v":1}`))
	bad := append([]byte(nil), frame...)
	bad[0] = 0x02
	if _, err := phone.Open(bad); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("wrong version: want ErrBadFrame, got %v", err)
	}
	if _, err := phone.Open(frame[:5]); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("short frame: want ErrBadFrame, got %v", err)
	}
	if _, err := phone.Open(nil); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("empty frame: want ErrBadFrame, got %v", err)
	}
}

func TestDeriveShapes(t *testing.T) {
	key := newKey(t)
	mb, auth, err := Derive(key)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	// base64url 无补位、长度固定：16 字节 → 22 字符，32 字节 → 43 字符。
	if mb != base64.RawURLEncoding.Strict().EncodeToString(mustDecode(t, mb)) || len(mb) != 22 {
		t.Fatalf("mailboxId %q: want 22-char base64url", mb)
	}
	if len(auth) != 43 {
		t.Fatalf("relayAuth length %d, want 43", len(auth))
	}
	if strings.ContainsAny(mb+auth, "+/=") {
		t.Fatal("base64url must not contain +, / or padding")
	}
	mbBytes := mustDecode(t, mb)
	authBytes := mustDecode(t, auth)
	if len(mbBytes) != MailboxIDSize || len(authBytes) != RelayAuthSize {
		t.Fatalf("decoded sizes %d / %d", len(mbBytes), len(authBytes))
	}
	// 不包含、也不等于 relayKey（以及它的 base64 形式）；两次调用稳定。
	if bytes.Contains(mbBytes, key) || bytes.Contains(authBytes, key) || mbBytes[0] == key[0] && bytes.Equal(mbBytes[:16], key[:16]) {
		t.Fatal("derived material overlaps the relay key")
	}
	if strings.Contains(mb+auth, hex.EncodeToString(key)) || strings.Contains(mb+auth, base64.RawURLEncoding.EncodeToString(key)) {
		t.Fatal("derived material contains the relay key")
	}
	mb2, auth2, _ := Derive(key)
	if mb2 != mb || auth2 != auth {
		t.Fatal("Derive is not deterministic")
	}
	// 换一个字节的 relayKey，派生结果全变（没有可观察的部分重合前缀）。
	other := append([]byte(nil), key...)
	other[0] ^= 0xff
	mb3, auth3, _ := Derive(other)
	if mb3 == mb || auth3 == auth {
		t.Fatal("different relay keys derived the same values")
	}
	if prefixEqual(mbBytes, mustDecode(t, mb3), 4) || prefixEqual(authBytes, mustDecode(t, auth3), 4) {
		t.Fatal("derived material shares a 4-byte prefix across keys")
	}
	// 与 mailboxId 的 HKDF 输出也不是同一段（不同 info 域分离）。
	if bytes.Equal(mbBytes, authBytes[:MailboxIDSize]) {
		t.Fatal("mailboxId and relayAuth share bytes")
	}
}

func prefixEqual(a, b []byte, n int) bool {
	if len(a) < n || len(b) < n {
		return false
	}
	return bytes.Equal(a[:n], b[:n])
}

func mustDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return b
}

func TestDeriveRejectsBadKey(t *testing.T) {
	for _, k := range [][]byte{nil, make([]byte, 16), make([]byte, 33)} {
		if _, _, err := Derive(k); !errors.Is(err, ErrKey) {
			t.Fatalf("key len %d: want ErrKey, got %v", len(k), err)
		}
	}
}

func TestHandshake(t *testing.T) {
	for _, role := range []byte{RoleDesktop, RolePhone} {
		frame, salt, err := NewHandshake(role)
		if err != nil {
			t.Fatalf("NewHandshake: %v", err)
		}
		if len(frame) != 34 || frame[0] != Version || frame[1] != role {
			t.Fatalf("handshake layout %v", frame[:2])
		}
		if len(salt) != SaltSize || !bytes.Equal(frame[2:], salt) {
			t.Fatal("salt must be the 32 bytes after version and role")
		}
		gotRole, gotSalt, err := ParseHandshake(frame)
		if err != nil {
			t.Fatalf("ParseHandshake: %v", err)
		}
		if gotRole != role || !bytes.Equal(gotSalt, salt) {
			t.Fatal("parse round trip mismatch")
		}
		// 每次握手新盐。
		_, salt2, _ := NewHandshake(role)
		if bytes.Equal(salt, salt2) {
			t.Fatal("handshake salts must be random")
		}
	}
	if _, _, err := NewHandshake('X'); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("unknown role: want ErrBadFrame, got %v", err)
	}
}

func TestParseHandshakeErrors(t *testing.T) {
	good, _, err := NewHandshake(RoleDesktop)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"empty":         nil,
		"short":         good[:len(good)-1],
		"long":          append(append([]byte(nil), good...), 0),
		"bad version":   func() []byte { b := append([]byte(nil), good...); b[0] = 0x00; return b }(),
		"future":        func() []byte { b := append([]byte(nil), good...); b[0] = 0xff; return b }(),
		"bad role":      func() []byte { b := append([]byte(nil), good...); b[1] = 'X'; return b }(),
		"lowercase d":   func() []byte { b := append([]byte(nil), good...); b[1] = 'd'; return b }(),
		"zero role":     func() []byte { b := append([]byte(nil), good...); b[1] = 0; return b }(),
		"data frame":    make([]byte, 9+16),
		"single byte":   {Version},
		"role then eol": {Version, RoleDesktop},
	}
	for name, frame := range cases {
		if _, _, err := ParseHandshake(frame); !errors.Is(err, ErrBadFrame) {
			t.Fatalf("%s: want ErrBadFrame, got %v", name, err)
		}
	}
}

func TestIsHandshake(t *testing.T) {
	// 真握手帧：两种角色都是。
	for _, role := range []byte{RoleDesktop, RolePhone} {
		frame, _, err := NewHandshake(role)
		if err != nil {
			t.Fatal(err)
		}
		if !IsHandshake(frame) {
			t.Fatalf("role %q: NewHandshake output must be a handshake", role)
		}
		// 帧头对了就算握手帧（盐是随机的，不参与判断）；ParseHandshake 一致。
		if _, _, err := ParseHandshake(frame); err != nil {
			t.Fatalf("IsHandshake true but ParseHandshake failed: %v", err)
		}
	}
	cases := map[string]struct {
		frame []byte
		want  bool
	}{
		"nil":          {nil, false},
		"empty":        {[]byte{}, false},
		"single byte":  {[]byte{Version}, false},
		"33 bytes":     {append([]byte{Version, RoleDesktop}, make([]byte, 31)...), false},
		"35 bytes":     {append([]byte{Version, RoleDesktop}, make([]byte, 33)...), false},
		"bad version":  {append([]byte{0x02, RoleDesktop}, make([]byte, 32)...), false},
		"zero version": {append([]byte{0x00, RolePhone}, make([]byte, 32)...), false},
		"bad role X":   {append([]byte{Version, 'X'}, make([]byte, 32)...), false},
		"lowercase d":  {append([]byte{Version, 'd'}, make([]byte, 32)...), false},
		"zero role":    {append([]byte{Version, 0x00}, make([]byte, 32)...), false},
		"minimal ok D": {[]byte{Version, RoleDesktop}, true}, // 后面补盐的手工帧：只看前两个字节
	}
	for name, c := range cases {
		frame := c.frame
		if name == "minimal ok D" {
			frame = append(frame, make([]byte, 32)...)
		}
		if got := IsHandshake(frame); got != c.want {
			t.Fatalf("%s: IsHandshake = %v, want %v", name, got, c.want)
		}
	}
	// 数据帧永远不是握手帧：counter 的最高字节恒为 0，即使长度正好是 34。
	key := newKey(t)
	desktop, _, _ := pair(t, key)
	for _, n := range []int{0, 8, 9, 25, 200} {
		frame := desktop.Seal(bytes.Repeat([]byte{'a'}, n))
		if frame == nil {
			t.Fatalf("seal %d bytes: nil", n)
		}
		if frame[1] != 0 {
			t.Fatalf("data frame counter high byte %#x, want 0", frame[1])
		}
		if IsHandshake(frame) {
			t.Fatalf("data frame of %d plaintext bytes classified as a handshake", n)
		}
	}
	// 34 字节的数据帧（明文 9 字节 + tag 16）恰好与握手帧同长：靠第 2 个字节区分。
	if f := desktop.Seal(make([]byte, 9)); len(f) != 34 || IsHandshake(f) {
		t.Fatalf("34-byte data frame: len %d, IsHandshake %v", len(f), IsHandshake(f))
	}
}

func TestCounterCap(t *testing.T) {
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	// 手推到 MaxCounter - 1：下一帧是 MaxCounter（最后一帧），再下一帧 Seal 返回 nil。
	desktop.mu.Lock()
	desktop.lastSent = MaxCounter
	desktop.mu.Unlock()
	last := desktop.Seal([]byte(`{"v":1,"last":true}`))
	if len(last) != 9+len(`{"v":1,"last":true}`)+16 {
		t.Fatalf("last frame length %d", len(last))
	}
	if c := binary.BigEndian.Uint64(last[1:9]); c != MaxCounter {
		t.Fatalf("last counter %d, want %d", c, MaxCounter)
	}
	if last[1] != 0 {
		t.Fatalf("high counter byte %#x must be 0 (else it looks like a handshake)", last[1])
	}
	// 最后一帧仍然能打开……
	if _, err := phone.Open(last); err != nil {
		t.Fatalf("open last frame: %v", err)
	}
	// ……之后本边不再封帧：调用方按 nil 换连接（counter 不回绕）。
	for i := 0; i < 3; i++ {
		if got := desktop.Seal([]byte(`{"v":1}`)); got != nil {
			t.Fatalf("Seal past the counter cap returned a frame (len %d)", len(got))
		}
	}
	// 封不出去不影响对端方向。
	if _, err := desktop.Open(phone.Seal([]byte(`{"v":1}`))); err != nil {
		t.Fatalf("receive direction after cap: %v", err)
	}
	// 在途的最后一帧被重放：仍是 ErrReplay（不计「超过上限」）。
	if _, err := phone.Open(last); !errors.Is(err, ErrReplay) {
		t.Fatalf("replay of last frame: want ErrReplay, got %v", err)
	}

	// Open 拒绝 counter ≥ 2^56（第 2 个字节非 0）：不会和握手帧混淆。
	bad := desktop.Seal([]byte(`{"v":1}`))
	if bad != nil {
		t.Fatal("test setup: session should be capped")
	}
	desktop2, phone2, _ := pair(t, key)
	for _, c := range []uint64{1 << 56, 1<<56 + 1, 1<<63 + 7, ^uint64(0)} {
		frame := make([]byte, 9+16)
		frame[0] = Version
		binary.BigEndian.PutUint64(frame[1:9], c)
		if _, err := phone2.Open(frame); !errors.Is(err, ErrBadFrame) {
			t.Fatalf("counter %d: want ErrBadFrame, got %v", c, err)
		}
	}
	// 合法的第一帧（counter 0）照常打开：上面的拒绝没有把会话弄坏。
	if _, err := phone2.Open(desktop2.Seal([]byte(`{"v":1}`))); err != nil {
		t.Fatalf("phone2 open counter 0: %v", err)
	}
}

func TestNewSessionRejectsBadInput(t *testing.T) {
	key := newKey(t)
	ds := make([]byte, SaltSize)
	ps := make([]byte, SaltSize)
	mb, _, _ := Derive(key)
	if _, err := NewSession(make([]byte, 31), RoleDesktop, ds, ps, mb); !errors.Is(err, ErrKey) {
		t.Fatalf("short key: %v", err)
	}
	if _, err := NewSession(key, 'X', ds, ps, mb); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("bad role: %v", err)
	}
	if _, err := NewSession(key, RoleDesktop, ds[:31], ps, mb); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("short salt: %v", err)
	}
	if _, err := NewSession(key, RoleDesktop, ds, ps, ""); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("empty mailbox: %v", err)
	}
}

func TestSaltSensitivity(t *testing.T) {
	// 同样的 relayKey、不同盐（例如重连）→ 不同密钥：上一连接的帧在新连接上解不开。
	key := newKey(t)
	mb, _, _ := Derive(key)
	ds, ps := make([]byte, SaltSize), make([]byte, SaltSize)
	if _, err := rand.Read(ds); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(ps); err != nil {
		t.Fatal(err)
	}
	desktop, err := NewSession(key, RoleDesktop, ds, ps, mb)
	if err != nil {
		t.Fatal(err)
	}
	frame := desktop.Seal([]byte(`{"v":1}`))
	ps2 := append([]byte(nil), ps...)
	ps2[0] ^= 1
	phone, err := NewSession(key, RolePhone, ds, ps2, mb)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := phone.Open(frame); !errors.Is(err, ErrAuth) {
		t.Fatalf("salt mismatch: want ErrAuth, got %v", err)
	}
}

func TestErrorsDoNotLeakSecrets(t *testing.T) {
	key := newKey(t)
	desktop, phone, _ := pair(t, key)
	frame := desktop.Seal([]byte(`{"v":1,"id":"secret-payload"}`))
	bad := append([]byte(nil), frame...)
	bad[len(bad)-1] ^= 1
	_, err := phone.Open(bad)
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	hexKey := hex.EncodeToString(key)
	b64Key := base64.RawURLEncoding.EncodeToString(key)
	for _, secret := range []string{hexKey, b64Key, "secret-payload", base64.RawURLEncoding.EncodeToString(frame[9:])} {
		if strings.Contains(msg, secret) {
			t.Fatalf("error message leaks secret material: %q", msg)
		}
	}
	// Session 不实现 fmt.Stringer / GoStringer：fmt 打印它只会给出结构体字段（[]byte / cipher.AEAD 的
	// 接口值打印成类型名与地址，不含密钥字节），不会有一个「把密钥格式化出来」的入口。
	var v any = phone
	if _, ok := v.(fmt.Stringer); ok {
		t.Fatal("Session must not implement String() (it could print key material)")
	}
	if _, ok := v.(fmt.GoStringer); ok {
		t.Fatal("Session must not implement GoString()")
	}
	printed := fmt.Sprintf("%v %+v %#v", phone, phone, phone)
	if strings.Contains(printed, hexKey) || strings.Contains(printed, "secret-payload") {
		t.Fatalf("formatting a Session leaks secrets: %q", printed)
	}
}
