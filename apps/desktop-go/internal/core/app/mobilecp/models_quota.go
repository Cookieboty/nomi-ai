package mobilecp

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
)

// ModelOptionView：单个可选模型的轻量视图（绝不含供应商密钥或本机路径）。
type ModelOptionView struct {
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	ProviderID    string   `json:"providerId,omitempty"`
	ProviderName  string   `json:"providerName,omitempty"`
	Description   string   `json:"description,omitempty"`
	Reasoning     bool     `json:"reasoning,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
	Vision        bool     `json:"vision,omitempty"`
	LockedAuto    bool     `json:"lockedAuto,omitempty"`
}

// AccountOptionView：CLI 多账号池的脱敏选项（绝不含目录、凭证或环境变量）。
type AccountOptionView struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Email    string `json:"email,omitempty"`
	Plan     string `json:"plan,omitempty"`
	Active   bool   `json:"active"`
	LoggedIn bool   `json:"loggedIn"`
}

// SessionModelState：会话（或全局默认）当前生效的模型、思考深度、来源与账号态。
type SessionModelState struct {
	SessionID        string   `json:"sessionId,omitempty"`
	Backend          string   `json:"backend"`
	Source           string   `json:"source,omitempty"`
	AvailableSources []string `json:"availableSources,omitempty"`
	Model            string   `json:"model,omitempty"`
	ModelLabel       string   `json:"modelLabel,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	SupportedEfforts []string `json:"supportedEfforts,omitempty"`
	AccountID        string   `json:"accountId,omitempty"`
	CanSwitchModel   bool     `json:"canSwitchModel"`
	LockReason       string   `json:"lockReason,omitempty"`
}

// SessionModelCatalogReq：sessions.modelCatalog 的请求参数。
type SessionModelCatalogReq struct {
	SessionID string `json:"sessionId,omitempty"`
	Backend   string `json:"backend,omitempty"`
	Source    string `json:"source,omitempty"`
	Refresh   bool   `json:"refresh,omitempty"`
}

// SessionModelCatalogResult：sessions.modelCatalog 的返回载荷。
type SessionModelCatalogResult struct {
	State             SessionModelState   `json:"state"`
	Models            []ModelOptionView   `json:"models"`
	DefaultModelID    string              `json:"defaultModelId,omitempty"`
	Accounts          []AccountOptionView `json:"accounts,omitempty"`
	LocalAuthLoggedIn *bool               `json:"localAuthLoggedIn,omitempty"`
	Error             string              `json:"error,omitempty"`
}

// SetSessionModelReq：sessions.setModel 的请求参数。
type SetSessionModelReq struct {
	SessionID string `json:"sessionId"`
	Backend   string `json:"backend,omitempty"`
	Source    string `json:"source,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	AccountID string `json:"accountId,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
}

// QuotaWindowView：单个配额周期或子模型限额池视图。
type QuotaWindowView struct {
	ID            string   `json:"id"`
	UsedPercent   float64  `json:"usedPercent"`
	WindowMinutes *float64 `json:"windowMinutes,omitempty"`
	ResetAt       *float64 `json:"resetAt,omitempty"`
	Expired       bool     `json:"expired,omitempty"`
}

// QuotaEntryView：单个订阅工具（Antigravity / Claude / Codex / Grok）的额度摘要。
type QuotaEntryView struct {
	ID        string            `json:"id"`
	Label     string            `json:"label"`
	Status    string            `json:"status"`
	Plan      string            `json:"plan,omitempty"`
	Auth      string            `json:"auth,omitempty"`
	UpdatedAt *float64          `json:"updatedAt,omitempty"`
	Stale     bool              `json:"stale,omitempty"`
	Windows   []QuotaWindowView `json:"windows"`
}

// QuotaToolRefreshView：单工具刷新状态（与桌面端 ToolRefresh 对齐）。
type QuotaToolRefreshView struct {
	State      string  `json:"state"`
	Reason     string  `json:"reason,omitempty"`
	RetryInSec float64 `json:"retryInSec,omitempty"`
	Stale      bool    `json:"stale,omitempty"`
}

// QuotaRefreshView：quota.refresh 返回载荷。
type QuotaRefreshView struct {
	Entries []QuotaEntryView                `json:"entries"`
	Tools   map[string]QuotaToolRefreshView `json:"tools,omitempty"`
}

// SessionModelController：可选模型与思考深度控制接口。
type SessionModelController interface {
	ModelCatalog(ctx context.Context, req SessionModelCatalogReq) (SessionModelCatalogResult, error)
	SetSessionModel(ctx context.Context, req SetSessionModelReq) (SessionModelState, error)
}

// QuotaSource：可选订阅配额读取与刷新接口。
type QuotaSource interface {
	ListQuotas(ctx context.Context) ([]QuotaEntryView, error)
	RefreshQuota(ctx context.Context, tool string) (QuotaRefreshView, error)
}

type quotaRefreshParams struct {
	Tool string `json:"tool,omitempty"`
}

var (
	absUnixPathRe = regexp.MustCompile(`/(?:Users|home|var|tmp|opt|etc|Applications|Library)/[^\s"'` + "`" + `<>]+`)
	absWinPathRe  = regexp.MustCompile(`[A-Za-z]:\\[^\s"'` + "`" + `<>]+`)
	apiKeyLeakRe  = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}`)
)

// sanitizeErrorText 清洗报错文案中的本机绝对路径与潜在 Key 片段，避免通过 mobilecp 泄漏。
func sanitizeErrorText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = absUnixPathRe.ReplaceAllString(s, "[path]")
	s = absWinPathRe.ReplaceAllString(s, "[path]")
	s = apiKeyLeakRe.ReplaceAllString(s, "[redacted]")
	return clipText(s, 360)
}

func (s *Service) doModelCatalog(ctx context.Context, raw json.RawMessage) (any, error) {
	var in SessionModelCatalogReq
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errCode(CodeBadInput, "bad params")
		}
	}
	in.SessionID = strings.TrimSpace(in.SessionID)
	in.Backend = strings.TrimSpace(in.Backend)
	in.Source = strings.TrimSpace(in.Source)
	if in.SessionID != "" {
		if err := requireSessionID(in.SessionID); err != nil {
			return nil, err
		}
	}
	if len(in.Backend) > 64 || len(in.Source) > 32 {
		return nil, errCode(CodeBadInput, "invalid backend or source")
	}
	if in.Source != "" && in.Source != "local" && in.Source != "official" && in.Source != "thirdParty" {
		return nil, errCode(CodeBadInput, "invalid source")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ctl, ok := src.(SessionModelController)
	if !ok {
		return nil, errCode(CodeUnavailable, "model selection is not available")
	}
	res, err := ctl.ModelCatalog(ctx, in)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	return sanitizeModelCatalogResult(res), nil
}

func (s *Service) doSetModel(ctx context.Context, raw json.RawMessage) (any, error) {
	var in SetSessionModelReq
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	in.SessionID = strings.TrimSpace(in.SessionID)
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	in.Backend = strings.TrimSpace(in.Backend)
	in.Source = strings.TrimSpace(in.Source)
	in.Model = strings.TrimSpace(in.Model)
	in.Effort = strings.TrimSpace(in.Effort)
	in.AccountID = strings.TrimSpace(in.AccountID)
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if len(in.Backend) > 64 || len(in.Source) > 32 || len(in.Model) > 200 || len(in.Effort) > 32 || len(in.AccountID) > 128 || len(in.ProjectID) > 128 {
		return nil, errCode(CodeBadInput, "parameter too long")
	}
	if in.Source != "" && in.Source != "local" && in.Source != "official" && in.Source != "thirdParty" {
		return nil, errCode(CodeBadInput, "invalid source")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ctl, ok := src.(SessionModelController)
	if !ok {
		return nil, errCode(CodeUnavailable, "model selection is not available")
	}
	st, err := ctl.SetSessionModel(ctx, in)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{"state": sanitizeModelState(st)}, nil
}

func (s *Service) doQuotaList(ctx context.Context) (any, error) {
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	qs, ok := src.(QuotaSource)
	if !ok {
		return nil, errCode(CodeUnavailable, "quota is not available")
	}
	entries, err := qs.ListQuotas(ctx)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{"entries": sanitizeQuotaEntries(entries)}, nil
}

func (s *Service) doQuotaRefresh(ctx context.Context, raw json.RawMessage) (any, error) {
	var in quotaRefreshParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errCode(CodeBadInput, "bad params")
		}
	}
	tool := strings.TrimSpace(in.Tool)
	if tool != "" && !builtin.WithQuota(tool) {
		return nil, errCode(CodeBadInput, "unsupported quota tool")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	qs, ok := src.(QuotaSource)
	if !ok {
		return nil, errCode(CodeUnavailable, "quota is not available")
	}
	rep, err := qs.RefreshQuota(ctx, tool)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	out := QuotaRefreshView{
		Entries: sanitizeQuotaEntries(rep.Entries),
	}
	if len(rep.Tools) > 0 {
		out.Tools = make(map[string]QuotaToolRefreshView, len(rep.Tools))
		for k, v := range rep.Tools {
			out.Tools[clipText(k, 32)] = QuotaToolRefreshView{
				State:      clipText(v.State, 32),
				Reason:     clipText(v.Reason, 64),
				RetryInSec: v.RetryInSec,
				Stale:      v.Stale,
			}
		}
	}
	return out, nil
}

func sanitizeEfforts(efforts []string) []string {
	if len(efforts) == 0 {
		return nil
	}
	out := make([]string, 0, len(efforts))
	for _, e := range efforts {
		e = strings.TrimSpace(e)
		if e == "" || strings.EqualFold(e, "off") || strings.EqualFold(e, "none") {
			continue
		}
		out = append(out, clipText(e, 32))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeModelState(st SessionModelState) SessionModelState {
	sources := make([]string, 0, len(st.AvailableSources))
	for _, src := range st.AvailableSources {
		if s := clipText(strings.TrimSpace(src), 32); s != "" {
			sources = append(sources, s)
		}
	}
	return SessionModelState{
		SessionID:        clipText(st.SessionID, 128),
		Backend:          clipText(st.Backend, 64),
		Source:           clipText(st.Source, 32),
		AvailableSources: sources,
		Model:            clipText(st.Model, 200),
		ModelLabel:       clipText(st.ModelLabel, 160),
		Effort:           clipText(st.Effort, 32),
		SupportedEfforts: sanitizeEfforts(st.SupportedEfforts),
		AccountID:        clipText(st.AccountID, 128),
		CanSwitchModel:   st.CanSwitchModel,
		LockReason:       sanitizeErrorText(st.LockReason),
	}
}

const maxCatalogModels = 320

func sanitizeModelCatalogResult(res SessionModelCatalogResult) SessionModelCatalogResult {
	limit := len(res.Models)
	if limit > maxCatalogModels {
		limit = maxCatalogModels
	}
	models := make([]ModelOptionView, 0, limit)
	for _, m := range res.Models[:limit] {
		models = append(models, ModelOptionView{
			ID:            clipText(m.ID, 128),
			Label:         clipText(m.Label, 100),
			ProviderID:    clipText(m.ProviderID, 64),
			ProviderName:  clipText(m.ProviderName, 80),
			Description:   clipText(sanitizeErrorText(m.Description), 80),
			Reasoning:     m.Reasoning,
			Efforts:       sanitizeEfforts(m.Efforts),
			DefaultEffort: clipText(m.DefaultEffort, 32),
			Vision:        m.Vision,
			LockedAuto:    m.LockedAuto,
		})
	}
	var accounts []AccountOptionView
	if len(res.Accounts) > 0 {
		accounts = make([]AccountOptionView, 0, len(res.Accounts))
		for _, a := range res.Accounts {
			accounts = append(accounts, AccountOptionView{
				ID:       clipText(a.ID, 128),
				Label:    clipText(a.Label, 120),
				Email:    clipText(a.Email, 160),
				Plan:     clipText(a.Plan, 48),
				Active:   a.Active,
				LoggedIn: a.LoggedIn,
			})
		}
	}
	return SessionModelCatalogResult{
		State:             sanitizeModelState(res.State),
		Models:            models,
		DefaultModelID:    clipText(res.DefaultModelID, 200),
		Accounts:          accounts,
		LocalAuthLoggedIn: res.LocalAuthLoggedIn,
		Error:             sanitizeErrorText(res.Error),
	}
}

func sanitizeQuotaEntries(entries []QuotaEntryView) []QuotaEntryView {
	out := make([]QuotaEntryView, 0, len(entries))
	for _, e := range entries {
		wins := make([]QuotaWindowView, 0, len(e.Windows))
		for _, w := range e.Windows {
			wins = append(wins, QuotaWindowView{
				ID:            clipText(w.ID, 96),
				UsedPercent:   w.UsedPercent,
				WindowMinutes: w.WindowMinutes,
				ResetAt:       w.ResetAt,
				Expired:       w.Expired,
			})
		}
		out = append(out, QuotaEntryView{
			ID:        clipText(e.ID, 32),
			Label:     clipText(e.Label, 64),
			Status:    clipText(e.Status, 32),
			Plan:      clipText(e.Plan, 48),
			Auth:      clipText(e.Auth, 32),
			UpdatedAt: e.UpdatedAt,
			Stale:     e.Stale,
			Windows:   wins,
		})
	}
	return out
}
