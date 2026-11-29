// Package drivers：共享会话驱动（acp / stream-json / app-server / exec）。
package drivers

import (
	"errors"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type (
	Ev           = clisdk.Ev
	SessionEvent = clisdk.SessionEvent
	TurnInput    = clisdk.TurnInput
	TurnResult   = clisdk.TurnResult
	StartResult  = clisdk.StartResult
)

var O = clisdk.O

// NewID 默认 id 生成（randomUUID）；测试可替换。
var NewID = func() string { return clisdk.RandomUUID() }

func pick(f func() string) func() string {
	if f != nil {
		return f
	}
	return NewID
}

func strOr(p *string, d string) string {
	if p != nil {
		return *p
	}
	return d
}

func sp(s string) *string { return &s }

// ExecDriverOptions：exec 驱动选项。
type ExecDriverOptions struct {
	Spawn          clisdk.SpawnFn
	Command        string
	Cwd            string
	Args           func(input TurnInput, sessionID *string) []string
	Parser         func() func(line string) []Ev
	Stdin          func(input TurnInput) *string
	ResumeID       *string
	Kill           clisdk.KillFn
	NewID          func() string
	ExitMessage    func(code *int) string
	Completes      func(ev Ev) bool
	SilentExit     func() *string
	KeepStdin      bool
	StopRequested  func() bool
	AbortedMessage *string
	OnStderr       func(chunk string)
}

// ExecDriver：每轮起一个子进程的会话驱动。
type ExecDriver struct {
	o        ExecDriverOptions
	hub      *clisdk.EventHub
	mu       sync.Mutex
	child    clisdk.ChildLike
	starting bool
	sid      *string
	ended    bool
	stopped  bool
}

func NewExecDriver(o ExecDriverOptions) *ExecDriver {
	return &ExecDriver{o: o, hub: clisdk.NewEventHub(), sid: o.ResumeID}
}

func (d *ExecDriver) Events() *clisdk.Iter            { return d.hub.Iterate() }
func (d *ExecDriver) On(fn func(SessionEvent)) func() { return d.hub.On(fn) }
func (d *ExecDriver) SessionID() *string {
	d.mu.Lock()
	sid := d.sid
	d.mu.Unlock()
	return sid
}
func (d *ExecDriver) Closed() bool {
	d.mu.Lock()
	ended := d.ended
	d.mu.Unlock()
	return ended
}
func (d *ExecDriver) InTurn() bool {
	d.mu.Lock()
	in := d.child != nil || d.starting
	d.mu.Unlock()
	return in
}
func (d *ExecDriver) RespondPermission(string, *util.Obj) bool { return false }

func (d *ExecDriver) Start(clisdk.StartOptions) *util.Future[StartResult] {
	d.mu.Lock()
	sid := d.sid
	d.mu.Unlock()
	return util.ResolvedFuture(O("sessionId", nullable(sid), "capabilities", O("loadSession", true)))
}

func nullable(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func (d *ExecDriver) Send(input TurnInput) *util.Future[TurnResult] {
	d.mu.Lock()
	if d.ended {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("driver closed"))
	}
	if d.child != nil || d.starting {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("previous turn still running"))
	}
	d.starting = true
	d.stopped = false
	sidSnapshot := d.sid
	d.mu.Unlock()

	turnID := pick(d.o.NewID)()
	parse := d.o.Parser()
	args := d.o.Args(input, sidSnapshot)
	child := d.o.Spawn(d.o.Command, args, d.o.Cwd)

	d.mu.Lock()
	d.starting = false
	if d.ended {
		d.mu.Unlock()
		clisdk.EndChild(child, d.o.Kill)
		return util.RejectedFuture[TurnResult](errors.New("driver closed"))
	}
	d.child = child
	stoppedEarly := d.stopped
	d.mu.Unlock()

	if stoppedEarly {
		func() {
			defer func() { _ = recover() }()
			if !child.Killed() && child.ExitCode() == nil {
				if d.o.Kill != nil {
					d.o.Kill(child)
				} else {
					child.Kill("")
				}
			}
		}()
	}

	offAbort := input.Signal.OnAbort(func() { d.Interrupt() })
	p := util.NewFuture[TurnResult]()
	lines := &clisdk.LineSplitter{}

	var turnMu sync.Mutex
	text := ""
	var lastError *string
	var usage any
	settled, completed := false, false
	count := 0
	strict := d.o.Completes != nil

	handle := func(line string, tail bool) {
		if clisdk.JSTrim(line) == "" {
			return
		}
		// 锁外调用 parse：若抛出 util.JSError，中断当前 chunk 余下行并向上由 util.Dispatch 上报。
		for _, ev := range parse(line) {
			var newSID *string
			keepEnd := false
			var permEv SessionEvent

			turnMu.Lock()
			count++
			text = clisdk.AppendText(text, ev)
			if ev.Get("type") == "error" {
				if m, ok := ev.Get("message").(string); ok {
					lastError = &m
				} else {
					lastError = nil
				}
			}
			if d.o.Completes != nil && d.o.Completes(ev) {
				completed = true
			}
			if ev.Get("type") == "done" {
				if s := util.Str(ev.Get("sessionId")); s != "" {
					sc := s
					newSID = &sc
				}
				if util.Truthy(ev.Get("usage")) {
					usage = ev.Get("usage")
				}
				if text == "" && util.Truthy(ev.Get("text")) {
					text = util.Str(ev.Get("text"))
				}
				if d.o.KeepStdin {
					keepEnd = true
				}
			}
			turnMu.Unlock()

			if newSID != nil {
				d.mu.Lock()
				d.sid = newSID
				d.mu.Unlock()
			}
			if keepEnd {
				func() { defer func() { _ = recover() }(); child.Stdin().End() }()
			}
			if ev.Get("type") == "permission" {
				permEv = clisdk.WithOpt(O("kind", "permission"), "id", ev.Get("id"), "request", clisdk.WithOpt(O(), "summary", ev.Get("summary")), "turnId", turnID)
				d.hub.Emit(permEv)
			}
			e := O("kind", "harness", "event", ev, "turnId", turnID)
			if tail {
				e.Set("tail", true)
			}
			d.hub.Emit(e)
		}
	}
	child.OnStdout(func(c string) {
		for _, line := range lines.Push(c) {
			handle(line, false)
		}
	})
	child.OnStderr(func(c string) {
		if d.o.OnStderr != nil {
			d.o.OnStderr(c)
		}
	})
	finish := func(code *int, err error, signal string) {
		turnMu.Lock()
		if settled {
			turnMu.Unlock()
			return
		}
		settled = true
		turnMu.Unlock()

		offAbort()
		d.mu.Lock()
		if d.child == child {
			d.child = nil
		}
		d.mu.Unlock()

		rest := lines.Take()
		if clisdk.JSTrim(rest) != "" {
			handle(rest, true) // 抛出（JSThrow/util.JSError）时沿 close 监听者向上（util.Dispatch），本轮不 settle
		}
		if err != nil {
			p.Reject(err)
			return
		}

		d.mu.Lock()
		stopped := d.stopped
		sid := d.sid
		d.mu.Unlock()

		turnMu.Lock()
		finalText := text
		finalLastError := lastError
		finalUsage := usage
		finalCompleted := completed
		finalCount := count
		turnMu.Unlock()

		withUsage := func(r *util.Obj) *util.Obj {
			if finalUsage != nil {
				r.Set("usage", finalUsage)
			}
			return r
		}

		aborted := errors.New(strOr(d.o.AbortedMessage, "aborted"))
		codeNZ := code != nil && *code != 0
		exitMsg := func() string {
			if finalLastError != nil {
				return *finalLastError
			}
			if d.o.ExitMessage != nil {
				return d.o.ExitMessage(code) // exitMessage 返回 string（非 undefined）
			}
			return "exit code " + util.FormatNumber(float64(*code))
		}
		if strict {
			if !finalCompleted && (stopped || (d.o.StopRequested != nil && d.o.StopRequested()) || signal != "") {
				p.Reject(aborted)
				return
			}
			var silent *string
			if finalCount == 0 && !codeNZ && d.o.SilentExit != nil {
				silent = d.o.SilentExit()
			}
			if silent != nil && *silent != "" {
				p.Reject(errors.New(*silent))
				return
			}
			if codeNZ && !finalCompleted {
				p.Reject(errors.New(exitMsg()))
				return
			}
			if finalLastError != nil && clisdk.JSTrim(finalText) == "" {
				p.Reject(errors.New(*finalLastError))
				return
			}
			p.Resolve(withUsage(O("turnId", turnID, "stopReason", "end_turn", "text", finalText, "sessionId", nullable(sid))))
			return
		}
		if stopped && finalText == "" {
			p.Reject(aborted)
			return
		}
		if codeNZ && finalText == "" {
			p.Reject(errors.New(exitMsg()))
			return
		}
		stop := "end_turn"
		if stopped {
			stop = "cancelled"
		} else if codeNZ {
			stop = "exited"
		}
		r := withUsage(O("turnId", turnID, "stopReason", stop, "text", finalText, "sessionId", nullable(sid)))
		if finalLastError != nil && finalText == "" {
			r.Set("error", *finalLastError)
		}
		p.Resolve(r)
	}
	child.OnError(func(e error) { finish(nil, e, "") })
	child.OnClose(func(code *int, signal string) { finish(code, nil, signal) })
	func() {
		defer func() { _ = recover() }()
		if d.o.Stdin != nil {
			if data := d.o.Stdin(input); data != nil && *data != "" {
				child.Stdin().Write(*data)
			}
		}
		if !d.o.KeepStdin {
			child.Stdin().End()
		}
	}()
	return p
}

func (d *ExecDriver) Interrupt() *util.Future[struct{}] {
	d.mu.Lock()
	child := d.child
	if child == nil {
		if d.starting {
			d.stopped = true
		}
		d.mu.Unlock()
		return util.ResolvedFuture(struct{}{})
	}
	d.stopped = true
	d.mu.Unlock()

	func() {
		defer func() { _ = recover() }()
		if !child.Killed() && child.ExitCode() == nil {
			if d.o.Kill != nil {
				d.o.Kill(child)
			} else {
				child.Kill("")
			}
		}
	}()
	return util.ResolvedFuture(struct{}{})
}

func (d *ExecDriver) Close() *util.Future[struct{}] {
	d.Interrupt()
	d.mu.Lock()
	d.ended = true
	d.mu.Unlock()
	d.hub.End()
	return util.ResolvedFuture(struct{}{})
}
