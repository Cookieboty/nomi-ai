package usage

// authmode.go：登录方式判定（不读取任何凭据内容；只看官方登录状态命令的结论与配置里「是否配了」）。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

// AuthMode：subscription / api / unknown；"" = null。
const (
	AuthSubscription = "subscription"
	AuthAPI          = "api"
	AuthUnknown      = "unknown"
)

// ParseClaudeAuthStatus = parseClaudeAuthStatus（"" = null）。
func ParseClaudeAuthStatus(text string) string {
	v, err := util.Parse([]byte(text))
	if err != nil {
		return ""
	}
	j, _ := v.(*util.Obj)
	m, ok := j.Get("authMethod").(string)
	if !ok {
		return ""
	}
	switch m {
	case "claude.ai", "oauth_token":
		if p, ok := j.Get("apiProvider").(string); ok && p != "firstParty" {
			return AuthAPI
		}
		return AuthSubscription
	case "api_key", "api_key_helper", "third_party":
		return AuthAPI
	case "none":
		return AuthUnknown
	}
	return ""
}

func clip(v any, max int) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	t := util.JSTrim(s)
	if t == "" || util.UTF16Len(s) > max {
		return nil
	}
	return &t
}

// ClaudeIdentity = parseClaudeIdentity 的返回（FP nil = null；Plan "" = 无）。
type ClaudeIdentity struct {
	FP   *string
	Plan string
}

// capitalize = s.charAt(0).toUpperCase() + s.slice(1).toLowerCase()（UTF-16 单元）。
func capitalize(s string) string {
	n := util.UTF16Prefix(s, 1)
	return cases.Upper(language.Und).String(s[:n]) + util.JSLower(s[n:])
}

// ParseClaudeIdentity = parseClaudeIdentity。
func ParseClaudeIdentity(text, salt string) ClaudeIdentity {
	v, err := util.Parse([]byte(text))
	o, _ := v.(*util.Obj)
	if err != nil || o == nil {
		return ClaudeIdentity{}
	}
	plan := clip(o.Get("subscriptionType"), 24)
	email := clip(o.Get("email"), 320)
	org := clip(o.Get("orgId"), 80)
	if org == nil {
		org = clip(o.Get("organizationId"), 80)
	}
	var out ClaudeIdentity
	if fp, ok := Fingerprint(salt, []*string{email, org, plan}); ok {
		out.FP = &fp
	}
	if plan != nil {
		out.Plan = capitalize(*plan)
	}
	return out
}

var notLoggedInRe = regexp.MustCompile(`[Nn][Oo][Tt] [Ll][Oo][Gg][Gg][Ee][Dd] [Ii][Nn]`)

// IsDefinitelySignedOut = isDefinitelySignedOut。
func IsDefinitelySignedOut(kind, text string) bool {
	if kind == "codex" {
		return notLoggedInRe.MatchString(text)
	}
	v, err := util.Parse([]byte(text))
	if err != nil {
		return false
	}
	j, _ := v.(*util.Obj)
	return j.Get("authMethod") == "none"
}

var (
	codexAPIKeyRe = regexp.MustCompile(`using an? api key`)
)

// ParseCodexLoginStatus = parseCodexLoginStatus（"" = null）。
func ParseCodexLoginStatus(text string) string {
	s := util.JSLower(text)
	if strings.Contains(s, "not logged in") {
		return AuthUnknown
	}
	if codexAPIKeyRe.MatchString(s) {
		return AuthAPI
	}
	if strings.Contains(s, "using chatgpt") {
		return AuthSubscription
	}
	return ""
}

var claudeAPIKeys = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
}

func isConfigured(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		n := util.JSLower(util.JSTrim(x))
		return n != "" && n != "0" && n != "false"
	}
	return v != nil
}

func asRecord(v any) *util.Obj { o, _ := v.(*util.Obj); return o }

// HasCustomClaudeConfiguration = hasCustomClaudeConfiguration。
func HasCustomClaudeConfiguration(env *util.Obj, docs []any) bool {
	for _, k := range claudeAPIKeys {
		if isConfigured(env.Get(k)) {
			return true
		}
	}
	for _, d := range docs {
		s := asRecord(d)
		if s == nil {
			continue
		}
		if isConfigured(s.Get("apiKeyHelper")) {
			return true
		}
		if e := asRecord(s.Get("env")); e != nil {
			for _, k := range claudeAPIKeys {
				if isConfigured(e.Get(k)) {
					return true
				}
			}
		}
	}
	return false
}

// readUTF8 = fs.readFileSync(p, 'utf8')。
func readUTF8(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return nodeproc.DecodeChunk(b), nil
}

func readJSON(p string) (any, bool) {
	s, err := readUTF8(p)
	if err != nil {
		return nil, false
	}
	v, err := util.Parse([]byte(s))
	if err != nil {
		return nil, false
	}
	return v, true
}

// ReadClaudeSettingsDocs = readClaudeSettingsDocs。
func ReadClaudeSettingsDocs(home string, env *util.Obj) []any {
	dir := ClaudeConfigDir(home, env)
	out := []any{}
	for _, name := range []string{"settings.json", "settings.local.json"} {
		if v, ok := readJSON(filepath.Join(dir, name)); ok {
			out = append(out, v)
		}
	}
	return out
}

// ClaudeOAuthPresent = claudeOAuthPresent（nil = null）。
func ClaudeOAuthPresent(home string, env *util.Obj) *bool {
	t, f := true, false
	if isConfigured(env.Get("CLAUDE_CODE_OAUTH_TOKEN")) {
		return &t
	}
	file := filepath.Join(home, ".claude.json")
	if util.Truthy(env.Get("CLAUDE_CONFIG_DIR")) {
		file = filepath.Join(ClaudeConfigDir(home, env), ".claude.json")
	}
	v, ok := readJSON(file)
	if !ok {
		return nil
	}
	j := asRecord(v)
	if j == nil {
		return nil
	}
	if a := asRecord(j.Get("oauthAccount")); a != nil && a.Len() > 0 {
		return &t
	}
	return &f
}

// ClaudeAuthFromConfig = claudeAuthFromConfig（"" = null）。
func ClaudeAuthFromConfig(home string, env *util.Obj) string {
	if HasCustomClaudeConfiguration(env, ReadClaudeSettingsDocs(home, env)) {
		return AuthAPI
	}
	return ""
}

// JS \s（WhiteSpace + LineTerminator）与 /m 的行首（\n \r U+2028 U+2029 之后）。
const (
	jsWS   = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
	jsLine = `(?:^|[\n\r\x{2028}\x{2029}])`
)

var (
	tomlTableRe  = regexp.MustCompile(`(^|[\n\r\x{2028}\x{2029}])[` + jsWS + `]*\[`)
	tomlForcedRe = regexp.MustCompile(jsLine + `[` + jsWS + `]*forced_login_method[` + jsWS + `]*=[` + jsWS + `]*"(\w+)"`)
	tomlProvRe   = regexp.MustCompile(jsLine + `[` + jsWS + `]*model_provider[` + jsWS + `]*=[` + jsWS + `]*"([^"]+)"`)
)

// CodexAuthFromConfig = codexAuthFromConfig（"" = null）。
func CodexAuthFromConfig(home string, env *util.Obj) string {
	toml, err := readUTF8(filepath.Join(CodexHomeDir(home, env), "config.toml"))
	if err != nil {
		return ""
	}
	top := toml
	if m := tomlTableRe.FindStringSubmatchIndex(toml); m != nil {
		top = toml[:m[3]]
	}
	if m := tomlForcedRe.FindStringSubmatch(top); m != nil {
		if m[1] == "api" {
			return AuthAPI
		}
		if m[1] == "chatgpt" {
			return AuthSubscription
		}
	}
	if m := tomlProvRe.FindStringSubmatch(top); m != nil && m[1] != "openai" {
		return AuthAPI
	}
	return ""
}

var grokAPIKeys = []string{"XAI_API_KEY", "GROK_API_KEY", "GROK_DEPLOYMENT_KEY", "NOMI_GROK_API_KEY"}

// ciASCII：JS /i（非 u 模式）只做 ASCII 大小写折叠；RE2 的 (?i) 还会把 k/s 折叠到 K(U+212A)/ſ，故显式展开。
func ciASCII(s string) string {
	var b strings.Builder
	for _, c := range s {
		l, u := strings.ToLower(string(c)), strings.ToUpper(string(c))
		if l != u {
			b.WriteString("[" + u + l + "]")
		} else {
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}

var grokEnvKeyRe = regexp.MustCompile(`(?:^|\n)[` + jsWS + `]*` + ciASCII("env_key") + `[` + jsWS + `]*=[` + jsWS + `]*"(?:` +
	ciASCII("XAI_API_KEY") + `|` + ciASCII("GROK_API_KEY") + `|` + ciASCII("GROK_DEPLOYMENT_KEY") + `|` + ciASCII("NOMI_GROK_API_KEY") + `)"`)

// HasManagedGrokConfiguration = hasManagedGrokConfiguration。
func HasManagedGrokConfiguration(home string, env *util.Obj) bool {
	config, err := readUTF8(filepath.Join(GrokHomeDir(home, env), "config.toml"))
	if err != nil {
		return false
	}
	return strings.Contains(config, "# >>> nomi managed (grok provider) >>>") || grokEnvKeyRe.MatchString(config)
}

// HasCustomGrokConfiguration = hasCustomGrokConfiguration。
func HasCustomGrokConfiguration(home string, env *util.Obj) bool {
	for _, k := range grokAPIKeys {
		if isConfigured(env.Get(k)) {
			return true
		}
	}
	return HasManagedGrokConfiguration(home, env)
}

// GrokAuthFromConfig = grokAuthFromConfig（"" = null）。
func GrokAuthFromConfig(home string, env *util.Obj) string {
	if HasCustomGrokConfiguration(home, env) {
		return AuthAPI
	}
	return ""
}

// HasGrokLocalPresence = hasGrokLocalPresence（= hasGrokAuthFile）。
func HasGrokLocalPresence(home string, env *util.Obj) bool {
	dir := GrokHomeDir(home, env)
	return ExistsSync(filepath.Join(dir, "config.toml")) || ExistsSync(filepath.Join(dir, "sessions"))
}

// HasAntigravityLocalPresence 判断本机是否存在 Antigravity CLI 配置痕迹（不读取任何凭据）。
func HasAntigravityLocalPresence(home string, env *util.Obj) bool {
	dir := AntigravityCliDir(home, env)
	return ExistsSync(filepath.Join(dir, "settings.json")) || ExistsSync(filepath.Join(dir, "installation_id"))
}

// AntigravityAuthFromConfig 从非敏感配置推导 Antigravity 的登录模式（"" = 未知）。
func AntigravityAuthFromConfig(home string, env *util.Obj) string {
	dir := AntigravityCliDir(home, env)
	if v, ok := readJSON(filepath.Join(dir, "settings.json")); ok {
		if j := asRecord(v); j != nil {
			for _, k := range []string{"authType", "selectedAuthType", "authMethod"} {
				if raw, ok := j.Get(k).(string); ok {
					switch strings.ToLower(strings.TrimSpace(raw)) {
					case "gemini-api-key", "agent-platform":
						return AuthAPI
					case "oauth-personal", "oauth-business":
						return AuthSubscription
					}
				}
			}
		}
	}
	if HasAntigravityLocalPresence(home, env) {
		return AuthSubscription
	}
	return ""
}

// AuthInfo：登录方式 + 非敏感身份信息。FP nil = null；Plan nil = 无（恢复出来的 plan: "" 原样保留）。
type AuthInfo struct {
	Mode      string
	FP        *string
	Plan      *string
	SignedOut bool
	FromCli   bool
}

func (a AuthInfo) ToObj() *util.Obj {
	var fp any
	if a.FP != nil {
		fp = *a.FP
	}
	o := util.NewObj("mode", a.Mode, "fp", fp)
	if a.Plan != nil {
		o.Set("plan", *a.Plan)
	}
	if a.SignedOut {
		o.Set("signedOut", true)
	}
	if a.FromCli {
		o.Set("fromCli", true)
	}
	return o
}

func (a AuthInfo) MarshalJSON() ([]byte, error) { return []byte(util.Stringify(a.ToObj())), nil }

// AuthDeps = AuthDeps。Run / GrokRun 返回 ("", false) = null；panic = reject（按 null 处理）。
type AuthDeps struct {
	Home                string
	Env                 *util.Obj
	Now                 func() float64
	Run                 func(kind string) (string, bool)
	GrokRun             func() (string, bool)
	HasSubscriptionData func(id string) bool
	Salt                func() string
	EnvFor              func(id string) *util.Obj
	Invocation          CliInvocation
	PreferCli           func(id string) bool
}

const authTTLMs = 5 * 60_000

// DefaultCliBin = resolveCliBinAsync(kind)（core/cli 在 init 时接上；"" = 没有）。
var DefaultCliBin func(kind string) string

var cmdBatExtRe = regexp.MustCompile(`(?i)\.(cmd|bat)$`)

// runStatus = runStatus（"" , false = null）。
func runStatus(kind string, base *util.Obj, invocation CliInvocation) (string, bool) {
	if base == nil && DefaultCliEnv != nil {
		base = DefaultCliEnv()
	}
	if kind == "grok" {
		b := base
		return ReadGrokAuthStatus(GrokAuthReaderDeps{Env: func() *util.Obj { return b }})
	}
	bin := ""
	if DefaultCliBin != nil {
		bin = DefaultCliBin(kind)
	}
	args := []string{"login", "status"}
	if kind == "claude" {
		args = []string{"auth", "status"}
	}
	if invocation != nil {
		var err error
		bin, args, err = invocation(kind, bin, args)
		if err != nil {
			return "", false
		}
	}
	if bin == "" {
		return "", false
	}
	env := base.Clone()
	env.Set("NO_COLOR", "1")
	file, argv, verbatim := bin, args, false
	if Platform() == "win32" && cmdBatExtRe.MatchString(bin) {
		var ok bool
		file, argv, ok = WindowsShimLaunch(bin, args, env)
		if !ok {
			return "", false
		}
		verbatim = true
	}
	outBytes, errBytes, err := nodeproc.ExecFile(file, argv, nodeproc.Options{Env: EnvSlice(env), Verbatim: verbatim, IgnoreStdin: true}, 6000*time.Millisecond, 64*1024)
	stdout := nodeproc.DecodeChunk(outBytes)
	if kind == "claude" {
		// A launcher can write diagnostics to stderr alongside valid auth-status JSON.
		// Combining the streams makes that JSON unparsable and loses the logged-in identity.
		if value, err := util.ParseString(stdout); err == nil {
			if object, ok := value.(*util.Obj); ok && object != nil {
				if _, ok := object.Get("authMethod").(string); ok {
					return stdout, true
				}
			}
		}
	}
	out := stdout + "\n" + nodeproc.DecodeChunk(errBytes)
	if err == nil {
		return out, true
	}
	if util.JSTrim(out) != "" {
		return out, true
	}
	return "", false
}

type authHit struct {
	at   float64
	info AuthInfo
}

type authInflight struct {
	done chan struct{}
	info AuthInfo
	err  error
}

// AuthModeDetector = class AuthModeDetector。
type AuthModeDetector struct {
	mu            sync.Mutex
	d             AuthDeps
	cache         map[string]authHit
	inflight      map[string]*authInflight
	known         map[string]AuthInfo
	knownOrder    []string
	onKnownChange func()
}

func NewAuthModeDetector(d AuthDeps) *AuthModeDetector {
	return &AuthModeDetector{d: d, cache: map[string]authHit{}, inflight: map[string]*authInflight{}, known: map[string]AuthInfo{}}
}

func (a *AuthModeDetector) envOf(id string) *util.Obj {
	if a.d.EnvFor != nil {
		if e := a.d.EnvFor(id); e != nil {
			return e
		}
	}
	if a.d.Env != nil {
		return a.d.Env
	}
	return ProcessEnv()
}

func (a *AuthModeDetector) cliEnv(id string) *util.Obj {
	if a.d.EnvFor != nil {
		if e := a.d.EnvFor(id); e != nil {
			return e
		}
	}
	if DefaultCliEnv != nil {
		return DefaultCliEnv()
	}
	return ProcessEnv()
}

func (a *AuthModeDetector) now() float64 {
	if a.d.Now != nil {
		return a.d.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (a *AuthModeDetector) home() string {
	if a.d.Home != "" {
		return a.d.Home
	}
	return Homedir()
}

// isAuthTool：有订阅额度、要分清官方登录 / API Key 的内置 agent
func isAuthTool(id string) bool { return builtin.WithQuota(id) }

// Detect = detect。
func (a *AuthModeDetector) Detect(id string) string {
	info, _ := a.DetectFull(id)
	return info.Mode
}

// DetectFull = detectFull。
func (a *AuthModeDetector) DetectFull(id string) (AuthInfo, error) {
	if id == "nomi" || id == "dsh" {
		return AuthInfo{Mode: AuthAPI}, nil
	}
	if !isAuthTool(id) {
		return AuthInfo{Mode: AuthUnknown}, nil
	}
	a.mu.Lock()
	if hit, ok := a.cache[id]; ok && a.now()-hit.at < authTTLMs {
		a.mu.Unlock()
		return hit.info, nil
	}
	if inf, ok := a.inflight[id]; ok {
		a.mu.Unlock()
		<-inf.done
		return inf.info, inf.err
	}
	inf := &authInflight{done: make(chan struct{})}
	a.inflight[id] = inf
	a.mu.Unlock()

	var info AuthInfo
	var changed bool
	var onCh func()
	defer func() {
		if r := recover(); r != nil {
			a.mu.Lock()
			if a.inflight[id] == inf {
				delete(a.inflight, id)
			}
			a.mu.Unlock()
			close(inf.done)
			panic(r)
		}
		if changed && onCh != nil {
			func() { defer func() { _ = recover() }(); onCh() }()
		}
		close(inf.done)
	}()

	info = a.probe(id)

	a.mu.Lock()
	if a.inflight[id] == inf {
		delete(a.inflight, id)
	}
	a.cache[id] = authHit{a.now(), info}
	if info.SignedOut {
		changed = a.setKnownLocked(id, nil)
	} else if info.FromCli {
		k := AuthInfo{Mode: info.Mode, FP: info.FP}
		if info.Plan != nil && *info.Plan != "" {
			k.Plan = info.Plan
		}
		changed = a.setKnownLocked(id, &k)
	}
	onCh = a.onKnownChange
	inf.info = info
	a.mu.Unlock()
	return info, nil
}

func (a *AuthModeDetector) SetOnKnownChange(fn func()) {
	a.mu.Lock()
	a.onKnownChange = fn
	a.mu.Unlock()
}

// KnownSnapshot = knownSnapshot（Map 插入顺序）。
func (a *AuthModeDetector) KnownSnapshot() *util.Obj {
	a.mu.Lock()
	defer a.mu.Unlock()
	o := util.NewObj()
	for _, k := range a.knownOrder {
		o.Set(k, a.known[k].ToObj())
	}
	return o
}

// KnownIDs / Known：快照的有序视图。
func (a *AuthModeDetector) KnownIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.knownOrder...)
}
func (a *AuthModeDetector) Known(id string) (AuthInfo, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.known[id]
	return v, ok
}

func (a *AuthModeDetector) knownSet(id string, info AuthInfo) {
	if _, ok := a.known[id]; !ok {
		a.knownOrder = append(a.knownOrder, id)
	}
	a.known[id] = info
}

func (a *AuthModeDetector) knownDelete(id string) {
	delete(a.known, id)
	for i, k := range a.knownOrder {
		if k == id {
			a.knownOrder = append(a.knownOrder[:i:i], a.knownOrder[i+1:]...)
			break
		}
	}
}

// RestoreKnown = restoreKnown（ids 为 Object.entries 顺序）。
func (a *AuthModeDetector) RestoreKnown(ids []string, saved map[string]AuthInfo) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range ids {
		a.knownSet(id, saved[id])
	}
}

// ForgetKnown = forgetKnown（"" = 全部）。
func (a *AuthModeDetector) ForgetKnown(id string) {
	a.mu.Lock()
	changed := false
	if id != "" {
		changed = a.setKnownLocked(id, nil)
	} else {
		for _, k := range append([]string(nil), a.knownOrder...) {
			if a.setKnownLocked(k, nil) {
				changed = true
			}
		}
	}
	onCh := a.onKnownChange
	a.mu.Unlock()
	if changed && onCh != nil {
		func() { defer func() { _ = recover() }(); onCh() }()
	}
}

func strpEq(x, y *string) bool {
	if x == nil || y == nil {
		return x == y
	}
	return *x == *y
}

func (a *AuthModeDetector) setKnownLocked(id string, info *AuthInfo) bool {
	prev, had := a.known[id]
	if info != nil {
		if had && prev.Mode == info.Mode && strpEq(prev.FP, info.FP) && strpEq(prev.Plan, info.Plan) {
			return false
		}
		a.knownSet(id, *info)
		return true
	}
	if had {
		a.knownDelete(id)
		return true
	}
	return false
}

// Invalidate = invalidate（"" = 全部）。
func (a *AuthModeDetector) Invalidate(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id != "" {
		delete(a.cache, id)
	} else {
		a.cache = map[string]authHit{}
	}
}

// DetectPassive = detectPassive（绝不起进程）。
func (a *AuthModeDetector) DetectPassive(id string) AuthInfo {
	if id == "nomi" || id == "dsh" {
		return AuthInfo{Mode: AuthAPI}
	}
	if !isAuthTool(id) {
		return AuthInfo{Mode: AuthUnknown}
	}
	if id == "claude" && !a.prefersCli(id) {
		home, env := a.home(), a.envOf(id)
		if p := ClaudeOAuthPresent(home, env); p != nil && !*p && ClaudeAuthFromConfig(home, env) != AuthAPI {
			a.mu.Lock()
			delete(a.cache, id)
			changed := a.setKnownLocked(id, nil)
			onCh := a.onKnownChange
			a.mu.Unlock()
			if changed && onCh != nil {
				func() { defer func() { _ = recover() }(); onCh() }()
			}
			return AuthInfo{Mode: AuthUnknown, SignedOut: true}
		}
	}
	a.mu.Lock()
	hit, hasHit := a.cache[id]
	a.mu.Unlock()
	if hasHit {
		return hit.info
	}
	if pre := a.beforeCli(id); pre != nil {
		return *pre
	}
	a.mu.Lock()
	k, hasKnown := a.known[id]
	a.mu.Unlock()
	if hasKnown {
		return k
	}
	return a.afterCli(id, false)
}

func (a *AuthModeDetector) prefersCli(id string) bool {
	return a.d.PreferCli != nil && a.d.PreferCli(id)
}

func (a *AuthModeDetector) beforeCli(id string) *AuthInfo {
	if a.prefersCli(id) {
		return nil // A wrapper may use a different home from the parent process.
	}
	home, env := a.home(), a.envOf(id)
	if id == "claude" && ClaudeAuthFromConfig(home, env) == AuthAPI {
		return &AuthInfo{Mode: AuthAPI}
	}
	if id == "grok" && HasManagedGrokConfiguration(home, env) {
		return &AuthInfo{Mode: AuthAPI}
	}
	if id == "grok" && !HasGrokLocalPresence(home, env) && !HasCustomGrokConfiguration(home, env) {
		return &AuthInfo{Mode: AuthUnknown}
	}
	if id == "antigravity" && AntigravityAuthFromConfig(home, env) == AuthAPI {
		return &AuthInfo{Mode: AuthAPI}
	}
	return nil
}

func (a *AuthModeDetector) afterCli(id string, signedOut bool) AuthInfo {
	home, env := a.home(), a.envOf(id)
	var cfg string
	preferCli := a.prefersCli(id)
	switch {
	case preferCli:
		// Do not infer the wrapper's identity from the native CLI's configuration.
	case id == "claude":
		cfg = ClaudeAuthFromConfig(home, env)
	case id == "codex":
		cfg = CodexAuthFromConfig(home, env)
	case id == "antigravity":
		cfg = AntigravityAuthFromConfig(home, env)
	default:
		cfg = GrokAuthFromConfig(home, env)
	}
	if cfg != "" {
		return AuthInfo{Mode: cfg}
	}
	if signedOut {
		return AuthInfo{Mode: AuthUnknown, SignedOut: true}
	}
	if a.d.HasSubscriptionData != nil && a.d.HasSubscriptionData(id) {
		return AuthInfo{Mode: AuthSubscription}
	}
	return AuthInfo{Mode: AuthUnknown}
}

func (a *AuthModeDetector) probe(id string) AuthInfo {
	if pre := a.beforeCli(id); pre != nil {
		return *pre
	}
	if id == "antigravity" && a.d.Run == nil {
		return a.afterCli(id, false)
	}
	text, ok := "", false
	func() {
		defer func() {
			if r := recover(); r != nil {
				text, ok = "", false // .catch(() => null)
			}
		}()
		switch {
		case id == "grok" && a.d.GrokRun != nil:
			text, ok = a.d.GrokRun()
		case id != "grok" && a.d.Run != nil:
			text, ok = a.d.Run(id)
		default:
			text, ok = runStatus(id, a.cliEnv(id), a.d.Invocation)
		}
	}()
	has := ok && text != ""
	fromCli := ""
	if has {
		switch id {
		case "claude":
			fromCli = ParseClaudeAuthStatus(text)
		case "codex":
			fromCli = ParseCodexLoginStatus(text)
		default:
			fromCli = ParseGrokAuthStatus(text)
		}
	}
	if fromCli != "" && fromCli != AuthUnknown {
		out := AuthInfo{Mode: fromCli, FromCli: true}
		if id == "claude" && a.d.Salt != nil {
			ident := ParseClaudeIdentity(text, a.d.Salt())
			out.FP = ident.FP
			if ident.Plan != "" {
				pl := ident.Plan
				out.Plan = &pl
			}
		}
		return out
	}
	signedOut := (id == "claude" || id == "codex") && has && IsDefinitelySignedOut(id, text)
	return a.afterCli(id, signedOut)
}

// ApplyAuthModes = applyAuthModes。
func ApplyAuthModes(entries []QuotaEntry, modes map[string]string, detected map[string]bool) []QuotaEntry {
	out := []QuotaEntry{}
	for _, e := range entries {
		auth := modes[e.ID]
		if auth == "" {
			auth = AuthUnknown
		}
		if e.ID == "nomi" {
			continue
		}
		if e.Status != "ok" && auth != AuthSubscription && !detected[e.ID] {
			continue
		}
		switch {
		case auth == AuthAPI:
			e.Status, e.Windows, e.Auth = "api", []QuotaWindow{}, auth
			out = append(out, e)
		case auth == AuthSubscription:
			e.Auth = auth
			out = append(out, e)
		case e.Status == "ok":
			e.Auth = auth
			out = append(out, e)
		}
	}
	return out
}
