package accounts

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/shared"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodefs"
)

const (
	storeFile       = "accounts.json"
	sessionsFile    = "session-accounts.json"
	maxSessions     = 5000
	logoutTimeoutMs = 20_000
)

// AccountError = AccountError（Code: not-found / in-use / no-account / unsupported / unknown-live / external-busy）。
// no-account：还没有 Nomi 管理的官方账号（不再退回这台电脑上 CLI 自己的登录）。
// external-busy：有 Nomi 之外的 CLI 进程在用这个账号目录（Pids），界面可以让用户选择结束它们再删除。
type AccountError struct {
	Code, Message string
	Pids          []float64
}

func (e *AccountError) Error() string { return e.Message }

func accountErr(code, msg string) *AccountError { return &AccountError{Code: code, Message: msg} }

// 旧版本有一条「本机登录」记录（id local-<kind>，没有账号目录，用这台电脑上 CLI 自己的登录）。
// 现在只有 Nomi 管理的官方账号和第三方模型：读取时删掉这类记录，指向它的默认 / 标签按没有指定处理。

// IsLegacyLocalID：id 是旧版本的「本机登录」哨兵（local-<kind>；官方账号的 id 是 uuid，不会撞上）
func IsLegacyLocalID(id string) bool { return strings.HasPrefix(id, "local-") }

// ServiceDeps = AccountService 的构造参数（nil / 零值 = 未注入）。
type ServiceDeps struct {
	Root             string
	Logger           deps.Logger
	Events           deps.Events
	Env              *util.Obj
	Home             string
	Platform         string
	Keychain         KeychainAdapter
	Identity         *IdentityDeps
	Now              func() float64
	OnDefaultChanged func(kind string)
	// InUse 返回 nil = undefined
	InUse         func(kind, accountID string) any
	OnChanged     func()
	Logout        func(kind string, env *util.Obj) error
	LiveProcesses func(kind, dir string) (LiveCheck, error)
	// Procs：本机进程表（判断进程是不是 Nomi 自己拉起的、会话文件里的 pid 还是不是这个 CLI）；nil = 不看
	Procs func() []ProcRow
	// KillPid：删除时用户选择「结束这些进程」才用（nodeproc.KillPid）
	KillPid func(pid int, signal string) error
	// Sleep：等被结束的进程退出（测试注入；nil = time.Sleep，锁外睡）
	Sleep func(ms int)
}

// RemoveOpts：Force = 读不到是否有进程在用时也删除；StopExternal = 先结束 Nomi 之外还在用这个账号的 CLI 进程再删除，
// 只认 StopPids 里那批（确认弹窗列出的进程快照），没给的进程一律不结束。
type RemoveOpts struct {
	Force, StopExternal bool
	// StopPids：用户确认过的进程号（external-busy 错误的 Pids）。范围对不上就重新报 external-busy 让界面再确认
	StopPids []float64
	// stopChecked：已被确认过的那批进程已经被结束（提交时重新扫描 → 范围一致 → stopConfirmed）。
	// 仅由 remove 在调用 stopConfirmed 后内部置位：之后扫描变成 idle 才允许删除，范围变了不许报成功
	stopChecked bool
}

type storeT struct {
	accounts []any
	defaults any
	// 数组形 defaults 上的非下标属性（JSON.stringify 不输出）
	hidden map[string]any
}

type sessionMapT struct {
	keys []string
	m    map[string]string
}

func (s *sessionMapT) del(k string) {
	if _, ok := s.m[k]; !ok {
		return
	}
	delete(s.m, k)
	for i, x := range s.keys {
		if x == k {
			s.keys = append(s.keys[:i], s.keys[i+1:]...)
			break
		}
	}
}

func (s *sessionMapT) set(k, v string) {
	if _, ok := s.m[k]; !ok {
		s.keys = append(s.keys, k)
	}
	s.m[k] = v
}

// AccountService = AccountService（线程安全，外部回调与 I/O 均在锁外执行）。
type AccountService struct {
	mu         sync.Mutex
	d          ServiceDeps
	data       *storeT
	sessions   *sessionMapT
	initNotify bool
}

// NewAccountService = new AccountService(d)（mkdirSync root）。
func NewAccountService(d ServiceDeps) (*AccountService, error) {
	if err := os.MkdirAll(d.Root, 0o777); err != nil {
		return nil, jsThrow("Error", nodefs.Message(err, "mkdir", d.Root))
	}
	return &AccountService{d: d}, nil
}

func (s *AccountService) now() float64 {
	if s.d.Now != nil {
		return s.d.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (s *AccountService) env() *util.Obj {
	if s.d.Env != nil {
		return s.d.Env
	}
	return usage.ProcessEnv()
}

func (s *AccountService) file() string { return filepath.Join(s.d.Root, storeFile) }

func (s *AccountService) platform() string {
	if s.d.Platform != "" {
		return s.d.Platform
	}
	return usage.Platform()
}

/* ------------------------------ record helpers ------------------------------ */

// setProp = a[k] = v（严格模式：原始值上抛 TypeError）。
func setProp(a any, k string, v any) {
	switch x := a.(type) {
	case *util.Obj:
		x.Set(k, v)
		return
	case []any:
		return // 不会出现：记录是数组时属性不进 JSON
	case nil:
		panic(typeErr("Cannot set properties of null (setting '" + k + "')"))
	case util.JSUndefined:
		panic(typeErr("Cannot set properties of undefined (setting '" + k + "')"))
	case string:
		panic(typeErr("Cannot create property '" + k + "' on string '" + x + "'"))
	case float64:
		panic(typeErr("Cannot create property '" + k + "' on number '" + jsStr(x) + "'"))
	case bool:
		panic(typeErr("Cannot create property '" + k + "' on boolean '" + jsStr(x) + "'"))
	}
}

func delProp(a any, k string) {
	switch x := a.(type) {
	case *util.Obj:
		x.Delete(k)
	case nil:
		panic(typeErr("Cannot convert undefined or null to object"))
	}
}

// dirOf = a.dir（nil = null / undefined；只认字符串目录）。
func dirOf(a any) *string {
	v := prop(a, "dir")
	switch x := v.(type) {
	case string:
		return &x
	case nil, util.JSUndefined:
		return nil
	}
	panic(typeErr(`The "path" argument must be of type string. Received ` + describeArg(v)))
}

func describeArg(v any) string {
	switch x := v.(type) {
	case float64:
		return "type number (" + jsStr(x) + ")"
	case bool:
		return "type boolean (" + jsStr(x) + ")"
	case []any:
		return "an instance of Array"
	}
	return "an instance of Object"
}

func hasDir(p *string) bool { return p != nil && *p != "" }

func kindOf(a any) string { k, _ := prop(a, "kind").(string); return k }

// primaryKey = key.split('|')[0].
func primaryKey(key any) string {
	switch x := key.(type) {
	case string:
		return strings.SplitN(x, "|", 2)[0]
	case nil:
		panic(typeErr("Cannot read properties of null (reading 'split')"))
	case util.JSUndefined:
		panic(typeErr("Cannot read properties of undefined (reading 'split')"))
	}
	panic(typeErr("key.split is not a function"))
}

func t(key string, args ...any) string { return i18n.T(key, args...) }

/* --------------------------------- store --------------------------------- */

func (s *AccountService) storeLocked() *storeT {
	if s.data != nil {
		return s.data
	}
	st := &storeT{accounts: []any{}, defaults: util.NewObj()}
	if b, err := os.ReadFile(s.file()); err == nil {
		if raw, err := parseJSON(string(b)); err == nil && !nullish(raw) {
			if prop(raw, "version") == float64(2) {
				if arr, ok := prop(raw, "accounts").([]any); ok {
					st.accounts = arr
					st.defaults = orElse(prop(raw, "defaults"), util.NewObj())
				}
			}
		}
	}
	s.data = st
	s.dropLocalRecords()
	s.migrateVault()
	s.dropRetiredKinds()
	return st
}

// dropLocalRecords：删掉旧版本的「本机登录」记录（没有 Nomi 账号目录的记录），以及指向它的默认账号。
// 只改 Nomi 的账号清单，不碰 ~/.claude、~/.codex 这些 CLI 自己的目录。
func (s *AccountService) dropLocalRecords() {
	st := s.data
	kept := make([]any, 0, len(st.accounts))
	dropped := map[string]bool{}
	for _, a := range st.accounts {
		o, ok := a.(*util.Obj)
		if !ok || o == nil {
			kept = append(kept, a) // 格式不对的记录照旧留着（其余读取路径按原样报错）
			continue
		}
		id, _ := o.Get("id").(string)
		dir := o.Get("dir")
		if !IsLegacyLocalID(id) && !nullish(dir) && dir != "" {
			kept = append(kept, a)
			continue
		}
		dropped[id] = true
	}
	changed := len(kept) != len(st.accounts)
	st.accounts = kept
	for _, kind := range AccountKinds {
		if d, ok := st.getDefault(kind).(string); ok && (dropped[d] || IsLegacyLocalID(d)) {
			st.deleteDefault(kind)
			changed = true
		}
	}
	if !changed || !usage.ExistsSync(s.file()) {
		return
	}
	if err := utils.WritePrivateFileAtomicNode(s.file(), []byte(st.json())); err != nil {
		s.warn("drop local sign-in records: save failed", errString(err))
	}
}

// retiredKinds：不再支持官方账号的 CLI（Gemini：Google 不再让 Gemini CLI 用个人 Google 账号登录）。
// 旧版本留下的账号记录、默认账号和 Nomi 账号目录里的登录凭据在读取时删掉；终端里 ~/.gemini 的登录不动
var retiredKinds = map[string]bool{"gemini": true}

func (s *AccountService) dropRetiredKinds() {
	st := s.data
	kept := make([]any, 0, len(st.accounts))
	dropped := map[string]bool{}
	homes := filepath.Join(s.d.Root, "homes")
	for _, a := range st.accounts {
		kind := jsStr(prop(a, "kind"))
		if !retiredKinds[kind] || isKind(kind) {
			kept = append(kept, a)
			continue
		}
		dropped[kind] = true
		// 只删 Nomi 自己的账号目录（userData/cli-accounts/homes/<kind>/…）
		if dir := dirOf(a); hasDir(dir) {
			if rel, err := filepath.Rel(homes, *dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				_ = nodefs.RmForce(*dir)
			}
		}
	}
	if len(dropped) == 0 {
		return
	}
	st.accounts = kept
	for kind := range dropped {
		st.deleteDefault(kind)
		_ = nodefs.RmForce(filepath.Join(homes, kind))
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				s.warn("drop retired accounts: save failed", r)
			}
		}()
		s.saveLocked()
		s.initNotify = true
	}()
}

func (st *storeT) json() string {
	return util.StringifyIndent(util.NewObj("version", float64(2), "accounts", st.accounts, "defaults", st.defaults), "  ")
}

func (st *storeT) getDefault(kind string) any {
	switch x := st.defaults.(type) {
	case *util.Obj:
		if v, ok := x.Lookup(kind); ok {
			return v
		}
		return undef
	case []any:
		if v, ok := st.hidden[kind]; ok {
			return v
		}
	}
	return undef
}

func (st *storeT) setDefault(kind, id string) {
	switch x := st.defaults.(type) {
	case *util.Obj:
		x.Set(kind, id)
	case []any:
		if st.hidden == nil {
			st.hidden = map[string]any{}
		}
		st.hidden[kind] = id
	default:
		setProp(x, kind, id)
	}
}

func (st *storeT) deleteDefault(kind string) {
	switch x := st.defaults.(type) {
	case *util.Obj:
		x.Delete(kind)
	case []any:
		delete(st.hidden, kind)
	}
}

func (s *AccountService) saveLocked() {
	if err := utils.WritePrivateFileAtomicNode(s.file(), []byte(s.storeLocked().json())); err != nil {
		panic(err)
	}
}

func (s *AccountService) takeNotifyLocked(saved bool) bool {
	n := saved || s.initNotify
	s.initNotify = false
	return n
}

func (s *AccountService) notifyChanged() {
	if s.d.OnChanged != nil {
		s.d.OnChanged()
	}
}

var (
	vaultEmailRe = util.JSRe(`"email(?:Address)?"\s*:\s*"([^"]+)"`)
	vaultLabelRe = util.JSRe(`"label"\s*:\s*"([^"]+)"`)
)

func (s *AccountService) warn(msg string, data any) {
	if s.d.Logger != nil {
		s.d.Logger.Warn(msg, data)
	}
}

func (s *AccountService) info(msg string, data any) {
	if s.d.Logger != nil {
		s.d.Logger.Info(msg, data)
	}
}

// iterate = for (const a of v)（字符串按码点；不可迭代抛 TypeError）。
func iterate(v any, expr string, fn func(any)) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			fn(e)
		}
	case string:
		for _, r := range x {
			fn(string(r))
		}
	case nil, util.JSUndefined:
		panic(typeErr(expr + " is not iterable"))
	case float64:
		panic(typeErr("number " + util.JSString(x) + " is not iterable (cannot read property Symbol(Symbol.iterator))"))
	case bool:
		panic(typeErr("boolean " + util.JSString(x) + " is not iterable (cannot read property Symbol(Symbol.iterator))"))
	default:
		// `raw.accounts ?? []`：V8 对非简单引用报 `<typeof> … (cannot read property Symbol(Symbol.iterator))`
		panic(typeErr("object is not iterable (cannot read property Symbol(Symbol.iterator))"))
	}
}

func (s *AccountService) migrateVault() {
	st := s.data
	beforeLen := len(st.accounts)
	migrated := 0
	var pendingDelete, pendingArchive []string
	for _, kind := range AccountKinds {
		legacy := filepath.Join(s.d.Root, kind+".json")
		if !usage.ExistsSync(legacy) {
			continue
		}
		var perr error
		func() {
			defer catchJS(&perr)
			b, err := os.ReadFile(legacy)
			if err != nil {
				panic(jsThrow("Error", nodefs.ReadFileError(err, legacy)))
			}
			raw, err := parseJSON(string(b))
			if err != nil {
				panic(err)
			}
			list := orElse(prop(raw, "accounts"), []any{})
			iterate(list, "raw.accounts", func(a any) {
				id := uuid.NewString()
				label := jsStr(orElse(prop(a, "label"), orElse(opt(prop(a, "identity"), "email"), t("electron.common.official-account"))))
				st.accounts = append(st.accounts, util.NewObj(
					"id", id, "kind", kind, "label", slice16(label, 0, 60),
					"dir", AccountDirFor(s.d.Root, kind, id),
					"identity", orElse(prop(a, "identity"), nil),
					"loggedIn", false, "needsLogin", true,
					"createdAt", orElse(prop(a, "createdAt"), s.now())))
				migrated++
			})
			pendingDelete = append(pendingDelete, legacy)
		}()
		if perr == nil {
			continue
		}
		s.warn("legacy account vault unreadable; will archive after stubs", util.NewObj("kind", kind, "error", errString(perr)))
		if b, err := os.ReadFile(legacy); err == nil {
			blob := string(b)
			var emails, labels []string
			for _, m := range vaultEmailRe.FindAllStringSubmatch(blob, -1) {
				emails = append(emails, m[1])
			}
			for _, m := range vaultLabelRe.FindAllStringSubmatch(blob, -1) {
				labels = append(labels, m[1])
			}
			n := max(len(emails), len(labels))
			for i := 0; i < n; i++ {
				id := uuid.NewString()
				email := ""
				if i < len(emails) {
					email = emails[i]
				}
				var label string
				switch {
				case i < len(labels):
					label = labels[i]
				case email != "":
					label = email
				default:
					label = t("electron.common.official-account")
				}
				var ident any
				if email != "" {
					ident = util.NewObj("key", email, "email", email)
				}
				st.accounts = append(st.accounts, util.NewObj(
					"id", id, "kind", kind, "label", slice16(label, 0, 60),
					"dir", AccountDirFor(s.d.Root, kind, id), "identity", ident,
					"loggedIn", false, "needsLogin", true, "createdAt", s.now()))
				migrated++
			}
		}
		pendingArchive = append(pendingArchive, legacy)
	}
	if len(pendingDelete) == 0 && len(pendingArchive) == 0 {
		return
	}
	if migrated > 0 || len(pendingDelete) > 0 {
		if err := utils.WritePrivateFileAtomicNode(s.file(), []byte(st.json())); err != nil {
			st.accounts = st.accounts[:beforeLen]
			s.warn("legacy vault migration write failed; vault kept", errString(err))
			return
		}
	}
	for _, f := range pendingDelete {
		_ = os.Remove(f)
	}
	for _, f := range pendingArchive {
		base := strings.TrimSuffix(filepath.Base(f), ".json")
		archive := filepath.Join(s.d.Root, "vault-unreadable", base+"-"+jsStr(s.now())+".json")
		if err := os.MkdirAll(filepath.Dir(archive), 0o777); err != nil {
			s.warn("legacy vault left in place (archive failed)", util.NewObj("file", f, "error", "Error: "+nodefs.Message(err, "mkdir", filepath.Dir(archive))))
			continue
		}
		if err := os.Rename(f, archive); err != nil {
			s.warn("legacy vault left in place (archive failed)", util.NewObj("file", f, "error", "Error: "+nodefs.Message(err, "rename", f, archive)))
			continue
		}
		s.warn("legacy vault archived (unreadable, not deleted)", util.NewObj("archive", archive))
	}
	if migrated > 0 || len(pendingDelete) > 0 {
		for _, dir := range []string{"backups", "staging"} {
			_ = nodefs.RmForce(filepath.Join(s.d.Root, dir))
		}
	}
	if migrated > 0 {
		s.info("legacy account vault migrated (credentials removed)", util.NewObj("migrated", float64(migrated)))
	}
}

func (s *AccountService) findLocked(id string) any {
	for _, a := range s.storeLocked().accounts {
		if prop(a, "id") == id {
			return a
		}
	}
	panic(accountErr("not-found", t("electron.common.account-not-found")))
}

// defaultIDLocked：设过且还在的默认账号 > 第一个已登录的账号 > 第一个账号；一个都没有 = ""（没有官方账号）。
func (s *AccountService) defaultIDLocked(kind string) string {
	st := s.storeLocked()
	id := st.getDefault(kind)
	if truthy(id) {
		for _, a := range st.accounts {
			if prop(a, "id") == id && prop(a, "kind") == kind {
				return id.(string)
			}
		}
	}
	first := ""
	for _, a := range st.accounts {
		if prop(a, "kind") != kind {
			continue
		}
		aid, _ := prop(a, "id").(string)
		if truthy(prop(a, "loggedIn")) {
			return aid
		}
		if first == "" {
			first = aid
		}
	}
	return first
}

// HasAccount：有没有 Nomi 管理的官方账号
func (s *AccountService) HasAccount(kind string) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		ok = s.defaultIDLocked(kind) != ""
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	return ok
}

// HasSignedInAccount：有没有已登录的 Nomi 官方账号
func (s *AccountService) HasSignedInAccount(kind string) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, a := range s.storeLocked().accounts {
			if prop(a, "kind") == kind && truthy(prop(a, "loggedIn")) {
				ok = true
				break
			}
		}
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	return ok
}

// DefaultID = defaultId.
func (s *AccountService) DefaultID(kind string) (id string, err error) {
	defer catchJS(&err)
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		id = s.defaultIDLocked(kind)
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	return id, nil
}

// DefaultDir = defaultDir（nil = null）。
func (s *AccountService) DefaultDir(kind string) (dir any, err error) {
	defer catchJS(&err)
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		def := s.defaultIDLocked(kind)
		for _, a := range s.storeLocked().accounts {
			if prop(a, "id") == def {
				dir = orElse(prop(a, "dir"), nil)
				break
			}
		}
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	return dir, nil
}

func problemsJSON(ps []HomeProblem) []any {
	out := make([]any, len(ps))
	for i, p := range ps {
		out[i] = util.NewObj("entry", p.Entry, "reason", p.Reason)
	}
	return out
}

func (s *AccountService) ensureHome(kind string, dir string) []HomeProblem {
	ps, err := EnsureAccountHome(kind, dir, UserCliHome(kind, s.env(), s.d.Home), s.d.Platform)
	if err != nil {
		panic(err)
	}
	return ps
}

func (s *AccountService) inUse(kind string, id any) any {
	if s.d.InUse == nil {
		return float64(0)
	}
	idS, _ := id.(string)
	return orElse(s.d.InUse(kind, idS), float64(0))
}

func isActiveAccount(a any) bool {
	return truthy(prop(a, "loggedIn")) && !truthy(prop(a, "needsLogin"))
}

type viewSnap struct {
	id         any
	kindRaw    any
	kind       string
	label      any
	dir        *string
	identity   any
	active     bool
	isActive   bool
	loggedIn   any
	needsLogin bool
	dup        any
	createdAt  any
	lastUsedAt any
}

func cloneRecordVal(v any) any {
	if o, ok := v.(*util.Obj); ok && o != nil {
		return o.Clone()
	}
	return v
}

func (s *AccountService) snapshotViewLocked(a any) viewSnap {
	kind := kindOf(a)
	var dirCopy *string
	if d := dirOf(a); d != nil {
		ds := *d
		dirCopy = &ds
	}
	id := prop(a, "id")
	active := isActiveAccount(a)
	return viewSnap{
		id:         id,
		kindRaw:    prop(a, "kind"),
		kind:       kind,
		label:      prop(a, "label"),
		dir:        dirCopy,
		identity:   cloneRecordVal(prop(a, "identity")),
		active:     active && s.defaultIDLocked(kind) == id,
		isActive:   active,
		loggedIn:   prop(a, "loggedIn"),
		needsLogin: truthy(prop(a, "needsLogin")),
		dup:        s.duplicateOfLocked(a),
		createdAt:  prop(a, "createdAt"),
		lastUsedAt: prop(a, "lastUsedAt"),
	}
}

func (s *AccountService) buildView(snap viewSnap) *util.Obj {
	return s.buildViewWithProblems(snap, nil, false)
}

func (s *AccountService) buildViewWithProblems(snap viewSnap, preProblems []HomeProblem, hasPreProblems bool) *util.Obj {
	var problems []HomeProblem
	if hasDir(snap.dir) {
		if hasPreProblems {
			problems = preProblems
		} else {
			problems = s.ensureHome(snap.kind, *snap.dir)
			if len(problems) > 0 {
				s.warn("account home shared entries not linked", util.NewObj("kind", snap.kindRaw, "id", snap.id, "problems", problemsJSON(problems)))
			} else {
				problems = nil
			}
		}
	}
	v := util.NewObj("id", snap.id, "kind", snap.kindRaw, "label", snap.label,
		"identity", snap.identity,
		"active", snap.active,
		"loggedIn", snap.loggedIn)
	if snap.needsLogin {
		v.Set("needsLogin", true)
	}
	inUseVal := any(float64(0))
	if snap.isActive {
		inUseVal = s.inUse(snap.kind, snap.id)
	}
	v.Set("inUse", inUseVal)
	v.Set("duplicateOf", snap.dup)
	if hasDir(snap.dir) {
		v.Set("terminalCommand", s.terminalCommand(snap.kind, *snap.dir))
	}
	if len(problems) > 0 {
		v.Set("problems", problemsJSON(problems))
	}
	v.Set("createdAt", snap.createdAt)
	if truthy(snap.lastUsedAt) {
		v.Set("lastUsedAt", snap.lastUsedAt)
	}
	return v
}

func (s *AccountService) terminalCommand(kind, dir string) string {
	var tc *clisdk.TerminalCapability
	if builtin.WithAccounts(kind) {
		tc = builtin.Impl(kind).Terminal
	}
	if tc == nil {
		panic(typeErr("Cannot read properties of undefined (reading 'command')"))
	}
	cmd := tc.Command("", nil, util.NewObj())
	return shared.TerminalLine(cmd.Command, cmd.Args, []shared.KV{{K: HomeEnv(kind), V: dir}}, s.platform())
}

func (s *AccountService) duplicateOfLocked(a any) any {
	key := ""
	if k := opt(prop(a, "identity"), "key"); truthy(k) {
		key = primaryKey(k)
	}
	if key == "" || !truthy(prop(a, "loggedIn")) {
		return undef
	}
	for _, x := range s.storeLocked().accounts {
		if prop(x, "id") != prop(a, "id") && prop(x, "kind") == prop(a, "kind") && truthy(prop(x, "loggedIn")) {
			xk := opt(prop(x, "identity"), "key")
			if truthy(xk) && primaryKey(xk) == key {
				return prop(x, "label")
			}
		}
	}
	return undef
}

// List = list(kind)（kind "" = 全部）。
func (s *AccountService) List(kind string) (out []any, err error) {
	defer catchJS(&err)
	var snaps []viewSnap
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, a := range s.storeLocked().accounts {
			if kind == "" || prop(a, "kind") == kind {
				snaps = append(snaps, s.snapshotViewLocked(a))
			}
		}
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	out = make([]any, 0, len(snaps))
	for _, snap := range snaps {
		out = append(out, s.buildView(snap))
	}
	return out, nil
}

// FindByAccountID = findByAccountId（nil = undefined）。
func (s *AccountService) FindByAccountID(kind, accountID string) (v *util.Obj, err error) {
	defer catchJS(&err)
	id := util.JSTrim(accountID)
	if id == "" {
		return nil, nil
	}
	var match *viewSnap
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer func() {
			notify = s.takeNotifyLocked(false)
		}()
		for _, x := range s.storeLocked().accounts {
			if prop(x, "kind") != kind {
				continue
			}
			ident := prop(x, "identity")
			if opt(ident, "org") == id {
				snap := s.snapshotViewLocked(x)
				match = &snap
				return
			}
			if nullish(ident) {
				continue
			}
			key := prop(ident, "key")
			ks, ok := key.(string)
			if !ok {
				if nullish(key) {
					panic(typeErr("Cannot read properties of " + jsStr(key) + " (reading 'split')"))
				}
				panic(typeErr("x.identity?.key.split is not a function"))
			}
			for _, p := range strings.Split(ks, "|") {
				if p == id {
					snap := s.snapshotViewLocked(x)
					match = &snap
					return
				}
			}
		}
	}()
	if notify {
		s.notifyChanged()
	}
	if match == nil {
		return nil, nil
	}
	return s.buildView(*match), nil
}

func (s *AccountService) sessionMapLocked() *sessionMapT {
	if s.sessions != nil {
		return s.sessions
	}
	m := &sessionMapT{m: map[string]string{}}
	if b, err := os.ReadFile(filepath.Join(s.d.Root, sessionsFile)); err == nil {
		if raw, err := parseJSON(string(b)); err == nil && !nullish(raw) {
			if arr, ok := prop(raw, "sessions").([]any); ok {
				for _, e := range arr {
					if p, ok := e.([]any); ok && len(p) >= 2 {
						k, ok1 := p[0].(string)
						v, ok2 := p[1].(string)
						if ok1 && ok2 {
							m.set(k, v)
						}
					}
				}
			}
		}
	}
	s.sessions = m
	return m
}

// NoteSession = noteSession（accountId nil = null / undefined）。
func (s *AccountService) NoteSession(kind, sessionID string, accountID *string) (err error) {
	defer catchJS(&err)
	sid := util.JSTrim(sessionID)
	if sid == "" {
		return nil
	}
	var data string
	var write bool
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer func() {
			notify = s.takeNotifyLocked(false)
		}()
		id := s.resolveLocked(kind, accountID)
		m := s.sessionMapLocked()
		key := kind + ":" + sid
		if v, ok := m.m[key]; ok && v == id {
			return
		}
		m.del(key)
		m.set(key, id)
		for len(m.keys) > maxSessions {
			m.del(m.keys[0])
		}
		pairs := make([]any, len(m.keys))
		for i, k := range m.keys {
			pairs[i] = []any{k, m.m[k]}
		}
		data = util.Stringify(util.NewObj("version", float64(1), "sessions", pairs))
		write = true
	}()
	if notify {
		s.notifyChanged()
	}
	if !write {
		return nil
	}
	errCh := utils.WritePrivateFileAtomicAsync(filepath.Join(s.d.Root, sessionsFile), []byte(data))
	go func() {
		if err := <-errCh; err != nil {
			s.warn("session-accounts write failed", errString(err))
		}
	}()
	return nil
}

// SessionAccount = sessionAccount（nil = undefined）。
func (s *AccountService) SessionAccount(kind, sessionID string) (v *util.Obj, err error) {
	defer catchJS(&err)
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer func() {
			notify = s.takeNotifyLocked(false)
		}()
		id, ok := s.sessionMapLocked().m[kind+":"+sessionID]
		if !ok || id == "" {
			return
		}
		for _, a := range s.storeLocked().accounts {
			if prop(a, "id") == id && prop(a, "kind") == kind {
				v = util.NewObj("id", prop(a, "id"), "label", orElse(opt(prop(a, "identity"), "name"), orElse(opt(prop(a, "identity"), "email"), prop(a, "label"))))
				return
			}
		}
	}()
	if notify {
		s.notifyChanged()
	}
	return v, nil
}

// IdentityKey = identityKey（accountId nil = null / undefined；结果 nil = null）。
func (s *AccountService) IdentityKey(kind string, accountID *string) (k any, err error) {
	defer catchJS(&err)
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer func() {
			notify = s.takeNotifyLocked(false)
		}()
		want := ""
		if accountID != nil {
			want = *accountID
		} else {
			want = s.defaultIDLocked(kind)
		}
		if want == "" {
			return
		}
		for _, a := range s.storeLocked().accounts {
			if prop(a, "id") == want {
				k = orElse(opt(prop(a, "identity"), "key"), nil)
				return
			}
		}
	}()
	if notify {
		s.notifyChanged()
	}
	return k, nil
}

// Refresh = refresh(id)。
func (s *AccountService) Refresh(id string) (v *util.Obj, err error) {
	defer catchJS(&err)
	var kind string
	var dir *string
	var d IdentityDeps
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.findLocked(id)
		prev := prop(a, "identity")
		kind = kindOf(a)
		if s.d.Identity != nil {
			d = *s.d.Identity
		}
		if d.Env == nil {
			d.Env = s.env()
		}
		d.Home = s.d.Home
		d.WithAccountID = kind == "codex" && !truthy(opt(prev, "accountIdChecked"))
		if dv := prop(a, "dir"); !nullish(dv) {
			ds := jsStr(dv)
			dir = &ds
		}
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}

	r := ReadIdentity(kind, dir, d)

	var snap viewSnap
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.findLocked(id)
		prev := prop(a, "identity")
		setProp(a, "loggedIn", r.Get("loggedIn"))
		if r.Get("loggedIn") == true {
			delProp(a, "needsLogin")
			rkey, hasKey := r.Lookup("key")
			if !hasKey {
				rkey = undef
			}
			same := truthy(prev) && truthy(rkey) && primaryKey(prop(prev, "key")) == primaryKey(rkey)
			var key any
			if truthy(rkey) && same && !truthy(r.Get("accountIdChecked")) {
				key = prop(prev, "key")
			} else {
				key = orElse(rkey, orElse(opt(prev, "key"), prop(a, "id")))
			}
			checked := truthy(r.Get("accountIdChecked")) || (same && truthy(opt(prev, "accountIdChecked")))
			ident := util.NewObj("key", key)
			for _, f := range []string{"name", "email", "plan", "org"} {
				if fv := r.Get(f); truthy(fv) {
					ident.Set(f, fv)
				}
			}
			if checked {
				ident.Set("accountIdChecked", true)
			}
			setProp(a, "identity", ident)
			if truthy(prop(a, "dir")) && isDefaultOfficialLabel(prop(a, "label")) {
				preferred := strTrim(r.Get("name"))
				if preferred == "" {
					preferred = strTrim(r.Get("email"))
				}
				if preferred != "" {
					setProp(a, "label", slice16(preferred, 0, 60))
				}
			}
		}
		s.saveLocked()
		snap = s.snapshotViewLocked(a)
		notify = s.takeNotifyLocked(true)
	}()
	if notify {
		s.notifyChanged()
	}
	return s.buildView(snap), nil
}

func isDefaultOfficialLabel(lbl any) bool {
	if !truthy(lbl) {
		return true
	}
	s := util.JSTrim(jsStr(lbl))
	return s == "" ||
		s == t("electron.common.official-account") ||
		s == "官方账号" ||
		strings.EqualFold(s, "official account") ||
		strings.EqualFold(s, "official accounts")
}

// RefreshAll = refreshAll(kind)。
func (s *AccountService) RefreshAll(kind string) (out []any, err error) {
	defer catchJS(&err)
	var ids []string
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, a := range s.storeLocked().accounts {
			if prop(a, "kind") == kind {
				id, _ := prop(a, "id").(string)
				ids = append(ids, id)
			}
		}
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	for _, id := range ids {
		if _, rerr := s.Refresh(id); rerr != nil {
			s.warn("account identity refresh failed", errString(rerr))
		}
	}
	return s.List(kind)
}

// Create = create(kind, label)（label undefined = util.Undefined）。
func (s *AccountService) Create(kind string, label any) (v *util.Obj, err error) {
	defer catchJS(&err)
	id := uuid.NewString()
	dir := AccountDirFor(s.d.Root, kind, id)
	problems := s.ensureHome(kind, dir)
	if len(problems) > 0 {
		s.warn("account home shared entries not linked", util.NewObj("kind", kind, "problems", problemsJSON(problems)))
	} else {
		problems = nil
	}
	off := t("electron.common.official-account")
	lbl := slice16(jsStr(orElse(label, off)), 0, 60)
	if lbl == "" {
		lbl = off
	}
	var snap viewSnap
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := util.NewObj("id", id, "kind", kind, "label", lbl, "dir", dir, "identity", nil, "loggedIn", false, "createdAt", s.now())
		st := s.storeLocked()
		st.accounts = append(st.accounts, a)
		s.saveLocked()
		snap = s.snapshotViewLocked(a)
		notify = s.takeNotifyLocked(true)
	}()
	if notify {
		s.notifyChanged()
	}
	return s.buildViewWithProblems(snap, problems, true), nil
}

// LoginTarget = loginTarget(id)（Dir nil = null）。
type LoginTarget struct {
	Kind string
	Dir  *string
	Env  *util.Obj
}

func (s *AccountService) LoginTarget(id string) (lt LoginTarget, err error) {
	defer catchJS(&err)
	var kind string
	var dir *string
	var baseEnv *util.Obj
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.findLocked(id)
		kind = kindOf(a)
		if d := dirOf(a); d != nil {
			ds := *d
			dir = &ds
		}
		baseEnv = cli.WithCliPath(s.env())
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	if hasDir(dir) {
		s.ensureHome(kind, *dir)
	}
	return LoginTarget{Kind: kind, Dir: dir, Env: OfficialAccountEnv(kind, baseEnv, dir)}, nil
}

// SetDefault = setDefault(kind, id).
func (s *AccountService) SetDefault(kind, id string) (v *util.Obj, err error) {
	defer catchJS(&err)
	var before string
	var snap viewSnap
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.findLocked(id)
		if prop(a, "kind") != kind {
			panic(accountErr("not-found", t("electron.common.account-not-found")))
		}
		before = s.defaultIDLocked(kind)
		s.storeLocked().setDefault(kind, id)
		setProp(a, "lastUsedAt", s.now())
		s.saveLocked()
		snap = s.snapshotViewLocked(a)
		notify = s.takeNotifyLocked(true)
	}()
	if notify {
		s.notifyChanged()
	}
	if before != id && s.d.OnDefaultChanged != nil {
		s.d.OnDefaultChanged(kind)
	}
	return s.buildView(snap), nil
}

// Rename = rename(id, label).
func (s *AccountService) Rename(id string, label any) (v *util.Obj, err error) {
	defer catchJS(&err)
	next := slice16(util.JSTrim(jsStr(orElse(label, ""))), 0, 60)
	if next == "" {
		panic(util.JSError{Name: "Error", Message: t("electron.common.title-cannot-be-empty")})
	}
	var snap viewSnap
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.findLocked(id)
		setProp(a, "label", next)
		s.saveLocked()
		snap = s.snapshotViewLocked(a)
		notify = s.takeNotifyLocked(true)
	}()
	if notify {
		s.notifyChanged()
	}
	return s.buildView(snap), nil
}

// Remove = remove(id, { force }).
func (s *AccountService) Remove(id string, force bool) error {
	return s.RemoveWith(id, RemoveOpts{Force: force})
}

// RemoveWith = remove(id, opts)。
func (s *AccountService) RemoveWith(id string, o RemoveOpts) (err error) {
	defer catchJS(&err)
	s.remove(id, o)
	return nil
}

// liveCheck：这个账号目录还有没有 Nomi 之外的 CLI 进程在用（读不到 = unknown）
func (s *AccountService) liveCheck(kind, dir string) LiveCheck {
	live := LiveCheck{State: "unknown"}
	func() {
		var lerr error
		defer func() {
			if lerr != nil {
				live = LiveCheck{State: "unknown"}
			}
		}()
		defer catchJS(&lerr)
		if s.d.LiveProcesses != nil {
			l, e := s.d.LiveProcesses(kind, dir)
			if e != nil {
				lerr = e
				return
			}
			live = l
		} else {
			live = LiveProcesses(kind, dir, LiveDeps{Platform: s.d.Platform, Procs: s.d.Procs})
		}
	}()
	return live
}

func externalBusyErr(live LiveCheck) *AccountError {
	ps := make([]string, 0, 5)
	for i, p := range live.Pids {
		if i >= 5 {
			break
		}
		ps = append(ps, jsStr(p))
	}
	msg := t("electron.common.cli-process-es-outside-nomi-still-use-this", jsStr(float64(len(live.Pids))), strings.Join(ps, ", "))
	e := accountErr("external-busy", msg)
	e.Pids = append([]float64(nil), live.Pids...)
	return e
}

// stoppedCheck：结束确认的那批之后的扫描结果 → external-busy 用的检查结果。
// 读不到（unknown）保留 unknown 的提示；除此之外一律当 busy，Pids 为空也照样报失败（不能把「确认的进程已经退出、
// 又冒出没确认过的进程 / 范围变了」当成删除成功）。
func stoppedCheck(live LiveCheck) LiveCheck {
	if live.State == "unknown" {
		return live
	}
	return LiveCheck{State: "busy", Pids: live.Pids}
}

// scopeUnchanged：这次扫描到的进程和用户确认过的是同一批（pid 变了、多了或少了都算范围变了）
func scopeUnchanged(confirmed, live []float64) bool {
	if len(confirmed) == 0 || len(live) != len(confirmed) {
		return false
	}
	want := make(map[float64]bool, len(confirmed))
	for _, p := range confirmed {
		if want[p] {
			return false
		}
		want[p] = true
	}
	for _, p := range live {
		if !want[p] {
			return false
		}
	}
	return true
}

// stopConfirmed：用户确认后结束确认弹窗里列出的那批进程（先 SIGTERM，等一会儿还在再 SIGKILL），返回结束后的检查结果。
// 只动 confirmed 里的 pid；扫描结果和确认的不一致（新进程出现 / 旧进程退出用了别的 pid）就不动，交给调用方重新确认。
func (s *AccountService) stopConfirmed(kind, dir string, confirmed []float64) LiveCheck {
	live := s.liveCheck(kind, dir)
	if live.State != "busy" || !scopeUnchanged(confirmed, live.Pids) || s.d.KillPid == nil {
		return live
	}
	sleep := s.d.Sleep
	if sleep == nil {
		sleep = func(ms int) {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	}
	targets := map[float64]bool{}
	for _, p := range confirmed {
		targets[p] = true
	}
	for _, sig := range []string{"SIGTERM", "SIGKILL"} {
		for p := range targets {
			if err := s.d.KillPid(int(p), sig); err != nil {
				s.warn("account remove: stop external cli failed", util.NewObj("pid", p, "signal", sig, "e", errString(err)))
			}
		}
		for i := 0; i < 15; i++ {
			sleep(200)
			live = s.liveCheck(kind, dir)
			if live.State != "busy" {
				return live
			}
			still := map[float64]bool{}
			for _, p := range live.Pids {
				if targets[p] {
					still[p] = true
				}
			}
			if len(still) == 0 {
				// 剩下的是新出现的进程：不替用户结束没确认过的
				return live
			}
			targets = still
		}
	}
	return live
}

func (s *AccountService) remove(id string, o RemoveOpts) {
	force := o.Force
	var kind string
	var dir *string
	var active, loggedIn bool
	var recID, recKind any
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.findLocked(id)
		kind = kindOf(a)
		if d := dirOf(a); d != nil {
			ds := *d
			dir = &ds
		}
		if !hasDir(dir) {
			panic(accountErr("not-found", t("electron.common.account-not-found")))
		}
		active = isActiveAccount(a)
		loggedIn = truthy(prop(a, "loggedIn"))
		recID = prop(a, "id")
		recKind = prop(a, "kind")
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	if active {
		busy := s.inUse(kind, recID)
		if f, ok := busy.(float64); ok && f > 0 {
			panic(accountErr("in-use", t("electron.common.tab-s-still-use-this-account-close-them", jsStr(busy))))
		}
	}
	live := s.liveCheck(kind, *dir)
	if o.StopExternal && len(o.StopPids) > 0 && live.State != "unknown" {
		// 只结束用户确认过的那批：提交时重新扫描。
		// - 读不到（unknown）：范围未知，即使 force 也不结束、不删除；
		// - 和确认的范围一致：结束这批，之后还有没确认的进程就重新报 external-busy；
		// - 范围变了（新进程出现 / 旧进程已退出）：一个都不结束，交给界面按新快照重新确认。
		if live.State == "busy" && scopeUnchanged(o.StopPids, live.Pids) {
			live = s.stopConfirmed(kind, *dir, o.StopPids)
			o.stopChecked = true
		}
		// 只有结束确认的那批之后账号确实空闲才允许删除；范围变了（哪怕新扫描是 idle）也不能报成功
		if !o.stopChecked || live.State != "idle" {
			panic(externalBusyErr(stoppedCheck(live)))
		}
	}
	switch {
	case live.State == "busy":
		panic(externalBusyErr(live))
	case live.State == "unknown" && !force:
		panic(accountErr("unknown-live", t("electron.common.could-not-confirm-whether-a-cli-is-still")))
	case live.State == "unknown":
		s.warn("account remove forced while liveProcesses unknown", util.NewObj("id", recID, "kind", recKind))
	}
	if loggedIn {
		env := OfficialAccountEnv(kind, cli.WithCliPath(s.env()), dir)
		var lerr error
		func() {
			defer catchJS(&lerr)
			if s.d.Logout != nil {
				lerr = s.d.Logout(kind, env)
			} else {
				lerr = cliLogout(kind, env)
			}
		}()
		if lerr != nil {
			s.warn("account logout failed", errString(lerr))
		}
	}
	s.removeKeychainEntry(kind, dir)
	_ = nodefs.RmForce(*dir)
	var wasDefault bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		st := s.storeLocked()
		var target any
		kept := make([]any, 0, len(st.accounts))
		for _, x := range st.accounts {
			if prop(x, "id") == id {
				target = x
			} else {
				kept = append(kept, x)
			}
		}
		if target == nil {
			panic(accountErr("not-found", t("electron.common.account-not-found")))
		}
		wasDefault = st.getDefault(kind) == id || (isActiveAccount(target) && s.defaultIDLocked(kind) == id)
		st.accounts = kept
		if st.getDefault(kind) == id {
			st.deleteDefault(kind)
		}
		s.saveLocked()
		notify = s.takeNotifyLocked(true)
	}()
	if notify {
		s.notifyChanged()
	}
	if wasDefault && s.d.OnDefaultChanged != nil {
		s.d.OnDefaultChanged(kind)
	}
}

func (s *AccountService) removeKeychainEntry(kind string, dir *string) {
	if kind != "claude" || !hasDir(dir) || s.platform() != "darwin" {
		return
	}
	kc := s.d.Keychain
	if kc == nil {
		kc = MacKeychain
	}
	_ = kc.Remove(ClaudeKeychainService(util.NewObj("CLAUDE_CONFIG_DIR", *dir), *dir), ClaudeAccountName(s.env()))
}

// PrepareLogin = prepareLogin(id).
func (s *AccountService) PrepareLogin(id string) (err error) {
	defer catchJS(&err)
	var kind string
	var dir *string
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.findLocked(id)
		kind = kindOf(a)
		if d := dirOf(a); d != nil {
			ds := *d
			dir = &ds
		}
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	s.removeKeychainEntry(kind, dir)
	return nil
}

// OfficialLaunch = OfficialLaunch.
type OfficialLaunch struct {
	Dir      *string
	Env      *util.Obj
	Strip    []string
	Args     []string
	Sig      string
	Problems []HomeProblem
}

// OfficialLaunch = officialLaunch(kind, accountId).
func (s *AccountService) OfficialLaunch(kind string, accountID *string) (out OfficialLaunch, err error) {
	defer catchJS(&err)
	var dir *string
	var sigID string
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer func() {
			notify = s.takeNotifyLocked(false)
		}()
		id := ""
		if accountID != nil && *accountID != "" {
			for _, a := range s.storeLocked().accounts {
				if prop(a, "id") == *accountID {
					id = *accountID
					break
				}
			}
		}
		if id == "" {
			id = s.defaultIDLocked(kind)
		}
		if id == "" {
			panic(noAccountErr(kind))
		}
		a := s.findLocked(id)
		d := dirOf(a)
		if !hasDir(d) {
			panic(noAccountErr(kind))
		}
		ds := *d
		dir = &ds
		sigID = jsStr(prop(a, "id"))
	}()
	if notify {
		s.notifyChanged()
	}
	problems := s.ensureHome(kind, *dir)
	env := util.NewObj()
	he := HomeEnv(kind)
	env.Set(he, *dir)
	if kind == "claude" {
		env.Set("CLAUDE_CODE_DISABLE_AGENT_VIEW", "1")
	}
	strip := append([]string{}, OfficialStrip(kind)...)
	return OfficialLaunch{Dir: dir, Env: env, Strip: strip, Args: OfficialAccountArgs(kind, dir), Sig: "official:" + sigID, Problems: problems}, nil
}

// noAccountErr：没有官方账号时启动官方来源的标签（不再退回 CLI 自己的登录）
func noAccountErr(kind string) *AccountError {
	name := builtin.DisplayName(kind)
	if name == "" {
		name = kind
	}
	return accountErr("no-account", t("electron.common.no-official-account-yet", name))
}

// Resolve = resolve(kind, accountId).
func (s *AccountService) Resolve(kind string, accountID *string) (id string, err error) {
	defer catchJS(&err)
	var notify bool
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		id = s.resolveLocked(kind, accountID)
		notify = s.takeNotifyLocked(false)
	}()
	if notify {
		s.notifyChanged()
	}
	return id, nil
}

func (s *AccountService) resolveLocked(kind string, accountID *string) string {
	if accountID != nil && *accountID != "" {
		for _, a := range s.storeLocked().accounts {
			if prop(a, "id") == *accountID && prop(a, "kind") == kind {
				return *accountID
			}
		}
	}
	return s.defaultIDLocked(kind)
}

// BroadcastChanged = broadcastChanged.
func (s *AccountService) BroadcastChanged() {
	if s.d.Events != nil {
		s.d.Events.Publish("cliAccount.changed", nil)
	}
}

// Launch / NoteSession 适配编排层端口（ports.HarnessOfficialAccounts / AccountSessionNoter）。
type HarnessAdapter struct{ S *AccountService }

func (h HarnessAdapter) Launch(kind ports.AccountBackend, accountID *string) ports.AccountLaunch {
	l, err := h.S.OfficialLaunch(string(kind), accountID)
	if err != nil {
		panic(util.JSError{Name: "Error", Message: err.Error()})
	}
	return ports.AccountLaunch{Env: l.Env, Strip: l.Strip, Args: l.Args, Sig: l.Sig}
}

// HasAccount = ports.AccountPresence。
func (h HarnessAdapter) HasAccount(kind ports.AccountBackend) bool {
	return h.S.HasAccount(string(kind))
}

// HasSignedInAccount = ports.AccountSignInPresence。
func (h HarnessAdapter) HasSignedInAccount(kind ports.AccountBackend) bool {
	return h.S.HasSignedInAccount(string(kind))
}

func (h HarnessAdapter) NoteSession(kind ports.AccountBackend, sessionID string, accountID *string) {
	if err := h.S.NoteSession(string(kind), sessionID, accountID); err != nil {
		panic(util.JSError{Name: "Error", Message: err.Error()})
	}
}

// ParseAccountKind = parseAccountKind.
func ParseAccountKind(v any) (string, error) {
	if k, ok := v.(string); ok && isKind(k) {
		return k, nil
	}
	return "", jsThrow("Error", t("electron.common.unknown-coding-agent"))
}

func cliLogout(kind string, env *util.Obj) error {
	a := LogoutArgs(kind)
	if a == nil {
		return nil
	}
	bin := cli.ResolveCliBinAsync(kind)
	if bin == "" {
		return nil
	}
	cwd, err := usage.NodeMkdtemp(filepath.Join(os.TempDir(), "nomi-acct-logout-"))
	if err != nil {
		return jsThrow("Error", err.Error())
	}
	defer os.RemoveAll(cwd)
	_, err = usage.RunLimited(bin, a, usage.RunOptions{Cwd: cwd, Env: env, TimeoutMs: logoutTimeoutMs, MaxBytes: usage.StdoutLimit})
	return err
}

// PrecheckMessage = precheckMessage.
func PrecheckMessage(reason string) string {
	if reason == "gemini-encrypted-storage" {
		return t("electron.common.gemini-has-encrypted-credential-storage-turned-on-gemini")
	}
	return reason
}
