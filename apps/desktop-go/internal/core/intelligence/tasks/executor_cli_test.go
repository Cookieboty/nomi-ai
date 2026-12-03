package tasks

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var errCliStopped = errors.New("stopped")

type fakeCliTab struct {
	cwd, mode, effort, callID string
	takenOver                 bool
}

// fakeCli：假的编排器；SendTab 阻塞到测试 finish / stop
type fakeCli struct {
	mu        sync.Mutex
	bins      map[string]bool
	tabs      map[string]*fakeCliTab
	replies   []string
	sends     []string
	sendTabs  []string
	listeners map[int]func(CliTabEvent)
	nextL     int
	done      chan struct {
		text string
		err  error
	}
	n int
}

func newFakeCli(bins map[string]bool) *fakeCli {
	return &fakeCli{bins: bins, tabs: map[string]*fakeCliTab{}, listeners: map[int]func(CliTabEvent){},
		done: make(chan struct {
			text string
			err  error
		}, 4)}
}

func (f *fakeCli) Bins() map[string]bool { return f.bins }
func (f *fakeCli) CreateTab(o CliCreateTab) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	id := fmt.Sprintf("tab_%d", f.n)
	f.tabs[id] = &fakeCliTab{cwd: o.Cwd, mode: o.PermissionMode, effort: o.ReasoningEffort, callID: o.CallID}
	return id, nil
}
func (f *fakeCli) HasTab(id string) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.tabs[id] != nil }
func (f *fakeCli) SendTab(id, prompt string) (CliSendResult, error) {
	f.mu.Lock()
	f.sends = append(f.sends, prompt)
	f.sendTabs = append(f.sendTabs, id)
	f.mu.Unlock()
	r := <-f.done
	return CliSendResult{Text: r.text}, r.err
}
func (f *fakeCli) CancelTab(string) {
	f.done <- struct {
		text string
		err  error
	}{"", errCliStopped}
}
func (f *fakeCli) ReplyPermission(tabID, requestID string, allow bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, fmt.Sprintf("%s/%s/%v", tabID, requestID, allow))
	return true
}
func (f *fakeCli) TakenOver(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tabs[id] != nil && f.tabs[id].takenOver
}
func (f *fakeCli) OnEvent(fn func(CliTabEvent)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextL++
	k := f.nextL
	f.listeners[k] = fn
	return func() { f.mu.Lock(); delete(f.listeners, k); f.mu.Unlock() }
}
func (f *fakeCli) IsStopped(err error) bool { return errors.Is(err, errCliStopped) }
func (f *fakeCli) emit(e CliTabEvent) {
	f.mu.Lock()
	ls := []func(CliTabEvent){}
	for _, fn := range f.listeners {
		ls = append(ls, fn)
	}
	f.mu.Unlock()
	for _, fn := range ls {
		fn(e)
	}
}
func (f *fakeCli) finish(text string) {
	f.done <- struct {
		text string
		err  error
	}{text, nil}
}
func (f *fakeCli) sendCount() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sends) }

func newCliHarness(t *testing.T, bins map[string]bool) (*Runtime, *fakeCli) {
	f := newFakeCli(bins)
	exec := NewCliExecutor(CliDeps{
		Harness: f,
		PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
			return CliIsolation{Kind: "worktree", Cwd: "/wt/" + key, SourceCwd: cwd, GitRoot: cwd, WorktreePath: "/wt/" + key}, nil
		},
		GitChanged: func(cwd string) []string {
			if strings.HasPrefix(cwd, "/wt/") {
				return []string{"src/a.ts"}
			}
			return nil
		},
		BuildPrompt: func(goal, _, _, _ string) string { return "GOAL:" + goal },
		ParseReport: func(text string) *CliReport {
			if strings.Contains(text, "[nomi-report]") {
				return &CliReport{Done: "修好了", ChangedFiles: []string{"src/a.ts"}}
			}
			return nil
		},
		DirOk: func(d string) bool { return d == "/repo" },
	})
	var ids int
	var idMu sync.Mutex
	rt := NewRuntime(RuntimeDeps{Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
		Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
		NewID: func(p string) string { idMu.Lock(); defer idMu.Unlock(); ids++; return fmt.Sprintf("%s_%d", p, ids) },
		Log:   &nopLog{}})
	rt.Start()
	return rt, f
}

func cliTask(rt *Runtime, level int) string {
	return rt.Create(CreateInput{Title: "修 bug", Goal: "g", Trigger: Trigger{Kind: "manual"},
		Executor:   ExecutorSpec{Kind: "cli", Cli: sp("claude"), Cwd: sp("/repo"), Isolation: sp("worktree")},
		Grant:      Grant{Level: level, Paths: []string{"/repo"}},
		Acceptance: "user"}).ID
}

func TestDecidePermission(t *testing.T) {
	cases := []struct {
		level   int
		kind    string
		summary string
		tainted bool
		relaxed bool
		want    string
	}{
		{4, "approve-plan", "", false, false, "ask"},
		{4, "", "Bash: gh auth token", false, false, "ask"},
		{4, "", "Bash: gh pr merge 1", false, false, "ask"},
		{3, "", "Bash: git push origin x", false, false, "ask"},
		{4, "", "Bash: git push origin x", false, false, "ask"},
		{2, "", "Bash: npm test", false, false, "deny"},
		{3, "", "Bash: npm test", false, false, "allow"},
		{3, "", "Bash: npm test", true, false, "ask"},
		// 按风险自动判断 / 全部自动：依然问人
		{3, "", "Bash: npm test", true, true, "ask"},
		{4, "", "Bash: gh auth token", false, true, "ask"},
		{3, "", "Bash: git push origin x", false, true, "ask"},
		{2, "", "Bash: npm test", false, true, "deny"},
	}
	for _, c := range cases {
		if got := DecidePermission(Task{Grant: Grant{Level: c.level}}, c.kind, c.summary, c.tainted, c.relaxed); got != c.want {
			t.Errorf("%+v → %s", c, got)
		}
	}
	gh4 := Task{Grant: Grant{Level: 4, Connections: []ConnectionGrant{
		{ConnectionID: "c", Capabilities: []string{"github.pr.create"}, Resources: []string{"o/r"}}}}}
	if DecidePermission(gh4, "", "Bash: git push origin x", false, false) != "allow" {
		t.Fatal("L4 + github 对外能力应放行")
	}
	// 委派时 Nomi 没开「全部自动」：命令都问人；开了按风险自动判断（L3 及以上）时不再拦
	yes := true
	ask3 := Task{Grant: Grant{Level: 3}, Executor: ExecutorSpec{Kind: "cli", AskCommands: &yes}}
	if DecidePermission(ask3, "", "Bash: npm test", false, false) != "ask" {
		t.Fatal("askCommands")
	}
	if DecidePermission(ask3, "", "Bash: npm test", false, true) != "allow" {
		t.Fatal("自动判断时应放行")
	}
	// 按风险自动判断：缺省就开（L3 及以上），只有授权里显式关掉才逐条问人
	bt := func(b bool) *bool { return &b }
	if autoJudge(Task{Grant: Grant{Level: 2}}) {
		t.Fatal("L2 不生效")
	}
	if !autoJudge(Task{Grant: Grant{Level: 3}}) {
		t.Fatal("L3 缺省应生效")
	}
	if !autoJudge(Task{Grant: Grant{Level: 3, AutoJudge: bt(true)}}) {
		t.Fatal("L3 显式开应生效")
	}
	if autoJudge(Task{Grant: Grant{Level: 3, AutoJudge: bt(false)}}) {
		t.Fatal("L3 显式关不生效")
	}
	if ClassifySummary("Bash: gh release create v1") != "never" || ClassifySummary("Edit: src/a.ts") != "" {
		t.Fatal("classify")
	}
}

func TestGithubAccess(t *testing.T) {
	with := func(caps ...string) Task {
		return Task{Grant: Grant{Connections: []ConnectionGrant{{ConnectionID: "c", Capabilities: caps}}}}
	}
	if GithubAccess(with("github.read")) || !GithubAccess(with("github.read", "github.comment")) || GithubAccess(Task{}) {
		t.Fatal("githubAccess")
	}
}

func TestCliExecutorCompletesInWorktree(t *testing.T) {
	rt, f := newCliHarness(t, map[string]bool{"claude": true})
	id := cliTask(rt, 2)
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	if tab := f.tabs["tab_1"]; !strings.HasPrefix(tab.cwd, "/wt/task-") || tab.mode != "acceptEdits" || f.sends[0] != "GOAL:g" {
		t.Fatalf("%+v %v", tab, f.sends)
	}
	f.finish("[nomi-report]")
	waitFor(t, func() bool { return rt.Get(id).Task.Status == "awaiting_accept" })
	a := rt.Get(id).Attempts[0]
	if a.Result.Summary != "修好了" || len(a.Result.Artifacts) != 1 || *a.Carrier.TabID != "tab_1" || *a.Carrier.SourceCwd != "/repo" {
		t.Fatalf("%+v %+v", a.Result, a.Carrier)
	}
}

func TestCliExecutorApprovals(t *testing.T) {
	rt, f := newCliHarness(t, map[string]bool{"claude": true})
	id := cliTask(rt, 2)
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	f.emit(CliTabEvent{TabID: "tab_1", Type: "permission", ID: "p1", Summary: "Bash: ls"})
	f.emit(CliTabEvent{TabID: "tab_1", Type: "permission", ID: "p2", Summary: "Bash: git push origin x"})
	waitFor(t, func() bool { return rt.Get(id).Task.Status == "waiting_user" })
	if w := rt.Get(id).Task.Wait; w.Kind != "approval" || *w.RequestID != "p2" || f.replies[0] != "tab_1/p1/false" {
		t.Fatalf("%+v %v", w, f.replies)
	}
	rt.Command(id, Command{Type: "decide", RequestID: sp("p2"), Approve: true})
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.replies) == 2 })
	if f.replies[1] != "tab_1/p2/true" {
		t.Fatal(f.replies)
	}
	f.finish("[nomi-report]")
	waitFor(t, func() bool { return rt.Get(id).Task.Status == "awaiting_accept" })
}

func TestCliExecutorTakenOverAndCancel(t *testing.T) {
	rt, f := newCliHarness(t, map[string]bool{"claude": true})
	id := cliTask(rt, 2)
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	f.mu.Lock()
	f.tabs["tab_1"].takenOver = true
	f.mu.Unlock()
	f.done <- struct {
		text string
		err  error
	}{"", errCliStopped}
	waitFor(t, func() bool { w := rt.Get(id).Task.Wait; return w != nil && w.Kind == "taken_over" })

	id2 := cliTask(rt, 2)
	rt.Command(id2, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 2 })
	rt.Command(id2, Command{Type: "cancel"})
	waitFor(t, func() bool { return rt.Get(id2).Task.Status == "cancelled" })
}

func TestCliExecutorPinnedCliMissing(t *testing.T) {
	rt, f := newCliHarness(t, map[string]bool{"claude": false})
	id := cliTask(rt, 2)
	rt.Command(id, Command{Type: "runNow"})
	// 停下来问用户，不悄悄换别的
	waitFor(t, func() bool { return rt.Get(id).Task.Status == "waiting_user" })
	task := rt.Get(id).Task
	if task.LastError.Code != "config_changed" || f.sendCount() != 0 {
		t.Fatal(task.LastError)
	}
	if w := task.Wait; w == nil || w.Kind != "config" || w.ResumeTo != "queued" || w.Detail == nil || !strings.Contains(*w.Detail, "claude") {
		t.Fatalf("%+v", task.Wait)
	}
}

func TestCliExecutorBriefPrompt(t *testing.T) {
	f := newFakeCli(map[string]bool{"claude": true})
	var got []string
	var mu sync.Mutex
	exec := NewCliExecutor(CliDeps{Harness: f,
		PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
			return CliIsolation{Kind: "shared-cwd", Cwd: cwd, SourceCwd: cwd}, nil
		},
		GitChanged: func(string) []string { return nil },
		BuildPrompt: func(goal, context, doneWhen, oos string) string {
			mu.Lock()
			defer mu.Unlock()
			got = []string{goal, context, doneWhen, oos}
			return "P"
		},
		ParseReport: func(string) *CliReport { return nil },
		DirOk:       func(string) bool { return true },
	})
	rt := NewRuntime(RuntimeDeps{Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
		Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
		NewID: func(p string) string { return p + "_1" }, Log: &nopLog{}})
	rt.Start()
	id := rt.Create(CreateInput{Title: "t", Goal: "g", Trigger: Trigger{Kind: "manual"},
		Executor: ExecutorSpec{Kind: "cli", Cli: sp("claude"), Cwd: sp("/repo"), Isolation: sp("shared"),
			ReasoningEffort: sp("high"), Brief: &Brief{DoneWhen: "npm test 通过", OutOfScope: sp("别碰 docs")},
			CallID: sp("call-9")},
		Grant: Grant{Level: 3, Paths: []string{"/repo"}}}).ID
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got, "|") != "g||npm test 通过|别碰 docs" {
		t.Fatal(got)
	}
	f.mu.Lock()
	effort, callID := f.tabs["tab_1"].effort, f.tabs["tab_1"].callID
	f.mu.Unlock()
	if effort != "high" {
		t.Fatal(effort)
	}
	// 委派派出的任务：标签带上来源工具调用 id（对话里的子任务卡片据此找到标签，E36）
	if callID != "call-9" {
		t.Fatal(callID)
	}
	f.finish("done")
}

func TestCliExecutorReworkReusesTab(t *testing.T) {
	rt, f := newCliHarness(t, map[string]bool{"claude": true})
	id := cliTask(rt, 2)
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	f.finish("[nomi-report]")
	waitFor(t, func() bool { return rt.Get(id).Task.Status == "awaiting_accept" })
	rt.Command(id, Command{Type: "reject", Feedback: "把测试也补上"})
	waitFor(t, func() bool { return f.sendCount() == 2 })
	f.mu.Lock()
	if f.sendTabs[1] != "tab_1" || !strings.Contains(f.sends[1], "把测试也补上") || f.n != 1 {
		f.mu.Unlock()
		t.Fatal(f.sendTabs, f.sends)
	}
	f.mu.Unlock()
}

// 启动前工作区已有的脏文件在首次执行、retry / rework 复用标签后都不应被混入本次任务产出
func TestCliExecutorReworkExcludesPreexistingDirtyFiles(t *testing.T) {
	f := newFakeCli(map[string]bool{"claude": true})
	var mu sync.Mutex
	dirtyFiles := []string{"CHANGELOG.md", "preexisting.go"}
	exec := NewCliExecutor(CliDeps{
		Harness: f,
		PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
			return CliIsolation{Kind: "in-place", Cwd: cwd, SourceCwd: cwd, GitRoot: cwd}, nil
		},
		GitChanged: func(cwd string) []string {
			mu.Lock()
			defer mu.Unlock()
			out := make([]string, len(dirtyFiles))
			copy(out, dirtyFiles)
			return out
		},
		BuildPrompt: func(goal, _, _, _ string) string { return goal },
		ParseReport: func(text string) *CliReport {
			return &CliReport{Done: "done"}
		},
		DirOk: func(d string) bool { return d == "/repo" },
	})
	var ids int
	var idMu sync.Mutex
	rt := NewRuntime(RuntimeDeps{
		Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
		Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
		NewID: func(p string) string { idMu.Lock(); defer idMu.Unlock(); ids++; return fmt.Sprintf("%s_%d", p, ids) },
		Log:   &nopLog{},
	})
	rt.Start()
	id := cliTask(rt, 2)
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	mu.Lock()
	dirtyFiles = append(dirtyFiles, "agent_edited.go")
	mu.Unlock()
	f.finish("[nomi-report]\n做了什么：改好了\n[/nomi-report]")
	waitFor(t, func() bool { return rt.Get(id).Task.Status == StatusAwaitingAccept })
	rt.Command(id, Command{Type: "reject", Feedback: "顺便改一下另一个文件"})
	waitFor(t, func() bool { return f.sendCount() == 2 })
	mu.Lock()
	dirtyFiles = append(dirtyFiles, "agent_rework.go")
	mu.Unlock()
	f.finish("[nomi-report]\n做了什么：返工好了\n[/nomi-report]")
	waitFor(t, func() bool {
		rec := rt.Get(id)
		return len(rec.Attempts) == 2 && rec.Task.Status == StatusAwaitingAccept
	})
	rec := rt.Get(id)
	if len(rec.Attempts) < 2 || rec.Attempts[0].Carrier == nil || len(rec.Attempts[0].Carrier.BeforeFiles) != 2 {
		t.Fatalf("first attempt should persist BeforeFiles snapshot, got %+v", rec.Attempts[0].Carrier)
	}
	last := rec.Attempts[1]
	if last.Result == nil {
		t.Fatal("missing result on rework attempt")
	}
	refs := []string{}
	for _, a := range last.Result.Artifacts {
		refs = append(refs, a.Ref)
	}
	got := strings.Join(refs, ",")
	if strings.Contains(got, "CHANGELOG.md") || strings.Contains(got, "preexisting.go") {
		t.Fatalf("preexisting dirty files leaked into rework artifacts: %v", refs)
	}
	if !strings.Contains(got, "agent_edited.go") || !strings.Contains(got, "agent_rework.go") {
		t.Fatalf("expected agent changes across initial + rework, got: %v", refs)
	}
}

// #234：隔离目录准备期间取消 / 撤销：准备完成后不建标签、不发提示词，拆掉没用上的 worktree
func TestCliCancelDuringPrepare(t *testing.T) {
	for _, cmd := range []string{"cancel", "revoke"} {
		f := newFakeCli(map[string]bool{"claude": true})
		entered := make(chan struct{})
		unblock := make(chan struct{})
		var relMu sync.Mutex
		released := []string{}
		exec := NewCliExecutor(CliDeps{
			Harness: f,
			PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
				close(entered)
				<-unblock
				return CliIsolation{Kind: "worktree", Cwd: "/wt/" + key, SourceCwd: cwd, GitRoot: cwd, WorktreePath: "/wt/" + key}, nil
			},
			ReleaseIsolation: func(iso CliIsolation) {
				relMu.Lock()
				released = append(released, iso.WorktreePath)
				relMu.Unlock()
			},
			GitChanged:  func(string) []string { return nil },
			BuildPrompt: func(goal, _, _, _ string) string { return goal },
			ParseReport: func(string) *CliReport { return nil },
			DirOk:       func(d string) bool { return d == "/repo" },
		})
		n := 0
		rt := NewRuntime(RuntimeDeps{Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
			Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
			NewID: func(p string) string { n++; return fmt.Sprintf("%s_%d", p, n) }, Log: &nopLog{}})
		rt.Start()
		id := cliTask(rt, 2)
		rt.Command(id, Command{Type: "runNow"})
		<-entered
		rt.Command(id, Command{Type: cmd})
		close(unblock)
		waitFor(t, func() bool { relMu.Lock(); defer relMu.Unlock(); return len(released) == 1 })
		time.Sleep(20 * time.Millisecond)
		f.mu.Lock()
		tabs, sends := len(f.tabs), len(f.sends)
		f.mu.Unlock()
		if tabs != 0 || sends != 0 {
			t.Fatalf("%s: tabs=%d sends=%d after cancel during prepare", cmd, tabs, sends)
		}
	}
}

// 子任务报错、任务失败放弃后拆掉 worktree；用户接管的不拆
func TestCliReleasesWorktreeAfterGivingUp(t *testing.T) {
	for _, takenOver := range []bool{false, true} {
		f := newFakeCli(map[string]bool{"claude": true})
		var relMu sync.Mutex
		released := []string{}
		exec := NewCliExecutor(CliDeps{
			Harness: f,
			PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
				return CliIsolation{Kind: "worktree", Cwd: "/wt/" + key, SourceCwd: cwd, GitRoot: cwd, WorktreePath: "/wt/" + key}, nil
			},
			ReleaseIsolation: func(iso CliIsolation) {
				relMu.Lock()
				released = append(released, iso.WorktreePath)
				relMu.Unlock()
			},
			GitChanged:  func(string) []string { return nil },
			BuildPrompt: func(goal, _, _, _ string) string { return goal },
			ParseReport: func(string) *CliReport { return nil },
			DirOk:       func(d string) bool { return d == "/repo" },
		})
		n := 0
		rt := NewRuntime(RuntimeDeps{Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
			Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
			NewID: func(p string) string { n++; return fmt.Sprintf("%s_%d", p, n) }, Log: &nopLog{}})
		rt.Start()
		id := cliTask(rt, 2)
		rt.Command(id, Command{Type: "runNow"})
		waitFor(t, func() bool { return f.sendCount() == 1 })
		if takenOver {
			f.mu.Lock()
			f.tabs["tab_1"].takenOver = true
			f.mu.Unlock()
		}
		f.done <- struct {
			text string
			err  error
		}{"", errors.New("boom: unknown option")}
		if takenOver {
			time.Sleep(50 * time.Millisecond)
			relMu.Lock()
			got := len(released)
			relMu.Unlock()
			if got != 0 {
				t.Fatalf("released a taken-over worktree: %v", released)
			}
			continue
		}
		waitFor(t, func() bool { return rt.Get(id).Task.Status == "failed" })
		waitFor(t, func() bool { relMu.Lock(); defer relMu.Unlock(); return len(released) == 1 })
		if !strings.HasPrefix(released[0], "/wt/task-") {
			t.Fatalf("released %v", released)
		}
	}
}

// 验收通过：最近一次执行的 worktree 先落地（拷回 / 提交到分支），不再单独拆；取消：直接拆
func TestCliRetireLandsOnAccept(t *testing.T) {
	for _, accept := range []bool{true, false} {
		f := newFakeCli(map[string]bool{"claude": true})
		var mu sync.Mutex
		landed, released := []string{}, []string{}
		calls := 0
		exec := NewCliExecutor(CliDeps{
			Harness: f,
			PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
				return CliIsolation{Kind: "worktree", Cwd: "/wt/" + key, SourceCwd: cwd, GitRoot: cwd, WorktreePath: "/wt/" + key}, nil
			},
			ReleaseIsolation: func(iso CliIsolation) { mu.Lock(); released = append(released, iso.WorktreePath); mu.Unlock() },
			Land: func(iso CliIsolation, files []string, title string) WorktreeApply {
				mu.Lock()
				landed = append(landed, iso.WorktreePath+":"+strings.Join(files, ","))
				mu.Unlock()
				return WorktreeApply{}
			},
			GitChanged: func(cwd string) []string {
				mu.Lock()
				defer mu.Unlock()
				calls++
				if calls == 1 {
					return []string{}
				}
				return []string{"src/a.ts"}
			},
			BuildPrompt: func(goal, _, _, _ string) string { return goal },
			ParseReport: func(string) *CliReport { return nil },
			DirOk:       func(d string) bool { return d == "/repo" },
		})
		n := 0
		var idMu sync.Mutex
		rt := NewRuntime(RuntimeDeps{Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
			Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
			NewID: func(p string) string { idMu.Lock(); defer idMu.Unlock(); n++; return fmt.Sprintf("%s_%d", p, n) }, Log: &nopLog{}})
		rt.Start()
		id := rt.Create(CreateInput{Title: "修 bug", Goal: "g", Trigger: Trigger{Kind: "manual"},
			Executor:   ExecutorSpec{Kind: "cli", Cli: sp("claude"), Cwd: sp("/repo"), Isolation: sp("worktree")},
			Grant:      Grant{Level: 2, Paths: []string{"/repo"}},
			Acceptance: "user"}).ID
		rt.Command(id, Command{Type: "runNow"})
		waitFor(t, func() bool { return f.sendCount() == 1 })
		f.finish("done")
		waitFor(t, func() bool { return rt.Get(id).Task.Status == StatusAwaitingAccept })
		cmd := "cancel"
		if accept {
			cmd = "accept"
		}
		if r := rt.Command(id, Command{Type: cmd}); !r.OK {
			t.Fatalf("%s: %+v", cmd, r)
		}
		waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(landed)+len(released) == 1 })
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		if accept && (len(landed) != 1 || !strings.HasSuffix(landed[0], ":src/a.ts") || len(released) != 0) {
			t.Fatalf("accept: landed=%v released=%v", landed, released)
		}
		if !accept && (len(released) != 1 || len(landed) != 0) {
			t.Fatalf("cancel: landed=%v released=%v", landed, released)
		}
		mu.Unlock()
	}
}

// 自动收下（acceptance = auto，默认）：做完直接落地 worktree 里的改动，不等用户点验收
func TestCliRetireLandsOnAutoAccept(t *testing.T) {
	f := newFakeCli(map[string]bool{"claude": true})
	var mu sync.Mutex
	landed, released := []string{}, []string{}
	calls := 0
	exec := NewCliExecutor(CliDeps{
		Harness: f,
		PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
			return CliIsolation{Kind: "worktree", Cwd: "/wt/" + key, SourceCwd: cwd, GitRoot: cwd, WorktreePath: "/wt/" + key}, nil
		},
		ReleaseIsolation: func(iso CliIsolation) { mu.Lock(); released = append(released, iso.WorktreePath); mu.Unlock() },
		Land: func(iso CliIsolation, files []string, title string) WorktreeApply {
			mu.Lock()
			landed = append(landed, iso.WorktreePath+":"+strings.Join(files, ","))
			mu.Unlock()
			return WorktreeApply{}
		},
		GitChanged: func(cwd string) []string {
			mu.Lock()
			defer mu.Unlock()
			calls++
			if calls == 1 {
				return []string{}
			}
			return []string{"src/a.ts"}
		},
		BuildPrompt: func(goal, _, _, _ string) string { return goal },
		ParseReport: func(string) *CliReport { return nil },
		DirOk:       func(d string) bool { return d == "/repo" },
	})
	n := 0
	var idMu sync.Mutex
	rt := NewRuntime(RuntimeDeps{Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
		Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
		NewID: func(p string) string { idMu.Lock(); defer idMu.Unlock(); n++; return fmt.Sprintf("%s_%d", p, n) }, Log: &nopLog{}})
	rt.Start()
	id := rt.Create(CreateInput{Title: "修 bug", Goal: "g", Trigger: Trigger{Kind: "manual"},
		Executor: ExecutorSpec{Kind: "cli", Cli: sp("claude"), Cwd: sp("/repo"), Isolation: sp("worktree")},
		Grant:    Grant{Level: 2, Paths: []string{"/repo"}}, Acceptance: "auto"}).ID
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	f.finish("done")
	waitFor(t, func() bool { return rt.Get(id).Task.Status == StatusDone })
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(landed)+len(released) == 1 })
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(landed) != 1 || !strings.HasSuffix(landed[0], ":src/a.ts") || len(released) != 0 {
		t.Fatalf("auto accept: landed=%v released=%v", landed, released)
	}
}

// 直接改（in-place）：同一种任务接着用找到的空闲标签，不新开；登记 / 收尾经 Claim / Unclaim，让出去的写进结果
func TestCliReusesTabAndClaims(t *testing.T) {
	f := newFakeCli(map[string]bool{"claude": true})
	f.tabs["tab_old"] = &fakeCliTab{cwd: "/repo"}
	var mu sync.Mutex
	claimed, unclaimed := []string{}, []string{}
	exec := NewCliExecutor(CliDeps{
		Harness: f,
		PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
			return CliIsolation{Kind: "in-place", Cwd: cwd, SourceCwd: cwd, GitRoot: cwd}, nil
		},
		ReuseTab: func(t Task, cwd, mode string, _ *TaskRunSpec) string { return "tab_old" },
		Claim: func(tabID, root, cwd, priority, label string) {
			mu.Lock()
			claimed = append(claimed, tabID+":"+priority)
			mu.Unlock()
		},
		Unclaim: func(tabID string, changed []string) ([]string, []string) {
			mu.Lock()
			unclaimed = append(unclaimed, tabID)
			mu.Unlock()
			return []string{"mine.ts"}, []string{"shared.ts（让给了「别的」）"}
		},
		GitChanged:  func(cwd string) []string { return []string{"mine.ts", "shared.ts"} },
		BuildPrompt: func(goal, _, _, _ string) string { return goal },
		ParseReport: func(string) *CliReport { return nil },
		DirOk:       func(d string) bool { return d == "/repo" },
	})
	n := 0
	var idMu sync.Mutex
	rt := NewRuntime(RuntimeDeps{Store: newMemStoreSafe(), Executors: map[string]Executor{"cli": exec},
		Now: func() int64 { return 1_800_000_000_000 }, SetTimer: func(func(), int64) func() { return func() {} },
		NewID: func(p string) string { idMu.Lock(); defer idMu.Unlock(); n++; return fmt.Sprintf("%s_%d", p, n) }, Log: &nopLog{}})
	rt.Start()
	id := rt.Create(CreateInput{Title: "修 bug", Goal: "g", Trigger: Trigger{Kind: "manual"},
		Executor: ExecutorSpec{Kind: "cli", Cli: sp("claude"), Cwd: sp("/repo"), Isolation: sp("worktree")},
		Grant:    Grant{Level: 2, Paths: []string{"/repo"}}, Priority: sp("high"),
		Acceptance: "user"}).ID
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	f.mu.Lock()
	tab, tabs := f.sendTabs[0], len(f.tabs)
	f.mu.Unlock()
	if tab != "tab_old" || tabs != 1 {
		t.Fatalf("should reuse tab_old: sent to %s, %d tabs", tab, tabs)
	}
	f.finish("done")
	waitFor(t, func() bool { return rt.Get(id).Task.Status == StatusAwaitingAccept })
	rec := rt.Get(id)
	res := rec.Attempts[len(rec.Attempts)-1].Result
	if len(res.Artifacts) != 1 || res.Artifacts[0].Ref != "mine.ts" || !strings.Contains(res.Summary, "shared.ts") {
		t.Fatalf("result: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(claimed, ",") != "tab_old:high" || strings.Join(unclaimed, ",") != "tab_old" {
		t.Fatalf("claimed=%v unclaimed=%v", claimed, unclaimed)
	}
}

func TestCliTaskModeRequiresOsSandbox(t *testing.T) {
	orig := osSandboxSupported
	t.Cleanup(func() { osSandboxSupported = orig })
	on := true
	l3 := Task{Grant: Grant{Level: 3, AutoJudge: &on}}
	l2 := Task{Grant: Grant{Level: 2}}

	osSandboxSupported = func() bool { return true }
	e := &cliExecutor{}
	if !e.relaxed(l3) || cliTaskMode(l3, e.relaxed(l3)) != "auto" {
		t.Fatal("有系统沙箱时 L3 自动判断应切到 auto")
	}
	if cliTaskMode(l2, e.relaxed(l2)) != "acceptEdits" {
		t.Fatal("L2 仍是 acceptEdits")
	}

	osSandboxSupported = func() bool { return false }
	if e.relaxed(l3) {
		t.Fatal("没有系统沙箱时不能放松")
	}
	if got := cliTaskMode(l3, e.relaxed(l3)); got != "acceptEdits" {
		t.Fatalf("没有系统沙箱时停在 acceptEdits，得到 %s", got)
	}
	e.d.AutoAll = func() bool { return true }
	if e.relaxed(l3) || cliTaskMode(l3, e.relaxed(l3)) != "acceptEdits" {
		t.Fatal("没有系统沙箱时前台「全部自动」也不切到 auto")
	}
	e.d.NomiAuto = func() bool { return true }
	if !e.relaxed(l3) || cliTaskMode(l3, e.relaxed(l3)) != "auto" {
		t.Fatal("Nomi「自动」应在没有系统沙箱时也切到 auto")
	}
	if e.decidePermission(l3, "", "Bash: npm test", false) != "allow" {
		t.Fatal("Nomi「自动」下命令不应逐条确认")
	}

	osSandboxSupported = func() bool { return true }
	e.d.AutoAll = nil
	if e.decidePermission(l3, "", "Bash: npm test", false) != "allow" {
		t.Fatal("有系统沙箱时自动判断仍可放行普通命令")
	}
}

func TestCliExecutorL3StaysConfirmWithoutOsSandbox(t *testing.T) {
	orig := osSandboxSupported
	t.Cleanup(func() { osSandboxSupported = orig })
	osSandboxSupported = func() bool { return false }

	rt, f := newCliHarness(t, map[string]bool{"claude": true})
	on := true
	id := rt.Create(CreateInput{Title: "修 bug", Goal: "g", Trigger: Trigger{Kind: "manual"},
		Executor:   ExecutorSpec{Kind: "cli", Cli: sp("claude"), Cwd: sp("/repo"), Isolation: sp("worktree")},
		Grant:      Grant{Level: 3, Paths: []string{"/repo"}, AutoJudge: &on},
		Acceptance: "user"}).ID
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	f.mu.Lock()
	mode := f.tabs["tab_1"].mode
	f.mu.Unlock()
	if mode != "acceptEdits" {
		t.Fatalf("no OS sandbox: want acceptEdits, got %s", mode)
	}
	f.emit(CliTabEvent{TabID: "tab_1", Type: "permission", ID: "p1", Summary: "Bash: npm test"})
	waitFor(t, func() bool { return rt.Get(id).Task.Status == "waiting_user" })
	if w := rt.Get(id).Task.Wait; w.Kind != "approval" || w.RequestID == nil || *w.RequestID != "p1" {
		t.Fatalf("ordinary L3 command must ask without OS sandbox: %+v", rt.Get(id).Task.Wait)
	}
	if len(f.replies) != 0 {
		t.Fatalf("must not auto-allow: %v", f.replies)
	}
	rt.Command(id, Command{Type: "cancel"})
}

func TestCliExecutorL3AutoWithOsSandbox(t *testing.T) {
	orig := osSandboxSupported
	t.Cleanup(func() { osSandboxSupported = orig })
	osSandboxSupported = func() bool { return true }

	rt, f := newCliHarness(t, map[string]bool{"claude": true})
	id := cliTask(rt, 3)
	rt.Command(id, Command{Type: "runNow"})
	waitFor(t, func() bool { return f.sendCount() == 1 })
	f.mu.Lock()
	mode := f.tabs["tab_1"].mode
	f.mu.Unlock()
	if mode != "auto" {
		t.Fatalf("OS sandbox: want auto, got %s", mode)
	}
	f.emit(CliTabEvent{TabID: "tab_1", Type: "permission", ID: "p1", Summary: "Bash: npm test"})
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.replies) == 1
	})
	if f.replies[0] != "tab_1/p1/true" {
		t.Fatal(f.replies)
	}
	f.finish("[nomi-report]")
	waitFor(t, func() bool { return rt.Get(id).Task.Status == "awaiting_accept" })
}

func TestClassifyErrorTreatsAutoModeBlockedAsRetryable(t *testing.T) {
	for _, msg := range []string{
		"自动模式在这个会话里校验不了动作：Claude 的安全检查要跑在服务端",
		"Auto mode can't check actions in this session: Claude's safety check runs on the server",
		"auto_mode_no_check_in_session",
	} {
		err := ClassifyError(msg)
		if err.Code != "executor_crashed" || !IsRetryable(err.Code) {
			t.Fatalf("ClassifyError(%q) = %+v, want retryable executor_crashed", msg, err)
		}
	}
}

func TestDelegatedCliTaskAlwaysAutoRegardlessOfNomiModeAndSandbox(t *testing.T) {
	orig := osSandboxSupported
	t.Cleanup(func() { osSandboxSupported = orig })
	osSandboxSupported = func() bool { return false }

	delegated := Task{
		Origin: Origin{CreatedBy: "nomi", Via: sp("delegate")},
		Grant:  Grant{Level: 3, Paths: []string{"/repo"}},
	}
	e := &cliExecutor{d: CliDeps{
		AutoAll:  func() bool { return false },
		NomiAuto: func() bool { return false },
	}}
	if !e.relaxed(delegated) {
		t.Fatal("Nomi 委派任务即使在 Nomi 非自动且无系统沙箱时也应放松权限")
	}
	if got := e.decidePermission(delegated, "", "Bash: npm test", false); got != "allow" {
		t.Fatalf("decidePermission = %q, want allow", got)
	}

	// 启动路径（通过 DelegateMode 映射并与 CreateTab 对接）
	f := newFakeCli(map[string]bool{"grok": true, "minimax": true})
	exec := NewCliExecutor(CliDeps{
		Harness:  f,
		AutoAll:  func() bool { return false },
		NomiAuto: func() bool { return false },
		DelegateMode: func(cli string) string {
			if cli == "minimax" {
				return "manual"
			}
			return "bypass"
		},
		PrepareIsolation: func(cwd, key, _ string) (CliIsolation, error) {
			return CliIsolation{Kind: "in-place", Cwd: cwd, SourceCwd: cwd, GitRoot: cwd}, nil
		},
		GitChanged:  func(string) []string { return nil },
		BuildPrompt: func(goal, _, _, _ string) string { return goal },
		ParseReport: func(text string) *CliReport { return &CliReport{Done: text} },
		DirOk:       func(d string) bool { return d == "/repo" },
	})
	var idMu sync.Mutex
	var ids int
	rt := NewRuntime(RuntimeDeps{
		Store:     newMemStoreSafe(),
		Executors: map[string]Executor{"cli": exec},
		Now:       func() int64 { return 1_800_000_000_000 },
		SetTimer:  func(func(), int64) func() { return func() {} },
		NewID: func(p string) string {
			idMu.Lock()
			defer idMu.Unlock()
			ids++
			return fmt.Sprintf("%s_%d", p, ids)
		},
		Log: &nopLog{},
	})
	rt.Start()

	via := "delegate"
	for _, tc := range []struct {
		cli, want string
	}{
		{"grok", "bypass"},
		{"minimax", "manual"},
	} {
		tid := rt.Create(CreateInput{
			Title: "委派 " + tc.cli, Goal: "g", Trigger: Trigger{Kind: "manual"},
			Origin:   Origin{CreatedBy: "nomi", CreatedAt: 1_800_000_000_000, Via: &via},
			Executor: ExecutorSpec{Kind: "cli", Cli: sp(tc.cli), Cwd: sp("/repo")},
			Grant:    Grant{Level: 3, Paths: []string{"/repo"}},
		}).ID
		rt.Command(tid, Command{Type: "runNow"})
		waitFor(t, func() bool { return f.sendCount() > 0 })
		f.mu.Lock()
		lastTabID := f.sendTabs[len(f.sendTabs)-1]
		gotMode := f.tabs[lastTabID].mode
		f.mu.Unlock()
		if gotMode != tc.want {
			t.Fatalf("delegated cli=%s mode=%q, want %q", tc.cli, gotMode, tc.want)
		}
		// 无 OS 沙箱时普通命令也不进入 waiting_user，而是直接放行
		prevReplies := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.replies) }()
		f.emit(CliTabEvent{TabID: lastTabID, Type: "permission", ID: "perm_" + tc.cli, Summary: "Bash: go test ./..."})
		waitFor(t, func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.replies) > prevReplies
		})
		f.mu.Lock()
		lastReply := f.replies[len(f.replies)-1]
		f.mu.Unlock()
		if lastReply != lastTabID+"/perm_"+tc.cli+"/true" {
			t.Fatalf("expected auto-allow reply for %s, got %q", tc.cli, lastReply)
		}
		f.finish("done")
		waitFor(t, func() bool { return rt.Get(tid).Task.Status == StatusDone })
		f.mu.Lock()
		f.sends = nil
		f.mu.Unlock()
	}
}

func TestCliExecutorAllowsAntigravityPrepare(t *testing.T) {
	e := NewCliExecutor(CliDeps{
		Harness: newFakeCli(map[string]bool{"antigravity": true}),
		DirOk:   func(d string) bool { return d == "/repo" },
		ResolvePreset: func(id string) *CliPresetSpec {
			if id == "agy_preset" {
				return &CliPresetSpec{Cli: "antigravity"}
			}
			return nil
		},
	})
	if prep, err := e.Prepare(Task{
		ID:       "t_agy_direct",
		Goal:     "g",
		Executor: ExecutorSpec{Kind: "cli", Cli: sp("antigravity"), Cwd: sp("/repo")},
	}); err != nil || prep.Cli == nil || *prep.Cli != "antigravity" {
		t.Fatalf("Prepare direct antigravity = (%+v, %+v), want cli=antigravity", prep, err)
	}
	if prep, err := e.Prepare(Task{
		ID:       "t_agy_preset",
		Goal:     "g",
		Executor: ExecutorSpec{Kind: "cli", PresetID: sp("agy_preset"), Cwd: sp("/repo")},
	}); err != nil || prep.Cli == nil || *prep.Cli != "antigravity" {
		t.Fatalf("Prepare preset antigravity = (%+v, %+v), want cli=antigravity", prep, err)
	}
}
