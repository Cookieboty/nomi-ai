package mobilecp

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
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
}

// Service：手机控制面。
//
// 监听地址只由开关决定：关闭 = 127.0.0.1（连通了也没有任何方法可用，pair 回 FORBIDDEN），
// 开启 = 0.0.0.0（每个连接都要认证：配对密钥，或设备 token）。
// 不存在「只听局域网不认证」或「藏着 URL 当密码」的形态。
type Service struct {
	dir      string
	settings *SettingsStore
	want     int
	now      func() time.Time
	lan      func() []string
	publish  func(event string, data any)

	pairing *pairingStore
	devices *deviceStore
	// sessions：会话门面（列表 / 历史 / 订阅 / 发送 / 取消 / 批准）；src 可以为 nil
	sessions *sessionFacade

	mu      sync.Mutex
	enabled bool
	stopped bool // Stop 过：不再绑定新的监听（Stop 可重复调用）
	ln      net.Listener
	srv     *http.Server
	port    int // 正在监听（或上次监听的）端口
	conns   map[*conn]struct{}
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
	s := &Service{
		dir:      dir,
		settings: NewSettingsStore(o.SettingsFile),
		want:     o.Port,
		now:      now,
		lan:      lan,
		pairing:  &pairingStore{},
		devices:  newDeviceStore(filepath.Join(dir, deviceStoreFile), now),
		conns:    map[*conn]struct{}{},
		port:     o.Port,
		sessions: &sessionFacade{src: o.Sessions, hub: newLiveHub()},
	}
	s.enabled = s.settings.Load().AllowPhone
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
	return s.bind(allow)
}

// Stop：停止服务并断开所有手机（进程退出时调用）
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
		// 关掉开关 = 断开所有手机。只关监听不会断开已经升级的 WebSocket：
		// 这里显式断开（设备记录与钥匙串里的 token 保留，重新打开后还能连）。
		// 切换监听地址时也一样：旧地址上活着的连接不能再继续用（见 bind）。
		if !allow {
			s.closeConns()
		}
		// 开关变了，进行中的配对链接作废（只有真的有一份时才推事件：重新打开开关时
		// 让 UI 先看到监听地址，而不是先收到一次「配对关了」）
		if s.pairing.active(s.now()) > 0 {
			s.pairing.cancel()
			s.changed()
		}
		if err := s.bind(allow); err != nil {
			// 绑不上（比如没有局域网地址）也保留开关：下次对局域网可见的地址出现时要能用
			log.Printf("[mobilecp] rebind (allowPhone=%v) failed: %v", allow, err)
		}
		s.changed()
	}
	return nil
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
// 这样配过对的手机不会因为开关切换就找不到电脑。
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

	// 换绑地址：旧地址上活着的连接一律断开（开关关闭时 SetAllowPhone 已经断过，这里只管重新绑定）。
	// 先断连接再关监听：反过来的话，仍连着旧监听的新握手会落在一个已经要丢弃的监听上。
	s.closeConns()
	if oldSrv != nil {
		_ = oldSrv.Close() // 等 Serve 返回、关掉监听
	} else if old != nil {
		_ = old.Close()
	}
	ln, err := bindKeepingPort(host, port)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(s.serve), ReadHeaderTimeout: 10 * time.Second}
	s.mu.Lock()
	// 期间 Stop 过：不再起新的监听（否则 Stop 之后又多出一个口子）
	if s.stopped {
		ln.Close()
		s.mu.Unlock()
		return errors.New("mobile control service is stopped")
	}
	if fresh, ok := ln.Addr().(*net.TCPAddr); ok && (port == 0 || fresh.Port == port) {
		s.port = fresh.Port
	}
	s.ln, s.srv = ln, srv
	s.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
	log.Printf("[mobilecp] listening on %s (allowPhone=%v)", ln.Addr(), allow)
	return nil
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

// serve：同一个 HTTP 服务上两种请求——
//   - 普通的 GET：就是 PWA 本身（只是界面，没有口令；见 pwa.go）；
//   - WebSocket 升级：每个连接都要认证——要么是配对（唯一允许在认证前调用的方法），要么带设备 token。
func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	if !isUpgrade(r) {
		s.servePWA(w, r)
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
// Origin 不是控制服务自己的来源、token 不对。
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
	// 来源白名单：空 Origin = 原生客户端（浏览器总会带 Origin）；非空只放行控制服务自己的来源
	// （从本服务提供的 PWA 页面连回来），别的网页一律 403。见 originAllowed。
	opts := &websocket.AcceptOptions{Subprotocols: []string{Protocol}, CompressionMode: websocket.CompressionDisabled}
	if origin := r.Header.Get("Origin"); origin != "" {
		own, ok := s.ownOrigin(r)
		if !ok || !originAllowed(origin, own) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// 预检已经放行了，给库的是同一个来源（不是 "*"）：OriginPatterns 只认主机部分，
		// 所以这里带协议一起比（coder/websocket 对含 "://" 的条目按 scheme://host 匹配）。
		opts.OriginPatterns = []string{own}
	}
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
	c := &conn{s: s, dev: dev, cancel: cancel, frames: make(chan []byte, 16)}
	s.mu.Lock()
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	ws, err := websocket.Accept(w, r, opts)
	if err != nil {
		c.cancel()
		s.forget(c)
		return
	}
	c.ws = ws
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
	c.ws.CloseNow()
}

// hostsHeaderOK：Host 必须是服务器自己的地址（IP 字面量或 localhost）。
// 这挡掉 DNS 重绑定 / 里外不对称的地址，配对密钥因此不会被导到别的名字下。
func (s *Service) hostsHeaderOK(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = trimBrackets(host)
	if host == "" || host == "localhost" {
		return true
	}
	return net.ParseIP(host) != nil
}

// ownOrigin：这个请求自己的来源，「http://」+ 已经过了 hostsHeaderOK 的 Host（原样，含端口）。
// 控制服务只有明文 HTTP（同局域网的手机直接打开，证书 / 加密不在这一版里），所以协议固定 http。
func (s *Service) ownOrigin(r *http.Request) (string, bool) {
	if !s.hostsHeaderOK(r) || r.Host == "" {
		return "", false
	}
	return "http://" + r.Host, true
}

// originAllowed：Origin 必须与控制服务自己的来源完全相同（协议 + 主机名 + 端口）：
//   - https://…、别的端口 / 主机、"null"（沙箱 / file: 页面的 Origin）、带路径的都算不同来源；
//   - 主机名大小写不敏感、省略默认端口（http://192.168.1.20），WebSocket 拨号时浏览器也可能
//     把 http 来源写成 ws://，这两种也按同源处理。
//
// 随机网站即便偷到了设备 token，发过来的 Origin 也是它自己的域名，在这里被挡。
func originAllowed(origin, own string) bool {
	o, err := url.Parse(origin)
	if err != nil || o.Host == "" || o.User != nil || o.Path != "" || o.RawQuery != "" || o.Fragment != "" {
		return false
	}
	n, err := url.Parse(own)
	if err != nil || n.Host == "" {
		return false
	}
	os, ns := strings.ToLower(o.Scheme), strings.ToLower(n.Scheme)
	if os != ns && !(ns == "http" && os == "ws") {
		return false
	}
	return sameHostPort(o, n)
}

func sameHostPort(a, b *url.URL) bool {
	ha, pa := hostAndPort(a)
	hb, pb := hostAndPort(b)
	if ha == "" || ha != hb {
		return false
	}
	if pa == "" {
		pa = defaultPort(a.Scheme)
	}
	if pb == "" {
		pb = defaultPort(b.Scheme)
	}
	return pa != "" && pa == pb
}

func hostAndPort(u *url.URL) (string, string) {
	host := strings.ToLower(trimBrackets(u.Hostname())) // IPv6 字面量统一成不带方括号的形式
	return host, u.Port()
}

func defaultPort(scheme string) string {
	switch strings.ToLower(scheme) {
	case "http", "ws":
		return "80"
	case "https", "wss":
		return "443"
	}
	return ""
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

// PairingLink：生成配对链接（5 分钟、一次性）。返回的 URL 与 JSON 都是口令：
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
	secret, exp := s.pairing.start(s.now)
	p := PairPayload{Version: PairPayloadVersion, Host: s.preferredHost(), Port: port, Secret: secret, Hostname: Hostname()}
	payload = EncodePairPayload(p)
	u := "nomi-phone://pair#" + payload
	s.changed()
	return u, payload, exp.Sub(s.now()), nil
}

// CancelPairing：作废进行中的配对链接（设置页「取消配对」），并推一次 changed()
func (s *Service) CancelPairing() {
	s.pairing.cancel()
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
	s.changed()
	return nil
}

// State：给设置页 / 事件的状态。没有配对密钥、没有 token。
type State struct {
	Enabled      bool     `json:"enabled"`
	Listening    bool     `json:"listening"`
	Address      string   `json:"address"` // 正在监听的地址（开关关着时是 127.0.0.1:端口）
	LANAddresses []string `json:"lanAddresses"`
	PairingOpen  bool     `json:"pairingOpen"` // 有进行中的配对链接
	PairingSecs  int64    `json:"pairingSecs"` // 还剩几秒
	Devices      []Device `json:"devices"`
}

func (s *Service) State() State {
	s.mu.Lock()
	enabled, addr, port := s.enabled, "", s.port
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	s.mu.Unlock()
	left := s.pairing.active(s.now())
	st := State{Enabled: enabled, Listening: addr != "", Address: addr, PairingOpen: left > 0, PairingSecs: int64(left.Seconds()), Devices: s.devices.list()}
	if enabled {
		st.LANAddresses = s.lan()
	}
	_ = port
	return st
}

// hello：自称的身份（hello 的返回）
func (s *Service) hello(dev Device) Hello {
	return Hello{
		Protocol:     ProtocolVersion,
		Server:       hostports.GoProductName,
		DeviceID:     dev.ID,
		DeviceName:   dev.Name,
		Hostname:     Hostname(),
		Reachability: "lan",
		Methods:      methodPlan(),
		Capabilities: []string{"devices.list", "devices.revoke"},
	}
}

// preferredHost：配对链接里让手机连的地址：本机非回环 IPv4 里第一个；没有就退回回环。
func (s *Service) preferredHost() string {
	if ips := s.lan(); len(ips) > 0 {
		return ips[0]
	}
	return Loopback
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
