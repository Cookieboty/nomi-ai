// Package mobilecp：手机控制面（可选的本机控制服务）。
//
// 手机是电脑旁的第二块屏与遥控器，不是独立的云端聊天界面：会话、工具调用、文件与 CLI 登录状态
// 都留在电脑上，电脑必须开着。默认关闭；只有用户在设置里打开「允许手机连接」
// （userData/settings.json 的 `mobileCp.allowPhone`）之后，控制端口才可能绑到局域网地址，
// 否则只听 127.0.0.1。手机连上后走一条受限的专用协议（mobilecp.v1，JSON 行 RPC，见 protocol.go），
// 不是契约 WebSocket（internal/contract/websocket.go 那道口子仍然只听回环、只认每窗口一次性 token，
// 手机拿不到完整契约：没有网关密钥、工作区写入、git、主题、CLI 登录）。
//
// 认证：先凭一次性配对密钥（设置里「配对新手机」生成的短时链接，5 分钟有效）拿到设备凭据，
// 之后每次连接只认设备 token。设备 token 明文只存 OS 钥匙串（go-keyring），
// userData/mobile-control/devices.json 里只有设备元信息（id、名称、创建/最后出现时间）。
// 不保存、也不转发任何 CLI 登录凭据或供应商 API Key。
//
// 可达路径（docs/features/mobile-control-reachability.md）：默认是同一局域网；用户自己搭的通道
// （Tailscale / Headscale / WireGuard / Cloudflare Tunnel / frp）只是另一条把手机送到这个端口的路，
// 认证、协议、TLS 固定值都不变。用户在设置里写一个「对外公布的地址」（`mobileCp.advertisedHost`）
// 之后，配对链接改用它（而不是本机第一个局域网 IPv4）。
package mobilecp

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
)

// SettingsFile：userData/mobile-control/settings.json 里开关的形状
type Settings struct {
	// AllowPhone：允许手机连接。false（默认）= 控制服务只听 127.0.0.1；与 startup.json 一样写入即生效，
	// 不需要重启（宿主订阅 settings.json 的变化重新绑定）。
	AllowPhone bool `json:"allowPhone"`
	// AdvertisedHost：配对链接里对外公布的地址（一个主机名或 IP，不带协议 / 端口 / 路径）。
	// 空（默认）= 本机第一个局域网 IPv4（与以前一样）。用户自己搭了通道（Tailscale / Headscale IP 或
	// MagicDNS 名、Cloudflare Tunnel 的主机名、frp 的远程地址、WireGuard 对端 IP）时写这里。
	// 只有通过 cleanAdvertisedHost 的值才会生效；设置文件里别的写法一律当没设（不报错、不放宽）。
	// 写回时空值会删掉这个键（见 SettingsStore.SaveAdvertisedHost），所以这里不用 omitempty：
	// settings.json 里显式的 "" 与没有这个键一样是「自动」。
	AdvertisedHost string `json:"advertisedHost"`
	// Discoverable：允许手机连接时，是否在局域网里用 mDNS 广告这个控制服务（`_nomimobilecp._tcp`，
	// 只给已经配过对的手机刷新电脑的 host:port）。缺键 = 开（默认）；显式的 `false` 才关。
	// 广告里只有端口、电脑名、非秘密实例 id、公钥固定值与地址提示：没有配对密钥、设备 token、私钥，
	// 看到广告也不能省掉配对。见 discovery.go。
	Discoverable bool `json:"discoverable"`
	// Relay：可选中继（默认关，见 relayconfig.go）
	Relay RelaySettings `json:"relay"`
	// Push：可选的推送提醒（默认关，只发到用户自己的 ntfy，见 push.go）
	Push PushSettings `json:"push"`
	// Port：记住上次控制服务实际监听的端口（重启或开发态热重载时优先复用，减少手机重寻址失败）
	Port int `json:"port,omitempty"`
}

// SettingsStore：userData/settings.json 的一个分区（`mobileCp`），与其他设置共用同一个文件；
// 写回时原样保留别的键（mascot、桌面工具授权……），格式与 internal/core/app/settings 一致（缩进 + 结尾换行）。
type SettingsStore struct {
	path string
}

func NewSettingsStore(path string) *SettingsStore { return &SettingsStore{path: path} }

// Load：没有文件 / 没有这个分区 / 解析失败都按默认（关闭、不公布地址）处理。
// 只有字面量 true 才算打开——设置文件被写坏时宁可关着。
func (s *SettingsStore) Load() Settings {
	// 先给默认值：没有文件 / 没有这个分区时，Discoverable 也得是它的默认（开），不能是零值
	out := Settings{Discoverable: true}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return out
	}
	top, ok := objectOf(raw)["mobileCp"].(map[string]any)
	if !ok {
		return out
	}
	out.AllowPhone, _ = top["allowPhone"].(bool)
	host, _ := top["advertisedHost"].(string)
	out.AdvertisedHost = cleanAdvertisedHost(host)
	// 发现广告：缺键（或值不是 bool）= 开；只有显式的 false 才关（广告本身不是认证，默认按「开」——
	// 真实的广告还要「允许手机连接」也开着，见 discovery.go）
	if v, ok := top["discoverable"].(bool); ok {
		out.Discoverable = v
	}
	out.Relay = loadRelaySettings(top)
	out.Push = loadPushSettings(top)
	if v, ok := top["port"].(float64); ok && v == float64(int(v)) {
		if p := int(v); p >= 1 && p <= 65535 {
			out.Port = p
		}
	}
	return out
}

// SavePort：记住上次控制服务实际监听的端口（mobileCp.port），保留文件里的其他键。
func (s *SettingsStore) SavePort(port int) error {
	return s.Update(func(next map[string]any) {
		if port < 1 || port > 65535 {
			delete(next, "port")
			return
		}
		next["port"] = port
	})
}

// Save：改 mobileCp.allowPhone，保留文件里的其他键。
func (s *SettingsStore) Save(allowPhone bool) error {
	return s.Update(func(next map[string]any) { next["allowPhone"] = allowPhone })
}

// SaveAdvertisedHost：改 mobileCp.advertisedHost（必须是已经通过 CleanAdvertisedHost 的值；空 = 删掉这个键），
// 保留文件里的其他键。
func (s *SettingsStore) SaveAdvertisedHost(host string) error {
	return s.Update(func(next map[string]any) {
		if host == "" {
			delete(next, "advertisedHost")
			return
		}
		next["advertisedHost"] = host
	})
}

// SaveDiscoverable：改 mobileCp.discoverable（保留文件里的其他键）。
// 写 true 时删掉这个键（缺键 = 开），文件里不留默认值。
func (s *SettingsStore) SaveDiscoverable(on bool) error {
	return s.Update(func(next map[string]any) {
		if on {
			delete(next, "discoverable")
			return
		}
		next["discoverable"] = false
	})
}

// Update：读出整个文件、把 mobileCp 分区交给 fn 改（fn 拿到的是副本）、其余键原样写回。
func (s *SettingsStore) Update(fn func(next map[string]any)) error {
	m := map[string]any{}
	if raw, err := os.ReadFile(s.path); err == nil {
		m = objectOf(raw)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	part, _ := m["mobileCp"].(map[string]any)
	next := map[string]any{}
	for k, v := range part {
		next[k] = v
	}
	fn(next)
	m["mobileCp"] = next
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return utils.WritePrivateFileAtomic(s.path, append(b, '\n'))
}

func objectOf(raw []byte) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return map[string]any{}
	}
	return m
}

// CleanAdvertisedHost：把用户在设置里填的「配对链接对外公布的地址」规范化：返回能用的主机名或 IP
// （小写、去空白与 IPv6 方括号），或者空（= 没设，仍用本机局域网 IPv4），以及是否被接受。
//
// 只接受：
//   - IP 字面量（IPv4 / IPv6，IPv6 可以写成带方括号的）；不能是未指定地址（0.0.0.0 / ::）；
//   - 主机名：若干段字母数字与连字符，用「.」连接，每段 1–63 个字符、不以「-」开头 / 结尾，总长 ≤ 253。
//
// 不接受：协议（scheme）、端口、路径 / 查询 / 片段、用户信息（user@）、通配符 `*`、结尾的点、空格与别的字符。
// 空字符串是合法的（= 自动）。本机回环（127.0.0.1 / ::1 / localhost）也算合法：它对局域网里的手机没有用，
// 但设置页只警告、不改写用户的输入。
func CleanAdvertisedHost(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	if len(s) > 260 {
		return "", false
	}
	// IPv6 写成 [::1] 的样子：只去掉方括号，别的形状（带端口等）交给下面判
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	if ip := parseIPStrict(s); ip != nil {
		if ip.IsUnspecified() {
			return "", false
		}
		return ip.String(), true
	}
	if strings.Contains(s, ":") {
		return "", false // 带冒号又不是能解析的 IP：多半是带了端口的写法
	}
	if !validHostname(s) {
		return "", false
	}
	return strings.ToLower(s), true
}

// cleanAdvertisedHost：读设置文件时用：不合规的值当没设（不报错、不放宽 Host 白名单）。
func cleanAdvertisedHost(s string) string {
	v, ok := CleanAdvertisedHost(s)
	if !ok {
		return ""
	}
	return v
}
