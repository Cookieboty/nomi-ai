package knowledgehandlers

// tasks.*：持续任务（docs/features/scheduling-calendar.md）。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
)

// handoffErr：转后台没接管的错误码给视图（storage_error / image_unavailable / bad_input）。
// 其余错误沿用原来的 BAD_INPUT
func handoffErr(err error) error {
	var he *tasks.HandoffError
	if errors.As(err, &he) && he.Code != "" {
		code := strings.ToUpper(he.Code)
		if Declared["TASKS_"+code] {
			return &contract.Error{Code: "TASKS_" + code, Message: he.Msg}
		}
	}
	return &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
}

func callTaskCmd[In, Out any](get func() *tasks.Service, idOf func(In) string, c tasks.Command) func(context.Context, contract.Caller, In) (Out, error) {
	return callMappedSvc[tasks.Service, In, Out](get, "tasks", "", func(_ context.Context, s *tasks.Service, in In) (tasks.CmdResult, error) {
		return s.Command(idOf(in), c)
	})
}

func decodeGrantInput(raw any, clis []string) (tasks.Grant, error) {
	g, err := contract.Transcode[tasks.Grant](raw)
	if err != nil {
		return tasks.Grant{}, badInput(err)
	}
	if clis != nil {
		cp := append([]string{}, clis...)
		g.Clis = &cp
	}
	return g, nil
}

func toTasksPatch(in gen.TasksUpdateInputT, raw json.RawMessage) (tasks.Patch, error) {
	var p tasks.Patch
	p.Title = in.Title
	p.Goal = in.Goal
	p.DoneWhen = in.DoneWhen
	if in.Acceptance != nil {
		s := string(*in.Acceptance)
		p.Acceptance = &s
	}
	if trimmed := bytes.TrimSpace(in.Trigger); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var tr tasks.Trigger
		if err := json.Unmarshal(trimmed, &tr); err != nil {
			return tasks.Patch{}, badInput(err)
		}
		p.Trigger = &tr
	}
	if in.Budget != nil {
		b := &tasks.BudgetInput{}
		if in.Budget.MaxRetries != nil {
			v := int(*in.Budget.MaxRetries)
			b.MaxRetries = &v
		}
		p.Budget = b
	}

	var rawKeys map[string]json.RawMessage
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		_ = json.Unmarshal(trimmed, &rawKeys)
	}
	applyOpt := func(key string, val *string) tasks.NullableString {
		if val != nil {
			return tasks.SetString(*val)
		}
		if _, present := rawKeys[key]; present {
			return tasks.ClearString()
		}
		return tasks.NullableString{}
	}
	var priorityStr, categoryStr, sourceStr *string
	if in.Priority != nil {
		s := string(*in.Priority)
		priorityStr = &s
	}
	if in.Category != nil {
		s := string(*in.Category)
		categoryStr = &s
	}
	if in.Source != nil {
		s := string(*in.Source)
		sourceStr = &s
	}
	p.Priority = applyOpt("priority", priorityStr)
	p.Category = applyOpt("category", categoryStr)
	p.Model = applyOpt("model", in.Model)
	p.ReasoningEffort = applyOpt("reasoningEffort", in.ReasoningEffort)
	p.Source = applyOpt("source", sourceStr)
	p.AccountID = applyOpt("accountId", in.AccountId)
	p.PresetID = applyOpt("presetId", in.PresetId)
	return p, nil
}

func registerTasks(r *contract.Router, sv Services) {
	contract.CallTyped(r, gen.ProcTasksList, callSvc[tasks.Service, gen.TasksListInputT, gen.TasksListOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, _ gen.TasksListInputT) (gen.TasksListOutputT, error) {
		out, err := contract.Transcode[gen.TasksListOutputT](s.List())
		if err != nil {
			return gen.TasksListOutput{}, err
		}
		out.Tasks = contract.NonNilSlice(out.Tasks)
		out.Legacy = contract.NonNilSlice(out.Legacy)
		return out, nil
	}))
	contract.CallTyped(r, gen.ProcTasksInbox, callSlicePureSvc[tasks.Service, gen.TasksInboxInputT, gen.TasksInboxOutputItem](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, _ gen.TasksInboxInputT) []tasks.Task {
		return s.Inbox()
	}))
	contract.CallTyped(r, gen.ProcTasksGet, callMappedSvc[tasks.Service, gen.TasksGetInputT, gen.TasksGetOutputT](sv.Tasks, "tasks", "", func(_ context.Context, s *tasks.Service, in gen.TasksGetInputT) (*tasks.Record, error) {
		return s.Get(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcTasksJournal, callSlicePureSvc[tasks.Service, gen.TasksJournalInputT, gen.TasksJournalOutputItem](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksJournalInputT) []tasks.JournalEntry {
		return s.Journal(in.Id)
	}))
	contract.CallTyped(r, gen.ProcTasksTrace, callSvc[tasks.Service, gen.TasksTraceInputT, gen.TasksTraceOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksTraceInputT) (gen.TasksTraceOutputT, error) {
		out, err := contract.Transcode[gen.TasksTraceOutputT](s.TraceView(in.Id))
		if err != nil {
			return gen.TasksTraceOutput{}, err
		}
		out.Lines = contract.NonNilSlice(out.Lines)
		return out, nil
	}))
	contract.CallTyped(r, gen.ProcTasksCreate, callMappedSvc[tasks.Service, gen.TasksCreateInputT, gen.TasksCreateOutputT](sv.Tasks, "tasks", "TASKS", func(_ context.Context, s *tasks.Service, in gen.TasksCreateInputT) (tasks.Task, error) {
		req, err := contract.Transcode[tasks.CreateRequest](in)
		if err != nil {
			return tasks.Task{}, badInput(err)
		}
		grant, err := decodeGrantInput(in.Grant, in.Grant.Clis)
		if err != nil {
			return tasks.Task{}, err
		}
		req.Grant = grant
		return s.Create(req, "user")
	}))
	contract.CallTypedWithRaw(r, gen.ProcTasksUpdate, func(_ context.Context, _ contract.Caller, in gen.TasksUpdateInputT, raw json.RawMessage) (gen.TasksUpdateOutputT, error) {
		s, err := need(sv.Tasks, "tasks")
		if err != nil {
			return gen.TasksUpdateOutput{}, err
		}
		patch, err := toTasksPatch(in, raw)
		if err != nil {
			return gen.TasksUpdateOutput{}, err
		}
		t, err := s.Update(in.Id, patch)
		if err != nil {
			var ie *tasks.InputError
			if errors.As(err, &ie) {
				return gen.TasksUpdateOutput{}, &contract.Error{Code: "BAD_INPUT", Message: ie.Error()}
			}
			return gen.TasksUpdateOutput{}, mapDomainError("TASKS", err)
		}
		if t == nil {
			return gen.TasksUpdateOutput{}, &contract.Error{Code: "TASKS_NOT_FOUND", Message: in.Id}
		}
		return contract.Transcode[gen.TasksUpdateOutputT](t)
	})
	contract.CallTyped(r, gen.ProcTasksGrant, callMappedSvc[tasks.Service, gen.TasksGrantInputT, gen.TasksGrantOutputT](sv.Tasks, "tasks", "TASKS", func(_ context.Context, s *tasks.Service, in gen.TasksGrantInputT) (tasks.CmdResult, error) {
		grant, err := decodeGrantInput(in.Grant, in.Grant.Clis)
		if err != nil {
			return tasks.CmdResult{}, err
		}
		return s.Command(in.Id, tasks.Command{Type: "grant", Grant: &grant})
	}))

	contract.CallTyped(r, gen.ProcTasksRevoke, callTaskCmd[gen.TasksRevokeInputT, gen.TasksRevokeOutputT](sv.Tasks, func(in gen.TasksRevokeInputT) string { return in.Id }, tasks.Command{Type: "revoke"}))
	contract.CallTyped(r, gen.ProcTasksPause, callTaskCmd[gen.TasksPauseInputT, gen.TasksPauseOutputT](sv.Tasks, func(in gen.TasksPauseInputT) string { return in.Id }, tasks.Command{Type: "pause"}))
	contract.CallTyped(r, gen.ProcTasksResume, callTaskCmd[gen.TasksResumeInputT, gen.TasksResumeOutputT](sv.Tasks, func(in gen.TasksResumeInputT) string { return in.Id }, tasks.Command{Type: "resume"}))
	contract.CallTyped(r, gen.ProcTasksCancel, callTaskCmd[gen.TasksCancelInputT, gen.TasksCancelOutputT](sv.Tasks, func(in gen.TasksCancelInputT) string { return in.Id }, tasks.Command{Type: "cancel"}))
	contract.CallTyped(r, gen.ProcTasksRunNow, callTaskCmd[gen.TasksRunNowInputT, gen.TasksRunNowOutputT](sv.Tasks, func(in gen.TasksRunNowInputT) string { return in.Id }, tasks.Command{Type: "runNow"}))
	contract.CallTyped(r, gen.ProcTasksAccept, callTaskCmd[gen.TasksAcceptInputT, gen.TasksAcceptOutputT](sv.Tasks, func(in gen.TasksAcceptInputT) string { return in.Id }, tasks.Command{Type: "accept"}))
	contract.CallTyped(r, gen.ProcTasksArchive, callTaskCmd[gen.TasksArchiveInputT, gen.TasksArchiveOutputT](sv.Tasks, func(in gen.TasksArchiveInputT) string { return in.Id }, tasks.Command{Type: "archive", Outcome: "user"}))
	contract.CallTyped(r, gen.ProcTasksUnarchive, callTaskCmd[gen.TasksUnarchiveInputT, gen.TasksUnarchiveOutputT](sv.Tasks, func(in gen.TasksUnarchiveInputT) string { return in.Id }, tasks.Command{Type: "unarchive"}))
	contract.CallTyped(r, gen.ProcTasksAck, callTaskCmd[gen.TasksAckInputT, gen.TasksAckOutputT](sv.Tasks, func(in gen.TasksAckInputT) string { return in.Id }, tasks.Command{Type: "ack"}))

	contract.CallTyped(r, gen.ProcTasksArchiveAllEnded, callSvc[tasks.Service, gen.TasksArchiveAllEndedInputT, gen.TasksArchiveAllEndedOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, _ gen.TasksArchiveAllEndedInputT) (gen.TasksArchiveAllEndedOutputT, error) {
		return gen.TasksArchiveAllEndedOutput{Archived: int64(s.ArchiveAllEnded())}, nil
	}))
	contract.CallTyped(r, gen.ProcTasksDecide, callMappedSvc[tasks.Service, gen.TasksDecideInputT, gen.TasksDecideOutputT](sv.Tasks, "tasks", "", func(_ context.Context, s *tasks.Service, in gen.TasksDecideInputT) (tasks.CmdResult, error) {
		cmd := tasks.Command{
			Type:      "decide",
			RequestID: in.RequestId,
			Approve:   in.Approve,
			Input:     in.Input,
		}
		if in.Gen != nil {
			g := int(*in.Gen)
			cmd.Gen = &g
		}
		return s.Command(in.Id, cmd)
	}))
	contract.CallTyped(r, gen.ProcTasksReject, callMappedSvc[tasks.Service, gen.TasksRejectInputT, gen.TasksRejectOutputT](sv.Tasks, "tasks", "", func(_ context.Context, s *tasks.Service, in gen.TasksRejectInputT) (tasks.CmdResult, error) {
		return s.Command(in.Id, tasks.Command{Type: "reject", Feedback: in.Feedback})
	}))
	contract.CallTyped(r, gen.ProcTasksSteer, callSvc[tasks.Service, gen.TasksSteerInputT, gen.TasksSteerOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksSteerInputT) (bool, error) {
		return s.Steer(in.Id, in.Text), nil
	}))
	contract.CallTyped(r, gen.ProcTasksFollowUp, callPureSvc[tasks.Service, gen.TasksFollowUpInputT, gen.TasksFollowUpOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksFollowUpInputT) tasks.CmdResult {
		imgs := make([]tasks.FollowUpImage, len(in.Images))
		for i, im := range in.Images {
			imgs[i] = tasks.FollowUpImage{Mime: string(im.Mime), Data: im.Data}
		}
		return s.FollowUpWithOptions(in.Id, in.Text, in.UpdateGoal != nil && *in.UpdateGoal, imgs...)
	}))
	contract.CallTyped(r, gen.ProcTasksAppendQueued, callPureSvc[tasks.Service, gen.TasksAppendQueuedInputT, gen.TasksAppendQueuedOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksAppendQueuedInputT) tasks.CmdResult {
		imgs := make([]tasks.FollowUpImage, len(in.Images))
		for i, im := range in.Images {
			imgs[i] = tasks.FollowUpImage{Mime: string(im.Mime), Data: im.Data}
		}
		return s.AppendQueued(in.Id, in.Text, imgs...)
	}))
	// 转后台：先让后台接管（任务落盘、附图写入、启动态落盘、合法排队），只有接管成功后
	// 才中止前台这一轮（AbortChatReq）；失败把 HandoffError.Code 映射给视图，前台流不动（#413 / #414）
	contract.CallTyped(r, gen.ProcTasksHandoffFromChat, callSvc[tasks.Service, gen.TasksHandoffFromChatInputT, gen.TasksHandoffFromChatOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksHandoffFromChatInputT) (gen.TasksHandoffFromChatOutputT, error) {
		reqID := derefStr(in.ReqId)
		projectID := derefStr(in.ProjectId)
		var cwd string
		var paths []string
		if sv.ResolveWorkspace != nil && projectID != "" {
			cwd, paths = sv.ResolveWorkspace(projectID)
		}
		imgs := make([]tasks.FollowUpImage, len(in.Images))
		for i, im := range in.Images {
			imgs[i] = tasks.FollowUpImage{Mime: string(im.Mime), Data: im.Data}
		}
		hin := tasks.HandoffInput{
			SourceID:        reqID,
			ConversationID:  in.ConversationId,
			ProjectID:       projectID,
			Title:           derefStr(in.Title),
			UserGoal:        in.UserGoal,
			PartialContent:  derefStr(in.PartialContent),
			ProgressSummary: derefStr(in.ProgressSummary),
			HistoryContext:  derefStr(in.HistoryContext),
			Cwd:             cwd,
			Paths:           paths,
			Images:          imgs,
		}
		// 直接发后台任务（没有进行中的一轮）且来源会话由内核托管：记录由内核写（视图写会被拒）。
		// 进行中的一轮转后台（有 reqId）不走这里：托管会话的那一轮属于底座，搬不走
		if reqID == "" && sv.ManagedHandoff != nil {
			if task, handled, err := managedHandoff(s, sv.ManagedHandoff, derefStr(in.MessageId), hin); handled {
				if err != nil {
					return gen.TasksHandoffFromChatOutput{}, err
				}
				return contract.Transcode[gen.TasksHandoffFromChatOutputT](task)
			}
		}
		task, err := s.CreateHandoff(hin)
		if err != nil {
			return gen.TasksHandoffFromChatOutput{}, handoffErr(err)
		}
		if reqID != "" && sv.AbortChatReq != nil {
			sv.AbortChatReq(reqID)
		}
		return contract.Transcode[gen.TasksHandoffFromChatOutputT](task)
	}))
	contract.CallTyped(r, gen.ProcTasksReconcile, callMappedSvc[tasks.Service, gen.TasksReconcileInputT, gen.TasksReconcileOutputT](sv.Tasks, "tasks", "", func(_ context.Context, s *tasks.Service, in gen.TasksReconcileInputT) (tasks.CmdResult, error) {
		return s.Command(in.Id, tasks.Command{Type: "reconcile", Outcome: string(in.Outcome)})
	}))
	contract.CallTyped(r, gen.ProcTasksApplyWorktree, callSvc[tasks.Service, gen.TasksApplyWorktreeInputT, gen.TasksApplyWorktreeOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksApplyWorktreeInputT) (gen.TasksApplyWorktreeOutputT, error) {
		apply := sv.ApplyWorktree
		if apply == nil {
			// 没有桌面能力：一个都不写（mayWrite 为 false）
			apply = func(_ tasks.CliIsolation, files []string, _ string) tasks.WorktreeApply {
				return tasks.WorktreeApply{Applied: []string{}, Skipped: []string{}, Conflicted: []string{}, Denied: append([]string{}, files...)}
			}
		}
		res := s.ApplyWorktree(in.Id, apply)
		if res == nil {
			return nil, nil
		}
		out, err := contract.Transcode[gen.TasksApplyWorktreeOutputT](res)
		if err != nil {
			return nil, err
		}
		if out != nil {
			out.Applied = contract.NonNilSlice(out.Applied)
			out.Skipped = contract.NonNilSlice(out.Skipped)
			out.Conflicted = contract.NonNilSlice(out.Conflicted)
			out.Denied = contract.NonNilSlice(out.Denied)
		}
		return out, nil
	}))
	contract.CallTyped(r, gen.ProcTasksRemove, callSvc[tasks.Service, gen.TasksRemoveInputT, gen.TasksRemoveOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksRemoveInputT) (bool, error) {
		return s.Remove(in.Id), nil
	}))
	// 事件任务：观察到的事件、最近一次拉取
	contract.CallTyped(r, gen.ProcTasksEvents, callSvc[tasks.Service, gen.TasksEventsInputT, gen.TasksEventsOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksEventsInputT) (gen.TasksEventsOutputT, error) {
		st := s.Events.Status(in.Id)
		observed, err := contract.Transcode[[]gen.TasksEventsOutputObservedItem](s.Events.Observed(in.Id))
		if err != nil {
			return gen.TasksEventsOutput{}, err
		}
		var lastPoll *float64
		if st.LastPollAt != nil {
			v := float64(*st.LastPollAt)
			lastPoll = &v
		}
		return gen.TasksEventsOutput{
			Observed:   contract.NonNilSlice(observed),
			LastPollAt: lastPoll,
			LastError:  st.LastError,
			Sources:    contract.NonNilSlice(s.Events.SourceIDs()),
		}, nil
	}))
	contract.CallTyped(r, gen.ProcTasksProcessObserved, callPureSvc[tasks.Service, gen.TasksProcessObservedInputT, gen.TasksProcessObservedOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksProcessObservedInputT) tasks.CmdResult {
		return s.Events.ProcessObserved(in.Id)
	}))
	contract.CallTyped(r, gen.ProcTasksClearObserved, callSvc[tasks.Service, gen.TasksClearObservedInputT, gen.TasksClearObservedOutputT](sv.Tasks, "tasks", func(_ context.Context, s *tasks.Service, in gen.TasksClearObservedInputT) (bool, error) {
		s.Events.ClearObserved(in.Id)
		return true, nil
	}))
	// 只记录 ↔ 自动执行；改成自动执行是放宽授权（契约里 dangerous）
	contract.CallTyped(r, gen.ProcTasksSetMode, callMappedSvc[tasks.Service, gen.TasksSetModeInputT, gen.TasksSetModeOutputT](sv.Tasks, "tasks", "", func(_ context.Context, s *tasks.Service, in gen.TasksSetModeInputT) (*tasks.Task, error) {
		return s.SetMode(in.Id, string(in.Mode)), nil
	}))
}
