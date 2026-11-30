package harness

import (
	"errors"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// A timeout only ends a caller's wait. Keep the barrier until every process exits,
// so concurrent requests and retries cannot delete a transcript that is still writable.
type historyCloseBarrier struct {
	backend, sessionID string
	tabs               map[string]bool
	remaining          int
	closing            int
	done               bool
	seen               map[clisdk.ChildLike]bool
	waiters            map[*util.Future[struct{}]]*time.Timer
}

func (b *historyCloseBarrier) waitLocked(o *Orchestrator, timeout time.Duration) *util.Future[struct{}] {
	if b.done {
		return util.ResolvedFuture(struct{}{})
	}
	f := util.NewFuture[struct{}]()
	b.waiters[f] = time.AfterFunc(timeout, func() {
		o.mu.Lock()
		_, ok := b.waiters[f]
		if ok {
			delete(b.waiters, f)
		}
		o.mu.Unlock()
		if ok {
			f.Reject(errors.New(i18n.T("electron.common.timed-out")))
		}
	})
	return f
}

// collectFinishLocked：须持 o.mu；若满足结束条件则清理 waiters 并返回须在锁外 Resolve 的 Future 列表。
func (b *historyCloseBarrier) collectFinishLocked(o *Orchestrator, key string) []*util.Future[struct{}] {
	if b.closing != 0 || b.remaining != 0 || b.done {
		return nil
	}
	b.done = true
	delete(o.historyClosing, key)
	if len(b.waiters) == 0 {
		return nil
	}
	resolved := make([]*util.Future[struct{}], 0, len(b.waiters))
	for f, timer := range b.waiters {
		if timer != nil {
			timer.Stop()
		}
		resolved = append(resolved, f)
		delete(b.waiters, f)
	}
	return resolved
}

func resolveBarrierFutures(fs []*util.Future[struct{}]) {
	for _, f := range fs {
		f.Resolve(struct{}{})
	}
}

// HistoryTabSession resolves the current identity after confirmation. Ordinary
// closes retain a small identity-only cache so a pending delete can still find it.
func (o *Orchestrator) HistoryTabSession(id string) *HistorySessionIdentity {
	if id == MainTabID {
		throw(i18n.T("electron.common.the-main-chat-tab-cannot-be-closed"))
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if tab := o.tabLocked(id); tab != nil {
		return &HistorySessionIdentity{Backend: str(tab, "backend"), SessionID: str(tab, "cliSessionId")}
	}
	for _, b := range o.historyClosing {
		if b.tabs[id] {
			return &HistorySessionIdentity{Backend: b.backend, SessionID: b.sessionID}
		}
	}
	if o.closedHistoryTabs != nil {
		return o.closedHistoryTabs.Get(id)
	}
	return nil
}

// beginHistoryCloseLocked runs inside o.mu before process indexes are torn down.
// armWatch MUST be called outside o.mu before killing processes; finishClose MUST be called outside o.mu after.
func (o *Orchestrator) beginHistoryCloseLocked(tab *util.Obj) (armWatch func(), finishClose func()) {
	id, backend, sid := str(tab, "id"), str(tab, "backend"), str(tab, "cliSessionId")
	if o.closedHistoryTabs == nil {
		o.closedHistoryTabs = newOrdMap[*HistorySessionIdentity]()
	}
	o.closedHistoryTabs.Set(id, &HistorySessionIdentity{Backend: backend, SessionID: sid})
	// Bound metadata for ordinary closes; in-flight barriers retain their own identities.
	if keys := o.closedHistoryTabs.Keys(); len(keys) > 500 {
		o.closedHistoryTabs.Delete(keys[0])
	}
	key := historyCloseKey(backend, sid, id)
	if o.historyClosing == nil {
		o.historyClosing = map[string]*historyCloseBarrier{}
	}
	b := o.historyClosing[key]
	if b == nil {
		b = &historyCloseBarrier{backend: backend, sessionID: sid, tabs: map[string]bool{},
			seen: map[clisdk.ChildLike]bool{}, waiters: map[*util.Future[struct{}]]*time.Timer{}}
		o.historyClosing[key] = b
	}
	b.tabs[id] = true
	b.closing++

	var candidates []clisdk.ChildLike
	rawChildren := append([]clisdk.ChildLike{}, o.tabProcs[id]...)
	if child := o.children.Get(id); child != nil {
		rawChildren = append(rawChildren, child)
	}
	for _, child := range rawChildren {
		if gated, ok := child.(*gatedChild); ok {
			child = gated.ChildLike
		}
		if b.seen[child] {
			continue
		}
		b.seen[child] = true
		b.remaining++
		candidates = append(candidates, child)
	}

	decChild := func() {
		o.mu.Lock()
		b.remaining--
		fs := b.collectFinishLocked(o, key)
		o.mu.Unlock()
		resolveBarrierFutures(fs)
	}
	armWatch = func() {
		for _, child := range candidates {
			ch := child
			var once sync.Once
			onDone := func() { once.Do(decChild) }
			if ch.ExitCode() != nil || signalCode(ch) != "" {
				onDone()
				continue
			}
			ch.OnClose(func(*int, string) { onDone() })
			if ch.ExitCode() != nil || signalCode(ch) != "" {
				onDone()
			}
		}
	}
	finishClose = func() {
		o.mu.Lock()
		b.closing--
		fs := b.collectFinishLocked(o, key)
		o.mu.Unlock()
		resolveBarrierFutures(fs)
	}
	return armWatch, finishClose
}

// CloseHistorySession also joins processes already stopping through ordinary close.
func (o *Orchestrator) CloseHistorySession(backend, sessionID string) *util.Future[struct{}] {
	return o.closeHistorySession(backend, sessionID, 5*time.Second)
}

func (o *Orchestrator) closeHistorySession(backend, sessionID string, timeout time.Duration) *util.Future[struct{}] {
	o.mu.Lock()
	var targets []string
	for _, id := range o.tabs.Keys() {
		tab := o.tabLocked(id)
		if id != MainTabID && sessionID != "" && tab != nil && str(tab, "backend") == backend && str(tab, "cliSessionId") == sessionID {
			targets = append(targets, id)
		}
	}
	o.mu.Unlock()

	for _, id := range targets {
		o.mu.Lock()
		exists := o.tabLocked(id) != nil
		o.mu.Unlock()
		if exists {
			o.CloseTab(id)
		}
	}

	o.mu.Lock()
	var f *util.Future[struct{}]
	if b := o.historyClosing[backend+":"+sessionID]; b != nil {
		f = b.waitLocked(o, timeout)
	}
	o.mu.Unlock()
	if f != nil {
		return f
	}
	return util.ResolvedFuture(struct{}{})
}

func historyCloseKey(backend, sessionID, tabID string) string {
	if sessionID == "" {
		return "tab:" + tabID
	}
	return backend + ":" + sessionID
}

// CloseTabAndWait covers new tabs without native history support.
func (o *Orchestrator) CloseTabAndWait(id string) *util.Future[struct{}] {
	identity := o.HistoryTabSession(id)
	if identity == nil {
		return util.RejectedFuture[struct{}](errors.New(i18n.T("electron.common.session-not-found-it-may-have-been-deleted")))
	}
	o.mu.Lock()
	hasTab := o.tabLocked(id) != nil
	o.mu.Unlock()
	if hasTab {
		o.CloseTab(id)
	}
	key := historyCloseKey(identity.Backend, identity.SessionID, id)
	o.mu.Lock()
	var f *util.Future[struct{}]
	if b := o.historyClosing[key]; b != nil {
		f = b.waitLocked(o, 5*time.Second)
	}
	o.mu.Unlock()
	if f != nil {
		return f
	}
	return util.ResolvedFuture(struct{}{})
}
