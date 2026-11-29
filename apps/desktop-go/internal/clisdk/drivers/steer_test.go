package drivers

// steer（一轮进行中插入用户消息）：stream-json / app-server / acp 三种驱动的 steer 用例。
// 用内存里的假子进程：stdin 收到的每一行在并发安全异步队列里交给 onLine，send() 往 stdout 推一行。

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type fakeStdin struct {
	c        *fakeChild
	writable bool
}

func (s *fakeStdin) Writable() bool {
	s.c.mu.Lock()
	w := s.writable
	s.c.mu.Unlock()
	return w
}

func (s *fakeStdin) End() {
	s.c.mu.Lock()
	s.writable = false
	s.c.mu.Unlock()
}

func (s *fakeStdin) Write(chunk string) bool {
	var msgs []*util.Obj
	s.c.mu.Lock()
	if !s.writable {
		s.c.mu.Unlock()
		return false
	}
	for _, raw := range strings.Split(chunk, "\n") {
		if raw == "" {
			continue
		}
		s.c.written = append(s.c.written, raw)
		msg := O()
		if v, err := util.ParseString(raw); err == nil {
			if o, ok := v.(*util.Obj); ok {
				msg = o
			}
		}
		msgs = append(msgs, msg)
	}
	s.c.mu.Unlock()

	for _, msg := range msgs {
		m := msg
		s.c.enqueue(func() {
			fn := s.c.getOnLine()
			if fn != nil {
				fn(m)
			}
		})
	}
	return true
}

type fakeChild struct {
	mu         sync.Mutex
	stdin      *fakeStdin
	written    []string
	onLine     func(msg *util.Obj)
	stdout     []func(string)
	closes     []func(*int, string)
	exit       *int
	killed     bool
	q          []func()
	draining   bool
	batchDepth int
	batchBuf   []string
}

func newFakeChild() *fakeChild {
	c := &fakeChild{}
	c.stdin = &fakeStdin{c: c, writable: true}
	return c
}

func (c *fakeChild) setOnLine(fn func(msg *util.Obj)) {
	c.mu.Lock()
	c.onLine = fn
	c.mu.Unlock()
}

func (c *fakeChild) getOnLine() func(msg *util.Obj) {
	c.mu.Lock()
	fn := c.onLine
	c.mu.Unlock()
	return fn
}

func (c *fakeChild) enqueue(fn func()) {
	c.mu.Lock()
	c.q = append(c.q, fn)
	if c.draining {
		c.mu.Unlock()
		return
	}
	c.draining = true
	c.mu.Unlock()

	go func() {
		for {
			c.mu.Lock()
			if len(c.q) == 0 {
				c.draining = false
				c.mu.Unlock()
				return
			}
			task := c.q[0]
			c.q = c.q[1:]
			c.batchDepth++
			c.mu.Unlock()

			task()

			c.mu.Lock()
			c.batchDepth--
			var flush string
			var subs []func(string)
			if c.batchDepth == 0 && len(c.batchBuf) > 0 {
				flush = strings.Join(c.batchBuf, "")
				c.batchBuf = nil
				subs = append([]func(string){}, c.stdout...)
			}
			c.mu.Unlock()
			if flush != "" {
				for _, fn := range subs {
					fn(flush)
				}
			}
		}
	}()
}

func (c *fakeChild) PID() int { return 4242 }
func (c *fakeChild) ExitCode() *int {
	c.mu.Lock()
	e := c.exit
	c.mu.Unlock()
	return e
}
func (c *fakeChild) Killed() bool {
	c.mu.Lock()
	k := c.killed
	c.mu.Unlock()
	return k
}
func (c *fakeChild) Stdin() clisdk.StdinLike { return c.stdin }
func (c *fakeChild) OnStdout(fn func(string)) {
	c.mu.Lock()
	c.stdout = append(c.stdout, fn)
	c.mu.Unlock()
}
func (c *fakeChild) OnStderr(func(string)) {}
func (c *fakeChild) OnClose(fn func(code *int, sig string)) {
	c.mu.Lock()
	c.closes = append(c.closes, fn)
	c.mu.Unlock()
}
func (c *fakeChild) OnError(func(error)) {}
func (c *fakeChild) Kill(string) bool {
	c.mu.Lock()
	c.killed = true
	c.mu.Unlock()
	c.enqueue(func() {
		c.mu.Lock()
		if c.exit != nil {
			c.mu.Unlock()
			return
		}
		z := 0
		c.exit = &z
		c.stdin.writable = false
		closes := append([]func(*int, string){}, c.closes...)
		c.mu.Unlock()
		for _, fn := range closes {
			fn(nil, "")
		}
	})
	return true
}

func (c *fakeChild) send(v any) {
	line := util.Stringify(v) + "\n"
	c.mu.Lock()
	if c.batchDepth > 0 {
		c.batchBuf = append(c.batchBuf, line)
		c.mu.Unlock()
		return
	}
	subs := append([]func(string){}, c.stdout...)
	c.mu.Unlock()
	for _, fn := range subs {
		fn(line)
	}
}

func (c *fakeChild) snapshotWritten() []string {
	c.mu.Lock()
	out := append([]string(nil), c.written...)
	c.mu.Unlock()
	return out
}

func (c *fakeChild) messages() []*util.Obj {
	written := c.snapshotWritten()
	out := []*util.Obj{}
	for _, raw := range written {
		v, _ := util.ParseString(raw)
		o, _ := v.(*util.Obj)
		if o == nil {
			o = O()
		}
		out = append(out, o)
	}
	return out
}

func (c *fakeChild) find(method string) *util.Obj {
	for _, m := range c.messages() {
		if m.Get("method") == method {
			return m
		}
	}
	return nil
}

func (c *fakeChild) answered(id float64) bool {
	for _, m := range c.messages() {
		if m.Get("id") == id && m.Get("method") == nil {
			return true
		}
	}
	return false
}

func TestStreamJsonDriverSteer(t *testing.T) {
	child := newFakeChild()
	parse := func(line string) []Ev {
		v, _ := util.ParseString(line)
		j, _ := v.(*util.Obj)
		if j != nil && j.Get("type") == "result" {
			return []Ev{O("type", "done", "text", "", "sessionId", j.Get("session_id"))}
		}
		return nil
	}
	d := NewStreamJsonDriver(StreamJsonDriverOptions{Child: child, ParseLine: parse, NewID: func() string { return "U1" }})
	if ok, _ := d.Steer("early").Wait(); ok {
		t.Fatal("steer without a turn should be false")
	}
	p := d.Send(TurnInput{Text: "hello"})
	if ok, _ := d.Steer("also run the tests").Wait(); !ok {
		t.Fatal("steer during a turn should be true")
	}
	msgs := child.messages()
	if len(msgs) < 2 || msgs[1].Get("type") != "user" ||
		util.Stringify(msgs[1].Get("message")) != `{"role":"user","content":"also run the tests"}` {
		t.Fatal(child.snapshotWritten())
	}
	child.send(O("type", "result", "session_id", "sess-1"))
	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.Steer("late").Wait(); ok {
		t.Fatal("steer after the turn should be false")
	}
}

func TestAppServerDriverSteer(t *testing.T) {
	child := newFakeChild()
	child.setOnLine(func(msg *util.Obj) {
		reply := func(result any) { child.send(O("jsonrpc", "2.0", "id", msg.Get("id"), "result", result)) }
		note := func(method string, params any) { child.send(O("jsonrpc", "2.0", "method", method, "params", params)) }
		switch msg.Get("method") {
		case "initialize":
			reply(O("userAgent", "codex/0.163.0"))
		case "thread/start":
			reply(O("thread", O("id", "th1")))
		case "turn/steer":
			reply(O("turnId", "tu1"))
		case "turn/interrupt":
			reply(O())
			note("turn/completed", O("threadId", "th1", "turn", O("id", "tu1", "status", "interrupted")))
		case "turn/start":
			// slowStart：应答晚到，steer 要先等 turn/start 的应答
			time.AfterFunc(20*time.Millisecond, func() { reply(O("turn", O("id", "tu1"))) })
		}
	})
	d := NewAppServerDriver(AppServerDriverOptions{Child: child})
	if _, err := d.Start(clisdk.StartOptions{Cwd: "/w"}).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EnsureThread("/w").Wait(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.Steer("early").Wait(); ok {
		t.Fatal("steer without a turn should be false")
	}
	p := d.Send(TurnInput{Text: "x"})
	if ok, _ := d.Steer("also check the docs").Wait(); !ok {
		t.Fatal("steer during a turn should be true")
	}
	m := child.find("turn/steer")
	if m == nil || util.Stringify(m.Get("params")) !=
		`{"threadId":"th1","expectedTurnId":"tu1","input":[{"type":"text","text":"also check the docs","text_elements":[]}]}` {
		t.Fatal(child.snapshotWritten())
	}
	if _, err := d.Interrupt().Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}
}

// acpAgent：最小的 ACP 代理（带权限请求）
func acpAgent(child *fakeChild) {
	child.setOnLine(func(msg *util.Obj) {
		reply := func(result any) { child.send(O("jsonrpc", "2.0", "id", msg.Get("id"), "result", result)) }
		switch msg.Get("method") {
		case "initialize":
			reply(O("protocolVersion", 1.0, "agentCapabilities", O("loadSession", true, "promptCapabilities", O("image", true))))
		case "session/new":
			reply(O("sessionId", "s1", "modes", O("currentModeId", "default")))
		case "_x.ai/interject":
			reply(O("status", "queued"))
		case "session/prompt":
			child.send(O("jsonrpc", "2.0", "id", 500.0, "method", "session/request_permission", "params", O(
				"sessionId", "s1",
				"toolCall", O("toolCallId", "t1", "title", "Edit", "locations", []any{O("path", "/a.ts")}),
				"options", []any{
					O("optionId", "yes", "kind", "allow_once", "name", "Allow"),
					O("optionId", "no", "kind", "reject_once", "name", "Reject"),
				},
			)))
			// 应答之后才结束这一轮
			var wait func()
			wait = func() {
				if !child.answered(500) {
					time.AfterFunc(time.Millisecond, wait)
					return
				}
				reply(O("stopReason", "end_turn"))
			}
			time.AfterFunc(time.Millisecond, wait)
		}
	})
}

func steerOnPermission(d *AcpDriver, text string, mu *sync.Mutex, results *[]bool) {
	d.On(func(e SessionEvent) {
		if e == nil || e.Get("kind") != "permission" {
			return
		}
		id, _ := e.Get("id").(string)
		p := d.Steer(text)
		go func() {
			ok, _ := p.Wait()
			mu.Lock()
			*results = append(*results, ok)
			mu.Unlock()
			d.RespondPermission(id, O("decision", "allow"))
		}()
	})
}

func TestAcpDriverSteer(t *testing.T) {
	child := newFakeChild()
	acpAgent(child)
	d := NewAcpDriver(AcpDriverOptions{Child: child, SteerMethod: "_x.ai/interject"})
	if _, err := d.Start(clisdk.StartOptions{Cwd: "/w"}).Wait(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.Steer("early").Wait(); ok {
		t.Fatal("steer without a turn should be false")
	}
	var mu sync.Mutex
	var results []bool
	steerOnPermission(d, "use the new API", &mu, &results)
	if _, err := d.Send(TurnInput{Text: "go"}).Wait(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotResults := append([]bool(nil), results...)
	mu.Unlock()
	if len(gotResults) != 1 || !gotResults[0] {
		t.Fatal(gotResults)
	}
	m := child.find("_x.ai/interject")
	if m == nil || util.Stringify(m.Get("params")) != `{"sessionId":"s1","text":"use the new API"}` {
		t.Fatal(child.snapshotWritten())
	}

	// 没配扩展方法 = 不支持
	plain := newFakeChild()
	acpAgent(plain)
	g := NewAcpDriver(AcpDriverOptions{Child: plain})
	if _, err := g.Start(clisdk.StartOptions{Cwd: "/w"}).Wait(); err != nil {
		t.Fatal(err)
	}
	var seenMu sync.Mutex
	var seen []bool
	steerOnPermission(g, "x", &seenMu, &seen)
	if _, err := g.Send(TurnInput{Text: "go"}).Wait(); err != nil {
		t.Fatal(err)
	}
	seenMu.Lock()
	gotSeen := append([]bool(nil), seen...)
	seenMu.Unlock()
	if len(gotSeen) != 1 || gotSeen[0] {
		t.Fatal(gotSeen)
	}
}
