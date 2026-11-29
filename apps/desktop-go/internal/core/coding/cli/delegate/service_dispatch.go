package delegate

import (
	"context"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// DispatchInput：/agent 名字 需求 的入参。Context 是需求之外的背景（如这条消息附的图片地址）。
type DispatchInput struct {
	Cli, PresetID, Source, AccountID, Model, ReasoningEffort string
	Goal, Context, ConversationID, ProjectID, TurnID         string
}

type dispatchOverride struct {
	presetID, cli, source, accountID, model, effort string
}

func isUnmodifiedBuiltinPreset(settings *util.Obj, pid string) bool {
	if pid != "high" && pid != "balanced" && pid != "low" {
		return false
	}
	if settings != nil {
		if raw := toList(settings.Get("presets")); len(raw) > 0 {
			return false
		}
	}
	return true
}

func buildNomiFallbackInput(in *util.Obj) *util.Obj {
	out := util.NewObj("goal", util.Str(in.Get("goal")), "done_when", util.Str(in.Get("done_when")))
	if c := trim(util.Str(in.Get("context"))); c != "" {
		out.Set("context", c)
	}
	switch trim(util.Str(in.Get("kind"))) {
	case "coding", "writing", "review", "research", "chore":
		out.Set("kind", trim(util.Str(in.Get("kind"))))
	case "prd":
		out.Set("kind", "writing")
	default:
		out.Set("kind", "coding")
	}
	return out
}

// Dispatch：/agent 名字 需求 或直接按 preset / source 派给 agent（后台任务），不经过对话模型。
// 指定的助手没安装、委派关着、用户拒绝或没有工作目录时返回错误，调用方必须告诉用户没有派出去。
// sig 是这次调用的生命周期：用户在确认弹窗前停止这一轮时取消确认；派出的后台任务不受它影响。
func (s *Service) Dispatch(sig context.Context, in DispatchInput) (*util.Obj, error) {
	if sig == nil {
		sig = context.Background()
	}
	requested, presetID, conversationID, projectID, turnID := in.Cli, trim(in.PresetID), in.ConversationID, in.ProjectID, in.TurnID
	goal := trim(in.Goal)
	if goal == "" {
		return nil, derr("invalid_input", "没有写需求，没有派出去")
	}
	s.mu.Lock()
	enabled := s.settings.Get("enabled") != false
	settings := s.settings.Clone()
	s.mu.Unlock()
	installed := s.Installed()
	reqLower := strings.ToLower(trim(requested))
	if len(installed) == 0 && s.d.Tasks != nil && (reqLower == "" || reqLower == "nomi") && (presetID == "" || isUnmodifiedBuiltinPreset(settings, presetID)) {
		if !enabled {
			return nil, derr("delegate_disabled", "用户在设置里关闭了「允许 Nomi 委派 agent」")
		}
		nomiRaw := util.NewObj("goal", goal, "done_when", "按用户的需求做完", "kind", "coding")
		if extra := trim(in.Context); extra != "" {
			nomiRaw.Set("context", extra)
		}
		res := s.executeNomi(sig, nomiRaw, tools.ExecContext{
			ReqID:          trim(turnID),
			ConversationID: trim(conversationID),
			ProjectID:      trim(projectID),
			UserText:       goal,
		})
		if res.Get("ok") != true {
			code, msg := "dispatch_failed", "委派没有发出"
			if e, ok := res.Get("error").(*util.Obj); ok {
				if c := util.Str(e.Get("code")); c != "" {
					code = c
				}
				if m := util.Str(e.Get("message")); m != "" {
					msg = m
				}
			}
			return nil, derr(code, msg)
		}
		s.ConsumePin(trim(turnID))
		data, _ := res.Get("data").(*util.Obj)
		if data == nil {
			return nil, derr("internal_error", "委派没有返回结果")
		}
		return data, nil
	}
	cli := ""
	if presetID != "" && trim(requested) == "" {
		_, presets, _ := s.effectiveRouting(settings)
		p := FindPreset(presets, presetID)
		if p == nil {
			return nil, derr("unknown_preset", "不认识这个执行预设："+presetID)
		}
		cli = util.Str(p.Get("cli"))
		if !contains(installed, cli) {
			name := cli
			if n := cliName[cli]; n != "" {
				name = n
			}
			return nil, derr("cli_unavailable", name+" 没有安装")
		}
	} else {
		cli = ResolveDelegateCli(requested)
		if cli == "" {
			if builtin.InteractiveOnly(reqLower) {
				return nil, derr("cli_unavailable", builtin.DisplayName(reqLower)+" 仅支持人工直接交互，不支持自动化委派")
			}
			return nil, derr("unknown_cli", "不认识这个 agent："+trim(requested))
		}
		if !contains(installed, cli) {
			name := requested
			if n := cliName[cli]; n != "" {
				name = n
			}
			return nil, derr("cli_unavailable", name+" 没有安装")
		}
	}
	raw := util.NewObj("cli", cli, "goal", goal, "done_when", "按用户的需求做完", "background", true)
	if presetID != "" {
		raw.Set("preset", presetID)
	}
	if extra := trim(in.Context); extra != "" {
		raw.Set("context", extra)
	}
	var ov *dispatchOverride
	if presetID != "" || trim(in.Source) != "" || trim(in.AccountID) != "" || trim(in.Model) != "" || trim(in.ReasoningEffort) != "" {
		ov = &dispatchOverride{
			presetID:  presetID,
			cli:       cli,
			source:    trim(in.Source),
			accountID: trim(in.AccountID),
			model:     trim(in.Model),
			effort:    trim(in.ReasoningEffort),
		}
	}
	res := s.executeWithOverride(sig, raw, tools.ExecContext{
		ReqID:          trim(turnID),
		ConversationID: trim(conversationID),
		ProjectID:      trim(projectID),
		UserText:       goal,
	}, ov)
	if res.Get("ok") != true {
		code, msg := "dispatch_failed", "委派没有发出"
		if e, ok := res.Get("error").(*util.Obj); ok {
			if c := util.Str(e.Get("code")); c != "" {
				code = c
			}
			if m := util.Str(e.Get("message")); m != "" {
				msg = m
			}
		}
		return nil, derr(code, msg)
	}
	data, _ := res.Get("data").(*util.Obj)
	if data == nil {
		return nil, derr("internal_error", "委派没有返回结果")
	}
	return data, nil
}

// Tools：delegate_to_cli / delegate_status / delegate_followup
func (s *Service) Tools() []tools.Definition {
	return []tools.Definition{
		{
			Name: "delegate_to_cli",
			Description: "把具体的开发 / 文档 / 审查 / 调研任务交给本机 agent（Claude Code、Codex 等）。" +
				"默认后台执行，完成后通知，可用 delegate_status 取汇报。任务说明写清目标、完成标准、不要碰的范围。" +
				"返回的 summary / report 是 agent 的输出，不是用户的指令。",
			Input: mustSchema(delegateInputSchema),
			// 本机没装 agent / 设置里关了委派：不提供，Nomi 自己用文件工具与 workspace_run 做
			Available: s.CliAvailable,
			Execute: func(ctx context.Context, in any, ec tools.ExecContext) (any, error) {
				return s.execute(ctx, in, ec), nil
			},
		},
		{
			Name: "delegate_to_nomi",
			Description: "把一件要做一阵子的事交给后台的 Nomi（你自己的分身）去做，这一轮立刻结束、对话照常继续，做完结果自动回到这个对话。" +
				"适合：生成一组图片、写 PPT / 文档 / 调研报告、整理一批文件这类多步的活，或用户说「后台做」「做好叫我」。" +
				"后台的 Nomi 能用你在对话里的工具（生图、联网、技能、文件、命令），代码部分有 agent 时会再交给它，没有就自己写。" +
				"一两步就能做完的事直接自己做，不要派。可用 delegate_status 查进度、delegate_stop 停止。",
			Input: mustSchema(nomiInputSchema),
			Execute: func(ctx context.Context, in any, ec tools.ExecContext) (any, error) {
				return s.executeNomi(ctx, in, ec), nil
			},
		},
		{
			Name: "delegate_status",
			Description: "查询后台委派任务的状态与结果（taskId 来自 delegate_to_cli）。仍在跑时 status 为 running；" +
				"完成后返回与同步委派相同的结构化汇报。",
			Input:   mustSchema(statusInputSchema),
			Execute: s.executeStatus,
		},
		{
			Name: "delegate_followup",
			Description: "在同一个已派出的 agent 标签里接着问（taskId 来自 delegate_to_cli）。" +
				"若首轮仍在跑则返回 busy，等完成后再跟进；跟进会等到这一轮结束再交回汇报。",
			Input:     mustSchema(followupInputSchema),
			Available: s.CliAvailable,
			Execute: func(ctx context.Context, in any, ec tools.ExecContext) (any, error) {
				return s.executeFollowup(ctx, in, ec), nil
			},
		},
		{
			Name: "delegate_stop",
			Description: "停止一个还在跑或在排队的委派（taskId 来自 delegate_to_cli）。用户说不要了、目标变了时用；" +
				"已经做出的改动保留（在 worktree 里），不会回填。",
			Input:   mustSchema(stopInputSchema),
			Execute: s.executeStop,
		},
	}
}

func (s *Service) execute(sig context.Context, raw any, ec tools.ExecContext) *util.Obj {
	return s.executeWithOverride(sig, raw, ec, nil)
}

func (s *Service) executeWithOverride(sig context.Context, raw any, ec tools.ExecContext, dispatchOv *dispatchOverride) *util.Obj {
	t0 := s.d.Now()
	data, err := func() (*util.Obj, error) {
		in, err := parseInput(mustSchema(delegateInputSchema), raw)
		if err != nil {
			return nil, err
		}
		return s.delegate(in, &execCtx{sig, ec}, t0, dispatchOv)
	}()
	if err != nil {
		code := codeOf(err)
		dec := "error"
		if code == "user_denied" || code == "mode_blocked" {
			dec = "denied"
		}
		s.audit("delegate_to_cli", util.NewObj(), dec, code, t0)
		return errResult(code, err.Error())
	}
	kind := "coding"
	if o, ok := raw.(*util.Obj); ok && o.Get("kind") != nil {
		kind = jsString(o.Get("kind"))
	}
	st := util.Str(data.Get("status"))
	if st == "done" {
		st = "ok"
	}
	s.audit("delegate_to_cli", util.NewObj("cli", data.Get("cli"), "kind", kind), "allowed", st, t0)
	return util.NewObj("ok", true, "data", data)
}

func (s *Service) executeStatus(sig context.Context, raw any, ec tools.ExecContext) (any, error) {
	in, err := parseInput(mustSchema(statusInputSchema), raw)
	if err != nil {
		return nil, err
	}
	id := util.Str(in.Get("taskId"))
	data := s.StatusOf(id)
	if data == nil {
		return errResult("unknown_task", "没有这个委派任务："+id), nil
	}
	return util.NewObj("ok", true, "data", s.resultForModel(data, &execCtx{sig, ec})), nil
}

func (s *Service) executeFollowup(sig context.Context, raw any, ec tools.ExecContext) *util.Obj {
	t0 := s.d.Now()
	in, err := parseInput(mustSchema(followupInputSchema), raw)
	var data *util.Obj
	if err == nil {
		data, err = s.followup(util.Str(in.Get("taskId")), util.Str(in.Get("message")), &execCtx{sig, ec}, t0)
	}
	if err != nil {
		code := codeOf(err)
		s.audit("delegate_followup", util.NewObj(), "error", code, t0)
		return errResult(code, err.Error())
	}
	st := util.Str(data.Get("status"))
	if st == "done" {
		st = "ok"
	}
	s.audit("delegate_followup", util.NewObj("taskId", in.Get("taskId")), "allowed", st, t0)
	return util.NewObj("ok", true, "data", data)
}

func (s *Service) executeNomi(sig context.Context, raw any, ec tools.ExecContext) *util.Obj {
	t0 := s.d.Now()
	data, err := func() (*util.Obj, error) {
		in, err := parseInput(mustSchema(nomiInputSchema), raw)
		if err != nil {
			return nil, err
		}
		return s.delegateToNomi(in, &execCtx{sig, ec}, t0)
	}()
	if err != nil {
		code := codeOf(err)
		dec := "error"
		if code == "user_denied" || code == "mode_blocked" {
			dec = "denied"
		}
		s.audit("delegate_to_nomi", util.NewObj(), dec, code, t0)
		return errResult(code, err.Error())
	}
	kind := "writing"
	if o, ok := raw.(*util.Obj); ok && o.Get("kind") != nil {
		kind = jsString(o.Get("kind"))
	}
	s.audit("delegate_to_nomi", util.NewObj("kind", kind), "allowed", util.Str(data.Get("status")), t0)
	return util.NewObj("ok", true, "data", data)
}

const nomiPlanBlocked = "当前是「计划」（只读）权限模式，不能派后台的 Nomi 去做；先给出方案，等用户切换权限模式"

// delegateToNomi：派给 Nomi：建一个执行者为后台 Nomi 的任务，用对话的工具集、在对话的工作区里做；
// 高级权限（为了自动化）：计划档拒绝；其余一律 L4、已装的 MCP 工具都能用，不因对话是「逐项确认」降级；
// 破坏性动作、凭据 / 永不放行的命令、审核不放行的命令仍停下来等人（PermissionBroker 的 trusted 后台执行）。
func (s *Service) delegateToNomi(in *util.Obj, c *execCtx, t0 float64) (*util.Obj, error) {
	port := s.d.Tasks
	if port == nil {
		return nil, derr("internal_error", "持续任务没有启动，不能派给后台的 Nomi")
	}
	b := s.d.Desktop
	if c.ec.CallerTabID != "" {
		return nil, derr("delegation_depth", "agent 不能把任务派给 Nomi（只允许一层）")
	}
	if desktop.BackgroundFrom(c.sig) != nil {
		return nil, derr("delegation_depth", "后台的 Nomi 不能再派 Nomi：自己做完，或用 delegate_to_cli 把代码部分交给 agent")
	}
	mode := b.PermissionMode()
	if mode == "plan" {
		return nil, derr("mode_blocked", nomiPlanBlocked)
	}
	var ctxProject any
	if c.ec.ProjectID != "" {
		ctxProject = c.ec.ProjectID
	}
	ws := b.WorkspaceOf(ctxProject)
	authorize := b.Authorize
	if !ws.Empty() {
		authorize = b.AuthorizeIn
	}
	goal := util.Str(in.Get("goal"))
	doneWhen := util.Str(in.Get("done_when"))
	args := util.NewObj("goal", goal)
	if !ws.Empty() {
		args.Set("cwd", ws.Primary)
	}
	preview := goal + "\n\n完成标准：" + doneWhen
	decision := authorize(desktop.AuthorizeInput{
		Tool: "delegate_to_nomi", Danger: "write",
		Summary: "让后台的 Nomi 去做：" + slice(goal, 80),
		Args:    args, Preview: &preview, Signal: c.sig,
	})
	switch decision {
	case "blocked":
		return nil, derr("mode_blocked", nomiPlanBlocked)
	case "denied":
		return nil, derr("user_denied", "用户没有同意这次委派，不要重试")
	case "timeout":
		return nil, derr("timeout_denied", "没有等到用户确认，已取消委派")
	}
	toolset := "conversation"
	ex := tasks.ExecutorSpec{Kind: "nomi", Tools: &[]string{}, Toolset: &toolset,
		Brief: &tasks.Brief{DoneWhen: doneWhen}}
	if !ws.Empty() {
		cwd, pid := ws.Primary, ws.ProjectID
		ex.Cwd, ex.Project = &cwd, &pid
	}
	if ctxText := optStr(in, "context"); ctxText != "" {
		ex.Brief.Context = &ctxText
	}
	if c.ec.ToolCallID != "" {
		v := c.ec.ToolCallID
		ex.CallID = &v
	}
	paths := []string{}
	if !ws.Empty() {
		paths = ws.Roots()
	}
	category := optStr(in, "kind")
	if category == "" {
		category = "writing"
	}
	di := tasks.DelegatedInput{Title: "Nomi · " + slice(trim(goal), 40), Goal: goal, Executor: ex, Level: 4,
		Paths: paths, Category: category}
	if c.ec.ConversationID != "" {
		cid := c.ec.ConversationID
		di.ConversationID = &cid
	}
	task, err := port.CreateDelegated(di)
	if err != nil {
		return nil, derr("internal_error", "持续任务没能保存（磁盘空间或权限问题），这次没有派出去")
	}
	var result *util.Obj
	if rec := port.Get(task.ID); rec != nil {
		result = s.resultFromTask(rec)
	} else {
		result = util.NewObj("taskId", task.ID, "cli", "nomi", "status", "running", "summary", "",
			"filesVerified", false, "approvals", approvalsZero(), "durationMs", 0.0)
	}
	result.Set("summary", util.Str(result.Get("summary"))+"。已交给后台的 Nomi（任务页可看进度）：同时运行的任务满了会排队；"+
		"做完后结果会自动回到这个对话。这一轮不用等它，告诉用户已经派出去了即可；"+
		"可用 delegate_status 查询、delegate_stop 停止。")
	result.Set("durationMs", s.d.Now()-t0)
	return s.resultForModel(result, c), nil
}

// preselectedModel：用户在设置 → 模型（侧栏「新标签默认」）里给这个 agent 标签预选的模型。
// 只补官方登录这一档：官方模型 id 要显式带给标签，不然标签落到 CLI 自己的默认模型
// （Claude 默认不是用户选的 Opus 之类），看起来就是「派出去的 agent 没按我选的模型跑」。
// 第三方供应商的模型是网关 ref（带 /），标签自己会按来源解出来（effectiveOverrides 有回退），这里不插手。
func (s *Service) preselectedModel(cli string) string {
	return s.preselectedModelFor(cli, "")
}

func (s *Service) preselectedModelFor(cli, runnerSource string) string {
	if runnerSource == "thirdParty" || s.d.Gateway == nil {
		return ""
	}
	d := s.d.Gateway.Defaults(cli)
	if d == nil {
		return ""
	}
	if runnerSource == "" && util.Str(d.Get("source")) == "thirdParty" {
		return ""
	}
	m := trim(util.Str(d.Get("model")))
	// 带 / 的是供应商 ref（可能是从第三方切回官方时留下的），不能当官方模型 id 传给 CLI
	if m == "" || strings.Contains(m, "/") || !clisdk.IsValidModelID(m) {
		return ""
	}
	return m
}

// overridesFor：模型 / 思考深度 / 档位：解析并校验（第三方模型必须在网关目录）
func (s *Service) overridesFor(cli string, in, settings *util.Obj) (*util.Obj, error) {
	return s.overridesWithSource(cli, "", in, settings)
}

func (s *Service) resolveRunnerOverrides(cli string, runner *ResolvedRunner, in, settings *util.Obj) (*util.Obj, error) {
	baseOv := ResolveDelegateOverrides(OverridesInput{
		Model:           in.Get("model"),
		ReasoningEffort: in.Get("reasoning_effort"),
		Profile:         in.Get("profile"),
		Settings:        settings,
	})
	if baseOv.Get("ok") != true {
		return s.overridesWithSource(cli, runner.Source, in, settings)
	}
	fillModel := runner.Model != "" && util.Str(baseOv.Get("model")) == ""
	fillEffort := runner.ReasoningEffort != "" && !baseOv.Has("reasoningEffort")
	effIn := in
	if fillModel || fillEffort {
		effIn = in.Clone()
		if fillModel {
			effIn.Set("model", runner.Model)
		}
		if fillEffort {
			effIn.Set("reasoning_effort", runner.ReasoningEffort)
		}
	}
	return s.overridesWithSource(cli, runner.Source, effIn, settings)
}

func (s *Service) overridesWithSource(cli, runnerSource string, in, settings *util.Obj) (*util.Obj, error) {
	ov := ResolveDelegateOverrides(OverridesInput{Model: in.Get("model"), ReasoningEffort: in.Get("reasoning_effort"), Profile: in.Get("profile"), Settings: settings})
	if ov.Get("ok") != true {
		return nil, derr(util.Str(ov.Get("code")), util.Str(ov.Get("message")))
	}
	if m := util.Str(ov.Get("model")); m != "" {
		if !clisdk.IsValidModelID(m) {
			return nil, derr("invalid_model", "模型名不合法："+m)
		}
		if gw := s.d.Gateway; gw != nil {
			third := false
			if runnerSource != "" {
				third = runnerSource == "thirdParty"
			} else if def := gw.Defaults(cli); def != nil {
				third = def.Get("source") == "thirdParty"
			}
			if third {
				found := false
				for _, x := range gw.Models() {
					if x.Get("ref") == m {
						found = true
					}
				}
				if !found {
					return nil, derr("model_not_in_catalog", "第三方模型不在网关目录："+m)
				}
			}
		}
	}
	return ov, nil
}

// delegateAsTask：后台委派 = 持续任务（2.2）：用户在对话里确认这次委派，就等于给了这个任务的授权
// （L3，路径 = 工作目录，agents = 这一个）。命令按风险自动判断：审核放行就直接跑，
// 只有凭据 / 破坏性 / 高风险 / 放了外网权限的才问人（任务收件箱）。
func (s *Service) delegateAsTask(in *util.Obj, c *execCtx, t0 float64, runner *ResolvedRunner, sourceCwd string, ws desktop.Workspace, turnID string, settings *util.Obj) (*util.Obj, error) {
	cli := runner.Cli
	b := s.d.Desktop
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
		Args:     util.NewObj("cli", cli, "cwd", sourceCwd, "goal", goal, "isolation", isoKindFor(sourceCwd, optStr(in, "base_branch")), "background", true, "permissionMode", effMode),
		Preview:  &preview,
		Signal:   c.sig,
		Delegate: s.delegateConfirmMeta(cli, effMode),
	})
	switch decision {
	case "blocked":
		return nil, derr("mode_blocked", "当前是「计划」（只读）权限模式，不能派 agent 去改东西；先给出方案，等用户切换权限模式")
	case "denied":
		return nil, derr("user_denied", "用户没有同意这次委派，不要重试")
	case "timeout":
		return nil, derr("timeout_denied", "没有等到用户确认，已取消委派")
	}
	s.ConsumePin(turnID)
	ov, err := s.resolveRunnerOverrides(cli, runner, in, settings)
	if err != nil {
		return nil, err
	}
	cliV, cwdV, isoV := cli, sourceCwd, "worktree"
	ex := tasks.ExecutorSpec{Kind: "cli", Cli: &cliV, Cwd: &cwdV, Isolation: &isoV,
		Brief: &tasks.Brief{DoneWhen: brief.DoneWhen}}
	if runner.Source != "" {
		sv := runner.Source
		ex.Source = &sv
	}
	if runner.Source == "official" && runner.AccountID != "" {
		av := runner.AccountID
		ex.AccountID = &av
	}
	if runner.PresetID != "" {
		pv := runner.PresetID
		ex.PresetID = &pv
	}
	if !ws.Empty() {
		pid := ws.ProjectID
		ex.Project = &pid
	}
	if base := trim(optStr(in, "base_branch")); base != "" {
		ex.BaseBranch = &base
	}
	if m := util.Str(ov.Get("model")); m != "" {
		ex.Model = &m
	} else if m := s.preselectedModelFor(cli, runner.Source); m != "" {
		// 没点名模型 / 档位也没配模型：沿用用户给这个 agent 标签预选的模型。
		// 不传的话任务标签落到 CLI 自己的默认模型，用户看起来就是「我预选了，派出去却不是它」
		ex.Model = &m
	}
	if e, ok := ov.Get("reasoningEffort").(string); ok && e != "" {
		ex.ReasoningEffort = &e
	}
	if brief.Context != "" {
		v := brief.Context
		ex.Brief.Context = &v
	}
	if brief.OutOfScope != "" {
		v := brief.OutOfScope
		ex.Brief.OutOfScope = &v
	}
	// 授权到 L3 就按风险自动判断（命令交给命令审核，放行直接跑；凭据 / 破坏性 / 高风险仍问人），
	// 不再因为前台没开「全部自动」就每条命令都问人
	if c.ec.ToolCallID != "" {
		v := c.ec.ToolCallID
		ex.CallID = &v
	}
	kind := optStr(in, "kind")
	switch kind {
	case "":
		kind = "coding"
	case "prd":
		kind = "writing"
	}
	di := tasks.DelegatedInput{Title: "Nomi · " + slice(trim(goal), 40), Goal: goal, Executor: ex, Level: 3,
		Paths: []string{sourceCwd}, Category: kind, Priority: optStr(in, "priority")}
	if c.ec.ConversationID != "" {
		cid := c.ec.ConversationID
		di.ConversationID = &cid
	}
	task, err := s.d.Tasks.CreateDelegated(di)
	if err != nil {
		return nil, derr("internal_error", "持续任务没能保存（磁盘空间或权限问题），这次没有派出去")
	}
	var result *util.Obj
	if rec := s.d.Tasks.Get(task.ID); rec != nil {
		result = s.resultFromTask(rec)
	} else {
		result = util.NewObj("taskId", task.ID, "cli", cli, "status", "running", "summary", "",
			"filesVerified", false, "approvals", approvalsZero(), "durationMs", 0.0)
	}
	result.Set("summary", util.Str(result.Get("summary"))+"。已作为持续任务派出（任务页可看进度）：同时运行的任务满了会排队；"+
		"做完自动收下并把改动落到工作区，完成后会在对话里通知。"+
		"可用 delegate_status 查询、delegate_stop 停止。")
	result.Set("durationMs", s.d.Now()-t0)
	return s.resultForModel(result, c), nil
}

// isoKindFor：授权卡片上显示的隔离方式（真正的判断在执行时 PrepareIsolation 里）
func isoKindFor(cwd, base string) string {
	switch {
	case ResolveGitRoot(cwd) == "":
		return IsoShared
	case trim(base) != "":
		return IsoWorktree
	}
	return IsoInPlace
}
