package claudert

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
)

const fakeClaudeInvariantScript = `#!/usr/bin/python3
import sys, json, os
mode = os.environ.get('FAKE_CLAUDE_INV_MODE', 'ok')
args = sys.argv[1:]
resume = '--resume' in args
sid = args[args.index('--resume' if resume else '--session-id') + 1]
def out(o):
    print(json.dumps(o), flush=True)
for line in sys.stdin:
    q = json.loads(line)
    if q['type'] == 'control_request':
        out({'type': 'control_response', 'response': {'subtype': 'success', 'request_id': q['request_id'], 'response': {}}})
    elif q['type'] == 'user':
        out({'type': 'system', 'subtype': 'init', 'session_id': sid, 'permissionMode': 'default'})
        q['session_id'] = sid
        out(q)
        out({'type': 'stream_event', 'session_id': sid, 'event': {'type': 'content_block_delta', 'delta': {'type': 'text_delta', 'text': 'head-'}}})
        out({'type': 'stream_event', 'session_id': sid, 'event': {'type': 'content_block_delta', 'delta': {'type': 'text_delta', 'text': 'tail'}}})
        if mode == 'crash_after_delta':
            sys.exit(1)
        out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'head-tail'})
`

func newClaudeInvariantRuntime(t *testing.T, mode string) (*Runtime, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(exe, []byte(fakeClaudeInvariantScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(dir, "cfg")
	_ = os.MkdirAll(cfgDir, 0o700)
	t.Setenv("FAKE_CLAUDE_INV_MODE", mode)
	f := New(func(string) (Config, error) {
		return Config{Executable: exe, Cwd: dir, ConfigDir: cfgDir}, nil
	})
	target, err := f.Target("conv-claude-inv")
	if err != nil {
		t.Fatal(err)
	}
	return target.Runtime.(*Runtime), func() { f.Release("conv-claude-inv") }
}

func TestClaudeStaleCompletedNeverEmitsBackgroundActivity(t *testing.T) {
	r, release := newClaudeInvariantRuntime(t, "ok")
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-claude-inv", AttemptID: "c1", Generation: 1}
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

func TestClaudeCancelRaceAtDoneNeverPublishesCompleted(t *testing.T) {
	r, release := newClaudeInvariantRuntime(t, "ok")
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-claude-inv", AttemptID: "c1", Generation: 1}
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

func TestClaudeDrainStreamOnDoneNeverDropsTailChunk(t *testing.T) {
	for _, mode := range []string{"ok", "crash_after_delta"} {
		t.Run(mode, func(t *testing.T) {
			r, release := newClaudeInvariantRuntime(t, mode)
			defer release()

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			tok := cr.AttemptToken{ConversationID: "conv-claude-inv", AttemptID: "c-" + mode, Generation: 1}
			rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
			if rec.Kind != cr.RecoveryNew {
				t.Fatalf("recover = %+v", rec)
			}

			var mu sync.Mutex
			var streamed strings.Builder
			done := make(chan cr.Event, 1)
			r.Start(ctx, cr.RuntimeRequest{
				Token:           tok,
				NativeSessionID: rec.NativeSessionID,
				Plan:            cr.Plan{ID: "p1", Payload: "hi"},
			}, func(e cr.Event) error {
				switch e.Kind {
				case cr.EventStream:
					mu.Lock()
					streamed.WriteString(e.Text)
					mu.Unlock()
				case cr.EventCompleted, cr.EventFailed:
					done <- e
				}
				return nil
			})

			ev := <-done
			wantKind := cr.EventCompleted
			if mode == "crash_after_delta" {
				wantKind = cr.EventFailed
			}
			if ev.Kind != wantKind {
				t.Fatalf("terminal = %+v, want %s", ev, wantKind)
			}
			mu.Lock()
			got := streamed.String()
			mu.Unlock()
			if got != "head-tail" {
				t.Fatalf("streamed text = %q, want %q", got, "head-tail")
			}
		})
	}
}
