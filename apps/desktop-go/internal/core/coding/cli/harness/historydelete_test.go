package harness

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/claude"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestRunningSessionIdentityAndDeletion(t *testing.T) {
	for _, backend := range []string{"claude", "codex", "gemini"} {
		t.Run(backend, func(t *testing.T) {
			o := titleTestOrch(t)
			defer o.Dispose()
			withThirdPartyGateway(o, backend)
			t.Setenv("NOMI_MOCK_HOLD_PROMPT", "hold-session")
			t.Setenv("NOMI_MOCK_FIRST_TOKEN_MS", "10000")
			o.d.EnvAllow = func() []string { return []string{"NOMI_MOCK_FIRST_TOKEN_MS"} }
			o.d.CodexAppServer = true
			id := str(o.CreateTab(util.NewObj("backend", backend)), "id")
			other := str(o.CreateTab(util.NewObj("backend", backend, "cliSessionId", "unrelated")), "id")
			send := o.SendTab(id, "hold-session", nil, true)

			var sid string
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				sid = tabStr(o, id, "cliSessionId")
				if sid != "" || isSettled(send) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			var closed atomic.Bool
			if sid == "" || isSettled(send) {
				_, err := send.Wait()
				t.Fatalf("native identity must be published during the first turn: sid=%q settled=%v err=%v", sid, isSettled(send), err)
			}
			if !containsS(o.OpenSessionKeys(), backend+":"+sid) {
				t.Fatal("running session must be excluded from history")
			}
			o.mu.Lock()
			children := append([]clisdk.ChildLike{}, o.tabProcs[id]...)
			o.mu.Unlock()
			if len(children) != 1 {
				t.Fatalf("expected one tracked process, got %d", len(children))
			}
			children[0].OnClose(func(*int, string) { closed.Store(true) })
			deleted := o.CloseHistorySession(backend, sid)
			if _, err := deleted.Wait(); err != nil {
				t.Fatal(err)
			}
			_, _ = send.Wait()
			o.mu.Lock()
			procCount := len(o.tabProcs[id])
			msgCount := len(o.messages[id])
			runningCount := o.running
			o.mu.Unlock()
			if !closed.Load() || o.tab(id) != nil || o.tab(other) == nil {
				t.Fatalf("delete must wait for process exit and close only matching tab: closed=%v", closed.Load())
			}
			if containsS(o.OpenSessionKeys(), backend+":"+sid) || procCount != 0 {
				t.Fatal("deleted session still registered")
			}
			if msgCount != 0 || runningCount != 0 {
				t.Fatal("late turn completion recreated deleted messages or running state")
			}
			o.emitEvent(id, util.NewObj("type", "text-delta", "text", "late output"))
			if o.ProgressHint(id) != "" {
				t.Fatal("closed tab accepted a late event")
			}
			if _, err := os.Stat(o.messagesPath(id)); !os.IsNotExist(err) {
				t.Fatalf("deleted message file was recreated: %v", err)
			}
		})
	}
}

func TestClaudeInitDoesNotBindSubagentOrClosedSession(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	id := str(o.CreateTab(util.NewObj("backend", "claude")), "id")
	live := &claudeLiveSession{parseLine: claude.NewParser(), cwd: str(o.tab(id), "cwd")}
	o.mu.Lock()
	o.live.setClaude(id, live)
	o.mu.Unlock()
	o.onClaudeLine(id, live, `{"type":"system","subtype":"init","session_id":"subagent","parent_tool_use_id":"tool-1"}`, true)
	if str(o.tab(id), "cliSessionId") != "" {
		t.Fatal("subagent init replaced the parent session identity")
	}
	o.onClaudeLine(id, live, `{"type":"system","subtype":"init","session_id":"parent"}`, true)
	if str(o.tab(id), "cliSessionId") != "parent" {
		t.Fatal("parent init did not bind immediately")
	}
	o.mu.Lock()
	o.live.delClaude(id)
	o.mu.Unlock()
	o.CloseTab(id)
	o.onClaudeLine(id, live, `{"type":"system","subtype":"init","session_id":"late"}`, true)
	if containsS(o.OpenSessionKeys(), "claude:late") {
		t.Fatal("closed session was rebound by late output")
	}
}

// Kill requests exit; OnClose deliberately arrives later, as with a real OS process.
type delayedHistoryChild struct {
	mu             sync.Mutex
	killed         bool
	closeListeners []func(*int, string)
}

func (c *delayedHistoryChild) PID() int       { return 0 }
func (c *delayedHistoryChild) ExitCode() *int { return nil }
func (c *delayedHistoryChild) Killed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.killed
}
func (c *delayedHistoryChild) Stdin() clisdk.StdinLike { return nil }
func (c *delayedHistoryChild) OnStdout(func(string))   {}
func (c *delayedHistoryChild) OnStderr(func(string))   {}
func (c *delayedHistoryChild) OnClose(f func(*int, string)) {
	c.mu.Lock()
	c.closeListeners = append(c.closeListeners, f)
	c.mu.Unlock()
}
func (c *delayedHistoryChild) OnError(func(error)) {}
func (c *delayedHistoryChild) Kill(string) bool {
	c.mu.Lock()
	c.killed = true
	c.mu.Unlock()
	return true
}
func (c *delayedHistoryChild) exit() {
	c.mu.Lock()
	fns := append([]func(*int, string){}, c.closeListeners...)
	c.mu.Unlock()
	for _, f := range fns {
		f(nil, "SIGKILL")
	}
}

func TestConcurrentHistoryDeletionWaitsForEveryProcess(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	id := str(o.CreateTab(util.NewObj("backend", "claude", "cliSessionId", "native")), "id")
	children := []*delayedHistoryChild{{}, {}}
	for _, child := range children {
		o.trackProc(id, child)
	}
	first := o.CloseHistorySession("claude", "native")
	second := o.CloseHistorySession("claude", "native")
	if current := o.HistoryTabSession(id); current == nil || current.SessionID != "native" {
		t.Error("deletion retry by tab must retain the native identity until exit")
	}
	if isSettled(first) || isSettled(second) {
		t.Error("concurrent deletion bypassed process exit")
	}
	children[0].exit()
	if isSettled(first) || isSettled(second) {
		t.Error("must wait for all processes, not just the first")
	}
	children[1].exit()
	if current := o.HistoryTabSession(id); current == nil || current.SessionID != "native" {
		t.Error("a pending confirmation must still resolve a normally closed tab after process exit")
	}
	o.mu.Lock()
	closingLen := len(o.historyClosing)
	o.mu.Unlock()
	if !isSettled(first) || !isSettled(second) || closingLen != 0 {
		t.Error("exit did not release all deletion requests")
	}
	for _, p := range []*util.Future[struct{}]{first, second} {
		if _, err := p.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHistoryDeletionRetryAfterTimeoutStillWaitsForExit(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	id := str(o.CreateTab(util.NewObj("backend", "claude", "cliSessionId", "native")), "id")
	child := &delayedHistoryChild{}
	o.trackProc(id, child)
	first := o.closeHistorySession("claude", "native", 10*time.Millisecond)
	second := o.CloseHistorySession("claude", "native")
	if _, err := first.Wait(); err == nil {
		t.Error("expected first deletion to time out")
	}
	retry := o.CloseHistorySession("claude", "native")
	if isSettled(second) || isSettled(retry) {
		t.Error("timeout discarded the process exit barrier")
	}
	child.exit()
	o.mu.Lock()
	closingLen := len(o.historyClosing)
	o.mu.Unlock()
	if closingLen != 0 {
		t.Error("process exit must release barrier bookkeeping")
	}
	for _, p := range []*util.Future[struct{}]{second, retry} {
		if _, err := p.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOrdinaryCloseThenDeleteWaitsForExit(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	id := str(o.CreateTab(util.NewObj("backend", "claude", "cliSessionId", "native")), "id")
	child := &delayedHistoryChild{}
	o.trackProc(id, child)
	o.mu.Lock()
	o.children.Set(id, child)
	o.mu.Unlock()
	o.CloseTab(id) // The normal close action, rather than history deletion.
	if !child.Killed() {
		t.Fatal("expected close to request process termination")
	}
	deletion := o.CloseHistorySession("claude", "native")
	if isSettled(deletion) {
		t.Error("history deletion bypassed the exit barrier after ordinary tab close; the child has not emitted OnClose")
	}
	child.exit()
	if _, err := deletion.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestConfirmDeleteAfterTabClosedStillDeletesTranscript(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	home := t.TempDir()
	file := filepath.Join(home, ".claude", "projects", "work", "native.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"type":"user","sessionId":"native","message":{"role":"user","content":"test"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	id := str(o.CreateTab(util.NewObj("backend", "claude", "cliSessionId", "native")), "id")
	service := cli.NewSessionHistoryService(cli.SessionHistoryDeps{
		Home: home, HasHome: true, Env: util.NewObj(),
		TabSession: func(id string) *util.Obj { return o.HistoryTabSession(id).ToObj() },
		CloseTab: func(id string) error {
			_, err := o.CloseTabAndWait(id).Wait()
			return err
		},
		CloseSession: func(backend, sid string) error {
			_, err := o.CloseHistorySession(backend, sid).Wait()
			return err
		},
		RemovePath: os.Remove,
	})
	// The delete dialog was opened while the tab still existed. Another entry
	// point closes the tab before the user confirms the pending delete dialog.
	o.CloseTab(id)
	result, err := service.RemoveTab(id)
	if err != nil || result.Get("ok") != true {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("confirmed deletion reports success but transcript still exists: %s", file)
	}
}

func TestClosedHistoryTabIdentityCacheIsBounded(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	var first, last string
	for i := 0; i < 501; i++ {
		last = str(o.CreateTab(util.NewObj("backend", "claude", "cliSessionId", "native")), "id")
		if i == 0 {
			first = last
		}
		o.CloseTab(last)
	}
	o.mu.Lock()
	cachedLen := len(o.closedHistoryTabs.Keys())
	o.mu.Unlock()
	if cachedLen != 500 || o.HistoryTabSession(first) != nil || o.HistoryTabSession(last) == nil {
		t.Fatalf("closed tab identity cache must retain only the most recent 500 entries: len=%d first=%v last=%v", cachedLen, o.HistoryTabSession(first), o.HistoryTabSession(last))
	}
}

func TestDeleteNewTabWaitsForProcessBeforeNativeIdentity(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	id := str(o.CreateTab(util.NewObj("backend", "claude")), "id")
	child := &delayedHistoryChild{}
	o.trackProc(id, child)
	o.mu.Lock()
	o.children.Set(id, child)
	o.mu.Unlock()
	deletion := o.CloseTabAndWait(id)
	if isSettled(deletion) || !child.Killed() {
		t.Error("new session deletion must terminate and wait for its process")
	}
	child.exit()
	if _, err := deletion.Wait(); err != nil {
		t.Fatal(err)
	}
}

// CloseTab no longer goes through CancelTab: a tab paused from the agent board must
// still be thawed and dropped from the frozen list when it is closed.
func TestCloseTabThawsFrozenTab(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	id := str(o.CreateTab(util.NewObj("backend", "claude")), "id")
	o.mu.Lock()
	if o.frozen == nil {
		o.frozen = map[string]*FrozenTab{}
	}
	o.frozen[id] = &FrozenTab{}
	o.mu.Unlock()
	o.CloseTab(id)
	if _, ok := o.FrozenTabs()[id]; ok {
		t.Fatal("closed tab is still listed as frozen")
	}
}
