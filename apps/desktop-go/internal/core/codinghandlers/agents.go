package codinghandlers

// agents.*：AgentProgressService（进度监视）。

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/agents"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Agents = AgentProgressService 的公开面（线程安全，无需持 GIL 调用）
type Agents interface {
	State() *util.Obj
	ScanNow() (*util.Obj, error)
	SetSettings(patch any) (*util.Obj, error)
}

var _ Agents = (*agents.Service)(nil)

// RegisterAgents 挂上 agents.state / agents.scan / agents.setSettings（getter 返回 nil = UNAVAILABLE）
func RegisterAgents(r *contract.Router, get func() Agents) {
	ag := func() Agents { return need(get, "agents") }
	contract.CallTyped(r, gen.ProcAgentsState, plainFn(func(gen.AgentsStateInputT) (gen.AgentsStateOutputT, error) {
		return contract.Transcode[gen.AgentsStateOutputT](ag().State())
	}))
	contract.CallTyped(r, gen.ProcAgentsScan, plainFn(func(gen.AgentsScanInputT) (gen.AgentsScanOutputT, error) {
		v, err := ag().ScanNow()
		throwIf(err)
		return contract.Transcode[gen.AgentsScanOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcAgentsSetSettings, plainFn(func(in gen.AgentsSetSettingsInputT) (gen.AgentsSetSettingsOutputT, error) {
		v, err := ag().SetSettings(structToObj(in))
		throwIf(err)
		return contract.Transcode[gen.AgentsSetSettingsOutputT](v)
	}))
}
