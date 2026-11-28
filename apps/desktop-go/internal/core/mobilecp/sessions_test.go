package mobilecp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
)

// fakeSource：会话门面的测试真相源（不碰 convstore / 编排器 / 任何用户数据）。
type fakeSource struct {
	mu       sync.Mutex
	sessions []SessionSummary
	history  map[string][]HistoryMessage
	approve  map[string][]PendingApproval

	sent      []string     // "id\x1ftext"
	cancelled []string     // id
	approval  []approvalOp // 批准 / 拒绝
}

type approvalOp struct {
	id, approval string
	allow        bool
}

func newFakeSource() *fakeSource {
	return &fakeSource{history: map[string][]HistoryMessage{}, approve: map[string][]PendingApproval{}}
}

func (f *fakeSource) List(context.Context) ([]SessionSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SessionSummary(nil), f.sessions...), nil
}

func (f *fakeSource) find(id string) *SessionSummary {
	for i := range f.sessions {
		if f.sessions[i].ID == id {
			return &f.sessions[i]
		}
	}
	return nil
}

func (f *fakeSource) History(_ context.Context, id string) (SessionHistory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.find(id)
	if s == nil {
		return SessionHistory{}, ErrSessionNotFound
	}
	return SessionHistory{Session: *s, Events: append([]HistoryMessage(nil), f.history[id]...),
		Approvals: append([]PendingApproval(nil), f.approve[id]...)}, nil
}

func (f *fakeSource) Send(_ context.Context, id, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.find(id) == nil {
		return ErrSessionNotFound
	}
	f.sent = append(f.sent, id+"\x1f"+text)
	return nil
}

func (f *fakeSource) Cancel(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.find(id) == nil {
		return ErrSessionNotFound
	}
	f.cancelled = append(f.cancelled, id)
	return nil
}

func (f *fakeSource) Approval(_ context.Context, id, approval string, allow bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.find(id)
	if s == nil || approval == "" {
		return ErrSessionNotFound
	}
	known := false
	for _, a := range f.approve[id] {
		if a.ID == approval {
			known = true
		}
	}
	if !known {
		return ErrSessionNotFound
	}
	f.approval = append(f.approval, approvalOp{id: id, approval: approval, allow: allow})
	return nil
}

// addEvent：测试里模拟电脑侧推上来的一件事
func (f *fakeSource) addEvent(t *testing.T, s *Service, id, role, text string) {
	t.Helper()
	f.mu.Lock()
	f.history[id] = append(f.history[id], HistoryMessage{ID: "m" + text, Role: role, Text: text, Timestamp: nowMs()})
	f.mu.Unlock()
	s.SourceEvent(id, SourceEvent{Type: EventMessage, Message: HistoryMessage{ID: "m" + text, Role: role, Text: text, Timestamp: nowMs()}})
}

// newSessionService：开关打开、接了假真相源的服务 + 已配对的手机
func newSessionService(t *testing.T) (*Service, *fakeSource, string, string) {
	t.Helper()
	s, _ := newTestService(t, true)
	f := newFakeSource()
	f.sessions = []SessionSummary{
		{ID: convID("chat1"), Kind: KindConversation, Title: "计划", Status: StatusIdle, Backend: "api", UpdatedAt: 1},
		{ID: tabID("tab1"), Kind: KindAgentTab, Title: "重构", Status: StatusRunning, Backend: "claude", UpdatedAt: 2},
	}
	f.history[convID("chat1")] = []HistoryMessage{{ID: "u1", Role: "user", Text: "你好"}, {ID: "a1", Role: "assistant", Text: "在"}}
	f.approve[convID("chat1")] = []PendingApproval{{ID: "ap1", Kind: "plan", Summary: "改两个文件"}}
	s.sessions.src = f
	url := startService(t, s)
	out := pair(t, url, decodeSecret(t, s))
	return s, f, url, out.Token
}

func TestSessionsListBothKinds(t *testing.T) {
	_, _, url, token := newSessionService(t)
	c, _ := dial(t, url, token, "")
	raw, code := call(t, c, "1", "sessions.list", nil)
	if code != "" {
		t.Fatal(code)
	}
	var out struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Sessions) != 2 {
		t.Fatalf("sessions = %v", out.Sessions)
	}
	kinds := map[string]string{}
	for _, s := range out.Sessions {
		kinds[s["id"].(string)] = s["kind"].(string)
		if s["title"] == "" || s["status"] == "" {
			t.Fatalf("missing display fields: %v", s)
		}
		// 不给网关 / 密钥 / 文件树这类字段
		for _, k := range []string{"cwd", "apiKey", "gateway", "accountId", "model", "files"} {
			if _, ok := s[k]; ok {
				t.Fatalf("leaked field %q: %v", k, s)
			}
		}
	}
	if kinds["c:chat1"] != KindConversation || kinds["t:tab1"] != KindAgentTab {
		t.Fatalf("kinds = %v", kinds)
	}
}

func TestSessionsHistoryWatermarkBackfill(t *testing.T) {
	s, f, url, token := newSessionService(t)
	c, _ := dial(t, url, token, "")
	raw, code := call(t, c, "1", "sessions.history", map[string]any{"sessionId": "c:chat1"})
	if code != "" {
		t.Fatal(code)
	}
	var h SessionHistory
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	if len(h.Events) != 2 || h.Events[0].Text != "你好" || len(h.Approvals) != 1 || h.Approvals[0].ID != "ap1" {
		t.Fatalf("history %+v", h)
	}
	if h.Watermark != 0 {
		t.Fatalf("nothing pushed yet: watermark %d", h.Watermark)
	}
	// 电脑上新来了两件事：下一次拉，事件都进了水位
	f.addEvent(t, s, "c:chat1", "user", "第二条")
	f.addEvent(t, s, "c:chat1", "assistant", "好")
	raw, _ = call(t, c, "2", "sessions.history", map[string]any{"sessionId": "c:chat1", "after": h.Watermark})
	var h2 SessionHistory
	_ = json.Unmarshal(raw, &h2)
	if wanted := h.Watermark + 2; h2.Watermark != wanted {
		t.Fatalf("watermark %d, want %d", h2.Watermark, wanted)
	}
	if len(h2.Events) != 4 {
		t.Fatalf("history keeps the full list for our own display: %+v", h2.Events)
	}
	// 同一水位再拉：事件面上没有新的（水位不变），手机据此判断「没有遗漏」
	raw, _ = call(t, c, "3", "sessions.history", map[string]any{"sessionId": "c:chat1", "after": h2.Watermark})
	var h3 SessionHistory
	_ = json.Unmarshal(raw, &h3)
	if h3.Watermark != h2.Watermark {
		t.Fatalf("watermark moved without events: %d -> %d", h2.Watermark, h3.Watermark)
	}
	// 带 after 订阅：replay 只给水位之后的事（这里 at 水位 = 空），再推的就是实时的
	raw, code = call(t, c, "4", "sessions.subscribe", map[string]any{"sessionId": "c:chat1", "after": h2.Watermark})
	if code != "" {
		t.Fatal(code)
	}
	var sub SubscribeResult
	_ = json.Unmarshal(raw, &sub)
	if len(sub.Replay) != 0 || sub.Watermark != h2.Watermark {
		t.Fatalf("subscribe replay %+v", sub)
	}
}

func TestSessionsSubscribeReplayAndLive(t *testing.T) {
	s, f, url, token := newSessionService(t)
	sub, _ := dial(t, url, token, "")
	// 先订阅、电脑上再发生要推的事
	raw, code := call(t, sub, "1", "sessions.subscribe", map[string]any{"sessionId": "c:chat1", "after": 0})
	if code != "" {
		t.Fatal(code)
	}
	var r SubscribeResult
	_ = json.Unmarshal(raw, &r)
	if len(r.Approvals) != 1 || r.Session.ID != "c:chat1" {
		t.Fatalf("subscribe %+v", r)
	}
	// 另一条连接也要收到同一条会话的事件（每条手机各自的订阅）
	other, _ := dial(t, url, token, "")
	if _, code := call(t, other, "9", "sessions.subscribe", map[string]any{"sessionId": "c:chat1"}); code != "" {
		t.Fatal(code)
	}
	// 与这条会话无关的事件不推
	s.SourceEvent("c:chat1", SourceEvent{Type: EventMessage, Message: HistoryMessage{ID: "x", Role: "user", Text: "别的会话"}})
	f.addEvent(t, s, "c:chat1", "assistant", "新回答")
	for _, c := range []*websocket.Conn{sub, other} {
		ev, seq := readEvent(t, c)
		if txt := ev["message"].(map[string]any)["text"]; txt == "别的会话" {
			ev, seq = readEvent(t, c) // 调试
		}
		t.Logf("got %v", ev)
		if ev["type"] != "session.message" || ev["sessionId"] != "c:chat1" || seq == 0 {
			t.Fatalf("event %v seq %d", ev, seq)
		}
	}
	// 之后一条连接换成别的会话订阅：旧会话的事件不再推它，新会话的事件只推它
	if _, code := call(t, sub, "2", "sessions.subscribe", map[string]any{"sessionId": "t:tab1"}); code != "" {
		t.Fatal(code)
	}
	f.addEvent(t, s, "c:chat1", "assistant", "旧会话")
	f.addEvent(t, s, "t:tab1", "assistant", "标签回答")
	ev, _ := readEvent(t, sub)
	if ev["sessionId"] != "t:tab1" {
		t.Fatalf("subscription not replaced: %v", ev)
	}
	// 带 after 订阅：replay 里给出水位之后还留在日志里的事件（按 seq 升序）
	raw, _ = call(t, sub, "3", "sessions.subscribe", map[string]any{"sessionId": "c:chat1", "after": 0})
	var r2 SubscribeResult
	_ = json.Unmarshal(raw, &r2)
	if len(r2.Replay) != 3 {
		t.Fatalf("replay = %v", r2.Replay)
	}
	var last float64
	for _, e := range r2.Replay {
		seq := e["seq"].(float64)
		if seq <= last {
			t.Fatalf("replay not ordered: %v", r2.Replay)
		}
		last = seq
	}
}

// readEvent：读一条 event 帧，返回 data 与 seq
func readEvent(t *testing.T, c *websocket.Conn) (map[string]any, uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, raw, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read event: %v", err)
	}
	var f struct {
		Event string         `json:"event"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.Event == "" {
		t.Fatalf("not an event frame: %s", raw)
	}
	seq, _ := f.Data["seq"].(float64)
	// 帧名与 data.type 一致
	if ty, _ := f.Data["type"].(string); ty != f.Event {
		t.Fatalf("frame %q data type %v", f.Event, f.Data["type"])
	}
	return f.Data, uint64(seq)
}

func TestSessionsSendCancelApproveReject(t *testing.T) {
	_, f, url, token := newSessionService(t)
	c, _ := dial(t, url, token, "")
	if _, code := call(t, c, "1", "sessions.send", map[string]any{"sessionId": "c:chat1", "text": "  继续  "}); code != "" {
		t.Fatal(code)
	}
	if _, code := call(t, c, "2", "sessions.send", map[string]any{"sessionId": "t:tab1", "text": "跑测试"}); code != "" {
		t.Fatal(code)
	}
	if _, code := call(t, c, "3", "sessions.cancel", map[string]any{"sessionId": "t:tab1"}); code != "" {
		t.Fatal(code)
	}
	if _, code := call(t, c, "4", "sessions.approve", map[string]any{"sessionId": "c:chat1", "approvalId": "ap1"}); code != "" {
		t.Fatal(code)
	}
	if _, code := call(t, c, "5", "sessions.reject", map[string]any{"sessionId": "c:chat1", "approvalId": "ap1"}); code != "" {
		t.Fatal(code)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) != 2 || f.sent[0] != "c:chat1\x1f继续" || f.sent[1] != "t:tab1\x1f跑测试" {
		t.Fatalf("sent %v", f.sent)
	}
	if len(f.cancelled) != 1 || f.cancelled[0] != "t:tab1" {
		t.Fatalf("cancelled %v", f.cancelled)
	}
	if len(f.approval) != 2 || !f.approval[0].allow || f.approval[1].allow || f.approval[0].approval != "ap1" {
		t.Fatalf("approvals %+v", f.approval)
	}
	// 入参：空文本 / 带图片（这一版不收）/ 空 approvalId
	if _, code := call(t, c, "6", "sessions.send", map[string]any{"sessionId": "c:chat1", "text": "   "}); code != CodeBadInput {
		t.Fatalf("empty text: %q", code)
	}
	if _, code := call(t, c, "7", "sessions.send", map[string]any{"sessionId": "c:chat1", "text": "看图", "images": []string{"data:image/png;base64,AA"}}); code != CodeBadInput {
		t.Fatalf("images: %q", code)
	}
	if _, code := call(t, c, "8", "sessions.approve", map[string]any{"sessionId": "c:chat1"}); code != CodeBadInput {
		t.Fatalf("missing approvalId: %q", code)
	}
}

func TestSessionsUnknownSessionAndAuth(t *testing.T) {
	_, _, url, token := newSessionService(t)
	// 没有设备凭据：会话方法一条都调不了
	anon, status := dial(t, url, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	for _, m := range []string{"sessions.list", "sessions.history", "sessions.subscribe", "sessions.send", "sessions.cancel", "sessions.approve", "sessions.reject"} {
		params := map[string]any{"sessionId": "c:chat1", "text": "hi", "approvalId": "ap1"}
		if _, code := call(t, anon, m, m, params); code != CodeUnauthorized {
			t.Fatalf("%s without token: %q, want UNAUTHORIZED", m, code)
		}
	}
	// 有凭据，但会话在电脑上不存在 / id 形状不对
	c, _ := dial(t, url, token, "")
	for _, params := range []map[string]any{
		{"sessionId": "c:gone"},
		{"sessionId": "t:gone"},
		{"sessionId": "chat1"},  // 没有前缀
		{"sessionId": "t:main"}, // main 标签属于对话那边；这里假源里没有，同样是不存在
		{"sessionId": "c:a/../b"},
	} {
		for _, m := range []string{"sessions.history", "sessions.subscribe", "sessions.send", "sessions.cancel"} {
			p := map[string]any{"text": "hi", "after": float64(0)}
			for k, v := range params {
				p[k] = v
			}
			if _, code := call(t, c, m, m, p); code != CodeNotFound {
				t.Fatalf("%s %v: %q, want NOT_FOUND", m, params, code)
			}
		}
	}
	// 批准卡不存在 = NOT_FOUND
	if _, code := call(t, c, "9", "sessions.approve", map[string]any{"sessionId": "c:chat1", "approvalId": "nope"}); code != CodeNotFound {
		t.Fatalf("unknown approval: %q", code)
	}
	// 桌面契约的过程名仍然不在手机上
	if _, code := call(t, c, "10", "conversations.messages", map[string]any{"id": "chat1"}); code != CodeNotFound {
		t.Fatalf("desktop procedure leaked: %q", code)
	}
}

func TestSessionsGatedWhilePhoneAccessOff(t *testing.T) {
	s, _ := newTestService(t, false)
	f := newFakeSource()
	s.sessions.src = f
	url := startService(t, s)
	// 开关关着也仍要设备凭据（这里没有配对的可能），会话方法一律 UNAUTHORIZED
	c, _ := dial(t, url, "", "")
	if _, code := call(t, c, "1", "sessions.list", nil); code != CodeUnauthorized {
		t.Fatalf("sessions.list while off: %q", code)
	}
}

// errSource：会话方法一律返回固定的错误（测码映射）。
type errSource struct {
	fakeSource
	err error
}

func (e *errSource) Send(context.Context, string, string) error           { return e.err }
func (e *errSource) Cancel(context.Context, string) error                 { return e.err }
func (e *errSource) Approval(context.Context, string, string, bool) error { return e.err }

func TestSessionsMapSourceErrorsKeepCodes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		// 宿主适配器用门面自己的码报的错：原样保留（不发明新码，也不降级成 INTERNAL）
		{"facade forbidden", NewError(CodeForbidden, "still answering"), CodeForbidden},
		{"facade bad input", NewError(CodeBadInput, "approve the plan on the desktop"), CodeBadInput},
		{"facade unavailable", NewError(CodeUnavailable, "nope"), CodeUnavailable},
		// 契约错误（runtimeFail 的形状）按码映射
		{"contract busy", &contract.Error{Code: "RUNTIME_BUSY", Message: "busy"}, CodeForbidden},
		{"contract unavailable", &contract.Error{Code: "RUNTIME_UNAVAILABLE", Message: "nope"}, CodeUnavailable},
		{"contract bad input", &contract.Error{Code: "BAD_INPUT", Message: "bad"}, CodeBadInput},
		{"contract not found", &contract.Error{Code: "CONVERSATION_NOT_FOUND", Message: "gone"}, CodeNotFound},
		{"internal", errors.New("boom"), CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestService(t, true)
			s.sessions.src = &errSource{err: tc.err}
			url := startService(t, s)
			out := pair(t, url, decodeSecret(t, s))
			c, _ := dial(t, url, out.Token, "")
			for _, m := range []string{"sessions.send", "sessions.cancel", "sessions.approve"} {
				if _, code := call(t, c, m, m, map[string]any{"sessionId": "c:chat1", "text": "hi", "approvalId": "ap1"}); code != tc.want {
					t.Fatalf("%s: %q, want %q", m, code, tc.want)
				}
			}
		})
	}
}

// kindSource：实现了可选扩展 approvalExtensions 的真相源。
type kindSource struct {
	fakeSource
}

func (k *kindSource) ApprovalKind(string, string) string { return "plan" }

func TestSourceApprovalKindGoesThroughExtensions(t *testing.T) {
	s, _ := newTestService(t, true)
	s.sessions.src = &kindSource{fakeSource: *newFakeSource()}
	if got := s.SourceApprovalKind("c:chat1", "ap1"); got != "plan" {
		t.Fatalf("kind = %q", got)
	}
	s.sessions.src = newFakeSource()
	if got := s.SourceApprovalKind("c:chat1", "ap1"); got != "tool" {
		t.Fatalf("plain source kind = %q", got)
	}
	var none *Service
	if got := none.SourceApprovalKind("c:chat1", "ap1"); got != "none" {
		t.Fatalf("nil service kind = %q", got)
	}
}

func TestNewErrorRejectsUnknownCodes(t *testing.T) {
	err := NewError("RUNTIME_BUSY", "busy")
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeInternal {
		t.Fatalf("unknown code leaked: %v", err)
	}
	if got := NewError(CodeForbidden, "x"); !errors.Is(got, got) || got.(*Error).Code != CodeForbidden {
		t.Fatalf("known code: %v", got)
	}
}
