package claudert

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
)

const fakeClaudeTaskEventsScript = `#!/usr/bin/python3
import sys, json, os
mode = os.environ.get('FAKE_CLAUDE_TASK_MODE', 'fg-bash-ok')
args = sys.argv[1:]
resume = '--resume' in args
sid = args[args.index('--resume' if resume else '--session-id') + 1]
def out(o):
    print(json.dumps(o), flush=True)
n = 0
for line in sys.stdin:
    q = json.loads(line)
    if q['type'] == 'control_request':
        out({'type': 'control_response', 'response': {'subtype': 'success', 'request_id': q['request_id'], 'response': {}}})
    elif q['type'] == 'user':
        n += 1
        out({'type': 'system', 'subtype': 'init', 'session_id': sid, 'permissionMode': 'acceptEdits'})
        q['session_id'] = sid
        out(q)
        if mode == 'fg-bash-ok':
            if n == 1:
                out({'type': 'assistant', 'session_id': sid, 'message': {'content': [{'type': 'tool_use', 'id': 'call_bash_1', 'name': 'Bash', 'input': {'command': 'sleep 2 && echo ok'}}]}})
                out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 'bash_task_1', 'task_type': 'local_bash', 'is_backgrounded': False, 'tool_use_id': 'call_bash_1'})
                out({'type': 'system', 'subtype': 'task_progress', 'session_id': sid, 'task_id': 'bash_task_1', 'description': 'running sleep'})
                out({'type': 'system', 'subtype': 'task_updated', 'session_id': sid, 'task_id': 'bash_task_1', 'patch': {'status': 'running'}})
                out({'type': 'system', 'subtype': 'task_updated', 'session_id': sid, 'task_id': 'bash_task_1', 'patch': {'status': 'completed'}})
                out({'type': 'system', 'subtype': 'task_notification', 'session_id': sid, 'task_id': 'bash_task_1', 'status': 'completed', 'summary': 'ok'})
                out({'type': 'user', 'session_id': sid, 'message': {'content': [{'type': 'tool_result', 'tool_use_id': 'call_bash_1', 'content': 'ok'}]}})
                out({'type': 'assistant', 'session_id': sid, 'message': {'content': [{'type': 'text', 'text': 'done-ok'}]}})
                out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'done-ok'})
            else:
                out({'type': 'system', 'subtype': 'task_progress', 'session_id': sid, 'task_id': 'bash_task_1', 'description': 'stale task id'})
        elif mode == 'fg-bash-nonzero':
            out({'type': 'assistant', 'session_id': sid, 'message': {'content': [{'type': 'tool_use', 'id': 'call_bash_2', 'name': 'Bash', 'input': {'command': 'exit 1'}}]}})
            out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 'bash_task_fail', 'task_type': 'local_bash', 'is_backgrounded': False, 'tool_use_id': 'call_bash_2'})
            out({'type': 'system', 'subtype': 'task_updated', 'session_id': sid, 'task_id': 'bash_task_fail', 'patch': {'status': 'failed', 'error': 'exit code 1'}})
            out({'type': 'system', 'subtype': 'task_notification', 'session_id': sid, 'task_id': 'bash_task_fail', 'status': 'failed', 'summary': 'exit code 1'})
            out({'type': 'user', 'session_id': sid, 'message': {'content': [{'type': 'tool_result', 'tool_use_id': 'call_bash_2', 'is_error': True, 'content': 'exit code 1'}]}})
            out({'type': 'assistant', 'session_id': sid, 'message': {'content': [{'type': 'text', 'text': 'handled-nonzero'}]}})
            out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'handled-nonzero'})
        elif mode == 'local-agent':
            out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 'agent_1', 'task_type': 'local_agent', 'is_backgrounded': False})
        elif mode == 'bg-bash':
            out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 'bash_bg_1', 'task_type': 'local_bash', 'is_backgrounded': True})
        elif mode == 'fg-moved-to-bg':
            out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 'bash_task_move', 'task_type': 'local_bash', 'is_backgrounded': False})
            out({'type': 'system', 'subtype': 'task_updated', 'session_id': sid, 'task_id': 'bash_task_move', 'patch': {'is_backgrounded': True}})
        elif mode == 'unknown-task-progress':
            out({'type': 'system', 'subtype': 'task_progress', 'session_id': sid, 'task_id': 'unknown_1', 'description': 'unregistered'})
        elif mode == 'unknown-task-notification':
            out({'type': 'system', 'subtype': 'task_notification', 'session_id': sid, 'task_id': 'unknown_2', 'status': 'completed'})
        elif mode == 'hook-started':
            out({'type': 'system', 'subtype': 'hook_started', 'session_id': sid, 'hook_name': 'PreToolUse'})
`

func newClaudeTaskEventsRuntime(t *testing.T, convID, mode string) (*Runtime, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(exe, []byte(fakeClaudeTaskEventsScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(dir, "cfg")
	_ = os.MkdirAll(cfgDir, 0o700)
	f := New(func(string) (Config, error) {
		return Config{
			Executable: exe,
			Cwd:        dir,
			ConfigDir:  cfgDir,
			Source:     "thirdParty",
			Model:      "deepseek/deepseek-flash",
			ExtraEnv:   map[string]string{"FAKE_CLAUDE_TASK_MODE": mode},
		}, nil
	})
	target, err := f.Target(convID)
	if err != nil {
		t.Fatal(err)
	}
	return target.Runtime.(*Runtime), func() { f.Release(convID) }
}

func TestClaudeForegroundBashTaskLifecycleAndStaleTurnIsolation(t *testing.T) {
	r, release := newClaudeTaskEventsRuntime(t, "conv-fg-bash-ok", "fg-bash-ok")
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok1 := cr.AttemptToken{ConversationID: "conv-fg-bash-ok", AttemptID: "t1", Generation: 1}
	rec1 := r.Recover(ctx, cr.RecoveryRequest{Token: tok1})
	if rec1.Kind != cr.RecoveryNew || rec1.NativeSessionID == "" {
		t.Fatalf("recover1 = %+v", rec1)
	}

	var mu sync.Mutex
	var gotText string
	var toolTraces []*cr.TraceEntry
	done1 := make(chan cr.Event, 1)
	r.Start(ctx, cr.RuntimeRequest{
		Token:           tok1,
		NativeSessionID: rec1.NativeSessionID,
		Plan:            cr.Plan{ID: "p1", Payload: "run slow command"},
	}, func(e cr.Event) error {
		mu.Lock()
		switch e.Kind {
		case cr.EventText:
			gotText = e.Text
		case cr.EventTrace:
			if e.Trace != nil && e.Trace.Kind == "tool" {
				toolTraces = append(toolTraces, e.Trace)
			}
		case cr.EventCompleted, cr.EventFailed:
			done1 <- e
		}
		mu.Unlock()
		return nil
	})

	ev1 := <-done1
	if ev1.Kind != cr.EventCompleted {
		t.Fatalf("turn1 = %+v, want EventCompleted", ev1)
	}
	mu.Lock()
	text := gotText
	traces := append([]*cr.TraceEntry(nil), toolTraces...)
	mu.Unlock()
	if text != "done-ok" {
		t.Fatalf("turn1 text = %q, want %q", text, "done-ok")
	}
	if len(traces) != 2 || traces[0].ID != "call_bash_1" || traces[0].Tool != "Bash" || traces[0].Status != "start" || traces[1].ID != "call_bash_1" || traces[1].Status != "done" {
		t.Fatalf("unexpected tool traces: %+v", traces)
	}

	// Warm reuse into turn 2; stale task_id from turn 1 must fail closed.
	tok2 := cr.AttemptToken{ConversationID: "conv-fg-bash-ok", AttemptID: "t2", Generation: 2}
	rec2 := r.Recover(ctx, cr.RecoveryRequest{Token: tok2, Previous: cr.Binding{ID: "b1", NativeSessionID: rec1.NativeSessionID}})
	if rec2.Kind != cr.RecoveryResumed {
		t.Fatalf("warm recover = %+v, want RecoveryResumed", rec2)
	}
	done2 := make(chan cr.Event, 1)
	r.Start(ctx, cr.RuntimeRequest{
		Token:           tok2,
		NativeSessionID: rec1.NativeSessionID,
		Plan:            cr.Plan{ID: "p2", Payload: "stale task"},
	}, func(e cr.Event) error {
		if e.Kind == cr.EventCompleted || e.Kind == cr.EventFailed {
			done2 <- e
		}
		return nil
	})
	ev2 := <-done2
	if ev2.Kind != cr.EventFailed || !strings.Contains(ev2.Detail, "background work/hooks unsupported: task_progress") {
		t.Fatalf("turn2 stale task_id = %+v, want EventFailed with task_progress", ev2)
	}
}

func TestClaudeForegroundBashTaskNonZeroExitStillCompletesTurn(t *testing.T) {
	r, release := newClaudeTaskEventsRuntime(t, "conv-fg-bash-nonzero", "fg-bash-nonzero")
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: "conv-fg-bash-nonzero", AttemptID: "t1", Generation: 1}
	rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
	if rec.Kind != cr.RecoveryNew {
		t.Fatalf("recover = %+v", rec)
	}

	var gotText string
	var toolEndStatus string
	done := make(chan cr.Event, 1)
	r.Start(ctx, cr.RuntimeRequest{
		Token:           tok,
		NativeSessionID: rec.NativeSessionID,
		Plan:            cr.Plan{ID: "p1", Payload: "run failing command"},
	}, func(e cr.Event) error {
		switch e.Kind {
		case cr.EventText:
			gotText = e.Text
		case cr.EventTrace:
			if e.Trace != nil && e.Trace.Kind == "tool" && e.Trace.Status != "start" {
				toolEndStatus = e.Trace.Status
			}
		case cr.EventCompleted, cr.EventFailed:
			done <- e
		}
		return nil
	})

	ev := <-done
	if ev.Kind != cr.EventCompleted {
		t.Fatalf("turn = %+v, want EventCompleted", ev)
	}
	if gotText != "handled-nonzero" {
		t.Fatalf("text = %q, want %q", gotText, "handled-nonzero")
	}
	if toolEndStatus != "error" {
		t.Fatalf("toolEndStatus = %q, want %q", toolEndStatus, "error")
	}
}

func TestClaudeUnsupportedTasksAndHooksRemainFailClosed(t *testing.T) {
	cases := []struct {
		mode       string
		wantDetail string
	}{
		{mode: "local-agent", wantDetail: "background work/hooks unsupported: task_started"},
		{mode: "bg-bash", wantDetail: "background work/hooks unsupported: task_started"},
		{mode: "fg-moved-to-bg", wantDetail: "background work/hooks unsupported: task_updated"},
		{mode: "unknown-task-progress", wantDetail: "background work/hooks unsupported: task_progress"},
		{mode: "unknown-task-notification", wantDetail: "background work/hooks unsupported: task_notification"},
		{mode: "hook-started", wantDetail: "background work/hooks unsupported: hook_started"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			convID := "conv-task-fail-" + tc.mode
			r, release := newClaudeTaskEventsRuntime(t, convID, tc.mode)
			defer release()

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			tok := cr.AttemptToken{ConversationID: convID, AttemptID: "a1", Generation: 1}
			rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
			if rec.Kind != cr.RecoveryNew {
				t.Fatalf("recover = %+v", rec)
			}
			done := make(chan cr.Event, 1)
			r.Start(ctx, cr.RuntimeRequest{
				Token:           tok,
				NativeSessionID: rec.NativeSessionID,
				Plan:            cr.Plan{ID: "p1", Payload: "trigger"},
			}, func(e cr.Event) error {
				if e.Kind == cr.EventCompleted || e.Kind == cr.EventFailed {
					done <- e
				}
				return nil
			})
			ev := <-done
			if ev.Kind != cr.EventFailed {
				t.Fatalf("expected EventFailed, got %+v", ev)
			}
			if !strings.Contains(ev.Detail, tc.wantDetail) {
				t.Fatalf("Detail = %q, want containing %q", ev.Detail, tc.wantDetail)
			}
		})
	}
}

func TestClaudeLineLockedForegroundBashTaskGuards(t *testing.T) {
	const sid = "sid-guard"
	mustLine := func(v map[string]any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	newWorker := func(permMode string, withTurn bool, terminal bool) *worker {
		w := &worker{sid: sid, permissionMode: permMode}
		if withTurn {
			w.active = &turn{
				terminal:    terminal,
				fgBashTasks: map[string]bool{},
			}
		}
		return w
	}

	t.Run("inactive_turn_rejects_task_started", func(t *testing.T) {
		w := newWorker("acceptEdits", false, false)
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_started", "session_id": sid,
			"task_id": "t1", "task_type": "local_bash", "is_backgrounded": false,
		}), false)
		if !stop || fail != "background work/hooks unsupported: task_started" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("terminal_turn_rejects_task_started", func(t *testing.T) {
		w := newWorker("acceptEdits", true, true)
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_started", "session_id": sid,
			"task_id": "t1", "task_type": "local_bash", "is_backgrounded": false,
		}), false)
		if !stop || fail != "background work/hooks unsupported: task_started" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("deny_mode_rejects_task_started", func(t *testing.T) {
		w := newWorker("deny", true, false)
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_started", "session_id": sid,
			"task_id": "t1", "task_type": "local_bash", "is_backgrounded": false,
		}), false)
		if !stop || fail != "background work/hooks unsupported: task_started" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("subagent_type_rejected", func(t *testing.T) {
		w := newWorker("acceptEdits", true, false)
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_started", "session_id": sid,
			"task_id": "t1", "task_type": "local_bash", "subagent_type": "Explore", "is_backgrounded": false,
		}), false)
		if !stop || fail != "background work/hooks unsupported: task_started" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("missing_task_type_on_start_rejected", func(t *testing.T) {
		w := newWorker("acceptEdits", true, false)
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_started", "session_id": sid,
			"task_id": "t1", "is_backgrounded": false,
		}), false)
		if !stop || fail != "background work/hooks unsupported: task_started" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("unknown_task_subtype_rejected", func(t *testing.T) {
		w := newWorker("acceptEdits", true, false)
		w.active.fgBashTasks["t1"] = true
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_resumed", "session_id": sid,
			"task_id": "t1",
		}), false)
		if !stop || fail != "background work/hooks unsupported: task_resumed" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("malformed_patch_rejected", func(t *testing.T) {
		w := newWorker("acceptEdits", true, false)
		w.active.fgBashTasks["t1"] = true
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_updated", "session_id": sid,
			"task_id": "t1", "patch": "not-an-object",
		}), false)
		if !stop || fail != "background work/hooks unsupported: task_updated" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("patch_with_subagent_or_non_bash_task_type_rejected", func(t *testing.T) {
		for _, patch := range []map[string]any{
			{"subagent_type": "Explore"},
			{"task_type": "local_agent"},
		} {
			w := newWorker("acceptEdits", true, false)
			w.active.fgBashTasks["t1"] = true
			stop, fail := w.lineLocked(mustLine(map[string]any{
				"type": "system", "subtype": "task_updated", "session_id": sid,
				"task_id": "t1", "patch": patch,
			}), false)
			if !stop || fail != "background work/hooks unsupported: task_updated" {
				t.Fatalf("patch=%v got (%v, %q)", patch, stop, fail)
			}
		}
	})

	t.Run("task_started_with_request_id_rejected_as_request", func(t *testing.T) {
		w := newWorker("acceptEdits", true, false)
		stop, fail := w.lineLocked(mustLine(map[string]any{
			"type": "system", "subtype": "task_started", "session_id": sid,
			"request_id": "req-sneaky",
			"task_id": "t1", "task_type": "local_bash", "is_backgrounded": false,
		}), false)
		if !stop || fail != "unsupported native request event: system" {
			t.Fatalf("got (%v, %q)", stop, fail)
		}
	})

	t.Run("accepted_fg_bash_returns_stop_true_empty_fail", func(t *testing.T) {
		w := newWorker("acceptEdits", true, false)
		for _, msg := range []map[string]any{
			{"type": "system", "subtype": "task_started", "session_id": sid, "task_id": "t1", "task_type": "local_bash", "is_backgrounded": false},
			{"type": "system", "subtype": "task_progress", "session_id": sid, "task_id": "t1", "description": "working"},
			{"type": "system", "subtype": "task_updated", "session_id": sid, "task_id": "t1", "patch": map[string]any{"status": "completed"}},
			{"type": "system", "subtype": "task_notification", "session_id": sid, "task_id": "t1", "status": "completed"},
		} {
			stop, fail := w.lineLocked(mustLine(msg), false)
			if !stop || fail != "" {
				t.Fatalf("msg=%v got (%v, %q), want (true, \"\")", msg["subtype"], stop, fail)
			}
		}
	})
}
