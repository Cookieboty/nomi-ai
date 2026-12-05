package utils

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// ErrWriteSkipped tells Flush to drop a produce result without calling onError
// (e.g. the tab was closed and the file must stay deleted).
var ErrWriteSkipped = errors.New("write skipped")

// Produce：写入时才生成内容。
type Produce func() (string, error)

var (
	liveMu      sync.Mutex
	liveWriters = map[*FileWriter]struct{}{}
)

type inflightWrite struct {
	data string
	g    int
}

// FileWriter：按文件去抖、合并、原子写（CoalescedWriter）。
// 异步写在 goroutine 里做，rename 前按代次判断是否已被更新的写覆盖。
type FileWriter struct {
	mu       sync.Mutex
	delay    time.Duration
	dispatch func(func())
	onError  func(file string, err error)
	pending  map[string]Produce
	order    []string
	inflight map[string]inflightWrite
	gen      map[string]int
	timer    *time.Timer
	chain    chan struct{}
	seq      int
	// commitHook runs on the write goroutine after the temp file is written and
	// before the generation check and rename. A non-nil error fails that commit
	// and keeps the inflight snapshot. Tests use it to pause or fail a commit;
	// production leaves it nil.
	commitHook func(file string) error
}

// NewFileWriter：delayMs <= 0 用 200。
func NewFileWriter(delayMs int, onError func(string, error)) *FileWriter {
	if delayMs <= 0 {
		delayMs = 200
	}
	if onError == nil {
		onError = func(string, error) {}
	}
	done := make(chan struct{})
	close(done)
	w := &FileWriter{delay: time.Duration(delayMs) * time.Millisecond, onError: onError,
		pending: map[string]Produce{}, inflight: map[string]inflightWrite{}, gen: map[string]int{}, chain: done}
	liveMu.Lock()
	liveWriters[w] = struct{}{}
	liveMu.Unlock()
	return w
}

// SetDispatch 设置触发定时刷盘与异步失败回调的调度器（可选，用于过渡期串行化 Produce/onError）。
func (w *FileWriter) SetDispatch(fn func(func())) {
	w.mu.Lock()
	w.dispatch = fn
	w.mu.Unlock()
}

func (w *FileWriter) runDispatched(fn func()) {
	w.mu.Lock()
	d := w.dispatch
	w.mu.Unlock()
	if d != nil {
		d(fn)
		return
	}
	fn()
}

func (w *FileWriter) Schedule(file string, produce Produce) {
	w.mu.Lock()
	if _, ok := w.pending[file]; !ok {
		w.order = append(w.order, file)
	}
	w.pending[file] = produce
	if w.timer != nil {
		w.mu.Unlock()
		return
	}
	var t *time.Timer
	t = time.AfterFunc(w.delay, func() {
		w.mu.Lock()
		if w.timer != t {
			w.mu.Unlock()
			return
		}
		w.timer = nil
		w.mu.Unlock()
		w.runDispatched(func() { w.Flush() })
	})
	w.timer = t
	w.mu.Unlock()
}

// Cancel drops a pending write (e.g. the file is about to be deleted).
func (w *FileWriter) Cancel(file string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.pending[file]; ok {
		delete(w.pending, file)
		w.order = removeStr(w.order, file)
	}
	delete(w.inflight, file)
	w.gen[file]++
}

// Has reports a debounced write that Flush has not picked up yet.
// A snapshot already handed to the async writer is not pending; use HasUncommitted.
func (w *FileWriter) Has(file string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.pending[file]
	return ok
}

// HasUncommitted reports a debounced write or a snapshot that is not yet in the
// real file. A failed commit stays here so the caller can keep its memory copy
// and FlushSync can retry the same bytes.
func (w *FileWriter) HasUncommitted(file string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.pending[file]; ok {
		return true
	}
	_, ok := w.inflight[file]
	return ok
}

// SetCommitHook installs a test hook for the next commits. Pass nil to remove it.
func (w *FileWriter) SetCommitHook(fn func(file string) error) {
	w.mu.Lock()
	w.commitHook = fn
	w.mu.Unlock()
}

func (w *FileWriter) HasPendingUnder(dir string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for f := range w.pending {
		if strings.HasPrefix(f, dir) {
			return true
		}
	}
	for f := range w.inflight {
		if strings.HasPrefix(f, dir) {
			return true
		}
	}
	return false
}

func removeStr(xs []string, s string) []string {
	out := xs[:0]
	for _, x := range xs {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

type fwJob struct {
	file string
	p    Produce
}

func (w *FileWriter) take() []fwJob {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	batch := make([]fwJob, 0, len(w.order))
	for _, f := range w.order {
		batch = append(batch, fwJob{f, w.pending[f]})
	}
	w.pending = map[string]Produce{}
	w.order = nil
	return batch
}

func (w *FileWriter) tmpName(file string) string {
	w.seq++
	return fmt.Sprintf("%s.%d.%d.tmp", file, os.Getpid(), w.seq)
}

// Flush writes everything pending asynchronously; the returned channel closes when written.
func (w *FileWriter) Flush() <-chan struct{} {
	w.mu.Lock()
	batch := w.take()
	if len(batch) == 0 {
		c := w.chain
		w.mu.Unlock()
		return c
	}
	w.mu.Unlock()
	type job struct {
		file, data, tmp string
		g               int
	}
	var jobs []job
	for _, b := range batch {
		// Snapshot gen before produce so Cancel during/after take() invalidates this write.
		w.mu.Lock()
		startGen := w.gen[b.file]
		w.mu.Unlock()
		data, err := b.p()
		if err != nil {
			if !errors.Is(err, ErrWriteSkipped) {
				w.onError(b.file, err)
			}
			continue
		}
		w.mu.Lock()
		if w.gen[b.file] != startGen {
			w.mu.Unlock()
			continue
		}
		w.gen[b.file]++
		g := w.gen[b.file]
		w.inflight[b.file] = inflightWrite{data, g}
		jobs = append(jobs, job{b.file, data, w.tmpName(b.file), g})
		w.mu.Unlock()
	}
	w.mu.Lock()
	prev := w.chain
	next := make(chan struct{})
	w.chain = next
	w.mu.Unlock()
	go func() {
		<-prev
		var wg sync.WaitGroup
		for _, j := range jobs {
			wg.Add(1)
			go func(j job) {
				defer wg.Done()
				// Drop the inflight entry only after this generation lands. A failed
				// commit keeps the snapshot: clearing it would look like a successful
				// write and let a cache drop the only copy.
				failed := false
				defer func() {
					if failed {
						return
					}
					w.mu.Lock()
					if cur, ok := w.inflight[j.file]; ok && cur.g == j.g {
						delete(w.inflight, j.file)
					}
					w.mu.Unlock()
				}()
				fail := func(err error) {
					failed = true
					_ = os.Remove(j.tmp)
					go w.runDispatched(func() { w.onError(j.file, err) })
				}
				if err := os.WriteFile(j.tmp, []byte(j.data), 0o666); err != nil {
					fail(err)
					return
				}
				w.mu.Lock()
				hook := w.commitHook
				w.mu.Unlock()
				if hook != nil {
					if err := hook(j.file); err != nil {
						fail(err)
						return
					}
				}
				w.mu.Lock()
				stale := w.gen[j.file] != j.g
				var err error
				if !stale {
					err = os.Rename(j.tmp, j.file)
				}
				w.mu.Unlock()
				if stale || err != nil {
					_ = os.Remove(j.tmp)
				}
				if err != nil {
					fail(err)
				}
			}(j)
		}
		wg.Wait()
		close(next)
	}()
	return next
}

// FlushSync writes everything pending now, synchronously.
func (w *FileWriter) FlushSync() {
	w.mu.Lock()
	batch := w.take()
	seen := map[string]bool{}
	for _, b := range batch {
		seen[b.file] = true
	}
	for f, in := range w.inflight {
		if !seen[f] {
			data := in.data
			batch = append(batch, fwJob{f, func() (string, error) { return data, nil }})
		}
	}
	w.inflight = map[string]inflightWrite{}
	w.mu.Unlock()
	for _, b := range batch {
		w.mu.Lock()
		startGen := w.gen[b.file]
		tmp := w.tmpName(b.file)
		w.mu.Unlock()
		data, err := b.p()
		if err != nil {
			if !errors.Is(err, ErrWriteSkipped) {
				w.onError(b.file, err)
			}
			continue
		}
		w.mu.Lock()
		stale := w.gen[b.file] != startGen
		if !stale {
			w.gen[b.file]++
		}
		w.mu.Unlock()
		if stale {
			continue
		}
		if err = os.WriteFile(tmp, []byte(data), 0o666); err == nil {
			err = os.Rename(tmp, b.file)
		}
		if err != nil {
			_ = os.Remove(tmp)
			w.onError(b.file, err)
		}
	}
}

// Dispose = flushSync + stop tracking.
func (w *FileWriter) Dispose() {
	w.FlushSync()
	liveMu.Lock()
	delete(liveWriters, w)
	liveMu.Unlock()
}

// FlushPendingWritesSync = flushPendingWritesSync(dir?)（dir "" = 全部）。
func FlushPendingWritesSync(dir string) {
	liveMu.Lock()
	ws := make([]*FileWriter, 0, len(liveWriters))
	for w := range liveWriters {
		ws = append(ws, w)
	}
	liveMu.Unlock()
	for _, w := range ws {
		if dir == "" || w.HasPendingUnder(dir) {
			w.FlushSync()
		}
	}
}
