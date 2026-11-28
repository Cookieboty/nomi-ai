// Package secretredact 把文本与结构化参数里的凭据 / 密钥打码。
// 规则宁严勿松，但不能保证找出所有秘密（未命名的随机串不会动）。
// 叶子包：只依赖标准库与 gateway/util，驱动层与 core 都可以用。
package secretredact

import (
	"regexp"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/util"
)

// Mask 是打码后的占位。
const Mask = "***"

// secretAssign：--api-key=… / TOKEN=… / client_secret: …（含引号里的值）
var secretAssign = regexp.MustCompile(`(?i)((?:^|[\s"'\\;,&])(?:-{0,2})[\w.-]*(?:api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|app(?:lication)?[_-]?secret|secret|password|passwd|authorization|credential|bearer|token)[\w.-]*\s*[=:])\s*(?:Bearer\s+\S+|"[^"]*"|'[^']*'|\S+)`)

// secretFlagSpace：--api-key VALUE / --token VALUE（下一个参数是值）
var secretFlagSpace = regexp.MustCompile(`(?i)((?:^|\s)(?:-{1,2}[\w.-]*(?:api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|secret|password|passwd|authorization|credential|token))(?:\s+))(?:"[^"]*"|'[^']*'|\S+)`)

// secretValue：没有参数名、但形状像常见令牌的片段
var secretValue = regexp.MustCompile(
	`(?i)\b(?:` +
		`Bearer\s+[A-Za-z0-9._~+/=-]{8,}` +
		`|sk-[A-Za-z0-9_-]{8,}` +
		`|AIza[0-9A-Za-z_-]{20,}` +
		`|(?:xai|gsk|ghp|gho|github_pat|glpat|hf)_[A-Za-z0-9_]{8,}` +
		`|AKIA[0-9A-Z]{16}` +
		`|xox[baprs]-[A-Za-z0-9-]{10,}` +
		`|eyJ[A-Za-z0-9_-]{20,}\.[A-Za-z0-9._-]{10,}` + // JWT
		`|(?:[?&](?:key|api_key|access_token|refresh_token|token|client_secret)=)[^&\s"']+` +
		`)`,
)

// secretKey：结构化参数里值应整体打码的键名
var secretKey = regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|id[_-]?token|client[_-]?secret|app(?:lication)?[_-]?secret|secret|password|passwd|authorization|credential|bearer|cookie|(?:^|[_-])token$|^token$)`)

// Text 对一段文本打码（命令行、环境变量赋值、URL 查询参数、常见令牌形状）。
func Text(s string) string {
	if s == "" {
		return s
	}
	out := secretAssign.ReplaceAllStringFunc(s, func(m string) string {
		parts := secretAssign.FindStringSubmatch(m)
		if len(parts) < 2 {
			return Mask
		}
		return parts[1] + Mask
	})
	out = secretFlagSpace.ReplaceAllStringFunc(out, func(m string) string {
		parts := secretFlagSpace.FindStringSubmatch(m)
		if len(parts) < 2 {
			return Mask
		}
		return parts[1] + Mask
	})
	out = secretValue.ReplaceAllStringFunc(out, func(m string) string {
		// 保留 query 前缀 key=、以及 Bearer 单词，只打码值
		if i := strings.IndexByte(m, '='); i >= 0 && (strings.HasPrefix(m, "?") || strings.HasPrefix(m, "&")) {
			return m[:i+1] + Mask
		}
		if len(m) >= 7 && strings.EqualFold(m[:6], "Bearer") && (m[6] == ' ' || m[6] == '\t') {
			return m[:7] + Mask
		}
		return Mask
	})
	return out
}

const maxDepth = 16

// Value 返回结构化值（*util.Obj / map[string]any / []any / 字符串）打码后的副本：
// 键名像凭据的整值打码，其余字符串按 Text 打码。不修改入参。
func Value(v any) any { return value(v, 0) }

func value(v any, depth int) any {
	if depth > maxDepth {
		return Mask
	}
	switch t := v.(type) {
	case string:
		return Text(t)
	case *util.Obj:
		if t == nil {
			return v
		}
		out := util.NewObj()
		for _, k := range t.Keys() {
			out.Set(k, keyed(k, t.Get(k), depth))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = keyed(k, x, depth)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = value(x, depth+1)
		}
		return out
	}
	return v
}

func keyed(k string, x any, depth int) any {
	if x != nil && secretKey.MatchString(k) {
		switch x.(type) {
		case *util.Obj, map[string]any, []any:
		default:
			return Mask
		}
	}
	return value(x, depth+1)
}
