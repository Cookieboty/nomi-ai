package usage

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodefs"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

var GrokAgentArgs = []string{"agent", "stdio"}

const GrokAuthTimeoutMs = 6_000

func authPayload(v any) *util.Obj {
	o, ok := v.(*util.Obj)
	if !ok || o == nil {
		return nil
	}
	if _, ok := o.Get("authMethods").([]any); ok {
		return o
	}
	if o.Has("result") {
		return authPayload(o.Get("result"))
	}
	return nil
}

var (
	crlfRe      = regexp.MustCompile(`\r?\n`)
	loginishRe  = regexp.MustCompile(`(?i)cached[_-]?token|oauth|grok\.com`)
	loggedInRe  = regexp.MustCompile(`(?i)cached[_-]?token|oauth`)
	apiRe       = regexp.MustCompile(`(?i)api[_-]?key|deployment|env[_-]?key`)
	cachedTokRe = regexp.MustCompile(`(?i)cached[_-]?token`)
)

// ParseGrokAuthStatus = parseGrokAuthStatus（"" = null）。
func ParseGrokAuthStatus(text string) string {
	var values []any
	for _, line := range crlfRe.Split(text, -1) {
		if util.JSTrim(line) == "" {
			continue
		}
		if v, err := util.ParseString(line); err == nil {
			values = append(values, v)
		}
	}
	if len(values) == 0 {
		v, err := util.ParseString(text)
		if err != nil {
			return ""
		}
		values = append(values, v)
	}
	for _, value := range values {
		p := authPayload(value)
		if p == nil {
			continue
		}
		defaultID := ""
		meta, _ := p.Get("_meta").(*util.Obj)
		if meta != nil {
			if s, ok := meta.Get("defaultAuthMethodId").(string); ok {
				defaultID = s
			} else if s, ok := p.Get("defaultAuthMethodId").(string); ok {
				defaultID = s
			}
		} else if s, ok := p.Get("defaultAuthMethodId").(string); ok {
			defaultID = s
		}
		if loginishRe.MatchString(defaultID) && loggedInRe.MatchString(defaultID) {
			return "subscription"
		}
		if apiRe.MatchString(defaultID) {
			return "api"
		}
		cached := false
		for _, m := range p.Get("authMethods").([]any) {
			if x, ok := m.(*util.Obj); ok && x != nil {
				if id, ok := x.Get("id").(string); ok && cachedTokRe.MatchString(id) {
					cached = true
					break
				}
			}
		}
		if cached && defaultID == "" {
			return "subscription"
		}
	}
	return ""
}

// GrokAuthReaderDeps：未设置的字段用默认实现（ResolveBin 由 cli.ResolveCliBinAsync("grok") 注入）。
type GrokAuthReaderDeps struct {
	ResolveBin func() (string, bool)
	SpawnFn    func(file string, args []string, o nodeproc.Options) *nodeproc.Child
	Env        func() *util.Obj
	TmpRoot    string
	TimeoutMs  int
	Platform   string
}

// DefaultGrokBin / DefaultCliEnv：由 core/cli 在 init 时接上（避免 usage → cli 的循环引用）。
var (
	DefaultGrokBin func() (string, bool)
	DefaultCliEnv  func() *util.Obj
)

// GrokAccountProbe：initialize 原始结果 JSON 及同一 ACP 会话顺带读出的身份/订阅元数据（仅内存中转，不写日志不落盘）。
type GrokAccountProbe struct {
	Init     string
	AuthInfo *util.Obj
	Billing  *util.Obj
	OK       bool
}

func grokStrTrim(v any) string {
	if s, ok := v.(string); ok {
		return util.JSTrim(s)
	}
	return ""
}

// ReadGrokAuthStatus = readGrokAuthStatus（"" , false = null）。
func ReadGrokAuthStatus(d GrokAuthReaderDeps) (string, bool) {
	probe := readGrokProbe(d, false)
	if !probe.OK {
		return "", false
	}
	return probe.Init, true
}

// ReadGrokAccountProbe：拉起一次 grok agent stdio，读取登录态并（已登录时）顺带查询 _x.ai/auth/info 与 _x.ai/billing。
func ReadGrokAccountProbe(d GrokAuthReaderDeps) GrokAccountProbe {
	return readGrokProbe(d, true)
}

func readGrokProbe(d GrokAuthReaderDeps, withIdentity bool) GrokAccountProbe {
	resolve := d.ResolveBin
	if resolve == nil {
		resolve = DefaultGrokBin
	}
	bin, ok := "", false
	if resolve != nil {
		func() { defer func() { _ = recover() }(); bin, ok = resolve() }()
	}
	if !ok || bin == "" {
		return GrokAccountProbe{}
	}
	root := d.TmpRoot
	if root == "" {
		root = os.TempDir()
	}
	dir, err := NodeMkdtemp(filepath.Join(root, "nomi-grok-auth-"))
	if err != nil {
		panic(err)
	}
	envFn := d.Env
	if envFn == nil {
		envFn = DefaultCliEnv
	}
	env := envFn()
	platform := d.Platform
	if platform == "" {
		platform = Platform()
	}
	launch := ResolveCliLaunch(bin, GrokAgentArgs, env, platform, UnwrapCmdDeps{})
	if launch == nil {
		_ = nodefs.RmForce(dir)
		return GrokAccountProbe{}
	}
	spawn := d.SpawnFn
	if spawn == nil {
		spawn = nodeproc.Spawn
	}
	childEnv := env.Clone()
	childEnv.Set("NO_COLOR", "1")

	resCh := make(chan *GrokAccountProbe, 1)
	var mu sync.Mutex
	settled := false
	bytesCount := 0
	buf := ""
	gotInit := false
	initStr := ""
	gotInfo := false
	gotBilling := false
	var authInfo, billing *util.Obj
	var timer, billingTimer *time.Timer
	var child *nodeproc.Child

	finish := func(v *GrokAccountProbe) {
		mu.Lock()
		if settled {
			mu.Unlock()
			return
		}
		settled = true
		t1, t2 := timer, billingTimer
		timer, billingTimer = nil, nil
		mu.Unlock()
		if t1 != nil {
			t1.Stop()
		}
		if t2 != nil {
			t2.Stop()
		}
		resCh <- v
	}
	finishPartialOrNil := func() {
		mu.Lock()
		if settled {
			mu.Unlock()
			return
		}
		settled = true
		t1, t2 := timer, billingTimer
		timer, billingTimer = nil, nil
		var res *GrokAccountProbe
		if gotInit && initStr != "" {
			res = &GrokAccountProbe{Init: initStr, AuthInfo: authInfo, Billing: billing, OK: true}
		}
		mu.Unlock()
		if t1 != nil {
			t1.Stop()
		}
		if t2 != nil {
			t2.Stop()
		}
		resCh <- res
	}
	send := func(ch *nodeproc.Child, m *util.Obj) bool {
		if ch == nil || ch.Stdin == nil {
			return false
		}
		return ch.Stdin.Write(util.Stringify(m) + "\n")
	}
	setupCalled := false
	setup := func(ch *nodeproc.Child) {
		ch.OnError(func(error) { finishPartialOrNil() })
		ch.OnClose(func(*int, string) { finishPartialOrNil() })
		ch.OnStdout(func(s string) {
			mu.Lock()
			if settled {
				mu.Unlock()
				return
			}
			bytesCount += len(s)
			if bytesCount > StdoutLimit {
				mu.Unlock()
				finishPartialOrNil()
				return
			}
			buf += s
			var lines []string
			for {
				i := strings.IndexByte(buf, '\n')
				if i < 0 {
					break
				}
				lines = append(lines, buf[:i])
				buf = buf[i+1:]
			}
			mu.Unlock()

			for _, line := range lines {
				parsed, err := util.ParseString(line)
				if err != nil {
					continue
				}
				o, ok := parsed.(*util.Obj)
				if !ok || o == nil {
					continue
				}
				id, hasID := o.Get("id").(float64)
				if !hasID {
					continue
				}
				switch id {
				case 1:
					mu.Lock()
					if settled || gotInit {
						mu.Unlock()
						continue
					}
					if !util.Truthy(o.Get("result")) {
						mu.Unlock()
						finish(nil)
						return
					}
					gotInit = true
					initStr = util.Stringify(o.Get("result"))
					curInit := initStr
					mu.Unlock()
					if !withIdentity || ParseGrokAuthStatus(curInit) != AuthSubscription {
						finish(&GrokAccountProbe{Init: curInit, OK: true})
						return
					}
					send(ch, util.NewObj("jsonrpc", "2.0", "id", float64(2), "method", "_x.ai/auth/info", "params", util.NewObj()))
					send(ch, util.NewObj("jsonrpc", "2.0", "id", float64(3), "method", "_x.ai/billing", "params", util.NewObj()))
				case 2:
					var ai *util.Obj
					if r, ok := o.Get("result").(*util.Obj); ok && r != nil {
						ai = r
					}
					mu.Lock()
					if settled || gotInfo {
						mu.Unlock()
						continue
					}
					gotInfo = true
					if ai != nil {
						authInfo = ai
					}
					hasTier := grokStrTrim(authInfo.Get("subscriptionTier")) != "" || grokStrTrim(authInfo.Get("subscription_tier")) != ""
					doneNow := hasTier || gotBilling
					var snap *GrokAccountProbe
					if doneNow {
						snap = &GrokAccountProbe{Init: initStr, AuthInfo: authInfo, Billing: billing, OK: true}
					}
					mu.Unlock()
					if doneNow {
						finish(snap)
						return
					}
					bt := time.AfterFunc(1200*time.Millisecond, func() {
						mu.Lock()
						if settled {
							mu.Unlock()
							return
						}
						res := &GrokAccountProbe{Init: initStr, AuthInfo: authInfo, Billing: billing, OK: true}
						mu.Unlock()
						finish(res)
					})
					mu.Lock()
					if settled {
						mu.Unlock()
						bt.Stop()
					} else {
						billingTimer = bt
						mu.Unlock()
					}
				case 3:
					var bl *util.Obj
					if r, ok := o.Get("result").(*util.Obj); ok && r != nil {
						bl = r
					}
					mu.Lock()
					if settled || gotBilling {
						mu.Unlock()
						continue
					}
					gotBilling = true
					if bl != nil {
						billing = bl
					}
					doneNow := gotInfo
					var snap *GrokAccountProbe
					if doneNow {
						snap = &GrokAccountProbe{Init: initStr, AuthInfo: authInfo, Billing: billing, OK: true}
					}
					mu.Unlock()
					if doneNow {
						finish(snap)
						return
					}
				}
			}
		})
	}
	func() {
		defer func() { _ = recover() }()
		child = spawn(launch.File, launch.Args, nodeproc.Options{
			Cwd: dir, Env: EnvSlice(childEnv), IgnoreStderr: true, Verbatim: launch.Via == ViaCmdShim, RawCallbacks: true,
			Setup: func(ch *nodeproc.Child) {
				setupCalled = true
				setup(ch)
			},
		})
	}()
	if child == nil {
		_ = nodefs.RmForce(dir)
		return GrokAccountProbe{}
	}
	defer func() {
		KillTree(child, 200)
		_ = nodefs.RmForce(dir)
	}()
	if !setupCalled {
		setup(child)
	}
	to := d.TimeoutMs
	if to == 0 {
		to = GrokAuthTimeoutMs
	}
	t := time.AfterFunc(time.Duration(to)*time.Millisecond, finishPartialOrNil)
	mu.Lock()
	if settled {
		mu.Unlock()
		t.Stop()
	} else {
		timer = t
		mu.Unlock()
	}
	req := util.NewObj("jsonrpc", "2.0", "id", float64(1), "method", "initialize", "params",
		util.NewObj("protocolVersion", float64(1),
			"clientInfo", util.NewObj("name", "nomi_usage", "title", "Nomi", "version", "1.0.0"),
			"clientCapabilities", util.NewObj()))
	if !send(child, req) && child.Stdin == nil {
		finish(nil)
	}
	r := <-resCh
	if r == nil {
		return GrokAccountProbe{}
	}
	return *r
}

const mkdtempChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// NodeMkdtemp = fs.mkdtempSync(prefix)：prefix 后接 6 个 [A-Za-z0-9] 随机字符（libuv uv_fs_mkdtemp），权限 0700。
func NodeMkdtemp(prefix string) (string, error) {
	for i := 0; i < 100; i++ {
		var b [6]byte
		_, _ = rand.Read(b[:])
		for j := range b {
			b[j] = mkdtempChars[int(b[j])%len(mkdtempChars)]
		}
		dir := prefix + string(b[:])
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			return dir, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
	}
	return "", os.ErrExist
}
