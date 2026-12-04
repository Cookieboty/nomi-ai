package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type fakeStdin struct {
	mu      sync.Mutex
	onWrite func(chunk string)
	onEnd   func()
	closed  bool
}

func (s *fakeStdin) Writable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed
}

func (s *fakeStdin) Write(chunk string) bool {
	s.mu.Lock()
	closed := s.closed
	cb := s.onWrite
	s.mu.Unlock()
	if closed {
		return false
	}
	if cb != nil {
		go cb(chunk)
	}
	return true
}

func (s *fakeStdin) End() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cb := s.onEnd
	s.mu.Unlock()
	if cb != nil {
		go cb()
	}
}

type fakeChild struct {
	mu         sync.Mutex
	killed     bool
	exitCode   *int
	stdin      *fakeStdin
	stdoutCb   []func(string)
	stderrCb   []func(string)
	closeCb    []func(*int, string)
	errorCb    []func(error)
	started    bool
	onStart    func(*fakeChild)
	closeFired bool
	errFired   bool
	errVal     error
}

func newFakeChild(onWrite func(*fakeChild, string), onEnd func(*fakeChild), onStart func(*fakeChild)) *fakeChild {
	c := &fakeChild{onStart: onStart}
	c.stdin = &fakeStdin{
		onWrite: func(chunk string) {
			if onWrite != nil {
				onWrite(c, chunk)
			}
		},
		onEnd: func() {
			if onEnd != nil {
				onEnd(c)
			}
		},
	}
	if onStart != nil {
		go onStart(c)
	}
	return c
}

func (c *fakeChild) PID() int                { return 12345 }
func (c *fakeChild) ExitCode() *int          { c.mu.Lock(); defer c.mu.Unlock(); return c.exitCode }
func (c *fakeChild) Killed() bool            { c.mu.Lock(); defer c.mu.Unlock(); return c.killed }
func (c *fakeChild) Stdin() clisdk.StdinLike { return c.stdin }
func (c *fakeChild) OnStdout(f func(string)) {
	c.mu.Lock()
	c.stdoutCb = append(c.stdoutCb, f)
	c.mu.Unlock()
}
func (c *fakeChild) OnStderr(f func(string)) {
	c.mu.Lock()
	c.stderrCb = append(c.stderrCb, f)
	c.mu.Unlock()
}
func (c *fakeChild) OnClose(f func(*int, string)) {
	c.mu.Lock()
	// 与真实 nodeproc.Child 一致：关闭已经发生时给晚到的监听器补发，避免
	// Stdin.End 触发的 onEnd 跑在 OnClose 注册之前时把事件丢掉。
	if c.closeFired {
		var code *int
		if c.exitCode != nil {
			v := *c.exitCode
			code = &v
		}
		c.mu.Unlock()
		go f(code, "")
		return
	}
	c.closeCb = append(c.closeCb, f)
	c.mu.Unlock()
}
func (c *fakeChild) OnError(f func(error)) {
	c.mu.Lock()
	if c.errFired && c.errVal != nil {
		err := c.errVal
		c.mu.Unlock()
		go f(err)
		return
	}
	c.errorCb = append(c.errorCb, f)
	c.mu.Unlock()
}
func (c *fakeChild) Kill(string) bool {
	c.mu.Lock()
	if c.killed {
		c.mu.Unlock()
		return false
	}
	c.killed = true
	c.mu.Unlock()
	return true
}

func (c *fakeChild) emitStdout(s string) {
	c.mu.Lock()
	cbs := append([]func(string){}, c.stdoutCb...)
	c.mu.Unlock()
	for _, f := range cbs {
		f(s)
	}
}

func (c *fakeChild) emitStderr(s string) {
	c.mu.Lock()
	cbs := append([]func(string){}, c.stderrCb...)
	c.mu.Unlock()
	for _, f := range cbs {
		f(s)
	}
}

func (c *fakeChild) emitClose(code int) {
	c.mu.Lock()
	c.exitCode = &code
	c.closeFired = true
	cbs := append([]func(*int, string){}, c.closeCb...)
	c.mu.Unlock()
	for _, f := range cbs {
		f(&code, "")
	}
}

func TestDiscoverGrokPrefersCLIAndMergesLocalCache(t *testing.T) {
	tmp := t.TempDir()
	modelsCache := filepath.Join(tmp, "models_cache.json")
	settingsCache := filepath.Join(tmp, "settings_cache.json")
	if err := os.WriteFile(modelsCache, []byte(`{
		"models": [
			{"id":"grok-4.6","name":"Grok 4.6 Rich","description":"Cached desc","reasoningEfforts":[{"id":"low","value":"low"},{"id":"high","value":"high","default":true}]},
			{"id":"grok-cached-only","name":"Cached Only"}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsCache, []byte(`{"payload":{"default_model":"grok-4.6"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var spawned [][]string
	cat, err := DiscoverModels("grok", ModelDiscoveryDeps{
		GrokModelsCachePath:   modelsCache,
		GrokSettingsCachePath: settingsCache,
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			spawned = append(spawned, append([]string{backend}, args...))
			return newFakeChild(nil, func(c *fakeChild) {
				c.emitStdout("Default model: grok-4.6\n\nAvailable models:\n  * grok-4.6 (default)\n  - grok-4.5\n")
				c.emitClose(0)
			}, nil)
		},
	})
	if err != nil {
		t.Fatalf("DiscoverModels(grok) error = %v", err)
	}
	if len(spawned) != 1 || !slices.Equal(spawned[0], []string{"grok", "models"}) {
		t.Fatalf("unexpected spawns: %#v", spawned)
	}
	models, _ := cat.Get("models").([]any)
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2 (%s)", len(models), util.Stringify(cat))
	}
	m0 := models[0].(*util.Obj)
	if m0.Get("id") != "grok-4.6" || m0.Get("label") != "Grok 4.6 Rich" || m0.Get("description") != "Cached desc" || m0.Get("defaultEffort") != "high" {
		t.Fatalf("expected merged rich cache metadata on grok-4.6, got %s", util.Stringify(m0))
	}
	m1 := models[1].(*util.Obj)
	if m1.Get("id") != "grok-4.5" {
		t.Fatalf("second model = %s, want grok-4.5", util.Stringify(m1))
	}
	dm, _ := cat.Get("defaultModel").(*util.Obj)
	if dm == nil || dm.Get("id") != "grok-4.6" || dm.Get("label") != "Grok 4.6 Rich" {
		t.Fatalf("defaultModel = %s", util.Stringify(dm))
	}
}

func TestDiscoverGrokFallbacksToACPAndThenCache(t *testing.T) {
	tmp := t.TempDir()
	modelsCache := filepath.Join(tmp, "models_cache.json")
	if err := os.WriteFile(modelsCache, []byte(`{"models":[{"id":"grok-cache","name":"Grok Cache"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. CLI fails -> fallback to ACP
	var calls1 [][]string
	cat, err := DiscoverModels("grok", ModelDiscoveryDeps{
		GrokModelsCachePath: modelsCache,
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			calls1 = append(calls1, append([]string{}, args...))
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) {
					c.emitStderr("unrecognized subcommand models")
					c.emitClose(2)
				}, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					switch m.Get("method") {
					case "initialize":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj("protocolVersion", 1))) + "\n")
					case "session/new":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"sessionId", "s1",
							"models", util.NewObj("currentModelId", "grok-acp", "availableModels", []any{
								util.NewObj("modelId", "grok-acp", "name", "Grok ACP"),
							}),
						))) + "\n")
					case "session/close":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj())) + "\n")
					}
				}
			}, nil, nil)
		},
	})
	if err != nil {
		t.Fatalf("fallback to ACP failed: %v", err)
	}
	if len(calls1) != 2 || calls1[0][0] != "models" || calls1[1][0] != "agent" {
		t.Fatalf("unexpected call sequence: %#v", calls1)
	}
	models, _ := cat.Get("models").([]any)
	if len(models) != 2 {
		t.Fatalf("expected ACP + cache merged (2 models), got %s", util.Stringify(cat))
	}

	// 2. Both CLI and ACP fail -> fallback to local cache
	cat2, err := DiscoverModels("grok", ModelDiscoveryDeps{
		GrokModelsCachePath: modelsCache,
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) {
					c.emitStdout("You are not authenticated.\n\nAvailable models:\n  * grok-placeholder (default)\n")
					c.emitClose(0)
				}, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				c.emitStderr("auth required")
				c.emitClose(1)
			}, nil, nil)
		},
	})
	if err != nil {
		t.Fatalf("cache fallback failed: %v", err)
	}
	models2, _ := cat2.Get("models").([]any)
	if len(models2) != 1 || models2[0].(*util.Obj).Get("id") != "grok-cache" {
		t.Fatalf("expected grok-cache fallback, got %s", util.Stringify(cat2))
	}
}

func TestDiscoverClaudeUsesFastFlagsAndFallbacksToBaseArgs(t *testing.T) {
	var spawns [][]string
	cat, err := DiscoverModels("claude", ModelDiscoveryDeps{
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			spawns = append(spawns, append([]string{}, args...))
			return newFakeChild(func(c *fakeChild, chunk string) {
				if slices.Contains(args, "--strict-mcp-config") {
					c.emitStderr("error: unknown option '--strict-mcp-config'")
					c.emitClose(1)
					return
				}
				v, _ := util.ParseString(strings.TrimSpace(chunk))
				req, _ := v.(*util.Obj)
				if req == nil {
					return
				}
				reqID := req.Get("request_id")
				c.emitStdout(util.Stringify(util.NewObj(
					"type", "control_response",
					"response", util.NewObj(
						"subtype", "success",
						"request_id", reqID,
						"response", util.NewObj(
							"models", []any{
								util.NewObj("value", "sonnet", "displayName", "Sonnet", "supportsEffort", true, "supportedEffortLevels", []any{"low", "high"}),
							},
						),
					),
				)) + "\n")
			}, nil, nil)
		},
	})
	if err != nil {
		t.Fatalf("DiscoverModels(claude) failed: %v", err)
	}
	if len(spawns) != 2 {
		t.Fatalf("expected fast args then base args fallback (2 spawns), got %d: %#v", len(spawns), spawns)
	}
	if !slices.Contains(spawns[0], "--strict-mcp-config") || slices.Contains(spawns[0], "--bare") || slices.Contains(spawns[0], "--setting-sources") {
		t.Fatalf("unexpected fast args: %#v", spawns[0])
	}
	if slices.Contains(spawns[1], "--strict-mcp-config") {
		t.Fatalf("expected base fallback args, got %#v", spawns[1])
	}
	models, _ := cat.Get("models").([]any)
	if len(models) != 1 || models[0].(*util.Obj).Get("id") != "sonnet" {
		t.Fatalf("unexpected claude catalog: %s", util.Stringify(cat))
	}
}

func TestDiscoverCodexFallbacksToLocalModelsCache(t *testing.T) {
	tmp := t.TempDir()
	cfg := filepath.Join(tmp, "config.toml")
	cache := filepath.Join(tmp, "models_cache.json")
	if err := os.WriteFile(cfg, []byte("model = \"gpt-5.5\"\nmodel_reasoning_effort = \"high\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, []byte(`{"models":[{"slug":"gpt-5.5","display_name":"GPT-5.5","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}],"visibility":"list"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := DiscoverModels("codex", ModelDiscoveryDeps{
		CodexConfigPath:      cfg,
		CodexModelsCachePath: cache,
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			return newFakeChild(nil, func(c *fakeChild) {
				c.emitStderr("codex debug models failed")
				c.emitClose(1)
			}, nil)
		},
	})
	if err != nil {
		t.Fatalf("expected codex cache fallback, got error: %v", err)
	}
	dm, _ := cat.Get("defaultModel").(*util.Obj)
	if dm == nil || dm.Get("id") != "gpt-5.5" || dm.Get("defaultEffort") != "high" {
		t.Fatalf("unexpected codex fallback defaultModel: %s", util.Stringify(cat))
	}
}

func TestDiscoverModelsViaAcpCloseTimeoutIsShort(t *testing.T) {
	t0 := time.Now()
	timeoutMs := 5_000
	cat, err := DiscoverModels("grok", ModelDiscoveryDeps{
		TimeoutMs: &timeoutMs,
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) { c.emitClose(1) }, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					switch m.Get("method") {
					case "initialize":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj("protocolVersion", 1))) + "\n")
					case "session/new":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"sessionId", "s-slow-close",
							"models", util.NewObj("availableModels", []any{util.NewObj("modelId", "grok-fast", "name", "Grok Fast")}),
						))) + "\n")
					case "session/close":
						// Intentionally ignore session/close to test short close timeout.
					}
				}
			}, nil, nil)
		},
	})
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("DiscoverModels error: %v", err)
	}
	if models, _ := cat.Get("models").([]any); len(models) != 1 {
		t.Fatalf("unexpected models: %s", util.Stringify(cat))
	}
	if elapsed >= 1500*time.Millisecond {
		t.Fatalf("expected session/close timeout around 300ms, took %v", elapsed)
	}
}

func TestDiscoverGrokAcpAuthenticatesSilentlyAndHandlesInteractiveOnly(t *testing.T) {
	// 1. `grok models` fails -> ACP requires `authenticate({"methodId":"cached_token"})` before `session/new`
	var rpcMethods []string
	cat, err := DiscoverModels("grok", ModelDiscoveryDeps{
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) { c.emitClose(1) }, nil)
			}
			authed := false
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					method, _ := m.Get("method").(string)
					rpcMethods = append(rpcMethods, method)
					switch method {
					case "initialize":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"protocolVersion", 1,
							"authMethods", []any{util.NewObj("id", "cached_token"), util.NewObj("id", "grok.com")},
							"_meta", util.NewObj("defaultAuthMethodId", "cached_token"),
						))) + "\n")
					case "authenticate":
						p, _ := m.Get("params").(*util.Obj)
						if p == nil || p.Get("methodId") != "cached_token" {
							c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "error", util.NewObj("code", -32000, "message", "missing methodId"))) + "\n")
							continue
						}
						authed = true
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj())) + "\n")
					case "session/new":
						if !authed {
							c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "error", util.NewObj("code", -32000, "message", "Authentication required: no auth method id provided"))) + "\n")
							continue
						}
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"sessionId", "s-grok-auth",
							"models", util.NewObj(
								"currentModelId", "grok-4.7-build-fast",
								"availableModels", []any{
									util.NewObj("modelId", "grok-4.7-build-fast", "name", "Grok 4.7 Build Fast"),
									util.NewObj("modelId", "grok-4.6", "name", "Grok 4.6"),
									util.NewObj("modelId", "grok-4.5", "name", "Grok 4.5"),
								},
							),
						))) + "\n")
					case "session/close":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj())) + "\n")
					}
				}
			}, nil, nil)
		},
	})
	if err != nil {
		t.Fatalf("DiscoverModels(grok) with ACP authenticate failed: %v", err)
	}
	models, _ := cat.Get("models").([]any)
	if len(models) != 3 {
		t.Fatalf("len(models) = %d, want 3 (%s)", len(models), util.Stringify(cat))
	}
	if !slices.Equal(rpcMethods[:3], []string{"initialize", "authenticate", "session/new"}) {
		t.Fatalf("unexpected RPC sequence: %v", rpcMethods)
	}

	// 2. When only interactive auth (`grok.com`) is advertised, fail cleanly without calling session/new
	var sawSessionNew bool
	_, err2 := DiscoverModels("grok", ModelDiscoveryDeps{
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) { c.emitClose(1) }, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					switch m.Get("method") {
					case "initialize":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"protocolVersion", 1,
							"authMethods", []any{util.NewObj("id", "cached_token"), util.NewObj("id", "grok.com")},
							"_meta", util.NewObj("defaultAuthMethodId", "grok.com"),
						))) + "\n")
					case "session/new":
						sawSessionNew = true
					}
				}
			}, nil, nil)
		},
	})
	if err2 == nil || !strings.Contains(err2.Error(), "not authenticated") {
		t.Fatalf("expected unauthenticated error, got: %v", err2)
	}
	if sawSessionNew {
		t.Fatal("must not send session/new when initialize reports interactive-only auth")
	}

	// 3. Grok 1.0.97 returns `_meta.modelState` in `initialize`: authenticate silently and return without `session/new`
	var sawSessionNewFast bool
	var rpcSeq []string
	cat3, err3 := DiscoverModels("grok", ModelDiscoveryDeps{
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) { c.emitClose(1) }, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					method, _ := m.Get("method").(string)
					rpcSeq = append(rpcSeq, method)
					switch method {
					case "initialize":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"protocolVersion", 1,
							"authMethods", []any{util.NewObj("id", "cached_token"), util.NewObj("id", "grok.com")},
							"_meta", util.NewObj(
								"defaultAuthMethodId", "cached_token",
								"modelState", util.NewObj(
									"currentModelId", "grok-4.7",
									"availableModels", []any{
										util.NewObj("modelId", "grok-4.7", "name", "Grok 4.7"),
										util.NewObj("modelId", "grok-4.7-build-fast", "name", "Grok 4.7 Build Fast"),
										util.NewObj("modelId", "grok-4.6", "name", "Grok 4.6"),
										util.NewObj("modelId", "grok-4.5", "name", "Grok 4.5"),
									},
								),
							),
						))) + "\n")
					case "authenticate":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj())) + "\n")
					case "session/new":
						sawSessionNewFast = true
					}
				}
			}, nil, nil)
		},
	})
	if err3 != nil {
		t.Fatalf("DiscoverModels(grok) with init modelState failed: %v", err3)
	}
	if sawSessionNewFast {
		t.Fatal("must not send session/new when initialize._meta.modelState already provides models")
	}
	if !slices.Equal(rpcSeq, []string{"initialize", "authenticate"}) {
		t.Fatalf("unexpected RPC sequence: %v, want [initialize authenticate]", rpcSeq)
	}
	if models3, _ := cat3.Get("models").([]any); len(models3) != 4 {
		t.Fatalf("len(models) = %d, want 4 (%s)", len(models3), util.Stringify(cat3))
	}

	// 4. Interactive-only auth must still fail even when initialize._meta.modelState contains models
	_, err4 := DiscoverModels("grok", ModelDiscoveryDeps{
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) { c.emitClose(1) }, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					if m.Get("method") == "initialize" {
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"protocolVersion", 1,
							"authMethods", []any{util.NewObj("id", "grok.com")},
							"_meta", util.NewObj(
								"defaultAuthMethodId", nil,
								"modelState", util.NewObj(
									"currentModelId", "grok-4.6",
									"availableModels", []any{
										util.NewObj("modelId", "grok-4.6", "name", "Grok 4.6"),
									},
								),
							),
						))) + "\n")
					}
				}
			}, nil, nil)
		},
	})
	if err4 == nil || !strings.Contains(err4.Error(), "not authenticated") {
		t.Fatalf("expected unauthenticated error even with init modelState, got: %v", err4)
	}
}

func TestDiscoverModelsAntigravityAcpUpdatesLocalAuthCache(t *testing.T) {
	ClearLocalAuthCache("")
	t.Cleanup(func() { ClearLocalAuthCache("") })

	var sawAuthenticate bool
	cat, err := DiscoverModels("antigravity", ModelDiscoveryDeps{
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) { c.emitClose(1) }, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					switch m.Get("method") {
					case "initialize":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"protocolVersion", 1,
							"authMethods", []any{
								util.NewObj("id", "oauth-personal", "name", "Log in with Google"),
								util.NewObj("id", "oauth-business", "name", "Log in with Gemini Enterprise"),
								util.NewObj("id", "gemini-api-key", "name", "Gemini API key"),
								util.NewObj("id", "agent-platform", "name", "Gemini Enterprise Agent Platform"),
							},
						))) + "\n")
					case "authenticate":
						sawAuthenticate = true
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "error", util.NewObj("code", -32601, "message", "Method not found"))) + "\n")
					case "session/new":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"sessionId", "agy-1",
							"models", util.NewObj(
								"currentModelId", "gemini-3-pro-high",
								"availableModels", []any{
									util.NewObj("modelId", "gemini-3-pro-high", "name", "Gemini 3 Pro (High)"),
								},
							),
						))) + "\n")
					case "session/close":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj())) + "\n")
					}
				}
			}, nil, nil)
		},
	})
	if err != nil {
		t.Fatalf("DiscoverModels(antigravity) failed: %v", err)
	}
	if sawAuthenticate {
		t.Fatal("must not call authenticate for antigravity static authMethods")
	}
	if models, _ := cat.Get("models").([]any); len(models) != 1 {
		t.Fatalf("len(models) = %d, want 1", len(models))
	}
	if cached, ok := CachedLocalAuth("antigravity"); !ok || !cached {
		t.Fatalf("CachedLocalAuth after antigravity ACP discovery = (%v, %v), want (true, true)", cached, ok)
	}

	_, errUnauth := DiscoverModels("antigravity", ModelDiscoveryDeps{
		Spawn: func(backend string, args []string) clisdk.ChildLike {
			if len(args) == 1 && args[0] == "models" {
				return newFakeChild(nil, func(c *fakeChild) { c.emitClose(1) }, nil)
			}
			return newFakeChild(func(c *fakeChild, chunk string) {
				for _, line := range strings.Split(strings.TrimSpace(chunk), "\n") {
					v, _ := util.ParseString(line)
					m, _ := v.(*util.Obj)
					if m == nil {
						continue
					}
					id := m.Get("id")
					switch m.Get("method") {
					case "initialize":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "result", util.NewObj(
							"protocolVersion", 1,
							"authMethods", []any{
								util.NewObj("id", "oauth-personal", "name", "Log in with Google"),
							},
						))) + "\n")
					case "session/new":
						c.emitStdout(util.Stringify(util.NewObj("jsonrpc", "2.0", "id", id, "error", util.NewObj("code", -32000, "message", "Authentication required"))) + "\n")
					}
				}
			}, nil, nil)
		},
	})
	if errUnauth == nil {
		t.Fatal("expected unauthenticated error when session/new fails with -32000")
	}
	if cached, ok := CachedLocalAuth("antigravity"); !ok || cached {
		t.Fatalf("CachedLocalAuth after -32000 = (%v, %v), want (false, true)", cached, ok)
	}
}
