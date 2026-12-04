package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func (m *mobilecpSessionSource) SetSessionModel(ctx context.Context, req mobilecp.SetSessionModelReq) (mobilecp.SessionModelState, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionModelState{}, err
	}
	if strings.HasPrefix(req.SessionID, mobilecpConvPrefix) {
		if m.runtimes == nil {
			return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
		}
		cid := req.SessionID[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		if isLegacyCLIMirror(meta, isManaged) {
			return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, "独立 CLI 历史会话不支持在手机端修改模型")
		}
		prevBackend := "api"
		var curGen uint64
		var curModel, curEffort, curSource string
		var isBusy bool
		if isManaged {
			st, err := m.runtimeState(cid)
			if err != nil {
				return mobilecp.SessionModelState{}, err
			}
			isBusy = isStreamingPhase(st.Phase) || st.Work.Running || len(st.Approvals) > 0 || len(m.pendingQuestionsForSession(req.SessionID)) > 0
			if !isBusy && isAutoAbandonable(st) {
				gen := st.Generation
				if resErr := m.runtimes.Resolve(cid, "abandon", true, &gen); resErr == nil {
					if nextSt, stErr := m.runtimeState(cid); stErr == nil {
						st = nextSt
					}
				}
			}
			curGen = st.Generation
			if st.Backend != "" && st.Backend != "nomi" {
				prevBackend = st.Backend
			}
			curModel = st.Model
			curEffort = st.Effort
			curSource = st.Source
		} else {
			if meta.Backend != "" && meta.Backend != "nomi" {
				prevBackend = meta.Backend
			}
			curModel = meta.ModelOverride
			curEffort = meta.ReasoningEffort
			curSource = meta.CliSource
		}
		targetBackend := prevBackend
		if req.Backend != "" {
			targetBackend = normalizeRequestedBackend(req.Backend)
		}
		if targetBackend == "" || targetBackend == "nomi" {
			targetBackend = "api"
		}
		sameBackend := targetBackend == prevBackend

		if isManaged && isBusy && !(sameBackend && targetBackend == "api") {
			return mobilecp.SessionModelState{}, runtimeBusyErr("会话正在运行或等待审批，完成后再切换底座或模型")
		}

		if targetBackend != "api" {
			choices := m.runtimes.Choices(cid)
			var choice mainchat.RuntimeChoice
			var found bool
			if !sameBackend || len(choices) > 0 {
				choice, found = findChoice(choices, targetBackend)
				if !sameBackend {
					if !found {
						return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+targetBackend)
					}
					if !choice.Available && choice.Status != "no-project" {
						msg := choice.Detail
						if msg == "" {
							msg = "该底座当前不可用，请先在电脑端完成配置"
						}
						return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
					}
				}
			}
			if strings.TrimSpace(req.ProjectID) != "" || (!sameBackend && found && choice.RequiresProject && strings.TrimSpace(meta.ProjectID) == "") {
				resolvedProj, pErr := m.resolveRequiredProject(req.ProjectID)
				if pErr != nil {
					return mobilecp.SessionModelState{}, pErr
				}
				if resolvedProj != "" && resolvedProj != strings.TrimSpace(meta.ProjectID) {
					if err := m.applyConvProject(ctx, cid, isManaged, resolvedProj); err != nil {
						return mobilecp.SessionModelState{}, err
					}
					if isManaged {
						if st, stErr := m.runtimeState(cid); stErr == nil {
							curGen = st.Generation
						}
					}
				}
			}
		} else if strings.TrimSpace(req.ProjectID) != "" {
			resolvedProj, pErr := m.resolveRequiredProject(req.ProjectID)
			if pErr != nil {
				return mobilecp.SessionModelState{}, pErr
			}
			if resolvedProj != "" && resolvedProj != strings.TrimSpace(meta.ProjectID) && !isBusy {
				if err := m.applyConvProject(ctx, cid, isManaged, resolvedProj); err != nil {
					return mobilecp.SessionModelState{}, err
				}
				if isManaged {
					if st, stErr := m.runtimeState(cid); stErr == nil {
						curGen = st.Generation
					}
				}
			}
		}

		// 目标模型 / 思考深度计算与钳制
		nextModel := strings.TrimSpace(req.Model)
		if nextModel == "" && sameBackend {
			nextModel = curModel
		}
		if nextModel == "cli-default" || nextModel == "chat-route" {
			nextModel = ""
		}
		nextSource := strings.TrimSpace(req.Source)
		if nextSource == "" && sameBackend {
			nextSource = curSource
		}
		if nextSource == "" && targetBackend != "api" {
			nextSource = m.defaultSourceForBackend(targetBackend)
		}
		wantEffort := strings.TrimSpace(req.Effort)
		if wantEffort == "" && sameBackend {
			wantEffort = curEffort
		}

		if targetBackend == "api" {
			opts, defRef := m.gatewayModelOptions()
			if nextModel != "" && m.gatewaySvc != nil {
				patch := util.NewObj("models", util.NewObj("main", nextModel))
				if _, gErr := catchErr(func() struct{} {
					if err := m.gatewaySvc.SetAssignmentFor("nomi", patch); err != nil {
						panic(util.JSError{Name: "Error", Message: err.Error()})
					}
					return struct{}{}
				}); gErr != nil {
					return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, gErr.Error())
				}
			}
			effectiveRef := nextModel
			if effectiveRef == "" {
				effectiveRef = defRef
			}
			for _, o := range opts {
				if o.ID == effectiveRef {
					wantEffort = clampEffortToSupported(wantEffort, o.Efforts, o.DefaultEffort)
					break
				}
			}
			if !sameBackend {
				swOpts := mainchat.SwitchOptions{
					Backend:            "api",
					Model:              "",
					Effort:             wantEffort,
					Confirm:            true,
					ConfirmUnsafe:      true,
					ExpectedGeneration: &curGen,
				}
				if !isManaged {
					if err := m.runtimes.AdoptWithOptions(cid, "api", true, swOpts); err != nil {
						return mobilecp.SessionModelState{}, err
					}
				} else {
					if _, err := m.runtimes.Switch(ctx, cid, swOpts); err != nil {
						return mobilecp.SessionModelState{}, err
					}
				}
			} else if !isManaged {
				if m.store != nil {
					_, _ = m.store.RewriteMetas(func(mm map[string]any) bool {
						if mm["id"] != cid {
							return false
						}
						delete(mm, "modelOverride")
						if wantEffort != "" {
							mm["reasoningEffort"] = wantEffort
						} else {
							delete(mm, "reasoningEffort")
						}
						return true
					})
				}
				_ = m.runtimes.AdoptWithOptions(cid, "api", true, mainchat.SwitchOptions{
					Backend:       "api",
					Effort:        wantEffort,
					Confirm:       true,
					ConfirmUnsafe: true,
				})
			} else if !isBusy {
				_, _ = m.runtimes.Switch(ctx, cid, mainchat.SwitchOptions{
					Backend:            "api",
					Model:              "",
					Effort:             wantEffort,
					Confirm:            true,
					ConfirmUnsafe:      true,
					ExpectedGeneration: &curGen,
				})
			}
			if mv, ok := m.runtimes.(mainchatModelView); ok {
				var effortPtr *string
				if wantEffort != "" {
					e := wantEffort
					effortPtr = &e
				}
				_ = mv.UpdateMeta(cid, mainchat.ManagedMetaPatch{
					ReasoningEffortSet: true,
					ReasoningEffort:    effortPtr,
				})
			}
		} else {
			if req.Model == "cli-default" {
				nextModel = "cli-default"
			}
			models, defModelID, _ := m.cliModelOptions(targetBackend, nextSource, false)
			checkModel := nextModel
			if checkModel == "" || checkModel == "cli-default" {
				checkModel = defModelID
			}
			for _, o := range models {
				if o.ID == checkModel {
					if o.LockedAuto {
						wantEffort = ""
					} else if len(o.Efforts) > 0 {
						wantEffort = clampEffortToSupported(wantEffort, o.Efforts, o.DefaultEffort)
					} else {
						wantEffort = ""
					}
					break
				}
			}
			swOpts := mainchat.SwitchOptions{
				Backend:            targetBackend,
				Source:             nextSource,
				Model:              nextModel,
				Effort:             wantEffort,
				AccountID:          strings.TrimSpace(req.AccountID),
				Confirm:            true,
				ConfirmUnsafe:      true,
				ExpectedGeneration: &curGen,
			}
			if !isManaged {
				if err := m.runtimes.AdoptWithOptions(cid, targetBackend, true, swOpts); err != nil {
					if errors.Is(err, convstore.ErrMigrationBlocked) {
						return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeUnavailable, "该历史会话包含旧版特殊记录，请先在电脑端发一条消息或新建会话")
					}
					return mobilecp.SessionModelState{}, err
				}
			} else {
				if _, err := m.runtimes.Switch(ctx, cid, swOpts); err != nil {
					return mobilecp.SessionModelState{}, err
				}
			}
		}
		m.notifyConvChanged(cid)
		m.emitConvSnapshot(req.SessionID)
		res, err := m.ModelCatalog(ctx, mobilecp.SessionModelCatalogReq{SessionID: req.SessionID})
		if err != nil {
			return mobilecp.SessionModelState{}, err
		}
		return res.State, nil
	}

	if strings.HasPrefix(req.SessionID, mobilecpTabPrefix) {
		tid := req.SessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
		}
		if req.ProjectID != "" {
			if _, pErr := m.resolveRequiredProject(req.ProjectID); pErr != nil {
				return mobilecp.SessionModelState{}, pErr
			}
		}
		if _, err := catchErr(func() struct{} {
			if !orch.HasTab(tid) {
				panic(util.JSError{Name: "NotFound", Message: "session not found"})
			}
			if req.ProjectID != "" {
				orch.SetTabProject(tid, req.ProjectID, true)
			}
			if b := strings.TrimSpace(req.Backend); b != "" && b != "api" && b != "nomi" {
				orch.SetTabBackend(tid, b)
			}
			if req.Source != "" {
				orch.SetTabSource(tid, req.Source, nil)
			}
			if req.AccountID != "" {
				if req.AccountID == "default" {
					orch.SetTabAccount(tid, nil)
				} else {
					acc := req.AccountID
					orch.SetTabAccount(tid, &acc)
				}
			}
			if req.Model != "" {
				mArg := req.Model
				if mArg == "cli-default" {
					mArg = ""
				}
				orch.SetTabModel(tid, mArg, req.Source)
			}
			if req.Effort != "" {
				if req.Effort == "default" {
					orch.SetTabReasoningEffort(tid, nil)
				} else {
					orch.SetTabReasoningEffort(tid, req.Effort)
				}
			}
			return struct{}{}
		}); err != nil {
			if strings.Contains(err.Error(), "not found") {
				return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
			}
			return mobilecp.SessionModelState{}, mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
		}
		res, err := m.ModelCatalog(ctx, mobilecp.SessionModelCatalogReq{SessionID: req.SessionID})
		if err != nil {
			return mobilecp.SessionModelState{}, err
		}
		return res.State, nil
	}
	return mobilecp.SessionModelState{}, mobilecp.ErrSessionNotFound
}

func mapQuotaEntries(entries []usage.QuotaEntry) []mobilecp.QuotaEntryView {
	out := make([]mobilecp.QuotaEntryView, 0, len(entries))
	for _, e := range entries {
		if !builtin.WithQuota(e.ID) {
			continue
		}
		wins := make([]mobilecp.QuotaWindowView, 0, len(e.Windows))
		for _, w := range e.Windows {
			expired := w.Expired != nil && *w.Expired
			wins = append(wins, mobilecp.QuotaWindowView{
				ID:            w.ID,
				UsedPercent:   w.UsedPercent,
				WindowMinutes: w.WindowMinutes,
				ResetAt:       w.ResetAt,
				Expired:       expired,
			})
		}
		out = append(out, mobilecp.QuotaEntryView{
			ID:        e.ID,
			Label:     e.Label,
			Status:    e.Status,
			Plan:      e.Plan,
			Auth:      e.Auth,
			UpdatedAt: e.UpdatedAt,
			Stale:     e.Stale,
			Windows:   wins,
		})
	}
	return out
}

func (m *mobilecpSessionSource) ListQuotas(ctx context.Context) ([]mobilecp.QuotaEntryView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.usageSvc == nil {
		return []mobilecp.QuotaEntryView{}, nil
	}
	svc := m.usageSvc()
	if svc == nil {
		return []mobilecp.QuotaEntryView{}, nil
	}
	entries, err := svc.QuotaViewed()
	if err != nil {
		return nil, err
	}
	return mapQuotaEntries(entries), nil
}

func (m *mobilecpSessionSource) RefreshQuota(ctx context.Context, tool string) (mobilecp.QuotaRefreshView, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.QuotaRefreshView{}, err
	}
	if m.usageSvc == nil {
		return mobilecp.QuotaRefreshView{}, mobilecp.NewError(mobilecp.CodeUnavailable, "用量与配额服务未就绪")
	}
	svc := m.usageSvc()
	if svc == nil {
		return mobilecp.QuotaRefreshView{}, mobilecp.NewError(mobilecp.CodeUnavailable, "用量与配额服务未就绪")
	}
	rep, err := svc.RefreshQuota(tool)
	if err != nil {
		return mobilecp.QuotaRefreshView{}, err
	}
	var rawTools struct {
		Tools map[string]mobilecp.QuotaToolRefreshView `json:"tools"`
	}
	if b, jerr := json.Marshal(rep.ToObj()); jerr == nil {
		_ = json.Unmarshal(b, &rawTools)
	}
	return mobilecp.QuotaRefreshView{
		Entries: mapQuotaEntries(rep.Entries),
		Tools:   rawTools.Tools,
	}, nil
}
