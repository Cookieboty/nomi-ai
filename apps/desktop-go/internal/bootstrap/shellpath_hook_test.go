package bootstrap

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestShellPathHookBothOrderingsAndConcurrency(t *testing.T) {
	t.Run("register before notify", func(t *testing.T) {
		var app bootstrapApp
		var count atomic.Int32
		app.registerShellPathHook(func() { count.Add(1) })
		if got := count.Load(); got != 0 {
			t.Fatalf("hook fired before notify: %d", got)
		}
		app.notifyShellPathUpdated()
		if got := count.Load(); got != 1 {
			t.Fatalf("hook count = %d, want 1", got)
		}
		app.notifyShellPathUpdated()
		if got := count.Load(); got != 2 {
			t.Fatalf("second notify count = %d, want 2", got)
		}
	})

	t.Run("notify before register", func(t *testing.T) {
		var app bootstrapApp
		app.notifyShellPathUpdated()
		var count atomic.Int32
		app.registerShellPathHook(func() { count.Add(1) })
		if got := count.Load(); got != 1 {
			t.Fatalf("late hook should fire immediately when shellPathReady=true, got %d", got)
		}
	})

	t.Run("concurrent register and notify", func(t *testing.T) {
		var app bootstrapApp
		var count atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				app.registerShellPathHook(func() { count.Add(1) })
			}()
			go func() {
				defer wg.Done()
				app.notifyShellPathUpdated()
			}()
		}
		wg.Wait()
		if count.Load() < 20 {
			t.Fatalf("expected at least 20 hook invocations, got %d", count.Load())
		}
	})
}
