package mobilecp

// relayconfig.go：可选中继的设置（默认关）。
//
// settings.json 的 mobileCp.relay = {"enabled": bool, "url": "wss://…"}；运营方的访问口令（可选）只进
// OS 钥匙串（条目 mobile-control-relay-access），不写 settings.json。中继是用户自己托管的转发管道：
// 它只看到密文（见 relaycrypto），不是真相源；电脑仍然要开着、联网。

import (
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// keyringRelayAccess：运营方访问口令在钥匙串里的条目名
const keyringRelayAccess = "mobile-control-relay-access"

// maxRelayURL / maxRelayAccessSecret：长度上限
const (
	maxRelayURL          = 512
	maxRelayAccessSecret = 256
)

var (
	// ErrRelayURL：中继地址不合法（只认 wss://；ws:// 只给本机回环，方便本地测试）
	ErrRelayURL = errors.New("relay url must be wss://host[:port][/path] (ws:// only for localhost)")
	// ErrRelayNeedsURL：打开中继却没给地址
	ErrRelayNeedsURL = errors.New("relay url is required to enable the relay")
	// ErrRelayAccessSecret：访问口令只能是 URL 安全的令牌字符（它作为 WebSocket 子协议发送）
	ErrRelayAccessSecret = errors.New("relay access secret must be 1-256 characters of [A-Za-z0-9._~-]")
)

// RelaySettings：settings.json 里的中继分区（Enabled 只有在 URL 合法时才可能为真）
type RelaySettings struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

// RelayConfig：设置页看到的中继状态（不含口令本身）
type RelayConfig struct {
	Enabled         bool   `json:"enabled"`
	URL             string `json:"url"`
	HasAccessSecret bool   `json:"hasAccessSecret"`
}

// CleanRelayURL：规范化中继地址。空 = 没设。只认 wss://（ws:// 仅限 127.0.0.1 / ::1 / localhost）；
// 不能带用户名密码、查询串或片段；去掉结尾的 /。
func CleanRelayURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxRelayURL {
		return "", ErrRelayURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", ErrRelayURL
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "wss":
	case "ws":
		if host != "localhost" {
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				return "", ErrRelayURL
			}
		}
	default:
		return "", ErrRelayURL
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// validRelayAccessSecret：与 cmd/mobilecp-relay 的规则一致
func validRelayAccessSecret(s string) bool {
	if s == "" || len(s) > maxRelayAccessSecret {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '_', c == '~', c == '-':
		default:
			return false
		}
	}
	return true
}

// loadRelaySettings：从 mobileCp 分区读中继设置；写坏了一律按关闭处理
func loadRelaySettings(top map[string]any) RelaySettings {
	m, ok := top["relay"].(map[string]any)
	if !ok {
		return RelaySettings{}
	}
	raw, _ := m["url"].(string)
	clean, err := CleanRelayURL(raw)
	if err != nil {
		return RelaySettings{}
	}
	on, _ := m["enabled"].(bool)
	return RelaySettings{Enabled: on && clean != "", URL: clean}
}

// SaveRelay：改 mobileCp.relay（保留其他键）。关闭且没有地址时删掉整个分区。
func (s *SettingsStore) SaveRelay(r RelaySettings) error {
	return s.Update(func(next map[string]any) {
		if !r.Enabled && r.URL == "" {
			delete(next, "relay")
			return
		}
		next["relay"] = map[string]any{"enabled": r.Enabled, "url": r.URL}
	})
}

// relayAccessSecret：钥匙串里的访问口令（没有 = ""）
func relayAccessSecret() string {
	v, err := keyring.Get(hostports.GoProductName, keyringRelayAccess)
	if err != nil {
		return ""
	}
	return v
}

// SetRelay：设置页的「中继」。accessSecret：nil = 不改；指向 "" = 删掉；其他 = 校验后写钥匙串。
// 打开时必须有合法的 wss 地址。改完会重新调度中继连接（见 refreshRelay）。
func (s *Service) SetRelay(enabled bool, rawURL string, accessSecret *string) error {
	clean, err := CleanRelayURL(rawURL)
	if err != nil {
		return err
	}
	if enabled && clean == "" {
		return ErrRelayNeedsURL
	}
	if accessSecret != nil && *accessSecret != "" && !validRelayAccessSecret(*accessSecret) {
		return ErrRelayAccessSecret
	}
	prevSecret, prevErr := "", error(nil)
	if accessSecret != nil {
		prevSecret, prevErr = keyring.Get(hostports.GoProductName, keyringRelayAccess)
		if *accessSecret == "" {
			if err := keyring.Delete(hostports.GoProductName, keyringRelayAccess); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				return err
			}
		} else if err := keyring.Set(hostports.GoProductName, keyringRelayAccess, *accessSecret); err != nil {
			return err
		}
	}
	next := RelaySettings{Enabled: enabled, URL: clean}
	if err := s.settings.SaveRelay(next); err != nil {
		if accessSecret != nil {
			if prevErr == nil {
				_ = keyring.Set(hostports.GoProductName, keyringRelayAccess, prevSecret)
			} else if errors.Is(prevErr, keyring.ErrNotFound) {
				_ = keyring.Delete(hostports.GoProductName, keyringRelayAccess)
			}
		}
		return err
	}
	s.mu.Lock()
	prev := s.relay
	s.relay = next
	s.mu.Unlock()
	if prev.URL != next.URL || accessSecret != nil {
		// 换了中继 / 换了口令：正在连的 worker 还挂在旧的连接上，全部重来
		s.stopRelay()
	}
	s.refreshRelay()
	s.changed()
	return nil
}

// RelayConfig：当前中继设置（口令只报有没有）
func (s *Service) RelayConfig() RelayConfig {
	s.mu.Lock()
	r := s.relay
	s.mu.Unlock()
	return RelayConfig{Enabled: r.Enabled, URL: r.URL, HasAccessSecret: relayAccessSecret() != ""}
}
