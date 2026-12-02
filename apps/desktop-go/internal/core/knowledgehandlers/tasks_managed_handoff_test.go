package knowledgehandlers

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"
)

// hangCLI：托管会话的 CLI 底座替身，接下一轮后一直不结束（会话保持忙）
type hangCLI struct{}

func (hangCLI) Capabilities() cr.Capabilities {
	return cr.Capabilities{PermissionModes: []string{"ask"}, Budget: 4096}
}
func (hangCLI) Recover(context.Context, cr.RecoveryRequest) cr.RecoveryResult {
	return cr.RecoveryResult{Kind: cr.RecoveryNew, NativeSessionID: "native_1"}
}
func (hangCLI) Start(context.Context, cr.RuntimeRequest, func(cr.Event) error) cr.SubmitResult {
	return cr.SubmitResult{Kind: cr.SubmitAccepted}
}
func (hangCLI) Cancel(context.Context, cr.AttemptToken) cr.CancelResult { return cr.CancelResult{} }
func (hangCLI) Approve(context.Context, cr.ApprovalDecision) error      { return nil }

type managedHandoffEnv struct {
	svc   *tasks.Service
	store *convstore.Store
	reg   *mainchat.Registry
	r     *contract.Router
}

func newManagedHandoffEnv(t *testing.T) *managedHandoffEnv {
	t.Helper()
	if !convstore.ManagedSupported() {
		t.Skip("managed durability gate")
	}
	svc := tasks.NewService(tasks.ServiceDeps{Root: t.TempDir(), Log: nopLog{}, Notify: func(string, string) {}})
	gate := make(chan struct{})
	stub := &slowStubExec{gate: gate}
	svc.RegisterExecutor("nomi", stub)
	svc.Start()
	t.Cleanup(func() {
		close(gate)
		stub.wg.Wait()
		svc.Stop()
	})
	s := convstore.New(t.TempDir())
	for _, id := range []string{"c_cli", "c_plain"} {
		if _, err := s.Put(json.RawMessage(`{"id":"`+id+`","backend":"nomi"}`), nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	reg := mainchat.New(s, nil)
	t.Cleanup(reg.Close)
	reg.Register("claude", func(string) (cr.Target, error) {
		return cr.Target{
			Runtime:  hangCLI{},
			Identity: cr.NativeIdentity{DriverID: "claude", Transport: "fake", DriverVersion: "1", ResumeProtocol: "none", Executable: "claude", Source: "local", ConfigDir: "/tmp/cfg", Cwd: "/tmp/ws", ConfigGen: 1},
			Env:      cr.CompatibilityKey{PermissionMode: "ask"},
		}, nil
	})
	if err := reg.Adopt("c_cli", "claude", true); err != nil {
		t.Fatal(err)
	}
	r := contract.NewRouter()
	registerTasks(r, Services{
		Tasks:          func() *tasks.Service { return svc },
		AbortChatReq:   func(string) {},
		ManagedHandoff: shellhandlers.ManagedHandoffRecorder(reg),
	})
	return &managedHandoffEnv{svc: svc, store: s, reg: reg, r: r}
}

func (e *managedHandoffEnv) messages(t *testing.T, id string) []map[string]any {
	t.Helper()
	raw, err := e.store.Messages(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []map[string]any{}
	for _, m := range raw {
		var obj map[string]any
		if err := json.Unmarshal(m, &obj); err != nil {
			t.Fatal(err)
		}
		out = append(out, obj)
	}
	return out
}

// CLI 底座的托管会话里直接发后台任务：内核建任务并写两条记录（回复带 handoffTaskId），同一 messageId 重试幂等
func TestHandoffFromChatManagedConversationRecordsByKernel(t *testing.T) {
	e := newManagedHandoffEnv(t)
	task := callOK[tasks.Task](t, e.r, "tasks.handoffFromChat", `{"conversationId":"c_cli","messageId":"m_bg1","userGoal":"扫描仓库全部 TODO"}`)
	if task.ID == "" || task.Origin.Via == nil || *task.Origin.Via != "handoff" || task.Executor.Kind != "nomi" ||
		task.Origin.ConversationID == nil || *task.Origin.ConversationID != "c_cli" {
		t.Fatalf("unexpected task %+v", task)
	}
	msgs := e.messages(t, "c_cli")
	if len(msgs) != 2 || msgs[0]["id"] != "m_bg1" || msgs[0]["content"] != "扫描仓库全部 TODO" ||
		msgs[1]["role"] != "assistant" || msgs[1]["handoffTaskId"] != task.ID || msgs[1]["content"] == "" {
		t.Fatalf("managed conversation records = %+v", msgs)
	}
	before := len(e.svc.Runtime.List())
	again := callOK[tasks.Task](t, e.r, "tasks.handoffFromChat", `{"conversationId":"c_cli","messageId":"m_bg1","userGoal":"扫描仓库全部 TODO"}`)
	if again.ID != task.ID || len(e.svc.Runtime.List()) != before || len(e.messages(t, "c_cli")) != 2 {
		t.Fatalf("retry must reuse the recorded task: %s vs %s", again.ID, task.ID)
	}
}

// 会话正忙（底座这一轮还没结束）：RUNTIME_BUSY，不建任务、不写记录
func TestHandoffFromChatManagedConversationBusyCreatesNothing(t *testing.T) {
	e := newManagedHandoffEnv(t)
	st, err := e.reg.State("c_cli")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.reg.Send(context.Background(), "c_cli", cr.Request{MessageID: "u1", TurnID: "t1", Text: "长任务"}, st.Generation); err != nil {
		t.Fatal(err)
	}
	before := len(e.svc.Runtime.List())
	fr := callRouter(t, e.r, "tasks.handoffFromChat", `{"conversationId":"c_cli","messageId":"m_busy","userGoal":"后台跑"}`)
	if fr.T != "err" || fr.Error == nil || fr.Error.Code != "RUNTIME_BUSY" {
		t.Fatalf("expected RUNTIME_BUSY, got %+v", fr)
	}
	if len(e.svc.Runtime.List()) != before {
		t.Fatal("busy refusal must not create a task")
	}
	for _, m := range e.messages(t, "c_cli") {
		if m["id"] == "m_busy" {
			t.Fatal("busy refusal must not write records")
		}
	}
}

// 非托管会话、或进行中的一轮转后台（有 reqId）：照旧只建任务，记录不由内核写
func TestHandoffFromChatLegacyPathsUnchanged(t *testing.T) {
	e := newManagedHandoffEnv(t)
	plain := callOK[tasks.Task](t, e.r, "tasks.handoffFromChat", `{"conversationId":"c_plain","messageId":"m_p","userGoal":"普通会话"}`)
	if plain.ID == "" || len(e.messages(t, "c_plain")) != 0 {
		t.Fatalf("plain conversation must keep the view-written path: %+v", plain)
	}
	withReq := callOK[tasks.Task](t, e.r, "tasks.handoffFromChat", `{"reqId":"req_1","conversationId":"c_cli","userGoal":"进行中的一轮"}`)
	if withReq.ID == "" || len(e.messages(t, "c_cli")) != 0 {
		t.Fatal("in-flight handoff (reqId) must not write managed records")
	}
}

// 任务建好了但记录写失败：撤回这个任务，错误照常交给视图
func TestManagedHandoffWithdrawsTaskWhenRecordFails(t *testing.T) {
	e := newManagedHandoffEnv(t)
	var made string
	record := func(convID, messageID, userGoal, replyText string, create func() (string, error)) (string, bool, bool, error) {
		id, err := create()
		if err != nil {
			return "", false, true, err
		}
		made = id
		return id, true, true, &contract.Error{Code: "RUNTIME_FAILED", Message: "persist failed"}
	}
	_, handled, err := managedHandoff(e.svc, record, "m_x", tasks.HandoffInput{ConversationID: "c_cli", UserGoal: "后台"})
	var ce *contract.Error
	if !handled || !errors.As(err, &ce) || ce.Code != "RUNTIME_FAILED" {
		t.Fatalf("expected RUNTIME_FAILED, got handled=%v err=%v", handled, err)
	}
	rec := e.svc.Runtime.Get(made)
	if rec == nil || rec.Task.Status != tasks.StatusCancelled {
		t.Fatalf("task must be withdrawn, got %+v", rec)
	}
}
