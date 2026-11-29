package harness

import (
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 只模拟 RPC 读写和退出；不启动真实 CLI，也不依赖机器上的账号与沙箱配置。
type subagentReclaimChild struct {
	mu     sync.Mutex
	killed bool
	stdout []func(string)
	closes []func(*int, string)
	start  *util.Obj
}

func (c *subagentReclaimChild) PID() int       { return 0 }
func (c *subagentReclaimChild) ExitCode() *int { return nil }
func (c *subagentReclaimChild) Killed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.killed
}
func (c *subagentReclaimChild) Stdin() clisdk.StdinLike { return c }
func (c *subagentReclaimChild) OnStdout(fn func(string)) {
	c.mu.Lock()
	c.stdout = append(c.stdout, fn)
	c.mu.Unlock()
}
func (c *subagentReclaimChild) OnStderr(func(string)) {}
func (c *subagentReclaimChild) OnClose(fn func(*int, string)) {
	c.mu.Lock()
	c.closes = append(c.closes, fn)
	c.mu.Unlock()
}
func (c *subagentReclaimChild) OnError(func(error)) {}
func (c *subagentReclaimChild) Writable() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.killed
}
func (c *subagentReclaimChild) End() {}
func (c *subagentReclaimChild) Write(s string) bool {
	v, _ := util.ParseString(s)
	c.mu.Lock()
	c.start = util.AsObj(v)
	c.mu.Unlock()
	return true
}
func (c *subagentReclaimChild) Kill(string) bool {
	c.mu.Lock()
	c.killed = true
	closes := append([]func(*int, string){}, c.closes...)
	c.mu.Unlock()
	go func() {
		for _, fn := range closes {
			fn(nil, "")
		}
	}()
	return true
}
func (c *subagentReclaimChild) send(msg *util.Obj) {
	c.mu.Lock()
	fns := append([]func(string){}, c.stdout...)
	c.mu.Unlock()
	line := util.Stringify(msg) + "\n"
	for _, fn := range fns {
		fn(line)
	}
}
func (c *subagentReclaimChild) notify(method, threadID string) {
	c.send(util.NewObj("method", method, "params", util.NewObj("threadId", threadID,
		"turn", util.NewObj("id", "ct1", "status", "completed"))))
}

func TestCodexSubagentPreventsIdleReclaim(t *testing.T) {
	for _, memory := range []bool{false, true} {
		for _, state := range []string{"native", "fork", "original-with-idle-fork", "pending-start"} {
			t.Run(state+"/memory="+util.JSString(memory), func(t *testing.T) {
				o := titleTestOrch(t)
				defer o.Dispose()
				tab := o.CreateTab(util.NewObj("backend", "codex", "cliSessionId", "root-thread"))
				id := str(tab, "id")
				child := &subagentReclaimChild{}
				d := drivers.NewAppServerDriver(drivers.AppServerDriverOptions{Child: child})
				d.NoteChild("c1", "call1")
				target := "c1"
				if state == "fork" || state == "original-with-idle-fork" {
					d.SetFork("c1", "f1")
					if state == "fork" {
						target = "f1"
					}
				}
				var pending *util.Future[string]
				if state == "pending-start" {
					pending = d.SendToThread("c1", []any{}, nil, false)
				} else {
					child.notify("turn/started", target)
				}
				// 主轮次与标签都是空闲，子代理可以长时间没有任何通知。
				o.live.setCodex(id, &codexLiveSession{driver: d, lastActivityAt: nowMs() - 120_000, used: true})
				o.idleReclaimMs = 60_000
				sweep := func() []string {
					if memory {
						return o.ReclaimIdleNow()
					}
					return o.ReclaimIdle(nowMs())
				}
				if picked := sweep(); len(picked) != 0 || child.Killed() {
					t.Fatalf("active subagent reclaimed: picked=%v killed=%v", picked, child.Killed())
				}
				if pending != nil {
					child.mu.Lock()
					startID := child.start.Get("id")
					child.mu.Unlock()
					child.send(util.NewObj("id", startID, "result", util.NewObj("turn", util.NewObj("id", "ct1"))))
					if _, err := pending.Wait(); err != nil {
						t.Fatal(err)
					}
				}
				child.notify("turn/completed", target)
				if picked := sweep(); len(picked) != 1 || picked[0] != id || !child.Killed() {
					t.Fatalf("finished subagent must allow reclaim: picked=%v killed=%v", picked, child.Killed())
				}
			})
		}
	}
}
