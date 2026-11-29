package delegate

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func (s *Service) delegate(in *util.Obj, c *execCtx, t0 float64, dispatchOv *dispatchOverride) (*util.Obj, error) {
	s.mu.Lock()
	enabled := s.settings.Get("enabled") != false
	settings := s.settings
	s.mu.Unlock()
	if !enabled {
		return nil, derr("delegate_disabled", "用户在设置里关闭了「允许 Nomi 委派 agent」")
	}
	b := s.d.Desktop
	h := s.d.Harness
	// 后台的 Nomi（任务执行）里委派：同步等结果，拿到汇报再继续
	if desktop.BackgroundFrom(c.sig) != nil {
		in.Set("background", false)
	}

	if c.ec.CallerTabID != "" {
		if d := delegationOf(s.findTab(c.ec.CallerTabID)); d != nil && d.Get("by") == "nomi" {
			return nil, derr("delegation_depth", "不能从 Nomi 派出的 agent 标签再委派（只允许一层）")
		}
	}

	turnID := trim(c.ec.ReqID)
	pinned := s.PeekPin(turnID)
	kind := optStr(in, "kind")
	if kind == "" {
		kind = "coding"
	}
	defaults, _ := settings.Get("defaults").(*util.Obj)
	autoComplexity, presets, routes := s.effectiveRouting(settings)
	reqPreset := optStr(in, "preset")
	rawReqCli := strings.ToLower(trim(util.Str(in.Get("cli"))))
	ovCli := ""
	if dispatchOv != nil {
		ovCli = strings.ToLower(trim(dispatchOv.cli))
	}
	if builtin.InteractiveOnly(rawReqCli) {
		return nil, derr("cli_unavailable", builtin.DisplayName(rawReqCli)+" 仅支持人工直接交互，不支持自动化委派")
	}
	if builtin.InteractiveOnly(ovCli) {
		return nil, derr("cli_unavailable", builtin.DisplayName(ovCli)+" 仅支持人工直接交互，不支持自动化委派")
	}
	reqCli := ResolveDelegateCli(in.Get("cli"))
	reqSource, reqAccountID := "", ""
	if dispatchOv != nil {
		if reqPreset == "" && dispatchOv.presetID != "" {
			reqPreset = dispatchOv.presetID
		}
		if dispatchOv.cli != "" {
			reqCli = dispatchOv.cli
		}
		reqSource = dispatchOv.source
		reqAccountID = dispatchOv.accountID
	}
	legacyProfile := optStr(in, "profile") != "" || optStr(in, "model") != "" ||
		trim(util.Str(settings.Get("cheapModel"))) != "" ||
		(trim(util.Str(settings.Get("defaultProfileId"))) != "" && trim(util.Str(settings.Get("defaultProfileId"))) != "default")
	hasExplicitRouting := settings.Has("routes") || len(toList(settings.Get("presets"))) > 0 || !legacyProfile
	runner := ResolveTaskRunner(ResolveInput{
		Pinned:             pinned,
		RequestedPreset:    reqPreset,
		RequestedCli:       reqCli,
		RequestedSource:    reqSource,
		RequestedAccountID: reqAccountID,
		Kind:               kind,
		Complexity:         optStr(in, "complexity"),
		AutoComplexity:     autoComplexity,
		HasExplicitRouting: hasExplicitRouting,
		Presets:            presets,
		Routes:             routes,
		Defaults:           defaults,
		Installed:          s.Installed(),
	})
	if runner == nil {
		installed := s.Installed()
		rawCliLower := strings.ToLower(trim(util.Str(in.Get("cli"))))
		ovCliLower := ""
		if dispatchOv != nil {
			ovCliLower = strings.ToLower(trim(dispatchOv.cli))
		}
		pinnedIsDefaultPreset := pinned == "" || (strings.HasPrefix(pinned, "preset:") && isUnmodifiedBuiltinPreset(settings, strings.TrimPrefix(pinned, "preset:")))
		reqPresetIsDefault := reqPreset == "" || isUnmodifiedBuiltinPreset(settings, reqPreset)
		if len(installed) == 0 && s.d.Tasks != nil && c.ec.CallerTabID == "" && desktop.BackgroundFrom(c.sig) == nil &&
			(rawCliLower == "" || rawCliLower == "nomi") && (ovCliLower == "" || ovCliLower == "nomi") &&
			pinnedIsDefaultPreset && reqPresetIsDefault {
			s.ConsumePin(turnID)
			return s.delegateToNomi(buildNomiFallbackInput(in), c, t0)
		}
		if strings.HasPrefix(pinned, "preset:") {
			return nil, derr("cli_unavailable", "本轮指定的预设档位关联的 agent 不可用或未安装")
		}
		if pinned != "" {
			return nil, derr("cli_unavailable", "用户指定的 "+cliName[pinned]+" 没有安装")
		}
		if reqPreset != "" {
			return nil, derr("cli_unavailable", "指定的预设档位（"+reqPreset+"）不存在或对应 agent 未安装")
		}
		return nil, derr("cli_unavailable", "本机没有可用的 agent（支持：claude / codex / grok / gemini / dsh）")
	}
	if dispatchOv != nil {
		origSource, origAccount := runner.Source, runner.AccountID
		if dispatchOv.source != "" {
			runner.Source = dispatchOv.source
			if dispatchOv.source == "local" || dispatchOv.source == "thirdParty" {
				runner.AccountID = ""
			} else if dispatchOv.accountID != "" {
				runner.AccountID = dispatchOv.accountID
			}
		} else if dispatchOv.accountID != "" && (runner.Source == "" || runner.Source == "official") {
			runner.AccountID = dispatchOv.accountID
		}
		if runner.Source != origSource || runner.AccountID != origAccount {
			runner.PresetID = ""
		}
		if dispatchOv.model != "" {
			runner.Model = dispatchOv.model
		}
		if dispatchOv.effort != "" {
			runner.ReasoningEffort = dispatchOv.effort
		}
	}
	cli := runner.Cli

	var ctxProject any
	if c.ec.ProjectID != "" {
		ctxProject = c.ec.ProjectID
	}
	ws := b.WorkspaceOf(ctxProject)
	var sourceCwd string
	reqCwd := trim(optStr(in, "cwd"))
	if !ws.Empty() {
		target := reqCwd
		if target == "" {
			target = ws.Primary
		}
		g := b.GuardIn(ws, target, "write", false)
		if !g.OK {
			return nil, derr("cwd_outside_workspace", "工作目录不可用："+g.Message+"。这次对话的项目文件夹是 "+strings.Join(ws.Roots(), "、")+"，不填 cwd 就在主文件夹里做")
		}
		sourceCwd = g.Real
	} else {
		cwdRaw := reqCwd
		if cwdRaw == "" {
			if r := h.RecentCwds(); len(r) > 0 {
				cwdRaw = r[0]
			}
		}
		if cwdRaw == "" {
			return nil, derr("cwd_required", "没有指定工作目录，也没有最近用过的目录；请问用户在哪个文件夹里做")
		}
		g := b.Guard(cwdRaw, "write", false)
		if !g.OK {
			return nil, derr("cwd_not_granted", "工作目录不可用："+g.Message+"。先用 desktop_request_scope 请用户授权这个文件夹")
		}
		sourceCwd = g.Real
	}

	// 后台委派 = 持续任务：排队、重试、重启续跑、验收都由任务运行时负责
	background := in.Get("background") != false
	if background && s.d.Tasks != nil {
		return s.delegateAsTask(in, c, t0, runner, sourceCwd, ws, turnID, settings)
	}

	// 同步委派：内存紧张时先等缓解（后台 Nomi 里的）或让 Nomi 改成后台委派（前台的）
	if err := s.waitMemory(c.sig, desktop.BackgroundFrom(c.sig) != nil); err != nil {
		return nil, err
	}
	// 同步委派：先占名额再往下走（准备隔离、等用户确认都要等）；名额满了排队等（#141、2.3）。
	// 后台 Nomi 里的：父任务占着名额、停在这里等结果，子委派就在它的名额里跑（#294）
	release, lent, err := s.slotFor(c.sig, !background)
	if err != nil {
		return nil, err
	}
	defer release()

	callerConv := c.ec.ConversationID
	parentTask := tasks.RunTaskFrom(c.sig)
	key := "del-" + strconv.FormatInt(int64(s.d.Now()), 36) + "-" + slice(jsSliceFrom(NumberToString36(s.d.Random()), 2), 6)
	iso, releaseInPlace, err := PrepareAdaptiveIsolation(AdaptiveIsolationOptions{
		SourceCwd:  sourceCwd,
		TaskKey:    key,
		BaseBranch: optStr(in, "base_branch"),
		Tracker:    s.d.InPlaceTracker,
		ExternalBusy: func(realRoot string) bool {
			return s.d.ExternalBusy != nil && s.d.ExternalBusy(realRoot, callerConv, parentTask)
		},
	})
	if err != nil {
		return nil, derr("isolation_failed", err.Error())
	}
	cwd := iso.Cwd
	if iso.Kind == "worktree" && iso.Cwd != sourceCwd && ws.Empty() {
		gw := b.Guard(iso.Cwd, "write", false)
		if !gw.OK {
			releaseInPlace()
			ReleaseIsolation(iso, nil)
			return nil, derr("cwd_not_granted", "委派 worktree 目录不可用："+gw.Message+"。请授权工作区根目录，或串行委派")
		}
		cwd = gw.Real
		cp := *iso
		cp.Cwd = cwd
		iso = &cp
	}

	goal := util.Str(in.Get("goal"))
	brief := DelegateBrief{Goal: goal, Context: optStr(in, "context"), DoneWhen: optStr(in, "done_when"), OutOfScope: optStr(in, "out_of_scope")}
	preview := BuildDelegatePrompt(brief)
	effMode := DelegatePermissionMode(cli)
	authorize := b.Authorize
	if !ws.Empty() {
		authorize = b.AuthorizeIn
	}
	decision := authorize(desktop.AuthorizeInput{
		Tool: "delegate_to_cli", Danger: "write",
		Summary:  "让 " + cliName[cli] + " 在 " + sourceCwd + " 里：" + slice(goal, 80),
		Args:     util.NewObj("cli", cli, "cwd", sourceCwd, "goal", goal, "isolation", iso.Kind, "permissionMode", effMode),
		Preview:  &preview,
		Signal:   c.sig,
		Delegate: s.delegateConfirmMeta(cli, effMode),
	})
	if decision == "blocked" || decision == "denied" || decision == "timeout" {
		releaseInPlace()
		ReleaseIsolation(iso, nil)
		switch decision {
		case "blocked":
			return nil, derr("mode_blocked", "当前是「计划」（只读）权限模式，不能派 agent 去改东西；先给出方案，等用户切换权限模式")
		case "denied":
			return nil, derr("user_denied", "用户没有同意这次委派，不要重试")
		}
		return nil, derr("timeout_denied", "没有等到用户确认，已取消委派")
	}

	s.ConsumePin(turnID)

	ov, err := s.resolveRunnerOverrides(cli, runner, in, settings)
	if err != nil {
		releaseInPlace()
		ReleaseIsolation(iso, nil)
		return nil, err
	}

	opts := util.NewObj("backend", cli, "cwd", cwd, "title", "Nomi · "+slice(trim(goal), 40))
	if runner.Source != "" {
		opts.Set("source", runner.Source)
	}
	if runner.Source == "official" && runner.AccountID != "" {
		opts.Set("accountId", runner.AccountID)
	}
	if !ws.Empty() {
		opts.Set("projectId", ws.ProjectID)
	}
	opts.Set("permissionMode", effMode)
	opts.Set("activate", false)
	del := util.NewObj()
	if c.ec.ToolCallID != "" {
		del.Set("callId", c.ec.ToolCallID)
	}
	del.Set("goal", goal)
	// 后台 Nomi 运行里派出的：记下是哪个任务派的（Agent 看板的调度树）
	if parent := tasks.RunTaskFrom(c.sig); parent != "" {
		del.Set("parentTaskId", parent)
	}
	opts.Set("delegation", del)
	finalModel := util.Str(ov.Get("model"))
	if m := ov.Get("model"); m != nil {
		opts.Set("modelOverride", m)
	} else if m := s.preselectedModelFor(cli, runner.Source); m != "" {
		// 没点名模型 / 档位也没配模型时，沿用用户给这个 agent 标签预选的模型。
		// 不传的话标签会落到 CLI 自己的默认模型（Claude 的默认不是用户选的 Opus/等等），
		// 用户看起来就是「派出去的 agent 没按我选的模型跑」（第三方供应商以前靠网关默认德回，官方登录没这条后路）
		finalModel = m
		opts.Set("modelOverride", m)
	}
	if e, ok := ov.Get("reasoningEffort").(string); ok {
		opts.Set("reasoningEffort", e)
	}
	// 同一种委派接着用上一次的会话（缓存还在）；worktree 里做的不复用
	reuseKey := ""
	if iso.Kind != IsoWorktree {
		reuseKey = ReuseKeyWithSource(c.ec.ConversationID, cli, runner.Source, runner.AccountID, sourceCwd, kind, finalModel, util.Str(ov.Get("reasoningEffort")))
	}
	tabID := ""
	if id, owner := s.reusableTab(reuseKey); id != "" {
		rb := del.Clone()
		rb.Set(ExpectTaskIDKey, owner)
		if title := util.Str(opts.Get("title")); title != "" {
			rb.Set("title", title)
		}
		if pm, ok := opts.Get("permissionMode").(string); ok {
			rb.Set("permissionMode", pm)
		}
		if h.RebindDelegation(id, rb) == nil {
			tabID = id
		}
	}
	if tabID == "" {
		if reuseKey != "" {
			del.Set("reuseKey", reuseKey)
		}
		tab, err := h.CreateTab(opts)
		if err != nil {
			releaseInPlace()
			ReleaseIsolation(iso, nil)
			return nil, err
		}
		tabID = util.Str(tab.Get("id"))
	}

	before := GitChanged(cwd)

	if c.sig != nil && c.sig.Err() != nil {
		_ = h.CloseTab(tabID)
		releaseInPlace()
		ReleaseIsolation(iso, nil)
		return s.resultForModel(util.NewObj("taskId", tabID, "cli", cli, "status", "cancelled", "cancelledBy", "nomi",
			"summary", "", "filesVerified", false, "approvals", approvalsZero(),
			"durationMs", s.d.Now()-t0, "isolationNote", publicIsolationNote(iso)), c), nil
	}

	prompt := preview
	var beforeV any
	if before != nil {
		ba := make([]any, len(before))
		for i, f := range before {
			ba[i] = f
		}
		beforeV = ba
	}
	o := util.NewObj("taskId", tabID, "cli", cli, "goal", goal, "cwd", cwd, "sourceCwd", sourceCwd,
		"isolation", iso.Obj(), "startedAt", t0, "before", beforeV, "status", "running")
	if p := optStr(in, "priority"); p != "" {
		o.Set("priority", p)
	}
	if c.ec.ConversationID != "" {
		o.Set("conversationId", c.ec.ConversationID)
	}
	task := &bgTask{o: o, iso: iso, projectID: ws.ProjectID, releaseInPlace: releaseInPlace, ctx: c, lent: lent}
	s.mu.Lock()
	s.setTask(task)
	s.persistTasks()
	s.mu.Unlock()
	if background {
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.runChild(task, prompt, false, nil) }()
		note := "（注意：工作目录不是 git 仓库，并行任务可能互相修改文件）"
		switch iso.Kind {
		case IsoWorktree:
			note = "（" + formatWorktreeBranchNote(iso.BaseBranch) + "，做完落地到当前工作区或新分支）"
		case IsoInPlace:
			note = "（直接在工作目录里改；并行任务改到同一个文件时按优先级让路）"
		}
		return s.resultForModel(util.NewObj("taskId", tabID, "cli", cli, "status", "running",
			"summary", cliName[cli]+" 已在后台开始："+slice(goal, 80)+"。可用 delegate_status 查询进度；完成后会在对话里通知。"+note,
			"filesVerified", false, "approvals", approvalsZero(),
			"durationMs", s.d.Now()-t0, "isolationNote", publicIsolationNote(iso)), c), nil
	}
	// 任务已记为 running，由它自己计数：名额在这里还回去（借来的跑完才还）
	if !lent {
		release()
	}
	// 同步委派这一次运行有自己的信号：继承父这一轮（父轮取消会连带取消，带上 BackgroundRun 等值），
	// delegate_stop 只取消它，不取消父轮
	// 父信号可能为 nil（调用方没有这一轮的信号）：派生时用 Background 兜底，cancelledByParent 按没取消处理
	parent := c.sig
	if parent == nil {
		parent = context.Background()
	}
	runCtx, stop := context.WithCancelCause(parent)
	s.mu.Lock()
	task.stop = stop
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		task.stop = nil
		s.mu.Unlock()
		// 跑完就释放这次运行的信号；父轮没取消的话标成 delegate_stop 取消（别算成 nomi 取消）
		if parent.Err() == nil {
			stop(stopReasonDiscarded{})
		} else {
			stop(context.Cause(parent))
		}
	}()
	return s.runChild(task, prompt, true, runCtx), nil
}

// taskRetired：任务这些状态下它的标签空出来了，可以给同一种新委派接着用
var taskRetired = []string{tasks.StatusDone, tasks.StatusFailed, tasks.StatusCancelled, tasks.StatusExpired, tasks.StatusIdle}

// taskNotReusable：委派标签上一个任务还在跑、等处理，或者以失败收场（失败会话可能已毒化/损坏，不再复用给新委派）
func (s *Service) taskNotReusable(taskID string) bool {
	if s.d.Tasks != nil {
		if rec := s.d.Tasks.Get(taskID); rec != nil {
			return rec.Task.Status == tasks.StatusFailed || !contains(taskRetired, rec.Task.Status)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tasks[taskID]
	return t != nil && (t.status() == "running" || t.status() == "error")
}

// reusableTab：能接着用的委派标签与挑选时它的拥有者（taskId）
func (s *Service) reusableTab(key string) (string, string) {
	if key == "" {
		return "", ""
	}
	tabs, _ := s.d.Harness.ListTabs().Get("tabs").([]any)
	id := FindReusableTab(tabs, key, s.d.Now(), s.taskNotReusable)
	return id, ReuseOwner(tabs, id)
}

var (
	permanentErrRE = regexp.MustCompile(`(?i)\b(401|403)\b|unauthorized|invalid[_ -]?api[_ -]?key|authentication[_ -]?(failed|required)|auth_required|not logged in|needs sign-in|please run /login|需要登录|尚未登录|先登录|insufficient[_ -]?quota|credit balance is too low|billing|model[_ -]?not[_ -]?found|untrusted`)
	transientErrRE = regexp.MustCompile(`(?i)\b(408|409|425|429|5\d\d)\b|rate.?limit|overloaded|timeout|timed? ?out|too many requests|temporarily unavailable|try again|请求超时`)
	networkErrRE   = regexp.MustCompile(`(?i)ECONNRESET|ECONNREFUSED|ENOTFOUND|EAI_AGAIN|EPIPE|\bEOF\b|broken pipe|socket hang up|network|connection reset|connection refused|no such host|stream (disconnected|closed|ended)|incomplete chunked|reconnect|rpc connection closed`)
	cliExecErrRE   = regexp.MustCompile(`(?i)error_during_execution|error_max_turns|process exited|进程已退出|app-server error|(codex|claude|dsh|grok)-error|(codex|claude|dsh|grok) 出错|turn\.failed|exit code|exited with code|退出码|couldn't start an acp session|无法启动.*acp 会话|acp session ended|会话已结束|internal error|empty_result|auto mode can't check actions|自动模式在这个会话里校验不了动作|auto_mode_no_check_in_session`)
)

// classifyRunError：agent 这一轮出错的错误码（upstream_transient / network / executor_crashed / executor_failed）
func classifyRunError(msg string) string {
	if permanentErrRE.MatchString(msg) {
		return "executor_failed"
	}
	switch {
	case transientErrRE.MatchString(msg):
		return "upstream_transient"
	case networkErrRE.MatchString(msg):
		return "network"
	case cliExecErrRE.MatchString(msg):
		return "executor_crashed"
	}
	return "executor_failed"
}

func isRetryableRunError(code string) bool {
	return code == "upstream_transient" || code == "network" || code == "executor_crashed"
}

// stopReasonDiscarded：同步委派这一次运行自己的信号被 delegate_stop 取消时用的原因（父这一轮没被取消）
type stopReasonDiscarded struct{}

func (stopReasonDiscarded) Error() string { return "delegate stopped" }

// cancelledByParent：这一次运行的信号被取消，取消是父这一轮带下来的（nomi 取消）还是 delegate_stop（user）。
// 已经取消的子信号若父轮还没取消，Cause 就是 delegate_stop 标上的原因
func cancelledByParent(sig context.Context) bool {
	var d stopReasonDiscarded
	return !errors.As(context.Cause(sig), &d)
}

func (s *Service) runChild(task *bgTask, prompt string, linkAbort bool, sig context.Context) *util.Obj {
	if task.releaseInPlace != nil {
		defer task.releaseInPlace()
	}
	h := s.d.Harness
	// 取消监控 goroutine 要用 taskId，登记后不再变；o 在运行期间被 finalize 写，goroutine 里不能再读 o
	tabID := task.id()
	if !linkAbort {
		// 与 slotReleaser 里同一把锁：名额还回去时 noteLoadLocked 会读 o 的 status/background
		s.mu.Lock()
		task.o.Set("background", true)
		s.mu.Unlock()
	}
	if task.iso != nil && task.iso.Kind == IsoInPlace {
		s.d.Claims.Register(task.id(), task.iso.GitRoot, util.Str(task.o.Get("cwd")), util.Str(task.o.Get("priority")),
			"Nomi · "+slice(trim(util.Str(task.o.Get("goal"))), 30))
	}
	var cancelledByNomi bool
	var cmu sync.Mutex
	done := make(chan struct{})
	if linkAbort && sig != nil {
		go func() {
			select {
			case <-sig.Done():
				cmu.Lock()
				cancelledByNomi = cancelledByParent(sig)
				cmu.Unlock()
				h.CancelTab(tabID)
			case <-done:
			}
		}()
	}
	status := "done"
	text := ""
	errMsg := ""
	errCode := ""
	var usage any
	curPrompt := prompt
	maxRetries := s.maxRetries()
	retries := 0
	for {
		r, err := h.SendTab(task.id(), curPrompt)
		if err == nil {
			status = "done"
			errMsg, errCode = "", ""
			if r != nil {
				text = util.Str(r.Get("text"))
				usage = r.Get("usage")
			}
			break
		}
		var se *harness.StoppedError
		if errors.As(err, &se) {
			status = "cancelled"
			text = se.PartialText
			break
		}
		if sig != nil && sig.Err() != nil {
			status = "cancelled"
			cmu.Lock()
			cancelledByNomi = cancelledByParent(sig)
			cmu.Unlock()
			break
		}
		errMsg = err.Error()
		errCode = classifyRunError(errMsg)
		if !isRetryableRunError(errCode) || retries >= maxRetries {
			status = "error"
			if retries > 0 {
				errMsg += "（已自动重试 " + strconv.Itoa(retries) + " 次仍失败；请改用其他可用 agent 或直接用自身工具继续完成）"
			}
			break
		}
		wait := s.retryBackoff(retries + 1)
		if wait > 0 {
			if sig != nil {
				select {
				case <-sig.Done():
					status = "cancelled"
					cmu.Lock()
					cancelledByNomi = cancelledByParent(sig)
					cmu.Unlock()
				case <-time.After(wait):
				}
				if status == "cancelled" {
					break
				}
			} else {
				time.Sleep(wait)
			}
		}
		retries++
		if rh, ok := h.(RecoverableHarness); ok {
			rh.RecoverTab(task.id(), retries >= 3)
		}
		if retries >= 3 {
			curPrompt = "【自动恢复重试】前序尝试在运行中途异常中断，工作目录里可能已有部分已完成的改动。请先检查当前工作目录与 git 状态，保留并承接已完成部分，继续完成剩余目标：\n\n" + prompt
		} else {
			curPrompt = "上次执行因运行错误中断（第 " + strconv.Itoa(retries) + " 次自动重试）。请先检查工作目录与 git 状态，确认哪些已经做过，不要重复对外动作；接着完成剩余目标并照原格式汇报。"
		}
	}
	close(done)
	cmu.Lock()
	by := ""
	if status == "cancelled" {
		by = "user"
		if cancelledByNomi {
			by = "nomi"
		}
	}
	cmu.Unlock()
	return s.finalize(task, status, text, errMsg, errCode, usage, by)
}
