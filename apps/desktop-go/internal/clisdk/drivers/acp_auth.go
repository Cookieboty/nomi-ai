package drivers

import (
	"regexp"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
)

var (
	silentAcpAuthMethodRe = regexp.MustCompile("(?i)^(?:cached[_-]?token|oauth|api[_-]?key|env[_-]?key|deployment(?:[_-]?key)?|token)$")
	cachedTokenAcpAuthRe  = regexp.MustCompile("(?i)^cached[_-]?token$")
)

func extractAcpAuthMeta(initResult any) (defaultID string, methodIDs []string) {
	if meta := getp(initResult, "_meta"); meta != nil {
		if s, ok := getp(meta, "defaultAuthMethodId").(string); ok {
			defaultID = strings.TrimSpace(s)
		}
	}
	if defaultID == "" {
		if s, ok := getp(initResult, "defaultAuthMethodId").(string); ok {
			defaultID = strings.TrimSpace(s)
		}
	}
	if arr, ok := getp(initResult, "authMethods").([]any); ok {
		for _, item := range arr {
			if id, ok := getp(item, "id").(string); ok {
				if trimmed := strings.TrimSpace(id); trimmed != "" {
					methodIDs = append(methodIDs, trimmed)
				}
			}
		}
	}
	return defaultID, methodIDs
}

// SelectSilentAcpAuthMethod selects an authentication methodId that can complete
// silently without interactive browser prompts (e.g., cached_token / api_key / oauth).
func SelectSilentAcpAuthMethod(initResult any) string {
	defaultID, methodIDs := extractAcpAuthMeta(initResult)
	if defaultID != "" {
		if silentAcpAuthMethodRe.MatchString(defaultID) {
			return defaultID
		}
		return ""
	}
	if len(methodIDs) == 0 {
		return ""
	}
	for _, id := range methodIDs {
		if cachedTokenAcpAuthRe.MatchString(id) {
			return id
		}
	}
	for _, id := range methodIDs {
		if !silentAcpAuthMethodRe.MatchString(id) {
			return ""
		}
	}
	return methodIDs[0]
}

// IsInteractiveOnlyAcpAuth reports whether the initialize payload advertises
// authentication methods that require interactive sign-in (no silent method available).
func IsInteractiveOnlyAcpAuth(initResult any) bool {
	defaultID, methodIDs := extractAcpAuthMeta(initResult)
	if defaultID != "" {
		return !silentAcpAuthMethodRe.MatchString(defaultID)
	}
	if len(methodIDs) > 0 {
		return SelectSilentAcpAuthMethod(initResult) == ""
	}
	return false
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
