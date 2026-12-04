package bootstrap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/askuser"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/projects"
	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// SetAskAndWorkspaceGuard 注入结构化提问卡经纪人（askBroker）以及工作区目录安全检查函数。
func (m *mobilecpSessionSource) SetAskAndWorkspaceGuard(
	b *askuser.Broker,
	checkProtected func(string) string,
	checkFolder func(string) (string, string),
) {
	m.askBroker = b
	m.checkProtectedDir = checkProtected
	m.checkProjectFolder = checkFolder
}

// ---- 结构化提问卡片（ask_user / HITL） ----

func (m *mobilecpSessionSource) questionSessionID(ev askuser.Event) string {
	if ev.TabID != "" {
		return mobilecpTabPrefix + ev.TabID
	}
	if ev.ConversationID != "" {
		return mobilecpConvPrefix + ev.ConversationID
	}
	return ""
}

func convertAskEvent(ev askuser.Event) mobilecp.PendingQuestion {
	qs := make([]mobilecp.QuestionItemView, 0, len(ev.Questions))
	for _, q := range ev.Questions {
		opts := make([]mobilecp.QuestionOptionView, 0, len(q.Options))
		for _, o := range q.Options {
			opts = append(opts, mobilecp.QuestionOptionView{
				ID:          o.ID,
				Label:       o.Label,
				Description: o.Description,
			})
		}
		qs = append(qs, mobilecp.QuestionItemView{
			ID:      q.ID,
			Prompt:  q.Prompt,
			Header:  q.Header,
			Multi:   q.Multi,
			Options: opts,
		})
	}
	return mobilecp.PendingQuestion{
		ID:        ev.ID,
		Source:    ev.Source,
		Questions: qs,
		ExpiresAt: ev.ExpiresAt,
	}
}

func (m *mobilecpSessionSource) pendingQuestionsForSession(sid string) []mobilecp.PendingQuestion {
	if m.askBroker == nil {
		return nil
	}
	targetSID := sid
	mirrorSID := ""
	if strings.HasPrefix(sid, mobilecpConvPrefix) {
		cid := sid[len(mobilecpConvPrefix):]
		if meta, _, ok := m.convMeta(cid); ok && m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				mirrorSID = mobilecpTabPrefix + tid
			}
		}
	}
	var out []mobilecp.PendingQuestion
	for _, ev := range m.askBroker.Pending() {
		evSID := m.questionSessionID(ev)
		if evSID == "" {
			continue
		}
		if evSID == targetSID || (mirrorSID != "" && evSID == mirrorSID) {
			out = append(out, convertAskEvent(ev))
		}
	}
	return out
}

func (m *mobilecpSessionSource) markQuestionsSeen(sid string, qs []mobilecp.PendingQuestion) {
	if len(qs) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.questions == nil {
		m.questions = map[string]bool{}
	}
	for _, q := range qs {
		if q.ID != "" {
			m.questions[sid+capSep+q.ID] = true
		}
	}
}

func (m *mobilecpSessionSource) syncAskQuestions() {
	if m.askBroker == nil {
		return
	}
	pending := m.askBroker.Pending()
	live := make(map[string]mobilecp.PendingQuestion, len(pending))
	for _, ev := range pending {
		sid := m.questionSessionID(ev)
		if sid == "" || ev.ID == "" {
			continue
		}
		live[sid+capSep+ev.ID] = convertAskEvent(ev)
	}

	var added []struct {
		sid string
		q   mobilecp.PendingQuestion
	}
	var removed []struct {
		sid string
		qid string
	}
	affectedSIDs := map[string]bool{}

	m.mu.Lock()
	if m.questions == nil {
		m.questions = map[string]bool{}
	}
	for k, pq := range live {
		if !m.questions[k] {
			m.questions[k] = true
			sid, _, _ := strings.Cut(k, capSep)
			added = append(added, struct {
				sid string
				q   mobilecp.PendingQuestion
			}{sid: sid, q: pq})
			affectedSIDs[sid] = true
		}
	}
	for k := range m.questions {
		if _, ok := live[k]; !ok {
			delete(m.questions, k)
			sid, qid, okCut := strings.Cut(k, capSep)
			if okCut {
				removed = append(removed, struct {
					sid string
					qid string
				}{sid: sid, qid: qid})
				affectedSIDs[sid] = true
			}
		}
	}
	m.mu.Unlock()

	for _, item := range added {
		m.emit(item.sid, mobilecp.SourceEvent{
			Type:     mobilecp.EventQuestion,
			Question: item.q,
		})
	}
	for _, item := range removed {
		m.emit(item.sid, mobilecp.SourceEvent{
			Type:     mobilecp.EventQuestionDone,
			Question: mobilecp.PendingQuestion{ID: item.qid},
		})
	}
	for sid := range affectedSIDs {
		switch {
		case strings.HasPrefix(sid, mobilecpConvPrefix):
			m.emitConvSnapshot(sid)
		case strings.HasPrefix(sid, mobilecpTabPrefix):
			m.emitTabSnapshotByID(sid[len(mobilecpTabPrefix):])
		}
	}
}

func (m *mobilecpSessionSource) emitTabSnapshotByID(tid string) {
	orch := m.orchestrator()
	if orch == nil || !mobilecpTabIDOK(tid) {
		return
	}
	var obj *util.Obj
	_ = callOrchSafe(func() {
		if !orch.HasTab(tid) {
			return
		}
		items, _ := orch.ListTabs().Get("tabs").([]any)
		for _, x := range items {
			if tab, _ := x.(*util.Obj); tab != nil && util.Str(tab.Get("id")) == tid {
				obj = tab
				break
			}
		}
	})
	if obj != nil {
		m.harnessEvent("tabs", util.NewObj("tabs", []any{obj}))
	}
}

func (m *mobilecpSessionSource) AnswerQuestion(ctx context.Context, req mobilecp.AnswerQuestionReq) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.askBroker == nil {
		return mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端提问服务未就绪")
	}
	var ownerSID string
	found := false
	for _, ev := range m.askBroker.Pending() {
		if ev.ID == req.QuestionID {
			ownerSID = m.questionSessionID(ev)
			found = true
			break
		}
	}
	if !found {
		return mobilecp.ErrSessionNotFound
	}
	allowed := ownerSID == req.SessionID
	if !allowed && strings.HasPrefix(req.SessionID, mobilecpConvPrefix) {
		cid := req.SessionID[len(mobilecpConvPrefix):]
		if meta, _, ok := m.convMeta(cid); ok && m.store != nil && isLegacyCLIMirror(meta, m.store.IsManaged(cid)) {
			if tid := m.lookupMirrorTab(cid, meta); tid != "" && ownerSID == mobilecpTabPrefix+tid {
				allowed = true
			}
		}
	}
	if !allowed {
		return mobilecp.NewError(mobilecp.CodeForbidden, "问题不属于当前会话")
	}

	answers := make([]askuser.Answer, 0, len(req.Answers))
	for _, a := range req.Answers {
		answers = append(answers, askuser.Answer{
			QuestionID: a.QuestionID,
			Selected:   append([]string(nil), a.Selected...),
			Custom:     a.Custom,
		})
	}
	action := askuser.ActionAnswer
	if req.Action == "skip" {
		action = askuser.ActionSkip
	}
	ok := m.askBroker.AnswerDispatched(req.QuestionID, askuser.Result{
		Action:  action,
		Answers: answers,
		Details: req.Details,
	})
	if !ok {
		return mobilecp.ErrSessionNotFound
	}
	return nil
}

// ---- 电脑工作区目录浏览与项目绑定 ----

func (m *mobilecpSessionSource) isProtectedPath(dir string) string {
	if dir == "" {
		return "路径无效"
	}
	if m.checkProtectedDir != nil {
		return m.checkProtectedDir(dir)
	}
	clean := filepath.Clean(dir)
	if !filepath.IsAbs(clean) {
		return "路径无效"
	}
	for _, denied := range []string{"/System", "/Library", "/private/etc", "/etc", "/var/root", "/proc", "/sys"} {
		if clean == denied || strings.HasPrefix(clean, denied+string(filepath.Separator)) {
			return "系统受保护目录不允许访问"
		}
	}
	base := filepath.Base(clean)
	for _, sec := range []string{".ssh", ".gnupg", ".aws", ".kube"} {
		if base == sec || strings.Contains(clean, string(filepath.Separator)+sec+string(filepath.Separator)) {
			return "敏感凭据目录不允许访问"
		}
	}
	return ""
}

func (m *mobilecpSessionSource) checkProjectDir(dir string) (string, string) {
	if m.checkProjectFolder != nil {
		return m.checkProjectFolder(dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", "路径无效"
	}
	if reason := m.isProtectedPath(abs); reason != "" {
		return "", reason
	}
	home, _ := os.UserHomeDir()
	if filepath.Dir(abs) == abs || (home != "" && filepath.Clean(abs) == filepath.Clean(home)) {
		return "", "目录范围过宽，请进入具体子文件夹后再选择"
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", "目录不存在或不可访问"
	}
	return abs, ""
}

func formatDisplayPath(absPath, home string) string {
	clean := filepath.Clean(absPath)
	if home == "" {
		return clean
	}
	h := filepath.Clean(home)
	if clean == h {
		return "~"
	}
	if strings.HasPrefix(clean, h+string(filepath.Separator)) {
		return "~" + clean[len(h):]
	}
	return clean
}

func (m *mobilecpSessionSource) workspaceShortcuts(home string) []mobilecp.WorkspaceShortcut {
	if home == "" {
		return nil
	}
	type cand struct {
		name string
		path string
		kind string
	}
	cands := []cand{
		{name: "~ 主目录", path: home, kind: "home"},
		{name: "Desktop", path: filepath.Join(home, "Desktop"), kind: "desktop"},
		{name: "Documents", path: filepath.Join(home, "Documents"), kind: "documents"},
		{name: "Downloads", path: filepath.Join(home, "Downloads"), kind: "downloads"},
		{name: "self", path: filepath.Join(home, "self"), kind: "code"},
		{name: "projects", path: filepath.Join(home, "projects"), kind: "code"},
		{name: "Projects", path: filepath.Join(home, "Projects"), kind: "code"},
		{name: "workspace", path: filepath.Join(home, "workspace"), kind: "code"},
		{name: "code", path: filepath.Join(home, "code"), kind: "code"},
	}
	out := make([]mobilecp.WorkspaceShortcut, 0, len(cands))
	seen := map[string]bool{}
	for _, c := range cands {
		p := filepath.Clean(c.path)
		if seen[p] {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			continue
		}
		if m.isProtectedPath(p) != "" {
			continue
		}
		seen[p] = true
		out = append(out, mobilecp.WorkspaceShortcut{Name: c.name, Path: p, Kind: c.kind})
	}
	return out
}

func (m *mobilecpSessionSource) ListWorkspaceDirs(ctx context.Context, rawPath string) (mobilecp.WorkspaceDirsResult, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.WorkspaceDirsResult{}, err
	}
	home, _ := os.UserHomeDir()
	target := strings.TrimSpace(rawPath)
	switch {
	case target == "" || target == "~":
		if home == "" {
			return mobilecp.WorkspaceDirsResult{}, mobilecp.NewError(mobilecp.CodeUnavailable, "无法定位电脑用户主目录")
		}
		target = home
	case strings.HasPrefix(target, "~/"):
		if home != "" {
			target = filepath.Join(home, target[2:])
		}
	}
	abs, err := filepath.Abs(filepath.Clean(target))
	if err != nil {
		return mobilecp.WorkspaceDirsResult{}, mobilecp.NewError(mobilecp.CodeBadInput, "无效的文件夹路径")
	}
	if reason := m.isProtectedPath(abs); reason != "" {
		return mobilecp.WorkspaceDirsResult{}, mobilecp.NewError(mobilecp.CodeForbidden, reason)
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return mobilecp.WorkspaceDirsResult{}, mobilecp.NewError(mobilecp.CodeNotFound, "文件夹不存在")
	}

	dirEntries, err := os.ReadDir(abs)
	if err != nil {
		return mobilecp.WorkspaceDirsResult{}, mobilecp.NewError(mobilecp.CodeForbidden, "无权读取该文件夹")
	}

	entries := make([]mobilecp.WorkspaceDirEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(abs, name)
		isDir := de.IsDir()
		if !isDir && (de.Type()&os.ModeSymlink) != 0 {
			if st, serr := os.Stat(full); serr == nil && st.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		if m.isProtectedPath(full) != "" {
			continue
		}
		isGit := false
		if st, serr := os.Stat(filepath.Join(full, ".git")); serr == nil && (st.IsDir() || st.Mode().IsRegular()) {
			isGit = true
		}
		projID := ""
		if m.projects != nil {
			if p, ok := m.projects.FindByPrimary(full); ok {
				projID = p.ID
			}
		}
		entries = append(entries, mobilecp.WorkspaceDirEntry{
			Name:      name,
			Path:      full,
			IsGit:     isGit,
			ProjectID: projID,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		// 已保存项目与 Git 仓库优先展示，再按字母排序
		score := func(e mobilecp.WorkspaceDirEntry) int {
			if e.ProjectID != "" {
				return 0
			}
			if e.IsGit {
				return 1
			}
			return 2
		}
		si, sj := score(entries[i]), score(entries[j])
		if si != sj {
			return si < sj
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	parent := filepath.Dir(abs)
	if parent == abs || m.isProtectedPath(parent) != "" {
		parent = ""
	}
	_, selectReason := m.checkProjectDir(abs)
	canSelect := selectReason == ""

	return mobilecp.WorkspaceDirsResult{
		CurrentPath:  abs,
		DisplayPath:  formatDisplayPath(abs, home),
		ParentPath:   parent,
		CanSelect:    canSelect,
		SelectReason: selectReason,
		Shortcuts:    m.workspaceShortcuts(home),
		Entries:      entries,
		Projects:     m.availableProjects(),
	}, nil
}

func (m *mobilecpSessionSource) PickWorkspaceDir(ctx context.Context, rawPath, name string) (mobilecp.ProjectOption, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.ProjectOption{}, err
	}
	if m.projects == nil {
		return mobilecp.ProjectOption{}, mobilecp.NewError(mobilecp.CodeUnavailable, "电脑端尚未初始化项目存储")
	}
	target := strings.TrimSpace(rawPath)
	if target == "" {
		return mobilecp.ProjectOption{}, mobilecp.NewError(mobilecp.CodeBadInput, "请选择有效文件夹")
	}
	abs, err := filepath.Abs(filepath.Clean(target))
	if err != nil {
		return mobilecp.ProjectOption{}, mobilecp.NewError(mobilecp.CodeBadInput, "无效的文件夹路径")
	}
	if reason := m.isProtectedPath(abs); reason != "" {
		return mobilecp.ProjectOption{}, mobilecp.NewError(mobilecp.CodeForbidden, reason)
	}
	if _, reason := m.checkProjectDir(abs); reason != "" {
		return mobilecp.ProjectOption{}, mobilecp.NewError(mobilecp.CodeBadInput, reason)
	}
	if existing, ok := m.projects.FindByPrimary(abs); ok && !m.projects.Roots(existing.ID).Empty() {
		return mobilecp.ProjectOption{
			ID:     existing.ID,
			Name:   existing.Name,
			Folder: filepath.Base(existing.Primary),
		}, nil
	}
	v, err := m.projects.Create(strings.TrimSpace(name), abs, nil)
	if err != nil {
		var fe *projects.FolderError
		if errors.As(err, &fe) {
			return mobilecp.ProjectOption{}, mobilecp.NewError(mobilecp.CodeBadInput, fe.Reason)
		}
		return mobilecp.ProjectOption{}, err
	}
	return mobilecp.ProjectOption{
		ID:     v.ID,
		Name:   v.Name,
		Folder: filepath.Base(v.Primary),
	}, nil
}

func (m *mobilecpSessionSource) applyConvProject(ctx context.Context, cid string, isManaged bool, projectID string) error {
	projectID = strings.TrimSpace(projectID)
	if !isManaged {
		if m.store == nil {
			return mobilecp.NewError(mobilecp.CodeUnavailable, "会话存储未就绪")
		}
		_, err := m.store.RewriteMetas(func(mm map[string]any) bool {
			if mm["id"] != cid {
				return false
			}
			cur, _ := mm["projectId"].(string)
			if strings.TrimSpace(cur) == projectID {
				return false
			}
			if projectID == "" {
				delete(mm, "projectId")
			} else {
				mm["projectId"] = projectID
			}
			mm["updatedAt"] = time.Now().UnixMilli()
			return true
		})
		return err
	}
	if m.runtimes == nil {
		return mobilecp.NewError(mobilecp.CodeUnavailable, "桌面端对话运行时未就绪")
	}
	err := m.runtimes.SetProject(ctx, cid, projectID)
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, cr.ErrBusy):
		return runtimeBusyErr("会话正在运行或等待审批，完成后再切换工作目录")
	case errors.Is(err, mainchat.ErrSwitchForbidden):
		msg := strings.TrimSpace(strings.TrimPrefix(err.Error(), mainchat.ErrSwitchForbidden.Error()+":"))
		if msg == "" {
			msg = "当前会话不支持更换工作目录，请使用新文件夹新建会话"
		}
		return mobilecp.NewError(mobilecp.CodeBadInput, msg)
	default:
		return err
	}
}

func (m *mobilecpSessionSource) SetSessionProject(ctx context.Context, sessionID, projectID string) (mobilecp.SessionSummary, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionSummary{}, err
	}
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		if _, err := m.resolveRequiredProject(projectID); err != nil {
			return mobilecp.SessionSummary{}, err
		}
	}

	if strings.HasPrefix(sessionID, mobilecpConvPrefix) {
		cid := sessionID[len(mobilecpConvPrefix):]
		meta, preview, ok := m.convMeta(cid)
		if !ok {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		isManaged := m.store != nil && m.store.IsManaged(cid)
		if isLegacyCLIMirror(meta, isManaged) {
			if projectID == "" {
				return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "CLI 会话必须绑定工作目录")
			}
			if tid := m.lookupMirrorTab(cid, meta); tid != "" {
				orch := m.orchestrator()
				if orch != nil {
					if err := callOrchSafe(func() { orch.SetTabProject(tid, projectID, true) }); err != nil {
						return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
					}
				}
			} else {
				return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "已有记录的 CLI 历史会话不支持更换文件夹，请用新目录新建会话")
			}
		} else {
			if err := m.applyConvProject(ctx, cid, isManaged, projectID); err != nil {
				return mobilecp.SessionSummary{}, err
			}
		}
		m.notifyConvChanged(cid)
		m.emitConvSnapshot(sessionID)

		updatedMeta, updatedPreview, hasUpdated := m.convMeta(cid)
		if !hasUpdated {
			updatedMeta = meta
			updatedPreview = preview
			updatedMeta.ProjectID = projectID
		}
		pid, pname := m.resolveProjectName(updatedMeta.ProjectID, updatedMeta.Cwd)
		sum := mobilecp.SessionSummary{
			ID:          sessionID,
			Kind:        mobilecp.KindConversation,
			Title:       conversationTitle(updatedMeta, updatedPreview),
			Status:      mobilecp.StatusIdle,
			Backend:     updatedMeta.Backend,
			ProjectID:   pid,
			ProjectName: pname,
			UpdatedAt:   updatedMeta.UpdatedAt,
		}
		if rt, err := m.runtimeState(cid); err == nil {
			sum.Status = runtimeStatus(rt)
			sum.PendingApprovals = convPendingApprovalCount(rt)
			if rt.Backend != "" {
				sum.Backend = rt.Backend
			}
			sum.Model, sum.ModelLabel, sum.Effort = m.summarizeConvModel(updatedMeta, &rt)
		} else {
			sum.Model, sum.ModelLabel, sum.Effort = m.summarizeConvModel(updatedMeta, nil)
		}
		if qCount := len(m.pendingQuestionsForSession(sessionID)); qCount > 0 {
			sum.PendingApprovals += qCount
			sum.Status = mobilecp.StatusWaitingApproval
		}
		return sum, nil
	}

	if strings.HasPrefix(sessionID, mobilecpTabPrefix) {
		tid := sessionID[len(mobilecpTabPrefix):]
		orch := m.orchestrator()
		if orch == nil || !mobilecpTabIDOK(tid) {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		if projectID == "" {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, "CLI 会话必须绑定工作目录")
		}
		var exists bool
		var tabObj *util.Obj
		if err := callOrchSafe(func() {
			exists = orch.HasTab(tid)
			if !exists {
				return
			}
			orch.SetTabProject(tid, projectID, true)
			items, _ := orch.ListTabs().Get("tabs").([]any)
			for _, x := range items {
				if o, _ := x.(*util.Obj); o != nil && util.Str(o.Get("id")) == tid {
					tabObj = o
					break
				}
			}
		}); err != nil {
			return mobilecp.SessionSummary{}, mobilecp.NewError(mobilecp.CodeBadInput, err.Error())
		}
		if !exists {
			return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
		}
		sum := mobilecp.SessionSummary{
			ID:        sessionID,
			Kind:      mobilecp.KindAgentTab,
			Status:    mobilecp.StatusIdle,
			ProjectID: projectID,
		}
		if tabObj != nil {
			sum.Title = util.Str(tabObj.Get("title"))
			sum.Status = tabStatus(tabObj, orch)
			sum.Backend = util.Str(tabObj.Get("backend"))
			sum.Model, sum.ModelLabel, sum.Effort = m.summarizeTabModel(tabObj)
			pid, pname := m.resolveProjectName(util.Str(tabObj.Get("projectId")), util.Str(tabObj.Get("cwd")))
			sum.ProjectID = pid
			sum.ProjectName = pname
			if ua, ok := util.Num(tabObj.Get("updatedAt")); ok {
				sum.UpdatedAt = int64(ua)
			}
			sum.PendingApprovals = orch.PendingPermissions(tid)
		} else {
			sum.ProjectID, sum.ProjectName = m.resolveProjectName(projectID, "")
		}
		if qCount := len(m.pendingQuestionsForSession(sessionID)); qCount > 0 {
			sum.PendingApprovals += qCount
			sum.Status = mobilecp.StatusWaitingApproval
		}
		return sum, nil
	}

	return mobilecp.SessionSummary{}, mobilecp.ErrSessionNotFound
}
