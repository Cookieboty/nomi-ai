package mainchat

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
)

// hangRuntime accepts a turn and never finishes it (the conversation stays busy).
type hangRuntime struct{}

func (hangRuntime) Capabilities() cr.Capabilities {
	return cr.Capabilities{PermissionModes: []string{"ask"}, Budget: 4096}
}
func (hangRuntime) Recover(context.Context, cr.RecoveryRequest) cr.RecoveryResult {
	return cr.RecoveryResult{Kind: cr.RecoveryNew, NativeSessionID: "native_1"}
}
func (hangRuntime) Start(context.Context, cr.RuntimeRequest, func(cr.Event) error) cr.SubmitResult {
	return cr.SubmitResult{Kind: cr.SubmitAccepted}
}
func (hangRuntime) Cancel(context.Context, cr.AttemptToken) cr.CancelResult { return cr.CancelResult{} }
func (hangRuntime) Approve(context.Context, cr.ApprovalDecision) error      { return nil }

func newHandoffRegistry(t *testing.T, id string) (*Registry, *convstore.Store) {
	t.Helper()
	if !convstore.ManagedSupported() {
		t.Skip("managed durability gate")
	}
	s := convstore.New(t.TempDir())
	if _, err := s.Put(json.RawMessage(`{"id":"`+id+`","backend":"nomi","name":"New Chat"}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	r := New(s, nil)
	t.Cleanup(r.Close)
	r.Register("claude", func(string) (cr.Target, error) {
		return cr.Target{
			Runtime:  hangRuntime{},
			Identity: cr.NativeIdentity{DriverID: "claude", Transport: "fake", DriverVersion: "1", ResumeProtocol: "none", Executable: "claude", Source: "local", ConfigDir: "/tmp/cfg", Cwd: "/tmp/ws", ConfigGen: 1},
			Env:      cr.CompatibilityKey{PermissionMode: "ask"},
		}, nil
	})
	if err := r.Adopt(id, "claude", true); err != nil {
		t.Fatal(err)
	}
	return r, s
}

func projected(t *testing.T, s *convstore.Store, id string) []map[string]any {
	t.Helper()
	raw, err := s.Messages(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, m := range raw {
		var obj map[string]any
		if err := json.Unmarshal(m, &obj); err != nil {
			t.Fatal(err)
		}
		out = append(out, obj)
	}
	return out
}

func TestRecordHandoffWritesProjectedTaskCardAndIsIdempotent(t *testing.T) {
	r, s := newHandoffRegistry(t, "c-bg")
	if !r.IsManaged("c-bg") || r.IsManaged("c-missing") {
		t.Fatal("IsManaged must follow the managed authority")
	}
	calls := 0
	create := func() (string, error) { calls++; return "task_42", nil }
	rec := HandoffRecord{MessageID: "m_1", UserGoal: "scan all TODOs", ReplyText: "moved to background"}
	taskID, created, err := r.RecordHandoff("c-bg", rec, create)
	if err != nil || taskID != "task_42" || !created || calls != 1 {
		t.Fatalf("record = %q %v %v (calls %d)", taskID, created, err, calls)
	}
	msgs := projected(t, s, "c-bg")
	if len(msgs) != 2 {
		t.Fatalf("projection = %+v", msgs)
	}
	if msgs[0]["id"] != "m_1" || msgs[0]["role"] != "user" || msgs[0]["content"] != "scan all TODOs" {
		t.Fatalf("user entry = %+v", msgs[0])
	}
	if msgs[1]["id"] != HandoffReplyID("m_1") || msgs[1]["role"] != "assistant" || msgs[1]["handoffTaskId"] != "task_42" || msgs[1]["content"] != "moved to background" {
		t.Fatalf("reply entry must keep handoffTaskId for the task card: %+v", msgs[1])
	}

	// 同一 messageId 重试：返回已记录的任务，不再建
	again, created, err := r.RecordHandoff("c-bg", rec, create)
	if err != nil || again != "task_42" || created || calls != 1 {
		t.Fatalf("retry = %q %v %v (calls %d)", again, created, err, calls)
	}
	if n := len(projected(t, s, "c-bg")); n != 2 {
		t.Fatalf("retry duplicated entries: %d", n)
	}
	// 同一 id 换了内容：冲突，不建任务
	if _, _, err := r.RecordHandoff("c-bg", HandoffRecord{MessageID: "m_1", UserGoal: "other", ReplyText: "x"}, create); !errors.Is(err, ErrHandoffConflict) || calls != 1 {
		t.Fatalf("conflict = %v (calls %d)", err, calls)
	}
	// 记录之后会话照常空闲，可以继续发
	st, err := r.State("c-bg")
	if err != nil || st.Phase != cr.PhaseIdle {
		t.Fatalf("state after record = %+v %v", st.Phase, err)
	}
}

func TestRecordHandoffRefusesBusyConversationBeforeCreatingTask(t *testing.T) {
	r, s := newHandoffRegistry(t, "c-busy")
	st, err := r.State("c-busy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Send(context.Background(), "c-busy", cr.Request{MessageID: "u1", TurnID: "t1", Text: "long job"}, st.Generation); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, created, err := r.RecordHandoff("c-busy", HandoffRecord{MessageID: "m_busy", UserGoal: "bg", ReplyText: "r"}, func() (string, error) {
		calls++
		return "task_x", nil
	})
	if !errors.Is(err, cr.ErrBusy) || created || calls != 0 {
		t.Fatalf("busy conversation must be refused before create: %v created=%v calls=%d", err, created, calls)
	}
	for _, m := range projected(t, s, "c-busy") {
		if m["id"] == "m_busy" {
			t.Fatal("busy refusal must not write entries")
		}
	}
}

func TestRecordHandoffCreateFailureWritesNothing(t *testing.T) {
	r, s := newHandoffRegistry(t, "c-fail")
	boom := errors.New("task storage failed")
	_, created, err := r.RecordHandoff("c-fail", HandoffRecord{MessageID: "m_f", UserGoal: "bg", ReplyText: "r"}, func() (string, error) {
		return "", boom
	})
	if !errors.Is(err, boom) || created {
		t.Fatalf("create error must pass through unchanged: %v created=%v", err, created)
	}
	if n := len(projected(t, s, "c-fail")); n != 0 {
		t.Fatalf("failed create must not write entries: %d", n)
	}
	// 预留已还回：之后同一 id 可以重试成功
	if id, _, err := r.RecordHandoff("c-fail", HandoffRecord{MessageID: "m_f", UserGoal: "bg", ReplyText: "r"}, func() (string, error) { return "task_ok", nil }); err != nil || id != "task_ok" {
		t.Fatalf("retry after create failure = %q %v", id, err)
	}
}
