package gwstore

// agents：GatewayService 的 cliDefaults … officialEnv。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore/agents"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/config"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func (s *Service) clientObj(kind string) *u.Obj {
	cl, _ := s.Store.View().Snapshot().Get("clients").(*u.Obj)
	if cl == nil {
		return nil
	}
	c, _ := cl.Get(kind).(*u.Obj)
	return c
}

func clientModelsObj(c *u.Obj) *u.Obj {
	if c == nil {
		return nil
	}
	m, _ := c.Get("models").(*u.Obj)
	return m
}

// CliDefaults = cliDefaults(kind)
func (s *Service) CliDefaults(kind string) *u.Obj {
	c := s.clientObj(kind)
	var model any
	if m := clientModelsObj(c); m != nil {
		if v := m.Get("main"); v != nil {
			model = v
		}
	}
	rawSrc, _ := c.Get("newTabSource").(string)
	source := "official"
	if rawSrc == "thirdParty" && u.Truthy(model) {
		source = "thirdParty"
	} else if rawSrc == "local" && builtin.WithAccounts(kind) {
		source = "local"
	}
	var account any
	if source == "official" && c != nil {
		account = c.Get("newTabAccountId")
	}
	return u.NewObj("source", source, "model", model, "accountId", account)
}

// EffectiveClientModels 合并单 CLI 的模型槽位、标签主模型及全局 helperModel 回退。
func (s *Service) EffectiveClientModels(kind, tabModel string) *u.Obj {
	snap := s.Store.View().Snapshot()
	mo := u.NewObj()
	if cl, _ := snap.Get("clients").(*u.Obj); cl != nil {
		if c, _ := cl.Get(kind).(*u.Obj); c != nil {
			if m, _ := c.Get("models").(*u.Obj); m != nil {
				mo = m.Clone()
			}
		}
	}
	if tabModel != "" {
		mo.Set("main", tabModel)
	}
	if helper, _ := snap.Get("helperModel").(string); helper != "" {
		if !u.Truthy(mo.Get("summary")) {
			mo.Set("summary", helper)
		}
		if !u.Truthy(mo.Get("small")) {
			mo.Set("small", helper)
		}
		var tiers *u.Obj
		if t, _ := mo.Get("tiers").(*u.Obj); t != nil {
			tiers = t.Clone()
		} else {
			tiers = u.NewObj()
		}
		if !u.Truthy(tiers.Get("haiku")) {
			tiers.Set("haiku", helper)
		}
		mo.Set("tiers", tiers)
	}
	return mo
}

func objList(v any) []*u.Obj {
	a, _ := v.([]any)
	out := make([]*u.Obj, 0, len(a))
	for _, x := range a {
		out = append(out, asObj(x))
	}
	return out
}

// AgentDir = agentDir(kind, tabId)（路径规则在 cli.GatewayAgentDir，沙箱也按它放行）
func (s *Service) AgentDir(kind, tabID string) string {
	return cli.GatewayAgentDir(filepath.Dir(s.Store.file), kind, tabID)
}

// placeholderModelOf
func placeholderModelOf(kind string) string {
	m := builtin.Manifest(kind)
	if m == nil {
		return ""
	}
	cs, _ := m.Get("clientSpec").(*u.Obj)
	if cs == nil {
		return ""
	}
	v, _ := cs.Get("placeholderModel").(string)
	return v
}

// CliLaunchOpts = cliLaunch 的 opts
type CliLaunchOpts struct {
	TabBound      bool
	LongContext   *bool
	ContextTokens *float64
	// Token：写进启动配置 / 环境的网关令牌；空 = 这个端的全局令牌。标签启动用标签自己的令牌（CliLaunchForTab）
	Token string
}

// CliLaunch = cliLaunch(kind, tabId, model, opts)；nil = 网关没在运行
func (s *Service) CliLaunch(kind, tabID, model string, o CliLaunchOpts) (*agents.AgentLaunch, error) {
	ph := ""
	if o.TabBound {
		ph = placeholderModelOf(kind)
	}
	ep := s.Endpoint(kind)
	if ep == nil {
		return nil, nil
	}
	catalog := []string{}
	for _, m := range s.CliModels() {
		catalog = append(catalog, u.JSString(m.Get("ref")))
	}
	models := s.EffectiveClientModels(kind, "")
	token := ep.Token
	if o.Token != "" {
		token = o.Token
	}
	c := &agents.LaunchContext{
		URL: ep.URL, Token: token, Model: model,
		MetaOf: func(ref string) *agents.ModelMeta {
			if ref == model && (o.LongContext != nil || o.ContextTokens != nil) {
				return (*agents.ModelMeta)(s.AgentMetaWithTokens(ref, o.LongContext, o.ContextTokens))
			}
			return (*agents.ModelMeta)(s.AgentMeta(ref, nil))
		},
		Catalog: catalog, Models: models, Dir: s.AgentDir(kind, tabID),
	}
	if ph != "" {
		c.Placeholder = &ph
	}
	return agents.AgentLaunchFor(kind, c)
}

// TabLaunch = cliLaunchForTab 的结果
type TabLaunch struct {
	*agents.AgentLaunch
	Generation int
}

// Obj：{...launch, env, args, generation}
func (t *TabLaunch) Obj() *u.Obj {
	return t.AgentLaunch.Obj().Set("generation", float64(t.Generation))
}

// tabReadyTimeout = whenReady() 默认 READY_TIMEOUT_MS（0 = 进程默认）
var tabReadyTimeout time.Duration

// CliLaunchForTab = cliLaunchForTab(kind, tabId, model, effort?, longContext?)
//
// 先登记标签、拿到标签自己的令牌，再用它生成启动计划：环境变量、参数和插件写盘的配置文件（如 MiniMax 的
// config.yaml）里都是标签令牌，网关据此认出标签（tabId / generation / effort），标签关闭或换代时令牌随之作废（#301）。
// 生成失败时撤销这次登记，不留绑定。
func (s *Service) CliLaunchForTab(kind, tabID, model, effort string, longContext *bool) (*TabLaunch, error) {
	return s.CliLaunchForTabWithWindow(kind, tabID, model, effort, longContext, nil)
}

// CliLaunchForTabWithWindow 支持传入标签级精确上下文窗口 tokens。
func (s *Service) CliLaunchForTabWithWindow(kind, tabID, model, effort string, longContext *bool, contextTokens *float64) (*TabLaunch, error) {
	// 先看有没有这个客户端的令牌，再等网关就绪，最后取地址：端口由系统分配时（port=0）网关进入 running
	// 之前拿不到地址，先取地址会在启动中途直接判为「未就绪」，不等就失败
	if token, ok := s.Store.View().ClientToken(kind); !ok || token == "" {
		return nil, nil
	}
	if !s.rt.proc.WhenReady(tabReadyTimeout) {
		return nil, nil
	}
	if s.Endpoint(kind) == nil {
		return nil, nil
	}
	mo := s.EffectiveClientModels(kind, model)
	var cm config.ClientModels
	if err := json.Unmarshal([]byte(u.Stringify(mo)), &cm); err != nil {
		return nil, err
	}
	reg, err := s.rt.tabs.Register(TabRegisterInput{Client: kind, TabID: tabID, Models: &cm, Effort: effort})
	if err != nil {
		return nil, err
	}
	l, err := s.CliLaunch(kind, tabID, model, CliLaunchOpts{TabBound: true, LongContext: longContext, ContextTokens: contextTokens, Token: reg.Token})
	if err != nil || l == nil {
		s.rt.tabs.Remove(kind, tabID, reg.Generation)
		return nil, err
	}
	return &TabLaunch{AgentLaunch: &agents.AgentLaunch{Env: l.Env, Args: l.Args, Strip: l.Strip, ModelInConfig: l.ModelInConfig}, Generation: reg.Generation}, nil
}

// ReleaseTab = releaseTab(kind, tabId, generation?)；generation<0 = 不指定
func (s *Service) ReleaseTab(kind, tabID string, generation int) {
	s.rt.tabs.Remove(kind, tabID, generation)
}

// ReleaseAgent = releaseAgent(kind, tabId)
func (s *Service) ReleaseAgent(kind, tabID string) {
	if err := os.RemoveAll(s.AgentDir(kind, tabID)); err != nil {
		s.logger.Warn("gateway agent dir cleanup failed", err)
	}
}

// OfficialEnv = officialEnv(env)
func (s *Service) OfficialEnv(env *u.Obj) *u.Obj {
	st := s.rt.proc.GetStatus()
	url := ""
	if st.State == "running" {
		url = st.URL
	} else {
		url = s.configuredURL()
	}
	if url == "" {
		return env
	}
	tokens := []string{}
	view := s.Store.View()
	for _, c := range config.ClientIDs {
		if t, ok := view.ClientToken(c); ok && t != "" {
			tokens = append(tokens, t)
		}
	}
	return agents.StripGatewayLeftovers(env, url, tokens)
}
