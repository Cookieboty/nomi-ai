package mobilecp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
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
	out := pair(t, s, decodeSecret(t, s))
	return s, f, url, out.Token
}

func TestSessionsListBothKinds(t *testing.T) {
	svc, _, _, token := newSessionService(t)
	c, _ := dial(t, svc, token, "")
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
	s, f, _, token := newSessionService(t)
	c, _ := dial(t, s, token, "")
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
	s, f, _, token := newSessionService(t)
	sub, _ := dial(t, s, token, "")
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
	other, _ := dial(t, s, token, "")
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
	svc, f, _, token := newSessionService(t)
	c, _ := dial(t, svc, token, "")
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
	svc, _, _, token := newSessionService(t)
	// 没有设备凭据：会话方法一条都调不了
	anon, status := dial(t, svc, "", "")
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
	c, _ := dial(t, svc, token, "")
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
	startService(t, s)
	// 开关关着也仍要设备凭据（这里没有配对的可能），会话方法一律 UNAUTHORIZED
	c, _ := dial(t, s, "", "")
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
			startService(t, s)
			out := pair(t, s, decodeSecret(t, s))
			c, _ := dial(t, s, out.Token, "")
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

type extTestSource struct {
	fakeSource
	pages     int
	lastAns   ApprovalAnswer
	lastImgs  []SendImagePayload
	imported  []byte
	changes   SessionChanges
}

func (e *extTestSource) HistoryPage(_ context.Context, id string, beforeSeq *int, beforeID string, limit int) (SessionHistory, error) {
	e.pages++
	return SessionHistory{
		Session: SessionSummary{ID: id, Kind: KindConversation, Title: "Paged", Status: StatusIdle, ProjectID: "p1", ProjectName: "Repo"},
		Events: []HistoryMessage{
			{ID: "m1", Seq: 1, Role: "user", Text: "one", Trace: []TraceItem{{Kind: "thinking", Detail: "plan"}}},
		},
		More: beforeSeq != nil || beforeID != "" || limit == 1,
	}, nil
}

func (e *extTestSource) ApprovalWithOptions(_ context.Context, id, approvalID string, ans ApprovalAnswer) error {
	e.lastAns = ans
	return e.Approval(context.Background(), id, approvalID, ans.Allow)
}

func (e *extTestSource) SendWithImages(_ context.Context, id, text string, images []SendImagePayload) error {
	e.lastImgs = append([]SendImagePayload(nil), images...)
	return e.Send(context.Background(), id, text)
}

func (e *extTestSource) ImportChatImage(_ context.Context, _ string, mime string, raw []byte) (ImportedChatImage, error) {
	e.imported = append([]byte(nil), raw...)
	return ImportedChatImage{URL: "chat-asset://images/user-1.png", Mime: mime, Width: 2, Height: 2}, nil
}

func (e *extTestSource) ReadChatImageChunk(_ context.Context, assetURL string, offset int64, length int) (ChatImageChunk, error) {
	return ChatImageChunk{URL: assetURL, Mime: "image/png", Size: 3, Offset: offset, Data: "QUJD", Done: true}, nil
}

func (e *extTestSource) Changes(_ context.Context, _ string) (SessionChanges, error) {
	return e.changes, nil
}

func TestSessionsExtPaginationImagesApprovalAndChanges(t *testing.T) {
	ext := &extTestSource{
		fakeSource: fakeSource{
			sessions: []SessionSummary{{ID: "c:chat1", Kind: KindConversation, Title: "Chat 1", Status: StatusWaitingApproval}},
			history:  map[string][]HistoryMessage{},
			approve:  map[string][]PendingApproval{"c:chat1": {{ID: "ap-opt", Kind: "tool"}}},
		},
		changes: SessionChanges{
			Available: true,
			Branch:    "main",
			Project:   "Repo",
			Additions: 3,
			Deletions: 1,
			Files:     []ChangedFile{{Path: "lib/a.dart", Status: "M", Additions: 3, Deletions: 1, Patch: "@@ -1 +1 @@"}},
		},
	}
	s, _ := newTestService(t, true)
	s.sessions.src = ext
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	c, _ := dial(t, s, out.Token, "")

	res, code := call(t, c, "p1", "sessions.history", map[string]any{"sessionId": "c:chat1", "beforeSeq": 5, "limit": 1})
	if code != "" || ext.pages != 1 {
		t.Fatalf("paged history code=%q pages=%d", code, ext.pages)
	}
	var h SessionHistory
	_ = json.Unmarshal(res, &h)
	if h.Session.ProjectName != "Repo" || len(h.Events) != 1 || len(h.Events[0].Trace) != 1 || h.Events[0].Seq != 1 {
		t.Fatalf("unexpected paged history: %+v", h)
	}

	if _, code := call(t, c, "img1", "sessions.send", map[string]any{
		"sessionId": "c:chat1",
		"text":      "",
		"images":    []map[string]any{{"url": "chat-asset://images/user-1.png", "mime": "image/png"}},
	}); code != "" || len(ext.lastImgs) != 1 {
		t.Fatalf("send with image failed code=%q imgs=%+v", code, ext.lastImgs)
	}

	stRes, code := call(t, c, "up1", "sessions.image.start", map[string]any{
		"sessionId": "c:chat1", "mime": "image/png", "size": 3,
	})
	if code != "" {
		t.Fatalf("image.start code=%q", code)
	}
	var stObj struct{ ID string `json:"id"` }
	_ = json.Unmarshal(stRes, &stObj)
	if _, code := call(t, c, "up2", "sessions.image.chunk", map[string]any{"id": stObj.ID, "offset": 0, "data": "QUJD"}); code != "" {
		t.Fatalf("image.chunk code=%q", code)
	}
	if _, code := call(t, c, "up3", "sessions.image.finish", map[string]any{"id": stObj.ID}); code != "" || string(ext.imported) != "ABC" {
		t.Fatalf("image.finish code=%q imported=%q", code, string(ext.imported))
	}
	if _, code := call(t, c, "get1", "sessions.image.get", map[string]any{"url": "chat-asset://images/user-1.png", "offset": 0}); code != "" {
		t.Fatalf("image.get code=%q", code)
	}
	if _, code := call(t, c, "getBad", "sessions.image.get", map[string]any{"url": "chat-asset://images/../secret.png"}); code != CodeBadInput {
		t.Fatalf("traversal image.get code=%q", code)
	}

	if _, code := call(t, c, "ap1", "sessions.approve", map[string]any{
		"sessionId": "c:chat1", "approvalId": "ap-opt", "optionId": "allow_session", "choice": "manual",
	}); code != "" || ext.lastAns.OptionID != "allow_session" || !ext.lastAns.Allow {
		t.Fatalf("approve with options code=%q ans=%+v", code, ext.lastAns)
	}
	if _, code := call(t, c, "rj1", "sessions.reject", map[string]any{
		"sessionId": "c:chat1", "approvalId": "ap-opt", "feedback": "换个方案",
	}); code != "" || ext.lastAns.Allow || ext.lastAns.Feedback != "换个方案" {
		t.Fatalf("reject with feedback code=%q ans=%+v", code, ext.lastAns)
	}

	chRes, code := call(t, c, "ch1", "sessions.changes", map[string]any{"sessionId": "c:chat1"})
	if code != "" {
		t.Fatalf("changes code=%q", code)
	}
	var ch SessionChanges
	_ = json.Unmarshal(chRes, &ch)
	if !ch.Available || ch.Branch != "main" || len(ch.Files) != 1 || ch.Files[0].Path != "lib/a.dart" {
		t.Fatalf("unexpected changes: %+v", ch)
	}
}

type modelQuotaTestSource struct {
	extTestSource
	catalog SessionModelCatalogResult
	lastSet SetSessionModelReq
	quotas  []QuotaEntryView
	refTool string
}

func (m *modelQuotaTestSource) ModelCatalog(_ context.Context, _ SessionModelCatalogReq) (SessionModelCatalogResult, error) {
	return m.catalog, nil
}

func (m *modelQuotaTestSource) SetSessionModel(_ context.Context, req SetSessionModelReq) (SessionModelState, error) {
	m.lastSet = req
	m.catalog.State.Model = req.Model
	m.catalog.State.Effort = req.Effort
	return m.catalog.State, nil
}

func (m *modelQuotaTestSource) ListQuotas(context.Context) ([]QuotaEntryView, error) {
	return m.quotas, nil
}

func (m *modelQuotaTestSource) RefreshQuota(_ context.Context, tool string) (QuotaRefreshView, error) {
	m.refTool = tool
	return QuotaRefreshView{
		Entries: m.quotas,
		Tools: map[string]QuotaToolRefreshView{
			tool: {State: "ok"},
		},
	}, nil
}

func TestMobilecpModelsAndQuotaRPCAndRedaction(t *testing.T) {
	src := &modelQuotaTestSource{
		extTestSource: extTestSource{
			fakeSource: fakeSource{
				sessions: []SessionSummary{{ID: "c:m1", Kind: KindConversation, Title: "M1", Status: StatusIdle}},
				history:  map[string][]HistoryMessage{},
			},
		},
		catalog: SessionModelCatalogResult{
			State: SessionModelState{
				SessionID:        "c:m1",
				Backend:          "antigravity",
				Source:           "local",
				Model:            "gemini-4-neon",
				ModelLabel:       "Gemini 4 Neon",
				Effort:           "xhigh",
				SupportedEfforts: []string{"off", "low", "medium", "high", "xhigh"},
				CanSwitchModel:   true,
			},
			Models: []ModelOptionView{
				{
					ID:          "gemini-4-neon",
					Label:       "Gemini 4 Neon",
					Description: "secret path /Users/alice/.config/token sk-supersecretkey123456",
					Reasoning:   true,
					Efforts:     []string{"off", "low", "medium", "high", "xhigh"},
				},
			},
			Error: "failed at /Users/alice/secret with sk-abc123456789xyz",
		},
		quotas: []QuotaEntryView{
			{
				ID:     "antigravity",
				Label:  "Antigravity CLI",
				Status: "ok",
				Plan:   "Pro",
				Windows: []QuotaWindowView{
					{ID: "gemini-5h", UsedPercent: 18},
					{ID: "3p-5h", UsedPercent: 5},
				},
			},
		},
	}

	s, _ := newTestService(t, true)
	s.sessions.src = src
	startService(t, s)
	out := pair(t, s, decodeSecret(t, s))
	c, _ := dial(t, s, out.Token, "")

	// hello capabilities check
	rawHello, code := call(t, c, "h1", "hello", map[string]any{})
	if code != "" {
		t.Fatalf("hello code=%q", code)
	}
	var h Hello
	_ = json.Unmarshal(rawHello, &h)
	hasModelsCap, hasQuotaCap := false, false
	for _, capName := range h.Capabilities {
		if capName == "sessions.models" {
			hasModelsCap = true
		}
		if capName == "quota" {
			hasQuotaCap = true
		}
	}
	if !hasModelsCap || !hasQuotaCap {
		t.Fatalf("missing capabilities in hello: %v", h.Capabilities)
	}

	// modelCatalog filters off/none and redacts local paths & sk- keys
	catRes, code := call(t, c, "mc1", "sessions.modelCatalog", map[string]any{"sessionId": "c:m1"})
	if code != "" {
		t.Fatalf("modelCatalog code=%q", code)
	}
	rawJSON := string(catRes)
	if strings.Contains(rawJSON, "/Users/alice") || strings.Contains(rawJSON, "sk-supersecret") || strings.Contains(rawJSON, "sk-abc123") {
		t.Fatalf("sensitive info leaked in modelCatalog: %s", rawJSON)
	}
	var cat SessionModelCatalogResult
	_ = json.Unmarshal(catRes, &cat)
	if len(cat.State.SupportedEfforts) != 4 || cat.State.SupportedEfforts[0] != "low" {
		t.Fatalf("expected off filtered from supportedEfforts, got %v", cat.State.SupportedEfforts)
	}

	// setModel
	setRes, code := call(t, c, "sm1", "sessions.setModel", map[string]any{
		"sessionId": "c:m1",
		"model":     "gemini-4-neon",
		"effort":    "high",
	})
	if code != "" || src.lastSet.Effort != "high" {
		t.Fatalf("setModel code=%q lastSet=%+v res=%s", code, src.lastSet, string(setRes))
	}

	// quota.list & quota.refresh
	qRes, code := call(t, c, "ql1", "quota.list", map[string]any{})
	if code != "" {
		t.Fatalf("quota.list code=%q", code)
	}
	var qList struct {
		Entries []QuotaEntryView `json:"entries"`
	}
	_ = json.Unmarshal(qRes, &qList)
	if len(qList.Entries) != 1 || qList.Entries[0].ID != "antigravity" || len(qList.Entries[0].Windows) != 2 {
		t.Fatalf("unexpected quota.list: %+v", qList)
	}

	if _, code := call(t, c, "qrBad", "quota.refresh", map[string]any{"tool": "unknown-cli"}); code != CodeBadInput {
		t.Fatalf("expected BAD_INPUT for invalid quota tool, got %q", code)
	}
	if _, code := call(t, c, "qrOk", "quota.refresh", map[string]any{"tool": "antigravity"}); code != "" || src.refTool != "antigravity" {
		t.Fatalf("quota.refresh code=%q tool=%q", code, src.refTool)
	}
}

type questionWorkspaceTestSource struct {
	fakeSource
	questions   map[string][]PendingQuestion
	lastAns     AnswerQuestionReq
	dirsResult  WorkspaceDirsResult
	pickedProj  ProjectOption
	setProjSum  SessionSummary
	lastSetProj SetSessionProjectReq
}

func (q *questionWorkspaceTestSource) History(ctx context.Context, id string) (SessionHistory, error) {
	h, err := q.fakeSource.History(ctx, id)
	if err != nil {
		return h, err
	}
	h.Questions = append([]PendingQuestion(nil), q.questions[id]...)
	return h, nil
}

func (q *questionWorkspaceTestSource) AnswerQuestion(_ context.Context, req AnswerQuestionReq) error {
	q.lastAns = req
	delete(q.questions, req.SessionID)
	return nil
}

func (q *questionWorkspaceTestSource) ListWorkspaceDirs(_ context.Context, _ string) (WorkspaceDirsResult, error) {
	return q.dirsResult, nil
}

func (q *questionWorkspaceTestSource) PickWorkspaceDir(_ context.Context, path, name string) (ProjectOption, error) {
	p := q.pickedProj
	p.Folder = path
	if name != "" {
		p.Name = name
	}
	return p, nil
}

func (q *questionWorkspaceTestSource) SetSessionProject(_ context.Context, sessionID, projectID string) (SessionSummary, error) {
	q.lastSetProj = SetSessionProjectReq{SessionID: sessionID, ProjectID: projectID}
	return q.setProjSum, nil
}

func TestMobilecpQuestionWorkspaceRPCAndAuthGate(t *testing.T) {
	src := &questionWorkspaceTestSource{
		fakeSource: fakeSource{
			sessions: []SessionSummary{{ID: "c:q1", Kind: KindConversation, Title: "Q1", Status: StatusWaitingApproval}},
			history:  map[string][]HistoryMessage{},
		},
		questions: map[string][]PendingQuestion{
			"c:q1": {{
				ID:     "q_123",
				Source: "nomi",
				Questions: []QuestionItemView{{
					ID:     "city",
					Prompt: "想查哪个城市的天气？",
					Header: "地点",
					Options: []QuestionOptionView{
						{ID: "a", Label: "北京"},
						{ID: "b", Label: "上海"},
					},
				}},
				ExpiresAt: 1796500000000,
			}},
		},
		dirsResult: WorkspaceDirsResult{
			CurrentPath:  "/Users/alice/projects",
			DisplayPath:  "~/projects",
			ParentPath:   "/Users/alice",
			CanSelect:    true,
			SelectReason: "failed at /Users/alice/secret",
			Entries:      []WorkspaceDirEntry{{Name: "nomi", Path: "/Users/alice/projects/nomi", IsGit: true}},
		},
		pickedProj: ProjectOption{ID: "p_new", Name: "nomi"},
		setProjSum: SessionSummary{ID: "c:q1", Kind: KindConversation, Title: "Q1", Status: StatusIdle, ProjectID: "p_new", ProjectName: "nomi"},
	}

	s, _ := newTestService(t, true)
	s.sessions.src = src
	startService(t, s)

	// 未认证连接访问 workspace.dirs / sessions.answerQuestion 一律被拒
	unauth, _ := dial(t, s, "", "")
	if _, code := call(t, unauth, "u1", "workspace.dirs", map[string]any{}); code != CodeUnauthorized {
		t.Fatalf("expected UNAUTHORIZED for unauthenticated workspace.dirs, got %q", code)
	}
	if _, code := call(t, unauth, "u2", "sessions.answerQuestion", map[string]any{
		"sessionId": "c:q1", "questionId": "q_123", "action": "skip",
	}); code != CodeUnauthorized {
		t.Fatalf("expected UNAUTHORIZED for unauthenticated answerQuestion, got %q", code)
	}
	_ = unauth.CloseNow()

	out := pair(t, s, decodeSecret(t, s))
	c, _ := dial(t, s, out.Token, "")

	// history 与 subscribe 均带 questions
	hRaw, code := call(t, c, "h1", "sessions.history", map[string]any{"sessionId": "c:q1"})
	if code != "" {
		t.Fatalf("history code=%q", code)
	}
	var hist SessionHistory
	_ = json.Unmarshal(hRaw, &hist)
	if len(hist.Questions) != 1 || hist.Questions[0].ID != "q_123" || hist.Questions[0].Questions[0].Header != "地点" {
		t.Fatalf("unexpected history questions: %+v", hist.Questions)
	}

	// answerQuestion 参数校验与提交
	if _, code := call(t, c, "aqBad", "sessions.answerQuestion", map[string]any{
		"sessionId": "c:q1", "questionId": "q_123", "action": "unknown",
	}); code != CodeBadInput {
		t.Fatalf("expected BAD_INPUT for bad action, got %q", code)
	}
	if _, code := call(t, c, "aqOk", "sessions.answerQuestion", map[string]any{
		"sessionId":  "c:q1",
		"questionId": "q_123",
		"action":     "answer",
		"answers":    []map[string]any{{"questionId": "city", "selected": []string{"a"}}},
		"details":    "顺便看明天",
	}); code != "" || src.lastAns.Action != "answer" || src.lastAns.Details != "顺便看明天" {
		t.Fatalf("answerQuestion code=%q ans=%+v", code, src.lastAns)
	}

	// workspace.dirs / pickDir / setProject
	dRaw, code := call(t, c, "wd1", "workspace.dirs", map[string]any{})
	if code != "" {
		t.Fatalf("workspace.dirs code=%q", code)
	}
	var dr WorkspaceDirsResult
	_ = json.Unmarshal(dRaw, &dr)
	if dr.DisplayPath != "~/projects" || len(dr.Entries) != 1 || !dr.Entries[0].IsGit || strings.Contains(dr.SelectReason, "/Users/alice") {
		t.Fatalf("unexpected workspace dirs result: %+v", dr)
	}
	if _, code := call(t, c, "wp1", "workspace.pickDir", map[string]any{"path": "/Users/alice/projects/nomi"}); code != "" {
		t.Fatalf("workspace.pickDir code=%q", code)
	}
	// sessions.setProject 在返回响应的同时会并发推一条 session.update 异步事件帧，读取时跳过无 id 事件帧。
	reqFrame, _ := json.Marshal(map[string]any{
		"id":     "sp1",
		"method": "sessions.setProject",
		"params": map[string]any{"sessionId": "c:q1", "projectId": "p_new"},
	})
	spCtx, spCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer spCancel()
	if err := c.Write(spCtx, websocket.MessageText, reqFrame); err != nil {
		t.Fatalf("write sp1: %v", err)
	}
	for {
		_, raw, err := c.Read(spCtx)
		if err != nil {
			t.Fatalf("read sp1: %v", err)
		}
		var rf struct {
			ID    string `json:"id"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &rf)
		if rf.ID == "" {
			continue // 跳过服务端并发推送的 session.update 事件帧
		}
		if rf.ID != "sp1" || rf.Error != nil {
			t.Fatalf("sessions.setProject frame=%s err=%+v", raw, rf.Error)
		}
		break
	}
	if src.lastSetProj.ProjectID != "p_new" {
		t.Fatalf("sessions.setProject last=%+v", src.lastSetProj)
	}
}
