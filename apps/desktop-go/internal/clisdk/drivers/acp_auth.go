package drivers

import (
	"regexp"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var (
	silentAcpAuthMethodRe      = regexp.MustCompile("(?i)^(?:cached[_-]?token|oauth|api[_-]?key|env[_-]?key|deployment(?:[_-]?key)?|token)$")
	cachedTokenAcpAuthRe       = regexp.MustCompile("(?i)^cached[_-]?token$")
	personalOAuthAcpAuthRe     = regexp.MustCompile("(?i)^oauth[_-]?personal$")
	browserOAuthAcpAuthRe      = regexp.MustCompile("(?i)^oauth[_-]")
	explicitInteractiveAuthRe  = regexp.MustCompile(`(?i)^(?:[a-z0-9-]+(?:\.[a-z0-9-]+)+|browser|interactive|terminal|device[_-]?code)$`)
	explicitInteractiveTypeMap = map[string]bool{
		"terminal":    true,
		"interactive": true,
		"browser":     true,
	}
)

type acpAuthMethod struct {
	id  string
	typ string
}

func extractAcpAuthMeta(initResult any) (defaultID string, hasDefault bool, methods []acpAuthMethod) {
	if meta := util.AsObj(getp(initResult, "_meta")); meta != nil && meta.Has("defaultAuthMethodId") {
		hasDefault = true
		if s, ok := meta.Get("defaultAuthMethodId").(string); ok {
			defaultID = strings.TrimSpace(s)
		}
	}
	if !hasDefault {
		if root := util.AsObj(initResult); root != nil && root.Has("defaultAuthMethodId") {
			hasDefault = true
			if s, ok := root.Get("defaultAuthMethodId").(string); ok {
				defaultID = strings.TrimSpace(s)
			}
		}
	}
	if arr, ok := getp(initResult, "authMethods").([]any); ok {
		for _, item := range arr {
			if id, ok := getp(item, "id").(string); ok {
				if trimmed := strings.TrimSpace(id); trimmed != "" {
					typ, _ := getp(item, "type").(string)
					methods = append(methods, acpAuthMethod{
						id:  trimmed,
						typ: strings.ToLower(strings.TrimSpace(typ)),
					})
				}
			}
		}
	}
	return defaultID, hasDefault, methods
}

func isExplicitInteractiveAuthMethod(m acpAuthMethod) bool {
	if explicitInteractiveTypeMap[m.typ] {
		return true
	}
	return explicitInteractiveAuthRe.MatchString(m.id)
}

// SelectSilentAcpAuthMethod selects an authentication methodId that can complete
// silently without interactive browser prompts (e.g., cached_token / api_key / oauth).
func SelectSilentAcpAuthMethod(initResult any) string {
	defaultID, hasDefault, methods := extractAcpAuthMeta(initResult)
	if hasDefault {
		if defaultID != "" && silentAcpAuthMethodRe.MatchString(defaultID) {
			return defaultID
		}
		return ""
	}
	if len(methods) == 0 {
		return ""
	}
	for _, m := range methods {
		if cachedTokenAcpAuthRe.MatchString(m.id) {
			return m.id
		}
	}
	for _, m := range methods {
		if !silentAcpAuthMethodRe.MatchString(m.id) {
			return ""
		}
	}
	return methods[0].id
}

// IsInteractiveOnlyAcpAuth reports whether the initialize payload advertises
// authentication methods that require interactive sign-in (no silent method available).
func IsInteractiveOnlyAcpAuth(initResult any) bool {
	defaultID, hasDefault, methods := extractAcpAuthMeta(initResult)
	if hasDefault {
		return defaultID == "" || !silentAcpAuthMethodRe.MatchString(defaultID)
	}
	if len(methods) == 0 {
		return false
	}
	if SelectSilentAcpAuthMethod(initResult) != "" {
		return false
	}
	for _, m := range methods {
		if !isExplicitInteractiveAuthMethod(m) {
			return false
		}
	}
	return true
}

// SelectInteractiveAcpAuthMethod selects an interactive authentication methodId
// suitable for browser-based sign-in (e.g., oauth-personal / browser / oauth-*).
func SelectInteractiveAcpAuthMethod(initResult any) string {
	defaultID, hasDefault, methods := extractAcpAuthMeta(initResult)
	if len(methods) == 0 {
		if hasDefault && defaultID != "" && !silentAcpAuthMethodRe.MatchString(defaultID) {
			return defaultID
		}
		return ""
	}
	for _, m := range methods {
		if personalOAuthAcpAuthRe.MatchString(m.id) {
			return m.id
		}
	}
	for _, m := range methods {
		if isExplicitInteractiveAuthMethod(m) && m.typ != "terminal" {
			return m.id
		}
	}
	for _, m := range methods {
		if browserOAuthAcpAuthRe.MatchString(m.id) {
			return m.id
		}
	}
	for _, m := range methods {
		if isExplicitInteractiveAuthMethod(m) {
			return m.id
		}
	}
	if hasDefault && defaultID != "" && !silentAcpAuthMethodRe.MatchString(defaultID) {
		return defaultID
	}
	return ""
}

func isAcpMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "method not found") || strings.Contains(low, "-32601")
}

// AuthenticateSilent sends an ACP `authenticate` handshake before `session/new`
// when initialize advertises a silent auth method, ignoring unsupported -32601 agents.
func AuthenticateSilent(conn *rpc.Connection, initResult any, opts rpc.RequestOptions) error {
	if conn == nil {
		return nil
	}
	methodID := SelectSilentAcpAuthMethod(initResult)
	if methodID == "" {
		return nil
	}
	_, err := conn.Request("authenticate", O("methodId", methodID), opts).Wait()
	if err != nil && isAcpMethodNotFound(err) {
		return nil
	}
	return err
}
