package accounts

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

const loginTimeoutMs = 15 * 60_000

var (
	osc8Re  = regexp.MustCompile("\x1b\\]8;;[^\x07\x1b]*(?:\x07|\x1b\\\\)")
	csiRe   = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")
	oscRe   = regexp.MustCompile("\x1b\\][^\x07]*\x07")
	urlRe   = regexp.MustCompile(`https://[^\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}"'<>]+`)
	code1Re = util.JSRe(`(?i)one-time code[^\n]*\n\s*([A-Z0-9]{4,}-[A-Z0-9]{4,})`)
	code2Re = util.JSRe(`(?i)Confirm this code[^\n]*\n\s*\n?\s*([A-Z0-9]{4,}-[A-Z0-9]{4,})`)
	pasteRe = regexp.MustCompile(`(?i)Paste code here`)
)

// StripTerminal = stripTerminal.
func StripTerminal(s string) string {
	s = osc8Re.ReplaceAllString(s, "")
	s = csiRe.ReplaceAllString(s, "")
	return oscRe.ReplaceAllString(s, "")
}

// ParseLoginOutput = parseLoginOutput（键序 url?, code?, needsCode）。
func ParseLoginOutput(raw string) *util.Obj {
	text := StripTerminal(raw)
	o := util.NewObj()
	if m := urlRe.FindString(text); m != "" {
		o.Set("url", m)
	}
	code := ""
	if m := code1Re.FindStringSubmatch(text); m != nil {
		code = m[1]
	} else if m := code2Re.FindStringSubmatch(text); m != nil {
		code = m[1]
	}
	if code != "" {
		o.Set("code", code)
	}
	o.Set("needsCode", pasteRe.MatchString(text))
	return o
}

type loginSession struct {
	id, kind, accountID string
	created             bool
	cwd                 string
	child               *nodeproc.Child
	out                 string
	last                *util.Obj
	timer               *time.Timer
	finished            bool
	closedCh            chan struct{}
	closeOnce           sync.Once
	cleanupOnce         sync.Once
}

// LoginDeps = AccountLogin 构造参数。
type LoginDeps struct {
	Accounts     *AccountService
	Emit         func(e *util.Obj)
	OpenExternal func(url string) error
	Logger       deps.Logger
	TimeoutMs    int
}

// AccountLogin = AccountLogin（线程安全，外部回调与等待均在锁外执行）。
type AccountLogin struct {
	mu       sync.Mutex
	d        LoginDeps
	sessions map[string]*loginSession
	order    []string
}

func NewAccountLogin(d LoginDeps) *AccountLogin {
	return &AccountLogin{d: d, sessions: map[string]*loginSession{}}
}

func makeLoginEvent(s *loginSession, e *util.Obj) *util.Obj {
	ev := util.NewObj("id", s.id, "kind", s.kind)
	for _, k := range e.Keys() {
		ev.Set(k, e.Get(k))
	}
	return ev
}

func (l *AccountLogin) emit(ev *util.Obj) {
	if ev != nil && l.d.Emit != nil {
		l.d.Emit(ev)
	}
}

func stopTimerLocked(s *loginSession) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (l *AccountLogin) delSessionLocked(s *loginSession) {
	if cur, ok := l.sessions[s.id]; !ok || cur != s {
		return
	}
	delete(l.sessions, s.id)
	for i, x := range l.order {
		if x == s.id {
			l.order = append(l.order[:i], l.order[i+1:]...)
			return
		}
	}
}

func errMessage(err error) string {
	switch e := err.(type) {
	case util.JSError:
		return e.Message
	case *util.JSError:
		if e != nil {
			return e.Message
		}
		return ""
	}
	return err.Error()
}

var loginNodeExec = func() string {
	if p := os.Getenv("NOMI_NODE_BIN"); p != "" {
		return p
	}
	return "node"
}

// Start = start(kind, accountId)（accountId nil = undefined）。
func (l *AccountLogin) Start(kind string, accountID *string) (ev *util.Obj, err error) {
	defer catchJS(&err)
	if !isKind(kind) {
		// resolveCliBin 里 `for (const c of CANDIDATES[kind])` 的 TypeError
		panic(typeErr("CANDIDATES[kind] is not iterable"))
	}
	bin := harness.ResolveHarnessBin(kind)
	if bin == "" {
		panic(jsThrow("Error", t("electron.common.isn-t-installed-yet-install-it-first", kind)))
	}
	created := accountID == nil
	var account string
	if accountID != nil {
		account = *accountID
	} else {
		accObj, cerr := l.d.Accounts.Create(kind, undef)
		if cerr != nil {
			return nil, cerr
		}
		account = jsStr(accObj.Get("id"))
	}
	if err := l.d.Accounts.PrepareLogin(account); err != nil {
		return nil, err
	}
	target, err := l.d.Accounts.LoginTarget(account)
	if err != nil {
		return nil, err
	}
	if target.Kind != kind {
		panic(jsThrow("Error", t("electron.common.account-not-found")))
	}
	id := account
	l.Cancel(id)
	// 登录用的 CLI 不在账号目录里跑：工作目录在账号目录里时，lsof 会把它（和它拉起的原生程序）
	// 算成「在用这个账号的进程」，登录卡住 / 没退干净时账号就删不掉。用一个空的临时目录。
	cwd := os.TempDir()
	if d, err := os.MkdirTemp("", "nomi-acct-login-"); err == nil {
		cwd = d
	}
	args := LoginArgs(kind)
	script := harness.IsScript(bin)
	extra := util.NewObj()
	if script {
		extra.Set("ELECTRON_RUN_AS_NODE", "1")
	}
	env := cli.BuildCliEnv(target.Env, extra)
	file, argv := bin, args
	if script {
		file, argv = loginNodeExec(), append([]string{bin}, args...)
	}
	launch := cli.ResolveHarnessLaunch(file, argv, env, usage.Platform(), nil)
	startEv := util.NewObj("id", id, "kind", kind, "state", "starting")
	s := &loginSession{
		id:        id,
		kind:      kind,
		accountID: account,
		created:   created,
		cwd:       cwd,
		last:      startEv,
		closedCh:  make(chan struct{}),
	}
	tm := l.d.TimeoutMs
	if tm == 0 {
		tm = loginTimeoutMs
	}
	onData := func(c string) {
		var emitEv *util.Obj
		l.mu.Lock()
		if !s.finished {
			s.out += c
			if n := len16(s.out); n > 64*1024 {
				s.out = slice16(s.out, n-64*1024, n)
			}
			if s.last.Get("state") != "verifying" {
				p := ParseLoginOutput(s.out)
				if p.Has("url") || p.Has("code") || p.Get("needsCode") == true {
					e := util.NewObj("state", "waiting")
					for _, k := range p.Keys() {
						e.Set(k, p.Get(k))
					}
					emitEv = makeLoginEvent(s, e)
					s.last = emitEv
				}
			}
		}
		l.mu.Unlock()
		l.emit(emitEv)
	}
	nodeproc.Spawn(launch.File, launch.Args, nodeproc.Options{
		Cwd:          cwd,
		Env:          usage.EnvSlice(launch.Env),
		Verbatim:     launch.Verbatim,
		RawCallbacks: true,
		Setup: func(child *nodeproc.Child) {
			s.child = child
			l.mu.Lock()
			l.sessions[id] = s
			l.order = append(l.order, id)
			l.mu.Unlock()
			l.emit(startEv)
			l.mu.Lock()
			if !s.finished {
				s.timer = time.AfterFunc(time.Duration(tm)*time.Millisecond, func() {
					l.fail(s, t("electron.common.sign-in-timed-out-try-again"))
				})
			}
			l.mu.Unlock()
			child.OnStdout(onData)
			child.OnStderr(onData)
			child.OnError(func(e error) { l.fail(s, errMessage(e)) })
			child.OnClose(func(code *int, _ string) {
				s.closeOnce.Do(func() { close(s.closedCh) })
				l.onExit(s, code)
			})
		},
	})
	return startEv, nil
}

func (l *AccountLogin) collect(s *loginSession) {
	l.mu.Lock()
	if s.finished {
		l.mu.Unlock()
		return
	}
	s.finished = true
	stopTimerLocked(s)
	l.delSessionLocked(s)
	l.mu.Unlock()

	account, err := l.d.Accounts.Refresh(s.accountID)
	if err == nil && account.Get("loggedIn") != true && !truthy(account.Get("loggedIn")) {
		err = jsThrow("Error", t("electron.common.sign-in-finished-but-the-cli-still-reports"))
	}
	if err != nil {
		l.emit(makeLoginEvent(s, util.NewObj("state", "error", "message", errMessage(err))))
		l.scheduleCleanup(s, true)
		return
	}
	l.emit(makeLoginEvent(s, util.NewObj("state", "done", "account", account)))
	l.scheduleCleanup(s, false)
}

// Input = input(id, text).
func (l *AccountLogin) Input(id string, text any) bool {
	var stdin *nodeproc.Stdin
	var emitEv *util.Obj
	l.mu.Lock()
	s := l.sessions[id]
	if s == nil || s.finished || s.child == nil || !s.child.Stdin.Writable() {
		l.mu.Unlock()
		return false
	}
	stdin = s.child.Stdin
	e := s.last.Clone()
	e.Set("state", "verifying")
	e.Set("needsCode", false)
	emitEv = makeLoginEvent(s, e)
	s.last = emitEv
	l.mu.Unlock()

	stdin.Write(slice16(util.JSTrim(jsStr(text)), 0, 2000) + "\n")
	l.emit(emitEv)
	return true
}

// Cancel = cancel(id).
func (l *AccountLogin) Cancel(id string) bool {
	var s *loginSession
	var child *nodeproc.Child
	l.mu.Lock()
	s = l.sessions[id]
	if s == nil || s.finished {
		l.mu.Unlock()
		return false
	}
	s.finished = true
	stopTimerLocked(s)
	l.delSessionLocked(s)
	child = s.child
	ev := makeLoginEvent(s, util.NewObj("state", "cancelled"))
	s.last = ev
	l.mu.Unlock()

	if child != nil {
		cli.KillProcessTree(clisdk.ProcChild{Child: child})
	}
	l.emit(ev)
	l.scheduleCleanup(s, true)
	return true
}

func (l *AccountLogin) fail(s *loginSession, message string) {
	var out string
	var child *nodeproc.Child
	l.mu.Lock()
	if s.finished {
		l.mu.Unlock()
		return
	}
	s.finished = true
	stopTimerLocked(s)
	l.delSessionLocked(s)
	out = s.out
	child = s.child
	l.mu.Unlock()

	if child != nil {
		cli.KillProcessTree(clisdk.ProcChild{Child: child})
	}
	ev := makeLoginEvent(s, util.NewObj("state", "error", "message", message))
	if blockedRe.MatchString(StripTerminal(out)) || blockedRe.MatchString(message) {
		// 官方服务拒绝了这个网络（地区不受支持 / 代理没生效）：界面给出明显的提示和代理开关
		ev.Set("hint", "network-blocked")
		ev.Set("useShellProxy", cli.UseShellProxy())
		if p := cli.DetectedShellProxy(); p != "" {
			ev.Set("shellProxy", p)
		}
	}
	l.emit(ev)
	l.scheduleCleanup(s, true)
}

// blockedRe：登录请求被官方服务以 403 拒绝（Codex 设备码：device code request failed with status 403 Forbidden）
var blockedRe = regexp.MustCompile(`(?i)status 403\b|403 Forbidden|unsupported_country`)

func (l *AccountLogin) onExit(s *loginSession, code *int) {
	l.mu.Lock()
	finished := s.finished
	var tail string
	if !finished && (code == nil || *code != 0) {
		tail = l.tailLocked(s)
	}
	l.mu.Unlock()
	if finished {
		return
	}
	if code == nil || *code != 0 {
		c := "null"
		if code != nil {
			c = jsStr(float64(*code))
		}
		l.fail(s, orStr(tail, t("electron.common.sign-in-didn-t-finish-exit-code", c)))
		return
	}
	l.collect(s)
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (l *AccountLogin) tailLocked(s *loginSession) string {
	lines := strings.Split(util.JSTrim(StripTerminal(s.out)), "\n")
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	return strings.Join(lines, "\n")
}

func (l *AccountLogin) scheduleCleanup(s *loginSession, failed bool) {
	s.cleanupOnce.Do(func() {
		clean := func() {
			if s.cwd != os.TempDir() && strings.HasPrefix(filepath.Base(s.cwd), "nomi-acct-login-") {
				_ = os.RemoveAll(s.cwd)
			}
			if !failed || !s.created {
				return
			}
			if err := l.d.Accounts.Remove(s.accountID, true); err != nil && l.d.Logger != nil {
				l.d.Logger.Warn("login account cleanup failed", errString(err))
			}
		}
		if s.closedCh == nil {
			clean()
			return
		}
		go func() {
			<-s.closedCh
			clean()
		}()
	})
}

// Dispose = dispose.
func (l *AccountLogin) Dispose() {
	l.mu.Lock()
	ids := append([]string(nil), l.order...)
	l.mu.Unlock()
	for _, id := range ids {
		l.Cancel(id)
	}
}

// OpenURL = openUrl.
func (l *AccountLogin) OpenURL(raw string) (bool, error) {
	if !IsLoginURL(raw) {
		return false, nil
	}
	if l.d.OpenExternal != nil {
		if err := l.d.OpenExternal(raw); err != nil {
			return false, err
		}
	}
	return true, nil
}

var loginHosts = []string{"claude.com", "claude.ai", "anthropic.com", "auth.openai.com", "accounts.x.ai", "auth.x.ai", "accounts.google.com"}

// IsLoginURL = isLoginUrl.
func IsLoginURL(raw string) bool {
	u, err := url.Parse(util.JSTrim(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, x := range loginHosts {
		if h == x || strings.HasSuffix(h, "."+x) {
			return true
		}
	}
	return false
}

// LoginBroadcaster = loginBroadcaster.
func LoginBroadcaster(events deps.Events) func(e *util.Obj) {
	return func(e *util.Obj) { events.Publish("cliAccount.login", e) }
}
