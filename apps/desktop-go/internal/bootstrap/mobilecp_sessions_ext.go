package bootstrap

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatassets"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var safeAssetFileRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type mainchatApproveDetailView interface {
	ApproveDetail(ctx context.Context, id string, token cr.AttemptToken, approval string, allow bool, optionID, feedback string) error
}

// SetChatAssets 注入桌面聊天图片素材库与 images 目录，支持手机端多模态图片上传与读取。
func (m *mobilecpSessionSource) SetChatAssets(lib *chatassets.Library, imagesDir string) {
	m.chatAssets = lib
	m.chatImagesDir = strings.TrimSpace(imagesDir)
}

func (m *mobilecpSessionSource) resolveProjectName(projectID, cwd string) (string, string) {
	if m.projects == nil {
		if cwd != "" {
			return "", filepath.Base(filepath.Clean(cwd))
		}
		return "", ""
	}
	if pid := strings.TrimSpace(projectID); pid != "" {
		if p, ok := m.projects.Get(pid); ok {
			name := strings.TrimSpace(p.Name)
			if name == "" && p.Primary != "" {
				name = filepath.Base(p.Primary)
			}
			return pid, name
		}
		return pid, ""
	}
	if strings.TrimSpace(cwd) != "" {
		if p, ok := m.projects.FindContaining(cwd); ok {
			name := strings.TrimSpace(p.Name)
			if name == "" && p.Primary != "" {
				name = filepath.Base(p.Primary)
			}
			return p.ID, name
		}
	}
	return "", ""
}

// ---- 历史分页（historyPaginationExtensions） ----

func (m *mobilecpSessionSource) HistoryPage(ctx context.Context, id string, beforeSeq *int, beforeID string, limit int) (mobilecp.SessionHistory, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionHistory{}, err
	}
	if limit <= 0 || limit > mobilecpHistoryLimit {
		limit = mobilecpHistoryLimit
	}
	isOlderPage := (beforeSeq != nil && *beforeSeq > 0) || beforeID != ""
	beforeSeqVal := 0
	if beforeSeq != nil {
		beforeSeqVal = *beforeSeq
	}
	if strings.HasPrefix(id, mobilecpConvPrefix) {
		return m.convHistoryPage(id[len(mobilecpConvPrefix):], beforeSeqVal, beforeID, limit, isOlderPage)
	}
	if strings.HasPrefix(id, mobilecpTabPrefix) {
		return m.tabHistoryPage(id[len(mobilecpTabPrefix):], beforeSeqVal, beforeID, limit, isOlderPage)
	}
	return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) convHistoryPage(cid string, beforeSeq int, beforeID string, limit int, olderOnly bool) (mobilecp.SessionHistory, error) {
	meta, preview, ok := m.convMeta(cid)
	if !ok {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	if m.store == nil {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	raw, startSeq, more, _, err := m.store.MessagesWindow(cid, beforeSeq, beforeID, limit)
	if err != nil {
		if errors.Is(err, convstore.ErrNotFound) || errors.Is(err, convstore.ErrBadID) {
			return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
		}
		return mobilecp.SessionHistory{}, err
	}
	pid, pname := m.resolveProjectName(meta.ProjectID, meta.Cwd)
	h := mobilecp.SessionHistory{
		Session: mobilecp.SessionSummary{
			ID:          mobilecpConvPrefix + cid,
			Kind:        mobilecp.KindConversation,
			Title:       conversationTitle(meta, preview),
			Status:      mobilecp.StatusIdle,
			Backend:     meta.Backend,
			ProjectID:   pid,
			ProjectName: pname,
			UpdatedAt:   meta.UpdatedAt,
		},
		Events:    make([]mobilecp.HistoryMessage, 0, len(raw)),
		Approvals: []mobilecp.PendingApproval{},
		Questions: []mobilecp.PendingQuestion{},
		More:      more,
	}
	sid := mobilecpConvPrefix + cid
	seen := make(map[string]bool, len(raw))
	for i, r := range raw {
		msg := convStoredMessage(cid, startSeq+i-1, r)
		msg.Seq = startSeq + i
		mid := convMessageID(cid, r, startSeq+i-1)
		seen[mid] = true
		h.Events = append(h.Events, msg)
	}
	if !olderOnly {
		m.mu.Lock()
		if m.seen == nil {
			m.seen = map[string]map[string]bool{}
		}
		if m.seenInit == nil {
			m.seenInit = map[string]bool{}
		}
		cur := m.seen[sid]
		if cur == nil {
			m.seen[sid] = seen
		} else {
			for k := range seen {
				cur[k] = true
			}
		}
		m.seenInit[sid] = true
		m.mu.Unlock()
	}

		if rt, rerr := m.runtimeState(cid); rerr == nil {
		h.Session.Status = runtimeStatus(rt)
		h.Session.PendingApprovals = convPendingApprovalCount(rt)
		if rt.Backend != "" {
			h.Session.Backend = rt.Backend
		}
		h.Session.Model, h.Session.ModelLabel, h.Session.Effort = m.summarizeConvModel(meta, &rt)
		if !olderOnly {
			if pmsg, pok := convPartialMessage(cid, rt); pok {
				h.Events = append(h.Events, pmsg)
			}
			if len(rt.Approvals) > 0 {
				info := map[string]cr.ApprovalInfo{}
				for _, a := range rt.ApprovalDetails {
					info[a.ID] = a
				}
				for _, aid := range rt.Approvals {
					h.Approvals = append(h.Approvals, convApproval(aid, info[aid]))
				}
			} else if rt.Recovery.Kind == cr.RecoveryError {
				app := mobilecp.PendingApproval{ID: mobilecpPendingApproval, Kind: "plan", Summary: rt.Recovery.Detail}
				if app.Summary == "" {
					app.Summary = "recovery"
				}
				h.Approvals = append(h.Approvals, app)
			}
		}
		if qs := m.pendingQuestionsForSession(sid); len(qs) > 0 {
			h.Session.PendingApprovals += len(qs)
			h.Session.Status = mobilecp.StatusWaitingApproval
			if !olderOnly {
				h.Questions = qs
				m.markQuestionsSeen(sid, qs)
			}
		}
	} else if isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
		if tid := m.lookupMirrorTab(cid, meta); tid != "" {
			if tabH, terr := m.tabHistoryPage(tid, 0, "", limit, olderOnly); terr == nil {
				h.Session.Status = tabH.Session.Status
				h.Session.PendingApprovals = tabH.Session.PendingApprovals
				if tabH.Session.Backend != "" {
					h.Session.Backend = tabH.Session.Backend
				}
				if h.Session.ProjectID == "" {
					h.Session.ProjectID = tabH.Session.ProjectID
					h.Session.ProjectName = tabH.Session.ProjectName
				}
				if !olderOnly {
					h.Approvals = tabH.Approvals
					h.Questions = tabH.Questions
					if len(tabH.Events) > 0 && tabH.Events[len(tabH.Events)-1].Partial {
						h.Events = append(h.Events, tabH.Events[len(tabH.Events)-1])
					}
				}
			}
		}
	} else if qs := m.pendingQuestionsForSession(sid); len(qs) > 0 {
		h.Session.PendingApprovals += len(qs)
		h.Session.Status = mobilecp.StatusWaitingApproval
		if !olderOnly {
			h.Questions = qs
			m.markQuestionsSeen(sid, qs)
		}
	}
	return h, nil
}

func (m *mobilecpSessionSource) tabHistoryPage(tid string, beforeSeq int, beforeID string, limit int, olderOnly bool) (mobilecp.SessionHistory, error) {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	var view mobilecpTabView
	var ok bool
	if err := callOrchSafe(func() {
		if !orch.HasTab(tid) {
			return
		}
		v := mobilecpTabView{id: tid}
		items, _ := orch.ListTabs().Get("tabs").([]any)
		for _, x := range items {
			o, _ := x.(*util.Obj)
			if o != nil && util.Str(o.Get("id")) == tid {
				v.title = util.Str(o.Get("title"))
				v.backend = util.Str(o.Get("backend"))
				v.projectID = util.Str(o.Get("projectId"))
				v.cwd = util.Str(o.Get("cwd"))
				v.status = tabStatus(o, orch)
				updatedAt, _ := util.Num(o.Get("updatedAt"))
				v.updatedAt = int64(updatedAt)
				break
			}
		}
		v.messages = orch.TabMessages(tid)
		v.perms = orch.PendingPermissionList()
		view = v
		ok = true
	}); err != nil || !ok {
		return mobilecp.SessionHistory{}, mobilecp.ErrSessionNotFound
	}
	sid := mobilecpTabPrefix + tid
	pid, pname := m.resolveProjectName(view.projectID, view.cwd)
	h := mobilecp.SessionHistory{
		Session: mobilecp.SessionSummary{
			ID:          sid,
			Kind:        mobilecp.KindAgentTab,
			Title:       view.title,
			Status:      view.status,
			Backend:     view.backend,
			ProjectID:   pid,
			ProjectName: pname,
			UpdatedAt:   view.updatedAt,
		},
		Events:    make([]mobilecp.HistoryMessage, 0, limit),
		Approvals: []mobilecp.PendingApproval{},
		Questions: []mobilecp.PendingQuestion{},
	}
	msgs := view.messages
	end := len(msgs)
	if beforeID != "" {
		for i := len(msgs) - 1; i >= 0; i-- {
			if util.Str(msgs[i].Get("id")) == beforeID {
				end = i
				break
			}
		}
	} else if beforeSeq > 0 && beforeSeq-1 < end {
		end = beforeSeq - 1
	}
	start := 0
	if limit > 0 && end > limit {
		start = end - limit
	}
	h.More = start > 0
	for i := start; i < end; i++ {
		hm := tabMessage(msgs[i])
		hm.Seq = i + 1
		h.Events = append(h.Events, hm)
	}
	if !olderOnly {
		for _, p := range view.perms {
			if p.TabID == tid {
				h.Approvals = append(h.Approvals, tabApproval(p))
			}
		}
		h.Session.PendingApprovals = len(h.Approvals)
		m.mu.Lock()
		partial := m.tabPartial[sid]
		liveTraces := append([]mobilecp.TraceItem(nil), m.tabLiveTraces[sid]...)
		m.mu.Unlock()
		if partial != "" || len(liveTraces) > 0 {
			h.Events = append(h.Events, mobilecp.HistoryMessage{
				ID:        tabPartialMessageID(tid),
				Role:      "assistant",
				Text:      clipRunes(partial, mobilecpTextLimit),
				Trace:     liveTraces,
				Timestamp: time.Now().UnixMilli(),
				Partial:   true,
			})
		}
		m.markApprovalsSeen(sid, h.Approvals)
		if qs := m.pendingQuestionsForSession(sid); len(qs) > 0 {
			h.Questions = qs
			h.Session.PendingApprovals += len(qs)
			h.Session.Status = mobilecp.StatusWaitingApproval
			m.markQuestionsSeen(sid, qs)
		}
	} else {
		for _, p := range view.perms {
			if p.TabID == tid {
				h.Session.PendingApprovals++
			}
		}
		if qs := m.pendingQuestionsForSession(sid); len(qs) > 0 {
			h.Session.PendingApprovals += len(qs)
			h.Session.Status = mobilecp.StatusWaitingApproval
		}
	}
	return h, nil
}

// ---- 细粒度审批（approvalOptionsExtensions） ----

func (m *mobilecpSessionSource) ApprovalWithOptions(ctx context.Context, id, approvalID string, ans mobilecp.ApprovalAnswer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				return m.approveTabWithOptions(id, tid, approvalID, ans)
			}
			return mobilecp.ErrSessionNotFound
		}
		st, err := m.runtimeState(cid)
		if err != nil {
			return err
		}
		if approvalID == mobilecpPendingApproval {
			if st.Recovery.Kind != cr.RecoveryError {
				return mobilecp.ErrSessionNotFound
			}
			return planDesktopOnlyErr("recovery is only handled on the desktop")
		}
		if !hasString(st.Approvals, approvalID) {
			return mobilecp.ErrSessionNotFound
		}
		var detail cr.ApprovalInfo
		for _, a := range st.ApprovalDetails {
			if a.ID == approvalID {
				detail = a
				break
			}
		}
		optID := strings.TrimSpace(ans.OptionID)
		if ans.Allow && (optID == "allow_session" || optID == "allow_always") {
			// 若 ACP 提供了原生 allow_always 选项，映射到原生 optionId；managed "api" 认识 "allow_session"。
			mapped := ""
			for _, o := range detail.Options {
				if o.Kind == "allow_always" {
					mapped = o.ID
					break
				}
			}
			if mapped != "" {
				optID = mapped
			}
			if detail.Tool != "" {
				m.grantSessionTool(id, detail.Tool)
			}
		}
		fb := ""
		if !ans.Allow {
			fb = strings.TrimSpace(ans.Feedback)
		}
		if dv, ok := m.runtimes.(mainchatApproveDetailView); ok {
			if err := dv.ApproveDetail(ctx, cid, st.Token, approvalID, ans.Allow, optID, fb); err != nil {
				return err
			}
		} else if optID != "" {
			if err := m.runtimes.ApproveOption(ctx, cid, st.Token, approvalID, ans.Allow, optID); err != nil {
				return err
			}
		} else {
			if err := m.runtimes.Approve(ctx, cid, st.Token, approvalID, ans.Allow); err != nil {
				return err
			}
		}
		return nil
	case strings.HasPrefix(id, mobilecpTabPrefix):
		return m.approveTabWithOptions(id, id[len(mobilecpTabPrefix):], approvalID, ans)
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) approveTabWithOptions(sessionID, tid, approvalID string, ans mobilecp.ApprovalAnswer) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var perm harness.PendingPerm
	var ok bool
	if err := callOrchSafe(func() {
		if !orch.HasTab(tid) {
			return
		}
		for _, p := range orch.PendingPermissionList() {
			if p.TabID == tid && p.ID == approvalID {
				perm = p
				ok = true
				return
			}
		}
	}); err != nil || !ok {
		return mobilecp.ErrSessionNotFound
	}

	if perm.Kind == "approve-plan" {
		choice := strings.TrimSpace(ans.Choice)
		if ans.Allow {
			if choice == "" {
				choice = "manual"
			}
			if choice != "manual" && choice != "acceptEdits" {
				return planDesktopOnlyErr("invalid plan choice")
			}
		} else {
			choice = "deny"
		}
		var done bool
		if err := callOrchSafe(func() {
			done = orch.ReplyApprovePlan(tid, approvalID, choice)
		}); err != nil || !done {
			return mobilecp.ErrSessionNotFound
		}
		if !ans.Allow && strings.TrimSpace(ans.Feedback) != "" {
			fb := strings.TrimSpace(ans.Feedback)
			go func() {
				time.Sleep(150 * time.Millisecond)
				_ = callOrchSafe(func() { _ = orch.SendTab(tid, fb, nil, true) })
			}()
		}
		return nil
	}

	optID := strings.TrimSpace(ans.OptionID)
	nativeOptID := ""
	if ans.Allow && (optID == "allow_session" || optID == "allow_always") {
		for _, o := range perm.Options {
			if o.Kind == "allow_always" {
				nativeOptID = o.ID
				break
			}
		}
		if perm.ToolName != "" {
			m.grantSessionTool(sessionID, perm.ToolName)
		}
	} else if optID != "" && optID != "allow_once" && optID != "reject_once" {
		nativeOptID = optID
	}

	reason := ""
	if !ans.Allow {
		reason = strings.TrimSpace(ans.Feedback)
	}
	var done bool
	if err := callOrchSafe(func() {
		if nativeOptID != "" {
			done = orch.ReplyPermissionOption(tid, approvalID, ans.Allow, reason, "", nativeOptID)
			return
		}
		done = orch.ReplyPermission(tid, approvalID, ans.Allow, reason, "")
	}); err != nil || !done {
		return mobilecp.ErrSessionNotFound
	}
	return nil
}

func (m *mobilecpSessionSource) grantSessionTool(sessionID, toolName string) {
	if sessionID == "" || toolName == "" {
		return
	}
	m.mu.Lock()
	if m.sessionToolGrants == nil {
		m.sessionToolGrants = map[string]map[string]bool{}
	}
	g := m.sessionToolGrants[sessionID]
	if g == nil {
		g = map[string]bool{}
		m.sessionToolGrants[sessionID] = g
	}
	g[toolName] = true
	m.mu.Unlock()
}

func (m *mobilecpSessionSource) isSessionToolGranted(sessionID, toolName string) bool {
	if sessionID == "" || toolName == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionToolGrants[sessionID][toolName]
}

// ---- 多模态聊天图片导入、分块读取与带图发送（chatAssetExtensions & imageSendExtensions） ----

func (m *mobilecpSessionSource) resolveAssetFilePath(assetURL string) (string, string, error) {
	const prefix = "chat-asset://images/"
	if !strings.HasPrefix(assetURL, prefix) {
		return "", "", mobilecp.NewError(mobilecp.CodeBadInput, "invalid asset url")
	}
	name := strings.TrimPrefix(assetURL, prefix)
	if !safeAssetFileRe.MatchString(name) {
		return "", "", mobilecp.NewError(mobilecp.CodeBadInput, "invalid asset filename")
	}
	mime := mimeForExt(filepath.Ext(name))
	if mime == "" {
		return "", "", mobilecp.NewError(mobilecp.CodeBadInput, "unsupported image type")
	}
	dir := strings.TrimSpace(m.chatImagesDir)
	if dir == "" {
		return "", "", mobilecp.NewError(mobilecp.CodeUnavailable, "chat image store is not configured")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	target := filepath.Join(absDir, name)
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		realDir = absDir
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", mobilecp.NewError(mobilecp.CodeNotFound, "image not found")
		}
		return "", "", err
	}
	rel, err := filepath.Rel(realDir, realTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", mobilecp.NewError(mobilecp.CodeForbidden, "asset path escapes store")
	}
	return realTarget, mime, nil
}

func mimeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	}
	return ""
}

func (m *mobilecpSessionSource) ImportChatImage(ctx context.Context, sessionID, mime string, raw []byte) (mobilecp.ImportedChatImage, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.ImportedChatImage{}, err
	}
	if m.chatAssets == nil {
		return mobilecp.ImportedChatImage{}, mobilecp.NewError(mobilecp.CodeUnavailable, "chat image library is not available")
	}
	cid := strings.TrimPrefix(sessionID, mobilecpConvPrefix)
	item, err := m.chatAssets.ImportImage(chatassets.ImportReq{
		Mime:           mime,
		Data:           base64.StdEncoding.EncodeToString(raw),
		ConversationID: cid,
	})
	if err != nil {
		return mobilecp.ImportedChatImage{}, mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
	}
	w, h := decodeImageDims(raw)
	return mobilecp.ImportedChatImage{
		URL:    "chat-asset://images/" + item.File,
		Mime:   mime,
		Width:  w,
		Height: h,
	}, nil
}

func (m *mobilecpSessionSource) ReadChatImageChunk(ctx context.Context, assetURL string, offset int64, length int) (mobilecp.ChatImageChunk, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.ChatImageChunk{}, err
	}
	path, mime, err := m.resolveAssetFilePath(assetURL)
	if err != nil {
		return mobilecp.ChatImageChunk{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return mobilecp.ChatImageChunk{}, mobilecp.NewError(mobilecp.CodeNotFound, "image not found")
		}
		return mobilecp.ChatImageChunk{}, err
	}
	if !st.Mode().IsRegular() {
		return mobilecp.ChatImageChunk{}, mobilecp.NewError(mobilecp.CodeForbidden, "not a regular image file")
	}
	size := st.Size()
	if offset > size {
		return mobilecp.ChatImageChunk{}, mobilecp.NewError(mobilecp.CodeBadInput, "offset beyond file size")
	}
	f, err := os.Open(path)
	if err != nil {
		return mobilecp.ChatImageChunk{}, err
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return mobilecp.ChatImageChunk{}, err
		}
	}
	buf := make([]byte, length)
	n, rerr := io.ReadFull(f, buf)
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
		return mobilecp.ChatImageChunk{}, rerr
	}
	done := offset+int64(n) >= size
	return mobilecp.ChatImageChunk{
		URL:    assetURL,
		Mime:   mime,
		Size:   size,
		Offset: offset,
		Data:   base64.StdEncoding.EncodeToString(buf[:n]),
		Done:   done,
	}, nil
}

func decodeImageDims(raw []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(strings.NewReader(string(raw)))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func (m *mobilecpSessionSource) resolveSendImage(ctx context.Context, sessionID string, img mobilecp.SendImagePayload) (mime string, rawB64 string, dataURL string, url string, thumb string, w int, h int, err error) {
	if img.URL != "" {
		path, resolvedMime, rerr := m.resolveAssetFilePath(img.URL)
		if rerr != nil {
			return "", "", "", "", "", 0, 0, rerr
		}
		bytes, rerr := os.ReadFile(path)
		if rerr != nil {
			return "", "", "", "", "", 0, 0, rerr
		}
		if len(bytes) > chatassets.ImportMaxBytes {
			return "", "", "", "", "", 0, 0, mobilecp.NewError(mobilecp.CodeBadInput, "image is too large")
		}
		rawB64 = base64.StdEncoding.EncodeToString(bytes)
		mime = resolvedMime
		dataURL = "data:" + mime + ";base64," + rawB64
		url = img.URL
		w, h = img.Width, img.Height
		if w == 0 || h == 0 {
			w, h = decodeImageDims(bytes)
		}
		thumb = img.Thumb
		if thumb == "" && len(rawB64) <= 600_000 {
			thumb = dataURL
		}
		return mime, rawB64, dataURL, url, thumb, w, h, nil
	}

	mime = img.Mime
	data := strings.TrimSpace(img.Data)
	if strings.HasPrefix(data, "data:") {
		if idx := strings.Index(data, ";base64,"); idx > 0 {
			if mime == "" {
				mime = strings.TrimPrefix(data[:idx], "data:")
			}
			rawB64 = data[idx+len(";base64,"):]
		}
	} else {
		rawB64 = data
	}
	if mime == "" || rawB64 == "" {
		return "", "", "", "", "", 0, 0, mobilecp.NewError(mobilecp.CodeBadInput, "invalid inline image")
	}
	decoded, derr := base64.StdEncoding.DecodeString(rawB64)
	if derr != nil || !chatassets.ImageMagicMatches(mime, decoded) {
		return "", "", "", "", "", 0, 0, mobilecp.NewError(mobilecp.CodeBadInput, "image bytes do not match mime")
	}
	dataURL = "data:" + mime + ";base64," + rawB64
	w, h = img.Width, img.Height
	if w == 0 || h == 0 {
		w, h = decodeImageDims(decoded)
	}
	thumb = img.Thumb
	if thumb == "" && len(rawB64) <= 600_000 {
		thumb = dataURL
	}
	if m.chatAssets != nil {
		if imp, ierr := m.ImportChatImage(ctx, sessionID, mime, decoded); ierr == nil {
			url = imp.URL
		}
	}
	return mime, rawB64, dataURL, url, thumb, w, h, nil
}

func (m *mobilecpSessionSource) SendWithImages(ctx context.Context, id, text string, images []mobilecp.SendImagePayload) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dataURLs := make([]string, 0, len(images))
	tabObjs := make([]any, 0, len(images))
	for _, im := range images {
		mime, rawB64, dataURL, url, thumb, w, h, err := m.resolveSendImage(ctx, id, im)
		if err != nil {
			return err
		}
		dataURLs = append(dataURLs, dataURL)
		obj := util.NewObj("mime", mime, "data", rawB64)
		if thumb != "" {
			obj.Set("thumb", thumb)
		}
		if w > 0 {
			obj.Set("width", float64(w))
		}
		if h > 0 {
			obj.Set("height", float64(h))
		}
		if url != "" {
			obj.Set("url", url)
		}
		tabObjs = append(tabObjs, obj)
	}

	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.ErrSessionNotFound
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			tid, err := m.ensureMirrorTab(cid, meta)
			if err != nil {
				return err
			}
			return m.sendToTabWithImages(tid, text, tabObjs)
		}
		if m.runtimes == nil {
			return mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		st, err := m.runtimeState(cid)
		if err != nil {
			if !isManaged && (errors.Is(err, os.ErrNotExist) || errors.Is(err, convstore.ErrNotFound)) {
				if adoptErr := m.runtimes.AdoptWithOptions(cid, "api", true, mainchat.SwitchOptions{}); adoptErr != nil {
					return adoptErr
				}
				m.notifyConvChanged(cid)
				st, err = m.runtimeState(cid)
			}
			if err != nil {
				return err
			}
		}
		if isAutoAbandonable(st) {
			gen := st.Generation
			if resErr := m.runtimes.Resolve(cid, "abandon", true, &gen); resErr == nil {
				if nextSt, stErr := m.runtimeState(cid); stErr == nil {
					st = nextSt
				}
			}
		}
		if st.Phase == cr.PhaseRunning || st.Phase == cr.PhasePreparing || st.Phase == cr.PhaseCanceling {
			return runtimeBusyErr("this conversation is still answering the previous turn")
		}
		if len(st.Approvals) > 0 {
			return runtimeBusyErr("this conversation is waiting for an approval")
		}
		mid := newPhoneMessageID()
		req := cr.Request{MessageID: mid, TurnID: "turn_" + mid, Text: text, Images: dataURLs}
		_, err = m.runtimes.Send(ctx, cid, req, st.Generation)
		if errors.Is(err, cr.ErrStaleBinding) {
			gen := st.Generation
			backend := st.Backend
			if backend == "" {
				backend = "api"
			}
			if _, swErr := m.runtimes.Switch(ctx, cid, mainchat.SwitchOptions{
				Backend:            backend,
				Confirm:            true,
				ConfirmUnsafe:      true,
				ExpectedGeneration: &gen,
			}); swErr == nil {
				if nextSt, stErr := m.runtimeState(cid); stErr == nil {
					_, err = m.runtimes.Send(ctx, cid, req, nextSt.Generation)
				}
			}
		}
		return err
	case strings.HasPrefix(id, mobilecpTabPrefix):
		return m.sendToTabWithImages(id[len(mobilecpTabPrefix):], text, tabObjs)
	}
	return mobilecp.ErrSessionNotFound
}

func (m *mobilecpSessionSource) sendToTabWithImages(tid, text string, imgs []any) error {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return mobilecp.ErrSessionNotFound
	}
	var has bool
	if err := callOrchSafe(func() { has = orch.HasTab(tid) }); err != nil || !has {
		return mobilecp.ErrSessionNotFound
	}
	tabSID := mobilecpTabPrefix + tid
	fut := orch.SendTab(tid, text, imgs, true)
	go func() {
		var err error
		perr := callOrchSafe(func() { _, err = fut.Wait() })
		if perr != nil {
			err = perr
		}
		if err != nil {
			m.emit(tabSID, mobilecp.SourceEvent{Type: mobilecp.EventError, ErrorText: err.Error()})
		}
	}()
	return nil
}

// ---- 安全工作区变更文件树与 Unified Diff（gitChangesExtensions） ----

func (m *mobilecpSessionSource) resolveSafeSessionCwd(id string) (cwd string, projectName string, found bool) {
	switch {
	case strings.HasPrefix(id, mobilecpConvPrefix):
		cid := id[len(mobilecpConvPrefix):]
		meta, _, ok := m.convMeta(cid)
		if !ok {
			return "", "", false
		}
		if m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				if tc, tp, tok := m.resolveSafeTabCwd(tid); tok && tc != "" {
					return tc, tp, true
				}
			}
		}
		if meta.ProjectID != "" && m.projects != nil {
			roots := m.projects.Roots(meta.ProjectID)
			if !roots.Empty() {
				_, pname := m.resolveProjectName(meta.ProjectID, roots.Primary)
				return roots.Primary, pname, true
			}
		}
		if meta.Cwd != "" {
			if m.projects != nil && m.projects.Contains(meta.Cwd) {
				_, pname := m.resolveProjectName("", meta.Cwd)
				return meta.Cwd, pname, true
			}
			if orch := m.orchestrator(); orch != nil {
				var known string
				_ = callOrchSafe(func() { known = orch.KnownDir(meta.Cwd) })
				if known != "" {
					_, pname := m.resolveProjectName("", known)
					return known, pname, true
				}
			}
		}
		_, pname := m.resolveProjectName(meta.ProjectID, "")
		return "", pname, true
	case strings.HasPrefix(id, mobilecpTabPrefix):
		return m.resolveSafeTabCwd(id[len(mobilecpTabPrefix):])
	}
	return "", "", false
}

func (m *mobilecpSessionSource) resolveSafeTabCwd(tid string) (cwd string, projectName string, found bool) {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return "", "", false
	}
	var tabCwd, projectID string
	var exists bool
	_ = callOrchSafe(func() {
		exists = orch.HasTab(tid)
		if !exists {
			return
		}
		items, _ := orch.ListTabs().Get("tabs").([]any)
		for _, x := range items {
			o, _ := x.(*util.Obj)
			if o != nil && util.Str(o.Get("id")) == tid {
				tabCwd = util.Str(o.Get("cwd"))
				projectID = util.Str(o.Get("projectId"))
				break
			}
		}
		if tabCwd != "" {
			if known := orch.KnownDir(tabCwd); known != "" {
				tabCwd = known
			} else if m.projects == nil || !m.projects.Contains(tabCwd) {
				tabCwd = ""
			}
		}
	})
	if !exists {
		return "", "", false
	}
	if tabCwd == "" && projectID != "" && m.projects != nil {
		if roots := m.projects.Roots(projectID); !roots.Empty() {
			tabCwd = roots.Primary
		}
	}
	_, pname := m.resolveProjectName(projectID, tabCwd)
	return tabCwd, pname, true
}

func (m *mobilecpSessionSource) Changes(ctx context.Context, id string) (mobilecp.SessionChanges, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionChanges{}, err
	}
	cwd, pname, ok := m.resolveSafeSessionCwd(id)
	if !ok {
		return mobilecp.SessionChanges{}, mobilecp.ErrSessionNotFound
	}
	if cwd == "" {
		return mobilecp.SessionChanges{
			Available: false,
			Project:   pname,
			Files:     []mobilecp.ChangedFile{},
			Reason:    "no-project",
		}, nil
	}
	gd := cli.GitDiff(cwd)
	if gd == nil || !util.Truthy(gd.Get("ok")) {
		reason := "not-git"
		if gd != nil {
			if e := util.Str(gd.Get("error")); e != "" {
				reason = e
			}
		}
		return mobilecp.SessionChanges{
			Available: false,
			Project:   pname,
			Files:     []mobilecp.ChangedFile{},
			Reason:    reason,
		}, nil
	}
	branch := ""
	if br := cli.GitBranch(cwd); br != nil {
		branch = util.Str(br.Get("branch"))
		if branch == "" {
			if det := util.Str(br.Get("detached")); det != "" {
				branch = "HEAD@" + det
			}
		}
	}
	statusText := util.Str(gd.Get("status"))
	diffText := util.Str(gd.Get("diff"))
	truncated := util.Truthy(gd.Get("truncated"))
	statusMap := parsePorcelainStatus(statusText)
	patches := splitUnifiedDiffByFile(diffText)
	numstatObj, _ := gd.Get("numstat").(*util.Obj)
	headStats, _ := numstatObj.Get("head").(*util.Obj)

	files := make([]mobilecp.ChangedFile, 0, len(statusMap))
	seenPath := map[string]bool{}
	totalAdd, totalDel := 0, 0
	for _, entry := range statusMap {
		seenPath[entry.path] = true
		add, del := 0, 0
		if headStats != nil {
			if st, ok := headStats.Get(entry.path).(*util.Obj); ok {
				a, _ := util.Num(st.Get("added"))
				r, _ := util.Num(st.Get("removed"))
				add, del = int(a), int(r)
			}
		}
		patch := patches[entry.path]
		if add == 0 && del == 0 && patch != "" {
			add, del = countPatchLines(patch)
		}
		totalAdd += add
		totalDel += del
		files = append(files, mobilecp.ChangedFile{
			Path:      entry.path,
			Status:    entry.status,
			Additions: add,
			Deletions: del,
			Patch:     patch,
		})
	}
	for path, patch := range patches {
		if seenPath[path] {
			continue
		}
		add, del := countPatchLines(patch)
		totalAdd += add
		totalDel += del
		files = append(files, mobilecp.ChangedFile{
			Path:      path,
			Status:    "M",
			Additions: add,
			Deletions: del,
			Patch:     patch,
		})
	}
	return mobilecp.SessionChanges{
		Available: true,
		Branch:    branch,
		Project:   pname,
		Additions: totalAdd,
		Deletions: totalDel,
		Files:     files,
		Truncated: truncated,
	}, nil
}

type statusPath struct {
	path   string
	status string
}

func parsePorcelainStatus(raw string) []statusPath {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	out := make([]statusPath, 0, len(lines))
	for _, line := range lines {
		if len(line) < 4 {
			continue
		}
		xy := line[:2]
		path := strings.TrimSpace(line[3:])
		if idx := strings.LastIndex(path, " -> "); idx >= 0 {
			path = strings.TrimSpace(path[idx+4:])
		}
		path = strings.Trim(path, `"`)
		if path == "" {
			continue
		}
		st := "M"
		switch {
		case xy == "??":
			st = "?"
		case strings.Contains(xy, "A"):
			st = "A"
		case strings.Contains(xy, "D"):
			st = "D"
		case strings.Contains(xy, "R"):
			st = "R"
		}
		out = append(out, statusPath{path: path, status: st})
	}
	return out
}

func splitUnifiedDiffByFile(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	lines := strings.Split(raw, "\n")
	var curPath string
	var curLines []string
	flush := func() {
		if curPath != "" && len(curLines) > 0 {
			out[curPath] = strings.Join(curLines, "\n")
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			curLines = []string{line}
			curPath = parseDiffGitPath(line)
			continue
		}
		if curPath != "" {
			curLines = append(curLines, line)
		}
	}
	flush()
	return out
}

func parseDiffGitPath(header string) string {
	// diff --git a/path/to/file b/path/to/file
	if idx := strings.LastIndex(header, " b/"); idx >= 0 {
		return strings.Trim(strings.TrimSpace(header[idx+3:]), `"`)
	}
	return ""
}

func countPatchLines(patch string) (add, del int) {
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			add++
		} else if strings.HasPrefix(line, "-") {
			del++
		}
	}
	return add, del
}

// ---- 结构化 Trace 与消息图片提取辅助函数 ----

func extractTraceFromManagedJSON(raw []byte) (trace []mobilecp.TraceItem, durationMs int64, stopped bool) {
	if len(raw) == 0 {
		return nil, 0, false
	}
	var m struct {
		DurationMs float64           `json:"durationMs"`
		Stopped    bool              `json:"stopped"`
		Trace      []json.RawMessage `json:"trace"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil, 0, false
	}
	durationMs = int64(m.DurationMs)
	stopped = m.Stopped
	for _, item := range m.Trace {
		var obj map[string]any
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		if ti, ok := mapTraceObj(obj); ok {
			trace = append(trace, ti)
		}
	}
	trace = reduceTraceItems(trace, true, stopped)
	return trace, durationMs, stopped
}

func mapTraceObj(obj map[string]any) (mobilecp.TraceItem, bool) {
	if obj == nil {
		return mobilecp.TraceItem{}, false
	}
	strOf := func(k string) string {
		v, _ := obj[k].(string)
		return v
	}
	numOf := func(k string) int64 {
		switch v := obj[k].(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case int:
			return int64(v)
		case json.Number:
			n, _ := v.Int64()
			return n
		}
		return 0
	}
	typ := strOf("type")
	switch typ {
	case "thinking":
		// 子代理的零碎思考不混入主时间线
		if strOf("parentId") != "" {
			return mobilecp.TraceItem{}, false
		}
		txt := strings.TrimSpace(strOf("text"))
		if txt == "" {
			return mobilecp.TraceItem{}, false
		}
		at, end := numOf("at"), numOf("endedAt")
		dur := int64(0)
		if end > at && at > 0 {
			dur = end - at
		}
		return mobilecp.TraceItem{
			Kind:       "thinking",
			Detail:     clipRunes(txt, 2400),
			At:         at,
			EndedAt:    end,
			DurationMs: dur,
		}, true
	case "tool":
		name := strOf("name")
		title := strOf("title")
		detail := strOf("detail")
		if title == "" {
			title = detail
		}
		input := anyToString(obj["input"])
		output := anyToString(obj["output"])
		at, end := numOf("at"), numOf("endedAt")
		dur := int64(0)
		if end > at && at > 0 {
			dur = end - at
		}
		return mobilecp.TraceItem{
			ID:         strOf("id"),
			Kind:       "tool",
			Name:       name,
			Title:      clipRunes(title, 200),
			Detail:     clipRunes(detail, 800),
			Input:      clipRunes(input, 2000),
			Output:     clipRunes(output, 3200),
			Status:     normalizeTraceStatus(strOf("status")),
			At:         at,
			EndedAt:    end,
			DurationMs: dur,
		}, true
	case "plan":
		md := strings.TrimSpace(strOf("markdown"))
		if md == "" {
			if rawEntries, err := json.Marshal(obj["entries"]); err == nil && len(rawEntries) > 2 {
				md = string(rawEntries)
			}
		}
		if md == "" {
			return mobilecp.TraceItem{}, false
		}
		return mobilecp.TraceItem{
			ID:     strOf("planId"),
			Kind:   "plan",
			Title:  "Plan",
			Detail: clipRunes(md, 2400),
			At:     numOf("at"),
		}, true
	case "agent-text", "agent-input":
		return mobilecp.TraceItem{}, false
	}
	return mobilecp.TraceItem{}, false
}

// reduceTraceItems 将存储的原始事件流（start + done/error、分段思考、计划更新）按桌面端 toolTrace/reduce.ts 规则归并：
// 同一工具调用合并为一条并计算耗时；相邻 thinking 合并；settled=true 时把悬空 running 收口为终态。
func reduceTraceItems(raw []mobilecp.TraceItem, settled bool, stopped bool) []mobilecp.TraceItem {
	if len(raw) == 0 {
		return raw
	}
	entries := make([]mobilecp.TraceItem, 0, len(raw))
	byKey := map[string]int{}
	planByKey := map[string]int{}
	running := make([]int, 0, 8)

	removeRunning := func(idx int) {
		for i, r := range running {
			if r == idx {
				running = append(running[:i], running[i+1:]...)
				return
			}
		}
	}

	mergeToolFields := func(dst *mobilecp.TraceItem, src mobilecp.TraceItem) {
		if src.Name != "" && (dst.Name == "" || dst.Name == "tool") {
			dst.Name = src.Name
		}
		if src.Title != "" && dst.Title == "" {
			dst.Title = src.Title
		}
		if src.Detail != "" && dst.Detail == "" {
			dst.Detail = src.Detail
		}
		if src.Input != "" && dst.Input == "" {
			dst.Input = src.Input
		}
		if src.Output != "" {
			dst.Output = src.Output
		}
		if dst.At == 0 && src.At > 0 {
			dst.At = src.At
		}
		if src.EndedAt > 0 {
			dst.EndedAt = src.EndedAt
		} else if src.At > 0 && dst.EndedAt == 0 && src.Status != "running" {
			dst.EndedAt = src.At
		}
		if src.DurationMs > 0 {
			dst.DurationMs = src.DurationMs
		} else if dst.EndedAt > dst.At && dst.At > 0 {
			dst.DurationMs = dst.EndedAt - dst.At
		}
	}

	for _, ev := range raw {
		switch ev.Kind {
		case "thinking":
			txt := strings.TrimSpace(ev.Detail)
			if txt == "" {
				continue
			}
			if n := len(entries); n > 0 && entries[n-1].Kind == "thinking" {
				prev := &entries[n-1]
				prev.Detail = clipRunes(prev.Detail+"\n"+txt, 2400)
				if ev.EndedAt > prev.EndedAt {
					prev.EndedAt = ev.EndedAt
				} else if ev.At > prev.EndedAt {
					prev.EndedAt = ev.At
				}
				if prev.At == 0 {
					prev.At = ev.At
				}
				if prev.EndedAt > prev.At && prev.At > 0 {
					prev.DurationMs = prev.EndedAt - prev.At
				}
				if ev.Status == "running" {
					prev.Status = "running"
				}
				continue
			}
			if ev.Status == "" {
				ev.Status = "done"
			}
			entries = append(entries, ev)

		case "plan":
			key := strings.TrimSpace(ev.ID)
			if key == "" {
				key = "default"
			}
			if idx, ok := planByKey[key]; ok {
				if ev.At == 0 {
					ev.At = entries[idx].At
				}
				entries[idx] = ev
			} else {
				planByKey[key] = len(entries)
				entries = append(entries, ev)
			}

		case "tool":
			key := strings.TrimSpace(ev.ID)
			if key == "" {
				key = strings.TrimSpace(ev.Detail)
			}
			if ev.Status == "running" {
				if key != "" {
					if idx, ok := byKey[key]; ok {
						mergeToolFields(&entries[idx], ev)
						continue
					}
				}
				idx := len(entries)
				entries = append(entries, ev)
				if key != "" {
					byKey[key] = idx
				}
				running = append(running, idx)
				continue
			}
			// done / error
			target := -1
			if key != "" {
				if idx, ok := byKey[key]; ok {
					target = idx
				}
			}
			if target < 0 {
				for i := len(running) - 1; i >= 0; i-- {
					r := running[i]
					if ev.Name == "tool" || ev.Name == "" || entries[r].Name == ev.Name {
						target = r
						break
					}
				}
			}
			if target >= 0 {
				entries[target].Status = ev.Status
				mergeToolFields(&entries[target], ev)
				removeRunning(target)
			} else {
				idx := len(entries)
				entries = append(entries, ev)
				if key != "" {
					byKey[key] = idx
				}
			}

		default:
			entries = append(entries, ev)
		}
	}

	if settled {
		fallback := "done"
		if stopped {
			fallback = "error"
		}
		for i := range entries {
			if entries[i].Status == "running" {
				entries[i].Status = fallback
			}
		}
	}
	return entries
}

func anyToString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func normalizeTraceStatus(s string) string {
	switch s {
	case "start", "running":
		return "running"
	case "error", "failed", "denied":
		return "error"
	case "done", "completed":
		return "done"
	default:
		return "done"
	}
}

func convRuntimeTraceItems(st cr.SessionState) []mobilecp.TraceItem {
	var out []mobilecp.TraceItem
	if th := strings.TrimSpace(st.Thinking); th != "" {
		status := "done"
		if st.ThinkingActive {
			status = "running"
		}
		out = append(out, mobilecp.TraceItem{
			ID:     "live-thinking",
			Kind:   "thinking",
			Detail: clipRunes(th, 2400),
			Status: status,
		})
	}
	for _, tr := range st.Trace {
		switch tr.Kind {
		case "thinking":
			if tr.Detail == "" && tr.Summary == "" {
				continue
			}
			txt := tr.Detail
			if txt == "" {
				txt = tr.Summary
			}
			dur := int64(0)
			if tr.EndedAt > tr.At && tr.At > 0 {
				dur = tr.EndedAt - tr.At
			}
			out = append(out, mobilecp.TraceItem{
				ID:         tr.ID,
				Kind:       "thinking",
				Detail:     clipRunes(txt, 2400),
				Status:     normalizeTraceStatus(tr.Status),
				At:         tr.At,
				EndedAt:    tr.EndedAt,
				DurationMs: dur,
			})
		case "tool":
			dur := int64(0)
			if tr.EndedAt > tr.At && tr.At > 0 {
				dur = tr.EndedAt - tr.At
			}
			out = append(out, mobilecp.TraceItem{
				ID:         tr.ID,
				Kind:       "tool",
				Name:       tr.Tool,
				Title:      clipRunes(tr.Summary, 200),
				Input:      clipRunes(tr.Detail, 2000),
				Output:     clipRunes(tr.Output, 3200),
				Status:     normalizeTraceStatus(tr.Status),
				At:         tr.At,
				EndedAt:    tr.EndedAt,
				DurationMs: dur,
			})
		case "plan":
			out = append(out, mobilecp.TraceItem{
				ID:     tr.ID,
				Kind:   "plan",
				Title:  "Plan",
				Detail: clipRunes(tr.Detail, 2400),
				At:     tr.At,
			})
		case "agent":
			out = append(out, mobilecp.TraceItem{
				ID:     tr.ID,
				Kind:   "agent",
				Name:   tr.Tool,
				Title:  clipRunes(tr.Summary, 200),
				Detail: clipRunes(tr.Detail, 1600),
				Status: normalizeTraceStatus(tr.Status),
				At:     tr.At,
			})
		}
	}
	return reduceTraceItems(out, !isStreamingPhase(st.Phase), false)
}

func convPartialMessage(cid string, st cr.SessionState) (mobilecp.HistoryMessage, bool) {
	if !isStreamingPhase(st.Phase) {
		return mobilecp.HistoryMessage{}, false
	}
	trace := convRuntimeTraceItems(st)
	if st.Partial == "" && len(trace) == 0 {
		return mobilecp.HistoryMessage{}, false
	}
	return mobilecp.HistoryMessage{
		ID:        partialMessageID(cid),
		Role:      "assistant",
		Text:      clipRunes(st.Partial, mobilecpTextLimit),
		Trace:     trace,
		Timestamp: time.Now().UnixMilli(),
		Partial:   true,
	}, true
}

func traceFingerprint(items []mobilecp.TraceItem) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	for _, it := range items {
		b.WriteString(it.Kind)
		b.WriteByte(':')
		b.WriteString(it.ID)
		b.WriteByte(':')
		b.WriteString(it.Name)
		b.WriteByte(':')
		b.WriteString(it.Status)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(it.Detail) + len(it.Output)))
		b.WriteByte(';')
	}
	return b.String()
}

func extractMessageImagesFromRaw(rawImages []json.RawMessage) []mobilecp.MessageImage {
	if len(rawImages) == 0 {
		return nil
	}
	var out []mobilecp.MessageImage
	for _, item := range rawImages {
		var s string
		if json.Unmarshal(item, &s) == nil {
			s = strings.TrimSpace(s)
			if strings.HasPrefix(s, "chat-asset://images/") {
				out = append(out, mobilecp.MessageImage{URL: s})
			} else if strings.HasPrefix(s, "data:image/") && len(s) <= 32<<10 {
				out = append(out, mobilecp.MessageImage{Thumb: s})
			}
			continue
		}
		var obj struct {
			URL    string `json:"url"`
			Mime   string `json:"mime"`
			Thumb  string `json:"thumb"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		}
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		thumb := obj.Thumb
		if len(thumb) > 32<<10 {
			thumb = ""
		}
		if obj.URL != "" || thumb != "" {
			out = append(out, mobilecp.MessageImage{
				URL:    obj.URL,
				Mime:   obj.Mime,
				Width:  obj.Width,
				Height: obj.Height,
				Thumb:  thumb,
			})
		}
	}
	return out
}

func extractMessageImagesFromTab(arr []any) []mobilecp.MessageImage {
	if len(arr) == 0 {
		return nil
	}
	var out []mobilecp.MessageImage
	for _, raw := range arr {
		obj, _ := raw.(*util.Obj)
		if obj == nil {
			continue
		}
		url := util.Str(obj.Get("url"))
		thumb := util.Str(obj.Get("thumb"))
		if len(thumb) > 32<<10 {
			thumb = ""
		}
		if url == "" && thumb == "" {
			continue
		}
		w, _ := util.Num(obj.Get("width"))
		h, _ := util.Num(obj.Get("height"))
		out = append(out, mobilecp.MessageImage{
			URL:    url,
			Mime:   util.Str(obj.Get("mime")),
			Width:  int(w),
			Height: int(h),
			Thumb:  thumb,
		})
	}
	return out
}

func (m *mobilecpSessionSource) upsertTabLiveTrace(sid string, item mobilecp.TraceItem) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tabLiveTraces == nil {
		m.tabLiveTraces = map[string][]mobilecp.TraceItem{}
	}
	list := m.tabLiveTraces[sid]
	for i := range list {
		if (item.ID != "" && list[i].ID == item.ID) || (item.Kind == "thinking" && list[i].Kind == "thinking") {
			list[i] = item
			m.tabLiveTraces[sid] = list
			return true
		}
	}
	list = append(list, item)
	m.tabLiveTraces[sid] = list
	return true
}
