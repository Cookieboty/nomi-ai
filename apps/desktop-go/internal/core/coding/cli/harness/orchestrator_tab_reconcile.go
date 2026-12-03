package harness

// orchestrator_tab_reconcile.go：空标签的来源与模型自动纠偏及默认账号/模型推断。

import (
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	gwmodels "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// defaultSource = defaultSource(backend, want?)；want "" = undefined。
// 没有官方账号能力的内置 agent（dsh、Gemini）只有第三方来源；有官方账号能力、但既无已登录官方账号又无本机登录时，
// 若网关存在可用的第三方模型则自动回退第三方来源（无默认且多家供应商时进入待选态）。
func (o *Orchestrator) defaultSource(backend, want string) string {
	g := o.d.Gateway
	if !isBuiltin(backend) {
		return "official"
	}
	if !isAccountBackend(backend) {
		if builtin.LocalOnly(backend) {
			return "local"
		}
		return "thirdParty"
	}
	if want == "local" {
		return "local"
	}
	if want == "thirdParty" && g != nil {
		return "thirdParty"
	}
	if want == "official" {
		return "official"
	}
	hasOff := o.hasSignedInOfficialAccount(backend)
	hasLoc := o.hasLocalLogin(backend)
	if g == nil {
		if !hasOff && hasLoc {
			return "local"
		}
		return "official"
	}
	d := g.Defaults(backend)
	hasTp := o.hasThirdPartyModelFor(backend)
	switch d.Source {
	case "thirdParty":
		if hasTp {
			return "thirdParty"
		}
	case "local":
		if hasLoc {
			return "local"
		}
		if hasOff {
			return "official"
		}
		if hasTp {
			return "thirdParty"
		}
		return "local"
	}
	if hasOff && !cli.LauncherManagesLogin(backend) {
		return "official"
	}
	if hasLoc {
		return "local"
	}
	if hasTp {
		return "thirdParty"
	}
	return "official"
}

// hasSignedInOfficialAccount：有没有已登录的 Nomi 管理官方账号（账号服务不可用时按有处理，不改来源）。
func (o *Orchestrator) hasSignedInOfficialAccount(backend string) bool {
	if o.d.Accounts == nil {
		return true
	}
	if p, ok := o.d.Accounts.(ports.AccountSignInPresence); ok {
		has := true
		func() {
			defer func() { _ = recover() }()
			has = p.HasSignedInAccount(backend)
		}()
		return has
	}
	p, ok := o.d.Accounts.(ports.AccountPresence)
	if !ok {
		return true
	}
	has := true
	func() {
		defer func() { _ = recover() }()
		has = p.HasAccount(backend)
	}()
	return has
}

// hasOfficialAccount：有没有可用的官方/本机登录能力（兼容旧测试调用，LauncherManagesLogin 时视同可用）。
func (o *Orchestrator) hasOfficialAccount(backend string) bool {
	if cli.LauncherManagesLogin(backend) {
		return true
	}
	return o.hasSignedInOfficialAccount(backend)
}

// hasLocalLogin：本机环境是否已检测到登录（优先使用测试注入的 o.home，避免读取宿主机真实目录）。
func (o *Orchestrator) hasLocalLogin(backend string) bool {
	if !isAccountBackend(backend) {
		return false
	}
	if o.home != "" && o.home != usage.Homedir() {
		return cli.HasLocalLogin(backend, o.home)
	}
	return cli.HasLocalLogin(backend, "")
}

// hasDetectedLocalLogin：任意内置 CLI（含 LocalOnly 底座，如 antigravity / gemini / dsh）是否检测到本机登录。
func (o *Orchestrator) hasDetectedLocalLogin(backend string) bool {
	if isAccountBackend(backend) {
		return o.hasLocalLogin(backend)
	}
	if o.home != "" && o.home != usage.Homedir() {
		return cli.DetectLocalLogin(backend, o.home)
	}
	return cli.DetectLocalLogin(backend, "")
}

func isNonCodingThirdPartyRef(ref string) bool {
	return gwmodels.IsNonChatModel(ref)
}

// hasThirdPartyModelFor：网关当前是否存在至少一个可用第三方模型（优先检查编码模型，全为非编码时退回任意可用模型；
// Models() 为空时仅在 Defaults(backend).Model 已配置时视同可用以兼容精简测试桩）。
func (o *Orchestrator) hasThirdPartyModelFor(backend string) bool {
	g := o.d.Gateway
	if g == nil {
		return false
	}
	ms := g.Models()
	if len(ms) == 0 {
		if backend != "" {
			if d := g.Defaults(backend); d.Model != nil && *d.Model != "" {
				return true
			}
		}
		return false
	}
	for _, m := range ms {
		if m.Ref != "" && !isNonCodingThirdPartyRef(m.Ref) {
			return true
		}
	}
	for _, m := range ms {
		if m.Ref != "" {
			return true
		}
	}
	return false
}

func isGatewayScope(scope *string) bool {
	return scope != nil && *scope == gatewayScope
}

// defaultThirdPartyModel：优先返回 CLI 显式绑定的网关默认模型（且仍在目录中）；若未绑定且网关当前恰好只有一家
// 可用的第三方供应商，直接回退到该供应商的首个可用编码模型；多供应商无默认时返回 nil（进入显式待选态）。
func (o *Orchestrator) defaultThirdPartyModel(backend string) *string {
	g := o.d.Gateway
	if g == nil {
		return nil
	}
	if m := g.Defaults(backend).Model; m != nil && *m != "" && o.gatewayHasModel(*m) {
		return m
	}
	singleOf := func(skipNonCoding bool) *string {
		var onlyProvider, firstRef string
		for _, m := range g.Models() {
			if skipNonCoding && isNonCodingThirdPartyRef(m.Ref) {
				continue
			}
			idx := strings.IndexByte(m.Ref, '/')
			if idx <= 0 || idx == len(m.Ref)-1 {
				continue
			}
			pid := m.Ref[:idx]
			if onlyProvider == "" {
				onlyProvider = pid
				firstRef = m.Ref
			} else if pid != onlyProvider {
				return nil
			}
		}
		if firstRef == "" {
			return nil
		}
		return &firstRef
	}
	if ref := singleOf(true); ref != nil {
		return ref
	}
	hasCoding := false
	for _, m := range g.Models() {
		if !isNonCodingThirdPartyRef(m.Ref) {
			idx := strings.IndexByte(m.Ref, '/')
			if idx > 0 && idx < len(m.Ref)-1 {
				hasCoding = true
				break
			}
		}
	}
	if hasCoding {
		return nil
	}
	return singleOf(false)
}

// isTransientEmptyMemLocked：持锁检查标签内存状态是否仍为空白（未发过消息且无运行/会话痕迹）。
// 返回 (transient, needDiskCheck)：若需查磁盘，调用方须在锁外调 isTransientDiskEmpty(id) 确认。
func (o *Orchestrator) isTransientEmptyMemLocked(tab *util.Obj) (bool, bool) {
	if tab == nil {
		return false, false
	}
	id := str(tab, "id")
	if id == "" || id == MainTabID {
		return false, false
	}
	if truthy(tab.Get("cliSessionId")) || truthy(tab.Get("delegation")) || truthy(tab.Get("subagentOf")) {
		return false, false
	}
	st := str(tab, "status")
	if st == "running" || st == "queued" || st == "error" || truthy(tab.Get("lastError")) {
		return false, false
	}
	if truthy(tab.Get("carriedMessages")) || truthy(tab.Get("finished")) || o.delegatedUnsent[id] {
		return false, false
	}
	if list, ok := o.messages[id]; ok && len(list) > 0 {
		return false, false
	}
	return false, true
}

// isTransientEmptyTab：判断标签是否仍是未发过任何消息、无状态痕迹的瞬态空标签（只读无副作用）。
func (o *Orchestrator) isTransientEmptyTab(tab *util.Obj) bool {
	if tab == nil {
		return false
	}
	id := str(tab, "id")
	o.mu.Lock()
	cur := o.tabLocked(id)
	if cur == nil {
		cur = tab
	}
	tr, needDisk := o.isTransientEmptyMemLocked(cur)
	o.mu.Unlock()
	if tr {
		return true
	}
	if !needDisk {
		return false
	}
	return o.isTransientDiskEmpty(id)
}

type reconcilePatch struct {
	teardown      bool
	setSource     *string
	deleteAccount bool
	setAccount    *string
	adoptScope    bool
	clearModel    bool
	setModel      *string
}

// computeReconcileEmptyTab：在锁外计算空标签来源与模型纠偏补丁；不需要纠偏时返回 nil。
func (o *Orchestrator) computeReconcileEmptyTab(tabSnap *util.Obj) *reconcilePatch {
	if !o.isTransientEmptyTab(tabSnap) {
		return nil
	}
	backend := str(tabSnap, "backend")
	if !isBuiltin(backend) {
		return nil
	}
	src := o.sourceOf(tabSnap)
	calcSyncTP := func() (clearModel bool, setModel *string) {
		if o.d.Gateway == nil {
			return false, nil
		}
		mo := trimOrNil(tabSnap.Get("modelOverride"))
		if mo != nil && !o.gatewayHasModel(*mo) {
			clearModel = true
			mo = nil
		}
		if mo == nil && !truthy(tabSnap.Get("lastServedRef")) {
			d := o.d.Gateway.Defaults(backend)
			if d.Model == nil || *d.Model == "" || !o.gatewayHasModel(*d.Model) {
				if def := o.defaultThirdPartyModel(backend); def != nil && *def != "" {
					s := *def
					setModel = &s
				}
			}
		}
		return clearModel, setModel
	}
	switch src {
	case "official":
		if !isAccountBackend(backend) || cli.LauncherManagesLogin(backend) || o.d.Accounts == nil || o.hasSignedInOfficialAccount(backend) {
			return nil
		}
		if o.hasLocalLogin(backend) {
			return &reconcilePatch{teardown: true, setSource: sp("local"), deleteAccount: true, adoptScope: true}
		}
		if o.hasThirdPartyModelFor(backend) {
			cm, sm := calcSyncTP()
			return &reconcilePatch{teardown: true, setSource: sp("thirdParty"), deleteAccount: true, adoptScope: true, clearModel: cm, setModel: sm}
		}
		return nil
	case "local":
		if o.hasLocalLogin(backend) {
			return nil
		}
		if !cli.LauncherManagesLogin(backend) && o.d.Accounts != nil && o.hasSignedInOfficialAccount(backend) {
			return &reconcilePatch{teardown: true, setSource: sp("official"), setAccount: o.defaultAccountId(backend), adoptScope: true}
		}
		if o.hasThirdPartyModelFor(backend) {
			cm, sm := calcSyncTP()
			return &reconcilePatch{teardown: true, setSource: sp("thirdParty"), deleteAccount: true, adoptScope: true, clearModel: cm, setModel: sm}
		}
		return nil
	case "thirdParty":
		if isAccountBackend(backend) && !o.hasThirdPartyModelFor(backend) {
			if !cli.LauncherManagesLogin(backend) && o.d.Accounts != nil && o.hasSignedInOfficialAccount(backend) {
				acc := o.defaultAccountId(backend)
				return &reconcilePatch{teardown: true, setSource: sp("official"), setAccount: acc, deleteAccount: acc == nil || *acc == "", adoptScope: true}
			}
			if o.hasLocalLogin(backend) {
				return &reconcilePatch{teardown: true, setSource: sp("local"), deleteAccount: true, adoptScope: true}
			}
		}
		cm, sm := calcSyncTP()
		if cm || sm != nil {
			return &reconcilePatch{teardown: true, clearModel: cm, setModel: sm}
		}
		return nil
	}
	return nil
}

func (o *Orchestrator) applyReconcileEmptyTabLocked(id string, p *reconcilePatch, td *teardownActions, sbxStatus string) (bool, func()) {
	if p == nil {
		return false, nil
	}
	tab := o.tabLocked(id)
	if tab == nil {
		return false, nil
	}
	tr, needDisk := o.isTransientEmptyMemLocked(tab)
	if !tr && !needDisk {
		return false, nil
	}
	var drop func()
	if p.teardown {
		o.collectTeardownClaudeLiveLocked(id, td, sbxStatus)
		o.collectTeardownCodexLiveLocked(id, td)
		o.collectTeardownAcpLiveLocked(id, td)
		drop = o.dropTabBindingLocked(tab)
	}
	if p.setSource != nil {
		tab.Set("source", *p.setSource)
	}
	if p.deleteAccount {
		tab.Delete("accountId")
	} else if p.setAccount != nil && *p.setAccount != "" {
		tab.Set("accountId", *p.setAccount)
	}
	if p.adoptScope {
		o.adoptScopeLocked(tab)
	}
	if p.clearModel {
		tab.Set("modelOverride", nil)
	}
	if p.setModel != nil {
		tab.Set("modelOverride", *p.setModel)
	}
	return true, drop
}

func (o *Orchestrator) applyReconcileEmptyTab(id string, p *reconcilePatch) bool {
	if p == nil {
		return false
	}
	sbxStatus := o.SandboxStatus()
	var td teardownActions
	o.mu.Lock()
	changed, drop := o.applyReconcileEmptyTabLocked(id, p, &td, sbxStatus)
	o.mu.Unlock()
	if drop != nil {
		drop()
	}
	td.run(o)
	return changed
}

// ReconcileEmptyTabs：账号或网关供应商变化后，自动纠偏仍为空白的标签来源与失效模型。
func (o *Orchestrator) ReconcileEmptyTabs() {
	o.mu.Lock()
	if o == nil || o.disposed {
		o.mu.Unlock()
		return
	}
	snaps := make([]*util.Obj, 0, o.tabs.Len())
	for _, k := range o.tabs.Keys() {
		if t := o.tabLocked(k); t != nil {
			snaps = append(snaps, t.Clone())
		}
	}
	o.mu.Unlock()

	type patchItem struct {
		id    string
		patch *reconcilePatch
	}
	var items []patchItem
	for _, snap := range snaps {
		if p := o.computeReconcileEmptyTab(snap); p != nil {
			items = append(items, patchItem{id: str(snap, "id"), patch: p})
		}
	}
	if len(items) == 0 {
		return
	}

	sbxStatus := o.SandboxStatus()
	var td teardownActions
	var drops []func()
	var eff *changedEffect
	moved := false
	o.mu.Lock()
	if !o.disposed {
		for _, it := range items {
			ch, drop := o.applyReconcileEmptyTabLocked(it.id, it.patch, &td, sbxStatus)
			if ch {
				moved = true
			}
			if drop != nil {
				drops = append(drops, drop)
			}
		}
		if moved {
			ce := o.prepareChangedLocked(sbxStatus)
			eff = &ce
		}
	}
	o.mu.Unlock()

	for _, d := range drops {
		d()
	}
	td.run(o)
	if eff != nil {
		o.flushChanged(*eff)
	}
}

// migrateLocalSignIn：旧版本的「本机登录」——标签上的 local-<kind> 账号去掉（跟随默认官方账号）；
// 没有官方账号能力的内置 agent（dsh、Gemini）原来的官方来源就是本机登录，改成第三方来源。返回是否改动。
func (o *Orchestrator) migrateLocalSignIn(tab *util.Obj) bool {
	changed := false
	if a, _ := tab.Get("accountId").(string); strings.HasPrefix(a, "local-") {
		tab.Delete("accountId")
		changed = true
	}
	b := str(tab, "backend")
	if builtin.LocalOnly(b) {
		if tab.Get("source") != "local" {
			tab.Set("source", "local")
			tab.Set("modelOverride", nil)
			tab.Set("reasoningEffort", nil)
			tab.Delete("modelByScope")
			tab.Set("modelScope", anyOf(o.scopeOf(tab)))
			changed = true
		}
		return changed
	}
	if isBuiltin(b) && !isAccountBackend(b) && tab.Get("source") != "thirdParty" {
		tab.Set("source", "thirdParty")
		tab.Set("modelOverride", nil)
		tab.Set("reasoningEffort", nil)
		tab.Delete("modelByScope")
		if truthy(tab.Get("cliSessionId")) {
			// 官方会话里的推理内容不能续到第三方接口：换新会话，带上原来的对话作前文
			tab.Set("cliSessionId", nil)
			if id := str(tab, "id"); id != MainTabID {
				o.setCarriedLocked(tab, o.readMessagesFile(id), str(tab, "cwd"))
			}
		}
		tab.Set("modelScope", anyOf(o.scopeOf(tab)))
		changed = true
	}
	return changed
}

// defaultAccountId：nil = null。
func (o *Orchestrator) defaultAccountId(backend string) *string {
	g := o.d.Gateway
	if g == nil || !isBuiltin(backend) {
		return nil
	}
	return g.Defaults(backend).AccountId
}
