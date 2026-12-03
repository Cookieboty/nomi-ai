package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/projects"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type fakeMainchatRegistry struct {
	state      cr.SessionState
	err        error
	choices    []mainchat.RuntimeChoice
	adoptErr   error
	switchErr  error
	resolveErr error
	bindErr    error

	onSend    func(id string, req cr.Request, expected uint64) (cr.AttemptToken, error)
	onAdopt   func(id, name string, confirm bool, opts mainchat.SwitchOptions) error
	onSwitch  func(id string, opts mainchat.SwitchOptions) (cr.SwitchOutcome, error)
	onResolve func(id, decision string, confirm bool, expected *uint64) error
	onBind    func(id, projectID string) error
}

func (f *fakeMainchatRegistry) State(string) (cr.SessionState, error) {
	return f.state, f.err
}

func (f *fakeMainchatRegistry) Send(_ context.Context, id string, req cr.Request, expected uint64) (cr.AttemptToken, error) {
	if f.onSend != nil {
		return f.onSend(id, req, expected)
	}
	return cr.AttemptToken{}, f.err
}

func (f *fakeMainchatRegistry) Cancel(context.Context, string) (cr.CancelResult, error) {
	return cr.CancelResult{}, nil
}

func (f *fakeMainchatRegistry) CancelTurn(context.Context, string, string, uint64) (cr.CancelResult, error) {
	return cr.CancelResult{}, nil
}

func (f *fakeMainchatRegistry) Approve(context.Context, string, cr.AttemptToken, string, bool) error {
	return nil
}

func (f *fakeMainchatRegistry) Choices(string) []mainchat.RuntimeChoice {
	return f.choices
}

func (f *fakeMainchatRegistry) AdoptWithOptions(id, name string, confirm bool, opts mainchat.SwitchOptions) error {
	if f.onAdopt != nil {
		return f.onAdopt(id, name, confirm, opts)
	}
	return f.adoptErr
}

func (f *fakeMainchatRegistry) Switch(_ context.Context, id string, opts mainchat.SwitchOptions) (cr.SwitchOutcome, error) {
	if f.onSwitch != nil {
		return f.onSwitch(id, opts)
	}
	return cr.SwitchOutcome{}, f.switchErr
}

func (f *fakeMainchatRegistry) Resolve(id, decision string, confirm bool, expected *uint64) error {
	if f.onResolve != nil {
		return f.onResolve(id, decision, confirm, expected)
	}
	return f.resolveErr
}

func (f *fakeMainchatRegistry) BindProjectIfUnset(id, projectID string) error {
	if f.onBind != nil {
		return f.onBind(id, projectID)
	}
	return f.bindErr
}

func TestMobilecpSessionSourceFirstMessageAndPartialDedup(t *testing.T) {
	store := convstore.New(t.TempDir())
	if _, err := store.Put(json.RawMessage(`{"id":"c1","name":"Chat 1","backend":"nomi","updatedAt":100}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	reg := &fakeMainchatRegistry{
		state: cr.SessionState{Phase: cr.PhaseRunning, Backend: "claude", Partial: "half"},
	}
	src := newMobilecpSessionSource(store, reg, nil)
	var got []mobilecp.SourceEvent
	src.onEvent = func(_ string, ev mobilecp.SourceEvent) {
		got = append(got, ev)
	}

	// 打开空会话拉取历史：初始化 seenInit["c:c1"]
	h, err := src.History(context.Background(), "c:c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Events) != 1 || !h.Events[0].Partial {
		t.Fatalf("expected 1 partial event in history, got %+v", h.Events)
	}

	// 写入第一条完整消息，emitConvSnapshot 必须立即发出，不被 first=true 跳过
	if err := store.Append(convstore.AppendInput{
		ID:       "c1",
		Messages: []json.RawMessage{json.RawMessage(`{"id":"m1","role":"user","content":"hello","timestamp":101}`)},
	}); err != nil {
		t.Fatal(err)
	}
	src.emitConvSnapshot("c:c1")
	src.emitConvSnapshot("c:c1") // 第二次相同 Partial 不重复发出

	var msgCount, partialCount int
	for _, ev := range got {
		if ev.Type == mobilecp.EventMessage {
			if ev.Message.Partial {
				partialCount++
			} else if ev.Message.ID == "m1" {
				msgCount++
			}
		}
	}
	if msgCount != 1 {
		t.Fatalf("first message count = %d, want 1", msgCount)
	}
	if partialCount != 1 {
		t.Fatalf("partial event count = %d, want 1 (dedup failed)", partialCount)
	}

	// 回合结束后即便 rt.Partial 仍残留文本，也不再输出带光标的 partial 消息
	reg.state.Phase = cr.PhaseCompleted
	got = nil
	src.emitConvSnapshot("c:c1")
	for _, ev := range got {
		if ev.Type == mobilecp.EventMessage && ev.Message.Partial {
			t.Fatalf("completed phase must not emit partial message: %+v", ev)
		}
	}
	hDone, err := src.History(context.Background(), "c:c1")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range hDone.Events {
		if m.Partial {
			t.Fatalf("completed phase history must not include partial message: %+v", m)
		}
	}
}

func TestMobilecpSessionSourceSendUnmanagedAutoAdoptAndBlocked(t *testing.T) {
	store := convstore.New(t.TempDir())
	if _, err := store.Put(json.RawMessage(`{"id":"c2","name":"API Chat","backend":"nomi","updatedAt":100}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	reg := &fakeMainchatRegistry{err: os.ErrNotExist}
	adopted := false
	sentText := ""
	reg.onAdopt = func(id, name string, confirm bool, _ mainchat.SwitchOptions) error {
		if id != "c2" || name != "api" || !confirm {
			t.Fatalf("unexpected adopt args: id=%s name=%s confirm=%v", id, name, confirm)
		}
		adopted = true
		reg.err = nil
		reg.state = cr.SessionState{Phase: cr.PhaseIdle, Backend: "api", Generation: 1}
		return nil
	}
	reg.onSend = func(_ string, req cr.Request, expected uint64) (cr.AttemptToken, error) {
		sentText = req.Text
		if expected != 1 {
			t.Fatalf("expected generation 1, got %d", expected)
		}
		return cr.AttemptToken{}, nil
	}
	src := newMobilecpSessionSource(store, reg, nil)
	if err := src.Send(context.Background(), "c:c2", "hi"); err != nil {
		t.Fatalf("expected auto-adopt send to succeed, got %v", err)
	}
	if !adopted || sentText != "hi" {
		t.Fatalf("adopted=%v sentText=%q", adopted, sentText)
	}

	// 当迁移被阻止时，应返回可读的 UNAVAILABLE
	regBlocked := &fakeMainchatRegistry{err: os.ErrNotExist, adoptErr: convstore.ErrMigrationBlocked}
	srcBlocked := newMobilecpSessionSource(store, regBlocked, nil)
	err := srcBlocked.Send(context.Background(), "c:c2", "hi")
	var pe *mobilecp.Error
	if !errors.As(err, &pe) || pe.Code != mobilecp.CodeUnavailable {
		t.Fatalf("expected UNAVAILABLE error when migration blocked, got %v", err)
	}
}

func TestMobilecpSessionSourceAutoAbandonAndStaleRetry(t *testing.T) {
	store := convstore.New(t.TempDir())
	if _, err := store.Put(json.RawMessage(`{"id":"c3","name":"Managed","backend":"nomi","updatedAt":100}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	reg := &fakeMainchatRegistry{
		state: cr.SessionState{Phase: cr.PhaseFailed, Backend: "claude", Generation: 2},
	}
	resolved := false
	switched := false
	attempts := 0
	reg.onResolve = func(_ string, decision string, confirm bool, _ *uint64) error {
		if decision == "abandon" && confirm {
			resolved = true
			reg.state.Phase = cr.PhaseIdle
			reg.state.Generation = 3
		}
		return nil
	}
	reg.onSwitch = func(_ string, opts mainchat.SwitchOptions) (cr.SwitchOutcome, error) {
		switched = opts.Confirm && opts.Backend == "claude"
		reg.state.Generation = 4
		return cr.SwitchOutcome{}, nil
	}
	reg.onSend = func(_ string, _ cr.Request, expected uint64) (cr.AttemptToken, error) {
		attempts++
		if attempts == 1 {
			if expected != 3 {
				t.Fatalf("first send expected gen 3 after abandon, got %d", expected)
			}
			return cr.AttemptToken{}, cr.ErrStaleBinding
		}
		if expected != 4 {
			t.Fatalf("retry send expected gen 4 after switch, got %d", expected)
		}
		return cr.AttemptToken{}, nil
	}
	src := newMobilecpSessionSource(store, reg, nil)
	if err := src.Send(context.Background(), "c:c3", "retry please"); err != nil {
		t.Fatalf("expected send to recover and succeed, got %v", err)
	}
	if !resolved || !switched || attempts != 2 {
		t.Fatalf("resolved=%v switched=%v attempts=%d", resolved, switched, attempts)
	}
}

func TestMobilecpSessionSourceRuntimesSwitchAndCreate(t *testing.T) {
	dir := t.TempDir()
	store := convstore.New(dir)
	workDir := filepath.Join(dir, "proj")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projs := projects.New(projects.Deps{File: filepath.Join(dir, "projects.json")})
	pv, err := projs.Create("MyRepo", workDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(json.RawMessage(`{"id":"c4","name":"Switchable","backend":"nomi","updatedAt":100}`),
		[]json.RawMessage{json.RawMessage(`{"id":"m1","role":"user","content":"hi","timestamp":100}`)}, nil); err != nil {
		t.Fatal(err)
	}
	reg := &fakeMainchatRegistry{
		err: os.ErrNotExist,
		choices: []mainchat.RuntimeChoice{
			{ID: "api", Available: true, Status: "ready"},
			{ID: "claude", Available: false, RequiresProject: true, Status: "no-project"},
			{ID: "antigravity", Available: true, RequiresProject: true, Status: "ready"},
		},
	}
	var adoptedBackend string
	reg.onAdopt = func(id, name string, confirm bool, _ mainchat.SwitchOptions) error {
		adoptedBackend = name
		reg.err = nil
		reg.state = cr.SessionState{Phase: cr.PhaseIdle, Backend: name, Generation: 1}
		return nil
	}
	src := newMobilecpSessionSource(store, reg, nil)
	src.SetWorkspace(projs, nil)

	// 当运行时正在忙碌时，Runtimes 应标记不可切换
	regBusy := &fakeMainchatRegistry{
		state:   cr.SessionState{Phase: cr.PhaseRunning, Backend: "claude"},
		choices: reg.choices,
	}
	srcBusy := newMobilecpSessionSource(store, regBusy, nil)
	srcBusy.SetWorkspace(projs, nil)
	busyInfo, err := srcBusy.Runtimes(context.Background(), "c:c4")
	if err != nil {
		t.Fatal(err)
	}
	if busyInfo.CanSwitch || busyInfo.LockReason == "" {
		t.Fatalf("expected busy session CanSwitch=false, got %+v", busyInfo)
	}

	rtInfo, err := src.Runtimes(context.Background(), "c:c4")
	if err != nil {
		t.Fatal(err)
	}
	if !rtInfo.CanSwitch || len(rtInfo.Projects) != 1 || rtInfo.Projects[0].ID != pv.ID {
		t.Fatalf("unexpected runtimes info: %+v", rtInfo)
	}

	// 切换到需要项目的 claude：只有 1 个项目时自动绑定并接管
	sum, err := src.SwitchRuntime(context.Background(), "c:c4", "claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Backend != "claude" || adoptedBackend != "claude" {
		t.Fatalf("unexpected switched summary: %+v (adopted=%s)", sum, adoptedBackend)
	}
	metaRaw, ok, _ := store.ConversationMeta("c4")
	if !ok {
		t.Fatal("missing c4 meta")
	}
	if decodeMeta(metaRaw).ProjectID != pv.ID {
		t.Fatalf("expected projectId %s bound on c4, got %s", pv.ID, string(metaRaw))
	}

	// 新建 antigravity 会话
	created, err := src.CreateSession(context.Background(), "antigravity", pv.ID, "New Agy")
	if err != nil {
		t.Fatal(err)
	}
	if created.Backend != "antigravity" || created.Title != "New Agy" {
		t.Fatalf("unexpected created summary: %+v", created)
	}
}

func TestMobilecpSessionSourceHarnessDeltaAndSafeRecover(t *testing.T) {
	src := newMobilecpSessionSource(nil, nil, nil)
	var got []mobilecp.SourceEvent
	src.onEvent = func(_ string, ev mobilecp.SourceEvent) {
		got = append(got, ev)
	}
	ev := util.NewObj("tabId", "tab-1", "event", util.NewObj("type", "text-delta", "text", "hel"))
	src.harnessEvent("event", ev)
	ev2 := util.NewObj("tabId", "tab-1", "event", util.NewObj("type", "text-delta", "text", "lo"))
	src.harnessEvent("event", ev2)

	if len(got) != 2 || got[1].Message.Text != "hello" || !got[1].Message.Partial {
		t.Fatalf("unexpected delta events: %+v", got)
	}
	if err := callOrchSafe(func() { panic("boom") }); err == nil {
		t.Fatal("callOrchSafe must catch panics")
	}
}
