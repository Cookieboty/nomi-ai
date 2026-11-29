package providers

// ProviderService：供应商预设、元信息、状态查询与激活切换。

import (
	"fmt"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/llm"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/providers/protocol"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/aisdk"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Resolved：RoutedLLMRegistry.resolve('chat') 的结果（Model "" = undefined）
type Resolved struct {
	ProviderID string
	Model      *string
}

// RoutedRegistry：ProviderService 用到的 RoutedLLMRegistry 子集
type RoutedRegistry interface {
	Resolve(role string) (Resolved, bool)
	Get(id string) llm.LLMProvider
}

// ServiceOptions：ProviderServiceOptions
type ServiceOptions struct {
	Store       *Store
	EnvEntries  []llm.LLMProviderEntry
	GetRegistry func() RoutedRegistry
	// OverrideID："" = undefined
	OverrideID string
}

// Service：ProviderService
type Service struct{ opts ServiceOptions }

// NewService：new ProviderService(opts)
func NewService(opts ServiceOptions) *Service { return &Service{opts: opts} }

// OnChange：onChange(listener)
func (s *Service) OnChange(l func()) func() { return s.opts.Store.OnChange(l) }

// Presets：PROVIDER_PRESETS
func (s *Service) Presets() []any {
	out := []any{}
	for _, p := range ProviderPresets() {
		out = append(out, p)
	}
	return out
}

// Meta：{ categories, protocols }
func (s *Service) Meta() *u.Obj {
	return u.NewObj("categories", PresetCategoryLabels(), "protocols", protocol.ProtocolLabels())
}

func envName(id string) string {
	pid := id
	if id == "claude" {
		pid = "anthropic"
	}
	name := id
	if p := FindPreset(pid); p != nil {
		if n := prop(p, "name"); !nullish(n) {
			name = jsString(n)
		}
	}
	return name + "（环境变量）"
}

// State：state()
func (s *Service) State() *u.Obj {
	st := s.opts.Store
	usage := st.Usage()
	activeID := st.ActiveProviderID()
	var effective any = undef
	var resolvedModel any = undef
	if s.opts.GetRegistry != nil {
		if reg := s.opts.GetRegistry(); reg != nil {
			if r, ok := reg.Resolve("chat"); ok {
				effective = r.ProviderID
				if r.Model != nil {
					resolvedModel = *r.Model
				}
			}
		}
	}
	effectiveModel := resolvedModel
	if nullish(effectiveModel) && truthy(effective) {
		for _, p := range st.Providers() {
			if strictEq(prop(p, "id"), effective) {
				effectiveModel = prop(p, "defaultModel")
				break
			}
		}
		if nullish(effectiveModel) {
			for _, e := range s.opts.EnvEntries {
				if e.ID == effective {
					effectiveModel = aisdk.EnvProviderConfig(e).DefaultModel
					break
				}
			}
		}
	}
	envs := []any{}
	for _, e := range s.opts.EnvEntries {
		c := aisdk.EnvProviderConfig(e)
		keyless := c.RequiresAPIKey != nil && !*c.RequiresAPIKey
		envs = append(envs, u.NewObj(
			"id", e.ID,
			"name", envName(e.ID),
			"protocol", c.Protocol,
			"baseURL", c.BaseURL,
			"defaultModel", c.DefaultModel,
			"hasKey", e.APIKey != "" || keyless,
			"keyless", keyless,
			"active", strictEq(activeID, e.ID),
			"usage", spreadInto(emptyUsage(), prop(usage, e.ID)),
			"source", "env",
		))
	}
	roles := make([]any, len(ProviderRoles))
	for i, r := range ProviderRoles {
		roles[i] = r
	}
	return u.NewObj(
		"providers", st.List(),
		"envProviders", envs,
		"activeProviderId", activeID,
		"effectiveProviderId", effective,
		"effectiveModel", effectiveModel,
		"routes", st.Routes(),
		"roles", roles,
		"encryption", st.Encryption(),
		"overrideId", strOrUndef(s.opts.OverrideID),
	)
}

func (s *Service) assertKnown(id any) error {
	known := false
	if sid, ok := id.(string); ok {
		known = s.opts.Store.Has(sid)
		for _, e := range s.opts.EnvEntries {
			if e.ID == sid {
				known = true
			}
		}
	}
	if !known {
		return fmt.Errorf("provider '%s' 不存在", jsString(id))
	}
	return nil
}

// SetActive：setActive(id | null, model?)
func (s *Service) SetActive(id any, model any) (*u.Obj, error) {
	if truthy(id) {
		if err := s.assertKnown(id); err != nil {
			return nil, err
		}
	}
	if nullish(id) {
		id = undef
	}
	if err := s.opts.Store.SetActive(id, model); err != nil {
		return nil, err
	}
	return s.State(), nil
}
