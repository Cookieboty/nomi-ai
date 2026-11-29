package harness

import (
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ordMap 复刻 JS Map 的插入序语义：Set 已有键保持原位，Delete 后再 Set 排到末尾；
// Keys() 返回当前插入序快照（对应 `[...map.keys()]`）。由调用方持 Orchestrator.mu 保护。
type ordMap[V any] struct {
	m     map[string]V
	order []string
}

func newOrdMap[V any]() *ordMap[V] { return &ordMap[V]{m: map[string]V{}} }

func (o *ordMap[V]) Get(k string) V { return o.m[k] }

func (o *ordMap[V]) Has(k string) bool { _, ok := o.m[k]; return ok }

func (o *ordMap[V]) Len() int { return len(o.m) }

func (o *ordMap[V]) Set(k string, v V) {
	if _, ok := o.m[k]; !ok {
		o.order = append(o.order, k)
	}
	o.m[k] = v
}

func (o *ordMap[V]) Delete(k string) {
	if _, ok := o.m[k]; !ok {
		return
	}
	delete(o.m, k)
	o.order = removeS(o.order, k)
}

func (o *ordMap[V]) Keys() []string { return append([]string{}, o.order...) }

// ioAsync 在独立 goroutine 中执行 I/O 操作并通过 Future 返回结果。
func ioAsync[T any](fn func() T) *util.Future[T] {
	return util.AsyncFuture(func() (T, error) {
		return fn(), nil
	})
}

func isSettled[T any](f *util.Future[T]) bool {
	if f == nil {
		return true
	}
	select {
	case <-f.Done():
		return true
	default:
		return false
	}
}

func asJSError(r any) (util.JSError, bool) {
	switch e := r.(type) {
	case util.JSError:
		return e, true
	case *util.JSError:
		if e != nil {
			return *e, true
		}
		return util.JSError{Message: "js error"}, true
	}
	return util.JSError{}, false
}

type permTimer struct {
	t *time.Timer
}
