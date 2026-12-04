package mobilecp

import (
	"context"
	"encoding/json"
	"strings"
)

// EventQuestion / EventQuestionDone：结构化提问卡片实时事件名（ask_user / HITL）。
const (
	EventQuestion     = "session.question"
	EventQuestionDone = "session.questionResolved"
)

const (
	maxQuestionItems   = 12
	maxQuestionOptions = 32
	maxWorkspaceDirs   = 300
)

// QuestionOptionView：问题卡单个预设选项。
type QuestionOptionView struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// QuestionItemView：问题卡中的单道题目。
type QuestionItemView struct {
	ID      string               `json:"id"`
	Prompt  string               `json:"prompt"`
	Header  string               `json:"header,omitempty"`
	Multi   bool                 `json:"multi"`
	Options []QuestionOptionView `json:"options"`
}

// PendingQuestion：等待用户作答或跳过的结构化问题卡。
type PendingQuestion struct {
	ID        string             `json:"id"`
	Source    string             `json:"source,omitempty"`
	Questions []QuestionItemView `json:"questions"`
	ExpiresAt int64              `json:"expiresAt,omitempty"`
}

// QuestionAnswerPick：手机端对单道题提交的回答。
type QuestionAnswerPick struct {
	QuestionID string   `json:"questionId"`
	Selected   []string `json:"selected"`
	Custom     string   `json:"custom,omitempty"`
}

// AnswerQuestionReq：sessions.answerQuestion 的请求参数。
type AnswerQuestionReq struct {
	SessionID  string               `json:"sessionId"`
	QuestionID string               `json:"questionId"`
	Action     string               `json:"action"` // answer | skip
	Answers    []QuestionAnswerPick `json:"answers,omitempty"`
	Details    string               `json:"details,omitempty"`
}

// QuestionExtensions：真相源可选的结构化提问回答接口。
type QuestionExtensions interface {
	AnswerQuestion(ctx context.Context, req AnswerQuestionReq) error
}

// WorkspaceShortcut：电脑端常用工作目录快捷入口。
type WorkspaceShortcut struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"` // home | desktop | documents | downloads | code
}

// WorkspaceDirEntry：电脑目录浏览结果中的单个子文件夹项。
type WorkspaceDirEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsGit     bool   `json:"isGit,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
}

// WorkspaceDirsReq：workspace.dirs 的请求参数。
type WorkspaceDirsReq struct {
	Path string `json:"path,omitempty"`
}

// WorkspaceDirsResult：workspace.dirs 的返回载荷。
type WorkspaceDirsResult struct {
	CurrentPath  string              `json:"currentPath"`
	DisplayPath  string              `json:"displayPath"`
	ParentPath   string              `json:"parentPath,omitempty"`
	CanSelect    bool                `json:"canSelect"`
	SelectReason string              `json:"selectReason,omitempty"`
	Shortcuts    []WorkspaceShortcut `json:"shortcuts"`
	Entries      []WorkspaceDirEntry `json:"entries"`
	Projects     []ProjectOption     `json:"projects"`
}

// WorkspacePickDirReq：workspace.pickDir 的请求参数。
type WorkspacePickDirReq struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// SetSessionProjectReq：sessions.setProject 的请求参数。
type SetSessionProjectReq struct {
	SessionID string `json:"sessionId"`
	ProjectID string `json:"projectId"`
}

// WorkspaceExtensions：真相源可选的电脑文件夹浏览与会话项目绑定接口。
type WorkspaceExtensions interface {
	ListWorkspaceDirs(ctx context.Context, path string) (WorkspaceDirsResult, error)
	PickWorkspaceDir(ctx context.Context, path, name string) (ProjectOption, error)
	SetSessionProject(ctx context.Context, sessionID, projectID string) (SessionSummary, error)
}

func (s *Service) doAnswerQuestion(ctx context.Context, raw json.RawMessage) (any, error) {
	var in AnswerQuestionReq
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	in.SessionID = strings.TrimSpace(in.SessionID)
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	in.QuestionID = strings.TrimSpace(in.QuestionID)
	if in.QuestionID == "" || len(in.QuestionID) > 128 {
		return nil, errCode(CodeBadInput, "questionId is required")
	}
	in.Action = strings.TrimSpace(in.Action)
	if in.Action != "answer" && in.Action != "skip" {
		return nil, errCode(CodeBadInput, "action must be answer or skip")
	}
	in.Details = clipText(strings.TrimSpace(in.Details), 2000)
	if len(in.Answers) > maxQuestionItems {
		return nil, errCode(CodeBadInput, "too many answers")
	}
	cleanAnswers := make([]QuestionAnswerPick, 0, len(in.Answers))
	for _, a := range in.Answers {
		qid := clipText(strings.TrimSpace(a.QuestionID), 128)
		if qid == "" {
			continue
		}
		if len(a.Selected) > maxQuestionOptions {
			return nil, errCode(CodeBadInput, "too many selected options")
		}
		sel := make([]string, 0, len(a.Selected))
		for _, optID := range a.Selected {
			if oid := clipText(strings.TrimSpace(optID), 64); oid != "" {
				sel = append(sel, oid)
			}
		}
		cleanAnswers = append(cleanAnswers, QuestionAnswerPick{
			QuestionID: qid,
			Selected:   sel,
			Custom:     clipText(strings.TrimSpace(a.Custom), 2000),
		})
	}
	in.Answers = cleanAnswers

	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(QuestionExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "user question answering is not available")
	}
	if err := ext.AnswerQuestion(ctx, in); err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{"sessionId": in.SessionID, "questionId": in.QuestionID, "action": in.Action}, nil
}

func (s *Service) doWorkspaceDirs(ctx context.Context, raw json.RawMessage) (any, error) {
	var in WorkspaceDirsReq
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errCode(CodeBadInput, "bad params")
		}
	}
	p := strings.TrimSpace(in.Path)
	if len(p) > 1024 || strings.ContainsRune(p, '\x00') {
		return nil, errCode(CodeBadInput, "invalid path")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(WorkspaceExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "workspace directory browsing is not available")
	}
	res, err := ext.ListWorkspaceDirs(ctx, p)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	return sanitizeWorkspaceDirs(res), nil
}

func (s *Service) doWorkspacePickDir(ctx context.Context, raw json.RawMessage) (any, error) {
	var in WorkspacePickDirReq
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	p := strings.TrimSpace(in.Path)
	if p == "" || len(p) > 1024 || strings.ContainsRune(p, '\x00') {
		return nil, errCode(CodeBadInput, "path is required")
	}
	name := clipText(strings.TrimSpace(in.Name), 120)
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(WorkspaceExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "workspace folder selection is not available")
	}
	proj, err := ext.PickWorkspaceDir(ctx, p, name)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	return map[string]any{
		"project": ProjectOption{
			ID:     clipText(proj.ID, 128),
			Name:   clipText(proj.Name, 120),
			Folder: clipText(proj.Folder, 256),
		},
	}, nil
}

func (s *Service) doSetSessionProject(ctx context.Context, raw json.RawMessage) (any, error) {
	var in SetSessionProjectReq
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	in.SessionID = strings.TrimSpace(in.SessionID)
	if err := requireSessionID(in.SessionID); err != nil {
		return nil, err
	}
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if len(in.ProjectID) > 128 {
		return nil, errCode(CodeBadInput, "projectId is invalid")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(WorkspaceExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "project binding is not available")
	}
	res, err := ext.SetSessionProject(ctx, in.SessionID, in.ProjectID)
	if err != nil {
		return nil, mapSourceErr(err)
	}
	sum := sanitizeSummary(res)
	s.SourceEvent(sum.ID, SourceEvent{Type: EventUpdate, Summary: sum})
	return map[string]any{"session": sum}, nil
}

func sanitizeQuestion(q PendingQuestion) PendingQuestion {
	items := make([]QuestionItemView, 0, len(q.Questions))
	for i, it := range q.Questions {
		if i >= maxQuestionItems {
			break
		}
		opts := make([]QuestionOptionView, 0, len(it.Options))
		for j, o := range it.Options {
			if j >= maxQuestionOptions {
				break
			}
			opts = append(opts, QuestionOptionView{
				ID:          clipText(o.ID, 64),
				Label:       clipText(o.Label, 240),
				Description: clipText(o.Description, 400),
			})
		}
		items = append(items, QuestionItemView{
			ID:      clipText(it.ID, 128),
			Prompt:  clipText(it.Prompt, 1200),
			Header:  clipText(it.Header, 120),
			Multi:   it.Multi,
			Options: opts,
		})
	}
	return PendingQuestion{
		ID:        clipText(q.ID, 128),
		Source:    clipText(q.Source, 32),
		Questions: items,
		ExpiresAt: q.ExpiresAt,
	}
}

func sanitizeQuestions(in []PendingQuestion) []PendingQuestion {
	if len(in) == 0 {
		return []PendingQuestion{}
	}
	out := make([]PendingQuestion, 0, len(in))
	for _, q := range in {
		if q.ID == "" {
			continue
		}
		out = append(out, sanitizeQuestion(q))
	}
	return out
}

func sanitizeWorkspaceDirs(in WorkspaceDirsResult) WorkspaceDirsResult {
	shortcuts := make([]WorkspaceShortcut, 0, len(in.Shortcuts))
	for _, sc := range in.Shortcuts {
		if sc.Path == "" {
			continue
		}
		shortcuts = append(shortcuts, WorkspaceShortcut{
			Name: clipText(sc.Name, 80),
			Path: clipText(sc.Path, 1024),
			Kind: clipText(sc.Kind, 32),
		})
	}
	limit := len(in.Entries)
	if limit > maxWorkspaceDirs {
		limit = maxWorkspaceDirs
	}
	entries := make([]WorkspaceDirEntry, 0, limit)
	for _, e := range in.Entries[:limit] {
		if e.Name == "" || e.Path == "" {
			continue
		}
		entries = append(entries, WorkspaceDirEntry{
			Name:      clipText(e.Name, 256),
			Path:      clipText(e.Path, 1024),
			IsGit:     e.IsGit,
			ProjectID: clipText(e.ProjectID, 128),
		})
	}
	projects := make([]ProjectOption, 0, len(in.Projects))
	for _, p := range in.Projects {
		projects = append(projects, ProjectOption{
			ID:     clipText(p.ID, 128),
			Name:   clipText(p.Name, 120),
			Folder: clipText(p.Folder, 256),
		})
	}
	return WorkspaceDirsResult{
		CurrentPath:  clipText(in.CurrentPath, 1024),
		DisplayPath:  clipText(in.DisplayPath, 1024),
		ParentPath:   clipText(in.ParentPath, 1024),
		CanSelect:    in.CanSelect,
		SelectReason: sanitizeErrorText(in.SelectReason),
		Shortcuts:    shortcuts,
		Entries:      entries,
		Projects:     projects,
	}
}
