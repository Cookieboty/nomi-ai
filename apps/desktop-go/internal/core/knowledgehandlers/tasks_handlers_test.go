package knowledgehandlers

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
)

type nopLog struct{}

func (nopLog) Info(string, ...any) {}
func (nopLog) Warn(string, ...any) {}

func TestTaskHandlersRoundTrip(t *testing.T) {
	svc := tasks.NewService(tasks.ServiceDeps{Root: t.TempDir(), Log: nopLog{}, Notify: func(string, string) {}})
	svc.Start()
	r := contract.NewRouter()
	registerTasks(r, Services{Tasks: func() *tasks.Service { return svc }})

	created := callOK[tasks.Task](t, r, "tasks.create", `{"title":"t","goal":"g","trigger":{"kind":"manual"},
		"executor":{"kind":"notify","text":"hi"},"grant":{"level":0,"paths":[],"connections":[]}}`)
	id := created.ID
	if res := callOK[tasks.CmdResult](t, r, "tasks.runNow", `{"id":"`+id+`"}`); !res.OK {
		t.Fatal(res)
	}
	rec := callOK[*tasks.Record](t, r, "tasks.get", `{"id":"`+id+`"}`)
	if rec.Task.Status != tasks.StatusDone || rec.Task.Grant.Version != 1 {
		t.Fatalf("%+v", rec.Task)
	}
	if missing := callOK[*tasks.Record](t, r, "tasks.get", `{"id":"missing"}`); missing != nil {
		t.Fatalf("expected nil for missing task, got %+v", missing)
	}
	if res := callOK[tasks.CmdResult](t, r, "tasks.decide", `{"id":"`+id+`","approve":true}`); res.OK || res.Reason != "illegal" {
		t.Fatal(res)
	}
	if res := callOK[tasks.CmdResult](t, r, "tasks.archive", `{"id":"`+id+`"}`); !res.OK {
		t.Fatal(res)
	}
	if res := callOK[tasks.CmdResult](t, r, "tasks.unarchive", `{"id":"`+id+`"}`); !res.OK {
		t.Fatal(res)
	}
	resArch := callOK[gen.TasksArchiveAllEndedOutput](t, r, "tasks.archiveAllEnded", `null`)
	if resArch.Archived != 1 {
		t.Fatalf("expected archived=1, got %+v", resArch)
	}
	if !callOK[bool](t, r, "tasks.remove", `{"id":"`+id+`"}`) {
		t.Fatal("remove")
	}

	// 验证 tasks.update(goal/doneWhen/acceptance/priority null), tasks.appendQueued, tasks.followUp(updateGoal), tasks.handoffFromChat
	abortedReq := ""
	gate := make(chan struct{})
	stub := &slowStubExec{gate: gate}
	svc.RegisterExecutor("nomi", stub)
	t.Cleanup(func() {
		close(gate)
		stub.wg.Wait()
	})
	rExt := contract.NewRouter()
	registerTasks(rExt, Services{
		Tasks:        func() *tasks.Service { return svc },
		AbortChatReq: func(reqID string) { abortedReq = reqID },
		ResolveWorkspace: func(projectID any) (string, []string) {
			if projectID == "proj_1" {
				return "/repo", []string{"/repo"}
			}
			return "", nil
		},
	})
	svc.Runtime.SetMaxConcurrent(1)
	tBusy := callOK[tasks.Task](t, r, "tasks.create", `{"title":"busy","goal":"g","trigger":{"kind":"manual"},
		"executor":{"kind":"nomi","tools":["read"]},"grant":{"level":1,"paths":[],"connections":[]}}`)
	callOK[tasks.CmdResult](t, r, "tasks.runNow", `{"id":"`+tBusy.ID+`"}`)
	tQueued := callOK[tasks.Task](t, r, "tasks.create", `{"title":"q","goal":"orig goal","trigger":{"kind":"manual"},
		"executor":{"kind":"nomi","tools":["read"]},"grant":{"level":1,"paths":[],"connections":[]},"priority":"high"}`)
	callOK[tasks.CmdResult](t, r, "tasks.runNow", `{"id":"`+tQueued.ID+`"}`)
	rApp := callOK[tasks.CmdResult](t, rExt, "tasks.appendQueued", `{"id":"`+tQueued.ID+`","text":"加一条说明"}`)
	if !rApp.OK {
		t.Fatalf("appendQueued failed: %+v", rApp)
	}
	uVal := callOK[tasks.Task](t, rExt, "tasks.update", `{"id":"`+tQueued.ID+`","goal":"new goal","doneWhen":"done text","acceptance":"auto","priority":null}`)
	if uVal.Goal != "new goal" || uVal.Acceptance != "auto" || uVal.Priority != nil {
		t.Fatalf("update goal/doneWhen/acceptance/priority failed: %+v", uVal)
	}
	ht := callOK[tasks.Task](t, rExt, "tasks.handoffFromChat", `{"reqId":"req_1","conversationId":"conv_9","projectId":"proj_1","userGoal":"帮我查全仓问题","partialContent":"已查了一半"}`)
	if abortedReq != "req_1" {
		t.Fatalf("handoffFromChat did not abort req: %q", abortedReq)
	}
	if ht.Origin.Via == nil || *ht.Origin.Via != "handoff" || ht.Executor.Cwd == nil || *ht.Executor.Cwd != "/repo" {
		t.Fatalf("unexpected handoff task: %+v", ht)
	}
	if fr := callRouter(t, r, "tasks.update", `{"id":"task_x","title":"y"}`); fr.T != "err" || fr.Error == nil || fr.Error.Code != "TASKS_NOT_FOUND" {
		t.Fatalf("expected TASKS_NOT_FOUND, got %+v", fr)
	}
	rNil := contract.NewRouter()
	registerTasks(rNil, Services{})
	if fr := callRouter(t, rNil, "tasks.list", `null`); fr.T != "err" || fr.Error == nil || fr.Error.Code != "UNAVAILABLE" {
		t.Fatalf("expected UNAVAILABLE, got %+v", fr)
	}
}

func TestTaskHandlersEvents(t *testing.T) {
	svc := tasks.NewService(tasks.ServiceDeps{Root: t.TempDir(), Log: nopLog{}, Notify: func(string, string) {}})
	svc.RegisterSource(tasks.NewWebSource(tasks.WebSourceDeps{}))
	svc.Start()
	defer svc.Stop()
	r := contract.NewRouter()
	registerTasks(r, Services{Tasks: func() *tasks.Service { return svc }})

	fr := callRouter(t, r, "tasks.create", `{"title":"t","goal":"g",
		"trigger":{"kind":"event","sourceId":"web","filter":{},"mode":"observe"},
		"executor":{"kind":"notify","text":"hi"},"grant":{"level":0,"paths":[],"connections":[]}}`)
	if fr.T != "err" || fr.Error == nil || fr.Error.Code != "TASKS_BAD_TRIGGER" {
		t.Fatalf("expected TASKS_BAD_TRIGGER, got %+v", fr)
	}
	v := callOK[tasks.Task](t, r, "tasks.create", `{"title":"t","goal":"g",
		"trigger":{"kind":"event","sourceId":"web","filter":{"url":"https://example.com/"},"mode":"observe"},
		"executor":{"kind":"notify","text":"hi"},"grant":{"level":0,"paths":[],"connections":[]}}`)
	id := v.ID
	evFr := callRouter(t, r, "tasks.events", `{"id":"`+id+`"}`)
	if evFr.T != "res" {
		t.Fatalf("tasks.events failed: %+v", evFr)
	}
	b, _ := json.Marshal(evFr.Output)
	if string(b) != `{"observed":[],"sources":["web"]}` {
		t.Fatalf("unexpected tasks.events json: %s", b)
	}
	if res := callOK[tasks.CmdResult](t, r, "tasks.processObserved", `{"id":"`+id+`"}`); res.Reason != "empty" {
		t.Fatal(res)
	}
	if res := callOK[bool](t, r, "tasks.clearObserved", `{"id":"`+id+`"}`); !res {
		t.Fatal(res)
	}
	m := callOK[*tasks.Task](t, r, "tasks.setMode", `{"id":"`+id+`","mode":"act"}`)
	if m == nil || m.Trigger.Mode == nil || *m.Trigger.Mode != "act" {
		t.Fatal(m)
	}
}

// 授权里的连接能力不合法：tasks.create / tasks.grant 都映射成 TASKS_BAD_GRANT
func TestTaskHandlersBadGrant(t *testing.T) {
	svc := tasks.NewService(tasks.ServiceDeps{Root: t.TempDir(), Log: nopLog{}, Notify: func(string, string) {}})
	svc.Start()
	defer svc.Stop()
	r := contract.NewRouter()
	registerTasks(r, Services{Tasks: func() *tasks.Service { return svc }})

	fr := callRouter(t, r, "tasks.create", `{"title":"t","goal":"g","trigger":{"kind":"manual"},
		"executor":{"kind":"nomi","tools":["read"]},"grant":{"level":3,"paths":[],
		"connections":[{"connectionId":"conn_1","capabilities":["github.comment"],"resources":["o/r"]}]}}`)
	if fr.T != "err" || fr.Error == nil || fr.Error.Code != "TASKS_BAD_GRANT" {
		t.Fatalf("expected TASKS_BAD_GRANT, got %+v", fr)
	}
	v := callOK[tasks.Task](t, r, "tasks.create", `{"title":"t","goal":"g","trigger":{"kind":"manual"},
		"executor":{"kind":"nomi","tools":["read"]},"grant":{"level":1,"paths":[],"connections":[]}}`)
	id := v.ID
	fr2 := callRouter(t, r, "tasks.grant", `{"id":"`+id+`","grant":{"level":4,"paths":[],
		"connections":[{"connectionId":"conn_1","capabilities":["github.merge"],"resources":["o/r"]}]}}`)
	if fr2.T != "err" || fr2.Error == nil || fr2.Error.Code != "TASKS_BAD_GRANT" {
		t.Fatalf("expected TASKS_BAD_GRANT, got %+v", fr2)
	}
}

type slowStubExec struct {
	gate chan struct{}
	wg   sync.WaitGroup
}

func (e *slowStubExec) Prepare(t tasks.Task) (tasks.ExecutionSnapshot, *tasks.TaskError) {
	return tasks.ExecutionSnapshot{GrantVersion: t.Grant.Version}, nil
}

func (e *slowStubExec) Start(ctx tasks.AttemptContext) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		<-e.gate
		ctx.Report.Completed(tasks.AttemptResult{Summary: "ok"})
	}()
}

func (e *slowStubExec) Resume(string, int, tasks.Answer) {}

func (e *slowStubExec) Stop(string, int, string) {}

func TestTaskHandlersUpdateModel(t *testing.T) {
	svc := tasks.NewService(tasks.ServiceDeps{Root: t.TempDir(), Log: nopLog{}, Notify: func(string, string) {}})
	svc.Start()
	defer svc.Stop()
	r := contract.NewRouter()
	registerTasks(r, Services{Tasks: func() *tasks.Service { return svc }})

	v := callOK[tasks.Task](t, r, "tasks.create", `{"title":"t","goal":"g","trigger":{"kind":"manual"},
		"executor":{"kind":"nomi","tools":["read"]},"grant":{"level":1,"paths":[],"connections":[]}}`)
	id := v.ID

	ut := callOK[tasks.Task](t, r, "tasks.update", `{"id":"`+id+`","model":"openai/gpt-5.4","reasoningEffort":"high"}`)
	if ut.Executor.Model == nil || *ut.Executor.Model != "openai/gpt-5.4" ||
		ut.Executor.ReasoningEffort == nil || *ut.Executor.ReasoningEffort != "high" {
		t.Fatalf("unexpected executor after update: %+v", ut.Executor)
	}

	fr := callRouter(t, r, "tasks.update", `{"id":"`+id+`","model":"not-a-ref"}`)
	if fr.T != "err" || fr.Error == nil || fr.Error.Code != "BAD_INPUT" {
		t.Fatalf("expected BAD_INPUT, got %+v", fr)
	}
}
