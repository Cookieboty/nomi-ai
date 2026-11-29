package agents

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 验证所有外部回调均不在持有 s.mu 时触发：回调内重入 State / ProcCwds / ProcSessions / Settings 不会死锁。
func TestExternalCallbacksDoNotHoldServiceLock(t *testing.T) {
	var svc atomic.Pointer[Service]
	reenter := func() {
		if s := svc.Load(); s != nil {
			_ = s.Settings()
			_ = s.ProcCwds()
			_ = s.ProcSessions()
		}
	}

	var onTabsFn func()
	var onFinishedFn func(EndpointFinished)
	var onPermFn func(EndpointPermissionNeeded)

	s := New(Deps{
		Root:   t.TempDir(),
		Home:   t.TempDir(),
		PollMs: 15,
		Now:    func() float64 { return float64(time.Now().UnixMilli()) },
		Events: deps.EventsFunc(func(ev string, _ any) {
			reenter()
			if ev == "agents.changed" {
				if cur := svc.Load(); cur != nil {
					_ = cur.State()
				}
			}
		}),
		Notify: func(Notice) {
			reenter()
			if cur := svc.Load(); cur != nil {
				_ = cur.State()
			}
		},
		Processes: func() []AgentProc {
			reenter()
			return []AgentProc{{Pid: 101, Kind: "claude", Cwd: t.TempDir()}}
		},
		LockedInodes: func() map[float64]bool {
			reenter()
			return map[float64]bool{}
		},
		UsageOf: func(source, session string) *util.Obj {
			reenter()
			return util.NewObj("total", 1)
		},
		TaskCost: func(q CostQuery) string {
			reenter()
			return "$0.01"
		},
	})
	svc.Store(s)

	s.AttachHarness(Harness{
		Tabs: func() []*util.Obj {
			reenter()
			return []*util.Obj{util.NewObj("id", "tab-1", "backend", "claude", "cliSessionId", "s1", "status", "running")}
		},
		OnTabs:       func(fn func()) { onTabsFn = fn },
		OnFinished:   func(fn func(EndpointFinished)) { onFinishedFn = fn },
		OnPermission: func(fn func(EndpointPermissionNeeded)) { onPermFn = fn },
	})

	if _, err := s.SetSettings(util.NewObj("summaryEnabled", true)); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	onTabsFn()
	onPermFn(EndpointPermissionNeeded{TabID: "tab-1", Title: "t", Backend: "claude", Summary: "ls", Background: true})
	onFinishedFn(EndpointFinished{TabID: "tab-1", Title: "t", Backend: "claude", Ok: true, Text: "ok", Background: true})

	if _, err := s.ScanNow(); err != nil {
		t.Fatalf("ScanNow: %v", err)
	}
	s.Stop()
}

// 验证高并发调用 Start / Stop / Tick / ScanNow / State / SetSettings / 回调在 -race 下无数据竞争与死锁。
func TestServiceConcurrentOperationsRaceFree(t *testing.T) {
	var notifyCount atomic.Int64
	s := New(Deps{
		Root:   t.TempDir(),
		Home:   t.TempDir(),
		PollMs: 10,
		Events: deps.EventsFunc(func(string, any) {}),
		Notify: func(Notice) { notifyCount.Add(1) },
		Processes: func() []AgentProc {
			return nil
		},
		UsageOf: func(string, string) *util.Obj {
			return nil
		},
		TaskCost: func(q CostQuery) string {
			return "$0.02"
		},
	})

	var onTabs func()
	var onFin func(EndpointFinished)
	var onPerm func(EndpointPermissionNeeded)
	s.AttachHarness(Harness{
		Tabs: func() []*util.Obj {
			return []*util.Obj{util.NewObj("id", "t1", "backend", "codex", "cliSessionId", "cs1", "status", "running")}
		},
		OnTabs:       func(fn func()) { onTabs = fn },
		OnFinished:   func(fn func(EndpointFinished)) { onFin = fn },
		OnPermission: func(fn func(EndpointPermissionNeeded)) { onPerm = fn },
	})

	s.Start()

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				switch (id + i) % 7 {
				case 0:
					_ = s.Tick(i%2 == 0)
				case 1:
					_, _ = s.ScanNow()
				case 2:
					_ = s.State()
				case 3:
					_ = s.ProcCwds()
					_ = s.ProcSessions()
				case 4:
					_, _ = s.SetSettings(util.NewObj("enabled", i%3 != 0, "summaryEnabled", i%2 == 0))
				case 5:
					onTabs()
					onPerm(EndpointPermissionNeeded{TabID: "t1", Title: "x", Backend: "codex", Summary: "s", Background: true})
				case 6:
					onFin(EndpointFinished{TabID: "t1", Title: "x", Backend: "codex", Ok: true, Text: "done", Background: true})
				}
			}
		}(g)
	}
	wg.Wait()
	s.Stop()
}
