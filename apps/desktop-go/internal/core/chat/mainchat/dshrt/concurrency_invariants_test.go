package dshrt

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

func newDshScriptRuntime(t *testing.T, script string) (*Runtime, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script fixture")
	}
	dir := t.TempDir()
	proj := filepath.Join(dir, "proj")
	cfg := filepath.Join(dir, "dsh-home")
	for _, d := range []string{proj, cfg} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(dir, "dsh")
	if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	f := New("dsh", func(string) (Config, error) {
		return Config{BackendID: "dsh", Executable: exe, Cwd: proj, ConfigDir: cfg}, nil
	})
	target, err := f.Target("conv-dsh-inv")
	if err != nil {
		t.Fatal(err)
	}
	return target.Runtime.(*Runtime), func() { f.Release("conv-dsh-inv") }
}

func TestDshDrainStreamOnDoneNeverDropsTailChunk(t *testing.T) {
	cases := []struct {
		name      string
		script    string
		wantKind  cr.EventKind
		wantThink string
		wantText  string
	}{
		{
			name: "ok_flush_before_final",
			script: `#!/bin/sh
printf '%s\n' '{"type":"thinking","text":"think-tail"}'
printf '%s\n' '{"type":"text","text":"head-"}'
printf '%s\n' '{"type":"text","text":"tail"}'
printf '%s\n' '{"type":"final","text":"head-\n\ntail"}'
exit 0
`,
			wantKind:  cr.EventCompleted,
			wantThink: "think-tail",
			wantText:  "head-\n\ntail",
		},
		{
			name: "crash_after_unterminated_tail",
			script: `#!/bin/sh
printf '%s\n' '{"type":"thinking","text":"think-tail"}'
printf '%s' '{"type":"text","text":"crash-tail"}'
exit 1
`,
			wantKind:  cr.EventFailed,
			wantThink: "think-tail",
			wantText:  "crash-tail",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, release := newDshScriptRuntime(t, tc.script)
			defer release()

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			tok := cr.AttemptToken{ConversationID: "conv-dsh-inv", AttemptID: "d-" + tc.name, Generation: 1}
			rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
			if rec.Kind != cr.RecoveryNew {
				t.Fatalf("recover = %+v", rec)
			}

			var mu sync.Mutex
			var gotText, gotThink strings.Builder
			done := make(chan cr.Event, 1)
			r.Start(ctx, cr.RuntimeRequest{
				Token:           tok,
				NativeSessionID: rec.NativeSessionID,
				Plan:            cr.Plan{ID: "p1", Payload: "hi"},
			}, func(e cr.Event) error {
				switch e.Kind {
				case cr.EventStream:
					mu.Lock()
					gotText.WriteString(e.Text)
					gotThink.WriteString(e.Thinking)
					mu.Unlock()
				case cr.EventCompleted, cr.EventFailed:
					done <- e
				}
				return nil
			})

			ev := <-done
			if ev.Kind != tc.wantKind {
				t.Fatalf("terminal = %+v, want %s", ev, tc.wantKind)
			}
			mu.Lock()
			textStr, thinkStr := gotText.String(), gotThink.String()
			mu.Unlock()
			if textStr != tc.wantText || thinkStr != tc.wantThink {
				t.Fatalf("streamed=(text:%q, think:%q), want (text:%q, think:%q)", textStr, thinkStr, tc.wantText, tc.wantThink)
			}
		})
	}
}

func TestDshCancelRaceAtDoneNeverPublishesCompleted(t *testing.T) {
	script := `#!/bin/sh
printf '%s\n' '{"type":"text","text":"dsh-ok"}'
printf '%s\n' '{"type":"final","text":"dsh-ok"}'
exit 0
`
	r, release := newDshScriptRuntime(t, script)
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-dsh-inv", AttemptID: "d-cancel", Generation: 1}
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
