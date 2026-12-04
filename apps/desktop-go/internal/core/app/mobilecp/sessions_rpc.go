package mobilecp

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

type sessionIDParams struct {
	SessionID string `json:"sessionId"`
}

type sessionHistoryParams struct {
	SessionID string `json:"sessionId"`
	// After：上一次拿到的水位（会话事件 seq）。0 / 不传 = 从头拉
	After     uint64 `json:"after"`
	BeforeSeq *int   `json:"beforeSeq,omitempty"`
	BeforeID  string `json:"beforeId,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type sessionSubscribeParams struct {
	SessionID string `json:"sessionId"`
	// After：有则把 after 之后、还没推过的事件放进 replay 一起回来（不重复占水位）
	After *uint64 `json:"after"`
}

type sessionSendParams struct {
	SessionID string            `json:"sessionId"`
	Text      string            `json:"text"`
	Images    []json.RawMessage `json:"images"`
}

type sessionApprovalParams struct {
	SessionID  string `json:"sessionId"`
	ApprovalID string `json:"approvalId"`
	OptionID   string `json:"optionId,omitempty"`
	Choice     string `json:"choice,omitempty"`
	Feedback   string `json:"feedback,omitempty"`
}

type sessionRuntimesParams struct {
	SessionID string `json:"sessionId"`
}

type sessionSwitchRuntimeParams struct {
	SessionID string `json:"sessionId"`
	Backend   string `json:"backend"`
	ProjectID string `json:"projectId"`
}

type sessionCreateParams struct {
	Backend   string `json:"backend"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
}

func decodeParams(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return errCode(CodeBadInput, "params are required")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errCode(CodeBadInput, "bad params")
	}
	return nil
}

// requireSessionID：没给 = BAD_INPUT；形状不对 = NOT_FOUND（和「电脑上没有这个会话」一样，不泄露命名规则）。
func requireSessionID(id string) error {
	if id == "" {
		return errCode(CodeBadInput, "sessionId is required")
	}
	if !validSessionID(id) {
		return errCode(CodeNotFound, "unknown session")
	}
	return nil
}

func sanitizeSummary(it SessionSummary) SessionSummary {
	if it.Kind != KindAgentTab {
		it.Kind = KindConversation
	}
	switch it.Status {
	case StatusRunning, StatusWaitingApproval, StatusError:
	default:
		it.Status = StatusIdle
	}
	it.Title = clipText(it.Title, 200)
	it.Backend = clipText(it.Backend, 40)
	it.Model = clipText(it.Model, 160)
	it.ModelLabel = clipText(it.ModelLabel, 160)
	it.Effort = clipText(it.Effort, 32)
	it.ProjectID = clipText(it.ProjectID, 128)
	it.ProjectName = clipText(it.ProjectName, 120)
	return it
}

// ---- 方法 ----

func (s *Service) doList(ctx context.Context) (any, error) {
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	all, lerr := src.List(ctx)
	if lerr != nil {
		return nil, mapSourceErr(lerr)
	}
	out := make([]SessionSummary, 0, len(all))
	for _, it := range all {
		if !validSessionID(it.ID) {
			continue // 门面发不出去的 id 不列（手机也调不了它）
		}
		out = append(out, sanitizeSummary(it))
	}
	return map[string]any{"sessions": out}, nil
}

func (s *Service) doHistory(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionHistoryParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	// 先读水位再拉历史：窗口期内的新事件由后续订阅按 seq > Watermark 补回，不漏事件
	wm := s.sessions.hub.log(in.SessionID).mark()
	var h SessionHistory
	wantPage := in.BeforeSeq != nil || in.BeforeID != "" || in.Limit > 0
	if wantPage {
		if in.BeforeSeq != nil && *in.BeforeSeq < 0 {
			return nil, errCode(CodeBadInput, "beforeSeq is invalid")
		}
		limit := in.Limit
		if limit <= 0 || limit > maxHistoryMessage {
			limit = maxHistoryMessage
		}
		if ext, ok := src.(historyPaginationExtensions); ok {
			h, err = ext.HistoryPage(ctx, in.SessionID, in.BeforeSeq, strings.TrimSpace(in.BeforeID), limit)
		} else {
			h, err = src.History(ctx, in.SessionID)
		}
	} else {
		h, err = src.History(ctx, in.SessionID)
	}
	if err != nil {
		return nil, mapSourceErr(err)
	}
	out := SessionHistory{
		Session:   sanitizeSummary(h.Session),
		Approvals: sanitizeApprovals(h.Approvals),
		Questions: sanitizeQuestions(h.Questions),
		More:      h.More,
	}
	out.Session.ID = in.SessionID
	limit := maxHistoryMessage
	if in.Limit > 0 && in.Limit < limit {
		limit = in.Limit
	}
	if n := len(h.Events); n > limit {
		out.More = true
		h.Events = h.Events[n-limit:]
	}
	out.Events = make([]HistoryMessage, 0, len(h.Events))
	for _, m := range h.Events {
		out.Events = append(out.Events, sanitizeMessage(m))
	}
	if in.After > wm {
		wm = in.After
	}
	out.Watermark = wm
	return out, nil
}

// doSubscribe：这条连接从此订阅这个会话的实时事件（一条连接同一时间只有一个会话）。
func (s *Service) doSubscribe(ctx context.Context, c *conn, raw json.RawMessage) (any, error) {
	var in sessionSubscribeParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	hub := s.sessions.hub
	log := hub.log(in.SessionID)
	// 先挂订阅并记录当前水位再取历史：中间来的事件最多重复，不会丢（手机按 seq 去重）
	log.addSub(c)
	mark := log.mark()
	h, err := src.History(ctx, in.SessionID)
	if err != nil {
		log.removeSub(c)
		return nil, mapSourceErr(err)
	}
	hub.keepOnly(c, in.SessionID)
	c.subscribe(in.SessionID)
	approvals := sanitizeApprovals(h.Approvals)
	questions := sanitizeQuestions(h.Questions)
	sum := sanitizeSummary(h.Session)
	sum.ID = in.SessionID
	out := SubscribeResult{Session: sum, Watermark: mark, Approvals: approvals, Questions: questions, Replay: []map[string]any{}}
	if in.After != nil {
		for _, e := range hub.after(in.SessionID, *in.After) {
			out.Replay = append(out.Replay, eventData(e, in.SessionID))
		}
	}
	return out, nil
}

func eventData(e logEntry, id string) map[string]any {
	m := withSession(id, e.data)
	m["seq"] = e.seq
	m["type"] = e.kind
	return m
}

func (s *Service) doSend(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionSendParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	imgs, perr := parseSendImages(in.Images)
	if perr != nil {
		return nil, perr
	}
	text := strings.TrimSpace(in.Text)
	if text == "" && len(imgs) == 0 {
		return nil, errCode(CodeBadInput, "text or images is required")
	}
	if len(text) > maxSendText {
		return nil, errCode(CodeBadInput, "text is too long")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	if len(imgs) > 0 {
		ext, ok := src.(imageSendExtensions)
		if !ok {
			return nil, errCode(CodeBadInput, "images are not supported by this session source")
		}
		if err := ext.SendWithImages(ctx, in.SessionID, text, imgs); err != nil {
			return nil, mapSourceErr(err)
		}
		return map[string]any{"sessionId": in.SessionID, "accepted": true}, nil
	}
	if err := src.Send(ctx, in.SessionID, text); err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{"sessionId": in.SessionID, "accepted": true}, nil
}

func (s *Service) doCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionIDParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	if err := src.Cancel(ctx, in.SessionID); err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{"sessionId": in.SessionID, "cancelled": true}, nil
}

func (s *Service) doApproval(ctx context.Context, raw json.RawMessage, allow bool) (any, error) {
	var in sessionApprovalParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	if in.ApprovalID == "" || len(in.ApprovalID) > 128 {
		return nil, errCode(CodeBadInput, "approvalId is required")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	optID := strings.TrimSpace(in.OptionID)
	choice := strings.TrimSpace(in.Choice)
	feedback := clipText(strings.TrimSpace(in.Feedback), 2000)
	if choice != "" && choice != "manual" && choice != "acceptEdits" && choice != "deny" {
		return nil, errCode(CodeBadInput, "invalid approval choice")
	}
	if optID != "" || choice != "" || feedback != "" {
		if ext, ok := src.(approvalOptionsExtensions); ok {
			if err := ext.ApprovalWithOptions(ctx, in.SessionID, in.ApprovalID, ApprovalAnswer{
				Allow:    allow,
				OptionID: optID,
				Choice:   choice,
				Feedback: feedback,
			}); err != nil {
				return nil, mapSourceErr(err)
			}
		} else {
			if err := src.Approval(ctx, in.SessionID, in.ApprovalID, allow); err != nil {
				return nil, mapSourceErr(err)
			}
		}
	} else {
		if err := src.Approval(ctx, in.SessionID, in.ApprovalID, allow); err != nil {
			return nil, mapSourceErr(err)
		}
	}
	decision := "reject"
	if allow {
		decision = "allow"
	}
	return map[string]any{"sessionId": in.SessionID, "approvalId": in.ApprovalID, "decision": decision}, nil
}

func (s *Service) doRuntimes(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionRuntimesParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errCode(CodeBadInput, "bad params")
		}
	}
	if in.SessionID != "" {
		if err := requireSessionID(in.SessionID); err != nil {
			return nil, err
		}
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(runtimeExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "runtime switching is not available")
	}
	res, err := ext.Runtimes(ctx, in.SessionID)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	return sanitizeRuntimes(res), nil
}

func (s *Service) doSwitchRuntime(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionSwitchRuntimeParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	backend := strings.TrimSpace(in.Backend)
	if backend == "" || len(backend) > 64 {
		return nil, errCode(CodeBadInput, "backend is required")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(runtimeExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "runtime switching is not available")
	}
	res, err := ext.SwitchRuntime(ctx, in.SessionID, backend, strings.TrimSpace(in.ProjectID))
	if err != nil {
		return nil, mapSourceErr(err)
	}
	sum := sanitizeSummary(res)
	s.SourceEvent(sum.ID, SourceEvent{Type: EventUpdate, Summary: sum})
	return map[string]any{"session": sum}, nil
}

func (s *Service) doCreateSession(ctx context.Context, raw json.RawMessage) (any, error) {
	var in sessionCreateParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errCode(CodeBadInput, "bad params")
		}
	}
	backend := strings.TrimSpace(in.Backend)
	if backend == "" {
		backend = "api"
	}
	if len(backend) > 64 {
		return nil, errCode(CodeBadInput, "backend is invalid")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(runtimeExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "session creation is not available")
	}
	title := clipText(strings.TrimSpace(in.Title), 120)
	res, err := ext.CreateSession(ctx, backend, strings.TrimSpace(in.ProjectID), title)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	sum := sanitizeSummary(res)
	s.SourceEvent(sum.ID, SourceEvent{Type: EventUpdate, Summary: sum})
	return map[string]any{"session": sum}, nil
}

func sanitizeRuntimes(in SessionRuntimes) SessionRuntimes {
	out := SessionRuntimes{
		SessionID:  clipText(in.SessionID, 128),
		Current:    clipText(in.Current, 64),
		ProjectID:  clipText(in.ProjectID, 128),
		CanSwitch:  in.CanSwitch,
		LockReason: clipText(in.LockReason, 512),
		Runtimes:   make([]RuntimeOption, 0, len(in.Runtimes)),
		Projects:   make([]ProjectOption, 0, len(in.Projects)),
	}
	for _, rt := range in.Runtimes {
		out.Runtimes = append(out.Runtimes, RuntimeOption{
			ID:              clipText(rt.ID, 64),
			Available:       rt.Available,
			RequiresProject: rt.RequiresProject,
			InteractiveOnly: rt.InteractiveOnly,
			Status:          clipText(rt.Status, 64),
			Detail:          clipText(rt.Detail, 512),
			LockedReason:    clipText(rt.LockedReason, 512),
		})
	}
	for _, p := range in.Projects {
		out.Projects = append(out.Projects, ProjectOption{
			ID:     clipText(p.ID, 128),
			Name:   clipText(p.Name, 120),
			Folder: clipText(p.Folder, 256),
		})
	}
	return out
}

func sanitizeMessage(m HistoryMessage) HistoryMessage {
	return HistoryMessage{
		ID:         clipText(m.ID, 128),
		Seq:        m.Seq,
		Role:       clipText(m.Role, 32),
		Text:       clipText(m.Text, maxEventBytes),
		Timestamp:  m.Timestamp,
		Images:     m.Images,
		ImageItems: sanitizeMessageImages(m.ImageItems),
		Trace:      sanitizeTraceItems(m.Trace),
		DurationMs: m.DurationMs,
		Stopped:    m.Stopped,
		Partial:    m.Partial,
	}
}

// clipText：门面只往外给有界的文本（一帧 256KB，历史更要省）。按 rune 边界截。
func clipText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
