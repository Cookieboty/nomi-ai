package mobilecp

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// Loopback：开关关闭时唯一的监听地址（默认行为：和今天一样，只在本机回环上有个口子）
const Loopback = "127.0.0.1"

// 与现有契约服务端同一口径：握手必须带子协议 mobilecp.v1；token 放在子协议里
// （浏览器不能给 WebSocket 自定义请求头）。
const tokenPrefix = "mobilecp-token."

// Options
type Options struct {
	// UserData：设备元信息写 <UserData>/mobile-control/devices.json
	UserData string
	// SettingsFile：开关所在文件（通常 <UserData>/settings.json，见 SettingsStore）
	SettingsFile string
	// Port：固定端口（0 = 让系统分配）；有设备配对后跟着上次的端口走，手机不用重新配对
	Port int
	// Now：测试注入时钟
	Now func() time.Time
	// LANAddresses：本机的局域网 IPv4（给配对链接选 host；测试可注入）
	LANAddresses func() []string
	// Sessions：电脑侧会话的窄接口（切片 2）。nil = 会话类方法回 UNAVAILABLE（仍可配对、管设备）
	Sessions SessionSource
	// FileRoot：文件传输的根目录（空 = 用户文档下的「Nomi Mobile」）。测试注入，避免写到真的文档目录。
	FileRoot string
}

// Service：手机控制面。
//
// 监听地址只由开关决定：关闭 = 127.0.0.1（连通了也没有任何方法可用，pair 回 FORBIDDEN），
// 开启 = 0.0.0.0（每个连接都要认证：配对密钥，或设备 token）。
// 不存在「只听局域网不认证」或「藏着 URL 当密码」的形态。
//
// 两种监听都只说 TLS（HTTPS + WSS，见 tls.go）：0.0.0.0 上没有任何明文 HTTP / WebSocket 口，
// TLS 起不来就不监听，不回退到明文。
type Service struct {
	dir      string
	settings *SettingsStore
	want     int
	now      func() time.Time
	lan      func() []string
	publish  func(event string, data any)

	pairing *pairingStore
	// short：短码配对（与配对链接并行；令牌只在电脑确认后签发，见 shortcode.go）
	short   *shortCodeStore
	devices *deviceStore
	// certs：控制端口的长期密钥与自签证书（userData/mobile-control/tls/；见 tls.go）
	certs *certStore
	// sessions：会话门面（列表 / 历史 / 订阅 / 发送 / 取消 / 批准）；src 可以为 nil
	sessions *sessionFacade
	// discovery：可选的 mDNS 广告（只公布公开信息；新手机仍然要配对链接，见 discovery.go）
	discovery *Discovery
	// relay：可选中继的设置（默认关；由 mu 保护，见 relayconfig.go / relay.go）
	relay RelaySettings
	// relaySched：中继的调度表（每台设备一个 worker；由 mu 保护，见 relay.go 的 relays）
	relaySched *relayScheduler
	// push：可选的推送提醒（默认关；自己的锁，见 push.go）
	push *pusher
	// files：手机 <-> 电脑的文件传输（只走已鉴权的连接，见 files.go）
	files *fileStore

	mu      sync.Mutex
	enabled bool
	// advertised：用户自己填的「配对链接对外公布的地址」（settings.json 的 mobileCp.advertisedHost）；
	// 空 = 用本机第一个局域网 IPv4。见 host.go 与 docs/features/mobile-control-reachability.md。
	advertised string
	stopped    bool // Stop 过：不再绑定新的监听（Stop 可重复调用）
	ln         net.Listener
	srv        *http.Server
	port       int // 正在监听（或上次监听的）端口
	conns      map[*conn]struct{}
	// onChanged：开关变化后回调（宿主据此重建手机页面 / 托盘等；可为空）
	onChanged []func()
}

func New(o Options) *Service {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	lan := o.LANAddresses
	if lan == nil {
		lan = LANAddresses
	}
	dir := filepath.Join(o.UserData, "mobile-control")
	d := newDiscovery(dir)
	s := &Service{
		dir:       dir,
		discovery: d,
		settings:  NewSettingsStore(o.SettingsFile),
		want:      o.Port,
		now:       now,
		lan:       lan,
		pairing:   &pairingStore{},
		short:     &shortCodeStore{},
		devices:   newDeviceStore(filepath.Join(dir, deviceStoreFile), now),
		certs:     newCertStore(filepath.Join(dir, TLSDir), Hostname(), now),
		conns:     map[*conn]struct{}{},
		port:      o.Port,
		sessions:  &sessionFacade{src: o.Sessions, hub: newLiveHub()},
		files:     newFileStore(o.FileRoot, nil),
	}
	settings := s.settings.Load()
	s.enabled = settings.AllowPhone
	s.advertised = settings.AdvertisedHost
	s.relay = settings.Relay
	s.push = newPusher(settings.Push)
	d.intent = settings.Discoverable
	d.refreshFn = s.refreshDiscovery
	return s
}

// OnChanged：订阅「开关变了」（通道里推 mobilecp.changed 的同一份状态）
func (s *Service) OnChanged(fn func()) { s.onChanged = append(s.onChanged, fn) }

func (s *Service) changed() {
	for _, fn := range s.onChanged {
		fn()
	}
	if s.publish != nil {
		s.publish("mobilecp.changed", s.State())
	}
}

// SetPublisher：把状态变化推给对话窗口（= router.Emit("mobilecp.changed", …)）
func (s *Service) SetPublisher(publish func(event string, data any)) { s.publish = publish }

// SourceEvent：把电脑上的一件事交给门面——toSession 的会话记进水位、推给订阅了它的手机
// （见 sessions.go 的 SourceEvent）。可以在任意 goroutine 上调；门面没接真相源 / 会话 id 不对时什么也不做。
func (s *Service) SourceEvent(toSession string, ev SourceEvent) {
	if s == nil || s.sessions == nil {
		return
	}
	s.sessions.sourceEvent(toSession, ev)
	if validSessionID(toSession) {
		s.pushFromEvent(toSession, ev)
	}
}

// Enabled：开关（「允许手机连接」）
func (s *Service) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// Start：按当前开关开始监听。开关关着 = 只听 127.0.0.1。
// 已经在监听时按新状态重新绑定。
func (s *Service) Start() error {
	s.mu.Lock()
	allow, stopped := s.enabled, s.stopped
	s.mu.Unlock()
	if stopped {
		return errors.New("mobile control service is stopped")
	}
	if err := s.RefreshCert(); err != nil {
		return err
	}
	err := s.bind(allow)
	s.refreshDiscovery()
	s.refreshRelay()
	return err
}

// Stop：停止服务并断开所有手机（进程退出时调用）；同时撤回 mDNS 广告。
func (s *Service) Stop() {
	s.mu.Lock()
	s.stopped = true
	ln, srv := s.ln, s.srv
	s.ln, s.srv = nil, nil
	s.mu.Unlock()
	if srv != nil {
		_ = srv.Close() // 关监听并断开还没升级的 HTTP 连接
	} else if ln != nil {
		_ = ln.Close()
	}
	s.closeConns()
	s.stopRelay()
	if s.discovery != nil {
		s.discovery.Close()
	}
}

// SetAllowPhone：设置页的「允许手机连接」。开 = 绑到局域网（仅限电脑上的有效局域网地址），
// 关 = 断开所有手机、撤销的设备凭据不清（重新打开后它们还能连）、再绑回 127.0.0.1。
func (s *Service) SetAllowPhone(allow bool) error {
	if err := s.settings.Save(allow); err != nil {
		return err
	}
	s.mu.Lock()
	was := s.enabled
	s.enabled = allow
	s.mu.Unlock()
	if was != allow {
		// 发现广告跟着开关走：关 = 立刻撤回（不让局域网里还能「看到」一台已经不对手机开放的电脑）
		s.refreshDiscovery()
		// 关掉开关 = 断开所有手机。只关监听不会断开已经升级的 WebSocket：
		// 这里显式断开（设备记录与钥匙串里的 token 保留，重新打开后还能连）。
		// 切换监听地址时也一样：旧地址上活着的连接不能再继续用（见 bind）。
		if !allow {
			s.closeConns()
			s.stopRelay()
		}
		// 开关变了，进行中的配对链接 / 短码作废（只有真的有一份时才推事件：重新打开开关时
		// 让 UI 先看到监听地址，而不是先收到一次「配对关了」）
		if s.pairing.active(s.now()) > 0 || s.short.active(s.now()) > 0 || s.short.pendingView() != nil {
			s.pairing.cancel()
			if p := s.short.cancel(); p != nil {
				p.finish(nil, errShortCodeCancelled)
			}
			s.changed()
		}
		if err := s.bind(allow); err != nil {
			// 绑不上（比如没有局域网地址）也保留开关：下次对局域网可见的地址出现时要能用
			log.Printf("[mobilecp] rebind (allowPhone=%v) failed: %v", allow, err)
		}
		// 中继跟着开关走：关 = 断开所有中继 worker，开 = 按已配对的设备重新连上
		s.refreshRelay()
		s.changed()
	}
	return nil
}

// SetAdvertisedHost：设置页的「配对链接用的地址」。host 是主机名或 IP（空 = 自动用本机局域网 IPv4），
// 先经 CleanAdvertisedHost 校验：带协议、端口、路径、用户信息、通配符的一律 BAD_INPUT。
//
// 生效范围：之后生成的配对链接改用这个地址；它同时进 Host 白名单（只认这一个名字）
// 与证书的 SAN（用同一把密钥重签，公钥不变，已配对手机的固定值不变）。认证模型不变：
// 设备 token、一次性配对密钥、Origin / Host 校验、TLS 全部照旧。
func (s *Service) SetAdvertisedHost(host string) error {
	clean, ok := CleanAdvertisedHost(host)
	if !ok {
		return errCode(CodeBadInput, "advertised host must be an IP or a hostname, without scheme, port, path or wildcard")
	}
	// 地址变了 = 证书要覆盖的地址变了：先在内存里换掉，发不出新证书就改回去（不留一个证书覆盖不到的地址）
	s.mu.Lock()
	prev, listening := s.advertised, s.ln != nil
	s.advertised = clean
	s.mu.Unlock()
	if err := s.RefreshCert(); err != nil {
		s.mu.Lock()
		s.advertised = prev
		s.mu.Unlock()
		_ = s.RefreshCert()
		return err
	}
	if err := s.settings.SaveAdvertisedHost(clean); err != nil {
		s.mu.Lock()
		s.advertised = prev
		s.mu.Unlock()
		_ = s.RefreshCert()
		return err
	}
	if prev == clean {
		return nil
	}
	// 广告里的 host 提示跟着变（端口没变，手机那边的地址通常也不变：TXT 只是提示）
	s.refreshDiscovery()
	// 换地址本身不改认证：已经连着的手机照常在线（它们用的是 token，不是链接里的地址）。
	// 进行中的配对链接作废：它广告的是旧地址，扫了也连不上新名字（只有在监听时才会有配对链接）。
	if listening && s.pairing.active(s.now()) > 0 {
		s.pairing.cancel()
	}
	s.changed()
	return nil
}

// SetDiscoverable：设置页的「在局域网里被发现」（mDNS 广告，settings.json 的 mobileCp.discoverable）。
// 只决定广不广告；关掉立刻撤回。广告里只有公开信息，不改变认证：新手机照样要配对链接，
// 已配对的手机用它刷新 host:port 之后仍然要用保存的 token + 公钥固定值连（见 discovery.go）。
func (s *Service) SetDiscoverable(on bool) error {
	s.mu.Lock()
	was, stopped := s.discovery.Discoverable(), s.stopped
	s.mu.Unlock()
	if was == on {
		return nil
	}
	if err := s.settings.SaveDiscoverable(on); err != nil {
		return err
	}
	s.discovery.SetDiscoverable(on)
	if !stopped {
		s.refreshDiscovery()
	}
	s.changed()
	return nil
}

// Discoverable：设置页的开关（默认开：开关开着就广告）
func (s *Service) Discoverable() bool {
	if s.discovery == nil {
		return false
	}
	return s.discovery.Discoverable()
}

// AdvertisedHost：当前的对外公布地址（空 = 自动用本机局域网 IPv4）
func (s *Service) AdvertisedHost() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.advertised
}

// listenAt：按 host 的地址族起监听（IPv4 指定成 "0.0.0.0" / "127.0.0.1" 一律走 tcp4，
// 不让 "0.0.0.0" 监听同时覆盖 IPv6）。
func listenAt(host string, port int) (net.Listener, error) {
	network := "tcp"
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		network = "tcp4"
	}
	return net.Listen(network, net.JoinHostPort(host, strconv.Itoa(port)))
}

// bindTries：上一次的端口还在系统里（TIME_WAIT / 刚关掉的监听还没完全释放）时重试几次，
// 尽量保持同一个端口——配过对的手机不会因为开关切换就找不到电脑。
const bindTries = 5

func bindKeepingPort(host string, port int) (net.Listener, error) {
	var err error
	for i := 0; i < bindTries; i++ {
		if port == 0 {
			return listenAt(host, 0)
		}
		var ln net.Listener
		if ln, err = listenAt(host, port); err == nil {
			return ln, nil
		}
		time.Sleep(time.Duration(10*(i+1)) * time.Millisecond)
	}
	// 端口实在用不了：退回系统分配的端口（手机用配对链接 / hello 里的端口重连，不靠记住地址）
	return listenAt(host, 0)
}

// bind：换监听先关旧的再开新的（同一端口上两者不能并存），并尽量保持同一个端口，
// 这样配过对的手机不会因为开关切换就找不到电脑。证书覆盖的地址随监听一起更新：
// 开 = 局域网地址，关 = 回环（见 RefreshCert）。
func (s *Service) bind(allow bool) error {
	host := Loopback
	if allow {
		host = "0.0.0.0"
	}
	s.mu.Lock()
	old, oldSrv := s.ln, s.srv
	if old != nil && sameHost(old.Addr(), host) {
		s.mu.Unlock()
		return nil
	}
	port := s.port
	s.ln, s.srv = nil, nil
	s.mu.Unlock()

	// 证书必须先就位：没有证书就根本不监听（不回退到明文 HTTP）。
	if err := s.RefreshCert(); err != nil {
		return err
	}

	// 换绑地址：旧地址上活着的连接一律断开（开关关闭时 SetAllowPhone 已经断过，这里只管重新绑定）。
	// 先断连接再关监听：反过来的话，仍连着旧监听的新握手会落在一个已经要丢弃的监听上。
	s.closeConns()
	if oldSrv != nil {
		_ = oldSrv.Close() // 等 Serve 返回、关掉监听
	} else if old != nil {
		_ = old.Close()
	}
	raw, err := bindKeepingPort(host, port)
	if err != nil {
		return err
	}
	// TLS 就在监听上做：连接的第一个字节必须是 ClientHello，明文 HTTP 在这之前就被拒掉，
	// 没有任何请求会进到 serve。
	ln := tls.NewListener(raw, s.certs.tlsConfig())
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.serve),
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	s.mu.Lock()
	// 期间 Stop 过：不再起新的监听（否则 Stop 之后又多出一个口子）
	if s.stopped {
		ln.Close()
		s.mu.Unlock()
		return errors.New("mobile control service is stopped")
	}
	if fresh, ok := raw.Addr().(*net.TCPAddr); ok && (port == 0 || fresh.Port == port) {
		s.port = fresh.Port
	}
	s.ln, s.srv = ln, srv
	s.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
	// mDNS 广告跟着监听走（端口可能变了）：放在最后，这时 s.ln / s.port 都已经是新的
	s.refreshDiscovery()
	// 只记地址与开关：私钥、配对密钥都不进日志。
	log.Printf("[mobilecp] listening on %s over TLS (allowPhone=%v)", raw.Addr(), allow)
	return nil
}

// certSANs：当前证书要覆盖的地址：开关开着 = 本机现在的局域网 IPv4（加上回环与 localhost），
// 关着 = 只有回环与 localhost（方案要求：TLS 在两种监听上都开，证书不必广告局域网地址）。
// 用户填了「对外公布的地址」时也放进去（主机名进 DNS SAN，IP 进 IP SAN），让证书如实描述它服务的地址；
// 手机 App / 测试只固定公钥，重签用同一把密钥，固定值不变。
func (s *Service) certSANs() []string {
	s.mu.Lock()
	allow, advertised := s.enabled, s.advertised
	s.mu.Unlock()
	sans := []string{"127.0.0.1", "localhost"}
	if allow {
		sans = append(sans, s.lan()...)
		if advertised != "" {
			sans = append(sans, advertised)
		}
	}
	return normalizeSANs(sans)
}

// RefreshCert：按当前开关与本机的局域网地址核对证书，必要时用同一把密钥重签（SAN 变了 / 证书快到期）。
// 公钥不变，所以已经配对、固定了公钥的手机不受影响；只是新地址能继续被证书覆盖。
// 宿主在开机 / 唤醒 / 网络切换时调用它（main.go），不必重启服务。
func (s *Service) RefreshCert() error {
	_, err := s.certs.load(s.certSANs())
	if err != nil {
		log.Printf("[mobilecp] tls: %v", err)
	}
	return err
}

// TLSPin：配对载荷里的 TLS 固定值 = 当前证书公钥（SPKI）的 SHA-256，小写 hex（64 字符）。
// 公钥不变就一直是这个值（重签证书、换 SAN 都不变）；恢复公钥不涉及任何秘密，可以显示。
func (s *Service) TLSPin() string { return s.certs.pin() }

// CertPEM：当前的自签证书（只有公钥证书，没有私钥）。不经网络提供（手机按配对链接里的公钥固定），
// 留给测试与诊断核对。
func (s *Service) CertPEM() []byte { return s.certs.certBytes() }

// PreferredHost：配对链接里手机该连的地址：用户填了「对外公布的地址」就用它（用户自己搭的通道，
// Tailscale / Headscale / WireGuard 的地址或 MagicDNS 名、Cloudflare Tunnel 的主机名、frp 的远程地址）；
// 否则是本机非回环 IPv4 里第一个（同一局域网）；都没有就退回回环。
func (s *Service) PreferredHost() string {
	if !s.Enabled() {
		return Loopback
	}
	s.mu.Lock()
	advertised := s.advertised
	s.mu.Unlock()
	if advertised != "" {
		return advertised
	}
	if ips := s.lan(); len(ips) > 0 {
		return ips[0]
	}
	return Loopback
}

func sameHost(a net.Addr, host string) bool {
	t, ok := a.(*net.TCPAddr)
	if !ok {
		return false
	}
	if host == Loopback {
		return t.IP.IsLoopback()
	}
	return t.IP.IsUnspecified()
}

// Addr：当前监听的地址（没在听时为空）
func (s *Service) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Port：当前 / 上次的端口
func (s *Service) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

// serve：这个 HTTPS 服务只说 WebSocket（mobilecp.v1）：每个连接都要认证——要么是配对（唯一允许在认证前
// 调用的方法），要么带设备 token。手机端只有原生 App（apps/mobile），不提供任何网页、静态文件或证书下载：
// 普通 HTTP 请求一律 404（不暴露版本、不设缓存）。
//
// 明文 HTTP 到不了这里：监听上就是 TLS（见 bind）。
func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	if !isUpgrade(r) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	s.serveWS(w, r)
}

func isUpgrade(r *http.Request) bool {
	if r.Header.Get("Sec-WebSocket-Key") != "" || r.Header.Get("Sec-WebSocket-Version") != "" {
		return true
	}
	for _, v := range splitList(r.Header.Get("Connection")) {
		if strings.EqualFold(v, "upgrade") {
			return true
		}
	}
	return false
}

// serveWS：升级前就挡掉：Host 不是自己、没有子协议（浏览器的简单跨站请求带不了）、
// 带了 Origin（只有浏览器里的网页会带）、token 不对。
func (s *Service) serveWS(w http.ResponseWriter, r *http.Request) {
	if !s.hostsHeaderOK(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var token string
	hasProto := false
	if raw := r.Header.Get("Sec-WebSocket-Protocol"); raw != "" {
		for _, p := range splitList(raw) {
			switch {
			case p == Protocol:
				hasProto = true
			case len(p) > len(tokenPrefix) && p[:len(tokenPrefix)] == tokenPrefix:
				token = p[len(tokenPrefix):]
			}
		}
	}
	if !hasProto {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// 来源：手机只有原生 App，它不带 Origin。任何带 Origin 的握手都来自浏览器里的网页（这里不提供网页），
	// 一律 403，哪怕 token 有效：偷到 token 的网页也连不进来。
	if r.Header.Get("Origin") != "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	opts := &websocket.AcceptOptions{Subprotocols: []string{Protocol}, CompressionMode: websocket.CompressionDisabled}
	var dev *Device
	if token != "" {
		d, ok := s.devices.authenticate(token)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		dev = d
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{s: s, dev: dev, reason: s.reachabilityForRequest(r), cancel: cancel, frames: make(chan []byte, 16)}
	// 先登记再升级：升级期间关掉「允许手机连接」也能被 closeConns 叫停（它只 cancel，不碰 c.t）
	s.mu.Lock()
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	ws, err := websocket.Accept(w, r, opts)
	if err != nil {
		c.cancel()
		s.forget(c)
		return
	}
	c.t = newWSTransport(ws)
	if ctx.Err() != nil {
		// 升级期间被叫停了：不进读循环
		s.forget(c)
		return
	}
	defer func() {
		c.cancel()
		s.forget(c)
	}()
	c.loop(ctx)
}

func (s *Service) forget(c *conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	if c.t != nil {
		c.t.Close()
	}
}

// hostsHeaderOK：Host 必须是服务器自己的地址：回环（127.0.0.1 / ::1 / localhost）、IP 字面量（与以前一样），
// 或者用户在设置里填的「对外公布的地址」（主机名：只认这一个名字，见 host.go）。
// 这挡掉 DNS 重绑定 / 里外不对称的地址（别的域名不解析、不认），配对密钥因此不会被导到别的名字下：
// 随机的域名、用户没填过的隧道主机名一律不认。填了主机名不等于放开任意 IP：IP 字面量照旧全部接受。
func (s *Service) hostsHeaderOK(r *http.Request) bool {
	s.mu.Lock()
	enabled, advertised := s.enabled, s.advertised
	s.mu.Unlock()
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = trimBrackets(host)
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	if net.ParseIP(host) != nil {
		return true
	}
	// 主机名：只认用户填的那一个（大小写不敏感，别的名字不解析、不放行）。
	// 开关关着时不认：那时只监听回环，手机上根本到不了（与以前一样只认回环）。
	return enabled && advertised != "" && sameHostName(host, advertised)
}

// closeConns：断开所有连接（撤销设备、关闭开关时）
func (s *Service) closeConns() {
	s.mu.Lock()
	conns := s.conns
	s.conns = map[*conn]struct{}{}
	s.mu.Unlock()
	for c := range conns {
		c.cancel()
	}
}

// closeDevice：断开用某台手机 token 连着的连接（撤销后立即生效）
func (s *Service) closeDevice(id string) {
	s.mu.Lock()
	var hit []*conn
	for c := range s.conns {
		if c.dev != nil && c.dev.ID == id {
			hit = append(hit, c)
		}
	}
	s.mu.Unlock()
	for _, c := range hit {
		c.cancel()
	}
}

// ---- 设置页 ----

// PairingLink：生成配对链接（5 分钟、一次性）。返回的 URL 与 JSON 都是口令（其中的 TLS 固定值是
// 公钥的指纹，不是秘密）：
// 只交给设置页显示 / 编码成二维码，不写日志、不进诊断、不推送给订阅者。
// 开关关着 / 没在监听时回 FORBIDDEN / UNAVAILABLE；成功或重新生成后推一次 changed()
// （状态里只有 pairingOpen / pairingSecs，没有链接本身）。
func (s *Service) PairingLink() (url, payload string, expiresIn time.Duration, err error) {
	if !s.Enabled() {
		return "", "", 0, errCode(CodeForbidden, "phone access is off")
	}
	port := s.Port()
	if port == 0 || s.Addr() == "" {
		return "", "", 0, errCode(CodeUnavailable, "mobile control service is not running")
	}
	pin := s.TLSPin()
	if pin == "" {
		// 没有证书就没有可以固定的公钥：宁可报错，也不发一条「只能明文连」的配对链接
		return "", "", 0, errCode(CodeUnavailable, "mobile control TLS is not ready")
	}
	secret, exp := s.pairing.start(s.now)
	p := PairPayload{
		Version: PairPayloadVersion, Host: s.PreferredHost(), Port: port,
		Secret: secret, Hostname: Hostname(), TLS: &TLSInfo{SPKISHA256: pin},
	}
	payload = EncodePairPayload(p)
	u := "nomi-phone://pair#" + payload
	s.changed()
	return u, payload, exp.Sub(s.now()), nil
}

// CancelPairing：作废进行中的配对链接（设置页「取消配对」），并推一次 changed()。
// 不影响并行的短码配对（短码用 CancelShortCode）。
func (s *Service) CancelPairing() {
	s.pairing.cancel()
	s.changed()
}

// ShortCode：生成一组短码（5 分钟、最多 5 次猜错）。明文只在这一次返回里出现，
// 不写日志、不进状态、不进事件。短码本身不能授权：手机 pair.offer 之后，必须由
// 电脑用户调用 ConfirmPair 才会签发令牌。重新生成会作废上一组及其中待确认的请求。
// 开关关着 / 没在监听 / TLS 没就绪时回 FORBIDDEN / UNAVAILABLE。
func (s *Service) ShortCode() (code string, expiresIn time.Duration, err error) {
	if !s.Enabled() {
		return "", 0, errCode(CodeForbidden, "phone access is off")
	}
	if s.Port() == 0 || s.Addr() == "" {
		return "", 0, errCode(CodeUnavailable, "mobile control service is not running")
	}
	if s.TLSPin() == "" {
		return "", 0, errCode(CodeUnavailable, "mobile control TLS is not ready")
	}
	code, exp, displaced := s.short.start(s.now)
	if displaced != nil {
		displaced.finish(nil, errShortCodeCancelled)
	}
	s.changed()
	return code, exp.Sub(s.now()), nil
}

// CancelShortCode：作废进行中的短码与待确认请求（设置页「收起短码」）
func (s *Service) CancelShortCode() {
	if p := s.short.cancel(); p != nil {
		p.finish(nil, errShortCodeCancelled)
	}
	s.changed()
}

// ConfirmPair：电脑用户确认这台正在等待的手机后，才签发设备令牌，并只写回那条
// pair.offer 连接。id 是状态里 pendingPair.id。短码随后作废。
func (s *Service) ConfirmPair(id string) error {
	if id == "" {
		return errShortPendingGone
	}
	p := s.short.takePendingAndVoid(id)
	if p == nil {
		return errShortPendingGone
	}
	dev, token, relay, err := s.devices.issue(p.name, p.digest)
	if err != nil {
		// 短码已作废：把请求结束掉，避免手机一直等
		p.finish(nil, errCode(CodeInternal, "could not store the device credential"))
		s.changed()
		return errCode(CodeInternal, "could not store the device credential")
	}
	s.changed()
	s.refreshRelay()
	p.finish(PairResult{Device: dev, Token: token, Protocol: ProtocolVersion, Relay: relay}, nil)
	return nil
}

// RejectPair：电脑拒绝这台手机。不签发令牌；短码作废（需重新生成）。
func (s *Service) RejectPair(id string) error {
	if id == "" {
		return errShortPendingGone
	}
	p := s.short.takePendingAndVoid(id)
	if p == nil {
		return errShortPendingGone
	}
	p.finish(nil, errCode(CodeForbidden, "pairing was declined"))
	s.changed()
	return nil
}

// abortShortOffer：pair.offer 的连接在确认前结束（手机断开 / 循环退出）。
// 作废短码，不签发令牌。已经 take 走的请求不受影响。
func (s *Service) abortShortOffer(c *conn) {
	p := s.short.takePendingOfAndVoid(c)
	if p == nil {
		return
	}
	p.finish(nil, errShortCodeCancelled)
	s.changed()
}

// Devices：已配对的手机（不含任何 token）
func (s *Service) Devices() []Device { return s.devices.list() }

// RevokeDevice：电脑（设置页 / 契约 mobileCp.revokeDevice）撤销任意一台手机；它之后再用 token 连一律被拒。
// 不存在的设备回 NOT_FOUND。这是唯一能撤销别的设备的入口：手机协议上的 devices.revoke 只能撤销自己
// （见 protocol.go 的 dispatch / 撤销范围）。
func (s *Service) RevokeDevice(id string) error {
	ok, err := s.devices.revoke(id)
	if err != nil {
		return err
	}
	if !ok {
		return errCode(CodeNotFound, "unknown device")
	}
	s.closeDevice(id)
	// 中继 worker 跟着设备走：撤销后这个邮箱不再连（钥匙串里的 relayKey 也已经删了）
	s.refreshRelay()
	s.changed()
	return nil
}

// State：给设置页 / 事件的状态。没有配对密钥、没有短码、没有 token。
type State struct {
	Enabled      bool     `json:"enabled"`
	Listening    bool     `json:"listening"`
	Address      string   `json:"address"` // 正在监听的地址（开关关着时是 127.0.0.1:端口）
	LANAddresses []string `json:"lanAddresses"`
	// AdvertisedHost：用户在设置里填的「配对链接对外公布的地址」（空 = 自动用本机局域网 IPv4）
	AdvertisedHost string `json:"advertisedHost"`
	// Discoverable：「在局域网里被发现」（mDNS 广告，settings.json 的 mobileCp.discoverable，默认开）。
	// 只在「允许手机连接」开着时生效；它不是凭据（见 discovery.go）。
	Discoverable bool `json:"discoverable"`
	// PairingHost：配对链接现在实际会广告的地址（用户填的那个，或本机第一个局域网 IPv4，或回环）。
	// 给设置页显示「手机会连到这里」用；开关关着时是 127.0.0.1。
	PairingHost string `json:"pairingHost"`
	// PairingReachability：PairingHost 对应的可达路径："lan"（局域网）/ "tunnel"（用户自己搭的通道）/
	// "loopback"（只在本机，手机连不上）
	PairingReachability string `json:"pairingReachability"`
	PairingOpen         bool   `json:"pairingOpen"` // 有进行中的配对链接
	PairingSecs         int64  `json:"pairingSecs"` // 还剩几秒
	// ShortCodeOpen / ShortCodeSecs：有进行中的短码（状态里没有短码本身）
	ShortCodeOpen bool  `json:"shortCodeOpen"`
	ShortCodeSecs int64 `json:"shortCodeSecs"`
	// PendingPair：正在等电脑确认的手机（只有 id 与显示名；没有短码、没有令牌）
	PendingPair *PendingPair `json:"pendingPair,omitempty"`
	Devices     []Device     `json:"devices"`
	// TLSPin：控制服务证书公钥的固定值（SPKI 的 SHA-256 hex）。公共信息，配对链接里也是它；
	// 设置页显示指纹给用户核对，手机 App 按它固定证书。
	TLSPin string `json:"tlsPin"`
	// Relay：可选的自托管中继（默认关；只转发密文，不是真相源）：设置 + 连接状态
	Relay RelayState `json:"relay"`
	// Push：可选的推送提醒（默认关；只发到用户自己的 ntfy，正文不带会话内容）
	Push PushState `json:"push"`
	// FileTransfer：落盘位置与单文件上限（没有文件内容、没有临时路径）
	FileTransfer FileTransferState `json:"fileTransfer"`
}

// RelayState：设置页看到的中继（设置 + 连接状态）。没有访问口令本身、没有 relayKey、没有邮箱名。
type RelayState struct {
	RelayConfig
	RelayStatus
}

func (s *Service) State() State {
	s.mu.Lock()
	enabled, addr := s.enabled, ""
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	s.mu.Unlock()
	left := s.pairing.active(s.now())
	shortLeft := s.short.active(s.now())
	host := s.PreferredHost()
	st := State{
		Enabled: enabled, Listening: addr != "", Address: addr,
		AdvertisedHost: s.AdvertisedHost(),
		Discoverable:   s.Discoverable(),
		PairingHost:    host, PairingReachability: s.reachabilityOf(host),
		PairingOpen: left > 0, PairingSecs: int64(left.Seconds()),
		ShortCodeOpen: shortLeft > 0, ShortCodeSecs: int64(shortLeft.Seconds()),
		PendingPair: s.short.pendingView(),
		Devices:     s.devices.list(),
		TLSPin:      s.certs.pin(),
		Relay:       RelayState{RelayConfig: s.RelayConfig(), RelayStatus: s.RelayStatus()},
		Push:        s.PushState(),
		FileTransfer: s.files.state(),
	}
	if enabled {
		st.LANAddresses = s.lan()
	}
	return st
}

// Reachability：hello.reachability / 状态里的可达路径。它是「手机这次是怎么找到电脑的」，
// 不是认证级别：三种路径上的认证、协议与 TLS 固定完全一样。
const (
	// ReachabilityLAN：直连局域网（本机局域网 IPv4）
	ReachabilityLAN = "lan"
	// ReachabilityTunnel：用户自己搭的通道（Tailscale / Headscale / WireGuard / Cloudflare Tunnel / frp……）：
	// 这次连接的 Host 就是用户在设置里填的「对外公布的地址」，不是局域网地址、也不是回环
	ReachabilityTunnel = "tunnel"
	// ReachabilityLoopback：只在本机（开关关着，或没有局域网地址也没填地址）
	ReachabilityLoopback = "loopback"
)

// reachabilityOf：host 属于哪种可达路径
func (s *Service) reachabilityOf(host string) string {
	s.mu.Lock()
	enabled, advertised := s.enabled, s.advertised
	s.mu.Unlock()
	return classifyReachability(host, enabled, advertised, s.lan())
}

// classifyReachability：reachabilityOf 的纯函数部分（不拿锁）：
//   - 回环 / localhost，或者开关关着（只监听回环，这台电脑对外没有别的地址）→ loopback；
//   - 用户填的地址（主机名大小写不敏感；IP 按数值比较）→ tunnel；
//   - 本机现在的局域网地址 → lan；
//   - 别的名字 / 别的 IP（用户没填过的）→ tunnel：手机只能经一条本机不知道名字的通道才到得了这里。
func classifyReachability(host string, enabled bool, advertised string, lan []string) string {
	if !enabled {
		return ReachabilityLoopback
	}
	host = trimBrackets(host)
	if host == "" || strings.EqualFold(host, "localhost") {
		return ReachabilityLoopback
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return ReachabilityLoopback
	}
	if advertised != "" {
		if aip := net.ParseIP(advertised); aip != nil && ip != nil && aip.Equal(ip) {
			return ReachabilityTunnel
		}
	}
	if ip == nil {
		if advertised != "" && sameHostName(host, advertised) {
			return ReachabilityTunnel
		}
		for _, addr := range lan {
			if strings.EqualFold(host, trimBrackets(addr)) {
				return ReachabilityLAN
			}
		}
		return ReachabilityTunnel
	}
	for _, addr := range lan {
		if aip := net.ParseIP(trimBrackets(addr)); aip != nil && aip.Equal(ip) {
			return ReachabilityLAN
		}
	}
	return ReachabilityTunnel
}

// reachabilityForRequest：这条连接是从哪条路来的（看 Host 头；Host 已经过 hostsHeaderOK）。
func (s *Service) reachabilityForRequest(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return s.reachabilityOf(trimBrackets(host))
}

// hello：自称的身份（hello 的返回）。reachability 是这条连接走的路（lan / tunnel / loopback），
// 不是新的认证模型：同一个 token、同一份协议、同一个公钥固定。
func (s *Service) hello(dev Device, reachability string) Hello {
	return Hello{
		Protocol:     ProtocolVersion,
		Server:       hostports.GoProductName,
		DeviceID:     dev.ID,
		DeviceName:   dev.Name,
		Hostname:     Hostname(),
		Reachability: reachability,
		// TLS：这一版只走局域网 + 固定公钥；手机 App 在第一次握手后也核对 hello.tlsPin 与配对链接里的一致
		TLS:          TLSInfo{SPKISHA256: s.TLSPin()},
		Methods:      methodPlan(),
		Capabilities: []string{"devices.list", "devices.revoke"},
	}
}

// LANAddresses：本机的局域网 IPv4（回环与链路本地除外），最常见的局域网网卡排前面。
func LANAddresses() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipn.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}

// Hostname：电脑名（给手机显示，不参与认证）
func Hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

func trimBrackets(h string) string {
	if len(h) >= 2 && h[0] == '[' && h[len(h)-1] == ']' {
		return h[1 : len(h)-1]
	}
	return h
}

func splitList(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			v := s[start:i]
			for len(v) > 0 && (v[0] == ' ' || v[0] == '\t') {
				v = v[1:]
			}
			for len(v) > 0 && (v[len(v)-1] == ' ' || v[len(v)-1] == '\t') {
				v = v[:len(v)-1]
			}
			if v != "" {
				out = append(out, v)
			}
			start = i + 1
		}
	}
	return out
}
