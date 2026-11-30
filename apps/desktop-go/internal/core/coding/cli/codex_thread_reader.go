package cli

// codex_thread_reader.go：Codex 线程索引的读取（CodexThreadReader + worker）。
// 整表 SELECT 是同步的，放到 worker 里执行；纯 Go 原生并发安全，无全局锁。
// 状态机：懒启动、复用、空闲回收、超时/崩溃失败所有请求、连续崩溃回退进程内读取。

import (
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// CodexIndexRequest = 主线程 → worker。
type CodexIndexRequest struct {
	ID   int
	File string
}

// CodexIndexReply = worker → 主线程（Ok=false 时 Message 为错误信息）。
type CodexIndexReply struct {
	ID      int
	Ok      bool
	Rows    []*util.Obj
	Message string
}

// CodexIndexWorkerLike = worker 中用到的部分（测试可注入假 worker）。
// PostMessage 返回 error 等价同步抛错。
type CodexIndexWorkerLike interface {
	PostMessage(m CodexIndexRequest) error
	OnMessage(fn func(CodexIndexReply))
	OnError(fn func(error))
	OnExit(fn func(code int))
	Terminate()
	Ref()
	Unref()
}

// CodexThreadReaderOptions：读取器选项（nil 指针 = undefined）。
type CodexThreadReaderOptions struct {
	// Spawn 返回 (nil, nil) 或 error 表示不可用，直接进程内读取；Spawn 本身为 nil = 不用 worker。
	Spawn      func() (CodexIndexWorkerLike, error)
	Local      func(file string) ([]*util.Obj, error)
	TimeoutMs  *int
	IdleMs     *int
	MaxCrashes *int
	// Warn = log.warn（默认写标准日志）。
	Warn func(msg string, args ...any)
}

type crPending struct {
	p     *util.Future[[]*util.Obj]
	timer *time.Timer
}

// CodexThreadReader：Codex 线程索引读取器（并发安全）。
type CodexThreadReader struct {
	mu         sync.Mutex
	opts       CodexThreadReaderOptions
	w          CodexIndexWorkerLike
	seq        int
	pending    map[int]*crPending
	order      []int // Map 插入序（failAll 按序 reject）
	crashes    int
	inProc     bool
	idle       *time.Timer
	timeoutMs  int
	idleMs     int
	maxCrashes int
}

func NewCodexThreadReader(opts CodexThreadReaderOptions) *CodexThreadReader {
	r := &CodexThreadReader{opts: opts, pending: map[int]*crPending{}, timeoutMs: 10_000, idleMs: 60_000, maxCrashes: 3}
	if opts.TimeoutMs != nil {
		r.timeoutMs = *opts.TimeoutMs
	}
	if opts.IdleMs != nil {
		r.idleMs = *opts.IdleMs
	}
	if opts.MaxCrashes != nil {
		r.maxCrashes = *opts.MaxCrashes
	}
	return r
}

func (r *CodexThreadReader) warn(msg string, args ...any) {
	if r.opts.Warn != nil {
		r.opts.Warn(msg, args...)
		return
	}
	log.Println(append([]any{"[codex-index]", msg}, args...)...)
}

// InProcess = get inProcess。
func (r *CodexThreadReader) InProcess() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inProc
}

// Running = get running。
func (r *CodexThreadReader) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.w != nil
}

func (r *CodexThreadReader) Read(file string) ([]*util.Obj, error) {
	r.mu.Lock()
	r.cancelIdleLocked()
	var w CodexIndexWorkerLike
	if !r.inProc {
		w = r.workerLocked()
	}
	if w == nil {
		r.inProc = true
		r.mu.Unlock()
		local := r.opts.Local
		if local == nil {
			local = func(f string) ([]*util.Obj, error) { return ReadCodexThreads(f), nil }
		}
		return local(file)
	}
	r.seq++
	id := r.seq
	p := util.NewFuture[[]*util.Obj]()
	timer := time.AfterFunc(time.Duration(r.timeoutMs)*time.Millisecond, func() {
		r.crash(w, errors.New("Codex index query timed out"), false)
	})
	r.pending[id] = &crPending{p: p, timer: timer}
	r.order = append(r.order, id)
	needRef := len(r.pending) == 1
	r.mu.Unlock()

	if needRef {
		w.Ref()
	}
	if err := w.PostMessage(CodexIndexRequest{ID: id, File: file}); err != nil {
		r.settle(id, err, nil)
	}
	return p.Wait()
}

// Shutdown = shutdown()：立即结束 worker（进行中的请求失败）。
func (r *CodexThreadReader) Shutdown() {
	r.mu.Lock()
	r.cancelIdleLocked()
	w := r.w
	r.w = nil
	all := r.takeAllPendingLocked()
	r.mu.Unlock()

	err := errors.New("Codex index reader closed")
	for _, p := range all {
		if p.timer != nil {
			p.timer.Stop()
		}
		p.p.Reject(err)
	}
	if w != nil {
		w.Terminate()
	}
}

func (r *CodexThreadReader) workerLocked() CodexIndexWorkerLike {
	if r.w != nil {
		return r.w
	}
	if r.opts.Spawn == nil {
		return nil
	}
	w, err := r.opts.Spawn()
	if err != nil {
		r.warn("Codex 索引 worker 无法启动，改用主进程内读取", err)
		return nil
	}
	if w == nil {
		return nil
	}
	w.Unref()
	w.OnMessage(func(m CodexIndexReply) {
		r.mu.Lock()
		if r.w != w {
			r.mu.Unlock()
			return
		}
		r.crashes = 0
		r.mu.Unlock()
		if m.Ok {
			r.settle(m.ID, nil, m.Rows)
		} else {
			r.settle(m.ID, errors.New(m.Message), nil)
		}
	})
	w.OnError(func(e error) { r.crash(w, e, true) })
	w.OnExit(func(code int) { r.crash(w, fmt.Errorf("Codex index worker exited (%d)", code), true) })
	r.w = w
	return w
}

func (r *CodexThreadReader) crash(w CodexIndexWorkerLike, e error, count bool) {
	r.mu.Lock()
	if r.w != w {
		r.mu.Unlock()
		return
	}
	r.w = nil
	r.cancelIdleLocked()
	if count {
		r.crashes++
	}
	crashes := r.crashes
	hitMax := crashes >= r.maxCrashes
	if hitMax {
		r.inProc = true
	}
	all := r.takeAllPendingLocked()
	r.mu.Unlock()

	r.warn("Codex 索引 worker 异常", e.Error())
	for _, p := range all {
		if p.timer != nil {
			p.timer.Stop()
		}
		p.p.Reject(e)
	}
	w.Terminate()
	if hitMax {
		r.warn(fmt.Sprintf("Codex 索引 worker 连续 %d 次异常，改用主进程内读取", crashes))
	}
}

func (r *CodexThreadReader) delLocked(id int) {
	delete(r.pending, id)
	for i, x := range r.order {
		if x == id {
			r.order = append(r.order[:i:i], r.order[i+1:]...)
			break
		}
	}
}

func (r *CodexThreadReader) takeAllPendingLocked() []*crPending {
	ids := r.order
	all := make([]*crPending, 0, len(ids))
	for _, id := range ids {
		if p := r.pending[id]; p != nil {
			all = append(all, p)
		}
	}
	r.pending = map[int]*crPending{}
	r.order = nil
	return all
}

func (r *CodexThreadReader) settle(id int, err error, rows []*util.Obj) {
	r.mu.Lock()
	p, ok := r.pending[id]
	if !ok {
		r.mu.Unlock()
		return
	}
	r.delLocked(id)
	var unrefW CodexIndexWorkerLike
	if len(r.pending) == 0 && r.w != nil {
		unrefW = r.w
	}
	r.maybeIdleLocked()
	r.mu.Unlock()

	if p.timer != nil {
		p.timer.Stop()
	}
	if unrefW != nil {
		unrefW.Unref()
	}
	if err != nil {
		p.p.Reject(err)
	} else {
		if rows == nil {
			rows = []*util.Obj{}
		}
		p.p.Resolve(rows)
	}
}

func (r *CodexThreadReader) cancelIdleLocked() {
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
	}
}

func (r *CodexThreadReader) maybeIdleLocked() {
	if r.w == nil || len(r.pending) > 0 || r.idle != nil {
		return
	}
	var t *time.Timer
	t = time.AfterFunc(time.Duration(r.idleMs)*time.Millisecond, func() {
		r.mu.Lock()
		if r.idle != t {
			r.mu.Unlock()
			return
		}
		r.idle = nil
		if len(r.pending) > 0 {
			r.mu.Unlock()
			return
		}
		w := r.w
		r.w = nil
		r.mu.Unlock()
		if w != nil {
			w.Terminate()
		}
	})
	r.idle = t
}

/* ------------------------- 默认 worker：goroutine ------------------------- */

// goWorker：每个请求在独立 goroutine 中调用 ReadCodexThreads 并派发回调。
// Ref/Unref 无操作（Go 进程存活不受 goroutine 影响）。
type goWorker struct {
	mu         sync.Mutex
	onMsg      func(CodexIndexReply)
	onErr      func(error)
	terminated bool
	quit       chan struct{}
	reqs       chan CodexIndexRequest
}

func newGoWorker() *goWorker {
	w := &goWorker{
		quit: make(chan struct{}),
		reqs: make(chan CodexIndexRequest, 64),
	}
	go w.loop()
	return w
}

func (w *goWorker) loop() {
	for {
		select {
		case <-w.quit:
			return
		case m := <-w.reqs:
			var reply CodexIndexReply
			var panicErr error
			func() {
				defer func() {
					if p := recover(); p != nil {
						panicErr = fmt.Errorf("%v", p)
					}
				}()
				reply = CodexIndexReply{ID: m.ID, Ok: true, Rows: ReadCodexThreads(m.File)}
			}()
			w.mu.Lock()
			term := w.terminated
			onMsg, onErr := w.onMsg, w.onErr
			w.mu.Unlock()
			if term {
				return
			}
			if panicErr != nil {
				if onErr != nil {
					onErr(panicErr)
				}
				continue
			}
			if onMsg != nil {
				onMsg(reply)
			}
		}
	}
}

func (w *goWorker) PostMessage(m CodexIndexRequest) error {
	w.mu.Lock()
	term := w.terminated
	w.mu.Unlock()
	if term {
		return nil // 已终止 worker 的 postMessage 静默丢弃
	}
	select {
	case w.reqs <- m:
	case <-w.quit:
	}
	return nil
}

func (w *goWorker) OnMessage(fn func(CodexIndexReply)) {
	w.mu.Lock()
	w.onMsg = fn
	w.mu.Unlock()
}

func (w *goWorker) OnError(fn func(error)) {
	w.mu.Lock()
	w.onErr = fn
	w.mu.Unlock()
}

func (w *goWorker) OnExit(func(int)) {}

func (w *goWorker) Terminate() {
	w.mu.Lock()
	if !w.terminated {
		w.terminated = true
		close(w.quit)
	}
	w.mu.Unlock()
}

func (w *goWorker) Ref()   {}
func (w *goWorker) Unref() {}

var (
	sharedCodexMu     sync.Mutex
	sharedCodexReader *CodexThreadReader
)

// ReadCodexThreadsAsync = readCodexThreadsAsync（共享读取器，同步并发安全）。
func ReadCodexThreadsAsync(file string) ([]*util.Obj, error) {
	sharedCodexMu.Lock()
	if sharedCodexReader == nil {
		sharedCodexReader = NewCodexThreadReader(CodexThreadReaderOptions{
			Spawn: func() (CodexIndexWorkerLike, error) { return newGoWorker(), nil },
		})
	}
	r := sharedCodexReader
	sharedCodexMu.Unlock()
	return r.Read(file)
}

// SetCodexThreadReader = setCodexThreadReader（测试用）。
func SetCodexThreadReader(r *CodexThreadReader) {
	sharedCodexMu.Lock()
	prev := sharedCodexReader
	sharedCodexReader = r
	sharedCodexMu.Unlock()
	if prev != nil {
		prev.Shutdown()
	}
}
