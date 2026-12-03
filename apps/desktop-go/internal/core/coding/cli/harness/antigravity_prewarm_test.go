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
