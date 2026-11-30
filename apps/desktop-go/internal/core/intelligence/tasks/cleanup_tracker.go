package tasks

import (
	"sync"
	"time"
)

// cleanupTracker 管理执行者停止后的清理等待信号与活跃执行代次。
// 内部独立持锁，不回调 Runtime，避免与 Runtime.ownerMu / mu 交叉嵌套。
type cleanupTracker struct {
	mu        sync.Mutex
	needed    map[string]bool
	done      map[string]chan struct{}
	activeGen map[string]int
	exited    map[string]bool
}

func newCleanupTracker() *cleanupTracker {
	return &cleanupTracker{
		needed:    map[string]bool{},
		done:      map[string]chan struct{}{},
		activeGen: map[string]int{},
		exited:    map[string]bool{},
	}
}

func closeChanOnce(ch chan struct{}) {
	if ch == nil {
		return
	}
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func awaitCleanupChan(ch chan struct{}) func() bool {
	if ch == nil {
		return func() bool { return true }
	}
	return func() bool {
		select {
		case <-ch:
			return true
		case <-time.After(CleanupWait):
			return false
		}
	}
}

// startAttempt 记录新一次执行启动，清理上一轮可能残留的退出信号。
func (t *cleanupTracker) startAttempt(id string, gen int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	closeChanOnce(t.done[id])
	delete(t.needed, id)
	delete(t.done, id)
	t.activeGen[id] = gen
	t.exited[id] = false
}

// prepare 在发起停执行者命令之前预先准备等待 channel，避免同步退出错过唤醒信号；
// 不提前设置 needed，以免吞掉 cancel 命令自身的落盘失败。
func (t *cleanupTracker) prepare(id string) func() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited[id] {
		closeChanOnce(t.done[id])
		delete(t.needed, id)
		delete(t.done, id)
		return func() bool { return true }
	}
	ch := t.done[id]
	if ch == nil {
		ch = make(chan struct{})
		t.done[id] = ch
	}
	return awaitCleanupChan(ch)
}

// beginStop 在调用 Executor.Stop 前登记清理等待标识；若已退出则清理残留状态。
func (t *cleanupTracker) beginStop(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited[id] {
		closeChanOnce(t.done[id])
		delete(t.needed, id)
		delete(t.done, id)
		return
	}
	t.needed[id] = true
}

// track 登记并返回等待执行者退出的函数；若执行者已退出则不重建 channel，直接返回已完成态。
func (t *cleanupTracker) track(id string) func() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited[id] {
		closeChanOnce(t.done[id])
		delete(t.needed, id)
		delete(t.done, id)
		return func() bool { return true }
	}
	t.needed[id] = true
	ch := t.done[id]
	if ch == nil {
		ch = make(chan struct{})
		t.done[id] = ch
	}
	return awaitCleanupChan(ch)
}

// settleIfNeeded 在停执行者期间遇到保存失败时安全关闭并清理等待状态，防止 double-close panic。
func (t *cleanupTracker) settleIfNeeded(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.needed[id] {
		return false
	}
	closeChanOnce(t.done[id])
	delete(t.needed, id)
	delete(t.done, id)
	return true
}

// markExited 标记指定代次的执行者已退出，并唤醒所有等待该任务退出的调用方。
func (t *cleanupTracker) markExited(id string, gen int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cur, ok := t.activeGen[id]; ok && gen > 0 && cur != gen {
		return
	}
	t.exited[id] = true
	closeChanOnce(t.done[id])
	delete(t.needed, id)
	delete(t.done, id)
}
