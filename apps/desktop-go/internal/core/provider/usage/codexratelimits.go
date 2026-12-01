package usage

// codexratelimits.go：Codex 额度
//
// Codex 额度：拉起官方 `codex app-server`，通过官方 JSON-RPC `account/rateLimits/read` 读取。
// 登录凭据始终留在 Codex 自己手里，Nomi 不读 auth.json、不经手任何 token。
//
// 握手：
//   → {"id":1,"method":"initialize","params":{"clientInfo":{"name":…,"title":…,"version":…}}}
//   ← {"id":1,"result":{…}}
//   → {"method":"initialized"}
//   → {"id":2,"method":"account/rateLimits/read"}
//   ← （没有 id 的通知一律忽略）{"id":2,"result":{"rateLimits":{…}}}
// 受限：`codex -s read-only -a never -c analytics.enabled=false app-server`；cwd 为空临时目录；
// stdout 总量 / 行缓冲 256K（UTF-16 单位）；超时 20 秒；stderr 丢弃；读完关 stdin 并终止进程。

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodefs"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

var CodexAppServerArgs = []string{"-s", "read-only", "-a", "never", "-c", "analytics.enabled=false", "app-server"}

const CodexRPCTimeoutMs = 20_000

var codexPlanLabel = map[string]string{
	"free": "Free", "go": "Go", "plus": "Plus", "pro": "Pro", "prolite": "Pro Lite", "promax": "Pro Max",
	"team": "Team", "business": "Business", "enterprise": "Enterprise", "edu": "Edu",
}

// Object.prototype 上的方法键：PLAN_LABEL[k] 取到函数（真值，JSON 序列化时丢弃）→ PlanFunction；
// "__proto__" 取到 Object.prototype → PlanObjectProto。
var objectProtoKeys = map[string]bool{
	"constructor": true, "hasOwnProperty": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toLocaleString": true, "toString": true, "valueOf": true, "__defineGetter__": true,
	"__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

// numFinite = num()：有限 number。
func numFinite(v any) (float64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// recObj = rec()：非 null、非数组对象。
func recObj(v any) *util.Obj {
	o, _ := v.(*util.Obj)
	return o
}

// MapCodexRateLimits = mapCodexRateLimits（ok=false = null；identity nil = null）。
func MapCodexRateLimits(result any, now float64, salt string) (reading *QuotaReading, identity *string, ok bool) {
	r := recObj(result)
	if r == nil {
		return nil, nil, false
	}
	var snap *util.Obj
	byID := recObj(r.Get("rateLimitsByLimitId"))
	if byID != nil {
		snap = recObj(byID.Get("codex"))
	}
	if snap == nil {
		snap = recObj(r.Get("rateLimits"))
	}
	var extraLimitIDs []string
	if byID != nil {
		for _, k := range byID.Keys() {
			if k == "codex" {
				continue
			}
			if sub := recObj(byID.Get(k)); sub != nil {
				if snap == nil {
					snap = sub
				}
				extraLimitIDs = append(extraLimitIDs, k)
			}
		}
		sort.Strings(extraLimitIDs)
	}
	if snap == nil {
		return nil, nil, false
	}
	extractWindows := func(src *util.Obj, prefix string) []QuotaWindow {
		if src == nil {
			return nil
		}
		var out []QuotaWindow
		for _, id := range []string{"primary", "secondary"} {
			w := recObj(src.Get(id))
			if w == nil {
				continue
			}
			used, uok := numFinite(w.Get("usedPercent"))
			if !uok || used < 0 {
				continue
			}
			wid := id
			if prefix != "" {
				wid = prefix + ":" + id
			}
			qw := QuotaWindow{ID: wid, UsedPercent: math.Min(100, used)}
			if mins, ok := numFinite(w.Get("windowDurationMins")); ok && mins != 0 && mins > 0 {
				qw.WindowMinutes = f64p(mins)
			}
			if at, ok := numFinite(w.Get("resetsAt")); ok && at != 0 && at > 0 {
				if at < 1e11 {
					at *= 1000
				}
				qw.ResetAt = f64p(at)
			}
			out = append(out, qw)
		}
		return out
	}
	windows := []QuotaWindow{}
	if primarySrc := func() *util.Obj {
		if byID != nil {
			if c := recObj(byID.Get("codex")); c != nil {
				return c
			}
		}
		if rl := recObj(r.Get("rateLimits")); rl != nil {
			return rl
		}
		return nil
	}(); primarySrc != nil {
		windows = append(windows, extractWindows(primarySrc, "")...)
	}
	for _, k := range extraLimitIDs {
		windows = append(windows, extractWindows(recObj(byID.Get(k)), k)...)
	}
	if len(windows) == 0 {
		return nil, nil, false
	}
	plan, kind := "", PlanString
	if pr, ok := snap.Get("planType").(string); ok && pr != "" && pr != "unknown" {
		if l, ok := codexPlanLabel[pr]; ok {
			plan = l
		} else if pr == "__proto__" {
			kind = PlanObjectProto
		} else if objectProtoKeys[pr] {
			kind = PlanFunction
		} else {
			plan = pr
		}
	}
	var acc *string
	if s, ok := r.Get("accountId").(string); ok {
		acc = &s
	}
	reading = &QuotaReading{Windows: windows, UpdatedAt: now, Origin: "app-server", Plan: plan, PlanKind: kind}
	if fp, ok := Fingerprint(salt, []*string{acc}); ok {
		identity = &fp
	}
	return reading, identity, true
}

var (
	codexAuthRe1 = regexp.MustCompile(`authentication required`)
	codexAuthRe2 = regexp.MustCompile(`not logged in|log in|sign in|signed in|unauthorized`)
	chatgptRe    = regexp.MustCompile(`(?i)chatgpt`)
)

// IsCodexAuthError = isCodexAuthError（code nil = undefined）。
func IsCodexAuthError(code *float64, message string) bool {
	m := util.JSLower(message)
	return codexAuthRe1.MatchString(m) || codexAuthRe2.MatchString(m) || (code != nil && *code == 401)
}

// codexRPCError = class RpcError。
type codexRPCError struct {
	kind       string // rpc | timeout | output-limit | closed | spawn
	code       *float64
	rpcMessage string
}

func (e *codexRPCError) Error() string { return e.kind }

// CodexRPCDeps = CodexRpcDeps（零值字段 = 默认；Salt 必填）。
type CodexRPCDeps struct {
	Invocation    CliInvocation
	ResolveBin    func() (string, bool)
	SpawnFn       func(file string, args []string, o nodeproc.Options) *nodeproc.Child
	Env           func() *util.Obj
	ExtraArgs     func() []string
	TmpRoot       string
	Now           func() float64
	TimeoutMs     int
	Salt          func() string
	Platform      string
	ClientVersion string
}

// CodexRateLimitReader = class CodexRateLimitReader。
type CodexRateLimitReader struct{ d CodexRPCDeps }

func NewCodexRateLimitReader(d CodexRPCDeps) *CodexRateLimitReader {
	return &CodexRateLimitReader{d: d}
}

// Fetch = fetch()。
func (c *CodexRateLimitReader) Fetch() (FetchOutcome, error) {
	return c.fetch()
}

func (c *CodexRateLimitReader) fetch() (out FetchOutcome, retErr error) {
	bin := resolveBinSafe(c.d.ResolveBin, DefaultCodexBin)
	var args []string
	if c.d.ExtraArgs != nil {
		args = append(args, c.d.ExtraArgs()...)
	}
	args = append(args, CodexAppServerArgs...)
	if c.d.Invocation != nil {
		var err error
		bin, args, err = c.d.Invocation("codex", bin, args)
		if err != nil {
			return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
		}
	}
	if bin == "" {
		return FetchOutcome{Kind: "transient", Reason: "not-installed"}, nil
	}
	root := c.d.TmpRoot
	if root == "" {
		root = os.TempDir()
	}
	dir, err := NodeMkdtemp(filepath.Join(root, "nomi-codex-usage-"))
	if err != nil {
		return FetchOutcome{}, util.JSError{Name: "Error", Message: nodefs.Message(err, "mkdtemp", filepath.Join(root, "nomi-codex-usage-XXXXXX"))}
	}
	var child *nodeproc.Child
	defer func() {
		if child != nil {
			func() { defer func() { _ = recover() }(); child.Stdin.End() }()
			KillTree(child, 500)
		}
		_ = nodefs.RmForce(dir)
	}()
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*codexRPCError); ok {
				out = codexOutcome(e)
				retErr = nil
				return
			}
			out = FetchOutcome{Kind: "transient", Reason: "spawn-failed"}
			retErr = nil
		}
	}()
	var env *util.Obj
	switch {
	case c.d.Env != nil:
		env = c.d.Env()
	case DefaultCliEnv != nil:
		env = DefaultCliEnv()
	default:
		env = ProcessEnv()
	}
	platform := c.d.Platform
	if platform == "" {
		platform = Platform()
	}
	file := bin
	if platform == "win32" && cmdBatRe.MatchString(bin) {
		f, a, ok := WindowsShimLaunch(bin, args, env)
		if !ok {
			return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
		}
		file, args = f, a
	}
	sp := c.d.SpawnFn
	if sp == nil {
		sp = nodeproc.Spawn
	}
	setup, runSession := c.newSession()
	setupCalled := false
	spawnPanicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				spawnPanicked = true
				child = nil
			}
		}()
		child = sp(file, args, nodeproc.Options{
			Cwd: dir, Env: EnvSlice(env), IgnoreStderr: true, Verbatim: file != bin, RawCallbacks: true,
			Setup: func(ch *nodeproc.Child) {
				setupCalled = true
				setup(ch)
			},
		})
	}()
	if spawnPanicked || child == nil {
		return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
	}
	if !setupCalled {
		setup(child)
	}
	result, err := runSession(child)
	if err != nil {
		if e, ok := err.(*codexRPCError); ok {
			return codexOutcome(e), nil
		}
		return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
	}
	var now float64
	if c.d.Now != nil {
		now = c.d.Now()
	} else {
		now = nowMs()
	}
	reading, identity, ok := MapCodexRateLimits(result, now, c.d.Salt())
	if !ok {
		return FetchOutcome{Kind: "transient", Reason: "no-limits"}, nil
	}
	return FetchOutcome{Kind: "ok", Reading: reading, Identity: identity}, nil
}

func codexOutcome(e *codexRPCError) FetchOutcome {
	switch e.kind {
	case "timeout":
		return FetchOutcome{Kind: "transient", Reason: "timeout"}
	case "output-limit":
		return FetchOutcome{Kind: "transient", Reason: "output-limit"}
	case "spawn":
		if e.code != nil && *e.code == -2 {
			return FetchOutcome{Kind: "transient", Reason: "not-installed"}
		}
		return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}
	case "rpc":
		if IsCodexAuthError(e.code, e.rpcMessage) {
			if chatgptRe.MatchString(e.rpcMessage) {
				return FetchOutcome{Kind: "auth", Reason: "api-account"}
			}
			return FetchOutcome{Kind: "auth", Reason: "not-signed-in"}
		}
		return FetchOutcome{Kind: "transient", Reason: "bad-output"}
	}
	return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}
}

type codexPending struct {
	resolve func(any)
	reject  func(*codexRPCError)
}

// newSession：构造握手 + 读额度会话（setup 在 Spawn 前挂回调，runSession 发请求并阻塞等结果）。
func (c *CodexRateLimitReader) newSession() (func(*nodeproc.Child), func(*nodeproc.Child) (any, error)) {
	type sessionRes struct {
		val any
		err error
	}
	resCh := make(chan sessionRes, 1)
	var mu sync.Mutex
	pending := map[float64]codexPending{}
	var pendingOrder []float64
	buf := ""
	total := 0
	done := false
	var timer *time.Timer
	fail := func(e *codexRPCError) {
		mu.Lock()
		if done {
			mu.Unlock()
			return
		}
		done = true
		t := timer
		timer = nil
		var rejects []func(*codexRPCError)
		for _, id := range pendingOrder {
			if pp, ok := pending[id]; ok {
				rejects = append(rejects, pp.reject)
			}
		}
		pending = map[float64]codexPending{}
		pendingOrder = nil
		mu.Unlock()
		if t != nil {
			t.Stop()
		}
		for _, rj := range rejects {
			rj(e)
		}
		resCh <- sessionRes{err: e}
	}
	resolveResult := func(r any) {
		mu.Lock()
		if done {
			mu.Unlock()
			return
		}
		done = true
		t := timer
		timer = nil
		mu.Unlock()
		if t != nil {
			t.Stop()
		}
		resCh <- sessionRes{val: r}
	}
	send := func(child *nodeproc.Child, o *util.Obj) {
		if child.Stdin != nil {
			child.Stdin.Write(util.Stringify(o) + "\n")
		}
	}
	request := func(child *nodeproc.Child, id float64, method string, params any, onOK func(any), onErr func(*codexRPCError)) {
		mu.Lock()
		if done {
			mu.Unlock()
			return
		}
		pending[id] = codexPending{resolve: onOK, reject: onErr}
		pendingOrder = append(pendingOrder, id)
		mu.Unlock()
		o := util.NewObj("id", id, "method", method)
		if params != nil {
			o.Set("params", params)
		}
		send(child, o)
	}
	onLine := func(line string) func() {
		if util.JSTrim(line) == "" {
			return nil
		}
		v, err := util.ParseString(line)
		if err != nil {
			return nil
		}
		m := recObj(v)
		if m == nil {
			return nil
		}
		id, ok := m.Get("id").(float64)
		if !ok {
			return nil
		}
		mu.Lock()
		pp, ok := pending[id]
		if !ok {
			mu.Unlock()
			return nil
		}
		delete(pending, id)
		mu.Unlock()
		if e := recObj(m.Get("error")); e != nil {
			var code *float64
			if n, ok := numFinite(e.Get("code")); ok {
				code = &n
			}
			msg := ""
			if s, ok := e.Get("message").(string); ok {
				msg = util.UTF16Slice0(s, 300)
			}
			rpcErr := &codexRPCError{kind: "rpc", code: code, rpcMessage: msg}
			return func() { pp.reject(rpcErr) }
		}
		res := m.Get("result")
		return func() { pp.resolve(res) }
	}
	setup := func(child *nodeproc.Child) {
		child.OnError(func(e error) {
			var code *float64
			if se, ok := e.(*nodeproc.SpawnError); ok && se.Code == "ENOENT" {
				code = f64p(-2)
			}
			fail(&codexRPCError{kind: "spawn", code: code})
		})
		child.OnClose(func(*int, string) { fail(&codexRPCError{kind: "closed"}) })
		child.OnStdout(func(s string) {
			mu.Lock()
			if done {
				mu.Unlock()
				return
			}
			total += util.UTF16Len(s)
			buf += s
			if total > StdoutLimit || util.UTF16Len(buf) > StdoutLimit {
				mu.Unlock()
				fail(&codexRPCError{kind: "output-limit"})
				return
			}
			var lines []string
			for {
				i := indexByteStr(buf, '\n')
				if i < 0 {
					break
				}
				lines = append(lines, buf[:i])
				buf = buf[i+1:]
			}
			mu.Unlock()
			// 同一块内所有完整行先解析并消费 pending，再执行续体（保持原微任务顺序，且不持锁调用外部写）
			var actions []func()
			for _, line := range lines {
				if act := onLine(line); act != nil {
					actions = append(actions, act)
				}
			}
			for _, act := range actions {
				act()
			}
		})
	}
	runSession := func(child *nodeproc.Child) (any, error) {
		to := c.d.TimeoutMs
		if to == 0 {
			to = CodexRPCTimeoutMs
		}
		t := time.AfterFunc(time.Duration(to)*time.Millisecond, func() { fail(&codexRPCError{kind: "timeout"}) })
		mu.Lock()
		if done {
			mu.Unlock()
			t.Stop()
		} else {
			timer = t
			mu.Unlock()
		}
		version := c.d.ClientVersion
		if version == "" {
			version = "1.0.0"
		}
		request(child, 1, "initialize", util.NewObj("clientInfo", util.NewObj("name", "nomi_usage", "title", "Nomi", "version", version)),
			func(any) {
				send(child, util.NewObj("method", "initialized"))
				request(child, 2, "account/rateLimits/read", nil, resolveResult, fail)
			}, fail)
		r := <-resCh
		return r.val, r.err
	}
	return setup, runSession
}

func indexByteStr(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}
