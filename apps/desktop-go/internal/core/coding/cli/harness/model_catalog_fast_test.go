package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type isolatedCatalogAccounts struct {
	envs map[string]*util.Obj
	args map[string][]string
}

func (a *isolatedCatalogAccounts) Launch(kind ports.AccountBackend, _ *string) ports.AccountLaunch {
	env := a.envs[kind]
	if env == nil {
		env = util.NewObj()
	}
	return ports.AccountLaunch{
		Env:   env.Clone(),
		Strip: []string{},
		Args:  append([]string{}, a.args[kind]...),
		Sig:   "official:" + kind,
	}
}
func (a *isolatedCatalogAccounts) HasAccount(kind ports.AccountBackend) bool         { return a.envs[kind] != nil }
func (a *isolatedCatalogAccounts) HasSignedInAccount(kind ports.AccountBackend) bool { return a.envs[kind] != nil }

func TestGrokAndCodexFastCatalogDiscoveryAndAccountIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock required")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node required on PATH")
	}
	if r, err := filepath.EvalSymlinks(node); err == nil {
		node = r
	}

	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	binDir := filepath.Join(tmp, ".local", "bin")
	_ = os.MkdirAll(binDir, 0o755)

	// Decoy local ~/.grok cache that official account mode must NOT read.
	localGrokDir := filepath.Join(tmp, ".grok")
	_ = os.MkdirAll(localGrokDir, 0o700)
	_ = os.WriteFile(filepath.Join(localGrokDir, "auth.json"), []byte(`{"token":"local"}`), 0o600)
	_ = os.WriteFile(filepath.Join(localGrokDir, "models_cache.json"), []byte(`{"models":[{"id":"grok-local-decoy","name":"Local Decoy"}]}`), 0o600)

	// Isolated official account GROK_HOME and CODEX_HOME.
	accGrokDir := filepath.Join(tmp, "acc-grok")
	accCodexDir := filepath.Join(tmp, "acc-codex")
	_ = os.MkdirAll(accGrokDir, 0o700)
	_ = os.MkdirAll(accCodexDir, 0o700)
	_ = os.WriteFile(filepath.Join(accGrokDir, "models_cache.json"), []byte(`{
		"models": [
			{"id":"grok-4.6","name":"Grok 4.6 Official","description":"Account cached","reasoningEfforts":[{"id":"medium","value":"medium"},{"id":"high","value":"high","default":true}]}
		]
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(accGrokDir, "settings_cache.json"), []byte(`{"payload":{"default_model":"grok-4.6"}}`), 0o600)

	_ = os.WriteFile(filepath.Join(accCodexDir, "config.toml"), []byte("model = \"gpt-5.5\"\nmodel_reasoning_effort = \"xhigh\"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(accCodexDir, "models_cache.json"), []byte(`{
		"models": [
			{"slug":"gpt-5.5","display_name":"GPT-5.5 Official","supported_reasoning_levels":[{"effort":"high"},{"effort":"xhigh"}],"visibility":"list"}
		]
	}`), 0o600)

	grokLog := filepath.Join(tmp, "grok-spawn.log")
	mockGrokJS := filepath.Join(tmp, "mock-grok.js")
	grokSrc := `'use strict';
const fs = require('fs');
const readline = require('readline');
const args = process.argv.slice(2);
if (process.env.MOCK_GROK_SPAWN_LOG) {
  fs.appendFileSync(process.env.MOCK_GROK_SPAWN_LOG, JSON.stringify(args) + '\n', 'utf8');
}
if (args[0] === 'models') {
  if (args.includes('--permission-mode')) {
    process.stderr.write('unexpected argument --permission-mode\n');
    process.exit(2);
  }
  if (process.env.MOCK_GROK_FAIL_MODELS === '1') {
    process.stderr.write('models failed\n');
    process.exit(1);
  }
  process.stdout.write('Default model: grok-4.6\n\nAvailable models:\n  * grok-4.6 (default)\n  - grok-4.5\n');
  process.exit(0);
}
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on('line', (line) => {
  const s = line.trim();
  if (!s) return;
  let m; try { m = JSON.parse(s); } catch { return; }
  if (m.id === undefined) return;
  const reply = (res) => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: res }) + '\n');
  if (m.method === 'initialize') {
    reply({ protocolVersion: 1 });
  } else if (m.method === 'session/new') {
    reply({
      sessionId: 'grok-acp-1',
      models: {
        currentModelId: 'grok-acp-fallback',
        availableModels: [{ modelId: 'grok-acp-fallback', name: 'Grok ACP Fallback' }]
      }
    });
  } else if (m.method === 'session/close') {
    reply({});
  } else if (m.method === 'session/set_mode' || m.method === 'session/set_model' || m.method === 'session/set_config_option') {
    reply({});
  } else if (m.method === 'session/prompt') {
    process.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'session/update', params: { sessionId: 'grok-acp-1', update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'ok' } } } }) + '\n');
    reply({ stopReason: 'end_turn' });
  }
});
`
	if err := os.WriteFile(mockGrokJS, []byte(grokSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "grok"), []byte("#!/bin/sh\nexec \""+node+"\" \""+mockGrokJS+"\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	mockCodexJS := filepath.Join(tmp, "mock-codex.js")
	codexSrc := `'use strict';
process.stderr.write('codex debug models unavailable\n');
process.exit(1);
`
	if err := os.WriteFile(mockCodexJS, []byte(codexSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte("#!/bin/sh\nexec \""+node+"\" \""+mockCodexJS+"\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NOMI_USE_MOCK_CLI", "")
	t.Setenv("HOME", tmp)
	t.Setenv("MOCK_GROK_SPAWN_LOG", grokLog)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cli.ResetCliBinCache()
	cli.ClearLocalAuthCache("")
	t.Cleanup(func() {
		cli.ResetCliBinCache()
		cli.ClearLocalAuthCache("")
	})

	acc := &isolatedCatalogAccounts{
		envs: map[string]*util.Obj{
			"grok":  util.NewObj("GROK_HOME", accGrokDir),
			"codex": util.NewObj("CODEX_HOME", accCodexDir),
		},
		args: map[string][]string{
			"grok": {"--permission-mode", "acceptEdits"},
		},
	}

	root := filepath.Join(tmp, "harness")
	work := filepath.Join(tmp, "docs", "nomi")
	_ = os.MkdirAll(root, 0o755)
	_ = os.MkdirAll(work, 0o755)
	idle := 0.0
	o := New(Deps{
		Root:             root,
		Home:             tmp,
		DefaultCwd:       work,
		LegacyDefaultCwd: filepath.Join(tmp, "docs"),
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
		GrokAcp:          true,
		Accounts:         acc,
	})
	defer o.Dispose()

	// 1. Grok official account uses `grok models` (skipping AccountArgs) and reads isolated GROK_HOME cache.
	grokCat, err := o.ModelCatalogFor("grok", false, "official").Wait()
	if err != nil {
		t.Fatalf("ModelCatalogFor(grok) error = %v", err)
	}
	grokModels, _ := grokCat.Get("models").([]any)
	if len(grokModels) != 2 {
		t.Fatalf("grok len(models) = %d, want 2 (%s)", len(grokModels), util.Stringify(grokCat))
	}
	g0 := grokModels[0].(*util.Obj)
	if g0.Get("id") != "grok-4.6" || g0.Get("label") != "Grok 4.6 Official" || g0.Get("defaultEffort") != "high" {
		t.Fatalf("expected isolated official cache metadata merged, got %s", util.Stringify(g0))
	}
	if raw, _ := os.ReadFile(grokLog); strings.Contains(string(raw), `"agent"`) {
		t.Fatalf("grok fast discovery should not spawn ACP, got log:\n%s", string(raw))
	}

	// 2. When `grok models` fails, falls back to ACP and merges isolated official cache (not local decoy).
	t.Setenv("MOCK_GROK_FAIL_MODELS", "1")
	fbCat, err := o.ModelCatalogFor("grok", true, "official").Wait()
	if err != nil {
		t.Fatalf("ModelCatalogFor(grok fallback) error = %v", err)
	}
	fbStr := util.Stringify(fbCat)
	if !strings.Contains(fbStr, "grok-acp-fallback") || strings.Contains(fbStr, "grok-local-decoy") {
		t.Fatalf("unexpected fallback catalog: %s", fbStr)
	}

	// 3. Codex falls back to isolated CODEX_HOME models_cache.json and config.toml.
	codexCat, err := o.ModelCatalogFor("codex", false, "official").Wait()
	if err != nil {
		t.Fatalf("ModelCatalogFor(codex) error = %v", err)
	}
	codexDM, _ := codexCat.Get("defaultModel").(*util.Obj)
	if codexDM == nil || codexDM.Get("id") != "gpt-5.5" || codexDM.Get("defaultEffort") != "xhigh" {
		t.Fatalf("unexpected codex isolated catalog: %s", util.Stringify(codexCat))
	}

	// 4. Live ACP session updates and persists cache under `:local` when tab source is `local`.
	t.Setenv("MOCK_GROK_FAIL_MODELS", "")
	localTab := o.CreateTab(util.NewObj("backend", "grok", "source", "local", "activate", false))
	if _, err := o.SendTab(str(localTab, "id"), "hi", nil, false).Wait(); err != nil {
		t.Fatalf("SendTab(grok local) error = %v", err)
	}
	o.mu.Lock()
	localEntry, hasLocalEntry := o.modelCatalogs["grok:local"]
	o.mu.Unlock()
	if !hasLocalEntry || localEntry.catalog == nil || !strings.Contains(util.Stringify(localEntry.catalog), "grok-acp-fallback") {
		t.Fatalf("expected live ACP session to update o.modelCatalogs[grok:local], got has=%v cat=%s", hasLocalEntry, util.Stringify(localEntry.catalog))
	}
	o.writer.Flush()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(filepath.Join(root, "model-catalogs.json")); err == nil && strings.Contains(string(b), `"grok:local"`) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	rawPersist, _ := os.ReadFile(filepath.Join(root, "model-catalogs.json"))
	t.Fatalf("expected persisted model-catalogs.json to contain grok:local, got:\n%s", string(rawPersist))
}

func TestClaudeFastDiscoveryEnvAndLiveControlCatalogCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock required")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node required on PATH")
	}
	if r, err := filepath.EvalSymlinks(node); err == nil {
		node = r
	}

	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	binDir := filepath.Join(tmp, ".local", "bin")
	accClaudeDir := filepath.Join(tmp, "acc-claude")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(accClaudeDir, 0o700)
	_ = os.WriteFile(filepath.Join(accClaudeDir, "settings.json"), []byte(`{"effortLevel":"high"}`), 0o600)

	claudeLog := filepath.Join(tmp, "claude-spawn.log")
	mockClaudeJS := filepath.Join(tmp, "mock-claude.js")
	claudeSrc := `'use strict';
const fs = require('fs');
const readline = require('readline');
const args = process.argv.slice(2);
if (process.env.MOCK_CLAUDE_SPAWN_LOG) {
  fs.appendFileSync(process.env.MOCK_CLAUDE_SPAWN_LOG, JSON.stringify({
    args,
    disableTraffic: process.env.CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC || ''
  }) + '\n', 'utf8');
}
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on('line', (line) => {
  const s = line.trim();
  if (!s) return;
  let m; try { m = JSON.parse(s); } catch { return; }
  if (m.type === 'control_request' && m.request?.subtype === 'initialize') {
    const modelId = args.includes('--strict-mcp-config') ? 'sonnet-fast' : 'opus-live';
    process.stdout.write(JSON.stringify({
      type: 'control_response',
      response: {
        subtype: 'success',
        request_id: m.request_id,
        response: {
          models: [
            { value: modelId, displayName: modelId, supportsEffort: true, supportedEffortLevels: ['low', 'high'] }
          ]
        }
      }
    }) + '\n');
  } else if (m.type === 'user') {
    process.stdout.write(JSON.stringify({ type: 'system', subtype: 'init', session_id: 'claude-live-1', permissionMode: 'acceptEdits' }) + '\n');
    process.stdout.write(JSON.stringify({ type: 'assistant', message: { content: [{ type: 'text', text: 'ok' }] } }) + '\n');
    process.stdout.write(JSON.stringify({ type: 'result', subtype: 'success', session_id: 'claude-live-1', result: 'ok' }) + '\n');
  }
});
`
	if err := os.WriteFile(mockClaudeJS, []byte(claudeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte("#!/bin/sh\nexec \""+node+"\" \""+mockClaudeJS+"\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NOMI_USE_MOCK_CLI", "")
	t.Setenv("HOME", tmp)
	t.Setenv("MOCK_CLAUDE_SPAWN_LOG", claudeLog)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cli.ResetCliBinCache()
	cli.ClearLocalAuthCache("")
	t.Cleanup(func() {
		cli.ResetCliBinCache()
		cli.ClearLocalAuthCache("")
	})

	acc := &isolatedCatalogAccounts{
		envs: map[string]*util.Obj{
			"claude": util.NewObj("CLAUDE_CONFIG_DIR", accClaudeDir),
		},
	}

	root := filepath.Join(tmp, "harness")
	work := filepath.Join(tmp, "docs", "nomi")
	_ = os.MkdirAll(root, 0o755)
	_ = os.MkdirAll(work, 0o755)
	idle := 0.0
	o := New(Deps{
		Root:             root,
		Home:             tmp,
		DefaultCwd:       work,
		LegacyDefaultCwd: filepath.Join(tmp, "docs"),
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
		Accounts:         acc,
	})
	defer o.Dispose()

	cat, err := o.ModelCatalogFor("claude", false, "official").Wait()
	if err != nil {
		t.Fatalf("ModelCatalogFor(claude) error = %v", err)
	}
	if !strings.Contains(util.Stringify(cat), `"sonnet-fast"`) {
		t.Fatalf("expected sonnet-fast catalog, got %s", util.Stringify(cat))
	}
	logRaw, err := os.ReadFile(claudeLog)
	if err != nil {
		t.Fatal(err)
	}
	logStr := string(logRaw)
	if !strings.Contains(logStr, `"--strict-mcp-config"`) || !strings.Contains(logStr, `"disableTraffic":"1"`) {
		t.Fatalf("expected fast flags and nonessential traffic env, got:\n%s", logStr)
	}
	if strings.Contains(logStr, `"--bare"`) || strings.Contains(logStr, `"--setting-sources"`) {
		t.Fatalf("must not pass --bare or --setting-sources, got:\n%s", logStr)
	}

	// Live Claude session updates cached catalog when control_response arrives.
	o.InvalidateModelCatalog("claude")
	tab := o.CreateTab(util.NewObj("backend", "claude", "source", "official", "activate", false))
	if _, err := o.SendTab(str(tab, "id"), "hi", nil, false).Wait(); err != nil {
		t.Fatalf("SendTab(claude) error = %v", err)
	}
	o.mu.Lock()
	entry, hasEntry := o.modelCatalogs["claude"]
	o.mu.Unlock()
	if !hasEntry || entry.catalog == nil || !strings.Contains(util.Stringify(entry.catalog), `"opus-live"`) {
		t.Fatalf("expected live Claude control_response to update catalog cache, got has=%v cat=%s", hasEntry, util.Stringify(entry.catalog))
	}
}
