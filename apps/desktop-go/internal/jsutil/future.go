package util

import (
	"context"
	"sync"
)

// Future 是无全局锁的并发安全单次异步结果容器，替代 jsrt.Promise。
type Future[T any] struct {
	once sync.Once
	done chan struct{}
	val  T
	err  error
}

// NewFuture 创建一个未决定的 Future。
func NewFuture[T any]() *Future[T] {
	return &Future[T]{done: make(chan struct{})}
}

// ResolvedFuture 创建一个立即成功的 Future。
func ResolvedFuture[T any](v T) *Future[T] {
	ch := make(chan struct{})
	close(ch)
	return &Future[T]{done: ch, val: v}
}

// RejectedFuture 创建一个立即失败的 Future。
func RejectedFuture[T any](err error) *Future[T] {
	ch := make(chan struct{})
	close(ch)
	return &Future[T]{done: ch, err: err}
}

// AsyncFuture 在独立 goroutine 中执行 fn 并将结果（及 panic 的 JSError）写入 Future。
func AsyncFuture[T any](fn func() (T, error)) *Future[T] {
	f := NewFuture[T]()
	go func() {
		var val T
		var err error
		defer func() {
			if r := recover(); r != nil {
				switch e := r.(type) {
				case JSError:
					f.Reject(e)
					return
				case *JSError:
					if e != nil {
						f.Reject(*e)
					} else {
						f.Reject(JSError{Message: "js error"})
					}
					return
				default:
					panic(r)
				}
			}
			f.Settle(val, err)
		}()
		val, err = fn()
	}()
	return f
}

// Resolve 以成功结果结束 Future（多次调用仅首次生效）。
func (f *Future[T]) Resolve(v T) {
	if f == nil {
		return
	}
	f.once.Do(func() {
		f.val = v
		close(f.done)
	})
}

// Reject 以错误结束 Future（多次调用仅首次生效）。
func (f *Future[T]) Reject(err error) {
	if f == nil {
		return
	}
	f.once.Do(func() {
		f.err = err
		close(f.done)
	})
}

// Settle 根据 err 是否为 nil 完成 Future。
func (f *Future[T]) Settle(v T, err error) {
	if err != nil {
		f.Reject(err)
		return
	}
	f.Resolve(v)
}

// Done 返回结果就绪时关闭的只读 channel。
func (f *Future[T]) Done() <-chan struct{} {
	if f == nil {
		return closedFutureCh
	}
	return f.done
}

var closedFutureCh = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// Wait 阻塞等待 Future 完成并返回结果与错误。
func (f *Future[T]) Wait() (T, error) {
	var zero T
	if f == nil {
		return zero, nil
	}
	<-f.done
	return f.val, f.err
}

// WaitContext 在 Future 完成或 ctx 取消时返回。
func (f *Future[T]) WaitContext(ctx context.Context) (T, error) {
	var zero T
	if f == nil {
		return zero, nil
	}
	if ctx == nil {
		return f.Wait()
	}
	select {
	case <-f.done:
		return f.val, f.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
