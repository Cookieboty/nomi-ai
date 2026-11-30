// Package relaycrypto：可选中继（三期）的端到端加密。桌面与配对的那台手机共用一把 relayKey，
// 中继只转发密文，看不到 relayKey、设备 token 或任何 mobilecp.v1 明文。
//
// 输入与输出（见 docs/design/mobile-control-plane.md「可选中继（三期）：端到端加密」）：
//   - relayKey：配对时生成的 32 个随机字节，桌面与这台手机各存一份；与设备 token 完全分开。
//   - 用 HKDF-SHA256（salt 为空，ikm = relayKey）派生：
//     mailboxId（info "nomi-mobilecp-relay/v1/mailbox"，16 字节，base64url 无补位）—— 公开给中继的邮箱名；
//     relayAuth（info "nomi-mobilecp-relay/v1/auth"，32 字节，base64url 无补位）—— 加入邮箱的能力。
//     中继只知道这两样，推不出 relayKey（HKDF 的 PRF 性质）。
//   - 每次连接一次握手：每边发 1 字节版本 0x01 + 1 字节角色（'D' 桌面 / 'P' 手机）+ 32 字节随机盐。
//     会话密钥用 salt = desktopSalt || phoneSalt 再派生，info ".../d2p"（桌面→手机）与 ".../p2d"（手机→桌面），
//     两边算出同一对 AES-256-GCM 密钥。每条连接重新握手，counter 从 0 开始，换连接不会复用 nonce。
//   - 数据帧：1 字节版本 0x01 + 8 字节大端 counter + AES-256-GCM 密文与 tag。
//     nonce（12 字节）= 4 个 0 || counter；AAD = 版本字节 || 发送方角色 || mailboxId（ASCII）。
//     明文是一条 mobilecp.v1 JSON 消息，收端解出来的字节就是它，不改协议。
//   - 两种帧靠 IsHandshake 区分：握手帧固定 34 字节、第 2 个字节是 'D' / 'P'；数据帧的 counter 永远
//     < 2^56，所以第 2 个字节（counter 的最高字节）恒为 0x00，不会和握手帧撞上。离 2^56 太近的数据帧
//     在 Seal 上发不出去（返回 nil，调用方应当 rekey 即换一条新连接），在 Open 上按 ErrBadFrame 拒绝。
//
// 错误都是 sentinel（ErrReplay / ErrBadFrame / ErrAuth，可 errors.Is），错误文本不带任何密钥材料。
// 这个包没有会打印密钥的 String() / 日志：relayKey 与派生出的密钥只在内存里按字节使用。
package relaycrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
)

// Version 是唯一的帧版本（握手帧与数据帧的第一个字节）。
const Version byte = 0x01

// 角色字节：握手帧里说明是哪一边发的。
const (
	RoleDesktop byte = 'D' // 0x44
	RolePhone   byte = 'P' // 0x50
)

const (
	// KeySize 是 relayKey 的字节数（AES-256 的输入）。
	KeySize = 32
	// SaltSize 是握手帧里随机盐的字节数。
	SaltSize = 32
	// MailboxIDSize 是派生出的 mailboxId 的字节数。
	MailboxIDSize = 16
	// RelayAuthSize 是派生出的 relayAuth 的字节数。
	RelayAuthSize = 32
)

// HKDF info 字符串（固定，改了就与已配对的手机对不上）。
const (
	infoMailbox = "nomi-mobilecp-relay/v1/mailbox"
	infoAuth    = "nomi-mobilecp-relay/v1/auth"
	infoD2P     = "nomi-mobilecp-relay/v1/d2p"
	infoP2D     = "nomi-mobilecp-relay/v1/p2d"
)

// 帧格式常量。
const (
	handshakeSize = 1 + 1 + SaltSize // 版本 + 角色 + 盐 = 34
	dataHeader    = 1 + 8            // 版本 + counter
	nonceSize     = 12
	tagSize       = 16
)

// Sentinel 错误。用 errors.Is 判断；Error() 文本里只有原因，没有密钥、盐或明文。
var (
	// ErrBadFrame：帧太短、版本不对、角色不对、握手格式不对。
	ErrBadFrame = errors.New("relaycrypto: bad frame")
	// ErrAuth：GCM 认证失败（密文或 tag 被改、AAD / 密钥不对）。
	ErrAuth = errors.New("relaycrypto: authentication failed")
	// ErrReplay：counter 不大于这条方向已接受过的最大值（重放或乱序）。
	ErrReplay = errors.New("relaycrypto: replay rejected")
	// ErrKey：relayKey 长度不对。
	ErrKey = errors.New("relaycrypto: invalid relay key")
)

// NewRelayKey 生成一把新的 relayKey（32 个随机字节）。配对时生成一次，桌面与这台手机各存一份。
func NewRelayKey() ([]byte, error) {
	k := make([]byte, KeySize)
	if _, err := rand.Read(k); err != nil {
		return nil, fmt.Errorf("relaycrypto: random relay key: %w", err)
	}
	return k, nil
}

// Derive 从 relayKey 派生 mailboxId 与 relayAuth（都是 base64url 无补位）。
// mailboxId 公开给中继；relayAuth 是加入邮箱的能力，中继能看到它，但两者都推不出 relayKey。
func Derive(relayKey []byte) (mailboxID, relayAuth string, err error) {
	if len(relayKey) != KeySize {
		return "", "", ErrKey
	}
	mb, err := deriveKey(relayKey, nil, infoMailbox, MailboxIDSize)
	if err != nil {
		return "", "", err
	}
	auth, err := deriveKey(relayKey, nil, infoAuth, RelayAuthSize)
	if err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(mb), base64.RawURLEncoding.EncodeToString(auth), nil
}

// deriveKey 是 HKDF-SHA256（salt 为空，ikm = relayKey），length 字节输出。
func deriveKey(relayKey, salt []byte, info string, length int) ([]byte, error) {
	if len(relayKey) != KeySize {
		return nil, ErrKey
	}
	out, err := hkdf.Key(sha256.New, relayKey, salt, info, length)
	if err != nil {
		return nil, fmt.Errorf("relaycrypto: hkdf: %w", err)
	}
	return out, nil
}

// MaxCounter：counter 的最大值。数据帧的第 2 个字节是 counter 的最高字节，必须恒为 0x00，
// 才能与握手帧（第 2 个字节是 'D' / 'P'）靠 IsHandshake 区分开，所以 counter < 2^56。
const MaxCounter uint64 = 1<<56 - 1

// IsHandshake：frame 是不是一条握手帧（版本 + 角色 + 盐，34 字节）。
// 数据帧的第 2 个字节（counter 的最高字节）恒为 0x00，所以两种帧永远不会混淆。
func IsHandshake(frame []byte) bool {
	return len(frame) == handshakeSize && frame[0] == Version && (frame[1] == RoleDesktop || frame[1] == RolePhone)
}

// NewHandshake 生成本边的握手帧：版本 + 角色 + 32 个随机字节的盐。
// frame 是整帧（发出去），salt 是同一份盐（算会话密钥时用）。
func NewHandshake(role byte) (frame, salt []byte, err error) {
	if role != RoleDesktop && role != RolePhone {
		return nil, nil, fmt.Errorf("%w: unknown role %#x", ErrBadFrame, role)
	}
	salt = make([]byte, SaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("relaycrypto: random salt: %w", err)
	}
	frame = make([]byte, handshakeSize)
	frame[0] = Version
	frame[1] = role
	copy(frame[2:], salt)
	return frame, salt, nil
}

// ParseHandshake 解析对端的握手帧，返回它的角色与盐。版本不对、长度不对、角色不认识都是 ErrBadFrame。
func ParseHandshake(frame []byte) (role byte, salt []byte, err error) {
	if len(frame) != handshakeSize {
		return 0, nil, fmt.Errorf("%w: handshake length %d", ErrBadFrame, len(frame))
	}
	if frame[0] != Version {
		return 0, nil, fmt.Errorf("%w: handshake version %#x", ErrBadFrame, frame[0])
	}
	role = frame[1]
	if role != RoleDesktop && role != RolePhone {
		return 0, nil, fmt.Errorf("%w: handshake role %#x", ErrBadFrame, role)
	}
	salt = append([]byte(nil), frame[2:]...)
	return role, salt, nil
}

// Session 是一条已握手的连接。它是单方向的：一条连接上有两个 Session，
// 桌面→手机用 role=RoleDesktop 的那个（KeySeal/Open），手机→桌面用 role=RolePhone 的那个。
// 不是并发安全的（每条连接各用一个 goroutine 发送 / 接收）。
type Session struct {
	// mu：Seal / Open 改计数器，读写协程可能同时用同一个 Session
	mu        sync.Mutex
	role      byte
	mailboxID string
	seal      cipher.AEAD // 本边发出用的密钥
	open      cipher.AEAD // 对端发来用的密钥
	sendAAD   []byte      // 本边发出的帧：版本 || 本边角色 || mailboxId
	recvAAD   []byte      // 对端发来的帧：版本 || 对端角色 || mailboxId
	lastSent  uint64      // 本边已发出的最大 counter（从 0 开始）
	lastRecv  uint64      // 对端已被接受的最大 counter
	recvInit  bool
	capped    bool // 已经封过 counter = MaxCounter：之后的 Seal 返回 nil（要求换连接）
}

// NewSession 用 relayKey、本边角色、两边握手得到的盐和 mailboxId 建会话。
// desktopSalt / phoneSalt 必须是各自新生成的 32 字节；mailboxID 是 Derive 返回的那个字符串。
func NewSession(relayKey []byte, role byte, desktopSalt, phoneSalt []byte, mailboxID string) (*Session, error) {
	if len(relayKey) != KeySize {
		return nil, ErrKey
	}
	if role != RoleDesktop && role != RolePhone {
		return nil, fmt.Errorf("%w: unknown role %#x", ErrBadFrame, role)
	}
	if len(desktopSalt) != SaltSize || len(phoneSalt) != SaltSize {
		return nil, fmt.Errorf("%w: salt length", ErrBadFrame)
	}
	if mailboxID == "" {
		return nil, fmt.Errorf("%w: empty mailbox id", ErrBadFrame)
	}
	salt := make([]byte, 0, 2*SaltSize)
	salt = append(salt, desktopSalt...)
	salt = append(salt, phoneSalt...)
	d2p, err := deriveKey(relayKey, salt, infoD2P, KeySize)
	if err != nil {
		return nil, err
	}
	p2d, err := deriveKey(relayKey, salt, infoP2D, KeySize)
	if err != nil {
		return nil, err
	}
	sendRaw, recvRaw := d2p, p2d
	if role == RolePhone {
		sendRaw, recvRaw = p2d, d2p
	}
	sendAEAD, err := newGCM(sendRaw)
	if err != nil {
		return nil, err
	}
	recvAEAD, err := newGCM(recvRaw)
	if err != nil {
		return nil, err
	}
	peer := RolePhone
	if role == RolePhone {
		peer = RoleDesktop
	}
	return &Session{
		role:      role,
		mailboxID: mailboxID,
		seal:      sendAEAD,
		open:      recvAEAD,
		sendAAD:   aadFor(mailboxID, role),
		recvAAD:   aadFor(mailboxID, peer),
	}, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		// aes.NewCipher 的错误文本含长度，不含密钥。
		return nil, fmt.Errorf("relaycrypto: aes: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("relaycrypto: gcm: %w", err)
	}
	return aead, nil
}

// aadFor：版本字节 || 发送方角色 || mailboxId（ASCII）。mailboxId 绑住邮箱，别的邮箱的帧解不开；
// 角色绑住方向，桌面用的帧不能当手机发的帧塞进来。
func aadFor(mailboxID string, senderRole byte) []byte {
	aad := make([]byte, 0, 2+len(mailboxID))
	aad = append(aad, Version, senderRole)
	aad = append(aad, mailboxID...)
	return aad
}

func nonce(counter uint64) []byte {
	n := make([]byte, nonceSize)
	binary.BigEndian.PutUint64(n[4:], counter)
	return n
}

// Seal 把一条 mobilecp.v1 消息（明文 JSON 字节）封成本边的数据帧。counter 从 0 开始每条连接递增。
// 返回整帧：版本 || counter(8, 大端) || 密文+tag。明文原样复制，不改调用方的切片。
//
// counter 用完之后（已经封过 counter = MaxCounter 的那一帧）返回 nil：调用方把 nil 当作
// 「这条连接该换了」（rekey = 重新握手一条新连接），不要把它当成一帧发出去。
func (s *Session) Seal(plaintext []byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastSent > MaxCounter || s.capped {
		return nil
	}
	counter := s.lastSent
	s.lastSent++
	if counter == MaxCounter {
		s.capped = true // counter 不能回绕：下一帧直接返回 nil
	}
	frame := make([]byte, dataHeader, dataHeader+len(plaintext)+tagSize)
	frame[0] = Version
	binary.BigEndian.PutUint64(frame[1:dataHeader], counter)
	return s.seal.Seal(frame, nonce(counter), plaintext, s.sendAAD)
}

// Open 解开对端发来的数据帧，返回明文（一条 mobilecp.v1 消息）。
// 版本不对、帧太短、counter 不小于 2^56（第 2 个字节非 0，会和握手帧混淆）、counter 不大于已接受的
// 最大值（重放 / 乱序）、tag 不对都返回错误；错误只说明原因，不带明文或密钥。失败不推进 counter。
func (s *Session) Open(frame []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(frame) < dataHeader+tagSize {
		return nil, fmt.Errorf("%w: data frame length %d", ErrBadFrame, len(frame))
	}
	if frame[0] != Version {
		return nil, fmt.Errorf("%w: data version %#x", ErrBadFrame, frame[0])
	}
	if frame[1] != 0 {
		return nil, fmt.Errorf("%w: counter above 2^56", ErrBadFrame)
	}
	counter := binary.BigEndian.Uint64(frame[1:dataHeader])
	if s.recvInit && counter <= s.lastRecv {
		return nil, fmt.Errorf("%w: counter %d", ErrReplay, counter)
	}
	plaintext, err := s.open.Open(nil, nonce(counter), frame[dataHeader:], s.recvAAD)
	if err != nil {
		return nil, fmt.Errorf("%w: counter %d", ErrAuth, counter)
	}
	s.lastRecv = counter
	s.recvInit = true
	return plaintext, nil
}

// MailboxID 是这条会话绑定（AAD）的邮箱名。不是秘密，但也不打印在日志里。
func (s *Session) MailboxID() string { return s.mailboxID }
