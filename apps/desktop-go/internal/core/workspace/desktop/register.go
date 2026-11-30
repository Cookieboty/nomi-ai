package desktop

import (
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

// register.go：契约 media 域「桌面能力」一节的 26 个过程

func optFloatAny(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func optStrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func toJSONMap(v any) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	if b, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func desktopTranscode[In, Out any](fn func(contract.Caller, In) any) func(context.Context, contract.Caller, In) (Out, error) {
	return func(_ context.Context, c contract.Caller, in In) (Out, error) {
		return contract.Transcode[Out](fn(c, in))
	}
}

func desktopSlice[In, Item any](fn func(contract.Caller, In) any) func(context.Context, contract.Caller, In) ([]Item, error) {
	return func(_ context.Context, c contract.Caller, in In) ([]Item, error) {
		out, err := contract.Transcode[[]Item](fn(c, in))
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}
}

// Register 把桌面能力过程挂到 router 上
func Register(r *contract.Router, s *Service) {
	contract.CallTyped(r, gen.ProcDesktopState, desktopTranscode[gen.DesktopStateInputT, gen.DesktopStateOutputT](func(contract.Caller, gen.DesktopStateInputT) any {
		return s.State()
	}))
	contract.CallTyped(r, gen.ProcDesktopGrant, func(_ context.Context, _ contract.Caller, in gen.DesktopGrantInputT) (gen.DesktopGrantOutputT, error) {
		if sc := s.GrantFolder(in.Mode); sc != nil {
			return contract.Transcode[gen.DesktopGrantOutputT](sc)
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcDesktopRevoke, func(_ context.Context, _ contract.Caller, in gen.DesktopRevokeInputT) (gen.DesktopRevokeOutputT, error) {
		return s.RevokeScope(in.Id), nil
	})
	contract.CallTyped(r, gen.ProcDesktopSetPolicy, func(_ context.Context, _ contract.Caller, in gen.DesktopSetPolicyInputT) (gen.DesktopSetPolicyOutputT, error) {
		return s.SetToolPolicy(in.Tool, in.Policy), nil
	})
	contract.CallTyped(r, gen.ProcDesktopSetLocalOnly, func(_ context.Context, _ contract.Caller, in gen.DesktopSetLocalOnlyInputT) (gen.DesktopSetLocalOnlyOutputT, error) {
		return s.SetLocalOnly(in.Value), nil
	})
	contract.CallTyped(r, gen.ProcDesktopAudit, desktopSlice[gen.DesktopAuditInputT, gen.DesktopAuditOutputItem](func(_ contract.Caller, in gen.DesktopAuditInputT) any {
		return s.AuditList(optFloatAny(in.Limit), optFloatAny(in.Offset))
	}))
	contract.CallTyped(r, gen.ProcDesktopAuditClear, func(context.Context, contract.Caller, gen.DesktopAuditClearInputT) (gen.DesktopAuditClearOutputT, error) {
		return s.ClearAudit(), nil
	})
	contract.CallTyped(r, gen.ProcDesktopJournal, desktopSlice[gen.DesktopJournalInputT, gen.DesktopJournalOutputItem](func(contract.Caller, gen.DesktopJournalInputT) any {
		return s.JournalList()
	}))
	contract.CallTyped(r, gen.ProcDesktopUndoLast, desktopTranscode[gen.DesktopUndoLastInputT, gen.DesktopUndoLastOutputT](func(contract.Caller, gen.DesktopUndoLastInputT) any {
		return s.UndoLast()
	}))
	contract.CallTyped(r, gen.ProcDesktopResetAll, func(context.Context, contract.Caller, gen.DesktopResetAllInputT) (gen.DesktopResetAllOutputT, error) {
		return s.ResetAll(), nil
	})
	contract.CallTyped(r, gen.ProcDesktopResetCloudAcks, func(context.Context, contract.Caller, gen.DesktopResetCloudAcksInputT) (gen.DesktopResetCloudAcksOutputT, error) {
		return s.ResetCloudAcks(), nil
	})
	contract.CallTyped(r, gen.ProcDesktopRemoveCommandRule, desktopTranscode[gen.DesktopRemoveCommandRuleInputT, gen.DesktopRemoveCommandRuleOutputT](func(_ contract.Caller, in gen.DesktopRemoveCommandRuleInputT) any {
		return s.RemoveCommandRule(in.Rule)
	}))
	contract.CallTyped(r, gen.ProcDesktopProtectFolder, func(context.Context, contract.Caller, gen.DesktopProtectFolderInputT) (gen.DesktopProtectFolderOutputT, error) {
		if res := s.ProtectFolder(); res != nil {
			return contract.Transcode[gen.DesktopProtectFolderOutputT](res)
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcDesktopSetCliEnvAllow, desktopTranscode[gen.DesktopSetCliEnvAllowInputT, gen.DesktopSetCliEnvAllowOutputT](func(_ contract.Caller, in gen.DesktopSetCliEnvAllowInputT) any {
		names := make([]any, len(in.Names))
		for i, v := range in.Names {
			names[i] = v
		}
		return s.SetCliEnvAllow(names)
	}))
	contract.CallTyped(r, gen.ProcDesktopSetCliSandbox, desktopTranscode[gen.DesktopSetCliSandboxInputT, gen.DesktopSetCliSandboxOutputT](func(_ contract.Caller, in gen.DesktopSetCliSandboxInputT) any {
		return s.SetCliSandbox(in.Enabled)
	}))
	contract.CallTyped(r, gen.ProcDesktopRemoveCliSandboxAllow, desktopTranscode[gen.DesktopRemoveCliSandboxAllowInputT, gen.DesktopRemoveCliSandboxAllowOutputT](func(_ contract.Caller, in gen.DesktopRemoveCliSandboxAllowInputT) any {
		return s.RemoveCliSandboxAllow(in.Kind, in.Value, optStrVal(in.Project))
	}))
	contract.CallTyped(r, gen.ProcDesktopUnprotectPath, desktopTranscode[gen.DesktopUnprotectPathInputT, gen.DesktopUnprotectPathOutputT](func(_ contract.Caller, in gen.DesktopUnprotectPathInputT) any {
		return s.UnprotectPath(in.Path)
	}))
	contract.CallTyped(r, gen.ProcDesktopRemindersList, desktopSlice[gen.DesktopRemindersListInputT, gen.DesktopRemindersListOutputItem](func(_ contract.Caller, in gen.DesktopRemindersListInputT) any {
		return s.RemindersList(in.All != nil && *in.All)
	}))
	contract.CallTyped(r, gen.ProcDesktopRemindersCreate, func(_ context.Context, _ contract.Caller, in gen.DesktopRemindersCreateInputT) (gen.DesktopRemindersCreateOutputT, error) {
		if res := s.CreateReminder(toJSONMap(in)); res != nil {
			return contract.Transcode[gen.DesktopRemindersCreateOutputT](res)
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcDesktopRemindersUpdate, func(_ context.Context, _ contract.Caller, in gen.DesktopRemindersUpdateInputT) (gen.DesktopRemindersUpdateOutputT, error) {
		if res := s.UpdateReminder(in.Id, toJSONMap(in.Patch)); res != nil {
			return contract.Transcode[gen.DesktopRemindersUpdateOutputT](res)
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcDesktopRemindersCancel, func(_ context.Context, _ contract.Caller, in gen.DesktopRemindersCancelInputT) (gen.DesktopRemindersCancelOutputT, error) {
		return s.CancelReminder(in.Id), nil
	})
	contract.CallTyped(r, gen.ProcDesktopRemindersSnooze, func(_ context.Context, _ contract.Caller, in gen.DesktopRemindersSnoozeInputT) (gen.DesktopRemindersSnoozeOutputT, error) {
		return s.SnoozeReminder(in.Id, optFloatAny(in.Minutes)), nil
	})
	contract.CallTyped(r, gen.ProcDesktopConfirmAnswer, func(_ context.Context, c contract.Caller, in gen.DesktopConfirmAnswerInputT) (gen.DesktopConfirmAnswerOutputT, error) {
		s.AnswerConfirmFull(c.Surface, in.Id, in.Allow, in.Remember, in.Pick != nil && *in.Pick, in.Session != nil && *in.Session)
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcDesktopReminderAction, func(_ context.Context, c contract.Caller, in gen.DesktopReminderActionInputT) (gen.DesktopReminderActionOutputT, error) {
		s.ReminderAction(c.Surface, in.Id, in.Action, optFloatAny(in.Minutes))
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcDesktopTakeMissedReminders, desktopSlice[gen.DesktopTakeMissedRemindersInputT, gen.DesktopTakeMissedRemindersOutputItem](func(c contract.Caller, _ gen.DesktopTakeMissedRemindersInputT) any {
		return s.TakeMissedFor(c.Surface)
	}))
	contract.CallTyped(r, gen.ProcDesktopTakePendingSummary, func(context.Context, contract.Caller, gen.DesktopTakePendingSummaryInputT) (gen.DesktopTakePendingSummaryOutputT, error) {
		if v := s.TakePendingSummary(); v != nil {
			return contract.Transcode[gen.DesktopTakePendingSummaryOutputT](v)
		}
		return nil, nil
	})
}
