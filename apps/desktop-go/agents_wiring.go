package main

import (
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/agents"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/codinghandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/island"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// agentsSvc：wireAgents 构造的 agent 监视（Agent 看板读它认出的外部会话）；
// onAgentsChanged：它推 agents.changed 时顺带调用（fleet_wiring.go 设置）。
var (
	agentsSvc         atomic.Pointer[agents.Service]
	onAgentsChangedMu sync.RWMutex
	onAgentsChanged   func()
)

func setOnAgentsChanged(fn func()) {
	onAgentsChangedMu.Lock()
	onAgentsChanged = fn
	onAgentsChangedMu.Unlock()
}

func fireOnAgentsChanged() {
	onAgentsChangedMu.RLock()
	fn := onAgentsChanged
	onAgentsChangedMu.RUnlock()
	if fn != nil {
		fn()
	}
}

type agentsEventQ struct {
	ch       chan func()
	done     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func newAgentsEventQ(buf int) *agentsEventQ {
	q := &agentsEventQ{
		ch:   make(chan func(), buf),
		done: make(chan struct{}),
	}
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		for {
			select {
			case <-q.done:
				return
			case fn := <-q.ch:
				if fn != nil {
					fn()
				}
			}
		}
	}()
	return q
}

func (q *agentsEventQ) post(fn func()) {
	if fn == nil {
		return
	}
	select {
	case <-q.done:
		return
	default:
	}
	select {
	case q.ch <- fn:
	case <-q.done:
	default:
	}
}

func (q *agentsEventQ) stop() {
	q.stopOnce.Do(func() {
		close(q.done)
		q.wg.Wait()
	})
}

// wireAgents：构造 AgentProgressService 并接到编排器（attachHarness）。
// usageOf / taskCost 来自 UsageService（usage_wiring.go）。
func wireAgents(router *contract.Router, userData string, d *desktop.Service) func() {
	o := harnessOrch
	s := agents.New(agents.Deps{
		Root: filepath.Join(userData, "agents"), Logger: deps.StdLogger{Prefix: "[agents]"},
		Events: deps.EventsFunc(func(ev string, p any) {
			router.Emit(ev, p)
			if ev == "agents.changed" {
				fireOnAgentsChanged()
			}
		}),
		Notify: func(n agents.Notice) {
			openSession := n.Session
			if openSession == "" {
				openSession = n.OpenSession
			}
			d.Notify(desktop.DesktopNotice{Kind: n.Kind, Title: n.Title, Text: n.Text, Body: n.Body, Status: n.Status,
				Endpoint: n.Endpoint, Session: n.Session, OpenID: island.NoticeOpenID(openSession), Passive: n.Passive, Bubble: n.Bubble})
		},
		IsQuiet:  func() bool { return d.NotifyPolicy != nil && d.NotifyPolicy.Quiet() },
		UsageOf:  agentsUsageOf,
		TaskCost: agentsTaskCost,
	})
	var q *agentsEventQ
	if o != nil {
		ev := o.Events()
		q = newAgentsEventQ(256)
		s.AttachHarness(agents.Harness{
			Tabs: func() []*util.Obj {
				out := []*util.Obj{}
				res := jsrt.Call(o.ListTabs)
				if res == nil {
					return out
				}
				arr, _ := res.Get("tabs").([]any)
				for _, x := range arr {
					if t, ok := x.(*util.Obj); ok {
						out = append(out, t)
					}
				}
				return out
			},
			OnTabs: func(fn func()) {
				jsrt.Run(func() {
					ev.On("tabs", func(any) { q.post(fn) })
				})
			},
			OnFinished: func(fn func(agents.EndpointFinished)) {
				jsrt.Run(func() {
					ev.On("tab-finished", func(v any) {
						e, ok := v.(harness.TabFinished)
						if !ok {
							return
						}
						f := agents.EndpointFinished{TabID: e.TabID, Title: e.Title, Backend: e.Backend, Ok: e.Ok, Text: e.Text, Background: e.Background}
						if e.Error != nil {
							f.Error = *e.Error
						}
						q.post(func() { fn(f) })
					})
				})
			},
			OnPermission: func(fn func(agents.EndpointPermissionNeeded)) {
				jsrt.Run(func() {
					ev.On("permission-needed", func(v any) {
						e := util.AsObj(v)
						str := func(k string) string { x, _ := e.Get(k).(string); return x }
						evPerm := agents.EndpointPermissionNeeded{
							TabID:      str("tabId"),
							Title:      str("title"),
							Backend:    str("backend"),
							Summary:    str("summary"),
							Background: e.Get("background") == true,
						}
						q.post(func() { fn(evPerm) })
					})
				})
			},
		})
	}
	agentsSvc.Store(s)
	if s.Settings().Enabled {
		s.Start()
	}
	codinghandlers.RegisterAgents(router, func() codinghandlers.Agents { return s })
	return func() {
		if q != nil {
			q.stop()
		}
		s.Stop()
		agentsSvc.CompareAndSwap(s, nil)
	}
}
