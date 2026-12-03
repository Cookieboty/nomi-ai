package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type fakeMainchatRegistry struct {
	state cr.SessionState
	err   error
}

func (f *fakeMainchatRegistry) State(string) (cr.SessionState, error) {
	return f.state, f.err
}

func (f *fakeMainchatRegistry) Send(context.Context, string, cr.Request, uint64) (cr.AttemptToken, error) {
	return cr.AttemptToken{}, f.err
}

func (f *fakeMainchatRegistry) Cancel(context.Context, string) (cr.CancelResult, error) {
	return cr.CancelResult{}, nil
}

func (f *fakeMainchatRegistry) CancelTurn(context.Context, string, string, uint64) (cr.CancelResult, error) {
	return cr.CancelResult{}, nil
}

func (f *fakeMainchatRegistry) Approve(context.Context, string, cr.AttemptToken, string, bool) error {
	return nil
}

func TestMobilecpSessionSourceFirstMessageAndPartialDedup(t *testing.T) {
	store := convstore.New(t.TempDir())
	if _, err := store.Put(json.RawMessage(`{"id":"c1","name":"Chat 1","backend":"nomi","updatedAt":100}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	reg := &fakeMainchatRegistry{
		state: cr.SessionState{Phase: cr.PhaseRunning, Backend: "claude", Partial: "half"},
	}
	src := newMobilecpSessionSource(store, reg, nil)
	var got []mobilecp.SourceEvent
	src.onEvent = func(_ string, ev mobilecp.SourceEvent) {
		got = append(got, ev)
	}

	// 打开空会话拉取历史：初始化 seenInit["c:c1"]
	h, err := src.History(context.Background(), "c:c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Events) != 1 || !h.Events[0].Partial {
		t.Fatalf("expected 1 partial event in history, got %+v", h.Events)
	}

	// 写入第一条完整消息，emitConvSnapshot 必须立即发出，不被 first=true 跳过
	if err := store.Append(convstore.AppendInput{
		ID:       "c1",
		Messages: []json.RawMessage{json.RawMessage(`{"id":"m1","role":"user","content":"hello","timestamp":101}`)},
	}); err != nil {
		t.Fatal(err)
	}
	src.emitConvSnapshot("c:c1")
	src.emitConvSnapshot("c:c1") // 第二次相同 Partial 不重复发出

	var msgCount, partialCount int
	for _, ev := range got {
		if ev.Type == mobilecp.EventMessage {
			if ev.Message.Partial {
				partialCount++
			} else if ev.Message.ID == "m1" {
				msgCount++
			}
		}
	}
	if msgCount != 1 {
		t.Fatalf("first message count = %d, want 1", msgCount)
	}
	if partialCount != 1 {
		t.Fatalf("partial event count = %d, want 1 (dedup failed)", partialCount)
	}
}

func TestMobilecpSessionSourceSendUnmanagedReturnsUnavailable(t *testing.T) {
	store := convstore.New(t.TempDir())
	if _, err := store.Put(json.RawMessage(`{"id":"c2","name":"API Chat","backend":"nomi","updatedAt":100}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	src := newMobilecpSessionSource(store, &fakeMainchatRegistry{err: os.ErrNotExist}, nil)
	err := src.Send(context.Background(), "c:c2", "hi")
	var pe *mobilecp.Error
	if !errors.As(err, &pe) || pe.Code != mobilecp.CodeUnavailable {
		t.Fatalf("expected UNAVAILABLE error, got %v", err)
	}
}

func TestMobilecpSessionSourceHarnessDeltaAndSafeRecover(t *testing.T) {
	src := newMobilecpSessionSource(nil, nil, nil)
	var got []mobilecp.SourceEvent
	src.onEvent = func(_ string, ev mobilecp.SourceEvent) {
		got = append(got, ev)
	}
	ev := util.NewObj("tabId", "tab-1", "event", util.NewObj("type", "text-delta", "text", "hel"))
	src.harnessEvent("event", ev)
	ev2 := util.NewObj("tabId", "tab-1", "event", util.NewObj("type", "text-delta", "text", "lo"))
	src.harnessEvent("event", ev2)

	if len(got) != 2 || got[1].Message.Text != "hello" || !got[1].Message.Partial {
		t.Fatalf("unexpected delta events: %+v", got)
	}
	if err := callOrchSafe(func() { panic("boom") }); err == nil {
		t.Fatal("callOrchSafe must catch panics")
	}
}
