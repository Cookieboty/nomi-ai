package mainchat

import (
	"context"
	"testing"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
)

type stubLostRuntime struct{}

func (stubLostRuntime) Capabilities() cr.Capabilities {
	return cr.Capabilities{}
}

func (stubLostRuntime) Recover(context.Context, cr.RecoveryRequest) cr.RecoveryResult {
	return cr.RecoveryResult{Kind: cr.RecoveryFallback, Lost: true, Detail: "native session missing"}
}

func (stubLostRuntime) Start(context.Context, cr.RuntimeRequest, func(cr.Event) error) cr.SubmitResult {
	return cr.SubmitResult{Kind: cr.SubmitNotSent}
}

func (stubLostRuntime) Approve(context.Context, cr.ApprovalDecision) error {
	return nil
}

func (stubLostRuntime) Cancel(context.Context, cr.AttemptToken) cr.CancelResult {
	return cr.CancelResult{Kind: cr.CancelUnknown}
}

func TestObservedRuntimeRecoverNilNotifyWithLostDoesNotPanic(t *testing.T) {
	obs := &observedRuntime{
		Runtime: stubLostRuntime{},
		notify:  nil,
	}
	res := obs.Recover(context.Background(), cr.RecoveryRequest{})
	if !res.Lost || res.Kind != cr.RecoveryFallback {
		t.Fatalf("unexpected recovery result: %+v", res)
	}
}
