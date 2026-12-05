package harness

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type recordingAppEvents struct {
	mu      sync.Mutex
	events  []recordedAppEvent
	onPub   func(channel string)
	notifyC chan struct{}
}

type recordedAppEvent struct {
	channel string
	payload any
	surface string
}

func newRecordingAppEvents(onPub func(channel string)) *recordingAppEvents {
	return &recordingAppEvents{
		onPub:   onPub,
		notifyC: make(chan struct{}, 256),
	}
}

func (r *recordingAppEvents) Publish(channel string, payload any, surface string) {
	if r.onPub != nil {
		r.onPub(channel)
	}
	r.mu.Lock()
	r.events = append(r.events, recordedAppEvent{channel: channel, payload: payload, surface: surface})
	r.mu.Unlock()
	select {
	case r.notifyC <- struct{}{}:
	default:
	}
}

func (r *recordingAppEvents) tabsChangedPayloads() []*util.Obj {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*util.Obj
	for _, ev := range r.events {
		if ev.channel != "harness.tabsChanged" {
			continue
		}
		if ob, ok := ev.payload.(*util.Obj); ok {
			out = append(out, ob)
		}
	}
	return out
}

func (r *recordingAppEvents) reset() {
	r.mu.Lock()
	r.events = nil
	r.mu.Unlock()
}

type fakeGateway struct {
	models []ports.GatewayModel
}

func (g *fakeGateway) Defaults(kind ports.BuiltinCliId) ports.GatewayDefaults {
	m := "anthropic/claude-sonnet-4"
	return ports.GatewayDefaults{Source: "thirdParty", Model: &m}
}

func (g *fakeGateway) Launch(ports.BuiltinCliId, string, string, *ports.GatewayLaunchOpts) *ports.GatewayLaunch {
	return nil
}

func (g *fakeGateway) OfficialEnv(env *util.Obj) *util.Obj { return env }

func (g *fakeGateway) Models() []ports.GatewayModel { return g.models }

func (g *fakeGateway) ReleaseAgent(ports.BuiltinCliId, string) {}

type fakeNoteAccounts struct {
	mu    sync.Mutex
	notes []notedSession
}

type notedSession struct {
	kind      ports.AccountBackend
	sessionID string
	accountID string
}

func (a *fakeNoteAccounts) Launch(ports.AccountBackend, *string) ports.AccountLaunch {
	return ports.AccountLaunch{Env: util.NewObj()}
}

func (a *fakeNoteAccounts) HasAccount(ports.AccountBackend) bool         { return true }
func (a *fakeNoteAccounts) HasSignedInAccount(ports.AccountBackend) bool { return true }

func (a *fakeNoteAccounts) NoteSession(kind ports.AccountBackend, sessionID string, accountID *string) {
	acc := ""
	if accountID != nil {
		acc = *accountID
	}
	a.mu.Lock()
	a.notes = append(a.notes, notedSession{kind: kind, sessionID: sessionID, accountID: acc})
	a.mu.Unlock()
}

func (a *fakeNoteAccounts) snapshot() []notedSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]notedSession(nil), a.notes...)
}

func waitBroadcastDrained(t *testing.T, o *Orchestrator, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		o.mu.Lock()
		running := o.broadcastRunning
		dirty := o.broadcastDirty
		o.mu.Unlock()
		if !running && !dirty {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: 广播状态机未排空 (running=%v, dirty=%v)", what, running, dirty)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func findTabInSnapshot(snap *util.Obj, id string) *util.Obj {
	if snap == nil {
		return nil
	}
	raw, _ := snap.Get("tabs").([]any)
	for _, x := range raw {
		if ob, ok := x.(*util.Obj); ok && str(ob, "id") == id {
			return ob
		}
	}
	return nil
}

func TestRebindDelegationPermissionChangeDoesNotStallBroadcast(t *testing.T) {
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	tmp := t.TempDir()
	idle := 0.0
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       tmp,
		LegacyDefaultCwd: tmp,
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
	})
	defer o.Dispose()

	rec := newRecordingAppEvents(nil)
	o.AttachEvents(rec)

	tab := o.CreateTab(util.NewObj(
		"backend", "codex",
		"source", "local",
		"activate", false,
		"permissionMode", "auto",
		"delegation", util.NewObj("goal", "initial", "taskId", "t1"),
	))
	id := str(tab, "id")
	waitBroadcastDrained(t, o, "after CreateTab")
	rec.reset()

	expectT1 := "t1"
	ok := o.RebindDelegation(id, RebindDelegationOpts{
		Goal:           "rebound",
		TaskID:         "t2",
		ExpectTaskID:   &expectT1,
		PermissionMode: "bypass",
	})
	if !ok {
		t.Fatal("RebindDelegation 应该成功")
	}
	waitBroadcastDrained(t, o, "after RebindDelegation")

	snaps := rec.tabsChangedPayloads()
	if len(snaps) == 0 {
		t.Fatal("RebindDelegation 改权限后未发出 harness.tabsChanged")
	}
	last := findTabInSnapshot(snaps[len(snaps)-1], id)
	if last == nil || str(last, "permissionMode") != "bypass" {
		t.Fatalf("最新广播中的权限模式异常: %v", last)
	}

	// 确认广播状态机没有卡死，后续变更仍可正常广播
	rec.reset()
	o.RenameTab(id, "after-rebind-title")
	waitBroadcastDrained(t, o, "after RenameTab")
	snaps = rec.tabsChangedPayloads()
	if len(snaps) == 0 {
		t.Fatal("RebindDelegation 之后后续 RenameTab 广播被卡死")
	}
	last = findTabInSnapshot(snaps[len(snaps)-1], id)
	if last == nil || str(last, "title") != "after-rebind-title" {
		t.Fatalf("后续广播未携带新标题: %v", last)
	}
}

func TestTurnOkMergesSingleCriticalSectionChangesIntoOneSnapshot(t *testing.T) {
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	tmp := t.TempDir()
	idle := 0.0
	gw := &fakeGateway{
		models: []ports.GatewayModel{
			{Ref: "anthropic/claude-sonnet-4", Provider: "anthropic", Label: "Sonnet 4"},
			{Ref: "anthropic/claude-opus-4", Provider: "anthropic", Label: "Opus 4"},
		},
	}
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       tmp,
		LegacyDefaultCwd: tmp,
		Gateway:          gw,
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
	})
	defer o.Dispose()

	rec := newRecordingAppEvents(nil)
	o.AttachEvents(rec)

	tab := o.CreateTab(util.NewObj(
		"backend", "claude",
		"source", "thirdParty",
		"modelOverride", "anthropic/claude-opus-4",
	))
	id := str(tab, "id")
	o.SetActiveTab(id)
	waitBroadcastDrained(t, o, "after setup")

	var tabsEvents []*util.Obj
	var evMu sync.Mutex
	off := o.Events().OnOff("tabs", func(v any) {
		if ob, ok := v.(*util.Obj); ok {
			evMu.Lock()
			tabsEvents = append(tabsEvents, ob)
			evMu.Unlock()
		}
	})
	defer off()

	rec.reset()
	o.mu.Lock()
	cur := o.tabLocked(id)
	cur.Set("status", "running")
	cur.Set("lastServedRef", "anthropic/claude-sonnet-4")
	cur.Set("claudeResumeAt", util.NewObj("sessionId", "s-1", "at", "u-1"))
	cwd := str(cur, "cwd")
	o.mu.Unlock()

	servedRef := "anthropic/claude-opus-4"
	stored := "carried"
	res := util.NewObj("text", "done", "sessionId", "sess-turnok", "events", []any{})
	modelOf := func([]*util.Obj, *util.Obj) any { return servedRef }
	_ = o.turnOk(id, cur, cur, "claude", cwd, res, &servedRef, &stored, modelOf, nil, nowMs()-10)

	waitBroadcastDrained(t, o, "after turnOk")

	evMu.Lock()
	count := len(tabsEvents)
	var snap *util.Obj
	if count > 0 {
		snap = tabsEvents[count-1]
	}
	evMu.Unlock()

	// 窗口未聚焦，finishEffect 会先带一次锁内快照，并在 syncBackgroundUnread 补计 unread 时再 merge；
	// 关键在于锁内 turnOk 自身（lastServedRef + claudeResumeAt + prepareFinishLocked）绝不产生中间旧快照的多次 tabs 发射。
	// 若此处为聚焦状态或非当前标签，更应严格只有 1 次。这里检查关键字段全部同时收敛到最新快照：
	if count == 0 {
		t.Fatal("turnOk 后未发射 tabs 事件")
	}
	if count > 2 {
		t.Fatalf("turnOk 发射了过多次 tabs 事件 (%d)，预期单临界区合并后最多 1~2 次", count)
	}
	tabSnap := findTabInSnapshot(snap, id)
	if tabSnap == nil {
		t.Fatalf("tabs 事件快照缺少标签 %s", id)
	}
	if str(tabSnap, "lastServedRef") != servedRef {
		t.Fatalf("lastServedRef = %q, want %q", str(tabSnap, "lastServedRef"), servedRef)
	}
	if tabSnap.Has("claudeResumeAt") && tabSnap.Get("claudeResumeAt") != nil {
		t.Fatalf("claudeResumeAt 应该已删除, got %v", tabSnap.Get("claudeResumeAt"))
	}
	if str(tabSnap, "status") != "idle" || tabSnap.Get("finished") != true {
		t.Fatalf("status/finished 未收敛: status=%v finished=%v", tabSnap.Get("status"), tabSnap.Get("finished"))
	}

	bcasts := rec.tabsChangedPayloads()
	if len(bcasts) == 0 {
		t.Fatal("turnOk 后未收到 harness.tabsChanged 广播")
	}
	bTab := findTabInSnapshot(bcasts[len(bcasts)-1], id)
	if bTab == nil || str(bTab, "lastServedRef") != servedRef || (bTab.Has("claudeResumeAt") && bTab.Get("claudeResumeAt") != nil) {
		t.Fatalf("最终广播快照与预期不一致: %v", bTab)
	}
}

func recoverJSErrorPanic(fn func()) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := asJSError(r); !ok {
				panic(r)
			}
			panicked = true
		}
	}()
	fn()
	return false
}

func TestRequireTabPanicReleasesMutexAndHighConcurrencyInterleaving(t *testing.T) {
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	tmp := t.TempDir()
	idle := 0.0
	acc := &fakeNoteAccounts{}
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       tmp,
		LegacyDefaultCwd: tmp,
		Accounts:         acc,
		Logger:           nopLogger{},
		Ports:            nopPorts{}, // AnyFocused() == false
		IdleReclaimMs:    &idle,
	})
	defer o.Dispose()

	rec := newRecordingAppEvents(nil)
	o.AttachEvents(rec)

	// 1. 验证所有修复点在 requireTabLocked panic 时不会泄漏锁或污染广播状态机
	missing := "non-existent-tab-id"
	accID := "acc-1"
	on := true
	syncCases := []struct {
		name string
		fn   func()
	}{
		{"SetTabAccount", func() { o.SetTabAccount(missing, &accID) }},
		{"RenameTab", func() { o.RenameTab(missing, "x") }},
		{"ClearTabCarry", func() { o.ClearTabCarry(missing) }},
		{"SeedTabMessages", func() { o.SeedTabMessages(missing, nil) }},
		{"SetTabSource", func() { o.SetTabSource(missing, "local", nil) }},
		{"SetTabLongContext", func() { o.SetTabLongContext(missing, &on) }},
	}
	assertMutexFree := func(name string) {
		t.Helper()
		locked := make(chan struct{})
		go func() {
			o.mu.Lock()
			o.mu.Unlock()
			close(locked)
		}()
		select {
		case <-locked:
		case <-time.After(1 * time.Second):
			t.Fatalf("%s panic 后发生互斥锁死锁", name)
		}
	}
	for _, tc := range syncCases {
		if !recoverJSErrorPanic(tc.fn) {
			t.Fatalf("%s(%q) 应当触发 tab-not-found panic", tc.name, missing)
		}
		assertMutexFree(tc.name)
	}
	if _, err := o.ApplyTabPermissionMode(missing, "auto", PermOpts{}).Wait(); err == nil {
		t.Fatalf("ApplyTabPermissionMode(%q) 应当返回 tab-not-found 错误", missing)
	}
	assertMutexFree("ApplyTabPermissionMode")
	if _, err := o.MessageAgent(missing, "c", "a", "hi", nil, "steer").Wait(); err == nil {
		t.Fatalf("MessageAgent(%q) 应当返回 tab-not-found 错误", missing)
	}
	assertMutexFree("MessageAgent")
	waitBroadcastDrained(t, o, "after panic checks")

	// 2. 窗口失焦 + 多轮结束 + 并发 CloseTab / CancelTab / SetTabAccount / RenameTab 高并发交错
	const workers = 12
	var ids []string
	for i := 0; i < workers; i++ {
		tab := o.CreateTab(util.NewObj("backend", "claude", "source", "official"))
		ids = append(ids, str(tab, "id"))
	}
	o.SetActiveTab(ids[0])
	waitBroadcastDrained(t, o, "after initial tabs")

	var wg sync.WaitGroup
	for i, tid := range ids {
		i, tid := i, tid
		wg.Add(1)
		go func() {
			defer wg.Done()
			// 并发执行多轮失焦 finish
			for round := 0; round < 5; round++ {
				sbx := o.SandboxStatus()
				var fe *finishEffect
				o.mu.Lock()
				if cur := o.tabLocked(tid); cur != nil {
					cur.Set("status", "idle")
					fe = o.prepareFinishLocked(cur, true, fmt.Sprintf("ok-%d-%d", i, round), nil, sbx)
				}
				o.mu.Unlock()
				if fe != nil {
					fe.run(o)
				}
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 6; j++ {
				aid := fmt.Sprintf("acc-%d-%d", i, j)
				_ = recoverJSErrorPanic(func() { o.SetTabAccount(tid, &aid) })
				_ = recoverJSErrorPanic(func() { o.RenameTab(tid, fmt.Sprintf("name-%d-%d", i, j)) })
				_ = o.CancelTab(tid)
			}
		}()

		if i%2 == 1 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(time.Duration(i%3) * time.Millisecond)
				_ = recoverJSErrorPanic(func() { o.CloseTab(tid) })
			}()
		}
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("并发交错测试超时，疑似发生死锁")
	}

	waitBroadcastDrained(t, o, "after high concurrency interleaving")
	finalSnap := o.ListTabs()
	bcasts := rec.tabsChangedPayloads()
	if len(bcasts) == 0 {
		t.Fatal("并发交错后应至少收到一次广播")
	}
	if util.Stringify(bcasts[len(bcasts)-1]) != util.Stringify(finalSnap) {
		t.Fatalf("最终广播与 ListTabs 不一致:\nbcast=%s\nfinal=%s",
			util.Stringify(bcasts[len(bcasts)-1]), util.Stringify(finalSnap))
	}
}

func TestTabsListenerPanicDoesNotStallBroadcastAndFinalBroadcastMatchesListTabs(t *testing.T) {
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	tmp := t.TempDir()
	idle := 0.0
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       tmp,
		LegacyDefaultCwd: tmp,
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
	})
	defer o.Dispose()

	var slow atomic.Bool
	rec := newRecordingAppEvents(func(channel string) {
		if slow.Load() && channel == "harness.tabsChanged" {
			time.Sleep(2 * time.Millisecond)
		}
	})
	o.AttachEvents(rec)

	tab := o.CreateTab(util.NewObj("backend", "grok", "source", "local"))
	id := str(tab, "id")
	waitBroadcastDrained(t, o, "after CreateTab")

	// 1. 注册一个会 panic 的 "tabs" 监听器，验证 defer 保证广播 goroutine 仍启动并完成
	var panicked atomic.Bool
	off := o.Events().OnOff("tabs", func(any) {
		if panicked.CompareAndSwap(false, true) {
			panic("boom-tabs-listener")
		}
	})

	rec.reset()
	func() {
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("预期 tabs 监听器触发 panic")
			}
		}()
		o.RenameTab(id, "title-after-panic")
	}()
	off()

	waitBroadcastDrained(t, o, "after tabs listener panic")
	bcasts := rec.tabsChangedPayloads()
	if len(bcasts) == 0 {
		t.Fatal("tabs 监听器 panic 后未发出 harness.tabsChanged 广播")
	}
	gotTab := findTabInSnapshot(bcasts[len(bcasts)-1], id)
	if gotTab == nil || str(gotTab, "title") != "title-after-panic" {
		t.Fatalf("tabs 监听器 panic 后广播未包含新标题: %v", gotTab)
	}

	// 2. 背压下高频并发修改，验证串行循环无乱序覆盖，最后一次广播与 o.ListTabs() 严格一致
	rec.reset()
	slow.Store(true)
	for step := 0; step < 30; step++ {
		o.RenameTab(id, fmt.Sprintf("step-%d", step))
	}
	slow.Store(false)
	waitBroadcastDrained(t, o, "after rapid renames")

	finalSnap := o.ListTabs()
	bcasts = rec.tabsChangedPayloads()
	if len(bcasts) == 0 {
		t.Fatal("连续变更后未收到广播")
	}
	lastBcast := bcasts[len(bcasts)-1]
	lastTab := findTabInSnapshot(lastBcast, id)
	if lastTab == nil || str(lastTab, "title") != "step-29" {
		t.Fatalf("最后一次广播标题 = %q, want %q (可能发生了并发乱序覆盖)", str(lastTab, "title"), "step-29")
	}
	if util.Stringify(lastBcast) != util.Stringify(finalSnap) {
		t.Fatalf("最终广播与 ListTabs 严格一致性失败:\nbcast=%s\nfinal=%s",
			util.Stringify(lastBcast), util.Stringify(finalSnap))
	}
}

func TestFinishAutoTurnLockedExecutesNoteFnOutsideLock(t *testing.T) {
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	tmp := t.TempDir()
	idle := 0.0
	acc := &fakeNoteAccounts{}
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       tmp,
		LegacyDefaultCwd: tmp,
		Accounts:         acc,
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
	})
	defer o.Dispose()

	tab := o.CreateTab(util.NewObj("backend", "claude", "source", "official", "accountId", "acc-auto"))
	id := str(tab, "id")
	waitBroadcastDrained(t, o, "after CreateTab")

	live := &claudeLiveSession{
		auto: &claudeTurnWaiter{
			resolve:   func(*util.Obj) {},
			reject:    func(error) {},
			text:      "auto reply",
			events:    []*util.Obj{},
			breaks:    []float64{},
			sessionID: "auto-sess-1",
			startedAt: nowMs(),
		},
	}

	sbx := o.SandboxStatus()
	o.mu.Lock()
	ae := o.finishAutoTurnLocked(id, live, nil, false, sbx)
	// 锁内绝不能提前执行 NoteSession
	inLockNotes := acc.snapshot()
	o.mu.Unlock()

	if len(inLockNotes) != 0 {
		t.Fatalf("NoteSession 不应在持有 o.mu 时执行, got %v", inLockNotes)
	}
	if ae == nil || ae.noteFn == nil {
		t.Fatal("finishAutoTurnLocked 应保留 bindCliSessionLocked 返回的 noteFn")
	}

	ae.run(o)
	waitBroadcastDrained(t, o, "after autoTurnEffect.run")

	notes := acc.snapshot()
	if len(notes) != 1 || notes[0].kind != "claude" || notes[0].sessionID != "auto-sess-1" || notes[0].accountID != "acc-auto" {
		t.Fatalf("NoteSession 参数不符合预期: %+v", notes)
	}

	// 再验证 stopped=true 路径与 teardownActions.run(o)
	live2 := &claudeLiveSession{
		auto: &claudeTurnWaiter{
			resolve:   func(*util.Obj) {},
			reject:    func(error) {},
			text:      "stopped auto reply",
			events:    []*util.Obj{},
			breaks:    []float64{},
			sessionID: "auto-sess-2",
			startedAt: nowMs(),
		},
	}
	o.mu.Lock()
	ae2 := o.finishAutoTurnLocked(id, live2, nil, true, sbx)
	var td teardownActions
	if ae2 != nil {
		td.autoEnds = append(td.autoEnds, *ae2)
	}
	o.mu.Unlock()

	td.run(o)
	waitBroadcastDrained(t, o, "after teardownActions.run with autoEnd")

	notes = acc.snapshot()
	if len(notes) != 2 || notes[1].sessionID != "auto-sess-2" {
		t.Fatalf("stopped=true 路径未执行 noteFn: %+v", notes)
	}
}

func TestSetTabModelMergesTeardownChangedSingleFlush(t *testing.T) {
	t.Setenv("NOMI_USE_MOCK_CLI", "1")
	tmp := t.TempDir()
	idle := 0.0
	acc := &fakeNoteAccounts{}
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       tmp,
		LegacyDefaultCwd: tmp,
		Accounts:         acc,
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
	})
	defer o.Dispose()

	rec := newRecordingAppEvents(nil)
	o.AttachEvents(rec)

	tab := o.CreateTab(util.NewObj(
		"backend", "claude",
		"source", "official",
		"modelOverride", "claude-sonnet-4-5",
	))
	id := str(tab, "id")
	waitBroadcastDrained(t, o, "after CreateTab")

	var tabsEvents []*util.Obj
	var evMu sync.Mutex
	off := o.Events().OnOff("tabs", func(v any) {
		if ob, ok := v.(*util.Obj); ok {
			evMu.Lock()
			tabsEvents = append(tabsEvents, ob)
			evMu.Unlock()
		}
	})
	defer off()

	// 安装一个空闲 claude live session（reasoningEffort 与新配置不同）与 bgAgents，
	// 触发 collectTeardownClaudeLiveLocked 产生 td.changed 并与外层 changed 合并为单次发射。
	high := "high"
	o.mu.Lock()
	o.live.setClaude(id, &claudeLiveSession{
		child:           gate(nil),
		reasoningEffort: &high,
		bgTasks:         map[string]bool{},
		lastActivityAt:  nowMs(),
	})
	o.bgAgents[id] = &orderedAgents{
		ids: []string{"bg-1"},
		m:   map[string]bgAgent{"bg-1": {startedAt: nowMs()}},
	}
	o.mu.Unlock()

	rec.reset()
	o.SetTabModel(id, "claude-opus-4-5", "")
	waitBroadcastDrained(t, o, "after SetTabModel")

	evMu.Lock()
	cnt := len(tabsEvents)
	var snap *util.Obj
	if cnt > 0 {
		snap = tabsEvents[cnt-1]
	}
	evMu.Unlock()

	if cnt != 1 {
		t.Fatalf("SetTabModel 应当只触发 1 次 tabs 发射，实际 %d 次", cnt)
	}
	gotTab := findTabInSnapshot(snap, id)
	if gotTab == nil || str(gotTab, "modelOverride") != "claude-opus-4-5" {
		t.Fatalf("tabs 快照缺少新模型覆盖: %v", gotTab)
	}
	if gotTab.Has("background") || gotTab.Has("backgroundAgents") {
		t.Fatalf("tabs 快照应当已清空后台代理: %v", gotTab)
	}
}
