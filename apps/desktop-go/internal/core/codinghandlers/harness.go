// Package codinghandlers：契约 coding 域的处理函数。本文件是编排器（harness.*）一节：
// 每个过程委派给 HarnessOrchestrator 的公开方法。编排器不在时报 UNAVAILABLE（= need()）。
package codinghandlers

import (
	"encoding/json"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/gemini"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// RouterEvents 把编排器推送接到应用事件总线（events.publish(channel, payload, {surface})）。
type RouterEvents struct{ R *contract.Router }

func (e RouterEvents) Publish(ch string, payload any, surface string) {
	e.R.EmitTo(ch, payload, surface)
}

// tabCreateOptsFromInput：仅映射契约 harness.tabCreate 声明的白名单字段（backend / projectId / title / messages / permissionMode）。
// delegation（委派与沙箱预授权）、source、accountId、cliSessionId、modelOverride、cwd、activate 等只由内核自己的
// 委派 / 任务路径设置：视图带来的一律丢掉，否则建标签时塞一个 delegation.sandboxGrants 就能绕过 harness.sandboxReply 确认。
func tabCreateOptsFromInput(in gen.HarnessTabCreateInputT) harness.CreateTabOpts {
	return harness.CreateTabOpts{
		Backend:        derefOpt(in.Backend),
		ProjectID:      derefOpt(in.ProjectId),
		Title:          derefOpt(in.Title),
		Messages:       structToAnySlice(in.Messages),
		PermissionMode: derefOpt(in.PermissionMode),
	}
}

func await[T any](f *util.Future[T]) T {
	v, err := f.Wait()
	if err != nil {
		panic(util.JSError{Message: err.Error()})
	}
	return v
}

func trust(r *gemini.TrustResult) gen.HarnessGeminiTrustFolderOutputT {
	if r == nil {
		return gen.HarnessGeminiTrustFolderOutput{}
	}
	return gen.HarnessGeminiTrustFolderOutput{
		Folder:   r.Folder,
		File:     r.File,
		Previous: r.Previous,
	}
}

// RegisterHarness 挂上 harness.* 过程（get 返回 nil = 服务不可用）。
func RegisterHarness(r *contract.Router, get func() *harness.Orchestrator) {
	var (
		mu       sync.Mutex
		attached *harness.Orchestrator
	)
	h := func() *harness.Orchestrator {
		o := get()
		if o == nil {
			panic(&contract.Error{Code: "UNAVAILABLE", Message: "Service 'harness' is not available"})
		}
		mu.Lock()
		if attached != o {
			o.AttachEvents(RouterEvents{r})
			attached = o
		}
		mu.Unlock()
		return o
	}
	if get() != nil {
		h()
	}

	// ── 主标签 ──
	contract.CallTyped(r, gen.ProcHarnessState, plainFn(func(gen.HarnessStateInputT) (gen.HarnessStateOutputT, error) {
		return contract.Transcode[gen.HarnessStateOutputT](h().StateFresh())
	}))

	// ── 标签 ──
	contract.CallTyped(r, gen.ProcHarnessTabs, plainFn(func(gen.HarnessTabsInputT) (gen.HarnessTabsOutputT, error) {
		return contract.Transcode[gen.HarnessTabsOutputT](h().ListTabs())
	}))
	contract.CallTyped(r, gen.ProcHarnessTabCreate, plainFn(func(in gen.HarnessTabCreateInputT) (gen.HarnessTabCreateOutputT, error) {
		return contract.Transcode[gen.HarnessTabCreateOutputT](h().CreateTabWithOpts(tabCreateOptsFromInput(in)))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabSeed, plainFn(func(in gen.HarnessTabSeedInputT) (gen.HarnessTabSeedOutputT, error) {
		return contract.Transcode[gen.HarnessTabSeedOutputT](h().SeedTabMessages(in.Id, structToAnySlice(in.Messages)))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabClose, plainFn(func(in gen.HarnessTabCloseInputT) (gen.HarnessTabCloseOutputT, error) {
		return contract.Transcode[gen.HarnessTabCloseOutputT](h().CloseTab(in.Id))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabRename, plainFn(func(in gen.HarnessTabRenameInputT) (gen.HarnessTabRenameOutputT, error) {
		return contract.Transcode[gen.HarnessTabRenameOutputT](h().RenameTab(in.Id, in.Title))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabApplyAutoTitle, plainFn(func(in gen.HarnessTabApplyAutoTitleInputT) (gen.HarnessTabApplyAutoTitleOutputT, error) {
		return transcodeNullable[gen.HarnessTabApplyAutoTitleOutput](h().ApplyAutoTitle(in.Id, in.Title))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabActivate, plainFn(func(in gen.HarnessTabActivateInputT) (gen.HarnessTabActivateOutputT, error) {
		return contract.Transcode[gen.HarnessTabActivateOutputT](h().SetActiveTab(in.Id))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabBackend, plainFn(func(in gen.HarnessTabBackendInputT) (gen.HarnessTabBackendOutputT, error) {
		return contract.Transcode[gen.HarnessTabBackendOutputT](h().SetTabBackend(in.Id, in.Backend))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabProject, plainFn(func(in gen.HarnessTabProjectInputT) (gen.HarnessTabProjectOutputT, error) {
		return contract.Transcode[gen.HarnessTabProjectOutputT](h().SetTabProject(in.Id, derefOpt(in.ProjectId), derefBool(in.Carry)))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabPermissionMode, plainFn(func(in gen.HarnessTabPermissionModeInputT) (gen.HarnessTabPermissionModeOutputT, error) {
		opts := harness.PermOpts{Confirmed: derefBool(in.Confirmed)}
		if in.Expect != nil {
			opts.Expect = &struct{ Backend, Cwd *string }{in.Expect.Backend, in.Expect.Cwd}
		}
		return contract.Transcode[gen.HarnessTabPermissionModeOutputT](await(h().ApplyTabPermissionMode(in.Id, in.Mode, opts)))
	}))
	contract.CallTyped(r, gen.ProcHarnessSandboxReply, plainFn(func(in gen.HarnessSandboxReplyInputT) (gen.HarnessSandboxReplyOutputT, error) {
		return h().SandboxReply(in.TabId, in.RequestId, in.Choice), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessPermissionDefaults, plainFn(func(in gen.HarnessPermissionDefaultsInputT) (gen.HarnessPermissionDefaultsOutputT, error) {
		return contract.Transcode[gen.HarnessPermissionDefaultsOutputT](h().SetPermissionDefaults(harness.PermissionDefaultsPatch{
			DefaultPermissionMode: in.DefaultPermissionMode,
			CodexNetwork:          in.CodexNetwork,
			AutoApprove:           in.AutoApprove,
			AiReview:              in.AiReview,
			NomiAutoApprove:       in.NomiAutoApprove,
		}))
	}))
	contract.CallTyped(r, gen.ProcHarnessModelCatalog, plainFn(func(in gen.HarnessModelCatalogInputT) (gen.HarnessModelCatalogOutputT, error) {
		src := "official"
		if in.Source != nil {
			switch *in.Source {
			case "thirdParty":
				src = "thirdParty"
			case "local":
				src = "local"
			}
		}
		return contract.Transcode[gen.HarnessModelCatalogOutputT](await(h().ModelCatalogFor(in.Backend, derefBool(in.Refresh), src)))
	}))
	contract.CallTypedWithRaw(r, gen.ProcHarnessTabSource, plainRawFn(func(in gen.HarnessTabSourceInputT, raw json.RawMessage) (gen.HarnessTabSourceOutputT, error) {
		res := h().SetTabSource(in.Id, in.Source, in.Model)
		if in.Source == "official" && rawHasKey(raw, "accountId") {
			accID := in.AccountId
			if accID != nil && *accID == "" {
				accID = nil
			}
			res = h().SetTabAccount(in.Id, accID)
		}
		return contract.Transcode[gen.HarnessTabSourceOutputT](res)
	}))
	contract.CallTyped(r, gen.ProcHarnessTabModel, plainFn(func(in gen.HarnessTabModelInputT) (gen.HarnessTabModelOutputT, error) {
		return contract.Transcode[gen.HarnessTabModelOutputT](h().SetTabModel(in.Id, in.Model, derefOpt(in.ExpectSource)))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabAccount, plainFn(func(in gen.HarnessTabAccountInputT) (gen.HarnessTabAccountOutputT, error) {
		id := in.AccountId
		if id != nil && *id == "" {
			id = nil
		}
		return contract.Transcode[gen.HarnessTabAccountOutputT](h().SetTabAccount(in.Id, id))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabLongContext, plainFn(func(in gen.HarnessTabLongContextInputT) (gen.HarnessTabLongContextOutputT, error) {
		var tok *float64
		if in.Tokens != nil && *in.Tokens > 0 {
			f := float64(*in.Tokens)
			tok = &f
		}
		return contract.Transcode[gen.HarnessTabLongContextOutputT](h().SetTabLongContextWithTokens(in.Id, in.On, tok))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabEffort, plainFn(func(in gen.HarnessTabEffortInputT) (gen.HarnessTabEffortOutputT, error) {
		var effort any
		if in.Effort != nil {
			effort = *in.Effort
		}
		return contract.Transcode[gen.HarnessTabEffortOutputT](h().SetTabReasoningEffort(in.Id, effort))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabCarryClear, plainFn(func(in gen.HarnessTabCarryClearInputT) (gen.HarnessTabCarryClearOutputT, error) {
		return contract.Transcode[gen.HarnessTabCarryClearOutputT](h().ClearTabCarry(in.Id))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabRewind, plainFn(func(in gen.HarnessTabRewindInputT) (gen.HarnessTabRewindOutputT, error) {
		out, err := contract.Transcode[gen.HarnessTabRewindOutputT](await(h().RewindTab(in.Id, in.MessageId)))
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessPickDir, plainFn(func(in gen.HarnessPickDirInputT) (gen.HarnessPickDirOutputT, error) {
		return h().PickDirectory(derefOpt(in.DefaultPath)), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessRecentCwds, plainFn(func(gen.HarnessRecentCwdsInputT) (gen.HarnessRecentCwdsOutputT, error) {
		return contract.NonNilSlice(h().RecentCwds()), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessPreviewOpen, plainFn(func(in gen.HarnessPreviewOpenInputT) (gen.HarnessPreviewOpenOutputT, error) {
		return contract.Transcode[gen.HarnessPreviewOpenOutputT](await(h().PreviewOpen(in.Cwd, in.Path, derefBool(in.AllowOutside), derefBool(in.Source))))
	}))
	contract.CallTyped(r, gen.ProcHarnessPreviewListDirectory, plainFn(func(in gen.HarnessPreviewListDirectoryInputT) (gen.HarnessPreviewListDirectoryOutputT, error) {
		return contract.Transcode[gen.HarnessPreviewListDirectoryOutputT](await(h().PreviewListDirectory(in.Url, in.Path)))
	}))
	contract.CallTyped(r, gen.ProcHarnessPreviewRenew, plainFn(func(in gen.HarnessPreviewRenewInputT) (gen.HarnessPreviewRenewOutputT, error) {
		return contract.Transcode[gen.HarnessPreviewRenewOutputT](await(h().PreviewRenew(in.Url)))
	}))
	contract.CallTyped(r, gen.ProcHarnessPreviewSave, plainFn(func(in gen.HarnessPreviewSaveInputT) (gen.HarnessPreviewSaveOutputT, error) {
		return contract.Transcode[gen.HarnessPreviewSaveOutputT](await(h().PreviewSave(in.Url, in.Revision, in.Content)))
	}))
	contract.CallTyped(r, gen.ProcHarnessPreviewWeb, plainFn(func(in gen.HarnessPreviewWebInputT) (gen.HarnessPreviewWebOutputT, error) {
		return contract.Transcode[gen.HarnessPreviewWebOutputT](await(h().PreviewWeb(in.Url)))
	}))
	contract.CallTyped(r, gen.ProcHarnessPreviewExternal, plainFn(func(in gen.HarnessPreviewExternalInputT) (gen.HarnessPreviewExternalOutputT, error) {
		return contract.Transcode[gen.HarnessPreviewExternalOutputT](await(h().PreviewExternal(in.Cwd, in.Path, derefBool(in.AllowOutside))))
	}))
	contract.CallTyped(r, gen.ProcHarnessPreviewClose, plainFn(func(in gen.HarnessPreviewCloseInputT) (gen.HarnessPreviewCloseOutputT, error) {
		return h().PreviewClose(in.Url), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessTabMessages, plainFn(func(in gen.HarnessTabMessagesInputT) (gen.HarnessTabMessagesOutputT, error) {
		out, err := contract.Transcode[gen.HarnessTabMessagesOutputT](h().TabMessages(in.Id))
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessTabSend, plainFn(func(in gen.HarnessTabSendInputT) (gen.HarnessTabSendOutputT, error) {
		return contract.Transcode[gen.HarnessTabSendOutputT](await(h().SendTabReply(in.Id, in.Prompt, structToAnySlice(in.Images))))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabCancel, plainFn(func(in gen.HarnessTabCancelInputT) (gen.HarnessTabCancelOutputT, error) {
		return h().CancelTab(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessTabSteer, plainFn(func(in gen.HarnessTabSteerInputT) (gen.HarnessTabSteerOutputT, error) {
		return await(h().SteerTab(in.Id, in.Text)), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessStopAgent, plainFn(func(in gen.HarnessStopAgentInputT) (gen.HarnessStopAgentOutputT, error) {
		return h().StopAgent(in.Id, in.AgentId), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessMessageAgent, plainFn(func(in gen.HarnessMessageAgentInputT) (gen.HarnessMessageAgentOutputT, error) {
		return contract.Transcode[gen.HarnessMessageAgentOutputT](await(h().MessageAgent(in.Id, derefOpt(in.CallId), derefOpt(in.AgentId), in.Text, structToAnySlice(in.Images), derefOpt(in.Mode))))
	}))
	contract.CallTyped(r, gen.ProcHarnessTabContext, plainFn(func(in gen.HarnessTabContextInputT) (gen.HarnessTabContextOutputT, error) {
		return transcodeNullable[gen.HarnessTabContextOutput](await(h().TabContext(in.Id)))
	}))

	// ── 斜杠命令 / 改动 / 工作区文件 ──
	contract.CallTyped(r, gen.ProcHarnessSlashDiscover, plainFn(func(in gen.HarnessSlashDiscoverInputT) (gen.HarnessSlashDiscoverOutputT, error) {
		return contract.Transcode[gen.HarnessSlashDiscoverOutputT](h().SlashDiscoverIn(in.Backend, in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessSlashExpand, plainFn(func(in gen.HarnessSlashExpandInputT) (gen.HarnessSlashExpandOutputT, error) {
		return transcodeNullable[gen.HarnessSlashExpandOutput](h().SlashExpandIn(in.Backend, in.Cwd, in.Id, in.Args))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitDiff, plainFn(func(in gen.HarnessGitDiffInputT) (gen.HarnessGitDiffOutputT, error) {
		return contract.Transcode[gen.HarnessGitDiffOutputT](h().GitDiffIn(in.Cwd))
	}))
	// 一个文件夹下直接子目录各自是 git 仓库：右栏按这些子仓库分段（空 = 照常显示 cwd 自己）
	contract.CallTyped(r, gen.ProcHarnessGitRepos, plainFn(func(in gen.HarnessGitReposInputT) (gen.HarnessGitReposOutputT, error) {
		repos := make(gen.HarnessGitReposOutputT, 0, 4)
		for _, r := range h().GitReposIn(in.Cwd) {
			repos = append(repos, util.JSString(r))
		}
		return repos, nil
	}))
	contract.CallTyped(r, gen.ProcHarnessGitSummary, plainFn(func(in gen.HarnessGitSummaryInputT) (gen.HarnessGitSummaryOutputT, error) {
		return contract.Transcode[gen.HarnessGitSummaryOutputT](h().GitSummaryIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitBranch, plainFn(func(in gen.HarnessGitBranchInputT) (gen.HarnessGitBranchOutputT, error) {
		return transcodeNullable[gen.HarnessGitBranchOutput](h().GitBranchIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitBranches, plainFn(func(in gen.HarnessGitBranchesInputT) (gen.HarnessGitBranchesOutputT, error) {
		return transcodeNullable[gen.HarnessGitBranchesOutput](h().GitBranchesIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitCheckout, plainFn(func(in gen.HarnessGitCheckoutInputT) (gen.HarnessGitCheckoutOutputT, error) {
		var create any
		if in.Create != nil {
			create = *in.Create
		}
		return contract.Transcode[gen.HarnessGitCheckoutOutputT](h().GitCheckoutIn(in.Cwd, in.Branch, create))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitSyncStatus, plainFn(func(in gen.HarnessGitSyncStatusInputT) (gen.HarnessGitSyncStatusOutputT, error) {
		return contract.Transcode[gen.HarnessGitSyncStatusOutputT](h().GitSyncStatusIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitStage, plainFn(func(in gen.HarnessGitStageInputT) (gen.HarnessGitStageOutputT, error) {
		return contract.Transcode[gen.HarnessGitStageOutputT](h().GitStageIn(in.Cwd, stringsToAnyOrNil(in.Paths)))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitUnstage, plainFn(func(in gen.HarnessGitUnstageInputT) (gen.HarnessGitUnstageOutputT, error) {
		return contract.Transcode[gen.HarnessGitUnstageOutputT](h().GitUnstageIn(in.Cwd, stringsToAnyOrNil(in.Paths)))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitCommit, plainFn(func(in gen.HarnessGitCommitInputT) (gen.HarnessGitCommitOutputT, error) {
		return contract.Transcode[gen.HarnessGitCommitOutputT](h().GitCommitIn(in.Cwd, in.Message, stringsToAnyOrNil(in.Paths)))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitCommitUndo, plainFn(func(in gen.HarnessGitCommitUndoInputT) (gen.HarnessGitCommitUndoOutputT, error) {
		return contract.Transcode[gen.HarnessGitCommitUndoOutputT](h().GitCommitUndoIn(in.Cwd, in.Sha))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitFetch, plainFn(func(in gen.HarnessGitFetchInputT) (gen.HarnessGitFetchOutputT, error) {
		return contract.Transcode[gen.HarnessGitFetchOutputT](h().GitFetchIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitPull, plainFn(func(in gen.HarnessGitPullInputT) (gen.HarnessGitPullOutputT, error) {
		return contract.Transcode[gen.HarnessGitPullOutputT](h().GitPullIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitPush, plainFn(func(in gen.HarnessGitPushInputT) (gen.HarnessGitPushOutputT, error) {
		return contract.Transcode[gen.HarnessGitPushOutputT](h().GitPushIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitDiscard, plainFn(func(in gen.HarnessGitDiscardInputT) (gen.HarnessGitDiscardOutputT, error) {
		return contract.Transcode[gen.HarnessGitDiscardOutputT](h().GitDiscardIn(in.Cwd, stringsToAnyOrNil(in.Paths)))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitDiscardUndo, plainFn(func(in gen.HarnessGitDiscardUndoInputT) (gen.HarnessGitDiscardUndoOutputT, error) {
		return contract.Transcode[gen.HarnessGitDiscardUndoOutputT](h().GitDiscardUndoIn(in.Cwd, stringsToAnyOrNil(in.Stashes)))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitSuggestMessage, plainFn(func(in gen.HarnessGitSuggestMessageInputT) (gen.HarnessGitSuggestMessageOutputT, error) {
		return contract.Transcode[gen.HarnessGitSuggestMessageOutputT](h().SuggestCommitMessage(in.Cwd, stringsToAnyOrNil(in.Paths)))
	}))
	contract.CallTyped(r, gen.ProcHarnessGitWorktrees, plainFn(func(in gen.HarnessGitWorktreesInputT) (gen.HarnessGitWorktreesOutputT, error) {
		return contract.Transcode[gen.HarnessGitWorktreesOutputT](h().ListWorktrees(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessWorkspaceList, plainFn(func(in gen.HarnessWorkspaceListInputT) (gen.HarnessWorkspaceListOutputT, error) {
		return contract.Transcode[gen.HarnessWorkspaceListOutputT](h().WorkspaceListIn(in.Cwd))
	}))
	contract.CallTyped(r, gen.ProcHarnessWorkspaceRead, plainFn(func(in gen.HarnessWorkspaceReadInputT) (gen.HarnessWorkspaceReadOutputT, error) {
		return contract.Transcode[gen.HarnessWorkspaceReadOutputT](h().WorkspaceReadIn(in.Cwd, in.Path))
	}))
	contract.CallTyped(r, gen.ProcHarnessWorkspaceWrite, plainFn(func(in gen.HarnessWorkspaceWriteInputT) (gen.HarnessWorkspaceWriteOutputT, error) {
		return contract.Transcode[gen.HarnessWorkspaceWriteOutputT](h().WorkspaceWriteIn(in.Cwd, in.Path, in.Content))
	}))
	contract.CallTyped(r, gen.ProcHarnessWorkspaceDelete, plainFn(func(in gen.HarnessWorkspaceDeleteInputT) (gen.HarnessWorkspaceDeleteOutputT, error) {
		return contract.Transcode[gen.HarnessWorkspaceDeleteOutputT](h().WorkspaceDeleteIn(in.Cwd, in.Path))
	}))
	contract.CallTyped(r, gen.ProcHarnessWorkspaceGitCheckout, plainFn(func(in gen.HarnessWorkspaceGitCheckoutInputT) (gen.HarnessWorkspaceGitCheckoutOutputT, error) {
		return contract.Transcode[gen.HarnessWorkspaceGitCheckoutOutputT](h().WorkspaceGitCheckoutIn(in.Cwd, in.Path))
	}))

	// ── 回答确认 ──
	contract.CallTyped(r, gen.ProcHarnessGeminiTrustFolder, plainFn(func(in gen.HarnessGeminiTrustFolderInputT) (gen.HarnessGeminiTrustFolderOutputT, error) {
		return trust(await(h().TrustGeminiFolder(in.TabId, in.MessageId, derefBool(in.Confirmed)))), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessReplyPermission, plainFn(func(in gen.HarnessReplyPermissionInputT) (gen.HarnessReplyPermissionOutputT, error) {
		var approvePlan any
		if in.ApprovePlan != nil {
			approvePlan = *in.ApprovePlan
		}
		return h().AnswerPermissionOption(in.TabId, in.RequestId, in.Allow, approvePlan, derefOpt(in.OptionId)), nil
	}))
	contract.CallTyped(r, gen.ProcHarnessTabCommands, plainFn(func(in gen.HarnessTabCommandsInputT) (gen.HarnessTabCommandsOutputT, error) {
		out, err := contract.Transcode[gen.HarnessTabCommandsOutputT](util.NewObj("commands", h().TabCommands(in.TabId)))
		if err != nil {
			return gen.HarnessTabCommandsOutput{}, err
		}
		out.Commands = contract.NonNilSlice(out.Commands)
		return out, nil
	}))
	contract.CallTyped(r, gen.ProcHarnessListAcpSessions, plainFn(func(in gen.HarnessListAcpSessionsInputT) (gen.HarnessListAcpSessionsOutputT, error) {
		return contract.Transcode[gen.HarnessListAcpSessionsOutputT](await(h().ListAcpSessions(in.Backend, in.Cwd, derefOpt(in.Cursor))))
	}))
	contract.CallTyped(r, gen.ProcHarnessReplyApprovePlan, plainFn(func(in gen.HarnessReplyApprovePlanInputT) (gen.HarnessReplyApprovePlanOutputT, error) {
		return h().AnswerApprovePlan(in.TabId, in.RequestId, in.Choice), nil
	}))
}
