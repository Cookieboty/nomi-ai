package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Send：手机说一句话。
//   - 对话：
//     1) 非托管 CLI 侧栏镜像：按需通过编排器 OpenHistorySession 恢复标签并转发；
//     2) 未托管 Nomi 对话：自动以 "api" 接管为托管运行时后发送；
//     3) 已托管对话：若处于可安全放弃的失败/中断态则自动 Resolve("abandon")；遇到 ErrStaleBinding 自动 Switch 刷新一次。
//   - 标签：SendTab(userInitiated = true)，与用户在标签里按发送一样（接管 Nomi 的委派标签也走这一条）。
func (m *mobilecpSessionSource) Send(ctx context.Context, id, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			tid, err := m.ensureMirrorTab(cid, meta)
			if err != nil {
				return err
			}
			return m.sendToTab(tid, text)
		}
		if m.runtimes == nil {
			return mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		st, err := m.runtimeState(cid)
		if err != nil {
			if !isManaged && (errors.Is(err, os.ErrNotExist) || errors.Is(err, convstore.ErrNotFound)) {
				adoptErr := m.runtimes.AdoptWithOptions(cid, "api", true, mainchat.SwitchOptions{})
				if adoptErr != nil {
					if errors.Is(adoptErr, convstore.ErrMigrationBlocked) {
						return mobilecp.NewError(mobilecp.CodeUnavailable, "该历史会话包含旧版特殊记录，请先在电脑端发一条消息或新建会话")
					}
					return adoptErr
				}
				m.notifyConvChanged(cid)
				st, err = m.runtimeState(cid)
			}
			if err != nil {
				return err
			}
		}
		if isAutoAbandonable(st) {
			gen := st.Generation
			if resErr := m.runtimes.Resolve(cid, "abandon", true, &gen); resErr == nil {
				if nextSt, stErr := m.runtimeState(cid); stErr == nil {
					st = nextSt
				}
			}
		}
		if len(st.Approvals) == 0 && (st.Recovery.Kind == cr.RecoveryError || st.Recovery.Kind == cr.RecoveryUnknown || st.PendingSwitch != nil) {
			return mobilecp.NewError(mobilecp.CodeForbidden, "该会话在电脑端有待确认的恢复提示，请先在电脑端处理或新建会话")
		}
		if st.Phase == cr.PhaseRunning || st.Phase == cr.PhasePreparing || st.Phase == cr.PhaseCanceling {
			return runtimeBusyErr("this conversation is still answering the previous turn")
		}
		if len(st.Approvals) > 0 {
			return runtimeBusyErr("this conversation is waiting for an approval")
		}
		mid := newPhoneMessageID()
		req := cr.Request{MessageID: mid, TurnID: "turn_" + mid, Text: text}
		_, err = m.runtimes.Send(ctx, cid, req, st.Generation)
		if errors.Is(err, cr.ErrStaleBinding) {
			gen := st.Generation
			backend := st.Backend
			if backend == "" {
				backend = "api"
			}
			if _, swErr := m.runtimes.Switch(ctx, cid, mainchat.SwitchOptions{
				Backend:            backend,
				Confirm:            true,
				ConfirmUnsafe:      true,
				ExpectedGeneration: &gen,
			}); swErr == nil {
				if nextSt, stErr := m.runtimeState(cid); stErr == nil {
					_, err = m.runtimes.Send(ctx, cid, req, nextSt.Generation)
				}
			}
		}
		return err
	case strings.HasPrefix(id, mobilecpTabPrefix):
		tid := id[len(mobilecpTabPrefix):]
		return m.sendToTab(tid, text)
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) sendToTab(tid, text string) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var has bool
	if err := callOrchSafe(func() { has = orch.HasTab(tid) }); err != nil || !has {
		return mobilecp.ErrSessionNotFound
	}
	tabSID := mobilecpTabPrefix + tid
	// 异步启动发送并立即返回：不能阻塞 conn.loop，否则 CLI 弹权限审批卡时手机的 approve/reject 会死锁
	fut := orch.SendTab(tid, text, nil, true)
	go func() {
		var err error
		perr := callOrchSafe(func() {
			_, err = fut.Wait()
		})
		if perr != nil {
			err = perr
		}
		if err != nil {
			m.emit(tabSID, mobilecp.SourceEvent{Type: mobilecp.EventError, ErrorText: err.Error()})
		}
	}()
	return nil
}

func (m *mobilecpSessionSource) ensureMirrorTab(cid string, meta convMetaInfo) (string, error) {
	orch := m.orchestrator()
	if orch == nil {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端 CLI 编排器未就绪")
	}
	if tid := m.lookupMirrorTab(cid, meta); tid != "" {
		return tid, nil
	}
	backend := strings.TrimSpace(meta.Backend)
	if backend == "" || backend == "nomi" || backend == "api" {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "无法确定该会话的 CLI 底座")
	}
	if strings.TrimSpace(meta.CliSessionID) == "" {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "该历史 CLI 会话缺少可恢复的会话标识，请新建会话")
	}
	var msgs []any
	if m.store != nil {
		if raw, err := m.store.Messages(cid, mobilecpHistoryLimit); err == nil {
			for _, line := range raw {
				if parsed, err := util.Parse(line); err == nil {
					if obj, ok := parsed.(*util.Obj); ok {
						msgs = append(msgs, obj)
					}
				}
			}
		}
	}
	cwd := m.resolveMirrorCwd(meta)
	title := meta.Name
	var openedID string
	if err := callOrchSafe(func() {
		res := orch.OpenHistorySession(harness.HistoryOpenOpts{
			Backend:         backend,
			SessionID:       meta.CliSessionID,
			Cwd:             cwd,
			Title:           title,
			Source:          meta.CliSource,
			ModelOverride:   meta.ModelOverride,
			AccountID:       meta.AccountID,
			ReasoningEffort: meta.ReasoningEffort,
			PermissionMode:  meta.PermissionMode,
			Messages:        msgs,
		})
		if res.Tab != nil {
			openedID = util.Str(res.Tab.Get("id"))
		}
	}); err != nil {
		return "", mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
	}
	if !mobilecpTabIDOK(openedID) {
		return "", mobilecp.NewError(mobilecp.CodeUnavailable, "未能打开对应的 CLI 会话标签")
	}
	m.bindMirrorTab(cid, openedID)
	return openedID, nil
}

func (m *mobilecpSessionSource) resolveMirrorCwd(meta convMetaInfo) string {
	if m.projects != nil {
		if meta.ProjectID != "" {
			if roots := m.projects.Roots(meta.ProjectID); !roots.Empty() {
				return roots.Primary
			}
		}
		if meta.Cwd != "" && m.projects.Contains(meta.Cwd) {
			return meta.Cwd
		}
	}
	return meta.Cwd
}

// Cancel：停掉这一轮（同一轮只接受第一次取消）。
func (m *mobilecpSessionSource) Cancel(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				return m.cancelTab(tid)
			}
			return mobilecp.ErrSessionNotFound
		}
		_, err := m.runtimes.Cancel(ctx, cid)
		return err
	case strings.HasPrefix(id, mobilecpTabPrefix):
		return m.cancelTab(id[len(mobilecpTabPrefix):])
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) cancelTab(tid string) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var has bool
	if err := callOrchSafe(func() {
		has = orch.HasTab(tid)
		if has {
			orch.CancelTab(tid)
		}
	}); err != nil || !has {
		return mobilecp.ErrSessionNotFound
	}
	return nil
}

// Approval：只回答列出来的那张卡；要不要问、问完怎么执行仍在电脑上。
//
// 标签的批准计划（approve-plan，桌面上的三选一：自动编辑 / 每次询问 / 继续编辑）与对话的恢复提示
// （pending-plan：开新会话 / 回滚 / 放弃）在手机上都没有安全的默认答案：
//   - approve（allow = true）一律 BAD_INPUT，提示到电脑上选（协议上不发明新码，也不用 FORBIDDEN——
//     那是给「现在不行」的，这里永远只能去电脑上做）；
//   - reject（allow = false）照常回电脑：标签的 approve-plan 拒绝 = deny；恢复提示 reject 同样说明要在
//     电脑上处理（它没有「拒绝」这个选项，不当作回滚 / 放弃下发）。
//
// 普通工具审批：allow / reject 原样交给 ReplyPermission / runtime.Approve，与桌面上点的是同一个入口。
func (m *mobilecpSessionSource) Approval(ctx context.Context, id, approvalID string, allow bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				return m.approveTab(tid, approvalID, allow)
			}
			return mobilecp.ErrSessionNotFound
		}
		st, err := m.runtimeState(cid)
		if err != nil {
			return err
		}
		if approvalID == mobilecpPendingApproval {
			if st.Recovery.Kind != cr.RecoveryError {
				return mobilecp.ErrSessionNotFound
			}
			return planDesktopOnlyErr("recovery is only handled on the desktop")
		}
		if !hasString(st.Approvals, approvalID) {
			return mobilecp.ErrSessionNotFound
		}
		return m.runtimes.Approve(ctx, cid, st.Token, approvalID, allow)
	case strings.HasPrefix(id, mobilecpTabPrefix):
		return m.approveTab(id[len(mobilecpTabPrefix):], approvalID, allow)
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) approveTab(tid, approvalID string, allow bool) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var kind string
	var ok bool
	if err := callOrchSafe(func() {
		if !orch.HasTab(tid) {
			return
		}
		for _, p := range orch.PendingPermissionList() {
			if p.TabID == tid && p.ID == approvalID {
				kind = p.Kind
				ok = true
				return
			}
		}
	}); err != nil || !ok {
		return mobilecp.ErrSessionNotFound
	}
	if kind == "approve-plan" && allow {
		return planDesktopOnlyErr("approve the plan on the desktop")
	}
	var done bool
	if err := callOrchSafe(func() {
		if kind == "approve-plan" {
			done = orch.ReplyApprovePlan(tid, approvalID, "deny")
			return
		}
		done = orch.ReplyPermission(tid, approvalID, allow, "", "")
	}); err != nil || !done {
		// 卡还在但写不回去（进程已经没了 / 这一轮已结束）：当作这张卡不在了
		return mobilecp.ErrSessionNotFound
	}
	return nil
}

// ---- 门面之外的窄扩展 ----

// ApprovalKind：tool | plan | none。
func (m *mobilecpSessionSource) ApprovalKind(sessionID, approvalID string) string {
	switch {
	case strings.HasPrefix(sessionID, mobilecpConvPrefix):
		cid := sessionID[len(mobilecpConvPrefix):]
		if m.store != nil {
			if meta, _, ok := m.convMeta(cid); ok && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
				if tid := m.lookupMirrorTab(cid, meta); tid != "" {
					return m.approvalKindTab(tid, approvalID)
				}
				return "none"
			}
		}
		st, err := m.runtimeState(cid)
		if err != nil {
			return "none"
		}
		if approvalID == mobilecpPendingApproval {
			if st.Recovery.Kind == cr.RecoveryError {
				return "plan"
			}
			return "none"
		}
		if hasString(st.Approvals, approvalID) {
			return "tool"
		}
		return "none"
	case strings.HasPrefix(sessionID, mobilecpTabPrefix):
		return m.approvalKindTab(sessionID[len(mobilecpTabPrefix):], approvalID)
	}
	return "none"
}

func (m *mobilecpSessionSource) approvalKindTab(tid, approvalID string) string {
	orch := m.orchestrator()
	if orch == nil {
		return "none"
	}
	kind := "none"
	_ = callOrchSafe(func() {
		for _, p := range orch.PendingPermissionList() {
			if p.TabID == tid && p.ID == approvalID {
				if p.Kind == "approve-plan" {
					kind = "plan"
				} else {
					kind = "tool"
				}
				return
			}
		}
	})
	return kind
}

func callOrchSafe(fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("orchestrator error: %v", r)
		}
	}()
	fn()
	return nil
}

func convPendingApprovalCount(rt cr.SessionState) int {
	n := len(rt.Approvals)
	if n == 0 && rt.Recovery.Kind == cr.RecoveryError {
		return 1
	}
	if rt.Work.PendingApprovals > n {
		return rt.Work.PendingApprovals
	}
	return n
}

// CancelTurn：同 conversations.runtimeCancel 带 beforeGeneration + turnId。
func (m *mobilecpSessionSource) CancelTurn(ctx context.Context, sessionID, turnID string, beforeGeneration uint64) (bool, error) {
	if !strings.HasPrefix(sessionID, mobilecpConvPrefix) || m.runtimes == nil {
		return false, nil
	}
	_, err := m.runtimes.CancelTurn(ctx, sessionID[len(mobilecpConvPrefix):], turnID, beforeGeneration)
	return err == nil, err
}
