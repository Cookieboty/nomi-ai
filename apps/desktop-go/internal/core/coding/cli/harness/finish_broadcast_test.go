package harness

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 窗口不在前台、这一轮属于当前标签时，finishEffect.run 会补计 unread 并重新准备一次 changed：
// 不能把 prepareFinishLocked 里已经排上的广播丢掉，否则 broadcastRunning 永远为 true，
// 之后所有 harness.tabsChanged 都不再发出（界面停在「运行中」）。
func TestFinishInBackgroundWindowKeepsQueuedBroadcast(t *testing.T) {
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	tmp := t.TempDir()
	idle := 0.0
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       tmp,
		LegacyDefaultCwd: tmp,
		Logger:           nopLogger{},
		Ports:            nopPorts{}, // AnyFocused() == false
		IdleReclaimMs:    &idle,
	})
	defer o.Dispose()

	tab := o.CreateTab(util.NewObj("backend", "grok", "source", "local"))
	id := str(tab, "id")
	o.SetActiveTab(id)

	waitDrained := func(what string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			o.mu.Lock()
			q := o.broadcastRunning || o.broadcastDirty
			o.mu.Unlock()
			if !q {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: broadcast stayed queued; later tabsChanged would never be posted", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitDrained("after create")

	sbx := o.SandboxStatus()
	o.mu.Lock()
	cur := o.tabLocked(id)
	cur.Set("status", "idle")
	fe := o.prepareFinishLocked(cur, true, "ok", nil, sbx)
	o.mu.Unlock()
	fe.run(o)
	waitDrained("after finish")

	o.mu.Lock()
	unread := o.tabLocked(id).Get("unread")
	o.mu.Unlock()
	if unread != 1.0 {
		t.Fatalf("unread = %v, want 1 (window not focused)", unread)
	}
}
