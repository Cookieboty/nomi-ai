package mainchat

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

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

type scriptRuntime struct {
	stubLostRuntime
	events []cr.Event
}

func (s scriptRuntime) Start(_ context.Context, _ cr.RuntimeRequest, accept func(cr.Event) error) cr.SubmitResult {
	for _, ev := range s.events {
		_ = accept(ev)
	}
	return cr.SubmitResult{Kind: cr.SubmitAccepted}
}

func TestObservedRuntimeThrottlesThinkingTraceAndFlushesToolTraceImmediately(t *testing.T) {
	var streamCalls atomic.Int32
	obs := &observedRuntime{
		Runtime: scriptRuntime{
			events: []cr.Event{
				{Kind: cr.EventTrace, Trace: &cr.TraceEntry{ID: "tc-1", Kind: "tool", Tool: "read_file", Status: "running"}},
				{Kind: cr.EventTrace, Trace: &cr.TraceEntry{ID: "th-1", Kind: "thinking", Detail: "step 1"}},
				{Kind: cr.EventTrace, Trace: &cr.TraceEntry{ID: "th-1", Kind: "thinking", Detail: "step 1 more"}},
			},
		},
		streamNotify: func() {
			streamCalls.Add(1)
		},
	}
	res := obs.Start(context.Background(), cr.RuntimeRequest{}, func(cr.Event) error { return nil })
	if res.Kind != cr.SubmitAccepted {
		t.Fatalf("unexpected submit result: %+v", res)
	}
	// tool 轨迹立刻触发 1 次，紧随其后的连续 thinking 轨迹在 50ms 节流窗口内合并延迟
	if got := streamCalls.Load(); got != 1 {
		t.Fatalf("immediate streamCalls = %d, want 1", got)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if streamCalls.Load() >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := streamCalls.Load(); got != 2 {
		t.Fatalf("throttled streamCalls after window = %d, want 2", got)
	}
}
