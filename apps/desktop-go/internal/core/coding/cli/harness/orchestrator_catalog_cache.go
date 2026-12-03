package harness

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/claude"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// cacheOfficialSessionCatalogLocked stores an official (non-third-party) ACP
// session model catalog. Caller must hold o.mu.
func (o *Orchestrator) cacheOfficialSessionCatalogLocked(id, backend string, cat *util.Obj) {
	if cat == nil {
		return
	}
	if models, _ := cat.Get("models").([]any); len(models) == 0 || !cli.SupportsModelOverride(backend) {
		return
	}
	if src := o.sourceOf(o.tabLocked(id)); src != "thirdParty" {
		o.modelCatalogs[modelCatalogCacheKey(backend, src)] = catalogEntry{at: nowMs(), catalog: cat}
		o.saveModelCatalogsLocked()
	}
}

// cacheOfficialClaudeModels parses a Claude control-channel model list and
// caches it for the official source. It takes the lock itself.
func (o *Orchestrator) cacheOfficialClaudeModels(id, tabSource string, effortEnv *string, settingsPath string, response *util.Obj) {
	if response == nil {
		return
	}
	if models, _ := response.Get("models").([]any); len(models) == 0 {
		return
	}
	var eff any
	if s, ok := cli.ClaudeConfiguredEffort(cli.ModelDiscoveryDeps{
		ClaudeDefaults: &cli.ClaudeDefaults{
			EffortEnv:    effortEnv,
			SettingsPath: &settingsPath,
		},
	}); ok {
		eff = s
	}
	cat := claude.ParseModels(response, eff)
	if parsed, _ := cat.Get("models").([]any); len(parsed) == 0 {
		return
	}
	cacheKey := modelCatalogCacheKey("claude", tabSource)
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tabLocked(id) != nil {
		o.modelCatalogs[cacheKey] = catalogEntry{at: nowMs(), catalog: cat}
		o.saveModelCatalogsLocked()
	}
}

// CacheOfficialModelCatalog 将官方/本机 ACP 会话握手拿到的模型目录回填进内存与磁盘缓存。
func (o *Orchestrator) CacheOfficialModelCatalog(backend, source string, cat *util.Obj) {
	if o == nil || cat == nil || source == "thirdParty" || !cli.SupportsModelOverride(backend) {
		return
	}
	if models, _ := cat.Get("models").([]any); len(models) == 0 {
		return
	}
	cacheKey := modelCatalogCacheKey(backend, source)
	o.mu.Lock()
	o.modelCatalogs[cacheKey] = catalogEntry{at: nowMs(), catalog: cat}
	o.saveModelCatalogsLocked()
	o.mu.Unlock()
}
