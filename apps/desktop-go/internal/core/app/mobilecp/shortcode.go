package mobilecp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"strings"
	"sync"
	"time"
)

// ShortCodeTTL：短码有效期（与配对链接相同）。过期后必须在电脑上重新生成。
const ShortCodeTTL = PairingTTL

// ShortCodeLen：规范化后的短码长度（不含分隔符）
const ShortCodeLen = 8

// ShortCodeMaxFails：同一组短码允许的错误次数；超过后作废，需重新生成。
// 短码熵低于配对链接里的密钥，不能「猜对即授权」，失败次数也必须有上限。
const ShortCodeMaxFails = 5

// shortCodeAlphabet：避免 0/O/1/I/L 的 32 进制字符。显示时写成 XXXX-XXXX。
const shortCodeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

// errShortCodeBad：短码无效、过期、已作废或次数用尽时的统一错误（不区分原因，避免试探）。
var errShortCodeBad = errCode(CodeUnauthorized, "pairing code is expired or invalid")

// errShortCodeBusy：已有一台手机在等电脑确认
var errShortCodeBusy = errCode(CodeUnavailable, "another device is waiting to be confirmed")

// errShortCodeCancelled：电脑取消了短码，或手机在确认前断开
var errShortCodeCancelled = errCode(CodeUnavailable, "pairing was cancelled")

// errShortPendingGone：没有这个待确认请求（已处理、已过期或 id 不对）
var errShortPendingGone = errCode(CodeNotFound, "no pending pairing request")

// PendingPair：设置页展示的待确认手机（只有显示名与请求 id，没有短码、没有令牌）。
type PendingPair struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// shortDecision：电脑确认 / 拒绝 / 取消 / 过期后，发给正在等 pair.offer 的那条连接。
type shortDecision struct {
	result any
	err    error
}

// shortPending：一条等电脑确认的配对请求，绑在发起 pair.offer 的那条 TLS 连接上。
// 令牌只在 ConfirmPair 之后生成，并且只写回这条连接。
type shortPending struct {
	id     string
	name   string
	digest [sha256.Size]byte
	conn   *conn
	reqID  string
	done   chan shortDecision
}

func (p *shortPending) finish(result any, err error) {
	if p == nil {
		return
	}
	select {
	case p.done <- shortDecision{result: result, err: err}:
	default:
	}
}

// shortCode：内存里的一组短码。只留摘要，不落盘、不写日志、不进状态。
type shortCode struct {
	digest    [sha256.Size]byte
	expiresAt time.Time
	fails     int
	pending   *shortPending
}

// shortCodeStore：至多一组短码、至多一个待确认请求。重新生成 = 旧的立刻作废。
type shortCodeStore struct {
	mu  sync.Mutex
	cur *shortCode
}

// FormatShortCode：把 8 位短码显示成 XXXX-XXXX（仅用于设置页；日志里不要调用）。
func FormatShortCode(code string) string {
	if len(code) != ShortCodeLen {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// NormalizeShortCode：去掉分隔与空白、统一大写；字符不在字母表里或长度不对则失败。
func NormalizeShortCode(raw string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch r {
		case ' ', '-', '_':
			continue
		}
		if !strings.ContainsRune(shortCodeAlphabet, r) {
			return "", false
		}
		b.WriteRune(r)
	}
	if b.Len() != ShortCodeLen {
		return "", false
	}
	return b.String(), true
}

func generateShortCode() string {
	buf := make([]byte, 5)
	_, _ = rand.Read(buf)
	var n uint64
	for _, x := range buf {
		n = (n << 8) | uint64(x)
	}
	n &= (1 << 40) - 1
	out := make([]byte, ShortCodeLen)
	for i := ShortCodeLen - 1; i >= 0; i-- {
		out[i] = shortCodeAlphabet[n&31]
		n >>= 5
	}
	return string(out)
}

func (s *shortCodeStore) start(now func() time.Time) (string, time.Time, *shortPending) {
	code := generateShortCode()
	exp := now().Add(ShortCodeTTL)
	cur := &shortCode{digest: sha256.Sum256([]byte(code)), expiresAt: exp}
	s.mu.Lock()
	old := s.cur
	s.cur = cur
	s.mu.Unlock()
	var displaced *shortPending
	if old != nil {
		displaced = old.pending
	}
	return code, exp, displaced
}

// offer：校验短码。匹配且当前没有待确认请求时挂上 pending（不签发令牌）。
// 猜错会记一次失败，达到上限即作废。返回的 pending 由调用方在连接上等待电脑确认。
func (s *shortCodeStore) offer(code, name string, c *conn, reqID string, now time.Time) (*shortPending, error) {
	want := sha256.Sum256([]byte(code))
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.cur
	if cur == nil || !now.Before(cur.expiresAt) {
		s.cur = nil
		return nil, errShortCodeBad
	}
	if subtle.ConstantTimeCompare(cur.digest[:], want[:]) != 1 {
		cur.fails++
		if cur.fails >= ShortCodeMaxFails {
			s.cur = nil
		}
		return nil, errShortCodeBad
	}
	if cur.pending != nil {
		return nil, errShortCodeBusy
	}
	p := &shortPending{
		id:     newDeviceID(),
		name:   name,
		digest: cur.digest,
		conn:   c,
		reqID:  reqID,
		done:   make(chan shortDecision, 1),
	}
	cur.pending = p
	return p, nil
}

// active：短码还剩多久（没有进行中的短码时为 0）
func (s *shortCodeStore) active(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil || !now.Before(s.cur.expiresAt) {
		return 0
	}
	return s.cur.expiresAt.Sub(now)
}

// pendingView：给设置页 / 状态用的待确认手机（没有短码）
func (s *shortCodeStore) pendingView() *PendingPair {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil || s.cur.pending == nil {
		return nil
	}
	p := s.cur.pending
	return &PendingPair{ID: p.id, Name: p.name}
}

// takePendingAndVoid：电脑确认 / 拒绝时取走请求并立刻作废短码，避免签发过程中另一台手机再用同一组短码挂上。
func (s *shortCodeStore) takePendingAndVoid(id string) *shortPending {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil || s.cur.pending == nil || s.cur.pending.id != id {
		return nil
	}
	p := s.cur.pending
	s.cur = nil
	return p
}

// takePendingOfAndVoid：手机断开时，若待确认请求绑在这条连接上，取走并作废短码。
func (s *shortCodeStore) takePendingOfAndVoid(c *conn) *shortPending {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil || s.cur.pending == nil || s.cur.pending.conn != c {
		return nil
	}
	p := s.cur.pending
	s.cur = nil
	return p
}

// void：作废当前短码，并返回还在等的 pending（调用方负责通知那台手机）。
func (s *shortCodeStore) void() *shortPending {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.cur
	s.cur = nil
	if cur == nil {
		return nil
	}
	return cur.pending
}

func (s *shortCodeStore) cancel() *shortPending { return s.void() }

// expired：按注入时钟判断当前短码是否已过期（过期则作废并返回 pending）。
func (s *shortCodeStore) expire(now time.Time) *shortPending {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		return nil
	}
	if now.Before(s.cur.expiresAt) {
		return nil
	}
	p := s.cur.pending
	s.cur = nil
	return p
}
