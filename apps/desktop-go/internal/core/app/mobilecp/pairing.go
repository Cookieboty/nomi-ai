package mobilecp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"sync"
	"time"
)

// PairingTTL：配对链接的有效期。一次性：成功绑上一台手机后这个密钥立刻作废。
const PairingTTL = 5 * time.Minute

// pairingSecretBytes：配对密钥（QR / 链接里的那串）的随机字节数，base64url 后 22 个字符
const pairingSecretBytes = 16

// pairing：一次进行中的配对。内存里只留密钥的 SHA-256（不落盘、记进日志、也不进诊断），
// 校验时逐个定长比较 sha256，不按 map 查找（不泄露时序）。
type pairing struct {
	digest    [sha256.Size]byte
	expiresAt time.Time
}

// pairingStore：至多一份进行中的配对（重新生成 = 旧的立刻作废）。
type pairingStore struct {
	mu  sync.Mutex
	cur *pairing
	now func() time.Time
}

// start 生成新的配对密钥；返回明文（只交给设置页显示成链接 / QR，不写日志）。
func (p *pairingStore) start(now func() time.Time) (string, time.Time) {
	raw := make([]byte, pairingSecretBytes)
	_, _ = rand.Read(raw)
	secret := hex.EncodeToString(raw)
	exp := now().Add(PairingTTL)
	p.mu.Lock()
	p.cur = &pairing{digest: sha256.Sum256([]byte(secret)), expiresAt: exp}
	p.mu.Unlock()
	return secret, exp
}

// consume：密钥有效（存在、未过期）时返回 true 并作废它。成功与否都作废：
// 猜错一次就让当前这把密钥失效，用户要重新生成——同时只能有一个「正在配对的手机」。
func (p *pairingStore) consume(secret string, now time.Time) (bool, [sha256.Size]byte) {
	want := sha256.Sum256([]byte(secret))
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.cur
	if cur == nil {
		return false, want
	}
	p.cur = nil
	return now.Before(cur.expiresAt) && subtle.ConstantTimeCompare(cur.digest[:], want[:]) == 1, want
}

// active：还剩多久（没有进行中的配对时为 0）
func (p *pairingStore) active(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil || !now.Before(p.cur.expiresAt) {
		return 0
	}
	return p.cur.expiresAt.Sub(now)
}

// cancel 作废进行中的配对（设置页「取消配对」）
func (p *pairingStore) cancel() {
	p.mu.Lock()
	p.cur = nil
	p.mu.Unlock()
}
