package mobilecp

// host.go：用户自己填的「对外公布的地址」（mobileCp.advertisedHost）怎么校验、怎么用来选配对地址、
// 怎么进 Host 白名单与证书 SAN。见 docs/features/mobile-control-reachability.md。
//
// 一条用户自建的通道（Tailscale / Headscale / WireGuard / Cloudflare Tunnel / frp）只是把手机送到
// 这个端口的另一条路：地址由用户提供，Nomi 不内嵌、不自动安装任何隧道工具，也不改认证模型。
// 认证仍然是设备 token + 一次性配对密钥，传输仍然是 TLS + 固定的公钥；这里只让「Host 头等于
// 用户填的那个名字」通过（而不是放开成任意主机名）。

import (
	"net"
	"strings"
)

// parseIPStrict：IP 字面量（可以带 IPv6 的方括号）。与 net.ParseIP 不同，这里拒绝带区域（fe80::1%eth0）
// 与两边有空格这类写法：它们不是能在 Host 头里出现的形状。
func parseIPStrict(s string) net.IP {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return nil // 方括号只在外面那层去一次，里面还带括号的不算
	}
	if s == "" || strings.ContainsAny(s, " \t\r\n/?#@[]") || strings.Contains(s, "%") {
		return nil
	}
	return net.ParseIP(s)
}

// validHostname：一个「看起来正常」的主机名（不解析 DNS）。规则比 RFC 1123 略严：
// ASCII 字母数字与连字符，「.」分段，每段 1–63 个字符、不以「-」开头 / 结尾；总长 ≤ 253。
// 单段名字（如 `studio`）也可以，那是局域网 / 私有 DNS 里常见的名字；只有数字的点分串
// （`1.2.3.4` 这种写坏的 IP）不接受。不接受下划线、通配符、结尾的点、空段（连续的点）。
func validHostname(s string) bool {
	if len(s) == 0 || len(s) > 253 || strings.HasSuffix(s, ".") {
		return false
	}
	allDigitsAndDots := true
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= '0' && c <= '9':
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '-':
				allDigitsAndDots = false
			default:
				return false
			}
		}
	}
	// 纯数字的点分串（1.2.3.4、999.1.1.1）是写坏的 IP，不是主机名
	return !allDigitsAndDots
}

// sameHostName：两个主机名是不是同一个（大小写不敏感，IPv6 字面量统一成不带方括号的形式）。
func sameHostName(a, b string) bool {
	return strings.EqualFold(trimBrackets(a), trimBrackets(b))
}
