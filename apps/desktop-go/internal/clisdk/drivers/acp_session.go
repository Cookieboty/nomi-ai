package drivers

import "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"

func parseReturnedSessionID(r any) string {
	v := getp(r, "sessionId")
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if util.Truthy(v) {
		return util.JSString(v)
	}
	return ""
}
