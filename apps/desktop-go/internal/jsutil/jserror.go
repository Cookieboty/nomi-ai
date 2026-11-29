package util

import "sync"

// JSError 表示保留 JS 错误名与消息语义的纯错误值（无全局锁依赖）。
type JSError struct {
	Name    string
	Message string
}

func (e JSError) Error() string { return e.Message }

var (
	uncaughtMu sync.RWMutex
	uncaughtFn = func(error) {}
)

// SetUncaught 注册未捕获 JSError 的全局回调（如日志记录或单测拦截），并返回恢复函数。
func SetUncaught(fn func(error)) func() {
	uncaughtMu.Lock()
	prev := uncaughtFn
	if fn == nil {
		uncaughtFn = func(error) {}
	} else {
		uncaughtFn = fn
	}
	uncaughtMu.Unlock()
	return func() {
		uncaughtMu.Lock()
		uncaughtFn = prev
		uncaughtMu.Unlock()
	}
}

// ReportUncaught 将未捕获异常投递给当前注册的全局处理器。
func ReportUncaught(err error) {
	if err == nil {
		return
	}
	uncaughtMu.RLock()
	fn := uncaughtFn
	uncaughtMu.RUnlock()
	if fn != nil {
		fn(err)
	}
}

// Dispatch 执行事件回调并捕获 JSError；抛出 JSError 时上报给 ReportUncaught 并返回 false。
// 非 JSError 的 panic 将原样继续抛出。
func Dispatch(fn func()) (ok bool) {
	ok = true
	defer func() {
		if r := recover(); r != nil {
			switch e := r.(type) {
			case JSError:
				ok = false
				ReportUncaught(e)
			case *JSError:
				ok = false
				if e != nil {
					ReportUncaught(*e)
				}
			default:
				panic(r)
			}
		}
	}()
	fn()
	return true
}
