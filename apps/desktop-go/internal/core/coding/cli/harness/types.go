package harness

import "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"

// lastTabSettings 记录每个后端最近一次标签页的可继承设置（permissionMode / 模型 / 推理深度 / scope）。
type lastTabSettings struct {
	PermissionMode  string
	ModelOverride   string
	ReasoningEffort string
	ModelScope      string
}

func (s *lastTabSettings) empty() bool {
	return s == nil || (s.PermissionMode == "" && s.ModelOverride == "" && s.ReasoningEffort == "" && s.ModelScope == "")
}

func (s *lastTabSettings) toObj() *util.Obj {
	out := util.NewObj()
	if s == nil {
		return out
	}
	if s.PermissionMode != "" {
		out.Set("permissionMode", s.PermissionMode)
	}
	if s.ModelOverride != "" {
		out.Set("modelOverride", s.ModelOverride)
	}
	if s.ReasoningEffort != "" {
		out.Set("reasoningEffort", s.ReasoningEffort)
	}
	if s.ModelScope != "" {
		out.Set("modelScope", s.ModelScope)
	}
	return out
}

func lastTabSettingsFromObj(o *util.Obj) *lastTabSettings {
	if o == nil {
		return nil
	}
	s := &lastTabSettings{}
	if pm, ok := o.Get("permissionMode").(string); ok {
		s.PermissionMode = pm
	}
	if mo, ok := o.Get("modelOverride").(string); ok {
		s.ModelOverride = mo
	}
	if re, ok := o.Get("reasoningEffort").(string); ok {
		s.ReasoningEffort = re
	}
	if ms, ok := o.Get("modelScope").(string); ok {
		s.ModelScope = ms
	}
	return s
}

// HistorySessionIdentity 表示一个标签页当前或已关闭时关联的原生历史会话标识。
type HistorySessionIdentity struct {
	Backend   string `json:"backend"`
	SessionID string `json:"sessionId"`
}

// ToObj 转换为兼容旧消费方的 *util.Obj（nil 安全）。
func (h *HistorySessionIdentity) ToObj() *util.Obj {
	if h == nil {
		return nil
	}
	return util.NewObj("backend", h.Backend, "sessionId", h.SessionID)
}

// turnContextUsage 记录进行中轮次最近一次上下文用量事件。
type turnContextUsage struct {
	ContextTokens any
	ContextWindow any
	Model         string
}

func (u *turnContextUsage) toObj() *util.Obj {
	if u == nil {
		return nil
	}
	c := util.NewObj("contextTokens", u.ContextTokens)
	if truthy(u.ContextWindow) {
		c.Set("contextWindow", u.ContextWindow)
	}
	if u.Model != "" {
		c.Set("model", u.Model)
	}
	return c
}

// PermissionDefaultsPatch 为 SetPermissionDefaults 的强类型补丁参数，nil 字段保持原值。
type PermissionDefaultsPatch struct {
	DefaultPermissionMode *string
	CodexNetwork          *bool
	AutoApprove           *bool
	AiReview              *bool
	NomiAutoApprove       *bool
}

// HistoryOpenOpts 为 OpenHistorySession 的强类型参数。
type HistoryOpenOpts struct {
	Backend              string
	SessionID            string
	Cwd                  string
	Title                string
	Source               string
	ModelOverride        string
	LastServedRef        string
	AccountID            string
	ReasoningEffort      string
	PermissionMode       string
	PermissionModeSource string
	Messages             []any
}

// HistoryOpenResult 为 OpenHistorySession 的强类型返回值。
type HistoryOpenResult struct {
	Tab    *util.Obj
	Reused bool
}

// RebindDelegationOpts 为 RebindDelegation 的强类型参数。
type RebindDelegationOpts struct {
	CallID         string
	TaskID         string
	Goal           string
	Title          string
	PermissionMode string
	ExpectTaskID   *string
	GithubAccess   bool
	SandboxGrants  []string
}

// TabDelegationOpts 为创建委派标签页时的委派上下文参数。
type TabDelegationOpts struct {
	CallID        string
	Goal          string
	TaskID        string
	ParentTaskID  string
	GithubAccess  bool
	SandboxGrants []string
	ReuseKey      string
}

// SubagentRef 描述父标签页中子代理会话的关联引用（对应标签的 subagentOf）。
type SubagentRef struct {
	TabID   string
	CallID  string
	AgentID string
}

// CreateTabOpts 为 CreateTabWithOpts 的强类型建标签参数。
type CreateTabOpts struct {
	Backend              string
	Source               string
	Cwd                  string
	ProjectID            string
	Title                string
	ModelOverride        string
	ReasoningEffort      string
	PermissionMode       string
	PermissionModeSource string
	AccountID            string
	CliSessionID         string
	LastServedRef        string
	LongContext          *bool
	Activate             *bool
	Messages             []any
	Delegation           *TabDelegationOpts
	Subagent             *SubagentRef
}
