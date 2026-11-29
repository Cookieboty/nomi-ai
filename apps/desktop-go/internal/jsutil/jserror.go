package util

// JSError 表示保留 JS 错误名与消息语义的纯错误值（无全局锁依赖）。
type JSError struct {
	Name    string
	Message string
}

func (e JSError) Error() string { return e.Message }
