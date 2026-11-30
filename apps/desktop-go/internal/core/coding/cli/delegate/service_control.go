package delegate

import (
	"context"
	"math"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// MemoryWaitPoll：后台 Nomi 里的同步委派等内存缓解时多久看一次
var MemoryWaitPoll = 5 * time.Second

// waitMemory：内存紧张时，后台执行里的同步委派等缓解；前台的直接返回错误。ctx 结束时返回它的错误
func (s *Service) waitMemory(sig context.Context, background bool) error {
	if s.d.MemoryCritical == nil || !s.d.MemoryCritical() {
		return nil
	}
	if !background {
		return derr("memory_pressure", "系统内存紧张（或「全速」调度策略下 CPU 太忙），现在不开新的 agent。"+
			"改用后台委派（background 不填或 true）：任务会在 Agent 看板「待进行」里排队，资源缓解后自动开始；或者等一会儿再派")
	}
	for s.d.MemoryCritical() {
		var done <-chan struct{}
		if sig != nil {
			done = sig.Done()
		}
		select {
		case <-done:
			return sig.Err()
		case <-time.After(MemoryWaitPoll):
		}
	}
	return nil
}

func (s *Service) setTask(t *bgTask) {
	if _, ok := s.tasks[t.id()]; !ok {
		s.order = append(s.order, t.id())
	}
	s.tasks[t.id()] = t
	s.noteLoadLocked()
}

// SetSharedLoad：委派与持续任务共用一个同时运行上限（调度策略）；f 返回持续任务那边在跑的个数，须不拿锁
func (s *Service) SetSharedLoad(f func() int) { s.sharedLoad.Store(&f) }

// SetOnFreed：委派的名额空出来时调（放行持续任务那边排队的）；在新的 goroutine 里调
func (s *Service) SetOnFreed(f func()) { s.onFreed.Store(&f) }

// Load：正在跑的同步委派 + 已占的名额（不拿锁）
func (s *Service) Load() int { return int(s.running.Load()) }

func (s *Service) shared() int {
	if f := s.sharedLoad.Load(); f != nil {
		return (*f)()
	}
	return 0
}

// noteLoadLocked：重算 load；变少了就通知别处。调用方持有 s.mu。
func (s *Service) noteLoadLocked() {
	n := s.reserved
	for _, t := range s.tasks {
		if t.status() == "running" && !t.lent {
			n++
		}
	}
	if old := s.running.Swap(int32(n)); int32(n) < old {
		if f := s.onFreed.Load(); f != nil {
			go (*f)()
		}
	}
}

func isPersistedBgTask(v any) bool {
	o, ok := v.(*util.Obj)
	if !ok || o == nil {
		return false
	}
	str := func(k string) bool { _, ok := o.Get(k).(string); return ok }
	_, num := o.Get("startedAt").(float64)
	b, hasB := o.Lookup("before")
	_, isArr := b.([]any)
	iso, _ := o.Get("isolation").(*util.Obj)
	st := util.Str(o.Get("status"))
	return str("taskId") && str("cli") && IsDelegateCli(o.Get("cli")) && str("goal") && str("cwd") && str("sourceCwd") &&
		num && ((hasB && b == nil) || isArr) && iso != nil &&
		(st == "running" || st == "done" || st == "error" || st == "cancelled")
}

func approvalsZero() *util.Obj { return util.NewObj("asked", 0.0, "denied", 0.0, "timedOut", 0.0) }

func (s *Service) loadTasks() {
	b, err := os.ReadFile(s.tasksFile())
	if err != nil {
		return
	}
	raw, err := util.Parse(b)
	if err != nil {
		return
	}
	arr, ok := raw.([]any)
	if !ok {
		return
	}
	interrupted := false
	for _, item := range arr {
		if !isPersistedBgTask(item) {
			continue
		}
		o := item.(*util.Obj).Clone()
		t := &bgTask{o: o, iso: isolationFromObj(o.Get("isolation").(*util.Obj))}
		if t.status() == "running" {
			o.Set("status", "error")
			o.Set("result", util.NewObj(
				"taskId", t.id(), "cli", t.cli(), "status", "error",
				"summary", Untrusted("应用在委派任务完成前退出，任务已标记为中断；请重新委派。"),
				"filesVerified", false, "approvals", approvalsZero(),
				"error", "delegate_interrupted_by_restart",
				"errorCode", "delegate_interrupted_by_restart",
				"durationMs", math.Max(0, s.d.Now()-t.started()),
				"isolationNote", jsIsoNote(o.Get("isolation").(*util.Obj)),
			))
			interrupted = true
			_ = s.d.Harness.CloseTab(t.id())
			go ReleaseIsolation(t.iso, nil)
		}
		s.setTask(t)
	}
	if interrupted {
		s.persistTasks()
	}
}

// task.isolation.note 原样（可能缺失 = undefined）
func jsIsoNote(iso *util.Obj) any {
	if v, ok := iso.Lookup("note"); ok {
		return v
	}
	return util.Undefined
}

// persistTasks：startedAt 降序（稳定）取前 200，去掉 ctx；写入失败忽略。调用方持有 s.mu。
func (s *Service) persistTasks() {
	list := make([]*bgTask, 0, len(s.order))
	for _, id := range s.order {
		list = append(list, s.tasks[id])
	}
	sort.SliceStable(list, func(i, j int) bool { return list[j].started() < list[i].started() })
	if len(list) > MaxPersistedTasks {
		list = list[:MaxPersistedTasks]
	}
	arr := make([]any, len(list))
	for i, t := range list {
		arr[i] = t.o.Clone()
	}
	data := util.StringifyIndent(arr, "  ")
	_ = os.MkdirAll(s.d.Root, 0o777)
	s.persist.Lock()
	_ = utils.WritePrivateFileAtomic(s.tasksFile(), []byte(data))
	s.persist.Unlock()
}

// executeStop：delegate_stop：后台委派任务 → 取消任务；同步委派 / 旧的后台委派 → 停掉标签
func (s *Service) executeStop(_ context.Context, raw any, _ tools.ExecContext) (any, error) {
	in, err := parseInput(mustSchema(stopInputSchema), raw)
	if err != nil {
		return nil, err
	}
	id := util.Str(in.Get("taskId"))
	if rec := s.taskRecord(id); rec != nil {
		if r := s.d.Tasks.Command(id, tasks.Command{Type: "cancel"}); !r.OK {
			return errResult("not_running", "这个委派已经结束（"+rec.Task.Status+"）"), nil
		}
		s.audit("delegate_stop", util.NewObj("taskId", id), "allowed", "ok", s.d.Now())
		if next := s.d.Tasks.Get(id); next != nil {
			rec = next
		}
		return util.NewObj("ok", true, "data", s.resultFromTask(rec)), nil
	}
	s.mu.Lock()
	t := s.tasks[id]
	st := ""
	var stop context.CancelCauseFunc
	if t != nil {
		st = t.status()
		stop = t.stop
	}
	s.mu.Unlock()
	if t == nil {
		return errResult("unknown_task", "没有这个委派任务："+id), nil
	}
	if st != "running" {
		return errResult("not_running", "这个委派已经结束（"+st+"）"), nil
	}
	// Issue 425：同步委派在等重试退避时，光 CancelTab 停不下来（退避结束还会 RecoverTab 再发）：
	// 先取消这一次运行自己的信号，runChild 就会停在退避里，不再恢复标签、不再发送。只取消这一次，不动父这一轮
	if stop != nil {
		stop(stopReasonDiscarded{})
	}
	s.d.Harness.CancelTab(id)
	s.audit("delegate_stop", util.NewObj("taskId", id), "allowed", "ok", s.d.Now())
	return util.NewObj("ok", true, "data", s.StatusOf(id)), nil
}

func (s *Service) findTab(id string) *util.Obj {
	if s == nil || s.d.Harness == nil {
		return nil
	}
	for _, t := range util.AsArr(s.d.Harness.ListTabs().Get("tabs")) {
		if t.Get("id") == id {
			return t
		}
	}
	return nil
}

func (s *Service) findTabByTaskID(taskID string) *util.Obj {
	if s == nil || s.d.Harness == nil || taskID == "" {
		return nil
	}
	tabs := util.AsArr(s.d.Harness.ListTabs().Get("tabs"))
	for _, t := range tabs {
		if d := delegationOf(t); d != nil && util.Str(d.Get("taskId")) == taskID {
			return t
		}
	}
	for _, t := range tabs {
		if util.Str(t.Get("id")) == taskID {
			d := delegationOf(t)
			if d == nil || util.Str(d.Get("taskId")) == "" || util.Str(d.Get("taskId")) == taskID {
				return t
			}
		}
	}
	return nil
}

func delegationOf(tab *util.Obj) *util.Obj {
	if tab == nil {
		return nil
	}
	d, _ := tab.Get("delegation").(*util.Obj)
	return d
}

// baseStatusOf：委派任务自身的基础结果（不叠加热运行中的标签或手动 followUp）；没有返回 nil
func (s *Service) baseStatusOf(taskID string) *util.Obj {
	if rec := s.taskRecord(taskID); rec != nil {
		return s.resultFromTask(rec)
	}
	s.mu.Lock()
	t := s.tasks[taskID]
	var res *util.Obj
	if t != nil {
		res, _ = t.o.Get("result").(*util.Obj)
	}
	s.mu.Unlock()
	if t == nil {
		return nil
	}
	if res != nil {
		return res
	}
	return util.NewObj("taskId", t.id(), "cli", t.cli(), "status", "running",
		"summary", cliName[t.cli()]+" 仍在后台执行："+slice(util.Str(t.o.Get("goal")), 80),
		"filesVerified", false, "approvals", s.approvalsOf(t.id()),
		"durationMs", s.d.Now()-t.started(), "isolationNote", t.iso.Note)
}

// StatusOf：后台任务当前结果（关联标签手动继续运行时实时返回 running；结束后优先返回最新 followUp）
func (s *Service) StatusOf(taskID string) *util.Obj {
	base := s.baseStatusOf(taskID)
	if base == nil {
		return nil
	}
	var followUp *util.Obj
	s.mu.Lock()
	if s.followUps != nil && s.followUps[taskID] != nil {
		followUp = s.followUps[taskID].Clone()
	} else if t := s.tasks[taskID]; t != nil {
		if fu, ok := t.o.Get("followUp").(*util.Obj); ok && fu != nil {
			followUp = fu.Clone()
		}
	}
	s.mu.Unlock()

	if tab := s.findTabByTaskID(taskID); tab != nil {
		if st := util.Str(tab.Get("status")); (st == "running" || st == "queued") && util.Str(base.Get("status")) != "running" {
			running := base.Clone()
			cli := util.Str(running.Get("cli"))
			name := cliName[cli]
			if name == "" {
				name = cli
			}
			running.Set("status", "running")
			running.Delete("error")
			running.Delete("errorCode")
			running.Delete("report")
			if tid := util.Str(tab.Get("id")); tid != "" {
				running.Set("tabId", tid)
			}
			running.Set("summary", name+" 正在继续执行")
			return running
		}
	}

	if followUp != nil {
		for _, k := range []string{"tabId", "conversationId", "background", "isolationNote"} {
			if _, ok := followUp.Lookup(k); !ok {
				if v, exists := base.Lookup(k); exists {
					followUp.Set(k, v)
				}
			}
		}
		return followUp
	}
	return base
}

// slotFreeLocked：running 任务 + 已占名额 + 持续任务那边在跑的，还没到上限（调度策略是两边合计）。调用方持有 s.mu。
func (s *Service) slotFreeLocked() bool {
	s.noteLoadLocked()
	return int(s.running.Load())+s.shared() < maxParallel()
}

// WakeSlots：上限调大后放行排队的委派
func (s *Service) WakeSlots() {
	s.mu.Lock()
	s.wakeSlotWaitersLocked()
	s.mu.Unlock()
}

// wakeSlotWaitersLocked：有空名额就按先来先得放行排队的；名额在这里就替它占上（不会一次放行多个抢同一个名额）
func (s *Service) wakeSlotWaitersLocked() {
	for len(s.waiters) > 0 && s.slotFreeLocked() {
		ch := s.waiters[0]
		s.waiters = s.waiters[1:]
		s.reserved++
		s.noteLoadLocked()
		close(ch)
	}
}

func (s *Service) slotReleaser() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.reserved--
			s.noteLoadLocked()
			s.wakeSlotWaitersLocked()
			s.mu.Unlock()
		})
	}
}

// slotFor：同步委派 / 追问要的运行名额（sync = 调用方停在这里等结果）。后台 Nomi（持续任务）里的同步委派：
// 借父任务自己的名额（lent = true），不去共享上限里排队——父任务占着名额、同步等子委派的结果，全部名额都被这样的
// 父任务占满时谁也等不到（#294）。异步的不借：父任务不等它，它要自己占一个名额、算进上限；前台的照常 reserveSlot。
func (s *Service) slotFor(sig context.Context, sync bool) (release func(), lent bool, err error) {
	if run := desktop.BackgroundFrom(sig); run != nil && sync {
		release, err = s.borrowSlot(sig, run)
		return release, err == nil, err
	}
	release, err = s.reserveSlot(sig, sync)
	return release, false, err
}

// borrowSlot：借后台执行 run 自己的名额。同一个父任务同时只借给一个子委派（真正在跑的不超过上限）；
// 第二个等前一个还回来，这一轮被停时退出（cancelled）。返回的释放函数只生效一次。
func (s *Service) borrowSlot(sig context.Context, run *desktop.BackgroundRun) (func(), error) {
	var done <-chan struct{}
	if sig != nil {
		done = sig.Done()
	}
	for {
		s.mu.Lock()
		busy, ok := s.lending[run]
		if !ok {
			if s.lending == nil {
				s.lending = map[*desktop.BackgroundRun]chan struct{}{}
			}
			ch := make(chan struct{})
			s.lending[run] = ch
			s.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					s.mu.Lock()
					delete(s.lending, run)
					s.mu.Unlock()
					close(ch)
				})
			}, nil
		}
		s.mu.Unlock()
		select {
		case <-busy:
		case <-done:
			return nil, derr("cancelled", "等前一个委派做完时这一轮被停止了")
		}
	}
}

// reserveSlot：占一个运行名额；满了就排队等（2.3：排队代替拒绝），Nomi 这一轮被停时退出排队（cancelled）。
// wait=false（没有持续任务时的后台委派）：保持旧行为，满了直接拒绝（concurrency_limit）。返回的释放函数只生效一次。
func (s *Service) reserveSlot(sig context.Context, wait bool) (func(), error) {
	s.mu.Lock()
	if !wait && !s.slotFreeLocked() {
		s.mu.Unlock()
		return nil, derr("concurrency_limit", "同时运行的委派与后台任务已达上限（合计 "+strconv.Itoa(maxParallel())+" 个，见 Agent 看板的调度策略）。等其中一个完成后再派，或用 delegate_status 查看进度")
	}
	if s.slotFreeLocked() && len(s.waiters) == 0 {
		s.reserved++
		s.noteLoadLocked()
		s.mu.Unlock()
		return s.slotReleaser(), nil
	}
	ch := make(chan struct{})
	s.waiters = append(s.waiters, ch)
	s.mu.Unlock()
	var done <-chan struct{}
	if sig != nil {
		done = sig.Done()
	}
	select {
	case <-ch:
		return s.slotReleaser(), nil
	case <-done:
	}
	s.mu.Lock()
	queued := false
	for i, w := range s.waiters {
		if w == ch {
			s.waiters = append(s.waiters[:i:i], s.waiters[i+1:]...)
			queued = true
			break
		}
	}
	if !queued {
		// 刚好被放行：把替它占的名额还回去
		s.reserved--
		s.noteLoadLocked()
		s.wakeSlotWaitersLocked()
	}
	s.mu.Unlock()
	return nil, derr("cancelled", "排队等名额时这一轮被停止了")
}

func (s *Service) followup(taskID, message string, c *execCtx, t0 float64) (*util.Obj, error) {
	if rec := s.taskRecord(taskID); rec != nil {
		return s.followupTask(rec, message, c, t0)
	}
	s.mu.Lock()
	task := s.tasks[taskID]
	s.mu.Unlock()
	if task == nil {
		return nil, derr("unknown_task", "没有这个委派任务："+taskID)
	}
	if task.status() == "running" {
		return nil, derr("busy", "该委派仍在运行，等完成后再用 delegate_followup；可用 delegate_status 查询")
	}
	tab := s.findTab(taskID)
	if tab == nil {
		return nil, derr("unknown_task", "委派标签已关闭："+taskID)
	}
	if d := delegationOf(tab); d != nil && util.Truthy(d.Get("takenOver")) {
		return nil, derr("taken_over", "用户已接手这个标签，Nomi 不再往里发消息")
	}
	if task.iso != nil && task.iso.Kind == IsoWorktree && !existsSync(task.iso.WorktreePath) {
		return nil, derr("not_followable", "这次委派的改动已经落地（拷回工作区或提交到新分支），worktree 已清理；"+
			"要接着改就重新委派（base_branch 填那个新分支）")
	}
	// 追问会让任务重新运行：与首次委派共用名额（#141）；满了排队等（2.3）。等用户确认期间也占着名额
	release, lent, err := s.slotFor(c.sig, true)
	if err != nil {
		return nil, err
	}
	defer release()
	preview := message
	decision := s.d.Desktop.Authorize(desktop.AuthorizeInput{
		Tool: "delegate_followup", Danger: "write",
		Summary: "向 " + cliName[task.cli()] + " 追问：" + slice(message, 80),
		Args:    util.NewObj("taskId", taskID, "message", message),
		// 追问的是用户同意过的那个委派（同一个 agent 标签、同一个目录）：不再逐次确认
		Preview: &preview, Signal: c.sig, Approved: true,
	})
	switch decision {
	case "blocked":
		return nil, derr("mode_blocked", "当前是「计划」权限模式，不能向 agent 追问")
	case "denied":
		return nil, derr("user_denied", "用户没有同意这次追问")
	case "timeout":
		return nil, derr("timeout_denied", "没有等到用户确认")
	}
	s.mu.Lock()
	task.o.Set("status", "running")
	task.o.Set("result", util.Undefined)
	task.o.Delete("followUp")
	delete(s.followUps, taskID)
	task.ctx = c
	task.lent = lent
	task.o.Set("startedAt", t0)
	s.noteLoadLocked()
	s.persistTasks()
	s.mu.Unlock()
	// 记成 running 后由它自己计数，占的名额还回去（不重复计）；借来的跑完才还
	if !lent {
		release()
	}
	// 追问与同步委派一样有自己的信号：继承父这一轮，delegate_stop 只取消这次追问
	parent := c.sig
	if parent == nil {
		parent = context.Background()
	}
	runCtx, stop := context.WithCancelCause(parent)
	s.mu.Lock()
	task.stop = stop
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		task.stop = nil
		s.mu.Unlock()
		// 跑完就释放这次运行的信号；父轮没取消的话标成 delegate_stop 取消（别算成 nomi 取消）
		if parent.Err() == nil {
			stop(stopReasonDiscarded{})
		} else {
			stop(context.Cause(parent))
		}
	}()
	return s.runChild(task, message, true, runCtx), nil
}

// followupTask：后台委派任务的追问：做完等验收时 = 退回并带上追问（同一标签与 worktree 里接着改，异步）；
// 还在跑 / 排队 → busy；已经结束的不能再追问。
func (s *Service) followupTask(rec *tasks.Record, message string, c *execCtx, t0 float64) (*util.Obj, error) {
	task := rec.Task
	if task.Executor.Kind == "nomi" {
		return nil, derr("not_followable", "派给后台 Nomi 的任务不能追问；要改就再用 delegate_to_nomi 派一次，把上次的结果和修改意见写进 context")
	}
	if task.Status != tasks.StatusAwaitingAccept {
		switch task.Status {
		case tasks.StatusQueued, tasks.StatusRunning, tasks.StatusWaitingUser, tasks.StatusNeedsReconcile:
			return nil, derr("busy", "该委派仍在运行或等用户处理，等完成后再用 delegate_followup；可用 delegate_status 查询")
		}
		return nil, derr("not_followable", "这个委派已经结束（"+task.Status+"），不能再追问；需要的话重新委派")
	}
	cli := "claude"
	if task.Executor.Kind == "cli" && task.Executor.Cli != nil {
		cli = *task.Executor.Cli
	}
	preview := message
	decision := s.d.Desktop.Authorize(desktop.AuthorizeInput{
		Tool: "delegate_followup", Danger: "write",
		Summary: "向 " + cliName[cli] + " 追问：" + slice(message, 80),
		Args:    util.NewObj("taskId", task.ID, "message", message),
		// 追问的是用户同意过的那个委派（同一个 agent 标签、同一个目录）：不再逐次确认
		Preview: &preview, Signal: c.sig, Approved: true,
	})
	switch decision {
	case "blocked":
		return nil, derr("mode_blocked", "当前是「计划」权限模式，不能向 agent 追问")
	case "denied":
		return nil, derr("user_denied", "用户没有同意这次追问")
	case "timeout":
		return nil, derr("timeout_denied", "没有等到用户确认")
	}
	r := s.d.Tasks.Command(task.ID, tasks.Command{Type: "reject", Feedback: message})
	if !r.OK {
		reason := r.Reason
		if reason == "" {
			reason = task.Status
		}
		return nil, derr("busy", "现在不能追问（"+reason+"）")
	}
	s.mu.Lock()
	delete(s.followUps, task.ID)
	s.mu.Unlock()
	next := s.d.Tasks.Get(task.ID)
	if next == nil {
		next = rec
	}
	res := s.resultFromTask(next)
	res.Set("summary", "已把追问交给 "+cliName[cli]+"，在同一个标签和 worktree 里接着改；完成后会在对话里通知。")
	res.Set("durationMs", s.d.Now()-t0)
	return s.resultForModel(res, c), nil
}
