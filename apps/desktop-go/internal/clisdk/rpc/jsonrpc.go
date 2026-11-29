// Package rpc：基于行的 JSON-RPC 连接。
package rpc

import (
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type Json = *util.Obj

const RPCRequestTimeoutMs = 120_000

// RequestOptions：请求选项（TimeoutMs nil = undefined）。
type RequestOptions struct {
	TimeoutMs *int
	Idle      bool
	OnTimeout func()
	Signal    *util.AbortSignal
}

// TimeoutError：请求超时。
type TimeoutError struct {
	Method    string
	TimeoutMs int
	Msg       string
}

func (e *TimeoutError) Error() string { return e.Msg }
func (e *TimeoutError) Name() string  { return "RpcTimeoutError" }

func newTimeoutError(method string, ms int, msg *string) *TimeoutError {
	if msg != nil {
		return &TimeoutError{method, ms, *msg}
	}
	// Math.round(ms/1000)
	s := math.Floor(float64(ms)/1000 + 0.5)
	return &TimeoutError{method, ms, method + " timed out after " + util.FormatNumber(s) + "s"}
}

// Error：JSON-RPC 错误应答（Code 为 JSON 原值：通常是 number）。
type Error struct {
	Code any
	Msg  string
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Name() string  { return "RpcError" }

const RPCExited = "ACP process exited"

// InnermostMessage：取嵌套错误里最内层的 message。
func InnermostMessage(raw string) string {
	cur := raw
	for i := 0; i < 6; i++ {
		v, err := util.ParseString(cur)
		if err != nil {
			break
		}
		var next any
		if o, ok := v.(*util.Obj); ok {
			// (j.error?.message ?? j.message)
			if eo, ok := o.Get("error").(*util.Obj); ok {
				next = eo.Get("message")
			} else if e := o.Get("error"); e != nil {
				next = propOf(e, "message")
			}
			if next == nil {
				next = o.Get("message")
			}
		}
		s, ok := next.(string)
		if !ok || s == cur {
			break
		}
		cur = s
	}
	return clisdk.JSTrim(cur)
}

// propOf：原始值上读属性（字符串/数字/布尔的 .message 均为 undefined）。
func propOf(v any, k string) any {
	if o, ok := v.(*util.Obj); ok {
		return o.Get(k)
	}
	return nil
}

type pending struct {
	method    string
	p         *util.Future[any]
	timeoutMs int
	idle      bool
	timer     *time.Timer
	timerGen  uint64
	onTimeout func()
	cleanup   func()
}

// Handlers：对端请求 / 通知的处理函数（在无连接锁状态下调用）。
type Handlers struct {
	OnNotification func(method string, params Json)
	OnRequest      func(method string, params Json) *util.Future[any]
}

// ConnectionOptions：连接选项。
type ConnectionOptions struct {
	TimeoutMessage func(method string, timeoutMs int) string
}

// Connection：JSON-RPC 连接（并发安全，无全局锁）。
type Connection struct {
	mu       sync.Mutex
	child    clisdk.ChildLike
	handlers Handlers
	opts     ConnectionOptions
	seq      int
	lines    clisdk.LineSplitter
	pending  map[float64]*pending
	order    []float64 // Map 插入序
	closed   bool
	closeErr error
	inbound  int
}

func NewConnection(child clisdk.ChildLike, h Handlers, opts ConnectionOptions) *Connection {
	c := &Connection{child: child, handlers: h, opts: opts, pending: map[float64]*pending{}}
	child.OnStdout(func(s string) { c.onData(s) })
	child.OnClose(func(*int, string) { c.fail(errors.New(RPCExited)) })
	child.OnError(func(e error) { c.fail(e) })
	return c
}

// armLocked 须持有 c.mu。
func (c *Connection) armLocked(id float64, p *pending) {
	p.timerGen++
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if p.timeoutMs <= 0 || (p.idle && c.inbound > 0) {
		return
	}
	gen := p.timerGen
	p.timer = time.AfterFunc(time.Duration(p.timeoutMs)*time.Millisecond, func() {
		c.mu.Lock()
		if c.pending[id] != p || p.timerGen != gen {
			c.mu.Unlock()
			return
		}
		settled := c.settleLocked(id)
		c.mu.Unlock()
		if settled == nil {
			return
		}
		if settled.cleanup != nil {
			settled.cleanup()
		}
		func() {
			defer func() { _ = recover() }()
			if settled.onTimeout != nil {
				settled.onTimeout()
			}
		}()
		var msg *string
		if c.opts.TimeoutMessage != nil {
			m := c.opts.TimeoutMessage(settled.method, settled.timeoutMs)
			msg = &m
		}
		settled.p.Reject(newTimeoutError(settled.method, settled.timeoutMs, msg))
	})
}

// touchLocked 须持有 c.mu。
func (c *Connection) touchLocked() {
	for _, id := range append([]float64{}, c.order...) {
		if p := c.pending[id]; p != nil && p.idle {
			c.armLocked(id, p)
		}
	}
}

// settleLocked 须持有 c.mu；cleanup 由调用方在解锁后执行。
func (c *Connection) settleLocked(id float64) *pending {
	p := c.pending[id]
	if p == nil {
		return nil
	}
	delete(c.pending, id)
	for i, x := range c.order {
		if x == id {
			c.order = append(c.order[:i:i], c.order[i+1:]...)
			break
		}
	}
	p.timerGen++
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	return p
}

func (c *Connection) settle(id float64) *pending {
	c.mu.Lock()
	p := c.settleLocked(id)
	c.mu.Unlock()
	if p != nil && p.cleanup != nil {
		p.cleanup()
	}
	return p
}

func (c *Connection) onData(text string) {
	c.mu.Lock()
	lines := c.lines.Push(text)
	c.mu.Unlock()
	var afterBatch []func()
	for _, line := range lines {
		t := clisdk.JSTrim(line)
		if !strings.HasPrefix(t, "{") {
			continue
		}
		v, err := util.ParseString(t)
		if err != nil {
			continue
		}
		msg, _ := v.(*util.Obj)
		if fn := c.dispatch(msg); fn != nil {
			afterBatch = append(afterBatch, fn)
		}
	}
	for _, fn := range afterBatch {
		fn()
	}
}

func (c *Connection) dispatch(msg Json) func() {
	id := msg.Get("id")
	hasID := msg.Has("id") && id != nil
	if method, ok := msg.Get("method").(string); ok {
		params, _ := msg.Get("params").(*util.Obj)
		if params == nil {
			params = util.NewObj()
		}
		if !hasID {
			c.mu.Lock()
			c.touchLocked()
			c.mu.Unlock()
			c.handlers.OnNotification(method, params)
			return nil
		}
		c.mu.Lock()
		c.touchLocked()
		c.inbound++
		c.touchLocked()
		c.mu.Unlock()

		pr := c.handlers.OnRequest(method, params)
		go func() {
			result, err := pr.Wait()
			if err != nil {
				c.write(util.NewObj("jsonrpc", "2.0", "id", id, "error", util.NewObj("code", float64(-32603), "message", err.Error())))
			} else {
				if _, u := result.(util.JSUndefined); u {
					result = nil // result ?? null
				}
				c.write(util.NewObj("jsonrpc", "2.0", "id", id, "result", result))
			}
			c.mu.Lock()
			c.inbound--
			c.touchLocked()
			c.mu.Unlock()
		}()
		return nil
	}
	c.mu.Lock()
	c.touchLocked()
	var p *pending
	if n, ok := id.(float64); ok {
		p = c.settleLocked(n)
	}
	c.mu.Unlock()
	if p == nil {
		return nil
	}
	if p.cleanup != nil {
		p.cleanup()
	}
	e := msg.Get("error")
	if util.Truthy(e) {
		code := propOf(e, "code")
		if code == nil {
			code = float64(-1)
		}
		m := propOf(e, "message")
		if m == nil {
			m = "error"
		}
		errMsg := InnermostMessage(util.JSString(m))
		// 「Internal error」这类笼统的 message 说明不了原因，具体的在 data.details（Gemini 就这样报）或字符串 data（Grok 就这样报）
		if d, ok := propOf(propOf(e, "data"), "details").(string); ok && clisdk.JSTrim(d) != "" && !strings.Contains(errMsg, d) {
			errMsg += ": " + clisdk.JSTrim(d)
		} else if ds, ok := propOf(e, "data").(string); ok && clisdk.JSTrim(ds) != "" && !strings.Contains(errMsg, ds) {
			errMsg += ": " + clisdk.JSTrim(ds)
		}
		rpcErr := &Error{Code: code, Msg: errMsg}
		return func() { p.p.Reject(rpcErr) }
	}
	if msg.Has("result") {
		res := msg.Get("result")
		return func() { p.p.Resolve(res) }
	}
	return func() { p.p.Resolve(util.Undefined) }
}

func (c *Connection) write(obj Json) (ok bool) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed || !c.child.Stdin().Writable() {
		return false
	}
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	c.child.Stdin().Write(util.Stringify(obj) + "\n")
	return true
}

// Request 发请求，等应答。
func (c *Connection) Request(method string, params Json, opts RequestOptions) *util.Future[any] {
	if opts.Signal.Aborted() {
		return util.RejectedFuture[any](errors.New("ACP request aborted"))
	}
	pr := util.NewFuture[any]()
	ms := RPCRequestTimeoutMs
	if opts.TimeoutMs != nil {
		ms = *opts.TimeoutMs
	}
	p := &pending{method: method, p: pr, timeoutMs: ms, idle: opts.Idle, onTimeout: opts.OnTimeout}

	c.mu.Lock()
	if c.closed {
		cerr := c.closeErr
		c.mu.Unlock()
		if cerr != nil {
			return util.RejectedFuture[any](cerr)
		}
		return util.RejectedFuture[any](errors.New("ACP connection closed"))
	}
	c.seq++
	id := float64(c.seq)
	c.pending[id] = p
	c.order = append(c.order, id)
	c.mu.Unlock()

	if opts.Signal != nil {
		off := opts.Signal.OnAbort(func() {
			if c.settle(id) != nil {
				pr.Reject(errors.New("ACP request aborted"))
			}
		})
		c.mu.Lock()
		if c.pending[id] == p {
			p.cleanup = off
			c.mu.Unlock()
		} else {
			c.mu.Unlock()
			off()
		}
	}

	if !c.write(util.NewObj("jsonrpc", "2.0", "id", id, "method", method, "params", params)) {
		c.settle(id)
		c.mu.Lock()
		cerr := c.closeErr
		c.mu.Unlock()
		if cerr != nil {
			pr.Reject(cerr)
		} else {
			pr.Reject(errors.New("ACP stdin not writable"))
		}
		return pr
	}

	c.mu.Lock()
	if c.pending[id] == p && !c.closed {
		c.armLocked(id, p)
	}
	c.mu.Unlock()
	return pr
}

func (c *Connection) Notify(method string, params Json) bool {
	return c.write(util.NewObj("jsonrpc", "2.0", "method", method, "params", params))
}

func (c *Connection) fail(e error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = e
	var ps []*pending
	for _, id := range append([]float64{}, c.order...) {
		if p := c.settleLocked(id); p != nil {
			ps = append(ps, p)
		}
	}
	c.mu.Unlock()

	for _, p := range ps {
		if p.cleanup != nil {
			p.cleanup()
		}
		p.p.Reject(e)
	}
}

func (c *Connection) IsClosed() bool {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}
