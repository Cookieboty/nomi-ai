package askuser

import (
	"context"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

// Register：ai.userQuestion.pending / ai.userQuestion.answer。
func Register(r *contract.Router, b *Broker) {
	if r == nil || b == nil {
		return
	}
	contract.CallTyped(r, gen.ProcAiUserQuestionPending, func(context.Context, contract.Caller, gen.AiUserQuestionPendingInputT) (gen.AiUserQuestionPendingOutputT, error) {
		out, err := contract.Transcode[gen.AiUserQuestionPendingOutputT](b.Pending())
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	})
	contract.CallTyped(r, gen.ProcAiUserQuestionAnswer, func(_ context.Context, _ contract.Caller, in gen.AiUserQuestionAnswerInputT) (gen.AiUserQuestionAnswerOutputT, error) {
		answers := make([]Answer, len(in.Answers))
		for i, a := range in.Answers {
			custom := ""
			if a.Custom != nil {
				custom = *a.Custom
			}
			answers[i] = Answer{
				QuestionID: a.QuestionId,
				Selected:   a.Selected,
				Custom:     custom,
			}
		}
		details := ""
		if in.Details != nil {
			details = *in.Details
		}
		res := Result{Action: in.Action, Answers: answers, Details: details}
		ok := b.AnswerDispatched(in.Id, res)
		return gen.AiUserQuestionAnswerOutput{Ok: ok}, nil
	})
}
