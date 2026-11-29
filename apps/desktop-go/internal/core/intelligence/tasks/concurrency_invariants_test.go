package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type atomicFailingStore struct {
	*memStoreSafe
	fail atomic.Bool
}

func (s *atomicFailingStore) Save(r Record) (Record, error) {
	if s.fail.Load() {
		return Record{}, errors.New("injected save failure")
	}
	return s.memStoreSafe.Save(r)
}

type invariantExec struct {
	mu      sync.Mutex
	started chan AttemptContext
	onStop  func(id string, gen int, reason string)
	stops   []int
}

func newInvariantExec() *invariantExec {
	return &invariantExec{started: make(chan AttemptContext, 16)}
}

func (e *invariantExec) Prepare(t Task) (ExecutionSnapshot, *TaskError) {
	return ExecutionSnapshot{GrantVersion: t.Grant.Version}, nil
}

func (e *invariantExec) Start(ctx AttemptContext) {
	e.started <- ctx
}

func (e *invariantExec) Resume(string, int, Answer) {}

func (e *invariantExec) Stop(id string, gen int, reason string) {
	e.mu.Lock()
	e.stops = append(e.stops, gen)
	cb := e.onStop
	e.mu.Unlock()
	if cb != nil {
		cb(id, gen, reason)
	}
}

func newInvariantRuntime(ex Executor, st StoreLike) (*Runtime, *atomic.Int64) {
	var now atomic.Int64
	now.Store(1_800_000_000_000)
	var ids atomic.Int64
	rt := NewRuntime(RuntimeDeps{
		Store:              st,
		Executors:          map[string]Executor{"nomi": ex},
		Now:                func() int64 { return now.Load() },
		SetTimer:           func(func(), int64) func() { return func() {} },
		NewID:              func(p string) string { return fmt.Sprintf("%s_%d", p, ids.Add(1)) },
		Log:                &nopLog{},
		HeartbeatTimeoutMs: 50,
	})
	rt.Start()
	return rt, &now
}

func startRunningTask(t *testing.T, rt *Runtime, ex *invariantExec) AttemptContext {
	t.Helper()
	task, err := rt.CreateChecked(CreateInput{
		Title:      "concurrent-test",
		Trigger:    Trigger{Kind: "manual"},
		Executor:   ExecutorSpec{Kind: "nomi"},
		Acceptance: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := rt.Command(task.ID, Command{Type: "runNow"}); !r.OK {
		t.Fatalf("runNow failed: %+v", r)
	}
	select {
	case ctx := <-ex.started:
		return ctx
	case <-time.After(time.Second):
		t.Fatal("executor did not start in time")
		return AttemptContext{}
	}
}

func TestConcurrencyRuntimeSaveFailureLateReportsAndExitNoPanicNoWait(t *testing.T) {
	st := &atomicFailingStore{memStoreSafe: newMemStoreSafe()}
	ex := newInvariantExec()
	rt, _ := newInvariantRuntime(ex, st)
	ctx := startRunningTask(t, rt, ex)

	// 落盘失败后释放未启动/取消，此时 cleanupNeeded=true 且存在等待 channel
	st.fail.Store(true)
	_, await := rt.ReleaseUnstarted(ctx.Task.ID, 0)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx.Report.Usage(UsageDelta{InputTokens: int64(i + 1)})
			ctx.Report.Carrier(Carrier{TabID: ptr(fmt.Sprintf("t_%d", i))})
			ctx.Report.Failed(TaskError{Code: "late", Message: "late failure"})
			ctx.Report.Completed(AttemptResult{Summary: "late"})
			rt.ExecutorExited(ctx.Task.ID, ctx.Attempt.Gen)
			_ = rt.TrackCleanup(ctx.Task.ID)
		}(i)
	}
	wg.Wait()

	t0 := time.Now()
	if !await() {
		t.Fatal("await returned false")
	}
	if elapsed := time.Since(t0); elapsed >= 500*time.Millisecond {
		t.Fatalf("await waited too long: %v", elapsed)
	}

	t1 := time.Now()
	if !rt.TrackCleanup(ctx.Task.ID)() {
		t.Fatal("subsequent TrackCleanup await returned false")
	}
	if elapsed := time.Since(t1); elapsed >= 200*time.Millisecond {
		t.Fatalf("subsequent TrackCleanup blocked after exit: %v", elapsed)
	}
}

func TestConcurrencyRuntimeReleaseUnstartedSyncExitDoesNotWait(t *testing.T) {
	st := &atomicFailingStore{memStoreSafe: newMemStoreSafe()}
	ex := newInvariantExec()
	rt, _ := newInvariantRuntime(ex, st)
	ex.onStop = func(id string, gen int, _ string) {
		rt.ExecutorExited(id, gen)
	}
	ctx := startRunningTask(t, rt, ex)

	t0 := time.Now()
	res, await := rt.ReleaseUnstarted(ctx.Task.ID, 0)
	if !res.OK {
		t.Fatalf("ReleaseUnstarted failed: %+v", res)
	}
	if !await() {
		t.Fatal("await returned false after synchronous exit")
	}
	if elapsed := time.Since(t0); elapsed >= 200*time.Millisecond {
		t.Fatalf("ReleaseUnstarted blocked after synchronous exit: %v", elapsed)
	}
	t1 := time.Now()
	if !rt.TrackCleanup(ctx.Task.ID)() {
		t.Fatal("second TrackCleanup returned false")
	}
	if elapsed := time.Since(t1); elapsed >= 200*time.Millisecond {
		t.Fatalf("second TrackCleanup blocked after exit: %v", elapsed)
	}
}

func TestConcurrencyRuntimeDiscardHandoffRunExplicitGenAndSyncExit(t *testing.T) {
	st := &atomicFailingStore{memStoreSafe: newMemStoreSafe()}
	ex := newInvariantExec()
	rt, _ := newInvariantRuntime(ex, st)
	ctx := startRunningTask(t, rt, ex)

	// 传入不匹配的 gen，不应停掉当前 gen=1 的执行者，也不应卡满 2s CleanupWait
	tWrong := time.Now()
	resWrong, awaitWrong := rt.DiscardHandoffRun(ctx.Task.ID, ctx.Attempt.Gen+99)
	if !resWrong.OK || !awaitWrong() {
		t.Fatalf("unexpected result for stale gen: %+v", resWrong)
	}
	if elapsed := time.Since(tWrong); elapsed >= 200*time.Millisecond {
		t.Fatalf("stale gen DiscardHandoffRun blocked: %v", elapsed)
	}
	ex.mu.Lock()
	stopCount := len(ex.stops)
	ex.mu.Unlock()
	if stopCount != 0 {
		t.Fatalf("stale gen stopped active executor: %v", ex.stops)
	}

	// 同步退出场景：Stop 中同步触发 ExecutorExited，不应错过唤醒信号
	ex.onStop = func(id string, gen int, _ string) {
		rt.ExecutorExited(id, gen)
	}
	t0 := time.Now()
	res, await := rt.DiscardHandoffRun(ctx.Task.ID, ctx.Attempt.Gen)
	if !res.OK {
		t.Fatalf("DiscardHandoffRun failed: %+v", res)
	}
	if !await() {
		t.Fatal("await returned false")
	}
	if elapsed := time.Since(t0); elapsed >= 200*time.Millisecond {
		t.Fatalf("DiscardHandoffRun blocked on sync exit: %v", elapsed)
	}
	ex.mu.Lock()
	defer ex.mu.Unlock()
	if len(ex.stops) != 1 || ex.stops[0] != ctx.Attempt.Gen {
		t.Fatalf("expected stop with gen %d, got %v", ctx.Attempt.Gen, ex.stops)
	}
}

func TestConcurrencyRuntimeWatchHeartbeatTimeoutTracksCleanup(t *testing.T) {
	st := &atomicFailingStore{memStoreSafe: newMemStoreSafe()}
	ex := newInvariantExec()
	rt, now := newInvariantRuntime(ex, st)
	ctx := startRunningTask(t, rt, ex)

	stopCalled := make(chan struct{}, 1)
	ex.onStop = func(id string, gen int, _ string) {
		// 若 Stop 前已登记 cleanupNeeded，这里落盘失败的迟到回报会安全落定而不阻塞
		st.fail.Store(true)
		rt.ExecutorExited(id, gen)
		stopCalled <- struct{}{}
	}
	now.Add(100)
	rt.Tick()

	select {
	case <-stopCalled:
	case <-time.After(time.Second):
		t.Fatal("watch did not stop timed-out executor")
	}
	t0 := time.Now()
	if !rt.TrackCleanup(ctx.Task.ID)() {
		t.Fatal("TrackCleanup returned false")
	}
	if elapsed := time.Since(t0); elapsed >= 200*time.Millisecond {
		t.Fatalf("TrackCleanup waited too long: %v", elapsed)
	}
}

func TestConcurrencyEventHubRemoveDuringSlowFireDoesNotReviveFile(t *testing.T) {
	for _, mode := range []string{"observe", "act"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			fireEntered := make(chan struct{}, 1)
			releaseFire := make(chan struct{})
			var fireCalls atomic.Int32
			var now atomic.Int64
			now.Store(evT0)

			hub := NewEventHub(EventHubDeps{
				Root: root,
				Sources: func() []*EventSource {
					return []*EventSource{{ID: "fake", MinIntervalMs: 1000}}
				},
				Fire: func(id, key string) CmdResult {
					if fireCalls.Add(1) == 1 {
						fireEntered <- struct{}{}
						<-releaseFire
					}
					return CmdResult{OK: true}
				},
				Changed:  func(string) {},
				Log:      &nopLog{},
				Now:      func() int64 { return now.Load() },
				SetTimer: func(func(), int64) func() { return func() {} },
			})

			task := evTask(mode, 60_000)
			hub.Start([]Task{task})
			defer hub.Stop()

			hub.Ingest(task.ID, []SourceEvent{sev("k1", evT0)})
			if mode == "act" {
				now.Add(70_000)
			}

			var triggerWG sync.WaitGroup
			triggerWG.Add(1)
			go func() {
				defer triggerWG.Done()
				if mode == "observe" {
					hub.ProcessObserved(task.ID)
				} else {
					hub.maybeFlush(task.ID)
				}
			}()

			<-fireEntered

			var raceWG sync.WaitGroup
			raceWG.Add(3)
			go func() {
				defer raceWG.Done()
				hub.Remove(task.ID)
			}()
			go func() {
				defer raceWG.Done()
				hub.Ingest(task.ID, []SourceEvent{sev("k2", evT0+1)})
			}()
			go func() {
				defer raceWG.Done()
				_ = hub.Observed(task.ID)
				_ = hub.ProcessObserved(task.ID)
			}()

			// 给并发 Remove 足够机会与阻塞的 Fire 交错
			time.Sleep(15 * time.Millisecond)
			close(releaseFire)
			triggerWG.Wait()
			raceWG.Wait()

			if _, err := os.Stat(filepath.Join(root, task.ID+".json")); !os.IsNotExist(err) {
				t.Fatalf("removed task state file revived on disk: err=%v", err)
			}
		})
	}
}

func TestConcurrencyEventHubPanicCleansFlushingAndDraining(t *testing.T) {
	root := t.TempDir()
	var shouldPanic atomic.Bool
	shouldPanic.Store(true)
	var sourcePanic atomic.Bool
	var synced atomic.Int32

	hub := NewEventHub(EventHubDeps{
		Root: root,
		Sources: func() []*EventSource {
			if sourcePanic.Load() {
				panic("sources boom")
			}
			return []*EventSource{{
				ID:            "fake",
				MinIntervalMs: 1000,
				Subscribe: func(json.RawMessage, Task, func(SourceEvent)) func() {
					synced.Add(1)
					return func() {}
				},
			}}
		},
		Fire: func(id, key string) CmdResult {
			if shouldPanic.Load() {
				panic("fire boom")
			}
			return CmdResult{OK: true}
		},
		Changed:  func(string) {},
		Log:      &nopLog{},
		Now:      func() int64 { return evT0 },
		SetTimer: func(func(), int64) func() { return func() {} },
	})

	task := evTask("observe", 0)
	hub.Start([]Task{task})
	defer hub.Stop()

	hub.Ingest(task.ID, []SourceEvent{sev("k1", evT0)})

	func() {
		defer func() { _ = recover() }()
		hub.ProcessObserved(task.ID)
	}()

	shouldPanic.Store(false)
	res := hub.ProcessObserved(task.ID)
	if !res.OK {
		t.Fatalf("flushing leaked after panic, got: %+v", res)
	}

	// 验证 SyncAsync 的 draining 在 panic 后也能恢复
	hub.mu.Lock()
	hub.stopped = false
	hub.mu.Unlock()
	sourcePanic.Store(true)
	t2 := evTask("observe", 0)
	t2.ID = "task_panic_sync"
	hub.SyncAsync(t2)

	deadline := time.Now().Add(time.Second)
	for {
		hub.qmu.Lock()
		draining := hub.draining
		hub.qmu.Unlock()
		if !draining {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("SyncAsync draining stayed true after panic")
		}
		time.Sleep(5 * time.Millisecond)
	}

	sourcePanic.Store(false)
	t3 := evTask("observe", 0)
	t3.ID = "task_recover_sync"
	hub.SyncAsync(t3)

	deadline = time.Now().Add(time.Second)
	for synced.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("SyncAsync did not drain after panic recovery")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConcurrencyOutboxPushAndTimerFlushDeliverExactlyOnce(t *testing.T) {
	var now atomic.Int64
	now.Store(1_800_000_000_000)
	var idSeq atomic.Int64
	var activeSenders atomic.Int32
	var maxConcurrent atomic.Int32

	var recMu sync.Mutex
	deliveredCount := map[string]int{}
	var timersMu sync.Mutex
	var timers []*time.Timer

	ob := NewOutbox(OutboxDeps{
		File: filepath.Join(t.TempDir(), "outbox.json"),
		Now:  func() int64 { return now.Add(10) },
		SetTimer: func(fn func(), ms int64) func() {
			delay := time.Duration(min(ms, 5)) * time.Millisecond
			tm := time.AfterFunc(delay, fn)
			timersMu.Lock()
			timers = append(timers, tm)
			timersMu.Unlock()
			return func() { tm.Stop() }
		},
		NewID: func() string { return fmt.Sprintf("item_%d", idSeq.Add(1)) },
		SendBatch: func(items []OutboxItem, _, _ string) error {
			cur := activeSenders.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer activeSenders.Add(-1)

			time.Sleep(5 * time.Millisecond)
			recMu.Lock()
			for _, it := range items {
				deliveredCount[it.ID]++
			}
			recMu.Unlock()
			return nil
		},
		MergedText: func(items []OutboxItem) (string, string) {
			return "merged", fmt.Sprintf("%d items", len(items))
		},
		Log: &nopLog{},
	})
	defer func() {
		ob.Stop()
		timersMu.Lock()
		for _, tm := range timers {
			tm.Stop()
		}
		timersMu.Unlock()
	}()

	const total = 24
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ob.Push("t1", "T", "title", fmt.Sprintf("msg-%d", i))
			if i%3 == 0 {
				ob.Flush()
			}
		}(i)
	}
	wg.Wait()

	deadline := time.Now().Add(3 * time.Second)
	for len(ob.Pending()) > 0 {
		ob.Flush()
		if time.Now().After(deadline) {
			t.Fatalf("outbox still has %d pending items", len(ob.Pending()))
		}
		time.Sleep(10 * time.Millisecond)
	}

	if maxConcurrent.Load() > 1 {
		t.Fatalf("SendBatch ran concurrently: maxConcurrent=%d", maxConcurrent.Load())
	}
	recMu.Lock()
	defer recMu.Unlock()
	if len(deliveredCount) != total {
		t.Fatalf("delivered %d unique items, want %d", len(deliveredCount), total)
	}
	for id, cnt := range deliveredCount {
		if cnt != 1 {
			t.Fatalf("item %s delivered %d times, want 1", id, cnt)
		}
	}
}

func TestConcurrencyOutboxFlushPanicResetsFlushing(t *testing.T) {
	var shouldPanic atomic.Bool
	shouldPanic.Store(true)
	var sent atomic.Int32
	var idSeq atomic.Int64

	ob := NewOutbox(OutboxDeps{
		File:     filepath.Join(t.TempDir(), "outbox.json"),
		Now:      func() int64 { return 1_800_000_000_000 },
		SetTimer: func(func(), int64) func() { return func() {} },
		NewID:    func() string { return fmt.Sprintf("o_%d", idSeq.Add(1)) },
		SendBatch: func(items []OutboxItem, _, _ string) error {
			if shouldPanic.Load() {
				panic("send panic")
			}
			sent.Add(int32(len(items)))
			return nil
		},
		MergedText: func(items []OutboxItem) (string, string) { return "t", "m" },
		Log:        &nopLog{},
	})

	func() {
		defer func() { _ = recover() }()
		ob.Push("t1", "T", "title", "m1")
	}()

	shouldPanic.Store(false)
	ob.Flush()
	if sent.Load() != 1 || len(ob.Pending()) != 0 {
		t.Fatalf("outbox stuck after panic: sent=%d pending=%d", sent.Load(), len(ob.Pending()))
	}
}

type raceCliHarness struct {
	*fakeCli
	createEntered chan struct{}
	releaseCreate chan struct{}
	cancelCalls   chan string
}

func (h *raceCliHarness) CreateTab(o CliCreateTab) (string, error) {
	if h.createEntered != nil {
		h.createEntered <- struct{}{}
	}
	if h.releaseCreate != nil {
		<-h.releaseCreate
	}
	return h.fakeCli.CreateTab(o)
}

func (h *raceCliHarness) CancelTab(id string) {
	if h.cancelCalls != nil {
		h.cancelCalls <- id
	}
	h.fakeCli.CancelTab(id)
}

func TestConcurrencyCliExecutorStopAfterCreateTabCleansUpTabAndWorktree(t *testing.T) {
	cases := []struct {
		name            string
		stopDuringClaim bool
		stopDuringCar   bool
	}{
		{name: "stop_during_create_tab"},
		{name: "stop_during_carrier_before_runs_lock", stopDuringCar: true},
		{name: "stop_during_claim_before_runs_lock", stopDuringClaim: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &raceCliHarness{
				fakeCli:       newFakeCli(map[string]bool{"claude": true}),
				createEntered: make(chan struct{}, 1),
				releaseCreate: make(chan struct{}),
				cancelCalls:   make(chan string, 4),
			}
			claimEntered := make(chan struct{}, 1)
			releaseClaim := make(chan struct{})
			carrierEntered := make(chan struct{}, 1)
			releaseCarrier := make(chan struct{})
			releasedWT := make(chan CliIsolation, 2)

			var deps CliDeps
			deps.Harness = h
			deps.DirOk = func(string) bool { return true }
			deps.BuildPrompt = func(g, _, _, _ string) string { return g }
			deps.ParseReport = func(string) *CliReport { return nil }
			deps.GitChanged = func(string) []string { return nil }
			deps.PrepareIsolation = func(sourceCwd, key, _ string) (CliIsolation, error) {
				wt := filepath.Join(sourceCwd, ".wt-"+key)
				return CliIsolation{
					Kind:         "worktree",
					Cwd:          wt,
					SourceCwd:    sourceCwd,
					GitRoot:      sourceCwd,
					WorktreePath: wt,
				}, nil
			}
			deps.ReleaseIsolation = func(iso CliIsolation) {
				releasedWT <- iso
			}
			if tc.stopDuringClaim {
				deps.PrepareIsolation = func(sourceCwd, key, _ string) (CliIsolation, error) {
					return CliIsolation{
						Kind:      "in-place",
						Cwd:       sourceCwd,
						SourceCwd: sourceCwd,
						GitRoot:   sourceCwd,
					}, nil
				}
				deps.Claim = func(tabID, _, _, _, _ string) {
					claimEntered <- struct{}{}
					<-releaseClaim
				}
				deps.Unclaim = func(_ string, changed []string) ([]string, []string) {
					return changed, nil
				}
			}

			ex := NewCliExecutor(deps).(*cliExecutor)
			cwd := t.TempDir()
			cliName := "claude"
			task := Task{
				ID:       "task_cli_race",
				Title:    "cli race",
				Goal:     "do work",
				Executor: ExecutorSpec{Kind: "cli", Cli: &cliName, Cwd: &cwd},
				Grant:    Grant{Level: 3},
			}
			att := Attempt{ID: "att_1", Gen: 1, Cause: AttemptCause{Kind: "manual"}}
			rep := &spyReporter{}
			if tc.stopDuringCar {
				rep.onCarrier = func() {
					carrierEntered <- struct{}{}
					<-releaseCarrier
				}
			}

			ex.Start(AttemptContext{Task: task, Attempt: att, Report: rep})

			<-h.createEntered
			switch {
			case tc.stopDuringClaim:
				close(h.releaseCreate)
				<-claimEntered
				ex.Stop(task.ID, att.Gen, "cancel")
				close(releaseClaim)
			case tc.stopDuringCar:
				close(h.releaseCreate)
				<-carrierEntered
				ex.Stop(task.ID, att.Gen, "cancel")
				close(releaseCarrier)
			default:
				ex.Stop(task.ID, att.Gen, "cancel")
				close(h.releaseCreate)
			}

			select {
			case cancelledTab := <-h.cancelCalls:
				if cancelledTab != "tab_1" {
					t.Fatalf("cancelled wrong tab %q, want tab_1", cancelledTab)
				}
			case <-time.After(time.Second):
				t.Fatal("orphan tab was not cancelled")
			}

			if !tc.stopDuringClaim {
				select {
				case iso := <-releasedWT:
					if iso.WorktreePath == "" {
						t.Fatalf("expected worktree path to be released, got %+v", iso)
					}
				case <-time.After(time.Second):
					t.Fatal("worktree was not released after CreateTab + Stop")
				}
			}

			// 确保异步 goroutine 彻底退出且 SendTab 未被调用
			waitFor(t, func() bool {
				ex.mu.Lock()
				defer ex.mu.Unlock()
				return ex.preparing[task.ID] == nil && ex.runs[task.ID] == nil
			})
			h.fakeCli.mu.Lock()
			sendCount := len(h.fakeCli.sends)
			h.fakeCli.mu.Unlock()
			if sendCount != 0 {
				t.Fatalf("SendTab should not be called for cancelled tab, got %d", sendCount)
			}
		})
	}
}

type spyReporter struct {
	mu        sync.Mutex
	failed    []TaskError
	carrier   []Carrier
	onCarrier func()
}

func (s *spyReporter) Heartbeat()                      {}
func (s *spyReporter) Usage(UsageDelta)                {}
func (s *spyReporter) NeedsUser(EventWait)             {}
func (s *spyReporter) PermissionResolved(string, bool) {}
func (s *spyReporter) Completed(AttemptResult)         {}
func (s *spyReporter) TakenOver()                      {}
func (s *spyReporter) Failed(e TaskError) {
	s.mu.Lock()
	s.failed = append(s.failed, e)
	s.mu.Unlock()
}
func (s *spyReporter) Carrier(c Carrier) {
	s.mu.Lock()
	s.carrier = append(s.carrier, c)
	cb := s.onCarrier
	s.mu.Unlock()
	if cb != nil {
		cb()
	}
}
