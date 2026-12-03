package mobilecprelay

// handshake.go：子协议里的认证。
//
// 认证只走 Sec-WebSocket-Protocol（任何 WebSocket 客户端都能设，不依赖自定义请求头；协议 v1 起就是这样），
// 所以一条连接要带三个（配了访问口令时四个）子协议：
//
//	Sec-WebSocket-Protocol: nomi-relay.v1,
//	                        nomi-relay-role.desktop,
//	                        nomi-relay-auth.<43 字符的 relayAuth>,
//	                        nomi-relay-access.<访问口令>         ← 只有运营方配了口令才有
//
// 顺序随意，大小写按 WebSocket 的规矩敏感（子协议名大小写敏感）。服务器只回 nomi-relay.v1。
// 检查全部在升级之前完成；失败一律 401，响应里不说缺的是哪个、也不回显收到的值（那等于把
// relayAuth / 口令写进对端的日志）。relayAuth 只在这一步与邮箱记下的 SHA-256 比较。

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
)

var (
	// errNoProtocol / errNoRole / errNoAuth / errBadAccess：只给日志用，响应里统一是 401。
	errNoProtocol   = errors.New("missing nomi-relay.v1 subprotocol")
	errNoRole       = errors.New("missing or unknown role subprotocol")
	errNoAuth       = errors.New("missing or malformed relay auth subprotocol")
	errBadAccess    = errors.New("access secret missing or wrong")
	errAccessSet    = errors.New("access secret configured but not presented")
	errAuthMismatch = errors.New("relay auth does not match this mailbox")
	errMailboxFull  = errors.New("mailbox capacity reached")
)

// subprotocols 把请求头里的值拆成令牌（可以有多行、每行逗号分隔）。
func subprotocols(values []string) []string {
	var out []string
	for _, v := range values {
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

// headerHasToken：像 "Connection: keep-alive, Upgrade" 这样按令牌（不分大小写）判断。
func headerHasToken(h http.Header, key, token string) bool {
	for _, v := range h.Values(key) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// parseSubprotocols 从一个连接的子协议列表里取出角色与 relayAuth。
func parseSubprotocols(list []string) (role Role, auth string, hasProtocol bool, err error) {
	var haveRole, haveAuth bool
	for _, p := range list {
		switch {
		case p == Protocol:
			hasProtocol = true
		case strings.HasPrefix(p, subprotocolRolePrefix):
			r, ok := parseRole(strings.TrimPrefix(p, subprotocolRolePrefix))
			if !ok || (haveRole && r != role) {
				return "", "", hasProtocol, errNoRole
			}
			role, haveRole = r, true
		case strings.HasPrefix(p, subprotocolAuthPrefix):
			a := strings.TrimPrefix(p, subprotocolAuthPrefix)
			if !validRelayAuth(a) || (haveAuth && a != auth) {
				return "", "", hasProtocol, errNoAuth
			}
			auth, haveAuth = a, true
		}
	}
	if !hasProtocol {
		return "", "", false, errNoProtocol
	}
	if !haveRole {
		return "", "", true, errNoRole
	}
	if !haveAuth {
		return "", "", true, errNoAuth
	}
	return role, auth, true, nil
}

// presentedAccess：请求里带的访问口令（可能没有）。同一前缀出现多次且不同时返回 ok=false，拒绝握手。
func presentedAccess(list []string) (string, bool) {
	var out string
	found := false
	for _, p := range list {
		if strings.HasPrefix(p, subprotocolAccessPrefix) {
			val := strings.TrimPrefix(p, subprotocolAccessPrefix)
			if found && val != out {
				return "", false
			}
			out, found = val, true
		}
	}
	return out, found
}

// checkSubprotocols：完整的握手检查（协议名、角色、relayAuth 形状、访问口令）。返回角色与 relayAuth。
// 同一类子协议出现两次且不一致一律当格式错误，不猜哪个是真的。
func (s *Server) checkSubprotocols(values []string) (Role, string, error) {
	list := subprotocols(values)
	role, auth, _, err := parseSubprotocols(list)
	if err != nil {
		return "", "", err
	}
	if len(s.access) > 0 {
		got, ok := presentedAccess(list)
		if !ok {
			return "", "", errAccessSet
		}
		// 常量时间比较；长度不同也算错，但仍然比较一次，不让长度成为可区分的信号。
		if subtle.ConstantTimeCompare([]byte(got), s.access) != 1 {
			return "", "", errBadAccess
		}
	}
	return role, auth, nil
}
