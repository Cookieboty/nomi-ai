package mobilecp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
)

const (
	maxSendImages         = 8
	maxImageUploadBytes   = 10 << 20 // 10 MiB（聊天下发多模态原图上限）
	maxImageInlineBytes   = 140 << 10
	maxImageReadChunk     = 96 << 10 // 96 KiB raw -> ~128 KiB base64，远低于 256 KiB 帧上限
	maxTraceItemsPerMsg   = 40
	maxTraceFieldBytes    = 3500
	maxApprovalOptions    = 6
	maxChangedFiles       = 80
	maxFilePatchBytes     = 24 << 10
	maxTotalChangesBytes  = 160 << 10
)

// TraceItem：结构化助手思维链 / 工具调用 / 计划 / 子代理轨迹项。
type TraceItem struct {
	ID         string `json:"id,omitempty"`
	Kind       string `json:"kind"` // thinking | tool | agent | plan
	Name       string `json:"name,omitempty"`
	Title      string `json:"title,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Input      string `json:"input,omitempty"`
	Output     string `json:"output,omitempty"`
	Status     string `json:"status,omitempty"` // running | done | error
	At         int64  `json:"at,omitempty"`
	EndedAt    int64  `json:"endedAt,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// MessageImage：消息携带的结构化图片元信息。
type MessageImage struct {
	URL    string `json:"url,omitempty"`
	Mime   string `json:"mime,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Thumb  string `json:"thumb,omitempty"`
}

// ApprovalOption：批准卡附带的可选授权选项。
type ApprovalOption struct {
	ID   string `json:"id"`
	Kind string `json:"kind,omitempty"`
	Name string `json:"name"`
}

// ApprovalAnswer：手机端带选项 / 档位 / 修改建议的审批回答。
type ApprovalAnswer struct {
	Allow    bool
	OptionID string
	Choice   string // approve-plan: manual | acceptEdits | deny
	Feedback string
}

// SendImagePayload：sessions.send 接收的已解析图片附件。
type SendImagePayload struct {
	Mime   string `json:"mime,omitempty"`
	Data   string `json:"data,omitempty"`  // 纯 base64 或 data URL
	URL    string `json:"url,omitempty"`   // 已通过 sessions.image.* 导入的 chat-asset://images/...
	Thumb  string `json:"thumb,omitempty"` // data:image/... 预览图
	Name   string `json:"name,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ChangedFile：工作区单个文件的 Git 变更与 Unified Diff 片段。
type ChangedFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"` // M | A | D | R | ?
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// SessionChanges：sessions.changes 的工作区变更树与 Diff 结果（不包含本机绝对路径）。
type SessionChanges struct {
	Available bool          `json:"available"`
	Branch    string        `json:"branch,omitempty"`
	Project   string        `json:"project,omitempty"`
	Additions int           `json:"additions"`
	Deletions int           `json:"deletions"`
	Files     []ChangedFile `json:"files"`
	Truncated bool          `json:"truncated,omitempty"`
	Reason    string        `json:"reason,omitempty"`
}

// ImportedChatImage：分块导入桌面端聊天图片素材库后的引用描述。
type ImportedChatImage struct {
	URL    string `json:"url"`
	Mime   string `json:"mime"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ChatImageChunk：sessions.image.get 分块读取结果。
type ChatImageChunk struct {
	URL    string `json:"url"`
	Mime   string `json:"mime"`
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
	Data   string `json:"data"`
	Done   bool   `json:"done"`
}

// ---- 可选扩展接口（与 SessionSource 正交，兼容所有既有测试桩） ----

type historyPaginationExtensions interface {
	HistoryPage(ctx context.Context, id string, beforeSeq *int, beforeID string, limit int) (SessionHistory, error)
}

type approvalOptionsExtensions interface {
	ApprovalWithOptions(ctx context.Context, id, approvalID string, ans ApprovalAnswer) error
}

type imageSendExtensions interface {
	SendWithImages(ctx context.Context, id, text string, images []SendImagePayload) error
}

type chatAssetExtensions interface {
	ImportChatImage(ctx context.Context, sessionID, mime string, raw []byte) (ImportedChatImage, error)
	ReadChatImageChunk(ctx context.Context, assetURL string, offset int64, length int) (ChatImageChunk, error)
}

type gitChangesExtensions interface {
	Changes(ctx context.Context, id string) (SessionChanges, error)
}

// ---- 辅助校验与裁剪 ----

func allowedImageMime(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png", "image/jpeg", "image/jpg", "image/webp", "image/gif":
		return true
	}
	return false
}

func normalizeImageMime(mime string) string {
	m := strings.ToLower(strings.TrimSpace(mime))
	if m == "image/jpg" {
		return "image/jpeg"
	}
	return m
}

func parseSendImages(raw []json.RawMessage) ([]SendImagePayload, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > maxSendImages {
		return nil, errCode(CodeBadInput, "too many images")
	}
	out := make([]SendImagePayload, 0, len(raw))
	for _, item := range raw {
		var p SendImagePayload
		if err := json.Unmarshal(item, &p); err != nil {
			return nil, errCode(CodeBadInput, "invalid image payload")
		}
		p.Mime = normalizeImageMime(p.Mime)
		p.URL = strings.TrimSpace(p.URL)
		p.Data = strings.TrimSpace(p.Data)
		p.Thumb = strings.TrimSpace(p.Thumb)
		p.Name = clipText(strings.TrimSpace(p.Name), 120)
		if p.URL != "" {
			if !strings.HasPrefix(p.URL, "chat-asset://images/") || strings.Contains(p.URL, "..") {
				return nil, errCode(CodeBadInput, "invalid image asset url")
			}
		} else {
			if !allowedImageMime(p.Mime) || p.Data == "" {
				return nil, errCode(CodeBadInput, "image mime and data are required")
			}
			if len(p.Data) > maxImageInlineBytes {
				return nil, errCode(CodeBadInput, "inline image exceeds frame limit; use chunked upload")
			}
		}
		if p.Thumb != "" && (!strings.HasPrefix(p.Thumb, "data:image/") || len(p.Thumb) > 48<<10) {
			p.Thumb = ""
		}
		out = append(out, p)
	}
	return out, nil
}

func sanitizeApproval(a PendingApproval) PendingApproval {
	out := PendingApproval{
		ID:              clipText(a.ID, 128),
		Kind:            clipText(a.Kind, 32),
		Summary:         clipText(a.Summary, 4096),
		Tool:            clipText(a.Tool, 64),
		CanApprovePlan:  a.CanApprovePlan,
		CanAllowSession: a.CanAllowSession,
	}
	if len(a.Options) > 0 {
		limit := len(a.Options)
		if limit > maxApprovalOptions {
			limit = maxApprovalOptions
		}
		out.Options = make([]ApprovalOption, 0, limit)
		for _, opt := range a.Options[:limit] {
			if opt.ID == "" {
				continue
			}
			out.Options = append(out.Options, ApprovalOption{
				ID:   clipText(opt.ID, 64),
				Kind: clipText(opt.Kind, 32),
				Name: clipText(opt.Name, 120),
			})
		}
	}
	return out
}

func sanitizeApprovals(in []PendingApproval) []PendingApproval {
	if len(in) == 0 {
		return []PendingApproval{}
	}
	out := make([]PendingApproval, 0, len(in))
	for _, a := range in {
		out = append(out, sanitizeApproval(a))
	}
	return out
}

func sanitizeTraceItems(in []TraceItem) []TraceItem {
	if len(in) == 0 {
		return nil
	}
	limit := len(in)
	if limit > maxTraceItemsPerMsg {
		in = in[limit-maxTraceItemsPerMsg:]
	}
	out := make([]TraceItem, 0, len(in))
	for _, it := range in {
		kind := strings.TrimSpace(it.Kind)
		switch kind {
		case "thinking", "tool", "agent", "plan":
		default:
			kind = "tool"
		}
		status := strings.TrimSpace(it.Status)
		switch status {
		case "running", "done", "error":
		default:
			if status == "start" {
				status = "running"
			} else if status == "completed" {
				status = "done"
			} else if status != "" {
				status = clipText(status, 24)
			}
		}
		out = append(out, TraceItem{
			ID:         clipText(it.ID, 96),
			Kind:       kind,
			Name:       clipText(it.Name, 80),
			Title:      clipText(it.Title, 200),
			Detail:     clipText(it.Detail, 1200),
			Input:      clipText(it.Input, maxTraceFieldBytes),
			Output:     clipText(it.Output, maxTraceFieldBytes),
			Status:     status,
			At:         it.At,
			EndedAt:    it.EndedAt,
			DurationMs: it.DurationMs,
		})
	}
	return out
}

func sanitizeMessageImages(in []MessageImage) []MessageImage {
	if len(in) == 0 {
		return nil
	}
	if len(in) > maxSendImages {
		in = in[:maxSendImages]
	}
	out := make([]MessageImage, 0, len(in))
	for _, img := range in {
		if img.URL == "" && img.Thumb == "" {
			continue
		}
		thumb := img.Thumb
		if len(thumb) > 32<<10 {
			thumb = ""
		}
		out = append(out, MessageImage{
			URL:    clipText(img.URL, 256),
			Mime:   clipText(img.Mime, 40),
			Width:  img.Width,
			Height: img.Height,
			Thumb:  thumb,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func estimateMessageSize(m HistoryMessage) int {
	sz := len(m.Text) + 128
	for _, t := range m.Trace {
		sz += len(t.Title) + len(t.Detail) + len(t.Input) + len(t.Output) + 64
	}
	for _, im := range m.ImageItems {
		sz += len(im.URL) + len(im.Thumb) + 32
	}
	return sz
}

func sanitizeChanges(in SessionChanges) SessionChanges {
	out := SessionChanges{
		Available: in.Available,
		Branch:    clipText(in.Branch, 120),
		Project:   clipText(in.Project, 120),
		Additions: in.Additions,
		Deletions: in.Deletions,
		Files:     make([]ChangedFile, 0, len(in.Files)),
		Truncated: in.Truncated,
		Reason:    clipText(in.Reason, 200),
	}
	budget := maxTotalChangesBytes
	for i, f := range in.Files {
		if i >= maxChangedFiles {
			out.Truncated = true
			break
		}
		patch := f.Patch
		trunc := f.Truncated
		if len(patch) > maxFilePatchBytes {
			patch = clipText(patch, maxFilePatchBytes)
			trunc = true
		}
		if len(patch) > budget {
			if budget > 0 {
				patch = clipText(patch, budget)
			} else {
				patch = ""
			}
			trunc = true
			out.Truncated = true
		}
		budget -= len(patch)
		if budget < 0 {
			budget = 0
		}
		out.Files = append(out.Files, ChangedFile{
			Path:      clipText(f.Path, 512),
			Status:    clipText(f.Status, 8),
			Additions: f.Additions,
			Deletions: f.Deletions,
			Patch:     patch,
			Truncated: trunc,
		})
	}
	return out
}

// ---- 聊天图片分块暂存上传（sessions.image.start/chunk/finish） ----

type incomingChatImage struct {
	id        string
	sessionID string
	mime      string
	size      int64
	buf       []byte
	conn      *conn
}

type imageUploadStore struct {
	mu      sync.Mutex
	pending map[string]*incomingChatImage
}

func newImageUploadStore() *imageUploadStore {
	return &imageUploadStore{pending: map[string]*incomingChatImage{}}
}

func (u *imageUploadStore) abortConn(c *conn) {
	if u == nil || c == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for id, item := range u.pending {
		if item.conn == c {
			delete(u.pending, id)
		}
	}
}

func (u *imageUploadStore) start(c *conn, sessionID, mime string, size int64) (string, error) {
	if !allowedImageMime(mime) {
		return "", errCode(CodeBadInput, "unsupported image mime")
	}
	if size <= 0 || size > maxImageUploadBytes {
		return "", errCode(CodeBadInput, "image size is invalid or exceeds 10 MiB")
	}
	id := newFileID()
	item := &incomingChatImage{
		id:        id,
		sessionID: sessionID,
		mime:      normalizeImageMime(mime),
		size:      size,
		buf:       make([]byte, 0, int(size)),
		conn:      c,
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	active := 0
	for _, cur := range u.pending {
		if cur.conn == c {
			active++
		}
	}
	if active >= maxUploadsPerConn {
		return "", errCode(CodeForbidden, "too many active image uploads")
	}
	u.pending[id] = item
	return id, nil
}

func (u *imageUploadStore) appendChunk(c *conn, id string, offset int64, raw []byte) (int64, error) {
	if len(raw) == 0 || int64(len(raw)) > FileMaxChunk {
		return 0, errCode(CodeBadInput, "chunk size is invalid")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	item := u.pending[id]
	if item == nil {
		return 0, errCode(CodeNotFound, "image upload not found")
	}
	if item.conn != c {
		return 0, errCode(CodeForbidden, "upload belongs to another connection")
	}
	if offset != int64(len(item.buf)) {
		return 0, errCode(CodeBadInput, "unexpected chunk offset")
	}
	if offset+int64(len(raw)) > item.size || offset+int64(len(raw)) > maxImageUploadBytes {
		return 0, errCode(CodeBadInput, "image upload exceeded declared size")
	}
	item.buf = append(item.buf, raw...)
	return int64(len(item.buf)), nil
}

func (u *imageUploadStore) takeFinish(c *conn, id, wantSHA string) (*incomingChatImage, error) {
	u.mu.Lock()
	item := u.pending[id]
	if item == nil {
		u.mu.Unlock()
		return nil, errCode(CodeNotFound, "image upload not found")
	}
	if item.conn != c {
		u.mu.Unlock()
		return nil, errCode(CodeForbidden, "upload belongs to another connection")
	}
	if int64(len(item.buf)) != item.size {
		u.mu.Unlock()
		return nil, errCode(CodeBadInput, "image upload is incomplete")
	}
	delete(u.pending, id)
	u.mu.Unlock()

	if wantSHA != "" {
		sum := sha256.Sum256(item.buf)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(wantSHA)) {
			return nil, errCode(CodeBadInput, "sha256 mismatch")
		}
	}
	return item, nil
}

// ---- RPC 分发函数 ----

type imageStartParams struct {
	SessionID string `json:"sessionId"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
}

type imageChunkParams struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
	Data   string `json:"data"`
}

type imageFinishParams struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256,omitempty"`
}

type imageGetParams struct {
	URL    string `json:"url"`
	Offset int64  `json:"offset"`
	Length int    `json:"length"`
}

func (s *Service) doImageStart(ctx context.Context, c *conn, raw json.RawMessage) (any, error) {
	var in imageStartParams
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
	if _, ok := src.(chatAssetExtensions); !ok {
		return nil, errCode(CodeUnavailable, "chat image upload is not available")
	}
	// 确认会话存在
	if _, err := src.History(ctx, in.SessionID); err != nil {
		return nil, mapSourceErr(err)
	}
	if s.imgUploads == nil {
		return nil, errCode(CodeUnavailable, "image uploads are not initialized")
	}
	id, uerr := s.imgUploads.start(c, in.SessionID, in.Mime, in.Size)
	if uerr != nil {
		return nil, uerr
	}
	return map[string]any{"id": id, "maxChunk": FileMaxChunk}, nil
}

func (s *Service) doImageChunk(c *conn, raw json.RawMessage) (any, error) {
	var in imageChunkParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if in.ID == "" {
		return nil, errCode(CodeBadInput, "id is required")
	}
	if s.imgUploads == nil {
		return nil, errCode(CodeUnavailable, "image uploads are not initialized")
	}
	rawBytes, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil {
		return nil, errCode(CodeBadInput, "data must be base64")
	}
	n, uerr := s.imgUploads.appendChunk(c, in.ID, in.Offset, rawBytes)
	if uerr != nil {
		return nil, uerr
	}
	return map[string]any{"received": n}, nil
}

func (s *Service) doImageFinish(ctx context.Context, c *conn, raw json.RawMessage) (any, error) {
	var in imageFinishParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	if in.ID == "" {
		return nil, errCode(CodeBadInput, "id is required")
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(chatAssetExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "chat image upload is not available")
	}
	if s.imgUploads == nil {
		return nil, errCode(CodeUnavailable, "image uploads are not initialized")
	}
	item, uerr := s.imgUploads.takeFinish(c, in.ID, in.SHA256)
	if uerr != nil {
		return nil, uerr
	}
	res, ierr := ext.ImportChatImage(ctx, item.sessionID, item.mime, item.buf)
	if ierr != nil {
		return nil, mapSourceErr(ierr)
	}
	return res, nil
}

func (s *Service) doImageGet(ctx context.Context, raw json.RawMessage) (any, error) {
	var in imageGetParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	assetURL := strings.TrimSpace(in.URL)
	if assetURL == "" || !strings.HasPrefix(assetURL, "chat-asset://images/") || strings.Contains(assetURL, "..") {
		return nil, errCode(CodeBadInput, "invalid asset url")
	}
	if in.Offset < 0 {
		return nil, errCode(CodeBadInput, "offset is invalid")
	}
	length := in.Length
	if length <= 0 || length > maxImageReadChunk {
		length = maxImageReadChunk
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	ext, ok := src.(chatAssetExtensions)
	if !ok {
		return nil, errCode(CodeUnavailable, "chat image reading is not available")
	}
	chunk, rerr := ext.ReadChatImageChunk(ctx, assetURL, in.Offset, length)
	if rerr != nil {
		return nil, mapSourceErr(rerr)
	}
	return chunk, nil
}

func (s *Service) doChanges(ctx context.Context, raw json.RawMessage) (any, error) {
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
	ext, ok := src.(gitChangesExtensions)
	if !ok {
		return SessionChanges{Available: false, Files: []ChangedFile{}, Reason: "unsupported"}, nil
	}
	res, cerr := ext.Changes(ctx, in.SessionID)
	if cerr != nil {
		return nil, mapSourceErr(cerr)
	}
	return sanitizeChanges(res), nil
}
