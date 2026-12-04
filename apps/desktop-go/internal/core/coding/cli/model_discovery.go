package cli

// model_discovery.go：从各 CLI 自己读取模型目录（纯 Go 原生并发安全）。

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	antigravityp "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/antigravity"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	claudep "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/claude"
	codexp "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/codex"
	grokp "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/grok"
	sh "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/shared"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodepath"
)

// ModelDiscoveryTimeoutMs = MODEL_DISCOVERY_TIMEOUT_MS。
const ModelDiscoveryTimeoutMs = 30_000

// ClaudeDefaults = ModelDiscoveryDeps.claudeDefaults（nil 字段 = undefined）。
type ClaudeDefaults struct {
	EffortEnv    *string
	SettingsPath *string
}

// ModelDiscoveryDeps：模型发现的依赖。Spawn 返回 nil = 找不到 CLI。
type ModelDiscoveryDeps struct {
	Spawn                   func(backend string, args []string) clisdk.ChildLike
	ClaudeDefaults          *ClaudeDefaults
	CodexConfigPath         string
	CodexModelsCachePath    string
	GrokModelsCachePath     string // "" = undefined
	GrokSettingsCachePath   string // "" = undefined
	AntigravitySettingsPath string // "" = undefined
	TimeoutMs               *int
}

// DiscoverModels：同步读取 backend 的模型目录。
func DiscoverModels(backend string, deps ModelDiscoveryDeps) (*util.Obj, error) {
	timeoutMs := ModelDiscoveryTimeoutMs
	if deps.TimeoutMs != nil {
		timeoutMs = *deps.TimeoutMs
	}
	switch backend {
	case "claude":
		return discoverClaude(deps, timeoutMs)
	case "codex":
		return discoverCodex(deps, timeoutMs)
	case "grok":
		return discoverGrok(deps, timeoutMs)
	case "antigravity":
		return discoverAntigravity(deps, timeoutMs)
	}
	return nil, fmt.Errorf("no model discovery for %s", backend)
}

func mdSpawn(deps ModelDiscoveryDeps, backend string, args []string) (clisdk.ChildLike, error) {
	child := deps.Spawn(backend, args)
	if child == nil {
		return nil, fmt.Errorf("%s CLI not found", backend)
	}
	return child, nil
}

func mdStderrTail(child clisdk.ChildLike) func() string {
	var mu sync.Mutex
	tail := ""
	child.OnStderr(func(c string) {
		mu.Lock()
		tail = clisdk.SliceFrom(tail+c, -600)
		mu.Unlock()
	})
	return func() string {
		mu.Lock()
		t := tail
		mu.Unlock()
		lines := strings.Split(util.JSTrim(t), "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		return util.JSTrim(strings.Join(lines, " "))
	}
}

func withTimeout(child clisdk.ChildLike, timeoutMs int, run func(done func(*util.Obj), fail func(error))) (*util.Obj, error) {
	var mu sync.Mutex
	settled := false
	doneCh := make(chan struct{})
	var res *util.Obj
	var resErr error
	var timer *time.Timer

	finish := func(v *util.Obj, err error) {
		mu.Lock()
		if settled {
			mu.Unlock()
			return
		}
		settled = true
		res = v
		resErr = err
		t := timer
		timer = nil
		close(doneCh)
		mu.Unlock()
		if t != nil {
			t.Stop()
		}
		func() {
			defer func() { _ = recover() }()
			child.Kill("")
		}()
	}

	mu.Lock()
	if !settled {
		timer = time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() {
			finish(nil, fmt.Errorf("timed out after %dms", timeoutMs))
		})
	}
	mu.Unlock()

	child.OnError(func(e error) { finish(nil, e) })
	run(func(v *util.Obj) { finish(v, nil) }, func(e error) { finish(nil, e) })
	<-doneCh
	return res, resErr
}

func exitStr(code *int) string {
	if code == nil {
		return "null"
	}
	return fmt.Sprint(*code)
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

var (
	claudeBaseModelArgs = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	claudeFastModelArgs = []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence", "--no-chrome", "--tools", "",
	}
)

func discoverClaudeWithArgs(deps ModelDiscoveryDeps, args []string, timeoutMs int) (*util.Obj, error) {
	child, err := mdSpawn(deps, "claude", args)
	if err != nil {
		return nil, err
	}
	stderr := mdStderrTail(child)
	const requestId = "nomi-models"
	return withTimeout(child, timeoutMs, func(done func(*util.Obj), fail func(error)) {
		var bufMu sync.Mutex
		buf := ""
		child.OnStdout(func(c string) {
			bufMu.Lock()
			buf += c
			lines := strings.Split(buf, "\n")
			buf = lines[len(lines)-1]
			bufMu.Unlock()
			for _, line := range lines[:len(lines)-1] {
				v, err := util.ParseString(line)
				if err != nil {
					continue
				}
				j := sh.AsObj(v)
				if j.Get("type") != "control_response" {
					continue
				}
				r := sh.AsObj(j.Get("response"))
				if r.Get("request_id") != requestId {
					continue
				}
				if r.Get("subtype") == "error" {
					msg := "initialize failed"
					if e := r.Get("error"); !sh.IsUndef(e) {
						msg = util.JSString(e)
					}
					fail(errors.New(msg))
					return
				}
				var eff any
				if s, ok := ClaudeConfiguredEffort(deps); ok {
					eff = s
				}
				done(claudep.ParseModels(r.Get("response"), eff))
				return
			}
		})
		child.OnClose(func(code *int, _ string) {
			fail(errors.New(orStr(stderr(), "claude exited ("+exitStr(code)+")")))
		})
		child.Stdin().Write(util.Stringify(util.NewObj("type", "control_request", "request_id", requestId, "request", util.NewObj("subtype", "initialize"))) + "\n")
	})
}

func discoverClaude(deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	cat, err := discoverClaudeWithArgs(deps, claudeFastModelArgs, timeoutMs)
	if err == nil {
		return cat, nil
	}
	msg := err.Error()
	if strings.Contains(msg, "CLI not found") || strings.Contains(msg, "timed out") {
		return nil, err
	}
	return discoverClaudeWithArgs(deps, claudeBaseModelArgs, timeoutMs)
}

// ClaudeConfiguredEffort：Claude Code 配置里的推理强度（ok=false = null）。
func ClaudeConfiguredEffort(deps ModelDiscoveryDeps) (string, bool) {
	cd := deps.ClaudeDefaults
	if cd != nil && cd.EffortEnv != nil {
		if s := util.JSTrim(*cd.EffortEnv); s != "" && s != "auto" {
			return s, true
		}
	}
	if cd == nil || cd.SettingsPath == nil || *cd.SettingsPath == "" {
		return "", false
	}
	b, err := os.ReadFile(*cd.SettingsPath)
	if err != nil {
		return "", false
	}
	return claudep.ReadEffortSetting(string(b))
}

func readCodexConfigDefaults(configPath string) (model, effort any) {
	if configPath == "" {
		return nil, nil
	}
	b, err := os.ReadFile(configPath)
	if err != nil {
		return nil, nil
	}
	m, e := codexp.ReadConfigDefaults(string(b))
	if m != "" {
		model = m
	}
	if e != "" {
		effort = e
	}
	return model, effort
}

func readCodexCache(deps ModelDiscoveryDeps) *util.Obj {
	if deps.CodexModelsCachePath == "" {
		return nil
	}
	raw, ok := mdReadJSON(deps.CodexModelsCachePath)
	if !ok {
		return nil
	}
	model, effort := readCodexConfigDefaults(deps.CodexConfigPath)
	cat := codexp.ParseModels(raw, model, effort)
	if cat == nil {
		return nil
	}
	if models, _ := cat.Get("models").([]any); len(models) == 0 {
		return nil
	}
	return cat
}

func discoverCodexCLI(deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	child, err := mdSpawn(deps, "codex", []string{"debug", "models"})
	if err != nil {
		return nil, err
	}
	stderr := mdStderrTail(child)
	return withTimeout(child, timeoutMs, func(done func(*util.Obj), fail func(error)) {
		var outMu sync.Mutex
		out := ""
		child.OnStdout(func(c string) {
			outMu.Lock()
			out += c
			outMu.Unlock()
		})
		child.OnClose(func(code *int, _ string) {
			if code == nil || *code != 0 {
				fail(errors.New(orStr(stderr(), "codex exited ("+exitStr(code)+")")))
				return
			}
			outMu.Lock()
			raw := out
			outMu.Unlock()
			json, err := util.ParseString(raw)
			if err != nil {
				fail(errors.New("codex debug models: invalid JSON"))
				return
			}
			model, effort := readCodexConfigDefaults(deps.CodexConfigPath)
			done(codexp.ParseModels(json, model, effort))
		})
		child.Stdin().End()
	})
}

func discoverCodex(deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	cat, err := discoverCodexCLI(deps, timeoutMs)
	if err == nil {
		return cat, nil
	}
	if !strings.Contains(err.Error(), "CLI not found") {
		if cached := readCodexCache(deps); cached != nil {
			return cached, nil
		}
	}
	return nil, err
}

func discoverModelsViaAcp(backend string, deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	args := builtin.AcpArgs(backend)
	if len(args) == 0 {
		args = []string{"acp"}
	}
	child, err := mdSpawn(deps, backend, args)
	if err != nil {
		return nil, err
	}
	stderr := mdStderrTail(child)
	return withTimeout(child, timeoutMs, func(done func(*util.Obj), fail func(error)) {
		conn := rpc.NewConnection(child, rpc.Handlers{
			OnNotification: func(string, rpc.Json) {},
			OnRequest: func(string, rpc.Json) *util.Future[any] {
				return util.RejectedFuture[any](errors.New("not supported"))
			},
		}, rpc.ConnectionOptions{TimeoutMessage: AcpTimeoutMessageFor(backend)})
		opts := rpc.RequestOptions{TimeoutMs: &timeoutMs}
		go func() {
			res, err := func() (*util.Obj, error) {
				initV, err := conn.Request("initialize", AcpInitializeParams(backend), opts).Wait()
				if err != nil {
					return nil, err
				}
				if drivers.IsInteractiveOnlyAcpAuth(initV) {
					return nil, fmt.Errorf("%s CLI is not authenticated", backend)
				}
				if err := drivers.AuthenticateSilent(conn, initV, opts); err != nil {
					return nil, err
				}
				if backend == "grok" {
					if cat := grokp.ParseInitModels(initV); cat != nil {
						if models, _ := cat.Get("models").([]any); len(models) > 0 {
							return cat, nil
						}
					}
				}
				sv, err := conn.Request("session/new", util.NewObj("cwd", nodepath.Tmpdir(), "mcpServers", []any{}), opts).Wait()
				if err != nil {
					return nil, err
				}
				if LocalAuthSupported(backend) {
					SetLocalAuthCache(backend, true)
				}
				session := sh.AsObj(sv)
				catalog := ParseAcpSessionCatalog(backend, session)
				if sid, ok := session.Get("sessionId").(string); ok && sid != "" {
					t := 300
					_, _ = conn.Request("session/close", util.NewObj("sessionId", sid), rpc.RequestOptions{TimeoutMs: &t}).Wait()
				}
				return catalog, nil
			}()
			if err != nil {
				if LocalAuthSupported(backend) && localAuthRequiredRe.MatchString(err.Error()) {
					SetLocalAuthCache(backend, false)
				}
				lowErr := strings.ToLower(err.Error())
				if strings.Contains(lowErr, "not authenticated") || strings.Contains(lowErr, "authentication") {
					fail(err)
					return
				}
				if reason := stderr(); reason != "" {
					fail(errors.New(reason))
				} else {
					fail(err)
				}
				return
			}
			done(res)
		}()
	})
}

func mergeGrokCache(acp, cache *util.Obj) *util.Obj {
	if cache == nil {
		return acp
	}
	acpModels, _ := acp.Get("models").([]any)
	merged := append([]any{}, acpModels...)
	cacheModels, _ := cache.Get("models").([]any)
	for _, m := range cacheModels {
		dup := false
		for _, ex := range acpModels {
			if sh.AsObj(ex).Get("id") == sh.AsObj(m).Get("id") {
				dup = true
				break
			}
		}
		if !dup {
			merged = append(merged, m)
		}
	}
	def := acp.Get("defaultModel")
	if def == nil {
		def = cache.Get("defaultModel")
	}
	return acp.Clone().Set("models", merged).Set("defaultModel", def)
}

func mergeGrokCLIWithCache(cliCat, cache *util.Obj) *util.Obj {
	if cache == nil {
		return cliCat
	}
	byID := map[string]*util.Obj{}
	cacheModels, _ := cache.Get("models").([]any)
	for _, item := range cacheModels {
		if o, ok := item.(*util.Obj); ok && o != nil {
			if id, ok := o.Get("id").(string); ok && id != "" {
				byID[id] = o
			}
		}
	}
	cliModels, _ := cliCat.Get("models").([]any)
	merged := make([]any, 0, len(cliModels))
	mergedByID := map[string]*util.Obj{}
	for _, item := range cliModels {
		o, _ := item.(*util.Obj)
		if o == nil {
			continue
		}
		id, _ := o.Get("id").(string)
		chosen := o
		if rich := byID[id]; rich != nil {
			chosen = rich
		}
		merged = append(merged, chosen)
		if id != "" {
			mergedByID[id] = chosen
		}
	}
	var def any
	if dm, ok := cliCat.Get("defaultModel").(*util.Obj); ok && dm != nil {
		if id, ok := dm.Get("id").(string); ok && mergedByID[id] != nil {
			def = mergedByID[id]
		} else {
			def = dm
		}
	} else {
		def = cache.Get("defaultModel")
	}
	return cliCat.Clone().Set("models", merged).Set("defaultModel", def)
}

func discoverGrokCLI(deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	child, err := mdSpawn(deps, "grok", []string{"models"})
	if err != nil {
		return nil, err
	}
	stderr := mdStderrTail(child)
	return withTimeout(child, timeoutMs, func(done func(*util.Obj), fail func(error)) {
		var outMu sync.Mutex
		out := ""
		child.OnStdout(func(c string) {
			outMu.Lock()
			out += c
			outMu.Unlock()
		})
		child.OnClose(func(code *int, _ string) {
			if code == nil || *code != 0 {
				fail(errors.New(orStr(stderr(), "grok models exited ("+exitStr(code)+")")))
				return
			}
			outMu.Lock()
			raw := out
			outMu.Unlock()
			if grokp.IsUnauthenticatedCLIOutput(raw) {
				fail(errors.New("grok CLI is not authenticated"))
				return
			}
			done(grokp.ParseModelsCLI(raw))
		})
		child.Stdin().End()
	})
}

func discoverGrok(deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	cliCat, cliErr := discoverGrokCLI(deps, timeoutMs)
	if cliErr == nil && cliCat != nil {
		if models, _ := cliCat.Get("models").([]any); len(models) > 0 {
			return mergeGrokCLIWithCache(cliCat, readGrokCache(deps)), nil
		}
	}
	if cliErr != nil && strings.Contains(cliErr.Error(), "CLI not found") {
		return nil, cliErr
	}
	acp, acpErr := discoverModelsViaAcp("grok", deps, timeoutMs)
	if acpErr == nil {
		return mergeGrokCache(acp, readGrokCache(deps)), nil
	}
	if c := readGrokCache(deps); c != nil {
		return c, nil
	}
	if acpErr != nil {
		return nil, acpErr
	}
	return nil, cliErr
}

func mdReadJSON(file string) (any, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	v, err := util.ParseString(string(b))
	return v, err == nil
}

// readGrokCache：Grok 的模型缓存（nil = null）。
func readGrokCache(deps ModelDiscoveryDeps) *util.Obj {
	if deps.GrokModelsCachePath == "" {
		return nil
	}
	raw, ok := mdReadJSON(deps.GrokModelsCachePath)
	if !ok {
		return nil
	}
	catalog := grokp.ParseModels(raw)
	models, _ := catalog.Get("models").([]any)
	if deps.GrokSettingsCachePath != "" {
		if sv, ok := mdReadJSON(deps.GrokSettingsCachePath); ok && sh.AsObj(sv) != nil {
			payload := sh.AsObj(sv).Get("payload")
			good := true
			if s, isStr := payload.(string); isStr {
				payload, good = nil, false
				if pv, err := util.ParseString(s); err == nil {
					payload, good = pv, true
				}
			}
			if good {
				var dm any
				if po, isObj := payload.(*util.Obj); isObj {
					dm = po.Get("default_model")
					if dm == nil {
						dm = sh.AsObj(po.Get("settings")).Get("default_model")
					}
				}
				if s, isStr := dm.(string); isStr {
					for _, m := range models {
						if sh.AsObj(m).Get("id") == s {
							return catalog.Clone().Set("defaultModel", m)
						}
					}
				}
			}
		}
	}
	if len(models) == 0 {
		return nil
	}
	return catalog
}

func discoverAntigravityCLI(deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	child, err := mdSpawn(deps, "antigravity", []string{"models"})
	if err != nil {
		return nil, err
	}
	stderr := mdStderrTail(child)
	return withTimeout(child, timeoutMs, func(done func(*util.Obj), fail func(error)) {
		var outMu sync.Mutex
		out := ""
		child.OnStdout(func(c string) {
			outMu.Lock()
			out += c
			outMu.Unlock()
		})
		child.OnClose(func(code *int, _ string) {
			if code == nil || *code != 0 {
				fail(errors.New(orStr(stderr(), "agy models exited ("+exitStr(code)+")")))
				return
			}
			settingsJSON := ""
			if deps.AntigravitySettingsPath != "" {
				if b, err := os.ReadFile(deps.AntigravitySettingsPath); err == nil {
					settingsJSON = string(b)
				}
			}
			outMu.Lock()
			raw := out
			outMu.Unlock()
			done(antigravityp.ParseModelsCLI(raw, settingsJSON))
		})
		child.Stdin().End()
	})
}

func discoverAntigravity(deps ModelDiscoveryDeps, timeoutMs int) (*util.Obj, error) {
	cliCat, cliErr := discoverAntigravityCLI(deps, timeoutMs)
	if cliErr == nil && cliCat != nil {
		if models, _ := cliCat.Get("models").([]any); len(models) > 0 {
			return cliCat, nil
		}
	}
	if cliErr != nil && strings.Contains(cliErr.Error(), "CLI not found") {
		return nil, cliErr
	}
	acpCat, acpErr := discoverModelsViaAcp("antigravity", deps, timeoutMs)
	if acpErr == nil && acpCat != nil {
		if models, _ := acpCat.Get("models").([]any); len(models) > 0 {
			return acpCat, nil
		}
	}
	if acpErr != nil {
		return nil, acpErr
	}
	if cliErr != nil {
		return nil, cliErr
	}
	return nil, errors.New("antigravity returned no models")
}
