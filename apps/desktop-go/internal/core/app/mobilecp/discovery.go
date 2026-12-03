package mobilecp

// discovery.go：可选的 mDNS 广告（DNS-SD），只给「已经配过对的手机」刷新电脑的 host:port。
//
// 服务类型 `_nomimobilecp._tcp.local.`（实例名 = 电脑名），TXT 只有下面几项：
//   role=nomi-phone-control  这个服务是什么（别的程序 / 用户能看懂）
//   proto=1                  mobilecp.v1
//   instance=<随机 id>       这台电脑的非秘密标识（userData/mobile-control/discovery.json，0600）
//   host=<配对链接会用的地址>  只是提示（局域网 IPv4 / 用户填的「对外公布的地址」）；端口在 SRV 记录里
//   hostname=<电脑名>        显示用（与实例名相同）
//   pin=<SPKI 指纹>          TLS 公钥固定值：公共信息，配对链接里本来就有
//
// 这里**没有**配对密钥、设备 token、私钥，也没有任何能当凭据用的东西：广告本身不是认证，
// 看到广告不等于连得上（连接照样要设备 token），也不等于能配对（新手机仍然要扫 / 粘配对链接）。
// 开关：mobileCp.allowPhone 开着 + mobileCp.discoverable 没关（默认开）。任何一个不满足就不广告：
// 关闭开关、停服务、控制面没在听都会立刻撤回广告。

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/zeroconf/v2"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
)

// DiscoveryService：mDNS 服务类型（不带域名；完整名是 `_nomimobilecp._tcp.local.`）
const DiscoveryService = "_nomimobilecp"

// DiscoveryDomain：DNS-SD 的域名
const DiscoveryDomain = "local"

// discoveryFile：userData/mobile-control/discovery.json（只放非秘密的实例 id）
const discoveryFile = "discovery.json"

// discoveryProto：TXT 里 proto 的值（mobilecp.v1）
const discoveryProto = "1"

// discoveryRole：TXT 里 role 的值
const discoveryRole = "nomi-phone-control"

// discoverFunc：真正去组包 / 广播的函数（测试替换成记录器，不碰真实组播）。
// name 是 DNS-SD 实例名，text 是 TXT 列表；返回的 shutdown 撤回广告。
type discoverFunc func(name string, port int, text []string) (shutdown func(), err error)

// discoveryState：当前广告的地址（测试与状态用）。公开字段都不含秘密。
type discoveryState struct {
	Active   bool
	Instance string
	Port     int
	Host     string
	Hostname string
	Pin      string
	// Text：按 DNS-SD TXT 形状（"k=v"）的完整列表：用来断言没有秘密混进去
	Text []string
}

// Discovery：mDNS 广告的开关与生命周期（Service 持有）。
type Discovery struct {
	dir string
	// advertise：组播实现（默认 zeroconf.RegisterProxy；测试注入）
	advertise discoverFunc
	// watchNetwork：局域网地址变化时要不要重发广告（生产开；测试）。
	watchNetwork bool
	// observe：测试用回调，广告起停时收到当前状态（可为空，在锁内调用，别改 Discovery）
	observe func(discoveryState)

	mu     sync.Mutex
	intent bool // 用户偏好（mobileCp.discoverable），默认开
	cur    *advertisement
	state  discoveryState
	done   bool // Close 过（之后不再发广告）
	wanted bool // 服务说现在可以广告（开关开着、在监听、没停）

	stopNet func()
	// refreshFn：网络变化时让服务重新算一次目标（Discovery.OnNetworkChange → Service.refreshDiscovery）
	refreshFn func()
}

// advertisement：一条已经发出的广告
type advertisement struct {
	shutdown func()
}

// newDiscovery：dir = userData/mobile-control（实例 id 存在这里）
func newDiscovery(dir string) *Discovery {
	return &Discovery{dir: dir, intent: true, advertise: zeroconfAdvertise, watchNetwork: true}
}

// normalizeMDNSHost：保证传给 zeroconf 的主机名是带尾点的 FQDN（`<name>.<domain>.`）。
// macOS 上 os.Hostname() 返回 `MacBook-cookie.local`（不带尾点），直接传给 zeroconf.RegisterProxy
// 会因内部 strings.HasSuffix(trimDot(h), "local") 为真而跳过补点，导致 miekg/dns 报
// `dns: domain must be fully qualified`，进而令探测与 Shutdown 注销全部失败。
func normalizeMDNSHost(host, domain string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimRight(h, ".")
	dom := strings.Trim(strings.TrimSpace(domain), ".")
	if dom == "" {
		dom = DiscoveryDomain
	}
	suffix := "." + dom
	if len(h) >= len(suffix) && strings.EqualFold(h[len(h)-len(suffix):], suffix) {
		h = h[:len(h)-len(suffix)]
	}
	h = strings.TrimRight(h, ".")
	if h == "" || strings.EqualFold(h, dom) {
		h = "nomi-desktop"
	}
	return h + "." + dom + "."
}

// zeroconfAdvertise：默认实现。RegisterProxy 用给定的主机名与地址组包（不按主机名做 DNS 反查）；
// 地址取本机局域网 IPv4（遥控器只在这一层上用），没有就不起。
func zeroconfAdvertise(instance string, port int, text []string) (func(), error) {
	ips := LANAddresses()
	if len(ips) == 0 {
		return nil, errors.New("no LAN address to advertise")
	}
	host := normalizeMDNSHost(Hostname(), DiscoveryDomain)
	srv, err := zeroconf.RegisterProxy(instance, DiscoveryService, DiscoveryDomain, port, host, ips, text, nil)
	if err != nil {
		return nil, err
	}
	return srv.Shutdown, nil
}

// SetDiscoverable：设置页的「在局域网里被发现」（mobileCp.discoverable）。关 = 立刻撤回广告。
// 只影响广告：认证、监听、已连着的手机关系都不变；也不会让任何新手机能配对。
func (d *Discovery) SetDiscoverable(on bool) {
	d.mu.Lock()
	d.intent = on
	d.mu.Unlock()
}

// Discoverable：用户偏好（默认开）
func (d *Discovery) Discoverable() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.intent
}

// State：当前广告状态（没有广告时 Active = false，但 Instance 仍是这台电脑的实例 id）
func (d *Discovery) State() discoveryState {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.state
	st.Active = d.cur != nil
	return st
}

// Advertising：现在真的在组播广告
func (d *Discovery) Advertising() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cur != nil
}

// DiscoveryRecord：一次广告要公布的东西（全是公开信息）
type DiscoveryRecord struct {
	Port int    // 控制端口（SRV 记录）
	Host string // 配对链接会用的地址（TXT，只是提示）
	Name string // 电脑名（实例名 + TXT）
	Pin  string // TLS 公钥固定值（公共信息）
}

// refreshDiscovery：让广告跟上当前状态。幂等：目标没变就什么也不做，
// 所以开关、偏好、网络、端口任何一个变了都可以直接再调一次。
// 只有「开关开着 + 用户没关掉发现 + 没停 + 控制面在监听」才广告。
func (s *Service) refreshDiscovery() {
	if s == nil || s.discovery == nil {
		return
	}
	s.mu.Lock()
	// 「在局域网里听着」= 开关开着、没停、监听还在、而且真的绑在局域网地址上（不是回环上的那个口子）
	want := s.enabled && !s.stopped && s.ln != nil && sameHost(s.ln.Addr(), "0.0.0.0")
	port := s.port
	s.mu.Unlock()
	rec := DiscoveryRecord{Port: port, Host: s.PreferredHost(), Name: Hostname(), Pin: s.TLSPin()}
	if !want {
		rec.Port = 0
	}
	s.discovery.Apply(want, rec)
}

// discoveryGaveUp：想广告但没广告成（比如组播起不来、本机没有局域网 IPv4）。
// 网络变了（Rescan）时服务会再调一次 refreshDiscovery 重试。
func (s *Service) discoveryGaveUp() bool {
	if s == nil || s.discovery == nil {
		return false
	}
	d := s.discovery
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.wanted && !d.done && d.cur == nil && d.state.Port > 0
}

// Apply：按 want（服务算好的「现在该不该广告」）与偏好起停广告。幂等：目标没变就什么也不做。
// want 为 false 或端口为 0 时撤回广告。
func (d *Discovery) Apply(want bool, rec DiscoveryRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	target := want && d.intent && rec.Port > 0 && !d.done
	if target {
		if d.cur != nil && d.state.Port == rec.Port && d.state.Host == rec.Host &&
			d.state.Hostname == rec.Name && d.state.Pin == rec.Pin {
			return // 已经广告着同样的东西
		}
		d.stopLocked()
		instance := d.instanceLocked()
		text := discoveryTXT(instance, rec)
		name := cleanInstanceName(rec.Name)
		shutdown, err := d.advertise(name, rec.Port, text)
		// 先记下这次的目标，无论成败：同样的目标不再重试，等下一次 Refresh（状态变化 / 网络变化）
		d.wanted = true
		d.state = discoveryState{Instance: instance, Port: rec.Port, Host: rec.Host, Hostname: rec.Name, Pin: rec.Pin}
		if d.watchNetwork {
			d.watchNetworkLocked()
		}
		if err != nil {
			// 起不来只影响发现（手机照样能用配对链接连），不拖累控制服务本身；已开启网络监听以便连上局域网后自动恢复
			log.Printf("[mobilecp] mdns advertise failed: %v", err)
			d.notifyLocked()
			return
		}
		d.cur = &advertisement{shutdown: shutdown}
		d.state.Active = true
		d.state.Text = text
		log.Printf("[mobilecp] mdns advertising %q (%s.%s.) on port %d", name, DiscoveryService, DiscoveryDomain, rec.Port)
		d.notifyLocked()
		return
	}
	d.wanted = want && !d.done
	if d.cur != nil || d.state.Port != 0 {
		d.stopLocked()
		d.stopNetworkLocked()
	}
	d.state = discoveryState{Instance: d.instanceLocked()}
	d.notifyLocked()
}

// Close：停服务时撤回广告，之后不再发（Stop 可重复调用）
func (d *Discovery) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.done = true
	d.wanted = false
	d.stopNetworkLocked()
	d.stopLocked()
}

// watchNetworkLocked：局域网地址换了（DHCP 续租、换网、唤醒）时重发一次广告，
// 否则手机在 mDNS 里看到的还是旧地址。调用方持有 d.mu。
func (d *Discovery) watchNetworkLocked() {
	if d.stopNet != nil {
		return
	}
	d.stopNet = watchLANAddresses(func() { d.OnNetworkChange() })
}

func (d *Discovery) stopNetworkLocked() {
	if d.stopNet != nil {
		d.stopNet()
		d.stopNet = nil
	}
}

// Rescan：网络变了（局域网地址换了 / 回来了）：仍在广告就把当前广告撤回，交给服务用新地址重发。
func (d *Discovery) Rescan() {
	d.mu.Lock()
	had, done := d.cur != nil, d.done
	if had {
		d.stopLocked()
		d.stopNetworkLocked()
		d.state.Port = 0 // 下一次 Refresh 一定认为目标变了
	}
	d.mu.Unlock()
	if !had || done {
		return
	}
	// 撤回不算数：服务要重新算一次目标才会用新地址重发（停掉 / 关了开关时它的目标就是「不广告」）
	d.refresh()
}

// OnNetworkChange：局域网地址变了（DHCP 续租、换网、唤醒）或者组播层发现网络变了：
// 之前没起得来（没有局域网地址）就现在重试；广告着就按新地址重发一次。
func (d *Discovery) OnNetworkChange() {
	d.mu.Lock()
	had, wanted, done := d.cur != nil, d.wanted, d.done
	if had || (wanted && d.state.Port > 0) {
		d.stopLocked()
		d.stopNetworkLocked()
		d.state.Port = 0 // 下一次 Apply 一定认为目标变了
	}
	d.mu.Unlock()
	if done {
		return
	}
	if had || wanted {
		d.refresh()
	}
}

// refresh：服务登记的回调（refreshDiscovery）；测试里也可以不设（那就只在 Apply 时起停）。
func (d *Discovery) refresh() {
	if d.refreshFn != nil {
		d.refreshFn()
	}
}

// watchLANAddresses：轮询本机局域网地址的快照，变了就叫 once（stop 关掉轮询）。
// 不用 netlink / 系统通知：一个 30 秒的比较足够便宜，也跨平台。
func watchLANAddresses(once func()) (stop func()) {
	done := make(chan struct{})
	var onceClose sync.Once
	stopFn := func() { onceClose.Do(func() { close(done) }) }
	prev := strings.Join(LANAddresses(), ",")
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				cur := strings.Join(LANAddresses(), ",")
				if cur != prev {
					prev = cur
					once()
				}
			}
		}
	}()
	return stopFn
}

func (d *Discovery) stopLocked() {
	if d.cur == nil {
		return
	}
	d.cur.shutdown()
	d.cur = nil
	log.Printf("[mobilecp] mdns advertisement withdrawn")
}

func (d *Discovery) notifyLocked() {
	if d.observe != nil {
		st := d.state
		st.Active = d.cur != nil
		d.observe(st)
	}
}

// instanceLocked：实例 id（随机 8 字节 hex，非秘密；第一次用时生成并落盘）。
// 头像 / 名字会变，实例名用「电脑名」，这个 id 只作稳定的非秘密标识。
func (d *Discovery) instanceLocked() string {
	if d.state.Instance != "" {
		return d.state.Instance
	}
	p := filepath.Join(d.dir, discoveryFile)
	if raw, err := os.ReadFile(p); err == nil {
		var f struct {
			Instance string `json:"instance"`
		}
		if json.Unmarshal(raw, &f) == nil {
			if v := cleanInstanceID(f.Instance); v != "" {
				d.state.Instance = v
				return v
			}
		}
	}
	id := "d-" + newDeviceID()
	body, _ := json.MarshalIndent(map[string]string{"instance": id}, "", "  ")
	if err := utils.WritePrivateFileAtomic(p, append(body, '\n')); err != nil {
		log.Printf("[mobilecp] write discovery instance: %v", err)
	}
	d.state.Instance = id
	return id
}

// cleanInstanceID：只认我们自己发的形状（d- + 16 位 hex），设置文件被写坏时当没有
func cleanInstanceID(s string) string {
	rest, ok := strings.CutPrefix(s, "d-")
	if !ok || len(rest) != 16 {
		return ""
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return ""
		}
	}
	return s
}

// discoveryTXT：要公布的 TXT（只有公开信息，见文件头）。值里不能有 = 或控制字符之外的怪东西：
// DNS-SD 的 TXT 是任意字节，但这里全是 ASCII。
func discoveryTXT(instance string, rec DiscoveryRecord) []string {
	txt := []string{"role=" + discoveryRole, "proto=" + discoveryProto, "instance=" + instance}
	if rec.Host != "" {
		txt = append(txt, "host="+rec.Host)
	}
	if rec.Name != "" {
		txt = append(txt, "hostname="+rec.Name)
	}
	if rec.Pin != "" {
		txt = append(txt, "pin="+rec.Pin)
	}
	return txt
}

// DNS-SD 实例名不能有句点（点会把它拆成两个标签）。电脑名里常见的点换成连字符，其余非 ASCII 的去掉。
func cleanInstanceName(name string) string {
	if name == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '.' || r == ' ' || r == '_' || r == '-' || r == '(' || r == ')' || r == '\'':
			b.WriteRune(r)
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			continue
		}
	}
	out := strings.ReplaceAll(b.String(), ".", "-")
	out = strings.TrimSpace(out)
	if len(out) > 63 {
		out = out[:63]
	}
	if out == "" {
		out = "Nomi desktop"
	}
	return out
}
