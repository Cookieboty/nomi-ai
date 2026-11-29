package codexrt

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

const fakeCodexStreamServer = `import json, sys, os
mode = os.environ.get("FAKE_CODEX_STREAM_MODE", "ok")
def send(o):
    sys.stdout.write(json.dumps(o) + "\n")
    sys.stdout.flush()
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    m = json.loads(line)
    method, mid = m.get("method"), m.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"userAgent": "fake-codex/0"}})
    elif method == "thread/start":
        send({"jsonrpc": "2.0", "id": mid, "result": {"thread": {"id": "th-inv"}}})
    elif method == "turn/start":
        send({"jsonrpc": "2.0", "id": mid, "result": {"turn": {"id": "turn-1"}}})
        send({"jsonrpc": "2.0", "method": "turn/started", "params": {"threadId": "th-inv", "turn": {"id": "turn-1"}}})
        send({"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": {"threadId": "th-inv", "itemId": "m-1", "delta": "head-"}})
        send({"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": {"threadId": "th-inv", "itemId": "m-1", "delta": "tail"}})
        if mode == "fail_after_delta":
            send({"jsonrpc": "2.0", "method": "turn/completed", "params": {"threadId": "th-inv", "turn": {"id": "turn-1", "status": "failed"}}})
        else:
            send({"jsonrpc": "2.0", "method": "turn/completed", "params": {"threadId": "th-inv", "turn": {"id": "turn-1", "status": "completed"}}})
`

func newCodexInvariantRuntime(t *testing.T, mode string) (*Runtime, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	py, err := findPython()
	if err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "server.py")
	if err := os.WriteFile(script, []byte(fakeCodexStreamServer), 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "codex")
	launcher := "#!/bin/sh\nexport FAKE_CODEX_STREAM_MODE=" + mode + "\nexec " + py + " " + script + " \"$@\"\n"
	if err := os.WriteFile(exe, []byte(launcher), 0o700); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(dir, "proj")
	cfgDir := filepath.Join(dir, "cfg")
	_ = os.MkdirAll(proj, 0o700)
	_ = os.MkdirAll(cfgDir, 0o700)
	f := New(func(string) (Config, error) {
		return Config{Executable: exe, Cwd: proj, ConfigDir: cfgDir}, nil
	})
	target, err := f.Target("conv-codex-inv")
	if err != nil {
		t.Fatal(err)
	}
	return target.Runtime.(*Runtime), func() { f.Release("conv-codex-inv") }
}

func TestCodexCancelRefusesFalseStoppedWhenChildDoesNotClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sleep child fixture")
	}
	cmd := exec.Command("sleep", "5")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	tok := cr.AttemptToken{ConversationID: "conv-stop", AttemptID: "a1", Generation: 1}
	w := &worker{
		child:  &nodeproc.Child{Pid: cmd.Process.Pid},
		closed: make(chan struct{}),
	}
	r := &Runtime{
		worker: w,
		token:  tok,
	}

	cctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	res := r.Cancel(cctx, tok)
	if res.Kind != cr.CancelUnknown {
		t.Fatalf("Cancel with unclosed child returned %+v, want CancelUnknown", res)
	}

	// Only after OnClose closes w.closed (and groupGone is true) may Cancel report stopped.
	w.closeOnce.Do(func() { close(w.closed) })
	res2 := r.Cancel(context.Background(), tok)
	if res2.Kind != cr.CancelStopped {
		t.Fatalf("Cancel after closed signal returned %+v, want CancelStopped", res2)
	}
}

func TestCodexStaleCompletedNeverEmitsBackgroundActivity(t *testing.T) {
	r, release := newCodexInvariantRuntime(t, "ok")
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-codex-inv", AttemptID: "a1", Generation: 1}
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
	// Give any stray goroutine in w.fail time to fire if a bug existed.
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	for _, e := range events {
		if e.Kind == cr.EventActivity && e.Work.Background > 0 {
			t.Fatalf("unexpected EventActivity{Background>0} after rejected EventCompleted: %+v", e)
		}
	}
}

func TestCodexCancelRaceAtDoneNeverPublishesCompleted(t *testing.T) {
	r, release := newCodexInvariantRuntime(t, "ok")
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-codex-inv", AttemptID: "a1", Generation: 1}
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

func TestCodexDrainStreamOnDoneNeverDropsTailChunk(t *testing.T) {
	for _, mode := range []string{"ok", "fail_after_delta"} {
		t.Run(mode, func(t *testing.T) {
			r, release := newCodexInvariantRuntime(t, mode)
			defer release()

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			tok := cr.AttemptToken{ConversationID: "conv-codex-inv", AttemptID: "a-" + mode, Generation: 1}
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
			if mode == "fail_after_delta" {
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
