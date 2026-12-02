package claudert

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
)

// fakeClaudeTaskScript 按用户消息内容模拟 Claude Code 2.1.332/334 的 task 旁路事件：
// 前台长命令会被提升成 local_bash 任务（is_backgrounded=false），子代理/后台任务
// 则是真正的后台工作。
const fakeClaudeTaskScript = `#!/usr/bin/python3
import sys, json
args = sys.argv[1:]
resume = '--resume' in args
sid = args[args.index('--resume' if resume else '--session-id') + 1]
def out(o):
    print(json.dumps(o), flush=True)
for line in sys.stdin:
    q = json.loads(line)
    if q['type'] == 'control_request':
        out({'type': 'control_response', 'response': {'subtype': 'success', 'request_id': q['request_id'], 'response': {}}})
        continue
    if q['type'] != 'user':
        continue
    content = q.get('message', {}).get('content')
    mode = content if isinstance(content, str) else 'simple'
    out({'type': 'system', 'subtype': 'init', 'session_id': sid, 'permissionMode': 'default'})
    q['session_id'] = sid
    out(q)
    out({'type': 'assistant', 'session_id': sid, 'message': {'content': [{'type': 'thinking', 'thinking': 'plan'}]}})
    if mode == 'foreground-shell':
        out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 't1', 'task_type': 'local_bash', 'is_backgrounded': False, 'description': 'go test'})
        out({'type': 'system', 'subtype': 'task_progress', 'session_id': sid, 'task_id': 't1', 'description': 'running'})
        out({'type': 'system', 'subtype': 'task_updated', 'session_id': sid, 'task_id': 't1', 'patch': {'status': 'completed', 'is_backgrounded': False}})
        out({'type': 'system', 'subtype': 'task_notification', 'session_id': sid, 'task_id': 't1', 'status': 'completed'})
        out({'type': 'assistant', 'session_id': sid, 'message': {'content': [{'type': 'text', 'text': 'shell ok'}]}})
        out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'shell ok'})
    elif mode == 'background-shell':
        out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 't2', 'task_type': 'local_bash', 'is_backgrounded': True, 'description': 'sleep'})
        out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'should not happen'})
    elif mode == 'subagent':
        out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 't3', 'task_type': 'local_agent', 'is_backgrounded': True, 'description': 'explore'})
        out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'should not happen'})
    elif mode == 'moved-background':
        out({'type': 'system', 'subtype': 'task_started', 'session_id': sid, 'task_id': 't4', 'task_type': 'local_bash', 'is_backgrounded': False, 'description': 'go build'})
        out({'type': 'system', 'subtype': 'task_updated', 'session_id': sid, 'task_id': 't4', 'patch': {'status': 'running', 'is_backgrounded': True}})
        out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'should not happen'})
    elif mode == 'orphan-task-updated':
        out({'type': 'system', 'subtype': 'task_updated', 'session_id': sid, 'task_id': 't9', 'patch': {'status': 'running'}})
        out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'should not happen'})
    else:
        out({'type': 'result', 'subtype': 'success', 'is_error': False, 'session_id': sid, 'result': 'ok'})
`

func runClaudeTaskTurn(t *testing.T, mode string) (cr.Event, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(exe, []byte(fakeClaudeTaskScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(dir, "cfg")
	_ = os.MkdirAll(cfgDir, 0o700)
	f := New(func(string) (Config, error) {
		return Config{Executable: exe, Cwd: dir, ConfigDir: cfgDir}, nil
	})
	conv := "conv-task-" + mode
	defer f.Release(conv)
	target, err := f.Target(conv)
	if err != nil {
		t.Fatal(err)
	}
	r := target.Runtime.(*Runtime)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok := cr.AttemptToken{ConversationID: conv, AttemptID: "a1", Generation: 1}
	rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
	if rec.Kind != cr.RecoveryNew || rec.NativeSessionID == "" {
		t.Fatalf("recover = %+v", rec)
	}
	var text string
	done := make(chan cr.Event, 1)
	res := r.Start(ctx, cr.RuntimeRequest{
		Token:           tok,
		NativeSessionID: rec.NativeSessionID,
		Plan:            cr.Plan{ID: "p1", Payload: mode},
	}, func(e cr.Event) error {
		if e.Kind == cr.EventText {
			text += e.Text
		}
		if e.Kind == cr.EventCompleted || e.Kind == cr.EventFailed {
			done <- e
		}
		return nil
	})
	if res.Kind != cr.SubmitAccepted {
		t.Fatalf("start = %+v", res)
	}
	select {
	case ev := <-done:
		return ev, text
	case <-ctx.Done():
		t.Fatal("turn timed out")
		return cr.Event{}, ""
	}
}

// TestClaudeRuntimeForegroundShellTaskEvents：前台慢命令被提升为 local_bash 任务时，
// task_* 旁路事件不能终止整轮；命令结果与回复照常送达。
func TestClaudeRuntimeForegroundShellTaskEvents(t *testing.T) {
	ev, text := runClaudeTaskTurn(t, "foreground-shell")
	if ev.Kind != cr.EventCompleted {
		t.Fatalf("turn = %+v", ev)
	}
	if text != "shell ok" {
		t.Fatalf("text = %q", text)
	}
}

// TestClaudeRuntimeTaskEventsFailClosed：真正的后台工作仍然 fail closed。
func TestClaudeRuntimeTaskEventsFailClosed(t *testing.T) {
	for _, mode := range []string{"background-shell", "subagent", "moved-background", "orphan-task-updated"} {
		t.Run(mode, func(t *testing.T) {
			ev, _ := runClaudeTaskTurn(t, mode)
			if ev.Kind != cr.EventFailed {
				t.Fatalf("turn = %+v", ev)
			}
			if !strings.Contains(ev.Detail, "background work/hooks unsupported: task_") {
				t.Fatalf("detail = %q", ev.Detail)
			}
		})
	}
}
