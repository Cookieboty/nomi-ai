package acprt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
)

func newAcpInvariantRuntime(t *testing.T) (*Runtime, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper fixture")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	proj := filepath.Join(dir, "proj")
	cfg := filepath.Join(dir, "cfg")
	for _, d := range []string{proj, cfg} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GO_ACP_HELPER_MODE", "stream_generic")
	wrapper := filepath.Join(dir, "acp-cli")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestHelperAcpProcess$\n", exe)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	f := New("grok", func(string) (Config, error) {
		return Config{
			BackendID:  "grok",
			Executable: wrapper,
			Cwd:        proj,
			ConfigDir:  cfg,
			Source:     "local",
			Model:      "grok-4",
			Effort:     "high",
		}, nil
	})
	target, err := f.Target("conv-acp-inv")
	if err != nil {
		t.Fatal(err)
	}
	return target.Runtime.(*Runtime), func() { f.Release("conv-acp-inv") }
}

func TestAcpStaleCompletedNeverEmitsBackgroundActivity(t *testing.T) {
	r, release := newAcpInvariantRuntime(t)
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-acp-inv", AttemptID: "a1", Generation: 1}
	rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
	if rec.Kind != cr.RecoveryNew {
		t.Fatalf("recover = %+v", rec)
	}

	var mu sync.Mutex
	var events []cr.Event
	rejectedCompleted := make(chan struct{})
	res := r.Start(ctx, cr.RuntimeRequest{
		Token:           tok,
		NativeSessionID: rec.NativeSessionID,
		Plan:            cr.Plan{ID: "p1", Payload: "hi"},
	}, func(e cr.Event) error {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
		if e.Kind == cr.EventCompleted {
			close(rejectedCompleted)
			return cr.ErrStaleEvent
		}
		return nil
	})
	if res.Kind != cr.SubmitAccepted {
		t.Fatalf("start = %+v", res)
	}
	<-rejectedCompleted
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	for _, e := range events {
		if e.Kind == cr.EventActivity && e.Work.Background > 0 {
			t.Fatalf("unexpected EventActivity{Background>0} after rejected EventCompleted: %+v", e)
		}
	}
}

func TestAcpCancelRaceAtDoneNeverPublishesCompleted(t *testing.T) {
	r, release := newAcpInvariantRuntime(t)
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-acp-inv", AttemptID: "a1", Generation: 1}
	rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
	if rec.Kind != cr.RecoveryNew {
		t.Fatalf("recover = %+v", rec)
	}

	terminal := make(chan cr.Event, 2)
	var mu sync.Mutex
	var sawCompleted bool
	r.Start(ctx, cr.RuntimeRequest{
		Token:           tok,
		NativeSessionID: rec.NativeSessionID,
		Plan:            cr.Plan{ID: "p1", Payload: "hi"},
	}, func(e cr.Event) error {
		if e.Kind == cr.EventText {
			cancel()
		}
		if e.Kind == cr.EventCompleted {
			mu.Lock()
			sawCompleted = true
			mu.Unlock()
			terminal <- e
		}
		if e.Kind == cr.EventFailed {
			terminal <- e
		}
		return nil
	})

	ev := <-terminal
	mu.Lock()
	completed := sawCompleted
	mu.Unlock()
	if completed || ev.Kind != cr.EventFailed {
		t.Fatalf("expected EventFailed without EventCompleted when canceled before unwatch, got %+v (sawCompleted=%v)", ev, completed)
	}
}
