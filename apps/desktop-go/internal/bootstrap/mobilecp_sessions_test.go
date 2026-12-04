package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/askuser"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/projects"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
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

func (f *fakeMainchatRegistry) ApproveOption(ctx context.Context, id string, token cr.AttemptToken, approval string, allow bool, _ string) error {
	return f.Approve(ctx, id, token, approval, allow)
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

func (f *fakeMainchatRegistry) SetProject(_ context.Context, id, projectID string) error {
	return f.BindProjectIfUnset(id, projectID)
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

func TestMobilecpSessionSourceExtPaginationTraceAndChanges(t *testing.T) {
	dir := t.TempDir()
	store := convstore.New(dir)
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projs := projects.New(projects.Deps{File: filepath.Join(dir, "projects.json")})
	pv, err := projs.Create("DemoRepo", repoDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(json.RawMessage(`{"id":"c_page","name":"PagedChat","backend":"api","projectId":"`+pv.ID+`","updatedAt":200}`), []json.RawMessage{
		json.RawMessage(`{"id":"m1","role":"user","content":"one","timestamp":10}`),
		json.RawMessage(`{"id":"m2","role":"assistant","content":"two","timestamp":20,"durationMs":120,"trace":[{"type":"thinking","text":"thought"},{"type":"tool","name":"Read","status":"done","output":"ok"}]}`),
		json.RawMessage(`{"id":"m3","role":"user","content":"three","timestamp":30}`),
	}, nil); err != nil {
		t.Fatal(err)
	}
	reg := &fakeMainchatRegistry{state: cr.SessionState{Phase: cr.PhaseIdle, Backend: "api"}}
	src := newMobilecpSessionSource(store, reg, nil)
	src.SetWorkspace(projs, nil)

	before := 3
	p1, err := src.HistoryPage(context.Background(), "c:c_page", &before, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !p1.More || len(p1.Events) != 1 || p1.Events[0].ID != "m2" || p1.Events[0].Seq != 2 {
		t.Fatalf("unexpected page 1: %+v", p1)
	}
	if len(p1.Events[0].Trace) != 2 || p1.Events[0].Trace[0].Kind != "thinking" || p1.Events[0].Trace[1].Name != "Read" {
		t.Fatalf("unexpected structured trace: %+v", p1.Events[0].Trace)
	}
	if p1.Session.ProjectID != pv.ID || p1.Session.ProjectName != "DemoRepo" {
		t.Fatalf("unexpected project metadata: %+v", p1.Session)
	}

	var liveEvents []mobilecp.SourceEvent
	src.onEvent = func(_ string, ev mobilecp.SourceEvent) {
		liveEvents = append(liveEvents, ev)
	}
	src.harnessEvent("event", util.NewObj("tabId", "tab-live", "event", util.NewObj("type", "tool", "id", "t1", "name", "Bash", "detail", "go test", "status", "running")))
	if len(liveEvents) != 1 || !liveEvents[0].Message.Partial || len(liveEvents[0].Message.Trace) != 1 || liveEvents[0].Message.Trace[0].Name != "Bash" {
		t.Fatalf("unexpected live trace event: %+v", liveEvents)
	}

	ch, err := src.Changes(context.Background(), "c:c_page")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Available || ch.Project != "DemoRepo" {
		t.Fatalf("unexpected changes for non-git dir: %+v", ch)
	}
}

func TestMobilecpSessionSourceModelsAndQuotaMapping(t *testing.T) {
	store := convstore.New(t.TempDir())
	if _, err := store.Put(json.RawMessage(`{"id":"c_mod","name":"ModChat","backend":"nomi","updatedAt":300}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	var switchedOpts mainchat.SwitchOptions
	reg := &fakeMainchatRegistry{
		state: cr.SessionState{
			Phase:   cr.PhaseIdle,
			Backend: "antigravity",
			Source:  "local",
			Model:   "gemini-4-neon",
			Effort:  "xhigh",
		},
		onSwitch: func(_ string, opts mainchat.SwitchOptions) (cr.SwitchOutcome, error) {
			switchedOpts = opts
			return cr.SwitchOutcome{}, nil
		},
	}
	src := newMobilecpSessionSource(store, reg, nil)
	if _, err := store.AdoptManaged("c_mod"); err != nil {
		t.Fatal(err)
	}

	// List summary populates model and effort
	list, err := src.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("list err=%v len=%d", err, len(list))
	}
	if list[0].Model != "gemini-4-neon" || list[0].Effort != "xhigh" {
		t.Fatalf("expected summary model/effort populated, got %+v", list[0])
	}

	// SetSessionModel forwards switch and refreshes
	st, err := src.SetSessionModel(context.Background(), mobilecp.SetSessionModelReq{
		SessionID: "c:c_mod",
		Model:     "gemini-4-neon",
		Effort:    "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if switchedOpts.Backend != "antigravity" || switchedOpts.Model != "gemini-4-neon" || switchedOpts.Effort != "high" {
		t.Fatalf("unexpected switch opts: %+v", switchedOpts)
	}
	if st.Backend != "antigravity" {
		t.Fatalf("unexpected returned model state: %+v", st)
	}

	// mapQuotaEntries preserves subscription tools and windows while dropping non-subscription entries
	wMin := 300.0
	resAt := 1796400000000.0
	exp := false
	mapped := mapQuotaEntries([]usage.QuotaEntry{
		{
			ID:     "antigravity",
			Label:  "Antigravity CLI",
			Status: "ok",
			Plan:   "Pro",
			Auth:   "subscription",
			Windows: []usage.QuotaWindow{
				{ID: "gemini-5h", UsedPercent: 20, WindowMinutes: &wMin, ResetAt: &resAt, Expired: &exp},
				{ID: "3p-5h", UsedPercent: 5, WindowMinutes: &wMin, ResetAt: &resAt, Expired: &exp},
			},
		},
		{ID: "dsh", Label: "dsh", Status: "api"},
		{ID: "nomi", Label: "Nomi", Status: "api"},
	})
	if len(mapped) != 1 || mapped[0].ID != "antigravity" || mapped[0].Plan != "Pro" || len(mapped[0].Windows) != 2 {
		t.Fatalf("unexpected mapped quotas: %+v", mapped)
	}
	if mapped[0].Windows[0].ID != "gemini-5h" || mapped[0].Windows[0].UsedPercent != 20 {
		t.Fatalf("unexpected mapped window: %+v", mapped[0].Windows[0])
	}
}

func TestMobilecpAskUserAndGatewayModelsAndWorkspaceDirs(t *testing.T) {
	ud := t.TempDir()
	store := convstore.New(ud)
	if _, err := store.Put(json.RawMessage(`{"id":"c_ask","name":"AskChat","backend":"nomi","updatedAt":500}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AdoptManaged("c_ask"); err != nil {
		t.Fatal(err)
	}

	// 1. 构造真实 gwstore：供应商与模型均省略 enabled 字段（默认启用），验证可正确列出并切换
	gw := gwstore.NewServiceForUserData(ud, nil, nil)
	port := 0
	gw.AttachRuntime(gwstore.RuntimeDeps{Root: filepath.Join(ud, "gateway"), Port: &port, Lazy: true, Env: map[string]string{}})
	if err := gw.Init(); err != nil {
		t.Fatal(err)
	}
	_, err := gw.UpsertProvider(util.NewObj(
		"name", "DeepSeek",
		"presetId", "deepseek",
		"urls", util.NewObj("chat", "https://api.deepseek.com/v1"),
		"newKeys", []any{util.NewObj("value", "sk-testkey-123456789")},
		"models", []any{
			util.NewObj("id", "deepseek-v4.1-flash", "label", "deepseek-v4.1-flash"),
			util.NewObj("id", "deepseek-disabled", "label", "Disabled Model", "enabled", false),
		},
	))
	if err != nil {
		t.Fatal(err)
	}
	// 清空 models[0] 上 upsertProvider 可能写入的默认值模拟老配置文件：直接传无 enabled 的 env/模型测试
	provs := gw.Store.Providers()
	if len(provs) == 1 {
		if rawObj, ok := provs[0].(*util.Obj); ok && rawObj != nil {
			p0 := rawObj.Clone()
			p0.Delete("enabled")
			if ms, ok := p0.Get("models").([]any); ok && len(ms) >= 1 {
				if mo, ok2 := ms[0].(*util.Obj); ok2 && mo != nil {
					m0 := mo.Clone()
					m0.Delete("enabled")
					ms[0] = m0
					p0.Set("models", ms)
				}
			}
			gw.Store.UpsertProvider(p0)
			_ = gw.Store.Save()
		}
	}

	reg := &fakeMainchatRegistry{
		state: cr.SessionState{Phase: cr.PhaseRunning, Backend: "api"},
	}
	projs := projects.New(projects.Deps{File: filepath.Join(ud, "projects.json")})
	src := newMobilecpSessionSource(store, reg, nil)
	src.SetWorkspace(projs, nil)
	src.SetModelsAndQuota(gw, nil, nil)

	var events []mobilecp.SourceEvent
	src.onEvent = func(_ string, ev mobilecp.SourceEvent) {
		events = append(events, ev)
	}
	broker := askuser.New(askuser.Options{
		Changed: src.syncAskQuestions,
	})
	src.SetAskAndWorkspaceGuard(broker, nil, nil)

	// 验证 gwstore 缺省 enabled 字段的可用模型可被列出，且即使会话 running 中也可切换 API 模型
	cat, err := src.ModelCatalog(context.Background(), mobilecp.SessionModelCatalogReq{SessionID: "c:c_ask"})
	if err != nil {
		t.Fatal(err)
	}
	if !cat.State.CanSwitchModel || len(cat.Models) != 1 || !strings.HasSuffix(cat.Models[0].ID, "/deepseek-v4.1-flash") {
		t.Fatalf("expected 1 enabled gateway model when enabled is nil, got canSwitch=%v models=%+v", cat.State.CanSwitchModel, cat.Models)
	}
	st, err := src.SetSessionModel(context.Background(), mobilecp.SetSessionModelReq{
		SessionID: "c:c_ask",
		Model:     cat.Models[0].ID,
	})
	if err != nil || st.Model != cat.Models[0].ID {
		t.Fatalf("expected API model switch to succeed even during active turn, err=%v st=%+v", err, st)
	}

	// 2. AskUser 问题卡触发与作答闭环
	ansCh := make(chan askuser.Result, 1)
	go func() {
		res, _ := broker.Ask(context.Background(), "c_ask", []askuser.Question{{
			ID:     "city",
			Prompt: "想查哪个城市的天气？",
			Header: "地点",
			Options: []askuser.Option{
				{ID: "a", Label: "北京"},
				{ID: "b", Label: "上海"},
			},
		}})
		ansCh <- res
	}()

	// 等待问题挂起
	var qID string
	for i := 0; i < 100; i++ {
		if qs := broker.Pending(); len(qs) == 1 {
			qID = qs[0].ID
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if qID == "" {
		t.Fatal("timed out waiting for askBroker question")
	}
	hist, err := src.History(context.Background(), "c:c_ask")
	if err != nil {
		t.Fatal(err)
	}
	if hist.Session.Status != mobilecp.StatusWaitingApproval || len(hist.Questions) != 1 || hist.Questions[0].ID != qID {
		t.Fatalf("expected waitingApproval and 1 question in history, got status=%q qs=%+v", hist.Session.Status, hist.Questions)
	}
	if err := src.AnswerQuestion(context.Background(), mobilecp.AnswerQuestionReq{
		SessionID:  "c:c_ask",
		QuestionID: qID,
		Action:     "answer",
		Answers:    []mobilecp.QuestionAnswerPick{{QuestionID: "city", Selected: []string{"b"}}},
		Details:    "顺带看明天的",
	}); err != nil {
		t.Fatal(err)
	}
	gotRes := <-ansCh
	if gotRes.Action != askuser.ActionAnswer || len(gotRes.Answers) != 1 || gotRes.Answers[0].Selected[0] != "b" {
		t.Fatalf("unexpected Ask result: %+v", gotRes)
	}
	sawQuestion, sawResolved := false, false
	for _, ev := range events {
		if ev.Type == mobilecp.EventQuestion && ev.Question.ID == qID {
			sawQuestion = true
		}
		if ev.Type == mobilecp.EventQuestionDone && ev.Question.ID == qID {
			sawResolved = true
		}
	}
	if !sawQuestion || !sawResolved {
		t.Fatalf("expected session.question & resolved events, got=%+v", events)
	}

	// 3. 工作区目录浏览（过滤隐藏与受保护目录）与选中项目
	wsRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(wsRoot, "repo-alpha", ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(wsRoot, ".ssh"), 0o755)
	_ = os.MkdirAll(filepath.Join(wsRoot, ".hidden-dir"), 0o755)

	dirs, err := src.ListWorkspaceDirs(context.Background(), wsRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs.Entries) != 1 || dirs.Entries[0].Name != "repo-alpha" || !dirs.Entries[0].IsGit {
		t.Fatalf("expected only repo-alpha git dir, got %+v", dirs.Entries)
	}
	if _, err := src.ListWorkspaceDirs(context.Background(), filepath.Join(wsRoot, ".ssh")); err == nil {
		t.Fatal("expected protected .ssh path to be rejected")
	}
	picked, err := src.PickWorkspaceDir(context.Background(), filepath.Join(wsRoot, "repo-alpha"), "")
	if err != nil || picked.Name != "repo-alpha" {
		t.Fatalf("PickWorkspaceDir err=%v picked=%+v", err, picked)
	}
	if _, err := src.SetSessionProject(context.Background(), "c:c_ask", picked.ID); err != nil {
		t.Fatal(err)
	}
}

func TestReduceTraceItemsMergesStartDoneAndSettlesHistory(t *testing.T) {
	raw := json.RawMessage(`{
		"id": "m_trace",
		"role": "assistant",
		"content": "完成审查",
		"timestamp": 1000,
		"durationMs": 5000,
		"trace": [
			{"type":"thinking","text":"先读文件","at":100},
			{"type":"thinking","text":"再跑测试","at":120},
			{"type":"thinking","text":"子代理思考","parentId":"sub1","at":130},
			{"type":"agent-text","agent":"reviewer","text":"内部文本"},
			{"type":"tool","id":"call_1","name":"workspace_run","detail":"go test","status":"start","at":200},
			{"type":"tool","id":"call_1","name":"workspace_run","detail":"go test","status":"done","output":"ok","endedAt":450},
			{"type":"tool","id":"call_2","name":"delegate_followup","detail":"check","status":"start","at":500},
			{"type":"tool","id":"call_2","name":"delegate_followup","detail":"check","status":"error","output":"denied","endedAt":600},
			{"type":"tool","id":"call_3","name":"plan_update","detail":"step 1","status":"start","at":700}
		]
	}`)
	msg := convStoredMessage("cid1", 0, raw)
	if len(msg.Trace) != 4 {
		t.Fatalf("expected 4 reduced items (1 merged thinking + 3 tools), got %d: %+v", len(msg.Trace), msg.Trace)
	}
	if msg.Trace[0].Kind != "thinking" || !strings.Contains(msg.Trace[0].Detail, "先读文件") || !strings.Contains(msg.Trace[0].Detail, "再跑测试") {
		t.Fatalf("expected merged thinking, got %+v", msg.Trace[0])
	}
	if msg.Trace[1].Status != "done" || msg.Trace[1].DurationMs != 250 || msg.Trace[1].Output != "ok" {
		t.Fatalf("expected merged workspace_run done 250ms, got %+v", msg.Trace[1])
	}
	if msg.Trace[2].Status != "error" || msg.Trace[2].DurationMs != 100 {
		t.Fatalf("expected merged delegate_followup error 100ms, got %+v", msg.Trace[2])
	}
	if msg.Trace[3].Status != "done" {
		t.Fatalf("expected unsettled start in finished turn to settle as done, got %+v", msg.Trace[3])
	}
}
