// cli_plugin_host.go：agent 插件宿主（CliPluginHost）：
// 加载插件、校验清单、算有效能力（清单 ∩ 版本开关 ∩ 握手）、启停、出错隔离，
// 并给界面一份注册表快照（cli.registryChanged）。
package cli

import (
	"errors"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodefs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// PluginStatus = 'loading' | 'ready' | 'invalid' | 'failed'
type PluginStatus = string

// NamedPlugin：Record<string, CliPlugin> 的一项（Go map 无序，按 Object.entries 顺序给出）。
type NamedPlugin struct {
	Key    string
	Plugin clisdk.CliPlugin
}

type HostLogger interface {
	Info(m string, d any)
	Warn(m string, d any)
}

type HostEvents interface {
	Publish(event string, payload any)
}

type CliPluginHostDeps struct {
	Logger HostLogger
	Root   string
	// Plugins nil = 全部内置插件
	Plugins  []NamedPlugin
	Home     *string
	Env      clisdk.Env // nil = process.env
	Platform string     // "" = process.platform
	// Version 同步读 CLI 版本；返回 nil = null
	Version func(id string) *string
	Extend  func(id string, impl *clisdk.CliMainImpl) *clisdk.CliMainImpl
	Events  HostEvents
	// OnVersionChange 第一次读到版本（from = null）不算
	OnVersionChange func(id, from, to string)
}

type hostLoaded struct {
	manifest  any // plugin.manifest（可能不是对象）
	builtin   bool
	status    PluginStatus
	errors    []string
	impl      *clisdk.CliMainImpl
	version   *string
	handshake *util.Obj
}

type CliPluginHost struct {
	d       CliPluginHostDeps
	mu      sync.Mutex
	keys    []string
	loaded  map[string]*hostLoaded
	started bool
	gen     uint64
}

var inRangeWsRe = regexp.MustCompile(`(?:` + util.JSWhitespace + `)+`)

var inRangePartRe = regexp.MustCompile(`^(>=|<=|>|<|=)?\s*v?(\d+\.\d+\.\d+)$`)

// InRange：版本是否满足范围（空格分隔的比较式，全部满足才算）。
func InRange(version, rng string) bool {
	v := ParseSemver(version)
	if v == nil {
		return false
	}
	cmp := func(a, b []float64) int {
		for i := 0; i < 3; i++ {
			if a[i] != b[i] {
				if a[i] > b[i] {
					return 1
				}
				return -1
			}
		}
		return 0
	}
	parts := []string{}
	for _, p := range inRangeWsRe.Split(util.JSTrim(rng), -1) {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		m := inRangePartRe.FindStringSubmatch(p)
		if m == nil {
			return false
		}
		b := ParseSemver(m[2])
		if b == nil {
			return false
		}
		c := cmp(v, b)
		ok := false
		switch m[1] {
		case ">=":
			ok = c >= 0
		case "<=":
			ok = c <= 0
		case ">":
			ok = c > 0
		case "<":
			ok = c < 0
		default:
			ok = c == 0
		}
		if !ok {
			return false
		}
	}
	return true
}

func NewCliPluginHost(d CliPluginHostDeps) *CliPluginHost {
	return &CliPluginHost{d: d, loaded: map[string]*hostLoaded{}}
}

func (h *CliPluginHost) setLocked(id string, l *hostLoaded) {
	if _, ok := h.loaded[id]; !ok {
		h.keys = append(h.keys, id)
	}
	h.loaded[id] = l
}

func (h *CliPluginHost) delLocked(id string) {
	if _, ok := h.loaded[id]; !ok {
		return
	}
	delete(h.loaded, id)
	for i, k := range h.keys {
		if k == id {
			h.keys = append(h.keys[:i:i], h.keys[i+1:]...)
			break
		}
	}
}

func (h *CliPluginHost) plugins() []NamedPlugin {
	if h.d.Plugins != nil {
		return h.d.Plugins
	}
	keys := make([]string, 0, len(builtin.Plugins))
	for k := range builtin.Plugins {
		keys = append(keys, k)
	}
	sort.Strings(keys) // 内置插件键序：claude, codex, dsh, gemini, grok
	out := []NamedPlugin{}
	for _, k := range keys {
		out = append(out, NamedPlugin{k, builtin.Plugins[k]})
	}
	return out
}

func (h *CliPluginHost) home() string {
	if h.d.Home != nil {
		return *h.d.Home
	}
	return usage.Homedir()
}

func (h *CliPluginHost) env() clisdk.Env {
	if h.d.Env != nil {
		return h.d.Env
	}
	out := clisdk.Env{}
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			out[kv[:i]] = kv[i+1:]
		}
	}
	return out
}

func manifestObj(m any) *util.Obj { o, _ := m.(*util.Obj); return o }

// Start 加载全部插件并同步探测初始版本。
func (h *CliPluginHost) Start() error {
	h.mu.Lock()
	if h.started {
		h.mu.Unlock()
		return nil
	}
	h.started = true
	gen := h.gen
	h.mu.Unlock()

	isBuiltin := h.d.Plugins == nil
	type stagedEntry struct {
		key   string
		entry *hostLoaded
	}
	staged := []stagedEntry{}
	seen := map[string]bool{}

	for _, np := range h.plugins() {
		key, plugin := np.Key, np.Plugin
		var mAny any
		if plugin.Manifest != nil {
			mAny = plugin.Manifest
		}
		errs := clisdk.ValidateManifest(mAny)
		id := key
		if m := plugin.Manifest; m != nil {
			if s, ok := m.Get("id").(string); ok {
				id = s
			}
		}
		dup := seen[id]
		if len(errs) > 0 || dup {
			why := errs
			if len(why) == 0 {
				why = []string{"duplicate plugin id " + id}
			}
			h.d.Logger.Warn("cli plugin rejected", util.NewObj("id", id, "errors", hostStrs(why)))
			k := id
			if dup {
				k = id + "#" + key
			}
			seen[k] = true
			staged = append(staged, stagedEntry{
				key:   k,
				entry: &hostLoaded{manifest: mAny, builtin: isBuiltin, status: "invalid", errors: why, handshake: util.NewObj()},
			})
			continue
		}
		seen[id] = true
		entry := &hostLoaded{manifest: mAny, builtin: isBuiltin, status: "loading", errors: []string{}, handshake: util.NewObj()}
		var impl *clisdk.CliMainImpl
		var err error
		if plugin.Main != nil {
			platform := h.d.Platform
			if platform == "" {
				platform = usage.Platform()
			}
			impl, err = callMain(plugin.Main, clisdk.CliMainHost{Logger: h.d.Logger, DataDir: filepath.Join(h.d.Root, id),
				Home: h.home(), Env: h.env(), Platform: platform})
		}
		if err == nil {
			if impl != nil && h.d.Extend != nil {
				impl = h.d.Extend(id, impl)
			}
			entry.impl = impl
			entry.status = "ready"
		} else {
			entry.status = "failed"
			entry.errors = []string{err.Error()}
			h.d.Logger.Warn("cli plugin failed to start", util.NewObj("id", id, "error", entry.errors[0]))
		}
		staged = append(staged, stagedEntry{key: id, entry: entry})
	}

	h.mu.Lock()
	if !h.started || h.gen != gen {
		h.mu.Unlock()
		return nil
	}
	for _, s := range staged {
		h.setLocked(s.key, s.entry)
	}
	h.mu.Unlock()

	h.dropLegacyExternals()
	h.changed()
	return h.RefreshVersions()
}

// callMain：工厂里的 panic（JS throw）同样隔离到这一个插件。
func callMain(f func(clisdk.CliMainHost) (*clisdk.CliMainImpl, error), host clisdk.CliMainHost) (impl *clisdk.CliMainImpl, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
			} else {
				err = errors.New(util.JSString(r))
			}
		}
	}()
	return f(host)
}

func hostStrs(s []string) []any {
	out := make([]any, len(s))
	for i, x := range s {
		out[i] = x
	}
	return out
}

// dropLegacyExternals：旧版本「外部 CLI」存下的清单（<root>/external）已不再支持，启动时删掉。
func (h *CliPluginHost) dropLegacyExternals() {
	if h.d.Root == "" {
		return
	}
	dir := filepath.Join(h.d.Root, "external")
	if _, err := os.Stat(dir); err != nil {
		return
	}
	if err := nodefs.RmForce(dir); err != nil {
		h.d.Logger.Warn("legacy external cli specs not removed", util.NewObj("dir", dir, "error", err.Error()))
		return
	}
	h.d.Logger.Info("legacy external cli specs removed", util.NewObj("dir", dir))
}

// jsErrString = String(e)：Error → "Error: msg"。
func jsErrString(r any) string {
	if e, ok := r.(error); ok {
		return "Error: " + e.Error()
	}
	return util.JSString(r)
}

// Stop 丢掉主进程实现。
func (h *CliPluginHost) Stop() {
	h.mu.Lock()
	h.gen++
	for _, l := range h.loaded {
		l.impl = nil
	}
	h.loaded = map[string]*hostLoaded{}
	h.keys = nil
	h.started = false
	h.mu.Unlock()
}

// RefreshVersions 重新读各 CLI 的版本；版本变了才广播。
func (h *CliPluginHost) RefreshVersions() error {
	if h.d.Version == nil {
		return nil
	}
	h.mu.Lock()
	var ids []string
	for _, id := range h.keys {
		if l := h.loaded[id]; l != nil && l.status != "invalid" {
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	if len(ids) == 0 {
		return nil
	}

	versions := make([]*string, len(ids))
	var wg sync.WaitGroup
	wg.Add(len(ids))
	for i, id := range ids {
		i, id := i, id
		go func() {
			defer wg.Done()
			versions[i] = h.d.Version(id)
		}()
	}
	wg.Wait()

	type versionHook struct {
		id, from, to string
	}
	var hooks []versionHook
	changed := false

	h.mu.Lock()
	for i, id := range ids {
		l := h.loaded[id]
		if l == nil || l.status == "invalid" {
			continue
		}
		v := versions[i]
		if !strPtrEq(v, l.version) {
			from := l.version
			l.version = v
			changed = true
			if from != nil && *from != "" && v != nil && *v != "" && h.d.OnVersionChange != nil {
				hooks = append(hooks, versionHook{id: id, from: *from, to: *v})
			}
		}
	}
	h.mu.Unlock()

	for _, hk := range hooks {
		func(hk versionHook) {
			defer func() {
				if r := recover(); r != nil {
					h.d.Logger.Warn("cli plugin version hook failed", util.NewObj("id", hk.id, "error", jsErrString(r)))
				}
			}()
			h.d.OnVersionChange(hk.id, hk.from, hk.to)
		}(hk)
	}
	if changed {
		h.changed()
	}
	return nil
}

func strPtrEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// SetHandshake：驱动握手报告的能力，只能关掉能力。
func (h *CliPluginHost) SetHandshake(id string, caps *util.Obj) {
	h.mu.Lock()
	l := h.loaded[id]
	if l == nil {
		h.mu.Unlock()
		return
	}
	n := util.NewObj()
	n.Assign(l.handshake)
	if caps != nil {
		n.Assign(caps)
	}
	l.handshake = n
	h.mu.Unlock()
	h.changed()
}

// Impl：已就绪插件的主进程实现（nil = undefined）。
func (h *CliPluginHost) Impl(id string) *clisdk.CliMainImpl {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l := h.loaded[id]; l != nil && l.status == "ready" {
		return l.impl
	}
	return nil
}

// Manifest：ok=false = undefined（未加载）；已加载但清单为 null 时 (nil, true)。
func (h *CliPluginHost) Manifest(id string) (any, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l := h.loaded[id]; l != nil {
		return l.manifest, true
	}
	return nil, false
}

func (h *CliPluginHost) capabilitiesLocked(id string) *util.Obj {
	l := h.loaded[id]
	if l == nil || l.status == "invalid" {
		return nil
	}
	m := manifestObj(l.manifest)
	if m == nil {
		m = util.NewObj()
	}
	return clisdk.EffectiveCapabilities(m, l.version, InRange, l.handshake)
}

// Capabilities（nil = undefined）。
func (h *CliPluginHost) Capabilities(id string) *util.Obj {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.capabilitiesLocked(id)
}

func (h *CliPluginHost) snapshotLocked() *util.Obj {
	plugins := []any{}
	for _, id := range h.keys {
		l := h.loaded[id]
		m := manifestObj(l.manifest)
		get := func(k string) any {
			if m == nil {
				return nil
			}
			return m.Get(k)
		}
		dn, ok := get("displayName").(string)
		if !ok {
			dn = id
		}
		icon, _ := get("icon").(string)
		var ver any
		if l.version != nil {
			ver = *l.version
		}
		caps := h.capabilitiesLocked(id)
		if caps == nil {
			caps = util.NewObj()
		}
		e := util.NewObj("id", id, "displayName", dn, "icon", icon, "builtin", l.builtin, "status", l.status,
			"errors", hostStrs(l.errors), "version", ver)
		for _, k := range []string{"transport", "ingress", "modelSwitch"} {
			if m != nil && m.Has(k) {
				e.Set(k, m.Get(k))
			}
		}
		e.Set("capabilities", caps)
		plugins = append(plugins, e)
	}
	return util.NewObj("plugins", plugins)
}

func (h *CliPluginHost) Snapshot() *util.Obj {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snapshotLocked()
}

func (h *CliPluginHost) changed() {
	if h.d.Events != nil {
		snap := h.Snapshot()
		h.d.Events.Publish("cli.registryChanged", snap)
	}
}
