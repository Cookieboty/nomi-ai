package util

import "sync"

// AbortError 表示没有显式原因时的取消错误。
type AbortError struct{}

func (AbortError) Error() string { return "This operation was aborted" }
func (AbortError) Name() string  { return "AbortError" }

// AbortSignal 是无全局锁、并发安全的取消信号，替代 jsrt.AbortSignal。
type AbortSignal struct {
	mu        sync.Mutex
	aborted   bool
	reason    any
	done      chan struct{}
	listeners []*func()
}

// AbortController 控制对应的 AbortSignal。
type AbortController struct {
	Signal *AbortSignal
}

// NewAbortController 创建一个未取消的 AbortController。
func NewAbortController() *AbortController {
	return &AbortController{Signal: &AbortSignal{done: make(chan struct{})}}
}

// Abort 以默认 AbortError 取消信号。
func (c *AbortController) Abort() {
	if c == nil || c.Signal == nil {
		return
	}
	c.AbortWith(AbortError{})
}

// AbortWith 以指定原因取消信号并在锁外通知监听者。
func (c *AbortController) AbortWith(reason any) {
	if c == nil || c.Signal == nil {
		return
	}
	s := c.Signal
	s.mu.Lock()
	if s.aborted {
		s.mu.Unlock()
		return
	}
	if reason == nil {
		reason = AbortError{}
	}
	s.aborted = true
	s.reason = reason
	if s.done != nil {
		close(s.done)
	}
	ls := s.listeners
	s.listeners = nil
	s.mu.Unlock()

	for _, f := range ls {
		if f != nil && *f != nil {
			(*f)()
		}
	}
}

// Aborted 返回是否已取消。
func (s *AbortSignal) Aborted() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	aborted := s.aborted
	s.mu.Unlock()
	return aborted
}

// Reason 返回取消原因；未取消或 s 为 nil 时返回 nil。
func (s *AbortSignal) Reason() any {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	reason := s.reason
	s.mu.Unlock()
	return reason
}

// Done 返回取消时关闭的 channel；s 为 nil 时返回 nil channel。
func (s *AbortSignal) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

// OnAbort 注册一次性取消回调；若信号已处于取消状态则异步投递一次回调。
func (s *AbortSignal) OnAbort(fn func()) func() {
	if s == nil || fn == nil {
		return func() {}
	}
	s.mu.Lock()
	if s.aborted {
		s.mu.Unlock()
		go fn()
		return func() {}
	}
	f := &fn
	s.listeners = append(s.listeners, f)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i, x := range s.listeners {
			if x == f {
				s.listeners = append(s.listeners[:i:i], s.listeners[i+1:]...)
				return
			}
		}
	}
}
