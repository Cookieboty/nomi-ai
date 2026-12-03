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
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestAntigravityPrewarmCacheBackfillAndErrorRetention(t *testing.T) {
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

	spawnLog := filepath.Join(tmp, "agy-spawn.log")
	modeFile := filepath.Join(tmp, "agy-mode.txt")
	_ = os.WriteFile(modeFile, []byte("ok"), 0o600)

	mockAgyJS := filepath.Join(tmp, "mock-agy.js")
	agySrc := `'use strict';
const fs = require('fs');
const args = process.argv.slice(2);
if (process.env.MOCK_AGY_SPAWN_LOG) {
  fs.appendFileSync(process.env.MOCK_AGY_SPAWN_LOG, JSON.stringify(args) + '\n', 'utf8');
}
const mode = process.env.MOCK_AGY_MODE_FILE
  ? fs.readFileSync(process.env.MOCK_AGY_MODE_FILE, 'utf8').trim()
  : 'ok';
if (args[0] === 'models') {
  if (mode === 'transient-fail') {
    process.stderr.write('temporary network error\n');
    process.exit(1);
  }
  if (mode === 'auth-fail') {
    process.stderr.write('not authenticated\n');
    process.exit(1);
  }
  process.stdout.write(
    'gemini-4-neon-medium  Gemini 4 Neon (Medium)\n' +
    'gemini-4-neon-high    Gemini 4 Neon (High)\n' +
    'gemini-4-neon-xhigh   Gemini 4 Neon (XHigh)\n'
  );
  process.exit(0);
}
if (mode === 'transient-fail') {
  process.stderr.write('temporary acp failure\n');
  process.exit(1);
}
if (mode === 'auth-fail') {
  process.stderr.write('Authentication required\n');
  process.exit(1);
}
process.exit(1);
`
	if err := os.WriteFile(mockAgyJS, []byte(agySrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nexec \""+node+"\" \""+mockAgyJS+"\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NOMI_USE_MOCK_CLI", "")
	t.Setenv("HOME", tmp)
	t.Setenv("MOCK_AGY_SPAWN_LOG", spawnLog)
	t.Setenv("MOCK_AGY_MODE_FILE", modeFile)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cli.ResetCliBinCache()
	cli.ClearLocalAuthCache("")
	t.Cleanup(func() {
		cli.ResetCliBinCache()
		cli.ClearLocalAuthCache("")
	})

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
	})
	defer o.Dispose()

	// 1. PrewarmModelCatalogs 对 LocalOnly 的 antigravity 在检测已登录后应触发预热。
	cli.SetLocalAuthCache("antigravity", true)
	o.PrewarmModelCatalogs()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if cat := o.cachedCatalog("antigravity"); cat != nil && strings.Contains(util.Stringify(cat), "gemini-4-neon") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	prewarmed := o.cachedCatalog("antigravity")
	if prewarmed == nil || !strings.Contains(util.Stringify(prewarmed), "gemini-4-neon") {
		t.Fatalf("expected PrewarmModelCatalogs to warm antigravity catalog, got %s", util.Stringify(prewarmed))
	}

	// 2. CacheOfficialModelCatalog 应写入内存与磁盘，且后续 ModelCatalogFor 直接命中零 spawn。
	o.InvalidateModelCatalog("antigravity")
	_ = os.WriteFile(spawnLog, nil, 0o600)
	backfill := util.NewObj(
		"backend", "antigravity",
		"models", []any{
			util.NewObj("id", "gemini-4-neon", "label", "Gemini 4 Neon", "reasoning", true, "efforts", []any{"medium", "high", "xhigh"}),
		},
		"defaultModel", util.NewObj("id", "gemini-4-neon", "label", "Gemini 4 Neon", "reasoning", true, "efforts", []any{"medium", "high", "xhigh"}),
	)
	o.CacheOfficialModelCatalog("antigravity", "local", backfill)

	cat, err := o.ModelCatalogFor("antigravity", false, "local").Wait()
	if err != nil || !strings.Contains(util.Stringify(cat), `"gemini-4-neon"`) {
		t.Fatalf("ModelCatalogFor cached = (%s, %v)", util.Stringify(cat), err)
	}
	if rawLog, _ := os.ReadFile(spawnLog); len(strings.TrimSpace(string(rawLog))) != 0 {
		t.Fatalf("expected 0 spawns after CacheOfficialModelCatalog backfill, got:\n%s", string(rawLog))
	}
	o.writer.Flush()
	var rawPersist []byte
	var persistErr error
	persistDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(persistDeadline) {
		rawPersist, persistErr = os.ReadFile(filepath.Join(root, "model-catalogs.json"))
		if persistErr == nil && strings.Contains(string(rawPersist), `"gemini-4-neon"`) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if persistErr != nil || !strings.Contains(string(rawPersist), `"gemini-4-neon"`) {
		t.Fatalf("expected model-catalogs.json to persist backfilled antigravity catalog, err=%v body=%s", persistErr, string(rawPersist))
	}

	// 3. Stale-while-revalidate 遇到非认证错误时保留原有有效缓存。
	_ = os.WriteFile(modeFile, []byte("transient-fail"), 0o600)
	o.mu.Lock()
	entry := o.modelCatalogs["antigravity"]
	entry.at = nowMs() - modelCatalogTTLMs - 1000
	o.modelCatalogs["antigravity"] = entry
	o.mu.Unlock()

	staleCat, err := o.ModelCatalogFor("antigravity", false, "local").Wait()
	if err != nil || !strings.Contains(util.Stringify(staleCat), `"gemini-4-neon"`) {
		t.Fatalf("expected stale-while-revalidate to return cached catalog immediately, got (%s, %v)", util.Stringify(staleCat), err)
	}
	bgDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(bgDeadline) {
		o.mu.Lock()
		inflight := o.modelCatalogInflight["antigravity"]
		o.mu.Unlock()
		if inflight == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if retained := o.cachedCatalog("antigravity"); retained == nil || !strings.Contains(util.Stringify(retained), `"gemini-4-neon"`) {
		t.Fatalf("expected transient discovery failure to retain valid cache, got %s", util.Stringify(retained))
	}

	// 4. 遇到认证失败时清除缓存。
	_ = os.WriteFile(modeFile, []byte("auth-fail"), 0o600)
	if _, err := o.ModelCatalogFor("antigravity", true, "local").Wait(); err != nil {
		t.Fatalf("unexpected Future error on auth failure: %v", err)
	}
	if cleared := o.cachedCatalog("antigravity"); cleared != nil {
		t.Fatalf("expected auth failure to clear cached catalog, got %s", util.Stringify(cleared))
	}
}

func TestModelCatalogForRefreshErrorFallbackAndIsolation(t *testing.T) {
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

	// Grok: official account + local auth, each with isolated cache key ("grok" vs "grok:local").
	localGrokDir := filepath.Join(tmp, ".grok")
	accGrokDir := filepath.Join(tmp, "acc-grok")
	_ = os.MkdirAll(localGrokDir, 0o700)
	_ = os.MkdirAll(accGrokDir, 0o700)
	_ = os.WriteFile(filepath.Join(localGrokDir, "auth.json"), []byte(`{"token":"local"}`), 0o600)
	_ = os.WriteFile(filepath.Join(accGrokDir, "models_cache.json"), []byte(`{
		"models": [
			{"id":"grok-official-1","name":"Grok Official 1","reasoningEfforts":[{"id":"high","value":"high"}]}
		]
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(accGrokDir, "settings_cache.json"), []byte(`{"payload":{"default_model":"grok-official-1"}}`), 0o600)

	grokModeFile := filepath.Join(tmp, "grok-mode.txt")
	_ = os.WriteFile(grokModeFile, []byte("transient-fail"), 0o600)
	mockGrokJS := filepath.Join(tmp, "mock-grok.js")
	grokSrc := `'use strict';
const fs = require('fs');
const args = process.argv.slice(2);
const mode = fs.readFileSync(process.env.MOCK_GROK_MODE_FILE, 'utf8').trim();
if (args[0] === 'models') {
  if (mode === 'ok') {
    process.stdout.write('Default model: grok-local-fresh\n\nAvailable models:\n  * grok-local-fresh (default)\n');
    process.exit(0);
  }
  process.stderr.write('temporary network error\n');
  process.exit(1);
}
process.exit(1);
`
	if err := os.WriteFile(mockGrokJS, []byte(grokSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "grok"), []byte("#!/bin/sh\nexec \""+node+"\" \""+mockGrokJS+"\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Antigravity: LocalOnly CLI for refresh fallback / auth clear / hard-TTL expiry tests.
	agyCliDir := filepath.Join(tmp, ".gemini", "antigravity-cli")
	_ = os.MkdirAll(agyCliDir, 0o700)
	_ = os.WriteFile(filepath.Join(agyCliDir, "settings.json"), []byte(`{"model":"gemini-4-neon-high"}`), 0o600)
	agyModeFile := filepath.Join(tmp, "agy-mode.txt")
	_ = os.WriteFile(agyModeFile, []byte("ok-v1"), 0o600)
	mockAgyJS := filepath.Join(tmp, "mock-agy.js")
	agySrc := `'use strict';
const fs = require('fs');
const args = process.argv.slice(2);
const mode = fs.readFileSync(process.env.MOCK_AGY_MODE_FILE, 'utf8').trim();
if (args[0] === 'models') {
  if (mode === 'transient-fail') {
    process.stderr.write('temporary rate limit\n');
    process.exit(1);
  }
  if (mode === 'auth-fail') {
    process.stderr.write('auth expired\n');
    process.exit(1);
  }
  if (mode === 'ok-v2') {
    process.stdout.write('gemini-4-ultra  Gemini 4 Ultra\n');
    process.exit(0);
  }
  process.stdout.write(
    'gemini-4-neon-medium  Gemini 4 Neon (Medium)\n' +
    'gemini-4-neon-high    Gemini 4 Neon (High)\n' +
    'gemini-4-neon-xhigh   Gemini 4 Neon (XHigh)\n'
  );
  process.exit(0);
}
if (mode === 'transient-fail') {
  process.stderr.write('temporary rate limit\n');
  process.exit(1);
}
if (mode === 'auth-fail') {
  process.stderr.write('auth expired\n');
  process.exit(1);
}
process.exit(1);
`
	if err := os.WriteFile(mockAgyJS, []byte(agySrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nexec \""+node+"\" \""+mockAgyJS+"\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NOMI_USE_MOCK_CLI", "")
	t.Setenv("HOME", tmp)
	t.Setenv("MOCK_GROK_MODE_FILE", grokModeFile)
	t.Setenv("MOCK_AGY_MODE_FILE", agyModeFile)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cli.ResetCliBinCache()
	cli.ClearLocalAuthCache("")
	t.Cleanup(func() {
		cli.ResetCliBinCache()
		cli.ClearLocalAuthCache("")
	})

	acc := &isolatedCatalogAccounts{
		envs: map[string]*util.Obj{
			"grok": util.NewObj("GROK_HOME", accGrokDir),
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

	// 1. 有效未过期缓存 + 手动刷新遇非登录临时错误：返回原有 models/defaultModel，无 error，带 refreshError；缓存本身不含 refreshError。
	initCat, err := o.ModelCatalogFor("antigravity", false, "local").Wait()
	if err != nil || !strings.Contains(util.Stringify(initCat), `"gemini-4-neon"`) {
		t.Fatalf("initial antigravity catalog = (%s, %v)", util.Stringify(initCat), err)
	}

	_ = os.WriteFile(agyModeFile, []byte("transient-fail"), 0o600)
	fallbackCat, err := o.ModelCatalogFor("antigravity", true, "local").Wait()
	if err != nil {
		t.Fatalf("refresh transient fail wait error = %v", err)
	}
	if truthy(fallbackCat.Get("error")) {
		t.Fatalf("expected fallback catalog not to set error, got %s", util.Stringify(fallbackCat))
	}
	if !strings.Contains(str(fallbackCat, "refreshError"), "ACP process exited") && !strings.Contains(str(fallbackCat, "refreshError"), "temporary rate limit") {
		t.Fatalf("expected refreshError in fallback catalog, got %s", util.Stringify(fallbackCat))
	}
	if models, _ := fallbackCat.Get("models").([]any); len(models) == 0 || !strings.Contains(util.Stringify(fallbackCat), `"gemini-4-neon"`) {
		t.Fatalf("expected fallback catalog to retain cached models, got %s", util.Stringify(fallbackCat))
	}
	if fallbackCat.Get("defaultModel") == nil {
		t.Fatalf("expected fallback catalog to retain defaultModel, got %s", util.Stringify(fallbackCat))
	}
	cachedAfterFail := o.cachedCatalog("antigravity")
	if cachedAfterFail == nil || truthy(cachedAfterFail.Get("refreshError")) || truthy(cachedAfterFail.Get("error")) {
		t.Fatalf("expected retained internal cache without error/refreshError, got %s", util.Stringify(cachedAfterFail))
	}
	nonRefreshCat, err := o.ModelCatalogFor("antigravity", false, "local").Wait()
	if err != nil || truthy(nonRefreshCat.Get("refreshError")) || !strings.Contains(util.Stringify(nonRefreshCat), `"gemini-4-neon"`) {
		t.Fatalf("expected non-refresh read to return clean cached catalog, got (%s, %v)", util.Stringify(nonRefreshCat), err)
	}

	// 2. 下一次手动刷新成功：恢复最新目录，无 error 且无 refreshError。
	_ = os.WriteFile(agyModeFile, []byte("ok-v2"), 0o600)
	recoveredCat, err := o.ModelCatalogFor("antigravity", true, "local").Wait()
	if err != nil {
		t.Fatalf("refresh recovery error = %v", err)
	}
	if truthy(recoveredCat.Get("error")) || truthy(recoveredCat.Get("refreshError")) || !strings.Contains(util.Stringify(recoveredCat), `"gemini-4-ultra"`) {
		t.Fatalf("expected clean recovered catalog with gemini-4-ultra, got %s", util.Stringify(recoveredCat))
	}

	// 3. 缓存超过硬 TTL 后刷新遇临时错误：不复用，清空缓存，返回空 models + error。
	o.mu.Lock()
	expiredEntry := o.modelCatalogs["antigravity"]
	expiredEntry.at = nowMs() - modelCatalogHardTTLMs - 1000
	o.modelCatalogs["antigravity"] = expiredEntry
	o.mu.Unlock()
	_ = os.WriteFile(agyModeFile, []byte("transient-fail"), 0o600)
	expiredFailCat, err := o.ModelCatalogFor("antigravity", true, "local").Wait()
	if err != nil {
		t.Fatalf("expired refresh error = %v", err)
	}
	if !truthy(expiredFailCat.Get("error")) || truthy(expiredFailCat.Get("refreshError")) {
		t.Fatalf("expected error without refreshError when hard TTL expired, got %s", util.Stringify(expiredFailCat))
	}
	if models, _ := expiredFailCat.Get("models").([]any); len(models) != 0 {
		t.Fatalf("expected empty models when hard TTL expired, got %s", util.Stringify(expiredFailCat))
	}
	if o.cachedCatalog("antigravity") != nil {
		t.Fatalf("expected expired cache to be deleted")
	}

	// 4. 有效缓存遇到 auth expired：不复用，清空缓存，返回空 models + error。
	_ = os.WriteFile(agyModeFile, []byte("ok-v2"), 0o600)
	if _, err := o.ModelCatalogFor("antigravity", true, "local").Wait(); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(agyModeFile, []byte("auth-fail"), 0o600)
	authFailCat, err := o.ModelCatalogFor("antigravity", true, "local").Wait()
	if err != nil {
		t.Fatal(err)
	}
	if !truthy(authFailCat.Get("error")) || truthy(authFailCat.Get("refreshError")) {
		t.Fatalf("expected auth failure to return error without refreshError, got %s", util.Stringify(authFailCat))
	}
	if models, _ := authFailCat.Get("models").([]any); len(models) != 0 {
		t.Fatalf("expected auth failure to return empty models, got %s", util.Stringify(authFailCat))
	}
	if o.cachedCatalog("antigravity") != nil {
		t.Fatalf("expected auth failure to delete cache")
	}

	// 5. 来源隔离：grok official 有缓存时，grok local 无缓存刷新失败不得复用 official 缓存。
	offCat, err := o.ModelCatalogFor("grok", false, "official").Wait()
	if err != nil || !strings.Contains(util.Stringify(offCat), `"grok-official-1"`) {
		t.Fatalf("expected grok official catalog, got (%s, %v)", util.Stringify(offCat), err)
	}
	locFailCat, err := o.ModelCatalogFor("grok", true, "local").Wait()
	if err != nil {
		t.Fatal(err)
	}
	if !truthy(locFailCat.Get("error")) || truthy(locFailCat.Get("refreshError")) {
		t.Fatalf("expected local source without cache to return error, got %s", util.Stringify(locFailCat))
	}
	if models, _ := locFailCat.Get("models").([]any); len(models) != 0 {
		t.Fatalf("expected local source not to reuse official models, got %s", util.Stringify(locFailCat))
	}
}
