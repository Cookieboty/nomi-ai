// Package mobilecprelay：可选中继（三期）的服务器端逻辑。
//
// 这是一个独立、可自托管的中继（cmd/mobilecp-relay）：桌面与手机各自连上来，它把二进制的
// 密文帧在两边之间原样转发。它**看不到** relayKey、设备 token 或任何 mobilecp.v1 明文（加解密在
// internal/core/app/mobilecp/relaycrypto 里做，本包的配置与 API 都不接收任何密钥），也**不存**任何帧：
// 对端不在线时这一帧直接丢掉，电脑才是真相源。默认不用；Nomi 不运营任何公共中继。
//
// 协议（docs/design/mobile-control-plane.md「可选中继（三期）：端到端加密」）：
//   - GET /v1/mailbox/{mailboxId} 升级 WebSocket。浏览器设不了请求头，所以认证放在子协议里：
//     nomi-relay.v1 / nomi-relay-role.desktop|phone / nomi-relay-auth.<relayAuth>；
//     运营方配了访问口令时还要 nomi-relay-access.<secret>。缺了或不对，在升级之前回 401（不带具体原因）。
//     服务器只回 nomi-relay.v1 这一个子协议。
//   - mailboxId 是 base64url 无补位 22 字符（16 字节），relayAuth 是 43 字符（32 字节），都来自
//     relaycrypto.Derive。邮箱第一次被加入时只在内存里记下 SHA-256(relayAuth)（首次信任，进程生命周期内），
//     之后用不同 relayAuth 加入一律 403。重启后首次信任重置（它本来就不落盘）。
//   - 一个邮箱最多一条桌面连接、一条手机连接；同角色的新连接顶掉旧的（旧连接以 CloseReplaced 关闭）。
//     邮箱里没有握手中 / 活着的连接了，就从内存里删掉。
//   - 二进制消息原样转发（逐字节不变）；文本消息、空消息关闭连接（1008），超过上限的消息关闭（1009）。
//     对端不在线时这一帧丢掉：不排队、不存储、不补发。中继不发任何应用层控制消息（也没有在线提示），
//     只发协议层的 ping 与关闭帧。
//   - 每帧上限 MaxFrame（默认 1 MiB）；每个连接 Idle 内两边都没有数据或 pong 就先 ping，
//     静默超过 3×Idle 才以 CloseIdle 断开；每个连接每个方向一个令牌桶（默认 200 帧/秒、突发 400）；
//     内存里邮箱总数上限 MaxMailboxes（默认 10000），满了新邮箱一律 503；对端读得太慢的连接会被断开，
//     不会让中继无限缓冲。
//   - 日志只有邮箱前缀（前 6 个字符）、角色与关闭原因。relayAuth、访问口令、帧内容都不进日志；
//     握手失败的响应只说「认证失败」，不说明缺的是哪一个子协议，也不回显收到的值。
package mobilecprelay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// 协议常量。
const (
	// Protocol 是唯一的子协议：客户端请求里必须有它，服务器也只回它。
	Protocol = "nomi-relay.v1"
	// PathPrefix 是邮箱端点前缀：GET /v1/mailbox/{mailboxId}。
	PathPrefix = "/v1/mailbox/"
	// HealthPath 是健康检查端点（GET，200 "ok"）。
	HealthPath = "/healthz"

	subprotocolRolePrefix   = "nomi-relay-role."
	subprotocolAuthPrefix   = "nomi-relay-auth."
	subprotocolAccessPrefix = "nomi-relay-access."

	// MailboxIDLen 是 mailboxId 的字符数（16 字节 base64url 无补位）。
	MailboxIDLen = 22
	// RelayAuthLen 是 relayAuth 的字符数（32 字节 base64url 无补位）。
	RelayAuthLen = 43

	// DefaultMaxFrame 是单条消息的默认上限。
	DefaultMaxFrame = 1 << 20
	// DefaultIdle 是默认空闲超时。
	DefaultIdle = 10 * time.Minute
	// DefaultMaxMailboxes 是内存里邮箱总数的默认上限。
	DefaultMaxMailboxes = 10000
	// DefaultRatePerSecond / DefaultRateBurst：每条连接每个方向的令牌桶。
	DefaultRatePerSecond = 200
	DefaultRateBurst     = 400

	// maxPeerWrites 是对端的写队列深度：对端读得慢时最多排这么多帧，
	// 再多就说明它已经不收了，断开它，不给中继留无限增长的缓冲。
	maxPeerWrites = 256
)

// 关闭码（4000–4999 为应用私有）。
const (
	// CloseReplaced（4000）：同一邮箱同一角色来了新连接，这条旧的被顶掉。
	CloseReplaced websocket.StatusCode = 4000
	// CloseRateLimited（4001）：发得太快，超出每连接限速。
	CloseRateLimited websocket.StatusCode = 4001
	// CloseIdle（4002）：空闲太久（没有数据，也没有 ping 的回应）。
	CloseIdle websocket.StatusCode = 4002
	// CloseShutdown（4003）：中继正在退出。
	CloseShutdown websocket.StatusCode = 4003
)

// 关闭原因（固定文本，不含密钥材料或帧内容）。
const (
	reasonReplaced    = "replaced by a newer connection for the same role"
	reasonRateLimited = "rate limit exceeded"
	reasonIdle        = "idle timeout"
	reasonShutdown    = "relay shutting down"
	reasonText        = "text messages are not allowed"
	reasonEmpty       = "empty message"
	reasonTooBig      = "message exceeds max frame size"
	reasonSlowPeer    = "peer too slow"
	reasonPeerClosed  = "closed by peer"
	reasonError       = "connection error"
)

// closeInfo 是读循环的结束原因；done 表示连接已经收尾（不用再发关闭帧）。
type closeInfo struct {
	code   websocket.StatusCode
	reason string
	done   bool
}

// Role 是连接方的角色。
type Role string

const (
	// RoleDesktop 是电脑。
	RoleDesktop Role = "desktop"
	// RolePhone 是配对的那台手机。
	RolePhone Role = "phone"
)

func parseRole(s string) (Role, bool) {
	switch Role(s) {
	case RoleDesktop, RolePhone:
		return Role(s), true
	}
	return "", false
}

// Config 配置 Server；零值字段用默认值。
type Config struct {
	// AccessSecret 是运营方设置的访问口令（可选）。设了以后每条连接都要带 nomi-relay-access.<它>。
	AccessSecret string
	// MaxFrame：一条二进制消息的字节上限，默认 1 MiB。
	MaxFrame int
	// IdleTimeout：静默超过 3×IdleTimeout 才断开，默认 10 分钟；期间按空闲计时 ping 探活。
	IdleTimeout time.Duration
	// MaxMailboxes：内存里同时存在的邮箱上限，默认 10000。
	MaxMailboxes int
	// RatePerSecond / RateBurst：每条连接每个方向的令牌桶，默认 200 帧/秒、突发 400。
	RatePerSecond int
	RateBurst     int
	// Logger：只写邮箱前缀、角色、关闭原因。nil 用 slog.Default()。
	Logger *slog.Logger
	// Rand：ping 载荷的随机源（测试可替换）。nil 用 crypto/rand。
	Rand func([]byte) (int, error)
}

type options struct {
	maxFrame int
	idle     time.Duration
	// idleTimeout：静默这么久断开（3×IdleTimeout）。
	idleTimeout  time.Duration
	maxMailboxes int
	rate         float64
	burst        float64
	// writeTimeout：一次写挂住多久就放弃（IdleTimeout，夹到 ≤ 30s）。
	writeTimeout time.Duration
	rand         func([]byte) (int, error)
}

func (c Config) options() options {
	o := options{
		maxFrame:     c.MaxFrame,
		idle:         c.IdleTimeout,
		maxMailboxes: c.MaxMailboxes,
		rate:         float64(c.RatePerSecond),
		burst:        float64(c.RateBurst),
		rand:         c.Rand,
	}
	if o.maxFrame <= 0 {
		o.maxFrame = DefaultMaxFrame
	}
	if o.idle <= 0 {
		o.idle = DefaultIdle
	}
	if o.maxMailboxes <= 0 {
		o.maxMailboxes = DefaultMaxMailboxes
	}
	if o.rate <= 0 {
		o.rate = DefaultRatePerSecond
	}
	if o.burst <= 0 {
		o.burst = DefaultRateBurst
	}
	if o.burst < 1 {
		o.burst = 1
	}
	o.idleTimeout = 3 * o.idle
	o.writeTimeout = min(o.idle, 30*time.Second)
	if o.rand == nil {
		o.rand = rand.Read
	}
	return o
}

// Server 是中继本身。它不认识任何密钥：配置里没有 relayKey，API 也不接收；relayAuth 只在握手那一刻
// 与邮箱记下的 SHA-256 做常量时间比较，比较完就丢。
//
// 并发安全，可以挂在 http.Server 上长期使用。
type Server struct {
	opt    options
	access []byte
	logger *slog.Logger

	// mu 保护 mailboxes、total。
	mu        sync.Mutex
	mailboxes map[string]*mailbox
	total     int

	// framesDropped：对端不在或已关闭时丢掉的二进制帧数（不排队、不补发）。
	framesDropped atomic.Int64
}

// mailbox 是一个邮箱的状态，字段都由 Server.mu 保护。
type mailbox struct {
	id       string
	authHash [sha256.Size]byte
	desktop  *conn
	phone    *conn
	// joined 是握手中 + 活着的连接数；归零就删除。
	joined int
}

func (m *mailbox) slot(role Role) **conn {
	if role == RoleDesktop {
		return &m.desktop
	}
	return &m.phone
}

func (m *mailbox) peerOf(role Role) **conn {
	if role == RoleDesktop {
		return &m.phone
	}
	return &m.desktop
}

// conn 是一条已升级的连接：读在 handler 里，写在对端的 writer goroutine 里（一条连接一个）。
type conn struct {
	s       *Server
	ws      *websocket.Conn
	mailbox *mailbox
	role    Role
	prefix  string

	// ctx：读与写共用一个生命周期；连接收尾时 cancel，卡在 Read / Write / Ping 上的操作一起返回。
	ctx    context.Context
	cancel context.CancelFunc
	// lastSeen：最后一次收到对端动静的时间（Unix 纳秒，atomic；消息、ping、pong 都算）。
	// 空闲判断放在 readLoop 里：在途的 Read 不会被定时器打断，只能用「读多久没回来」来算。
	lastSeen atomic.Int64

	// 以下由 mu 保护。
	mu sync.Mutex
	// closed：这条连接已经收尾（迟到要转给它的帧直接丢掉）。closedThis：terminate 跑过。
	closed     bool
	closedThis bool
	closeCode  websocket.StatusCode
	// out：等 writer 发给这条连接的帧（小队列，满了说明对端读得太慢，断开它；不做持久缓冲）。
	out chan []byte
}

// outQueue：每条连接待写的帧上限
const outQueue = 64

// New 建一个中继。
func New(cfg Config) *Server {
	s := &Server{
		opt:       cfg.options(),
		logger:    cfg.Logger,
		mailboxes: make(map[string]*mailbox),
	}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	if cfg.AccessSecret != "" {
		s.access = []byte(cfg.AccessSecret)
	}
	return s
}

// Handler 返回完整的 HTTP 路由：/healthz 与 /v1/mailbox/{mailboxId}。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(HealthPath, s.handleHealth)
	mux.HandleFunc(PathPrefix, s.handleMailbox)
	return mux
}

// ServeHTTP 让 Server 直接当 http.Handler 用（同 Handler）。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.Handler().ServeHTTP(w, r) }

// MailboxCount 是内存里当前的邮箱数（健康检查 / 测试用）。
func (s *Server) MailboxCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.mailboxes)
}

// Presence 是某个邮箱当前的连接情况（测试用；中继对客户端保持字节透明，不发在线状态）。
func (s *Server) Presence(mailboxID string) (desktop, phone bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.mailboxes[mailboxID]
	if m == nil {
		return false, false
	}
	return m.desktop != nil, m.phone != nil
}

// CloseAll 用 CloseShutdown 关掉所有连接（退出前调用）。不等握手结束。
func (s *Server) CloseAll() {
	s.mu.Lock()
	var all []*conn
	for _, m := range s.mailboxes {
		if m.desktop != nil {
			all = append(all, m.desktop)
		}
		if m.phone != nil {
			all = append(all, m.phone)
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range all {
		wg.Add(1)
		go func(c *conn) {
			defer wg.Done()
			c.terminate(closeInfo{code: CloseShutdown, reason: reasonShutdown})
		}(c)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte("ok"))
	}
}

// handleMailbox 处理一条连接：校验 → 加入邮箱 → 升级 → 读循环。
func (s *Server) handleMailbox(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, PathPrefix)
	if !validMailboxID(id) {
		// 形状不对就当没有这个邮箱：不给探测者区分「格式错」和「不存在」。
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !headerHasToken(r.Header, "Connection", "upgrade") || !headerHasToken(r.Header, "Upgrade", "websocket") {
		http.Error(w, "websocket upgrade required", http.StatusUpgradeRequired)
		return
	}
	role, auth, err := s.checkSubprotocols(r.Header.Values("Sec-Websocket-Protocol"))
	if err != nil {
		http.Error(w, "relay authentication failed", http.StatusUnauthorized)
		return
	}

	m, created, err := s.join(id, role, auth)
	if err != nil {
		s.logger.Info("relay join rejected", "mailbox", prefix(id), "role", role, "reason", err.Error())
		code := http.StatusForbidden
		if err == errMailboxFull {
			code = http.StatusServiceUnavailable
		}
		http.Error(w, err.Error(), code)
		return
	}

	// 只回 nomi-relay.v1：请求里的子协议换成只有它（coder/websocket 按请求顺序选第一个匹配的）。
	req := r.Clone(r.Context())
	req.Header = r.Header.Clone()
	req.Header["Sec-Websocket-Protocol"] = []string{Protocol}
	// 回 pong 算对端的动静（空闲判断用）。服务器不主动发 ping：WebSocket 层本来就有 ping 可用，
	// 而 coder/websocket 的 Ping 要等读路径把 pong 读回来，读循环正卡在 Read 里时它会一直等到超时，
	// 空闲但健康的连接会被误判。TCP 层另有 keepalive；死活看 Read 能不能按时返回就够了。
	var c *conn
	seen := func() { c.touch() }
	ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{
		Subprotocols:    []string{Protocol},
		CompressionMode: websocket.CompressionDisabled,
		OnPingReceived:  func(context.Context, []byte) bool { seen(); return true },
		OnPongReceived:  func(context.Context, []byte) { seen() },
	})
	if err != nil {
		s.leave(m)
		return
	}
	ws.SetReadLimit(int64(s.opt.maxFrame))

	ctx, cancel := context.WithCancel(context.Background())
	c = &conn{
		s:       s,
		ws:      ws,
		mailbox: m,
		role:    role,
		prefix:  prefix(id),
		ctx:     ctx,
		cancel:  cancel,
		out:     make(chan []byte, outQueue),
	}
	c.touch()
	if created {
		s.logger.Debug("relay mailbox created", "mailbox", c.prefix)
	}
	s.logger.Info("relay connected", "mailbox", c.prefix, "role", role)

	go c.writeLoop()
	go c.watchdog()
	s.activate(m, c)
	why := c.readLoop()
	c.terminate(why)
}

// join：把连接占进邮箱（先占上，邮箱就不会在中途被删掉；满了或口令对不上时都在升级之前返回）。
func (s *Server) join(id string, role Role, auth string) (*mailbox, bool, error) {
	hash := sha256.Sum256([]byte(auth))
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.mailboxes[id]
	created := false
	if m == nil {
		if s.total >= s.opt.maxMailboxes {
			return nil, false, errMailboxFull
		}
		m = &mailbox{id: id, authHash: hash}
		s.mailboxes[id] = m
		s.total++
		created = true
	} else if subtle.ConstantTimeCompare(m.authHash[:], hash[:]) != 1 {
		return nil, false, errAuthMismatch
	}
	m.joined++
	return m, created, nil
}

// activate：放进邮箱的槽位，顶掉同角色的旧连接，并让对端的 writer 开始接收。
func (s *Server) activate(m *mailbox, c *conn) {
	s.mu.Lock()
	old := *m.slot(c.role)
	*m.slot(c.role) = c
	s.mu.Unlock()
	if old != nil && old != c {
		// 旧连接可能正卡在读或关闭握手上，不能在这里等它。
		go old.terminate(closeInfo{code: CloseReplaced, reason: reasonReplaced})
	}
}

// leave：握手没升级成功，或读循环结束：从邮箱里摘掉，空了就删。
func (s *Server) leave(m *mailbox) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m.joined--
	if m.joined <= 0 && s.mailboxes[m.id] == m {
		delete(s.mailboxes, m.id)
		s.total--
	}
}

// forward：把一条二进制消息原样交给对端。对端不在、还没准备好、或已经关了，就丢掉。
func (s *Server) forward(from *conn, data []byte) {
	s.mu.Lock()
	peer := *from.mailbox.peerOf(from.role)
	s.mu.Unlock()
	if peer == nil || peer == from {
		s.framesDropped.Add(1)
		return
	}
	peer.mu.Lock()
	if peer.closed {
		peer.mu.Unlock()
		s.framesDropped.Add(1)
		return
	}
	select {
	case peer.out <- append([]byte(nil), data...):
		peer.mu.Unlock()
		return
	default:
	}
	peer.mu.Unlock()
	// 队列满了：对端读得太慢，断它（它在重连后自己补）。
	go peer.terminate(closeInfo{code: websocket.StatusPolicyViolation, reason: reasonSlowPeer})
}

// terminate：以 code / reason 关掉这条连接（发关闭帧，收到对端的关闭帧就结束），从邮箱摘掉，
// 叫停 writer。可重复调用；只动这一条连接，不动对端。
//
// 不用 CloseNow：它直接关 socket，在途的关闭帧可能丢掉（对端只能看到异常断开）。Close 先等对端的
// 关闭帧（≤5s），有上限；它只等本连接的读锁，返回时 activityOn 已经叫停 writer，写路径也停了。
func (c *conn) terminate(why closeInfo) {
	if why.done {
		return
	}
	if why.code == 0 {
		why.code = websocket.StatusNormalClosure
	}
	if why.reason == "" {
		why.reason = reasonPeerClosed
	}
	c.mu.Lock()
	if c.closedThis {
		c.mu.Unlock()
		return
	}
	c.closedThis = true
	c.closed, c.closeCode = true, why.code
	c.mu.Unlock()

	if why.code == websocket.StatusNoStatusRcvd {
		_ = c.ws.CloseNow()
	} else {
		_ = c.ws.Close(why.code, why.reason)
	}

	c.s.mu.Lock()
	if slot := c.mailbox.slot(c.role); *slot == c {
		*slot = nil
	}
	c.s.mu.Unlock()
	c.s.leave(c.mailbox)
	c.cancel()
	c.s.logger.Info("relay disconnected", "mailbox", c.prefix, "role", c.role, "code", int(why.code), "reason", why.reason)
}

// writeLoop：这条连接的 writer。一条连接只有一个：转发给它的帧与探活 ping 都从这里写，
// coder/websocket 的 Write 与 Ping 本来就要求分两个 goroutine（它在写路径上自己串行）。
//
// ping 只在「Idle 内没有写过任何东西」时发：有数据在流动就不必探活。代价是空闲连接每条每 Idle
// 一对 ping/pong（几十字节），量很小。
func (c *conn) writeLoop() {
	ticker := time.NewTicker(c.s.opt.idle)
	defer ticker.Stop()
	lastWrite := time.Now()
	pingData := make([]byte, 8)
	for {
		select {
		case <-c.ctx.Done():
			return
		case frame := <-c.out:
			if !c.write(websocket.MessageBinary, frame) {
				return
			}
			lastWrite = time.Now()
		case <-ticker.C:
			if time.Since(lastWrite) < c.s.opt.idle {
				continue
			}
			if _, err := c.s.opt.rand(pingData); err != nil {
				return
			}
			ctx, cancel := context.WithTimeout(c.ctx, c.s.opt.writeTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				// 没有回应（或写不出去）：空闲太久，断开。
				c.terminate(closeInfo{code: CloseIdle, reason: reasonIdle})
				return
			}
			lastWrite = time.Now()
		}
	}
}

func (c *conn) write(typ websocket.MessageType, data []byte) bool {
	ctx, cancel := context.WithTimeout(c.ctx, c.s.opt.writeTimeout)
	defer cancel()
	if err := c.ws.Write(ctx, typ, data); err != nil {
		go c.terminate(closeInfo{code: websocket.StatusPolicyViolation, reason: reasonSlowPeer})
		return false
	}
	return true
}

// readLoop 逐条读：二进制转发给对端，文本 / 空消息关闭连接。
// touch：记下「对端有动静」（消息、ping、pong 都算），watchdog 据此判断空闲。
func (c *conn) touch() { c.lastSeen.Store(time.Now().UnixNano()) }

// watchdog：在途的 Read 不会被定时器打断，所以空闲单独看：超过 idleTimeout 没有任何动静就断开。
// writer 每 Idle 发一次 ping，健康的空闲连接靠 pong 续命。
func (c *conn) watchdog() {
	tick := c.s.opt.idle / 2
	if tick <= 0 {
		tick = time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			if time.Since(time.Unix(0, c.lastSeen.Load())) > c.s.opt.idleTimeout {
				c.terminate(closeInfo{code: CloseIdle, reason: reasonIdle})
				return
			}
		}
	}
}

func (c *conn) readLoop() closeInfo {
	bucket := newTokenBucket(c.s.opt.rate, c.s.opt.burst)
	for {
		select {
		case <-c.ctx.Done():
			// 连接已经收尾（关闭帧发过了）；读循环跟着停，不再转发。
			return closeInfo{done: true}
		default:
		}
		if !bucket.allow(time.Now()) {
			return closeInfo{code: CloseRateLimited, reason: reasonRateLimited}
		}
		typ, data, err := c.ws.Read(c.ctx)
		if err != nil {
			code := websocket.CloseStatus(err)
			switch {
			case code == websocket.StatusMessageTooBig:
				return closeInfo{code: websocket.StatusMessageTooBig, reason: reasonTooBig}
			case code == websocket.StatusNormalClosure, code == websocket.StatusGoingAway, code == websocket.StatusNoStatusRcvd:
				return closeInfo{code: websocket.StatusNormalClosure, reason: reasonPeerClosed}
			case code > 0:
				return closeInfo{code: code, reason: defaultReason(code)}
			}
			if c.ctx.Err() != nil {
				return closeInfo{done: true}
			}
			return closeInfo{code: websocket.StatusNormalClosure, reason: reasonError}
		}
		c.touch()
		if typ != websocket.MessageBinary {
			return closeInfo{code: websocket.StatusPolicyViolation, reason: reasonText}
		}
		if len(data) == 0 {
			return closeInfo{code: websocket.StatusPolicyViolation, reason: reasonEmpty}
		}
		c.s.forward(c, data)
	}
}

// defaultReason：对端给的关闭原因不回显（可能带它自己的上下文），换成固定文本。
func defaultReason(code websocket.StatusCode) string {
	switch code {
	case websocket.StatusPolicyViolation:
		return reasonText
	case websocket.StatusMessageTooBig:
		return reasonTooBig
	}
	return reasonPeerClosed
}

// tokenBucket 是每条连接每个方向的简单令牌桶。
type tokenBucket struct {
	rate   float64 // 每秒补充的帧数
	burst  float64 // 上限
	tokens float64
	last   time.Time
}

func newTokenBucket(rate, burst float64) *tokenBucket {
	return &tokenBucket{rate: rate, burst: burst, tokens: burst, last: time.Now()}
}

// allow：消耗一个令牌；不够就返回 false（不等待）。
func (b *tokenBucket) allow(now time.Time) bool {
	if d := now.Sub(b.last).Seconds(); d > 0 {
		b.tokens = min(b.burst, b.tokens+d*b.rate)
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// prefix：日志里只写邮箱 id 的前 6 个字符。
func prefix(id string) string {
	if len(id) <= 6 {
		return id
	}
	return id[:6]
}

// validMailboxID：base64url 无补位，正好 22 个字符。
func validMailboxID(id string) bool {
	if len(id) != MailboxIDLen {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(id)
	return err == nil && len(raw) == 16 && base64.RawURLEncoding.EncodeToString(raw) == id
}

// validRelayAuth：base64url 无补位，正好 43 个字符。
func validRelayAuth(auth string) bool {
	if len(auth) != RelayAuthLen {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(auth)
	return err == nil && len(raw) == 32 && base64.RawURLEncoding.EncodeToString(raw) == auth
}
