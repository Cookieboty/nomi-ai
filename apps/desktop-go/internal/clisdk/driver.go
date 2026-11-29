package clisdk

import (
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

/* ------------------------------ driver.ts ------------------------------ */

// StartResult：Obj：sessionId、resumed?、version?、currentModeId?、capabilities。
type StartResult = *util.Obj

// StartOptions = start() 的入参（{cwd, resumeId?, signal?, mcpServers?}）。
type StartOptions struct {
	Cwd        string
	ResumeID   *string
	Signal     *util.AbortSignal
	McpServers []any // nil = undefined
	// AdditionalDirectories：工作目录之外也能读写的目录（项目的其余文件夹，绝对路径）。
	// ACP：agent 声明了 sessionCapabilities.additionalDirectories 才发；不支持的驱动忽略
	AdditionalDirectories []string
}

// TurnInput：一轮的输入。
type TurnInput struct {
	Text   string
	Blocks []any // nil = undefined
	Signal *util.AbortSignal
	Params *util.Obj
	// OnTimeout：AcpDriver.send 的扩展入参
	OnTimeout func()
}

// TurnResult：Obj：turnId、stopReason、text、sessionId、usage?、error?、cliTurnId?、denied?、raw?。
type TurnResult = *util.Obj

// SessionEvent：Obj，kind = harness / commands / permission / health。
type SessionEvent = *util.Obj

// SessionDriver：会话驱动（并发安全；异步方法返回 *util.Future[T]）。
type SessionDriver interface {
	Start(o StartOptions) *util.Future[StartResult]
	On(fn func(SessionEvent)) func()
	// Events = AsyncIterable（结束时 channel 关闭）
	Events() *Iter
	Send(turn TurnInput) *util.Future[TurnResult]
	Interrupt() *util.Future[struct{}]
	RespondPermission(id string, answer *util.Obj) bool
	SessionID() *string
	Closed() bool
	Close() *util.Future[struct{}]
}

// ModelSetter / ModeSetter：可选能力（setModel / setPermissionMode）。
type ModelSetter interface {
	SetModel(model *string, effort *string) *util.Future[string]
}
type ModeSetter interface {
	SetPermissionMode(mode string) *util.Future[string]
}

// Steerer：可选能力 steer —— 一轮进行中插入一条用户消息（不打断这一轮，CLI 在下一个工具 / 模型步骤取走）。
// 没有进行中的轮次、或 CLI 拒绝时 false（调用方改为排队）。不支持的驱动不实现。
type Steerer interface {
	Steer(text string) *util.Future[bool]
}

// EventHub：事件分发（并发安全，解锁后触发回调）。
type EventHub struct {
	mu        sync.Mutex
	listeners []*func(SessionEvent)
	ended     bool
	endFns    []*func()
}

func NewEventHub() *EventHub { return &EventHub{} }

// On 注册监听；返回取消函数。
func (h *EventHub) On(fn func(SessionEvent)) func() {
	f := &fn
	h.mu.Lock()
	h.listeners = append(h.listeners, f)
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, x := range h.listeners {
			if x == f {
				h.listeners = append(h.listeners[:i:i], h.listeners[i+1:]...)
				return
			}
		}
	}
}

// OnEnd = 监听 END 哨兵（JS 里 END 也走同一批监听者）。
func (h *EventHub) onEnd(fn func()) func() {
	f := &fn
	h.mu.Lock()
	h.endFns = append(h.endFns, f)
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, x := range h.endFns {
			if x == f {
				h.endFns = append(h.endFns[:i:i], h.endFns[i+1:]...)
				return
			}
		}
	}
}

// Emit：一个监听者出错不影响其他。
func (h *EventHub) Emit(e SessionEvent) {
	h.mu.Lock()
	ls := append([]*func(SessionEvent){}, h.listeners...)
	h.mu.Unlock()
	for _, f := range ls {
		func() {
			defer func() { _ = recover() }()
			(*f)(e)
		}()
	}
}

// End：只结束一次。
func (h *EventHub) End() {
	h.mu.Lock()
	if h.ended {
		h.mu.Unlock()
		return
	}
	h.ended = true
	ls := append([]*func(SessionEvent){}, h.listeners...)
	ends := append([]*func(){}, h.endFns...)
	h.mu.Unlock()
	// JS：END 哨兵发给所有监听者（不 try/catch）；Go 里 on() 监听者收到 nil
	for _, f := range ls {
		(*f)(nil)
	}
	for _, f := range ends {
		(*f)()
	}
}

func (h *EventHub) IsEnded() bool {
	h.mu.Lock()
	ended := h.ended
	h.mu.Unlock()
	return ended
}

// Iter = [Symbol.asyncIterator]()。
type Iter struct {
	mu    sync.Mutex
	queue []SessionEvent
	done  bool
	wake  chan struct{}
	off   func()
	offE  func()
}

// Iterate 返回并发安全的事件迭代器。
func (h *EventHub) Iterate() *Iter {
	it := &Iter{wake: make(chan struct{}, 1)}
	poke := func() {
		select {
		case it.wake <- struct{}{}:
		default:
		}
	}
	fn := func(e SessionEvent) {
		if e != nil {
			it.mu.Lock()
			it.queue = append(it.queue, e)
			it.mu.Unlock()
			poke()
		}
	}
	endFn := func() {
		it.mu.Lock()
		it.done = true
		it.mu.Unlock()
		poke()
	}
	fPtr := &fn
	ePtr := &endFn
	it.off = func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, x := range h.listeners {
			if x == fPtr {
				h.listeners = append(h.listeners[:i:i], h.listeners[i+1:]...)
				return
			}
		}
	}
	it.offE = func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, x := range h.endFns {
			if x == ePtr {
				h.endFns = append(h.endFns[:i:i], h.endFns[i+1:]...)
				return
			}
		}
	}

	h.mu.Lock()
	it.done = h.ended
	h.listeners = append(h.listeners, fPtr)
	h.endFns = append(h.endFns, ePtr)
	h.mu.Unlock()
	return it
}

// Next 阻塞等待下一条事件；ok=false 表示结束。
func (it *Iter) Next() (SessionEvent, bool) {
	for {
		it.mu.Lock()
		if len(it.queue) > 0 {
			e := it.queue[0]
			it.queue = it.queue[1:]
			it.mu.Unlock()
			return e, true
		}
		if it.done {
			it.mu.Unlock()
			it.Return()
			return nil, false
		}
		it.mu.Unlock()
		<-it.wake
	}
}

// Return = iterator.return()。
func (it *Iter) Return() {
	it.mu.Lock()
	off := it.off
	offE := it.offE
	it.off = nil
	it.offE = nil
	it.done = true
	it.mu.Unlock()
	if off != nil {
		off()
	}
	if offE != nil {
		offE()
	}
	select {
	case it.wake <- struct{}{}:
	default:
	}
}
