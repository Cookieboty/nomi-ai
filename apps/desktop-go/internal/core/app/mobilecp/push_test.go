package mobilecp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNtfy：记下收到的推送（方法、路径、头、正文）
type fakeNtfy struct {
	mu     sync.Mutex
	got    []ntfyReq
	status int
}

type ntfyReq struct {
	Method, Path, Body, Title, Priority, Tags, Auth, Click string
}

func startNtfy(t *testing.T) (*fakeNtfy, *httptest.Server) {
	t.Helper()
	f := &fakeNtfy{status: http.StatusOK}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.got = append(f.got, ntfyReq{r.Method, r.URL.Path, string(b), r.Header.Get("Title"), r.Header.Get("Priority"), r.Header.Get("Tags"), r.Header.Get("Authorization"), r.Header.Get("Click")})
		st := f.status
		f.mu.Unlock()
		w.WriteHeader(st)
	}))
	t.Cleanup(hs.Close)
	return f, hs
}

func (f *fakeNtfy) reqs() []ntfyReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ntfyReq(nil), f.got...)
}

func TestCleanPushURL(t *testing.T) {
	ok := map[string]string{
		"":                                   "",
		"https://ntfy.sh/nomi-abc_123":       "https://ntfy.sh/nomi-abc_123",
		" HTTPS://Ntfy.Example.com:8443/t/ ": "https://ntfy.example.com:8443/t",
		"http://127.0.0.1:2586/mytopic":      "http://127.0.0.1:2586/mytopic",
		"http://localhost/mytopic":           "http://localhost/mytopic",
	}
	for in, want := range ok {
		got, err := CleanPushURL(in)
		if err != nil || got != want {
			t.Errorf("CleanPushURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"http://ntfy.example.com/t", "https://ntfy.example.com", "https://ntfy.example.com/",
		"https://ntfy.example.com/a/b", "https://u:p@ntfy.example.com/t", "https://ntfy.example.com/t?x=1",
		"https://ntfy.example.com/t#f", "wss://ntfy.example.com/t", "ntfy.example.com/t", "https://ntfy.example.com/t%20x",
	} {
		if _, err := CleanPushURL(in); !errors.Is(err, ErrPushURL) {
			t.Errorf("CleanPushURL(%q) err = %v, want ErrPushURL", in, err)
		}
	}
}

func TestPushDefaultOffAndSettings(t *testing.T) {
	s, _ := newTestService(t, true)
	if st := s.State().Push; st.Enabled || st.URL != "" || st.HasToken || st.LastSentAt != 0 || st.LastError != "" {
		t.Fatalf("default push = %+v, want off", st)
	}
	if err := s.SetPush(true, "", nil); !errors.Is(err, ErrPushNeedsURL) {
		t.Fatalf("enable without url: %v", err)
	}
	if err := s.SetPush(true, "http://ntfy.example.com/t", nil); !errors.Is(err, ErrPushURL) {
		t.Fatalf("enable with http url: %v", err)
	}
	bad := "has space"
	if err := s.SetPush(true, "https://ntfy.example.com/t", &bad); !errors.Is(err, ErrPushToken) {
		t.Fatalf("bad token: %v", err)
	}
	tok := "tk_secret123"
	if err := s.SetPush(true, "https://Ntfy.Example.com/nomi", &tok); err != nil {
		t.Fatal(err)
	}
	st := s.State().Push
	if !st.Enabled || st.URL != "https://ntfy.example.com/nomi" || !st.HasToken {
		t.Fatalf("push = %+v", st)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(s.dir), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), tok) || !strings.Contains(string(raw), `"push"`) {
		t.Fatalf("settings.json = %s", raw)
	}
	// 重启后照旧
	again := New(Options{UserData: filepath.Dir(s.dir), SettingsFile: filepath.Join(filepath.Dir(s.dir), "settings.json")})
	if st := again.PushState(); !st.Enabled || st.URL != "https://ntfy.example.com/nomi" {
		t.Fatalf("push after restart = %+v", st)
	}
	empty := ""
	if err := s.SetPush(false, "", &empty); err != nil {
		t.Fatal(err)
	}
	if st := s.State().Push; st.Enabled || st.HasToken || st.URL != "" {
		t.Fatalf("push after clearing = %+v", st)
	}
}

// pushReady：允许手机连接 + 一台已配对的手机 + 推送打开（指向假 ntfy）
func pushReady(t *testing.T) (*Service, *fakeClock, *fakeNtfy) {
	t.Helper()
	f, hs := startNtfy(t)
	s, clk := newTestService(t, true)
	startService(t, s)
	pair(t, s, decodeSecret(t, s))
	tok := "tk_1"
	if err := s.SetPush(true, hs.URL+"/nomi-topic", &tok); err != nil {
		t.Fatal(err)
	}
	return s, clk, f
}

// 批准卡与「这一轮完成了」各推一次；正文是固定提示，不带任何会话内容。
func TestPushOnApprovalAndTurnDoneWithoutContent(t *testing.T) {
	s, clk, f := pushReady(t)
	const secretText = "rm -rf ~/secret-project"
	s.SourceEvent("c:chat1", SourceEvent{Type: EventMessage, Message: HistoryMessage{ID: "m1", Role: "assistant", Text: secretText}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Title: "Secret project", Status: StatusRunning}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "ap1", Kind: "tool", Summary: secretText, Tool: "bash"}})
	s.waitPushes()
	got := f.reqs()
	if len(got) != 1 {
		t.Fatalf("pushes after one approval = %+v", got)
	}
	r := got[0]
	if r.Click != "nomi-phone://needs-you" {
		t.Fatalf("approval click = %q", r.Click)
	}
	if r.Method != http.MethodPost || r.Path != "/nomi-topic" || r.Priority != "4" || r.Title != "Nomi" || r.Auth != "Bearer tk_1" {
		t.Fatalf("approval push = %+v", r)
	}
	if !strings.Contains(r.Body, "批准") {
		t.Fatalf("approval push body = %q", r.Body)
	}
	// 同一张卡再来一次：不再推
	clk.Advance(10 * time.Second)
	s.SourceEvent("c:chat1", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "ap1", Summary: secretText}})
	s.waitPushes()
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("duplicate approval pushed again (%d)", n)
	}
	// running → idle：这一轮完成了
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Title: "Secret project", Status: StatusRunning}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Title: "Secret project", Status: StatusIdle}})
	s.waitPushes()
	got = f.reqs()
	if len(got) != 2 || !strings.Contains(got[1].Body, "完成") || got[1].Priority != "3" || got[1].Click != "nomi-phone://open" {
		t.Fatalf("turn-done push = %+v", got)
	}
	// 60 秒内同一会话再完成一轮：不推；过了 60 秒再推
	clk.Advance(10 * time.Second)
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Status: StatusRunning}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Status: StatusIdle}})
	s.waitPushes()
	if n := len(f.reqs()); n != 2 {
		t.Fatalf("turn-done within 60s pushed (%d)", n)
	}
	clk.Advance(61 * time.Second)
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Status: StatusRunning}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Status: StatusIdle}})
	s.waitPushes()
	if n := len(f.reqs()); n != 3 {
		t.Fatalf("turn-done after 60s not pushed (%d)", n)
	}
	// 推送里没有任何会话内容（标题 / 消息 / 工具 / 会话 id）
	for _, r := range f.reqs() {
		all := r.Body + r.Title + r.Tags + r.Path + r.Click
		for _, leak := range []string{secretText, "secret-project", "Secret project", "bash", "c:chat1", "chat1", "ap1"} {
			if strings.Contains(all, leak) {
				t.Fatalf("push leaks %q: %+v", leak, r)
			}
		}
	}
	if st := s.State().Push; st.LastSentAt == 0 || st.LastError != "" {
		t.Fatalf("push state = %+v", st)
	}
}

// 任意两次推送至少隔 5 秒；推送关着 / 允许手机连接关着 / 没有已配对的手机：都不推。
func TestPushGating(t *testing.T) {
	s, clk, f := pushReady(t)
	s.SourceEvent("c:a", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "1"}})
	s.SourceEvent("c:b", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "2"}})
	s.waitPushes()
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("two approvals within 5s pushed %d times", n)
	}
	clk.Advance(6 * time.Second)
	if err := s.SetPush(false, s.PushState().URL, nil); err != nil {
		t.Fatal(err)
	}
	s.SourceEvent("c:a", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "3"}})
	s.waitPushes()
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("pushed with push off (%d)", n)
	}
	if err := s.SetPush(true, s.PushState().URL, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAllowPhone(false); err != nil {
		t.Fatal(err)
	}
	s.SourceEvent("c:a", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "4"}})
	s.waitPushes()
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("pushed with allowPhone off (%d)", n)
	}
	if err := s.SetAllowPhone(true); err != nil {
		t.Fatal(err)
	}
	for _, d := range s.devices.list() {
		if err := s.RevokeDevice(d.ID); err != nil {
			t.Fatal(err)
		}
	}
	s.SourceEvent("c:a", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "5"}})
	s.waitPushes()
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("pushed with no paired phone (%d)", n)
	}
}

// 测试推送：成功记下时间；ntfy 拒绝时报错误类别（不含对端文本）；推送关着时报 ErrPushOff。
func TestTestPush(t *testing.T) {
	s, _, f := pushReady(t)
	if err := s.TestPush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.reqs(); len(got) != 1 || !strings.Contains(got[0].Body, "测试") {
		t.Fatalf("test push = %+v", got)
	}
	f.mu.Lock()
	f.status = http.StatusUnauthorized
	f.mu.Unlock()
	if err := s.TestPush(context.Background()); err == nil {
		t.Fatal("test push to a 401 succeeded")
	}
	if st := s.State().Push; st.LastError != "http 401" {
		t.Fatalf("push state after 401 = %+v", st)
	}
	if err := s.SetPush(false, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.TestPush(context.Background()); !errors.Is(err, ErrPushOff) {
		t.Fatalf("test push with push off = %v", err)
	}
}

// 有手机正订阅着这个会话：页面里已经看到了，不推；别的会话照推。
func TestPushSkipsSessionAPhoneIsWatching(t *testing.T) {
	f, hs := startNtfy(t)
	s, _, _, token := newSessionService(t)
	if err := s.SetPush(true, hs.URL+"/nomi-topic", nil); err != nil {
		t.Fatal(err)
	}
	c, _ := dial(t, s, token, "")
	if _, code := call(t, c, "1", "sessions.subscribe", map[string]any{"sessionId": "c:chat1"}); code != "" {
		t.Fatalf("subscribe: %s", code)
	}
	if !s.phoneWatching("c:chat1") || s.phoneWatching("t:tab1") {
		t.Fatal("phoneWatching does not follow the subscription")
	}
	s.SourceEvent("c:chat1", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "w1"}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Status: StatusRunning}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Status: StatusIdle}})
	s.waitPushes()
	if n := len(f.reqs()); n != 0 {
		t.Fatalf("pushed %d times for the session a phone is watching", n)
	}
	s.SourceEvent("t:tab1", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "w2"}})
	s.waitPushes()
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("pushes for an unwatched session = %d, want 1", n)
	}
	// 手机断开后就不再算「看着」
	_ = c.CloseNow()
	waitFor(t, "the phone to stop watching", func() bool { return !s.phoneWatching("c:chat1") })
}

// 默认配置下（未配置 ntfy），电脑侧仍应将 session.update 与 session.reminder（待审批/一轮完成）
// 实时发送给未订阅该会话的在线手机；正在查看该会话的连接只收订阅流而不重复收提醒。
func TestDefaultDesktopForwardsRemindersAndUpdates(t *testing.T) {
	s, _, _, tokWatching := newSessionService(t)
	tokHome := pairToken(t, s)

	watching, _ := dial(t, s, tokWatching, "")
	if _, code := call(t, watching, "sub1", "sessions.subscribe", map[string]any{"sessionId": "c:chat1"}); code != "" {
		t.Fatalf("subscribe: %s", code)
	}
	homePhone, _ := dial(t, s, tokHome, "")
	if _, code := call(t, homePhone, "h1", "hello", nil); code != "" {
		t.Fatalf("hello: %s", code)
	}

	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Title: "计划", Status: StatusRunning}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventApproval, Approval: PendingApproval{ID: "ap-live", Kind: "tool", Tool: "bash"}})
	s.SourceEvent("c:chat1", SourceEvent{Type: EventUpdate, Summary: SessionSummary{ID: "c:chat1", Title: "计划", Status: StatusIdle}})

	// homePhone（未订阅任何会话）应收到 2 条 session.update + 2 条 session.reminder（approval / turnDone）
	var gotKinds []string
	var gotStatuses []string
	for i := 0; i < 4; i++ {
		ev, _ := readEvent(t, homePhone)
		switch ev["type"] {
		case EventUpdate:
			st, _ := ev["status"].(string)
			gotStatuses = append(gotStatuses, st)
		case EventReminder:
			if ev["sessionId"] != "c:chat1" {
				t.Fatalf("reminder sessionId = %v, want c:chat1", ev["sessionId"])
			}
			k, _ := ev["kind"].(string)
			gotKinds = append(gotKinds, k)
		default:
			t.Fatalf("unexpected event on unsubscribed phone: %v", ev)
		}
	}
	if strings.Join(gotStatuses, ",") != "running,idle" {
		t.Fatalf("updates = %v, want [running idle]", gotStatuses)
	}
	if strings.Join(gotKinds, ",") != "approval,turnDone" {
		t.Fatalf("reminders = %v, want [approval turnDone]", gotKinds)
	}

	// watching（正在订阅 c:chat1）收到的 3 条流事件里不应包含 session.reminder
	for i := 0; i < 3; i++ {
		ev, _ := readEvent(t, watching)
		if ev["type"] == EventReminder {
			t.Fatalf("subscribed phone should not get redundant session.reminder: %v", ev)
		}
	}
}

// 手机端通过 mobilecp.v1 协议读写并测试电脑上的后台 ntfy 推送配置；未认证连接一律拒绝。
func TestPhoneConfiguresPushViaProtocol(t *testing.T) {
	f, hs := startNtfy(t)
	s, _, _, tok := newSessionService(t)

	anon, _ := dial(t, s, "", "")
	for _, m := range []string{"push.get", "push.set", "push.test"} {
		if _, code := call(t, anon, m, m, map[string]any{"enabled": false, "url": ""}); code != CodeUnauthorized {
			t.Fatalf("anon %s = %q, want UNAUTHORIZED", m, code)
		}
	}

	c, _ := dial(t, s, tok, "")
	raw, code := call(t, c, "1", "push.get", nil)
	if code != "" {
		t.Fatalf("push.get: %s", code)
	}
	var st PushState
	_ = json.Unmarshal(raw, &st)
	if st.Enabled || st.URL != "" || st.HasToken {
		t.Fatalf("default PushState = %+v", st)
	}

	// 未开时测推送与缺少必填参数都要返回 BAD_INPUT
	if _, code := call(t, c, "2", "push.test", nil); code != CodeBadInput {
		t.Fatalf("push.test when off = %q, want BAD_INPUT", code)
	}
	if _, code := call(t, c, "3", "push.set", map[string]any{"enabled": true}); code != CodeBadInput {
		t.Fatalf("push.set missing url = %q, want BAD_INPUT", code)
	}
	if _, code := call(t, c, "4", "push.set", map[string]any{"enabled": true, "url": "http://ntfy.example.com/t"}); code != CodeBadInput {
		t.Fatalf("push.set bad url = %q, want BAD_INPUT", code)
	}

	raw, code = call(t, c, "5", "push.set", map[string]any{
		"enabled": true,
		"url":     hs.URL + "/phone-topic",
		"token":   "tok123",
	})
	if code != "" {
		t.Fatalf("push.set: %s", code)
	}
	_ = json.Unmarshal(raw, &st)
	if !st.Enabled || st.URL != hs.URL+"/phone-topic" || !st.HasToken {
		t.Fatalf("updated PushState = %+v", st)
	}

	raw, code = call(t, c, "6", "push.test", nil)
	if code != "" {
		t.Fatalf("push.test: %s", code)
	}
	_ = json.Unmarshal(raw, &st)
	if st.LastSentAt == 0 || st.LastError != "" {
		t.Fatalf("tested PushState = %+v", st)
	}
	reqs := f.reqs()
	if len(reqs) != 1 || reqs[0].Auth != "Bearer tok123" || reqs[0].Path != "/phone-topic" {
		t.Fatalf("ntfy reqs = %+v", reqs)
	}
}
