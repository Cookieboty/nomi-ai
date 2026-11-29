package main

// 委派与持续任务共用的 agent 工作目录协调：
//   - delegateClaims：同一仓库里直接改的并行任务按文件、按优先级裁决（delegate/claims.go）；
//     编排器的工具事件（改文件类）喂给它，输的一方经 SteerTab 收到插话。
//   - sweepDelegateWorktrees：启动时清理没人认领的委派 worktree（有改动的先提交到新分支）。
//   - closeStaleDelegatedTabs：委派标签只在 Nomi 里看，用户没法在侧栏关掉：启动时关掉闲置很久、任务已结束的。

import (
	"log"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/delegate"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
)

var (
	delegateClaims      = delegate.NewClaims()
	delegateEdits       = delegate.NewEditLog()
	worktreeMainchatRef atomic.Pointer[mainchat.Registry]
)

func realGitRootOf(cwd string) string {
	root := delegate.ResolveGitRoot(cwd)
	if root == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(root); err == nil && r != "" {
		return r
	}
	return root
}

// externalGitRepoBusy 检查指定 realGitRoot 下是否另有正在改写的 CLI 标签、主对话或后台 CLI 任务；
// 会严格排除调用方自身的 conversationId 与 taskId（含 parentTaskId），避免主对话或父任务自锁。
func externalGitRepoBusy(realRoot, excludeConvID, excludeTabID, excludeTaskID string) bool {
	if realRoot == "" {
		return false
	}
	if r, err := filepath.EvalSymlinks(realRoot); err == nil && r != "" {
		realRoot = r
	}
	if o := harnessOrch; o != nil {
		tabs, _ := jsrt.Call(o.ListTabs).Get("tabs").([]any)
		for _, item := range tabs {
			x, _ := item.(*util.Obj)
			if x == nil {
				continue
			}
			id := util.Str(x.Get("id"))
			if excludeTabID != "" && id == excludeTabID {
				continue
			}
			if util.Str(x.Get("status")) != "running" || util.Str(x.Get("permissionMode")) == "plan" {
				continue
			}
			if d, _ := x.Get("delegation").(*util.Obj); d != nil && excludeTaskID != "" {
				if util.Str(d.Get("taskId")) == excludeTaskID || util.Str(d.Get("parentTaskId")) == excludeTaskID {
					continue
				}
			}
			cwd := util.Str(x.Get("cwd"))
			if cwd == "" || delegate.IsDelegateWorktree(cwd) {
				continue
			}
			if realGitRootOf(cwd) == realRoot {
				return true
			}
		}
	}
	if mc := worktreeMainchatRef.Load(); mc != nil {
		for _, conv := range mc.ActiveWritingConversations() {
			if excludeConvID != "" && conv.ConversationID == excludeConvID {
				continue
			}
			if realGitRootOf(conv.Cwd) == realRoot {
				return true
			}
		}
	}
	if ts := b8Tasks; ts != nil && ts.Runtime != nil {
		for _, tk := range ts.Runtime.List() {
			if tk.ID == "" || tk.ID == excludeTaskID || tk.Status != tasks.StatusRunning || tk.Executor.Kind != "cli" {
				continue
			}
			rec := ts.Runtime.Get(tk.ID)
			cwd := ""
			if tk.Executor.Cwd != nil {
				cwd = *tk.Executor.Cwd
			}
			if rec != nil && len(rec.Attempts) > 0 {
				if last := rec.Attempts[len(rec.Attempts)-1]; last.Carrier != nil {
					if last.Carrier.Worktree != nil && *last.Carrier.Worktree != "" {
						continue
					}
					if last.Carrier.Cwd != nil && *last.Carrier.Cwd != "" {
						cwd = *last.Carrier.Cwd
					}
				}
			}
			if cwd == "" || delegate.IsDelegateWorktree(cwd) {
				continue
			}
			if realGitRootOf(cwd) == realRoot {
				return true
			}
		}
	}
	return false
}

// wireDelegateClaims：编排器就绪后接上插话与工具事件
func wireDelegateClaims(o *harness.Orchestrator) {
	delegateClaims.SetSteer(func(tabID, text string) bool {
		p, err := gilErr(func() *jsrt.Promise[bool] { return o.SteerTab(tabID, text) })
		if err != nil {
			return false
		}
		ok, _ := jsrt.Block(p)
		return ok
	})
	jsrt.Run(func() {
		o.Events().OnOff("event", func(v any) {
			x, _ := v.(*util.Obj)
			if x == nil {
				return
			}
			ev, _ := x.Get("event").(*util.Obj)
			if ev == nil || ev.Get("type") != "tool" || ev.Get("status") == "error" {
				return
			}
			tabID := util.Str(x.Get("tabId"))
			paths := delegate.EditedPaths(util.Str(ev.Get("name")), util.Str(ev.Get("input")))
			if len(paths) == 0 {
				return
			}
			// 记下这个标签什么时候改了哪些文件：委派收尾 / 子任务里接着对话的轮次据此把改动带回来源对话
			delegateEdits.Note(tabID, paths, float64(time.Now().UnixMilli()))
			// 编排器的回调持锁：转到别的 goroutine（Touch 可能插话，插话要进编排器）
			go func() {
				if delegateClaims.Active(tabID) {
					delegateClaims.Touch(tabID, paths)
				}
			}()
		})
		o.Events().OnOff("tabs", func(v any) {
			x, _ := v.(*util.Obj)
			if x == nil {
				return
			}
			tabs, _ := x.Get("tabs").([]any)
			ids := make([]string, 0, len(tabs))
			for _, t := range tabs {
				if obj, ok := t.(*util.Obj); ok {
					if id := util.Str(obj.Get("id")); id != "" {
						ids = append(ids, id)
					}
				}
			}
			delegateEdits.Retain(ids)
		})
	})
}

// sweepDelegateWorktrees：启动时扫一遍用过的仓库，拆掉没人认领的委派 worktree。
// 认领：没结束的持续任务的执行载体、还开着的标签（含用户接手的）的工作目录
func sweepDelegateWorktrees(o *harness.Orchestrator, ts *tasks.Service) {
	roots := []string{}
	keep := map[string]bool{}
	if o != nil {
		roots = append(roots, jsrt.Call(o.RecentCwds)...)
		tabs, _ := jsrt.Call(o.ListTabs).Get("tabs").([]any)
		for _, t := range tabs {
			if x, ok := t.(*util.Obj); ok {
				if cwd := util.Str(x.Get("cwd")); cwd != "" {
					keep[cwd] = true
					if delegate.IsDelegateWorktree(cwd) {
						continue
					}
					roots = append(roots, cwd)
				}
			}
		}
	}
	if ts != nil {
		for _, t := range ts.Runtime.List() {
			rec := ts.Runtime.Get(t.ID)
			if rec == nil {
				continue
			}
			for _, a := range rec.Attempts {
				c := a.Carrier
				if c == nil {
					continue
				}
				if c.GitRoot != nil && *c.GitRoot != "" {
					roots = append(roots, *c.GitRoot)
				}
				if c.Worktree != nil && *c.Worktree != "" && !retiredTaskStatus(rec.Task.Status) {
					keep[*c.Worktree] = true
				}
			}
		}
	}
	removed := delegate.SweepOrphanWorktrees(roots, func(p string) bool { return keep[p] },
		func(m string) { log.Printf("[delegate] %s", m) })
	if len(removed) > 0 {
		log.Printf("[delegate] removed %d orphan worktree(s): %s", len(removed), strings.Join(removed, ", "))
	}
}

func retiredTaskStatus(s string) bool {
	switch s {
	case tasks.StatusDone, tasks.StatusIdle, tasks.StatusCancelled, tasks.StatusExpired, tasks.StatusFailed:
		return true
	}
	return false
}

// closeStaleDelegatedTabs：关掉闲置一周（delegate.StaleDelegatedTabMs）、没被用户接手、对应任务已结束的委派标签
func closeStaleDelegatedTabs(o *harness.Orchestrator) {
	if o == nil {
		return
	}
	now := float64(time.Now().UnixMilli())
	tabs, _ := jsrt.Call(o.ListTabs).Get("tabs").([]any)
	for _, t := range tabs {
		x, _ := t.(*util.Obj)
		// 出错 / 被停下的委派标签和正常完成的一样留一周（用户还要在里面接着说），不再 15 分钟就关
		if !delegate.DelegatedTabExpired(x, now) {
			continue
		}
		d, _ := x.Get("delegation").(*util.Obj)
		if id := util.Str(d.Get("taskId")); id != "" && taskBusy(id) {
			continue
		}
		id := util.Str(x.Get("id"))
		if _, err := gilErr(func() *util.Obj { return o.CloseTab(id) }); err != nil {
			log.Printf("[delegate] close stale tab %s: %v", id, err)
		}
	}
}
