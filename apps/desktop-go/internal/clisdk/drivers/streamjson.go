package drivers

import (
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

const ControlTimeoutMs = 10_000

// StreamJsonMessages：可选的提示文案（nil 字段 = undefined）。
type StreamJsonMessages struct{ Timeout, NotWritable, Exited, Rejected *string }

// StreamJsonDriverOptions：stream-json 驱动选项。
type StreamJsonDriverOptions struct {
	Child     clisdk.ChildLike
	ParseLine func(line string) []Ev
	OnLine    func(line string, final bool) bool
	// OnControlResponse also observes successful fire-and-forget responses (initialize metadata).
	OnControlResponse func(response *util.Obj)
	Messages          StreamJsonMessages
	ControlTimeoutMs  int // 0 = undefined
	DenyMessage       *string
	ResumeID          *string
	Kill              clisdk.KillFn
	NewID             func() string
}

type controlWaiter struct {
	p        *util.Future[*util.Obj]
	timer    *time.Timer
	timerGen uint64
}

type streamTurn struct {
	id        string
	text      string
	sessionID *string
	lastError *string
	settled   bool
	p         *util.Future[TurnResult]
}

// StreamJsonDriver：stream-json 会话驱动（并发安全，无全局锁）。
type StreamJsonDriver struct {
	o        StreamJsonDriverOptions
	hub      *clisdk.EventHub
	mu       sync.Mutex
	controls map[string]*controlWaiter
	asks     map[string]bool
	lines    clisdk.LineSplitter
	turn     *streamTurn
	sid      *string
	exited   bool
	exitErr  error
}

func NewStreamJsonDriver(o StreamJsonDriverOptions) *StreamJsonDriver {
	d := &StreamJsonDriver{o: o, hub: clisdk.NewEventHub(), controls: map[string]*controlWaiter{}, asks: map[string]bool{}, sid: o.ResumeID}
	o.Child.OnStdout(func(chunk string) {
		for _, line := range d.lines.Push(chunk) {
			d.onLine(line, false)
		}
	})
	o.Child.OnError(func(e error) { d.onExit(nil, e) })
	o.Child.OnClose(func(code *int, _ string) {
		if rest := d.lines.Take(); clisdk.JSTrim(rest) != "" {
			d.onLine(rest, true)
		}
		d.onExit(code, nil)
	})
	return d
}

func (d *StreamJsonDriver) Events() *clisdk.Iter            { return d.hub.Iterate() }
func (d *StreamJsonDriver) On(fn func(SessionEvent)) func() { return d.hub.On(fn) }
func (d *StreamJsonDriver) SessionID() *string {
	d.mu.Lock()
	sid := d.sid
	d.mu.Unlock()
	return sid
}
func (d *StreamJsonDriver) Closed() bool {
	d.mu.Lock()
	exited := d.exited
	d.mu.Unlock()
	return exited
}
func (d *StreamJsonDriver) InTurn() bool {
	d.mu.Lock()
	in := d.turn != nil
	d.mu.Unlock()
	return in
}

func (d *StreamJsonDriver) id() string { return pick(d.o.NewID)() }

func (d *StreamJsonDriver) onExit(code *int, err error) {
	d.mu.Lock()
	if d.exited {
		d.mu.Unlock()
		return
	}
	d.exited = true
	if err != nil {
		d.exitErr = err
	} else {
		d.exitErr = errors.New(strOr(d.o.Messages.Exited, "process exited"))
	}
	waiters := d.takeControlsLocked()
	d.asks = map[string]bool{}
	turn := d.turn
	d.turn = nil
	var turnText string
	var turnLastError *string
	var turnID string
	var turnSID *string
	shouldSettleTurn := false
	if turn != nil && !turn.settled {
		turn.settled = true
		shouldSettleTurn = true
		turnText = turn.text
		turnLastError = turn.lastError
		turnID = turn.id
		turnSID = turn.sessionID
		if turnSID == nil {
			turnSID = d.sid
		}
	}
	d.mu.Unlock()

	if err != nil {
		rejectControlWaiters(waiters, err)
	} else {
		rejectControlWaiters(waiters, errors.New(strOr(d.o.Messages.Exited, "process exited")))
	}
	if shouldSettleTurn {
		codeNZ := code != nil && *code != 0
		if err != nil {
			turn.p.Reject(err)
		} else if codeNZ && turnText == "" {
			turn.p.Reject(errors.New(strOr(turnLastError, "exit code "+util.FormatNumber(float64(*code)))))
		} else {
			stop := "end_turn"
			if codeNZ {
				stop = "exited"
			}
			turn.p.Resolve(O("turnId", turnID, "stopReason", stop, "text", turnText, "sessionId", nullable(turnSID)))
		}
	}
	var c any
	if code != nil {
		c = float64(*code)
	}
	d.hub.Emit(O("kind", "health", "state", "exited", "code", c))
	d.hub.End()
}

func (d *StreamJsonDriver) onLine(line string, final bool) {
	if clisdk.JSTrim(line) == "" {
		return
	}
	if strings.Contains(line, `"control_response"`) && d.onControlResponse(line) {
		return
	}
	if d.o.OnLine != nil && d.o.OnLine(line, final) {
		return
	}
	for _, ev := range d.o.ParseLine(line) {
		var permEv SessionEvent
		var harnessEv SessionEvent
		var resolveFn func()

		d.mu.Lock()
		turn := d.turn
		if ev.Get("type") == "permission" {
			id := util.Str(ev.Get("id"))
			d.asks[id] = true
			req := clisdk.WithOpt(O(), "summary", ev.Get("summary"))
			if util.Truthy(ev.Get("toolUseId")) {
				req.Set("toolUseId", ev.Get("toolUseId"))
			}
			e := clisdk.WithOpt(O("kind", "permission"), "id", ev.Get("id"))
			e.Set("request", req)
			if turn != nil {
				e.Set("turnId", turn.id)
			}
			permEv = e
		}
		if turn != nil {
			turn.text = clisdk.AppendText(turn.text, ev)
			if ev.Get("type") == "error" {
				if m, ok := ev.Get("message").(string); ok {
					turn.lastError = &m
				} else {
					turn.lastError = nil
				}
			}
		}
		he := O("kind", "harness", "event", ev)
		if turn != nil {
			he.Set("turnId", turn.id)
		}
		harnessEv = he
		if ev.Get("type") == "done" {
			if s, ok := ev.Get("sessionId").(string); ok && s != "" {
				sc := s
				d.sid = &sc
			}
			if turn != nil && !turn.settled {
				turn.settled = true
				d.turn = nil
				r := O("turnId", turn.id, "stopReason", "end_turn")
				if turn.text != "" {
					r.Set("text", turn.text)
				} else if ev.Has("text") {
					r.Set("text", ev.Get("text"))
				}
				if ev.Has("sessionId") && ev.Get("sessionId") != nil {
					r.Set("sessionId", ev.Get("sessionId"))
				} else {
					r.Set("sessionId", nullable(d.sid))
				}
				if util.Truthy(ev.Get("usage")) {
					r.Set("usage", ev.Get("usage"))
				}
				resolvedTurn := turn
				resolveFn = func() { resolvedTurn.p.Resolve(r) }
			}
		}
		d.mu.Unlock()

		if permEv != nil {
			d.hub.Emit(permEv)
		}
		d.hub.Emit(harnessEv)
		if resolveFn != nil {
			resolveFn()
		}
	}
}

func (d *StreamJsonDriver) onControlResponse(line string) bool {
	v, err := util.ParseString(line)
	if err != nil {
		return false
	}
	j, _ := v.(*util.Obj)
	if j == nil || j.Get("type") != "control_response" {
		// JSON.parse 得到非对象：j.type 为 undefined → false
		return false
	}
	r, _ := j.Get("response").(*util.Obj)
	if r == nil {
		r = O()
	}
	requestID, _ := r.Get("request_id").(string)
	if r.Get("subtype") == "success" && d.o.OnControlResponse != nil {
		if response, ok := r.Get("response").(*util.Obj); ok {
			d.o.OnControlResponse(response)
		}
	}
	d.mu.Lock()
	w := d.controls[requestID]
	if w != nil {
		delete(d.controls, requestID)
		w.timerGen++
		if w.timer != nil {
			w.timer.Stop()
			w.timer = nil
		}
	}
	d.mu.Unlock()
	if w == nil {
		return true
	}
	if r.Get("subtype") == "success" {
		resp, _ := r.Get("response").(*util.Obj)
		if resp == nil {
			resp = O()
		}
		w.p.Resolve(resp)
	} else if s, ok := r.Get("error").(string); ok && s != "" {
		w.p.Reject(errors.New(s))
	} else {
		w.p.Reject(errors.New(strOr(d.o.Messages.Rejected, "request rejected")))
	}
	return true
}

func (d *StreamJsonDriver) write(obj any) (ok bool) {
	d.mu.Lock()
	exited := d.exited
	d.mu.Unlock()
	if exited || !d.o.Child.Stdin().Writable() {
		return false
	}
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	d.o.Child.Stdin().Write(util.Stringify(obj) + "\n")
	return true
}

// Control：发 control_request，等对应的应答。
func (d *StreamJsonDriver) Control(request *util.Obj) *util.Future[*util.Obj] {
	requestID := d.id()
	p := util.NewFuture[*util.Obj]()
	w := &controlWaiter{p: p}

	d.mu.Lock()
	d.controls[requestID] = w
	d.mu.Unlock()

	if !d.write(O("type", "control_request", "request_id", requestID, "request", request)) {
		d.mu.Lock()
		if d.controls[requestID] == w {
			delete(d.controls, requestID)
		}
		exitErr := d.exitErr
		d.mu.Unlock()
		if exitErr != nil {
			p.Reject(exitErr)
		} else {
			p.Reject(errors.New(strOr(d.o.Messages.NotWritable, "stdin not writable")))
		}
		return p
	}

	ms := d.o.ControlTimeoutMs
	if ms == 0 {
		ms = ControlTimeoutMs
	}
	d.mu.Lock()
	if d.controls[requestID] == w && !d.exited {
		w.timerGen++
		gen := w.timerGen
		w.timer = time.AfterFunc(time.Duration(ms)*time.Millisecond, func() {
			d.mu.Lock()
			if d.controls[requestID] != w || w.timerGen != gen {
				d.mu.Unlock()
				return
			}
			delete(d.controls, requestID)
			w.timer = nil
			d.mu.Unlock()
			p.Reject(errors.New(strOr(d.o.Messages.Timeout, "control request timed out")))
		})
	}
	d.mu.Unlock()
	return p
}

func (d *StreamJsonDriver) NotifyControl(request *util.Obj) bool {
	return d.write(O("type", "control_request", "request_id", d.id(), "request", request))
}

func (d *StreamJsonDriver) takeControlsLocked() []*controlWaiter {
	if len(d.controls) == 0 {
		return nil
	}
	out := make([]*controlWaiter, 0, len(d.controls))
	for _, w := range d.controls {
		w.timerGen++
		if w.timer != nil {
			w.timer.Stop()
			w.timer = nil
		}
		out = append(out, w)
	}
	d.controls = map[string]*controlWaiter{}
	return out
}

func rejectControlWaiters(waiters []*controlWaiter, e error) {
	for _, w := range waiters {
		w.p.Reject(e)
	}
}

func (d *StreamJsonDriver) failControls(e error) {
	d.mu.Lock()
	waiters := d.takeControlsLocked()
	d.mu.Unlock()
	rejectControlWaiters(waiters, e)
}

func (d *StreamJsonDriver) Start(clisdk.StartOptions) *util.Future[StartResult] {
	d.mu.Lock()
	sid := d.sid
	d.mu.Unlock()
	return util.ResolvedFuture(O("sessionId", nullable(sid), "capabilities", O("images", true)))
}

// WriteUser：写一条用户消息（uuid 为空串 = 默认）。
func (d *StreamJsonDriver) WriteUser(content any, uuid string) bool {
	if uuid == "" {
		uuid = d.id()
	}
	return d.write(O("type", "user", "uuid", uuid, "message", O("role", "user", "content", content)))
}

func (d *StreamJsonDriver) Send(input TurnInput) *util.Future[TurnResult] {
	p := util.NewFuture[TurnResult]()
	d.mu.Lock()
	if d.turn != nil {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("previous turn still running"))
	}
	turn := &streamTurn{id: d.id(), sessionID: d.sid, p: p}
	d.turn = turn
	d.mu.Unlock()

	var content any = input.Text
	if input.Blocks != nil {
		content = input.Blocks
	}
	if !d.WriteUser(content, turn.id) {
		d.mu.Lock()
		if d.turn == turn {
			d.turn = nil
			turn.settled = true
		}
		exitErr := d.exitErr
		d.mu.Unlock()
		if exitErr != nil {
			p.Reject(exitErr)
		} else {
			p.Reject(errors.New("stdin not writable"))
		}
	}
	return p
}

func (d *StreamJsonDriver) Interrupt() *util.Future[struct{}] {
	c := d.Control(O("subtype", "interrupt"))
	return util.AsyncFuture(func() (struct{}, error) { _, err := c.Wait(); return struct{}{}, err })
}

// Steer：一轮进行中再写一条用户消息，Claude Code 把它放进自己的队列，
// 在下一个工具结果处并进这一轮（实测 2.1.318 只出一个 result）。
func (d *StreamJsonDriver) Steer(text string) *util.Future[bool] {
	d.mu.Lock()
	inTurn := d.turn != nil && !d.turn.settled
	d.mu.Unlock()
	if !inTurn {
		return util.ResolvedFuture(false)
	}
	return util.ResolvedFuture(d.WriteUser(text, ""))
}

func (d *StreamJsonDriver) SetPermissionMode(mode string) *util.Future[string] {
	c := d.Control(O("subtype", "set_permission_mode", "mode", mode))
	return util.AsyncFuture(func() (string, error) { _, err := c.Wait(); return "applied", err })
}

func (d *StreamJsonDriver) SetModel(model *string, _ *string) *util.Future[string] {
	c := d.Control(O("subtype", "set_model", "model", strOr(model, "default")))
	return util.AsyncFuture(func() (string, error) { _, err := c.Wait(); return "applied", err })
}

var rejectOrDeny = regexp.MustCompile(`^reject|^deny`)

// RespondPermission：回复权限请求（answer：{optionId} / {decision, updatedInput?}）。
func (d *StreamJsonDriver) RespondPermission(id string, answer *util.Obj) bool {
	d.mu.Lock()
	asked := d.asks[id]
	delete(d.asks, id)
	d.mu.Unlock()
	if !asked && !d.o.Child.Stdin().Writable() {
		return false
	}
	var allow bool
	if answer.Has("optionId") {
		allow = !rejectOrDeny.MatchString(util.JSString(answer.Get("optionId")))
	} else {
		allow = answer.Get("decision") == "allow"
	}
	var response *util.Obj
	if allow {
		response = O("behavior", "allow")
		if answer.Has("updatedInput") {
			response.Set("updatedInput", answer.Get("updatedInput"))
		}
	} else {
		response = O("behavior", "deny", "message", strOr(d.o.DenyMessage, "The user did not allow this call"))
	}
	return d.write(O("type", "control_response", "response", O("subtype", "success", "request_id", id, "response", response)))
}

func (d *StreamJsonDriver) Close() *util.Future[struct{}] {
	d.failControls(errors.New(strOr(d.o.Messages.Exited, "process exited")))
	clisdk.EndChild(d.o.Child, d.o.Kill)
	return util.ResolvedFuture(struct{}{})
}
