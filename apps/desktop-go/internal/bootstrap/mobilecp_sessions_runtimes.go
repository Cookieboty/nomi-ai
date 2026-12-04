package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ---- 底座查询、切换与新建会话 ----

func normalizeRequestedBackend(backend string) string {
	b := strings.TrimSpace(backend)
	if b == "" || strings.EqualFold(b, "nomi") {
		return "api"
	}
	return b
}

func (m *mobilecpSessionSource) availableProjects() []mobilecp.ProjectOption {
	if m.projects == nil {
		return []mobilecp.ProjectOption{}
	}
	views := m.projects.List()
	out := make([]mobilecp.ProjectOption, 0, len(views))
	for _, v := range views {
		if m.projects.Roots(v.ID).Empty() {
			continue
		}
		out = append(out, mobilecp.ProjectOption{
			ID:     v.ID,
			Name:   v.Name,
			Folder: filepath.Base(v.Primary),
		})
	}
	return out
}

func (m *mobilecpSessionSource) resolveRequiredProject(projectID string) (string, error) {
	if m.projects == nil {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "电脑端尚未配置项目目录")
	}
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		if m.projects.Roots(projectID).Empty() {
			return "", mobilecp.NewError(mobilecp.CodeBadInput, "所选项目不可用，请重新选择")
		}
		return projectID, nil
	}
	projs := m.availableProjects()
	switch len(projs) {
	case 0:
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "电脑端尚未添加可用项目文件夹，请先在电脑端添加项目")
	case 1:
		return projs[0].ID, nil
	default:
		return "", mobilecp.NewError(mobilecp.CodeBadInput, "请先选择一个项目文件夹")
	}
}

func mapRuntimeChoices(choices []mainchat.RuntimeChoice, hasAvailableProjects bool) []mobilecp.RuntimeOption {
	out := make([]mobilecp.RuntimeOption, 0, len(choices))
	for _, c := range choices {
		opt := mobilecp.RuntimeOption{
			ID:              c.ID,
			Available:       c.Available,
			RequiresProject: c.RequiresProject,
			InteractiveOnly: builtin.InteractiveOnly(c.ID),
			Status:          c.Status,
			Detail:          c.Detail,
		}
		if c.Status == "no-project" {
			opt.RequiresProject = true
			if hasAvailableProjects {
				opt.Available = true
				opt.Status = "ready"
				opt.Detail = ""
			} else {
				opt.Available = false
				opt.LockedReason = "电脑端尚未添加可用项目文件夹，请先在电脑端添加项目"
			}
		}
		out = append(out, opt)
	}
	return out
}

func (m *mobilecpSessionSource) hasConvHistory(cid string) bool {
	if m.store == nil {
		return false
	}
	if msgs, err := m.store.Messages(cid, 1); err == nil && len(msgs) > 0 {
		return true
	}
	if m.store.IsManaged(cid) {
		if doc, err := m.store.ReadManaged(cid); err == nil && len(doc.State.History) > 0 {
			return true
		}
	}
	return false
}

// Runtimes：查询新建会话或指定会话可用的执行底座与已授权项目。
func (m *mobilecpSessionSource) Runtimes(ctx context.Context, sessionID string) (mobilecp.SessionRuntimes, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionRuntimes{}, err
	}
	if m.runtimes == nil {
		return mobilecp.SessionRuntimes{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
	}
	projs := m.availableProjects()
	hasProjs := len(projs) > 0
	if sessionID == "" {
		return mobilecp.SessionRuntimes{
			Current:   "api",
			CanSwitch: true,
			Runtimes:  mapRuntimeChoices(m.runtimes.Choices(""), hasProjs),
			Projects:  projs,
		}, nil
	}
	if strings.HasPrefix(sessionID, mobilecpConvPrefix) {
		cid := sessionID[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
		}
		opts := mapRuntimeChoices(m.runtimes.Choices(cid), hasProjs)
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			cur := meta.Backend
			if cur == "" {
				cur = "api"
			}
			return mobilecp.SessionRuntimes{
				SessionID:  sessionID,
				Current:    cur,
				ProjectID:  meta.ProjectID,
				CanSwitch:  false,
				LockReason: "独立 CLI 历史会话不支持中途切换底座，请新建会话",
				Runtimes:   opts,
				Projects:   projs,
			}, nil
		}
		cur := "api"
		busy := false
		if rt, err := m.runtimeState(cid); err == nil {
			if rt.Backend != "" {
				cur = rt.Backend
			}
			busy = rt.Phase == cr.PhaseRunning || rt.Phase == cr.PhasePreparing || rt.Phase == cr.PhaseCanceling || rt.Work.Running || len(rt.Approvals) > 0
		}
		hasHistory := m.hasConvHistory(cid)
		canSwitch := true
		lockReason := ""
		if busy {
			canSwitch = false
			lockReason = "会话正在运行或等待审批，完成后再切换底座"
		} else if hasHistory && builtin.InteractiveOnly(cur) {
			canSwitch = false
			lockReason = "当前底座已有对话记录，不支持中途切换底座，请新建会话"
		}
		if hasHistory {
			for i := range opts {
				if opts[i].ID != cur && opts[i].InteractiveOnly {
					opts[i].Available = false
					opts[i].LockedReason = "仅支持在新建会话或空对话中使用"
				}
			}
		}
		return mobilecp.SessionRuntimes{
			SessionID:  sessionID,
			Current:    cur,
			ProjectID:  meta.ProjectID,
			CanSwitch:  canSwitch,
			LockReason: lockReason,
			Runtimes:   opts,
			Projects:   projs,
		}, nil
	}
	if strings.HasPrefix(sessionID, mobilecpTabPrefix) {
		tid := sessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
		}
		var exists, busy, hasHistory bool
		var curBackend, projectID string
		_ = callOrchSafe(func() {
			exists = orch.HasTab(tid)
			if !exists {
				return
			}
			hasHistory = len(orch.TabMessages(tid)) > 0
			items, _ := orch.ListTabs().Get("tabs").([]any)
			for _, x := range items {
				o, _ := x.(*util.Obj)
				if o != nil && util.Str(o.Get("id")) == tid {
					curBackend = util.Str(o.Get("backend"))
					projectID = util.Str(o.Get("projectId"))
					st := util.Str(o.Get("status"))
					busy = st == "running" || st == "queued"
					break
				}
			}
		})
		if !exists {
			return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
		}
		opts := mapRuntimeChoices(m.runtimes.Choices(""), hasProjs)
		canSwitch := true
		lockReason := ""
		if busy || m.pendingPermissions(tid) > 0 {
			canSwitch = false
			lockReason = "会话正在运行或等待审批，完成后再切换底座"
		} else if hasHistory && builtin.InteractiveOnly(curBackend) {
			canSwitch = false
			lockReason = "当前底座已有对话记录，不支持中途切换底座，请新建会话"
		}
		for i := range opts {
			if opts[i].ID == "api" {
				opts[i].Available = false
				opts[i].LockedReason = "独立 CLI 标签不支持切回内置对话，请新建会话"
			} else if hasHistory && opts[i].ID != curBackend && opts[i].InteractiveOnly {
				opts[i].Available = false
				opts[i].LockedReason = "仅支持在新建会话或空对话中使用"
			}
		}
		return mobilecp.SessionRuntimes{
			SessionID:  sessionID,
			Current:    curBackend,
			ProjectID:  projectID,
			CanSwitch:  canSwitch,
			LockReason: lockReason,
			Runtimes:   opts,
			Projects:   projs,
		}, nil
	}
	return mobilecp.SessionRuntimes{}, mobilecp.ErrSessionNotFound
}

// SwitchRuntime：切换指定会话的执行底座，并在需要时一次性绑定项目目录。
func (m *mobilecpSessionSource) SwitchRuntime(ctx context.Context, sessionID, backend, projectID string) (mobilecp.SessionSummary, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if m.runtimes == nil {
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
	}
	if strings.HasPrefix(sessionID, mobilecpConvPrefix) {
		cid := sessionID[len(mobilecpConvPrefix):]
		meta, preview, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		if isLegacyCLIMirror(meta, isManaged) {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "独立 CLI 历史会话不支持中途切换底座，请新建会话")
		}
		target := normalizeRequestedBackend(backend)
		choice, found := findChoice(m.runtimes.Choices(cid), target)
		if !found {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+target)
		}
		if !choice.Available && choice.Status != "no-project" {
			msg := choice.Detail
			if msg == "" {
				msg = "该底座当前不可用，请先在电脑端完成配置"
			}
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
		}
		if strings.TrimSpace(meta.ProjectID) == "" && (choice.RequiresProject || projectID != "") {
			var resolvedProj string
			var err error
			if choice.RequiresProject {
				resolvedProj, err = m.resolveRequiredProject(projectID)
			} else if projectID != "" {
				resolvedProj, err = m.resolveRequiredProject(projectID)
			}
			if err != nil {
				return mobilecp.SessionSummary{}, err
			}
			if resolvedProj != "" {
				if !isManaged {
					if m.store != nil {
						if _, rwErr := m.store.RewriteMetas(func(mm map[string]any) bool {
							if mm["id"] == cid {
								if cur, _ := mm["projectId"].(string); strings.TrimSpace(cur) == "" {
									mm["projectId"] = resolvedProj
									return true
								}
							}
							return false
						}); rwErr != nil {
							return mobilecp.SessionSummary{}, rwErr
						}
					}
				} else {
					if bindErr := m.runtimes.BindProjectIfUnset(cid, resolvedProj); bindErr != nil {
						return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, bindErr.Error())
					}
				}
			}
		}
		if !isManaged {
			if err := m.runtimes.AdoptWithOptions(cid, target, true, mainchat.SwitchOptions{}); err != nil {
				if errors.Is(err, convstore.ErrMigrationBlocked) {
					return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, "该历史会话包含旧版特殊记录，请先在电脑端发一条消息或新建会话")
				}
				return mobilecp.SessionSummary{}, err
			}
		} else {
			st, err := m.runtimeState(cid)
			if err != nil {
				return mobilecp.SessionSummary{}, err
			}
			if isAutoAbandonable(st) {
				gen := st.Generation
				if resErr := m.runtimes.Resolve(cid, "abandon", true, &gen); resErr == nil {
					if nextSt, stErr := m.runtimeState(cid); stErr == nil {
						st = nextSt
					}
				}
			}
			if st.Phase == cr.PhaseRunning || st.Phase == cr.PhasePreparing || st.Phase == cr.PhaseCanceling || len(st.Approvals) > 0 {
				return mobilecp.SessionSummary{}, runtimeBusyErr("会话正在运行或等待审批，完成后再切换底座")
			}
			if st.Backend != target {
				gen := st.Generation
				if _, swErr := m.runtimes.Switch(ctx, cid, mainchat.SwitchOptions{
					Backend:            target,
					Confirm:            true,
					ConfirmUnsafe:      true,
					ExpectedGeneration: &gen,
				}); swErr != nil {
					return mobilecp.SessionSummary{}, swErr
				}
			}
		}
		m.notifyConvChanged(cid)
		pid, pname := m.resolveProjectName(meta.ProjectID, meta.Cwd)
		sum := mobilecp.SessionSummary{
			ID:          sessionID,
			Kind:        mobilecp.KindConversation,
			Title:       conversationTitle(meta, preview),
			Status:      mobilecp.StatusIdle,
			Backend:     target,
			ProjectID:   pid,
			ProjectName: pname,
			UpdatedAt:   meta.UpdatedAt,
		}
		if rt, err := m.runtimeState(cid); err == nil {
			sum.Status = runtimeStatus(rt)
			sum.PendingApprovals = convPendingApprovalCount(rt)
			if rt.Backend != "" {
				sum.Backend = rt.Backend
			}
		}
		return sum, nil
	}
	if strings.HasPrefix(sessionID, mobilecpTabPrefix) {
		tid := sessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		target := strings.TrimSpace(backend)
		if target == "" || strings.EqualFold(target, "nomi") || strings.EqualFold(target, "api") {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "独立 CLI 标签不支持切回内置对话，请新建会话")
		}
		choice, found := findChoice(m.runtimes.Choices(""), target)
		if !found {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+target)
		}
		if !choice.Available && choice.Status != "no-project" {
			msg := choice.Detail
			if msg == "" {
				msg = "该底座当前不可用，请先在电脑端完成配置"
			}
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
		}
		var exists bool
		var updated *util.Obj
		if err := callOrchSafe(func() {
			exists = orch.HasTab(tid)
			if !exists {
				return
			}
			if projectID != "" {
				if _, pErr := m.resolveRequiredProject(projectID); pErr != nil {
					panic(pErr)
				}
				orch.SetTabProject(tid, projectID, true)
			}
			updated = orch.SetTabBackend(tid, target)
		}); err != nil {
			var pe *mobilecp.Error
			if errors.As(err, &pe) {
				return mobilecp.SessionSummary{}, pe
			}
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
		}
		if !exists {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		sum := mobilecp.SessionSummary{
			ID:      sessionID,
			Kind:    mobilecp.KindAgentTab,
			Status:  mobilecp.StatusIdle,
			Backend: target,
		}
		if updated != nil {
			sum.Title = util.Str(updated.Get("title"))
			sum.Status = tabStatus(updated, orch)
			if b := util.Str(updated.Get("backend")); b != "" {
				sum.Backend = b
			}
			pid, pname := m.resolveProjectName(util.Str(updated.Get("projectId")), util.Str(updated.Get("cwd")))
			sum.ProjectID = pid
			sum.ProjectName = pname
			if ua, ok := util.Num(updated.Get("updatedAt")); ok {
				sum.UpdatedAt = int64(ua)
			}
			sum.PendingApprovals = orch.PendingPermissions(tid)
		}
		return sum, nil
	}
	return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
}

// CreateSession：在电脑端新建一个托管会话并绑定指定底座与项目。
func (m *mobilecpSessionSource) CreateSession(ctx context.Context, backend, projectID, title string) (mobilecp.SessionSummary, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if m.store == nil || m.runtimes == nil {
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端会话存储或运行时未就绪")
	}
	target := normalizeRequestedBackend(backend)
	choice, found := findChoice(m.runtimes.Choices(""), target)
	if !found {
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "未知的执行底座: "+target)
	}
	if !choice.Available {
		msg := choice.Detail
		if msg == "" {
			msg = "该底座当前不可用，请先在电脑端完成配置"
		}
		return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeUnavailable, msg)
	}
	resolvedProj := ""
	if choice.RequiresProject {
		var err error
		resolvedProj, err = m.resolveRequiredProject(projectID)
		if err != nil {
			return mobilecp.SessionSummary{}, err
		}
	} else if strings.TrimSpace(projectID) != "" {
		var err error
		resolvedProj, err = m.resolveRequiredProject(projectID)
		if err != nil {
			return mobilecp.SessionSummary{}, err
		}
	}
	now := time.Now().UnixMilli()
	cid := newPhoneConvID(now)
	metaMap := map[string]any{
		"id":        cid,
		"backend":   "nomi",
		"createdAt": now,
		"updatedAt": now,
	}
	if title != "" {
		metaMap["name"] = title
	}
	if resolvedProj != "" {
		metaMap["projectId"] = resolvedProj
	}
	metaBytes, err := json.Marshal(metaMap)
	if err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if _, err := m.store.Put(metaBytes, []json.RawMessage{}, nil); err != nil {
		return mobilecp.SessionSummary{}, err
	}
	if err := m.runtimes.AdoptWithOptions(cid, target, true, mainchat.SwitchOptions{}); err != nil {
		_ = m.store.Delete(cid)
		return mobilecp.SessionSummary{}, err
	}
	m.notifyConvChanged(cid)
	pid, pname := m.resolveProjectName(resolvedProj, "")
	meta := convMetaInfo{ID: cid, Name: title, Backend: target, UpdatedAt: now, ProjectID: resolvedProj}
	return mobilecp.SessionSummary{
		ID:          mobilecpConvPrefix + cid,
		Kind:        mobilecp.KindConversation,
		Title:       conversationTitle(meta, ""),
		Status:      mobilecp.StatusIdle,
		Backend:     target,
		ProjectID:   pid,
		ProjectName: pname,
		UpdatedAt:   now,
	}, nil
}

func findChoice(choices []mainchat.RuntimeChoice, id string) (mainchat.RuntimeChoice, bool) {
	for _, c := range choices {
		if c.ID == id {
			return c, true
		}
	}
	return mainchat.RuntimeChoice{}, false
}

func newPhoneConvID(now int64) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "conv_" + strconv.FormatInt(now, 10) + "_" + hex.EncodeToString(b[:])
}
