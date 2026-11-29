package delegate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 委派之后在子任务里接着跑的轮次：结果带 followUp 经 delegate.completed 回到来源对话
func TestReportFollowUp(t *testing.T) {
	e := newTaskEnv(t, util.NewObj(), nil)
	res := util.NewObj("taskId", "t1", "cli", "codex", "status", "done", "conversationId", "conv_1")
	e.svc.mu.Lock()
	e.svc.tasks["t1"] = &bgTask{o: util.NewObj("taskId", "t1", "cli", "codex", "status", "done", "result", res)}
	e.svc.mu.Unlock()

	e.svc.ReportFollowUp("t1", "", true, "fixed the failing test", nil, 1234)
	errMsg := "boom"
	e.svc.ReportFollowUp("t1", "", false, "", &errMsg, 10)
	e.svc.ReportFollowUp("missing", "", true, "x", nil, 1)

	// 快照在 all 里自己拿锁（Subscribe 的回调也可能在别的 goroutine 里写；这里不能再先拿一次）
	_, _, _, _, events := e.log.all()
	if len(events) != 2 {
		t.Fatalf("events = %v", util.Stringify(events))
	}
	ok := arr(events[0])[1].(*util.Obj)
	if arr(events[0])[0] != "delegate.completed" || ok.Get("followUp") != true || ok.Get("status") != "done" ||
		ok.Get("conversationId") != "conv_1" || ok.Get("cli") != "codex" || ok.Get("durationMs") != 1234.0 ||
		util.Str(ok.Get("summary")) == "" {
		t.Fatalf("follow-up = %v", util.Stringify(ok))
	}
	bad := arr(events[1])[1].(*util.Obj)
	if bad.Get("status") != "error" || bad.Get("error") != "boom" {
		t.Fatalf("failed follow-up = %v", util.Stringify(bad))
	}
}

// 接着对话的一轮改了文件：改动（汇报里列的 + 这一轮改文件的工具事件）跟着回到来源对话，
// 原来只回报文字（汇报里列的文件也被 wrapReport(report, nil) 清空了）
func TestReportFollowUpCarriesChangedFiles(t *testing.T) {
	e := newTaskEnv(t, util.NewObj(), nil)
	res := util.NewObj("taskId", "t1", "cli", "claude", "status", "done", "conversationId", "conv_1")
	e.svc.mu.Lock()
	e.svc.tasks["t1"] = &bgTask{o: util.NewObj("taskId", "t1", "cli", "claude", "status", "done", "result", res)}
	e.svc.mu.Unlock()
	cwd := filepath.Join(e.dir, "repo")
	e.h.mu.Lock()
	e.h.tabs = append(e.h.tabs, util.NewObj("id", "tab_1", "cwd", cwd))
	e.h.mu.Unlock()
	now := e.svc.d.Now()
	// 更早一轮改的不算；这一轮改的按标签目录转成相对路径
	e.edits.Note("tab_1", []string{filepath.Join(cwd, "old.go")}, now-60_000)
	e.edits.Note("tab_1", []string{filepath.Join(cwd, "internal", "upstream_protocol.go")}, now-2_000)
	e.edits.Note("tab_1", []string{filepath.Join(cwd, "internal", "upstream_protocol_test.go")}, now-1_000)

	e.svc.ReportFollowUp("t1", "tab_1", true, "改好了，加了测试", nil, 5_000)
	report := "[nomi-report]\n做了什么：修了协议\n改动的文件：\n- README.md\n[/nomi-report]"
	e.svc.ReportFollowUp("t1", "tab_1", true, report, nil, 5_000)
	errMsg := "stopped"
	e.svc.ReportFollowUp("t1", "tab_1", false, "", &errMsg, 5_000)

	// 快照在 all 里自己拿锁（Subscribe 的回调也可能在别的 goroutine 里写；这里不能再先拿一次）
	_, _, _, _, events := e.log.all()
	if len(events) != 3 {
		t.Fatalf("events = %v", util.Stringify(events))
	}
	plain := arr(events[0])[1].(*util.Obj)
	want := `["internal/upstream_protocol.go","internal/upstream_protocol_test.go"]`
	if util.Stringify(plain.Get("changedFiles")) != want || plain.Get("tabId") != "tab_1" {
		t.Fatalf("plain follow-up = %v", util.Stringify(plain))
	}
	withReport := arr(events[1])[1].(*util.Obj)
	rep, _ := withReport.Get("report").(*util.Obj)
	files := util.Stringify(withReport.Get("changedFiles"))
	if rep == nil || util.Stringify(rep.Get("changedFiles")) != files ||
		files != `["README.md","internal/upstream_protocol.go","internal/upstream_protocol_test.go"]` {
		t.Fatalf("report follow-up = %v", util.Stringify(withReport))
	}
	// 失败 / 被停下的一轮：已经改了的同样带上
	failed := arr(events[2])[1].(*util.Obj)
	if failed.Get("status") != "error" || util.Stringify(failed.Get("changedFiles")) != want {
		t.Fatalf("failed follow-up = %v", util.Stringify(failed))
	}
}

func TestNomiTaskOf(t *testing.T) {
	tabs := util.NewObj("tabs", []any{
		util.NewObj("id", "a", "delegation", util.NewObj("by", "nomi", "taskId", "t1")),
		util.NewObj("id", "b", "delegation", util.NewObj("by", "user", "taskId", "t2")),
		util.NewObj("id", "c"),
	})
	if NomiTaskOf(tabs, "a") != "t1" || NomiTaskOf(tabs, "b") != "" || NomiTaskOf(tabs, "c") != "" || NomiTaskOf(tabs, "z") != "" {
		t.Fatal("only Nomi-delegated tabs map to a task")
	}
}

func TestParseDelegateReportSplitsInlineMultiplePaths(t *testing.T) {
	text := `[nomi-report]
做了什么：同步了多语言与词典
改动的文件：
packages/i18n/src/locales/zh/ui/models.json packages/i18n/src/locales/en/ui/models.json
apps/desktop-go/internal/core/i18n/locales/zh/ui/models.json (+1 -1), CHANGELOG.md
- 无关说明：这行有中文冒号不按空格拆
[/nomi-report]`
	r := ParseDelegateReport(text)
	if r == nil {
		t.Fatal("expected parsed report")
	}
	want := `["packages/i18n/src/locales/zh/ui/models.json","packages/i18n/src/locales/en/ui/models.json","apps/desktop-go/internal/core/i18n/locales/zh/ui/models.json","CHANGELOG.md","无关说明：这行有中文冒号不按空格拆"]`
	if got := util.Stringify(r.Get("changedFiles")); got != want {
		t.Fatalf("changedFiles = %s, want %s", got, want)
	}
}

func TestStatusOfReflectsRunningFollowUpAndPersistedFollowUpResult(t *testing.T) {
	e := newTaskEnv(t, util.NewObj(), nil)
	errRes := util.NewObj(
		"taskId", "t_sync",
		"cli", "codex",
		"status", "error",
		"tabId", "t_sync",
		"error", "error_during_execution",
		"errorCode", "executor_failed",
		"conversationId", "conv_1",
	)
	e.svc.mu.Lock()
	e.svc.tasks["t_sync"] = &bgTask{
		iso: &IsolationHandle{Kind: IsoShared, Cwd: e.dir, SourceCwd: e.dir},
		o: util.NewObj(
			"taskId", "t_sync",
			"cli", "codex",
			"goal", "新建 8 个任务",
			"cwd", e.dir,
			"sourceCwd", e.dir,
			"startedAt", float64(1000),
			"before", nil,
			"isolation", util.NewObj("mode", "none", "note", ""),
			"status", "error",
			"conversationId", "conv_1",
			"result", errRes,
		),
	}
	e.svc.order = append(e.svc.order, "t_sync")
	e.svc.persistTasks()
	e.svc.mu.Unlock()

	// 1. 初始报错后用户在子任务里手动继续，tab 进入 running → StatusOf 实时返回 running 且清掉旧 error
	e.h.mu.Lock()
	e.h.tabs = append(e.h.tabs, util.NewObj(
		"id", "t_sync",
		"status", "running",
		"delegation", util.NewObj("by", "nomi", "taskId", "t_sync"),
	))
	e.h.mu.Unlock()

	running := e.svc.StatusOf("t_sync")
	if running == nil || running.Get("status") != "running" || running.Get("error") != nil || running.Get("errorCode") != nil {
		t.Fatalf("expected live running status without stale error, got: %s", util.Stringify(running))
	}

	// 2. 手动继续完成后调用 ReportFollowUp，tab 回到 idle → StatusOf 返回最新 followUp done 结果
	e.h.mu.Lock()
	e.h.tabs[0].(*util.Obj).Set("status", "idle")
	e.h.mu.Unlock()
	e.svc.ReportFollowUp("t_sync", "t_sync", true, "已全部新建 8 个任务", nil, 3200)

	done := e.svc.StatusOf("t_sync")
	if done == nil || done.Get("status") != "done" || done.Get("followUp") != true || done.Get("conversationId") != "conv_1" {
		t.Fatalf("expected done followUp status, got: %s", util.Stringify(done))
	}
	if !strings.Contains(util.Str(done.Get("summary")), "已全部新建 8 个任务") {
		t.Fatalf("expected updated followUp summary, got: %s", util.Stringify(done))
	}

	// 3. 重建 Service 从 tasks.json 恢复后，依然保留持久化下来的最新 followUp 结果
	reloaded := New(Deps{
		Root:    e.svc.d.Root,
		Harness: e.h,
		Edits:   e.edits,
	})
	persisted := reloaded.StatusOf("t_sync")
	if persisted == nil || persisted.Get("status") != "done" || persisted.Get("followUp") != true {
		t.Fatalf("expected persisted followUp status after reload, got: %s", util.Stringify(persisted))
	}

	// 4. 新一轮官方 finalize 结算时清除过期的 followUp
	e.svc.mu.Lock()
	task := e.svc.tasks["t_sync"]
	e.svc.mu.Unlock()
	e.svc.finalize(task, "error", "", "new official failure", "executor_failed", nil, "")
	afterOfficial := e.svc.StatusOf("t_sync")
	if afterOfficial == nil || afterOfficial.Get("status") != "error" || util.Str(afterOfficial.Get("error")) != "new official failure" {
		t.Fatalf("expected official finalize to clear stale followUp, got: %s", util.Stringify(afterOfficial))
	}
}
