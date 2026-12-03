package mobilecp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp/relaycrypto"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// DeviceTokenPrefix：设备 token 的前缀（与契约的 nomi-token. 区分，日志 / 支持时一眼能看出是哪种凭据）
const DeviceTokenPrefix = "nomi-dev-"

// deviceTokenBytes：token 随机部分（hex）
const deviceTokenBytes = 32

// deviceStoreFile：userData/mobile-control/devices.json，只放元信息，不放 token
const deviceStoreFile = "devices.json"

// PairPayloadVersion：配对链接 / JSON 的版本
const PairPayloadVersion = 1

// Device：配过对的手机（设置页「已连接的手机」一行）
type Device struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"createdAt"`  // 毫秒时间戳
	LastSeenAt int64  `json:"lastSeenAt"` // 毫秒时间戳（0 = 还没连过）
	// RelayMailbox：可选中继的邮箱名（relaycrypto.Derive 从 relayKey 派生的 mailboxId），公开给中继。
	// 空 = 这台设备没有 relayKey（本切片之前配的对，或写钥匙串失败那一次的旧记录）：
	// 它照常用设备 token 直连，只是用不了中继，要重新配对才会生成。
	RelayMailbox string `json:"relayMailbox,omitempty"`
}

// deviceRecord：devices.json 里的一行 = Device + token 指纹
type deviceRecord struct {
	Device
	// TokenHash / PairSecretHash：均为 sha256 的 hex，只用来逐个定长比对（撤销后那条凭据就不能再用）。
	// devices.json 是 0600 的私有文件，里面没有可用的明文；token 明文在 OS 钥匙串里，配对密钥明文从不落盘。
	TokenHash      string `json:"tokenHash"`
	PairSecretHash string `json:"pairSecretHash,omitempty"`
}

type devicesFile struct {
	Version int            `json:"version"`
	Devices []deviceRecord `json:"devices"`
}

// TLSInfo：配对载荷里的 TLS 信息（docs/design/mobile-control-plane.md「TLS 与证书固定」）。
// 除了把它塞进 payload，它也是 hello 里的同一个对象。
type TLSInfo struct {
	// SPKISHA256：控制服务证书公钥的固定值：SHA-256(SubjectPublicKeyInfo)，小写 hex（64 个字符）。
	// 手机 App / 测试在 TLS 握手里比它；换证书、换 SAN 都不变，只有换密钥才变。
	SPKISHA256 string `json:"spkiSha256"`
}

// PairPayload：配对链接里的内容（也是二维码的内容）。
// #p= 后面是 base64url(JSON)：{v, host, port, secret, hostname, tls:{spkiSha256}}。整条链接按口令对待
// （其中 tls.spkiSha256 是公钥指纹，不是秘密；它让手机知道该固定哪把公钥）。
// 连接一律是 TLS：手机连 https://host:port/ 与 wss://host:port/，第一次访问先接受这张自签证书，
// 之后按公钥固定校验（固定值对不上就拒绝，不退回 HTTP）。
type PairPayload struct {
	Version  int    `json:"v"`
	Host     string `json:"host"` // 手机该连的地址（通常就是电脑的局域网 IPv4）
	Port     int    `json:"port"`
	Secret   string `json:"secret"`
	Hostname string `json:"hostname,omitempty"` // 电脑名，给手机显示「哪台电脑」，不参与认证
	// TLS：控制服务的 TLS 固定值（可选：旧链接 / 不固定公钥的客户端没有它时按「不固定」处理，
	// 但连接仍是 TLS，不会退回明文）
	TLS *TLSInfo `json:"tls,omitempty"`
}

// EncodePairPayload：base64url（无填充）的 JSON，放进链接的 fragment
// （fragment 不会发给任何 HTTP 服务器，也不会进 Referer）。
func EncodePairPayload(p PairPayload) string {
	b, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(b)
}

// tokenBytes：token 的哈希形式（逐个定长比较用）
func tokenHash(token string) string {
	d := sha256.Sum256([]byte(token))
	return hex.EncodeToString(d[:])
}

// newToken：nomi-dev- + 64 位 hex
func newToken() string {
	b := make([]byte, deviceTokenBytes)
	_, _ = rand.Read(b)
	return DeviceTokenPrefix + hex.EncodeToString(b)
}

func newDeviceID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// deviceStore：设备元信息（devices.json）+ token 明文（OS 钥匙串）。
type deviceStore struct {
	path string // devices.json
	now  func() time.Time

	mu      sync.Mutex
	records []deviceRecord
}

func newDeviceStore(path string, now func() time.Time) *deviceStore {
	d := &deviceStore{path: path, now: now}
	d.load()
	return d
}

func (d *deviceStore) load() {
	raw, err := os.ReadFile(d.path)
	if err != nil {
		return
	}
	var f devicesFile
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	for _, r := range f.Devices {
		if r.ID != "" && isSHA256Hex(r.TokenHash) && isSHA256Hex(r.PairSecretHash) {
			d.records = append(d.records, r)
		}
	}
}

// save：调用方持有 d.mu
func (d *deviceStore) save() error {
	f := devicesFile{Version: 1, Devices: d.records}
	if f.Devices == nil {
		f.Devices = []deviceRecord{}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return utils.WritePrivateFileAtomic(d.path, append(b, '\n'))
}

// keyringAccount：钥匙串里的条目名（服务名沿用应用名，与其他机密一致）
func keyringAccount(id string) string { return "mobile-control-device:" + id }

// keyringRelayAccount：这台设备的 relayKey 在钥匙串里的条目名（与 token 同一服务名，条目分开）。
// relayKey 只在这里与配对的手机里各存一份，devices.json 里只有公开的 RelayMailbox。
func keyringRelayAccount(id string) string { return "mobile-control-relay:" + id }

// RelayCredential：配对结果里的中继凭据（手机把它和 token 一起存）。
// Key 是 relayKey 的 base64url（无补位），Mailbox 是它的 mailboxId；两者都不进 devices.json。
type RelayCredential struct {
	Key     string `json:"key"`
	Mailbox string `json:"mailbox"`
}

// issue：配对成功，生成设备凭据。token 明文只写钥匙串；钥匙串写不进去就不发凭据（失败关闭）。
// 同时生成这台设备的 relayKey（可选中继，默认关闭）：明文写钥匙串，devices.json 只记公开的 mailboxId。
// pairDigest：用掉的那次配对密钥的指纹（记下来，方便以后审计「哪次配对发的」，不含密钥本身）。
func (d *deviceStore) issue(name string, pairDigest [32]byte) (Device, string, RelayCredential, error) {
	if name == "" {
		name = "phone"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	id := newDeviceID()
	token := newToken()
	if err := keyring.Set(hostports.GoProductName, keyringAccount(id), token); err != nil {
		return Device{}, "", RelayCredential{}, err
	}
	// relayKey 失败不废掉这次配对：没有中继凭据的设备照样能直连（改天重新配对再拿）。
	relayKey, kerr := relaycrypto.NewRelayKey()
	var relay RelayCredential
	dev := Device{ID: id, Name: name, CreatedAt: d.now().UnixMilli()}
	if kerr == nil {
		if mailbox, _, derr := relaycrypto.Derive(relayKey); derr == nil {
			if err := keyring.Set(hostports.GoProductName, keyringRelayAccount(id), base64.RawURLEncoding.EncodeToString(relayKey)); err != nil {
				relayKey = nil // 钥匙串里没有就不发给手机：两边必须各存一份
			} else {
				dev.RelayMailbox = mailbox
				relay = RelayCredential{Key: base64.RawURLEncoding.EncodeToString(relayKey), Mailbox: mailbox}
			}
		}
	}
	d.mu.Lock()
	d.records = append(d.records, deviceRecord{Device: dev, TokenHash: tokenHash(token), PairSecretHash: hex.EncodeToString(pairDigest[:])})
	err := d.save()
	d.mu.Unlock()
	if err != nil {
		_ = keyring.Delete(hostports.GoProductName, keyringAccount(id))
		if relayKey != nil {
			_ = keyring.Delete(hostports.GoProductName, keyringRelayAccount(id))
		}
		return Device{}, "", RelayCredential{}, err
	}
	return dev, token, relay, nil
}

// authenticate：逐个定长比较 token 指纹，命中返回设备并记一次 lastSeen。
// 同时核对钥匙串里的明文：撤销时钥匙串条目与这条记录一起删，任何一边对不上都拒绝
// （钥匙串里那份才是凭据的本体，devices.json 只是元信息）。
func (d *deviceStore) authenticate(token string) (*Device, bool) {
	if !isDeviceToken(token) {
		return nil, false
	}
	want := []byte(tokenHash(token))
	now := d.now().UnixMilli()
	d.mu.Lock()
	var hit *deviceRecord
	for i := range d.records {
		if subtle.ConstantTimeCompare([]byte(d.records[i].TokenHash), want) == 1 {
			hit = &d.records[i]
		}
	}
	if hit == nil {
		d.mu.Unlock()
		return nil, false
	}
	dev := hit.Device
	d.mu.Unlock()
	secret, err := keyring.Get(hostports.GoProductName, keyringAccount(dev.ID))
	if err != nil || subtle.ConstantTimeCompare([]byte(secret), []byte(token)) != 1 {
		return nil, false
	}
	// 钥匙串核对通过后再记 lastSeen 并落盘（避免失败时污染内存记录）
	d.mu.Lock()
	for i := range d.records {
		if d.records[i].ID == dev.ID {
			d.records[i].LastSeenAt = now
			dev.LastSeenAt = now
			break
		}
	}
	_ = d.save()
	d.mu.Unlock()
	return &dev, true
}

func (d *deviceStore) exists(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.records {
		if d.records[i].ID == id {
			return true
		}
	}
	return false
}

// list：设置页的设备列表（新的在前）
func (d *deviceStore) list() []Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Device, 0, len(d.records))
	for _, r := range d.records {
		out = append(out, r.Device)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// revoke：删元信息 + 钥匙串里的 token 与 relayKey；之后用这个 token 连接一律被拒，中继也进不去这个邮箱。
func (d *deviceStore) revoke(id string) (bool, error) {
	d.mu.Lock()
	idx := -1
	for i := range d.records {
		if d.records[i].ID == id {
			idx = i
		}
	}
	if idx < 0 {
		d.mu.Unlock()
		return false, nil
	}
	d.records = append(d.records[:idx:idx], d.records[idx+1:]...)
	err := d.save()
	d.mu.Unlock()
	if kerr := keyring.Delete(hostports.GoProductName, keyringAccount(id)); kerr != nil && !errors.Is(kerr, keyring.ErrNotFound) && err == nil {
		err = kerr
	}
	if kerr := keyring.Delete(hostports.GoProductName, keyringRelayAccount(id)); kerr != nil && !errors.Is(kerr, keyring.ErrNotFound) && err == nil {
		err = kerr
	}
	return true, err
}

// revokeAll：关掉开关时断开所有手机（用户说「只在这台电脑上用」）
func (d *deviceStore) revokeAll() {
	for _, dev := range d.list() {
		_, _ = d.revoke(dev.ID)
	}
}

func isDeviceToken(s string) bool {
	rest, ok := strings.CutPrefix(s, DeviceTokenPrefix)
	return ok && isSHA256Hex(rest)
}

// isSHA256Hex：64 位小写 hex
func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
