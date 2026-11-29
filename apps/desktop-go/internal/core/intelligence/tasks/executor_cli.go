package tasks

// `cli` 执行者：用户装好、配好的 agent 在后台标签里执行任务（docs/features/scheduling-calendar.md）。
// 默认直接在代码目录里改（同仓库并行的任务按文件、按优先级让路）；指定了别的分支做基线时在 worktree 里改，
// 验收（或验收卡片上的回填）时落地：改动少拷回当前工作区，改动多提交到新分支。
// 同一种任务接着用上一次的会话；授权等级换算权限档、审批先过确定性命令分类、用户在标签里接手 → takenOver。

import (
	"slices"
	"strings"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/sandbox"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
)

// osSandboxSupported：系统级 agent 沙箱是否可用（目前仅 macOS 且内置执行文件在）。
// Windows / Linux 为假：L3 不切到 auto，命令保持逐条确认。测试里可替换。
var osSandboxSupported = sandbox.Supported

// CliTabEvent：编排器的标签事件（只用到审批相关字段）
type CliTabEvent struct {
	TabID   string
	Type    string
	ID      string
	Summary string
	Kind    string
	Reason  string
	Usage   *UsageDelta
}

// CliCreateTab：新建后台标签的参数
type CliCreateTab struct {
	Backend string
	Cwd     string
	// Project：任务的项目（标签带上项目的其余文件夹）
	Project        string
	Title          string
	PermissionMode string // plan | acceptEdits
	Goal           string
	TaskID         string
	ModelOverride  string
	// Source / AccountID：多来源执行参数（local | official | thirdParty；仅 official 传 AccountID）
	Source    string
	AccountID string
	// ReasoningEffort：委派带过来的思考深度
	ReasoningEffort string
	// GithubAccess：授权里有 GitHub 对外能力，标签不隔离 gh 登录
	GithubAccess bool
	// SandboxGrants：沙箱里预先允许的类别（SandboxGrants(t)）
	SandboxGrants []string
	// ReuseKey：同一种任务的标识（之后同一种任务接着用这个标签的会话）；空 = 不复用
	ReuseKey string
	// CallID：委派任务的来源工具调用 id（对话里的子任务卡片据此找到标签）
	CallID string
}

// CliSendResult：一轮的结果
type CliSendResult struct {
	Text         string
	InputTokens  int64
	OutputTokens int64
	CostUsd      *float64
}

// CliHarness：编排器的子集；SendTab 阻塞到计划审批及后续执行结束。
// OnEvent 按顺序调用，取消订阅须等待已接收事件处理完成。
type CliHarness interface {
	Bins() map[string]bool
	CreateTab(o CliCreateTab) (string, error)
	HasTab(id string) bool
	SendTab(id, prompt string) (CliSendResult, error)
	CancelTab(id string)
	ReplyPermission(tabID, requestID string, allow bool) bool
	TakenOver(id string) bool
	OnEvent(fn func(CliTabEvent)) func()
	// IsStopped：标签被停 / 接管（harness.StoppedError）
	IsStopped(err error) bool
}

// CliIsolation：prepareIsolation 的结果
type CliIsolation struct {
	Kind         string // worktree | in-place | shared-cwd
	Cwd          string
	SourceCwd    string
	GitRoot      string
	WorktreePath string
	BaseBranch   string
	ProjectID    string
}

// CliReport：[nomi-report] 解析结果
type CliReport struct {
	Done         string
	ChangedFiles []string
	Unfinished   string
	NeedsUser    string
}

// CliPresetSpec：由 presetId 在任务触发时实时解析出的执行配置
type CliPresetSpec struct {
	Cli             string
	Source          string
	AccountID       string
	Model           string
	ReasoningEffort string
}

// CliDeps：agent 执行者的依赖（编排器、worktree、git、委派提示词与汇报格式，见 main 里的装配）
type CliDeps struct {
	Harness CliHarness
	// ResolvePreset：按 presetId 解析 agent、来源、账号、模型与思考深度（可为空）
	ResolvePreset func(presetID string) *CliPresetSpec
	// AutoAll：读前台 agent 的「全部自动」（nil = 关）：开着时后台标签用 auto 档、跑命令不再逐项问人
	AutoAll func() bool
	// NomiAuto：Nomi 主对话当前是「自动」档。该档位明确授权 Nomi 委派的子 agent
	// 在没有系统沙箱的平台也使用 auto；其它后台任务仍遵守系统沙箱限制。
	NomiAuto func() bool
	// DelegateMode：Nomi 委派任务默认给子 agent 的权限档；nil 时回退 "bypass"。
	DelegateMode func(cli string) string
	// PrepareIsolation：baseBranch 是别的分支时开 worktree，否则直接在 sourceCwd 里改（in-place / shared-cwd）
	PrepareIsolation func(sourceCwd, key, baseBranch string) (CliIsolation, error)
	// PrepareIsolationFor：带完整任务上下文的自适应隔离（优先于 PrepareIsolation；可返回原地租约释放函数）
	PrepareIsolationFor func(t Task, sourceCwd, key, baseBranch string) (CliIsolation, func(), error)
	// ReleaseIsolation：拆掉 worktree：准备好但没用上（准备期间被取消），或任务结束后；可为空
	ReleaseIsolation func(iso CliIsolation)
	// Land：worktree 落地（改动少拷回当前工作区、多则提交到新分支）并拆掉；可为空
	Land func(iso CliIsolation, files []string, title string) WorktreeApply
	// ReuseKey / ReuseTab：同一种任务接着用上一次的会话；ReuseTab 找到并接管了空闲标签时返回它的 id；可为空
	// spec 是这次执行已解析好的完整参数（档位按当前档位），标识与挑选旧标签都用它，避免各自再解析出不同结果
	ReuseKey func(t Task, cwd string, spec *TaskRunSpec) string
	ReuseTab func(t Task, cwd, mode string, spec *TaskRunSpec) string
	// Claim / Unclaim：同一仓库里直接改的并行任务按文件、按优先级裁决；Unclaim 返回自己的改动与让出去的文件；可为空
	Claim   func(tabID, gitRoot, cwd, priority, label string)
	Unclaim func(tabID string, changed []string) (mine, yielded []string)
	// EditsSince：标签在 [from, to] 之间工具事件改过的文件（补齐委派前就已 dirty 的文件）；可为空
	EditsSince func(tabID, cwd string, from, to int64) []string
	// RecoverTab：重试前重置标签的常驻进程（dropSession=true 时丢弃已损坏的原生会话并结转前文摘要）；可为空
	RecoverTab  func(tabID string, dropSession bool)
	GitChanged  func(cwd string) []string // nil = 不在 git 仓库里
	BuildPrompt func(goal, context, doneWhen, outOfScope string) string
	ParseReport func(text string) *CliReport
	// DirOk：目录还存在、仍是用户认可的工作区
	DirOk func(dir string) bool
	// EventsFor：这次执行要处理的事件（事件触发时）
	EventsFor func(taskID string, eventKey *string) []SourceEvent
}

type cliRun struct {
	gen     int
	tabID   string
	ctx     AttemptContext
	pending map[string]bool
	stopped bool
}

type cliExecutor struct {
	d    CliDeps
	mu   sync.Mutex
	runs map[string]*cliRun
	// preparing：还在准备隔离目录、尚未建标签的执行；Stop 在这里留下取消标记（#234）
	preparing map[string]*cliPrep
	// released：已经拆掉（或交给落地）的 worktree：失败放弃（Release）与任务结束（Retire）可能先后到，只处理一次
	released map[string]bool
}

// claimRelease：这个 worktree 还没处理过就记下并返回 true
func (e *cliExecutor) claimRelease(wt string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.released[wt] {
		return false
	}
	e.released[wt] = true
	return true
}

type cliPrep struct {
	gen       int
	cancelled bool
}

func NewCliExecutor(d CliDeps) Executor {
	return &cliExecutor{d: d, runs: map[string]*cliRun{}, preparing: map[string]*cliPrep{}, released: map[string]bool{}}
}

// prepCancelled：准备是否已被取消 / 撤销 / 换代
func (e *cliExecutor) prepCancelled(id string, p *cliPrep) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return p.cancelled || e.preparing[id] != p
}

func (e *cliExecutor) endPrep(id string, p *cliPrep) {
	e.mu.Lock()
	if e.preparing[id] == p {
		delete(e.preparing, id)
	}
	e.mu.Unlock()
}

var classRank = map[string]int{"external": 1, "never": 2, "credential": 3}

// ClassifySummary：整行与「标题: 」后面的部分都分类，取更严重的
func ClassifySummary(summary string) string {
	a := desktop.ClassifyCommand(summary)
	b := ""
	if i := strings.Index(summary, ":"); i >= 0 {
		b = desktop.ClassifyCommand(summary[i+1:])
	}
	if a == "" {
		return b
	}
	if b == "" || classRank[a] >= classRank[b] {
		return a
	}
	return b
}

// GithubAccess：授权里有 GitHub 连接的对外能力（github.read 以外）：标签不隔离 gh 登录（docs/features/scheduling-calendar.md）
func GithubAccess(t Task) bool {
	for _, c := range t.Grant.Connections {
		for _, x := range c.Capabilities {
			if strings.HasPrefix(x, "github.") && x != "github.read" {
				return true
			}
		}
	}
	return false
}

// SandboxGrants：agent 沙箱里预先允许的类别：授权里勾的，加上有 GitHub 对外能力时的 SSH 与 Git 凭据（要推代码）
func SandboxGrants(t Task) []string {
	out := []string{}
	for _, c := range t.Grant.Sandbox {
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if GithubAccess(t) && !slices.Contains(out, "ssh") {
		out = append(out, "ssh")
	}
	return out
}

// DecidePermission：allow 直接放行；ask 停下来等人；deny 授权外，直接拒绝。
// 计划审批一律问人；读凭据 / 合并发布永远问人；对外动作要 L4 + GitHub 对外能力；跑命令要 L3
// （事件触发的任务读过外部内容、或委派时 Nomi 没开「全部自动」：问人）。
// relaxed = 任务开了「按风险自动判断」或前台「全部自动」：委派时留下的「跑命令一律问人」不再拦，
// 凭据 / 永不放行类、对外动作、读过外部内容照旧问人。
func DecidePermission(t Task, kind, summary string, tainted, relaxed bool) string {
	if kind == "approve-plan" {
		return "ask"
	}
	level := t.Grant.Level
	// 显式关闭自动判断就逐条问人，不依赖委派时留下的 AskCommands。
	// relaxed 仍允许前台「全部自动」覆盖；未设置的新旧任务保持原来的默认策略。
	if level >= 3 && !relaxed && t.Grant.AutoJudge != nil && !*t.Grant.AutoJudge {
		return "ask"
	}
	switch ClassifySummary(summary) {
	case "credential", "never":
		return "ask"
	case "external":
		// 对外命令（git push、gh pr create……）：L4 且授权里有 GitHub 的对外能力才放行（docs/features/scheduling-calendar.md）
		if level >= 4 && GithubAccess(t) {
			return "allow"
		}
		return "ask"
	}
	if level < 3 {
		return "deny"
	}
	if !relaxed && t.Executor.Kind == "cli" && t.Executor.AskCommands != nil && *t.Executor.AskCommands {
		return "ask"
	}
	if tainted {
		return "ask"
	}
	return "allow"
}

// autoJudge：到了跑命令的等级就按风险自动判断（缺省开，用户在授权里显式关掉才逐条问人）
func autoJudge(t Task) bool {
	return t.Grant.Level >= 3 && (t.Grant.AutoJudge == nil || *t.Grant.AutoJudge)
}

// autoAll：前台「全部自动」开着（没有这个开关时为关）
func (e *cliExecutor) autoAll() bool { return e.d.AutoAll != nil && e.d.AutoAll() }

func isDelegatedCliTask(t Task) bool {
	return t.Origin.Via != nil && *t.Origin.Via == "delegate"
}

// relaxed：自动判断 / 全部自动：命令不再逐项问人（破坏性、凭据、对外、事件触发仍问）。
// Nomi 委派任务默认一律放松，不受 Nomi 自身权限模式或系统沙箱影响；
// 其它后台任务在没有系统沙箱时，只有 Nomi 明确切到「自动」才放松。
func (e *cliExecutor) relaxed(t Task) bool {
	if isDelegatedCliTask(t) {
		return true
	}
	nomiAuto := e.d.NomiAuto != nil && e.d.NomiAuto()
	return (osSandboxSupported() || nomiAuto) && (autoJudge(t) || e.autoAll() || nomiAuto)
}

// decidePermission：非委派后台任务没有系统沙箱时，即便授权里勾了「按风险自动判断」，也按「每条命令都问」处理；
// Nomi 委派任务即使没有系统沙箱也默认开启自动判断，不受 Nomi 所选模式影响。
func (e *cliExecutor) decidePermission(t Task, kind, summary string, tainted bool) string {
	if !isDelegatedCliTask(t) && !osSandboxSupported() {
		off := false
		g := t.Grant
		g.AutoJudge = &off
		t.Grant = g
	}
	return DecidePermission(t, kind, summary, tainted, e.relaxed(t))
}

// cliTaskMode：授权等级换成 agent 的权限档。L3 且放松时才用 auto；没有系统沙箱时停在 acceptEdits。
func cliTaskMode(t Task, relaxed bool) string {
	mode := "plan"
	if t.Grant.Level >= 2 {
		mode = "acceptEdits"
	}
	if t.Grant.Level >= 3 && relaxed {
		mode = "auto"
	}
	return mode
}

func (e *cliExecutor) Prepare(t Task) (ExecutionSnapshot, *TaskError) {
	ex := t.Executor
	if ex.Kind != "cli" || ex.Cwd == nil || (ex.Cli == nil && ex.PresetID == nil) {
		return ExecutionSnapshot{}, &TaskError{Code: "executor_failed", Message: "not a cli task"}
	}
	spec, ok := ResolveTaskRunSpec(e.d.ResolvePreset, &ex)
	if !ok {
		// 档位已删除或解析不出：不退回保存时的旧 cli
		return ExecutionSnapshot{}, &TaskError{Code: "config_changed", Message: presetUnavailable(strOr(ex.PresetID))}
	}
	if builtin.InteractiveOnly(spec.Cli) {
		return ExecutionSnapshot{}, &TaskError{Code: "config_changed", Message: configCliUnavailable(spec.Cli)}
	}
	// 用户点名的 agent 不可用：失败并提示，不悄悄换成别的
	if !e.d.Harness.Bins()[spec.Cli] {
		return ExecutionSnapshot{}, &TaskError{Code: "config_changed", Message: configCliUnavailable(spec.Cli)}
	}
	if !e.d.DirOk(*ex.Cwd) {
		return ExecutionSnapshot{}, &TaskError{Code: "config_changed", Message: configWorkspaceUnavailable(*ex.Cwd)}
	}
	snap := ExecutionSnapshot{GrantVersion: t.Grant.Version, Cli: ptr(spec.Cli), Cwd: ptr(*ex.Cwd)}
	if spec.Model != "" {
		snap.Model = ptr(spec.Model)
	}
	return snap, nil
}

func (e *cliExecutor) promptFor(ctx AttemptContext, reused bool) string {
	c := ctx.Attempt.Cause
	if reused {
		if c.Kind == "rework" {
			note := ""
			if c.Note != nil {
				note = *c.Note
			}
			return "用户退回了上次的结果，意见：" + note + "\n请按意见修改，完成后照原格式汇报。"
		}
		if c.Kind == "followup" || c.FollowUp != nil {
			if note := followUpNote(c); note != "" {
				return "用户看过上一次结果后发来新的追问与调整指令：\n" + note + "\n请基于工作目录中已有改动继续修改，不要从头重做，完成后照原格式汇报。"
			}
		}
		if c.Answer != nil {
			yes := "不同意"
			if c.Answer.Approve {
				yes = "同意"
			}
			extra := ""
			if c.Answer.Input != nil && *c.Answer.Input != "" {
				extra = "，并补充：" + *c.Answer.Input
			}
			return "用户对你上次停下来请求的回答：" + yes + extra + "。请继续，完成后照原格式汇报。"
		}
		// 第 3 次及以上重试（已切换为全新原生会话）：重新带上完整任务目标与汇报格式，同时说明工作目录已有前序部分改动
		if c.Kind == "retry" && ctx.Task.RetryCount >= 3 && e.d.RecoverTab != nil {
			return "【自动恢复重试】前序尝试在运行中途异常中断，工作目录里可能已有部分已完成的改动。请先检查当前工作目录与 git 状态，保留并承接已完成部分，继续完成剩余目标：\n\n" +
				e.promptFor(ctx, false)
		}
		return "上次执行被中断了（应用重启或出错）。先检查工作目录与 git 状态，确认哪些已经做过，不要重复对外动作；然后接着完成任务，照原格式汇报。"
	}
	extraCtx := ""
	if c.Kind == "followup" || c.FollowUp != nil {
		note := followUpNote(c)
		prevSummary := ""
		if c.FollowUp != nil {
			prevSummary = c.FollowUp.PreviousSummary
		}
		if prevSummary == "" && ctx.Previous != nil && ctx.Previous.Result != nil {
			prevSummary = ctx.Previous.Result.Summary
		}
		if prevSummary != "" {
			extraCtx += "\n\n【上一次执行结果摘要】\n" + shortN(prevSummary, 4000)
		}
		if note != "" {
			extraCtx += "\n\n【用户的追问与调整指令（请在已有工作基础上继续，不要从头重做）】\n" + note
		}
	} else if c.Kind != "rework" && c.Note != nil && *c.Note != "" {
		extraCtx += "\n\n【本次运行开始前用户补充的要求】\n" + *c.Note
	}
	if b := ctx.Task.Executor.Brief; ctx.Task.Executor.Kind == "cli" && b != nil {
		bc, oos := "", ""
		if b.Context != nil {
			bc = *b.Context
		}
		bc += extraCtx
		if b.OutOfScope != nil {
			oos = *b.OutOfScope
		}
		return e.d.BuildPrompt(ctx.Task.Goal, bc, b.DoneWhen, oos)
	}
	context := ctx.Task.Title
	if e.d.EventsFor != nil {
		if ev := EventsSection(e.d.EventsFor(ctx.Task.ID, c.EventKey)); ev != "" {
			context += "\n" + ev
		}
	}
	context += extraCtx
	return e.d.BuildPrompt(ctx.Task.Goal, context, "目标里写的结果达成；做不到时说明原因", "")
}

// Steer：向正在运行中的 CLI 任务标签插入一条用户指令（不中断当前轮次）
func (e *cliExecutor) Steer(taskID, text string) bool {
	body := strings.TrimSpace(text)
	if body == "" {
		return false
	}
	e.mu.Lock()
	r := e.runs[taskID]
	tabID := ""
	if r != nil && !r.stopped {
		tabID = r.tabID
	}
	e.mu.Unlock()
	if tabID == "" {
		return false
	}
	if st, ok := e.d.Harness.(interface{ SteerTab(id, text string) bool }); ok {
		return st.SteerTab(tabID, body)
	}
	return false
}

func runeSlice(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[len(r)-n:])
	}
	return s
}

func (e *cliExecutor) Start(ctx AttemptContext) {
	// 在启动 goroutine 前登记准备态：Stop 可能在 goroutine 跑起来之前就到
	p := &cliPrep{gen: ctx.Attempt.Gen}
	e.mu.Lock()
	e.preparing[ctx.Task.ID] = p
	e.mu.Unlock()
	go e.start(ctx, p)
}

func (e *cliExecutor) start(ctx AttemptContext, p *cliPrep) {
	defer e.endPrep(ctx.Task.ID, p)
	t, a, rep, prev := ctx.Task, ctx.Attempt, ctx.Report, ctx.Previous
	if t.Executor.Kind != "cli" || t.Executor.Cwd == nil || (t.Executor.Cli == nil && t.Executor.PresetID == nil) {
		return
	}
	ex := t.Executor
	spec, ok := ResolveTaskRunSpec(e.d.ResolvePreset, &ex)
	if !ok {
		// 档位已删除或解析不出：不退回保存时的旧 cli，失败并提示用户重新选档位
		rep.Failed(TaskError{Code: "config_changed", Message: presetUnavailable(strOr(ex.PresetID))})
		return
	}
	cliName, src, accID, model, effort := spec.Cli, spec.Source, spec.AccountID, spec.Model, spec.ReasoningEffort
	if cliName == "" {
		rep.Failed(TaskError{Code: "prepare_failed", Message: "missing cli"})
		return
	}
	if builtin.InteractiveOnly(cliName) {
		rep.Failed(TaskError{Code: "config_changed", Message: configCliUnavailable(cliName)})
		return
	}
	h := e.d.Harness
	tabID := ""
	if prev != nil && prev.Carrier != nil && prev.Carrier.TabID != nil {
		tabID = *prev.Carrier.TabID
	}
	k := a.Cause.Kind
	reused := tabID != "" && h.HasTab(tabID) && !h.TakenOver(tabID) && k != "manual" && k != "schedule" && k != "event"
	if reused && prev != nil {
		// 接着上一次的标签往下跑：上一次实际用的必须是这次要用的同一个 agent。
		// 档位在执行前被换成别的 agent 时，旧标签里是另一个 CLI 的会话，配置（账号 / 模型 / 来源）也不一定对得上：
		// 停下来提示用户，绝不把这次的配置发给旧标签；工作区改动原样保留，用户重试（换回档位或换新标签）再继续。
		// 快照里有的字段（指针非 nil，含显式空串）都必须与这次要用的配置一致；旧快照没有的字段视为未知、不比。
		// 思考深度也是档位配置的一部分：只改档位深度就续跑会让旧标签沿用旧值。
		sameConfig := sameSnapshotValue(prev.Snapshot.Cli, cliName) &&
			sameSnapshotValue(prev.Snapshot.Source, src) &&
			sameSnapshotValue(prev.Snapshot.AccountID, accID) &&
			sameSnapshotValue(prev.Snapshot.Model, model) &&
			sameSnapshotValue(prev.Snapshot.ReasoningEffort, effort)
		if !sameConfig {
			if (k == "followup" || k == "rework") && sameSnapshotValue(prev.Snapshot.Cli, cliName) {
				if syncer, ok := h.(interface {
					SyncTabConfig(id, source, accountID, model, effort string) error
				}); ok && syncer.SyncTabConfig(tabID, src, accID, model, effort) == nil {
					// 已把旧标签同步到新来源/账号/模型/思考深度，接着在原会话上跑
				} else {
					reused = false
				}
			} else {
				rep.Failed(TaskError{Code: "config_changed", Message: carrierConfigChanged()})
				return
			}
		}
	}
	var before []string
	var iso *CliIsolation
	var createdTab string
	if !reused {
		if !h.Bins()[cliName] {
			// 解析后的 agent 不可用：失败并提示，不悄悄换别的（与 Prepare 的检查一致）
			rep.Failed(TaskError{Code: "config_changed", Message: configCliUnavailable(cliName)})
			return
		}
		var got CliIsolation
		var relInPlace func()
		var err error
		if e.d.PrepareIsolationFor != nil {
			got, relInPlace, err = e.d.PrepareIsolationFor(t, *ex.Cwd, "task-"+a.ID, strOr(ex.BaseBranch))
		} else if e.d.PrepareIsolation != nil {
			got, err = e.d.PrepareIsolation(*ex.Cwd, "task-"+a.ID, strOr(ex.BaseBranch))
		} else {
			got = CliIsolation{Kind: "shared-cwd", Cwd: *ex.Cwd, SourceCwd: *ex.Cwd}
		}
		if relInPlace != nil {
			defer relInPlace()
		}
		if err != nil {
			if !e.prepCancelled(t.ID, p) {
				rep.Failed(TaskError{Code: "prepare_failed", Message: err.Error()})
			}
			return
		}
		// 准备期间被取消 / 撤销 / 换代：不建标签、不发提示词，拆掉没用上的 worktree
		if e.prepCancelled(t.ID, p) {
			e.cleanupPrep(h, "", &got)
			return
		}
		iso = &got
		if e.d.GitChanged != nil {
			before = e.d.GitChanged(got.Cwd)
		}
		// 权限档：Nomi 委派任务默认一律开启自动模式（由 DelegateMode 映射到 CLI 支持的 bypass/最高自动档），
		// 不受 Nomi 自身当前模式或系统沙箱限制影响；普通后台任务仍按授权等级与系统沙箱换算。
		mode := cliTaskMode(t, e.relaxed(t))
		if isDelegatedCliTask(t) {
			if e.d.DelegateMode != nil {
				mode = e.d.DelegateMode(cliName)
			} else {
				mode = "bypass"
			}
		}
		// 同一种任务接着用上一次的会话（worktree 里做的不复用）
		id := ""
		if got.Kind != "worktree" && e.d.ReuseTab != nil {
			id = e.d.ReuseTab(t, got.Cwd, mode, &spec)
		}
		if id == "" {
			key := ""
			if got.Kind != "worktree" && e.d.ReuseKey != nil {
				key = e.d.ReuseKey(t, got.Cwd, &spec)
			}
			var err error
			id, err = h.CreateTab(CliCreateTab{Backend: cliName, Source: src, AccountID: accID, Cwd: got.Cwd, Project: strOr(ex.Project), Title: runeSlice(t.Title, 60),
				PermissionMode: mode, Goal: runeSlice(t.Goal, 200), TaskID: t.ID, ModelOverride: model, ReasoningEffort: effort,
				GithubAccess: GithubAccess(t), SandboxGrants: SandboxGrants(t), CallID: strOr(t.Executor.CallID), ReuseKey: key})
			if err != nil {
				e.cleanupPrep(h, "", &got)
				rep.Failed(TaskError{Code: "prepare_failed", Message: err.Error()})
				return
			}
			createdTab = id
			if e.prepCancelled(t.ID, p) {
				e.cleanupPrep(h, createdTab, &got)
				return
			}
		}
		tabID = id
		c := Carrier{TabID: ptr(id), Cwd: ptr(got.Cwd), SourceCwd: ptr(got.SourceCwd), BeforeFiles: before,
			Worktree: nonEmptyPtr(got.WorktreePath), GitRoot: nonEmptyPtr(got.GitRoot)}
		rep.Carrier(c)
	} else {
		if prev != nil && prev.Carrier != nil && prev.Carrier.BeforeFiles != nil {
			before = prev.Carrier.BeforeFiles
		} else if e.d.GitChanged != nil {
			before = e.d.GitChanged(prevCwd(*ex.Cwd, prev))
		}
		if k == "retry" && e.d.RecoverTab != nil {
			// 重试前先拆掉可能半残的常驻 CLI 进程；前 2 次带原 cliSessionId 续接，第 3 次起清掉可能已损坏的会话开新会话续跑
			e.d.RecoverTab(tabID, t.RetryCount >= 3)
		}
		rep.Carrier(*prev.Carrier)
	}
	// 直接在仓库里改（不是 worktree）：登记，和同仓库并行的任务按文件、按优先级裁决
	claimed := false
	if cr := ctxCarrier(iso, prev, reused); cr.gitRoot != "" && cr.worktree == "" && e.d.Claim != nil && e.d.Unclaim != nil {
		e.d.Claim(tabID, cr.gitRoot, cr.cwd, strOr(t.Priority), runeSlice(t.Title, 40))
		claimed = true
	}
	unclaim := func(changed []string) ([]string, []string) {
		if !claimed {
			return changed, nil
		}
		claimed = false
		return e.d.Unclaim(tabID, changed)
	}
	defer unclaim(nil)
	tainted := a.Cause.FromExternalEvent()
	run := &cliRun{gen: a.Gen, tabID: tabID, ctx: ctx, pending: map[string]bool{}}
	e.mu.Lock()
	if p.cancelled || e.preparing[t.ID] != p {
		e.mu.Unlock()
		e.cleanupPrep(h, createdTab, iso)
		return
	}
	delete(e.preparing, t.ID)
	e.runs[t.ID] = run
	e.mu.Unlock()
	usageReported := false
	off := h.OnEvent(func(ev CliTabEvent) {
		if ev.TabID != tabID {
			return
		}
		if ev.Usage != nil {
			usageReported = true
			rep.Usage(*ev.Usage)
			return
		}
		rep.Heartbeat()
		if ev.Type == "permission-resolved" {
			e.mu.Lock()
			pending := run.pending[ev.ID]
			delete(run.pending, ev.ID)
			e.mu.Unlock()
			if pending && ev.Reason != "cancelled" {
				rep.PermissionResolved(ev.ID, ev.Reason == "allowed")
			}
			return
		}
		if ev.Type != "permission" || ev.ID == "" {
			return
		}
		switch e.decidePermission(t, ev.Kind, ev.Summary, tainted) {
		case "allow":
			h.ReplyPermission(tabID, ev.ID, true)
		case "deny":
			h.ReplyPermission(tabID, ev.ID, false)
		default:
			e.mu.Lock()
			run.pending[ev.ID] = true
			e.mu.Unlock()
			rep.NeedsUser(EventWait{Kind: "approval", RequestID: ptr(ev.ID), Detail: ptr(runeSlice(ev.Summary, 800))})
		}
	})
	e.mu.Lock()
	stoppedEarly := run.stopped
	e.mu.Unlock()
	if stoppedEarly {
		off()
		e.mu.Lock()
		if e.runs[t.ID] == run {
			delete(e.runs, t.ID)
		}
		e.mu.Unlock()
		return
	}
	// 记下这次实际用的 agent / 模型：下一次续跑时快照与当前档位对不上就停下来，不把新配置发给旧标签
	if rp, ok := rep.(interface{ setSnapshot(ExecutionSnapshot) }); ok {
		rp.setSnapshot(ExecutionSnapshot{Cli: ptr(cliName), Source: ptr(src), AccountID: ptr(accID), Model: ptr(model), ReasoningEffort: ptr(effort)})
	}
	r, err := h.SendTab(tabID, e.promptFor(ctx, reused))
	off()
	e.mu.Lock()
	if e.runs[t.ID] == run {
		delete(e.runs, t.ID)
	}
	stopped := run.stopped
	e.mu.Unlock()
	if err != nil {
		if h.IsStopped(err) {
			// 用户在标签里接手：交给用户；我们自己停的（取消 / 撤销 / 超时）不再回报
			if !stopped {
				if h.TakenOver(tabID) {
					rep.TakenOver()
				} else {
					// A user stopped or closed the CLI tab directly. No approval remains to resume.
					rep.Failed(TaskError{Code: "executor_failed", Message: err.Error()})
				}
			}
			return
		}
		rep.Failed(ClassifyError(err.Error()))
		return
	}
	u := UsageDelta{InputTokens: r.InputTokens, OutputTokens: r.OutputTokens}
	if r.CostUsd != nil {
		u.CostUsd = r.CostUsd
	} else {
		u.CostKnown = ptr(false)
	}
	if !usageReported {
		rep.Usage(u)
	}
	parsed := e.d.ParseReport(r.Text)
	workCwd := prevCwd(*ex.Cwd, prev)
	if iso != nil {
		workCwd = iso.Cwd
	}
	after := e.d.GitChanged(workCwd)
	var edited []string
	if e.d.EditsSince != nil {
		editFrom := a.StartedAt
		if reused && prev != nil && prev.StartedAt > 0 && prev.StartedAt < editFrom {
			editFrom = prev.StartedAt
		}
		edited = e.d.EditsSince(tabID, workCwd, editFrom, 0)
	}
	changed := []string{}
	if after != nil {
		seen := map[string]bool{}
		for _, f := range before {
			seen[f] = true
		}
		inReport := map[string]bool{}
		if parsed != nil {
			for _, f := range parsed.ChangedFiles {
				inReport[f] = true
			}
		}
		inEdited := map[string]bool{}
		for _, f := range edited {
			inEdited[f] = true
		}
		for _, f := range after {
			if !seen[f] || inReport[f] || inEdited[f] {
				changed = append(changed, f)
			}
		}
	} else {
		inChanged := map[string]bool{}
		var reportFiles []string
		if parsed != nil {
			reportFiles = parsed.ChangedFiles
		}
		for _, list := range [][]string{reportFiles, edited} {
			for _, f := range list {
				if f != "" && !inChanged[f] {
					inChanged[f] = true
					changed = append(changed, f)
				}
			}
		}
	}
	changed, yielded := unclaim(changed)
	parts := []string{}
	if parsed != nil {
		parts = append(parts, parsed.Done)
		if parsed.Unfinished != "" {
			parts = append(parts, "没做完的："+parsed.Unfinished)
		}
		if parsed.NeedsUser != "" {
			parts = append(parts, "需要你决定的："+parsed.NeedsUser)
		}
	} else if s := lastRunes(strings.TrimSpace(r.Text), 2000); s != "" {
		parts = append(parts, s)
	}
	if len(yielded) > 0 {
		parts = append(parts, "和并行的任务改到同一个文件，按优先级让给了对方："+strings.Join(yielded, "、"))
	}
	summary := strings.Join(parts, "\n")
	if summary == "" {
		summary = "(no report)"
	}
	arts := make([]Artifact, 0, len(changed))
	for _, f := range changed {
		arts = append(arts, Artifact{Kind: "file", Ref: f})
	}
	rep.Completed(AttemptResult{Summary: summary, Artifacts: arts})
}

func (e *cliExecutor) Resume(taskID string, gen int, answer Answer) {
	e.mu.Lock()
	run := e.runs[taskID]
	if run == nil || run.stopped || run.gen != gen || answer.RequestID == nil || !run.pending[*answer.RequestID] {
		e.mu.Unlock()
		return
	}
	delete(run.pending, *answer.RequestID)
	e.mu.Unlock()
	if !e.d.Harness.ReplyPermission(run.tabID, *answer.RequestID, answer.Approve) {
		run.ctx.Report.Failed(TaskError{Code: "executor_crashed", Message: "permission_expired"})
	}
}

// Release：失败放弃后 worktree 不会再被用到（失败的执行没有可回填的结果）：拆掉，免得越积越多；
// 用户已接管的标签，worktree 归用户（#118）
func (e *cliExecutor) Release(_ Task, a Attempt) {
	if e.d.ReleaseIsolation == nil {
		return
	}
	if iso, ok := e.claimCarrierIso(a.Carrier); ok {
		go e.d.ReleaseIsolation(iso)
	}
}

func (e *cliExecutor) cleanupPrep(h CliHarness, tabID string, iso *CliIsolation) {
	if tabID != "" {
		if closer, ok := h.(interface{ CloseTab(string) error }); ok {
			_ = closer.CloseTab(tabID)
		} else {
			h.CancelTab(tabID)
		}
	}
	if iso != nil && iso.Kind == "worktree" && e.d.ReleaseIsolation != nil && (iso.WorktreePath == "" || e.claimRelease(iso.WorktreePath)) {
		e.d.ReleaseIsolation(*iso)
	}
}

func (e *cliExecutor) claimCarrierIso(c *Carrier) (CliIsolation, bool) {
	if c == nil || c.Worktree == nil || *c.Worktree == "" || c.GitRoot == nil || *c.GitRoot == "" {
		return CliIsolation{}, false
	}
	if c.TabID != nil && *c.TabID != "" && e.d.Harness.TakenOver(*c.TabID) {
		return CliIsolation{}, false
	}
	if !e.claimRelease(*c.Worktree) {
		return CliIsolation{}, false
	}
	iso := CliIsolation{Kind: "worktree", Cwd: *c.Worktree, SourceCwd: *c.Worktree, GitRoot: *c.GitRoot, WorktreePath: *c.Worktree}
	if c.Cwd != nil && *c.Cwd != "" {
		iso.Cwd = *c.Cwd
	}
	if c.SourceCwd != nil && *c.SourceCwd != "" {
		iso.SourceCwd = *c.SourceCwd
	}
	return iso, true
}

func followUpNote(c AttemptCause) string {
	if c.FollowUp != nil && c.FollowUp.Text != "" {
		return c.FollowUp.Text
	}
	return strOr(c.Note)
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func prevCwd(fallback string, prev *Attempt) string {
	if prev != nil && prev.Carrier != nil && prev.Carrier.Cwd != nil {
		return *prev.Carrier.Cwd
	}
	return fallback
}

// Retire：任务结束了（验收通过、取消、过期、失败放弃、删除），执行用过的 worktree 不会再用：
// 验收通过的先落地（改动少拷回当前工作区，多则提交到新分支），其余直接拆；用户接手的标签，worktree 归用户
func (e *cliExecutor) Retire(t Task, attempts []Attempt, accepted bool) {
	if e.d.ReleaseIsolation == nil {
		return
	}
	seen, first := map[string]bool{}, true
	for i := len(attempts) - 1; i >= 0; i-- {
		a := attempts[i]
		c := a.Carrier
		if c == nil || c.Worktree == nil || seen[*c.Worktree] {
			continue
		}
		seen[*c.Worktree] = true
		iso, ok := e.claimCarrierIso(c)
		if !ok {
			continue
		}
		iso.BaseBranch, iso.ProjectID = strOr(t.Executor.BaseBranch), strOr(t.Executor.Project)
		// 只有最近一次有结果的执行要落地（更早的已被退回重做，改动就在同一个 worktree 里）
		shouldLand := accepted && first && a.Result != nil && e.d.Land != nil
		first = false
		if !shouldLand {
			e.d.ReleaseIsolation(iso)
			continue
		}
		var files []string
		for _, art := range a.Result.Artifacts {
			if art.Kind == "file" {
				files = append(files, art.Ref)
			}
		}
		e.d.Land(iso, files, t.Title)
	}
}

func (e *cliExecutor) Stop(taskID string, gen int, reason string) {
	e.mu.Lock()
	if p := e.preparing[taskID]; p != nil && p.gen == gen {
		p.cancelled = true
	}
	run := e.runs[taskID]
	if run == nil || run.gen != gen {
		e.mu.Unlock()
		return
	}
	run.stopped = true
	e.mu.Unlock()
	e.d.Harness.CancelTab(run.tabID)
}

// 配置变了、要用户处理时的说明（任务停到「等你处理」）
// sameSnapshotValue：快照字段是已知值（指针非 nil）时必须等于当前值；nil = 旧快照没记，未知，不比较
func sameSnapshotValue(known *string, current string) bool {
	return known == nil || *known == current
}

// carrierConfigChanged：续跑时上一次用的 agent / 来源 / 账号 / 模型与这次档位解析出的不一致。
// 不说「已切换成 X」：首次执行若在 Prepare 后、标签建好前中断，快照也会是旧配置而标签可能已是新的
func carrierConfigChanged() string { return i18n.T("electron.common.task-config-carrier-cli-changed") }

func presetUnavailable(presetID string) string {
	return i18n.T("electron.common.task-config-preset-unavailable", presetID)
}

func configCliUnavailable(cli string) string {
	return i18n.T("electron.common.task-config-cli-unavailable", cli)
}

func configWorkspaceUnavailable(cwd string) string {
	return i18n.T("electron.common.task-config-workspace-unavailable", cwd)
}

func configNoModel() string { return i18n.T("electron.common.task-config-no-model") }

// strOr：可选字符串取值，nil 为空串
func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

type carrierInfo struct{ gitRoot, cwd, worktree string }

// ctxCarrier：这次执行的载体（新开的取 iso，复用上一次的取它的载体）
func ctxCarrier(iso *CliIsolation, prev *Attempt, reused bool) carrierInfo {
	if iso != nil {
		return carrierInfo{gitRoot: iso.GitRoot, cwd: iso.Cwd, worktree: iso.WorktreePath}
	}
	if reused && prev != nil && prev.Carrier != nil {
		c := prev.Carrier
		return carrierInfo{gitRoot: strOr(c.GitRoot), cwd: strOr(c.Cwd), worktree: strOr(c.Worktree)}
	}
	return carrierInfo{}
}

// TaskRunSpec：一次执行实际用的 agent 与来源 / 账号 / 模型 / 思考深度（档位模式按当前档位解析）
type TaskRunSpec struct {
	Cli             string
	Source          string
	AccountID       string
	Model           string
	ReasoningEffort string
}

// ResolveTaskRunSpec：Prepare / Start / 复用标识共用的一套解析，决定这次任务到底用哪个 agent。
// 档位模式（presetId）以当前档位为基础，但任务里显式指定的模型 / 思考深度在同一 CLI 下覆盖预设字段；
// 返回 false = 指定了档位但已删除或解析不出，调用方必须失败，不能退回旧 cli。
func ResolveTaskRunSpec(resolve func(string) *CliPresetSpec, ex *ExecutorSpec) (TaskRunSpec, bool) {
	if ex == nil {
		return TaskRunSpec{}, true
	}
	if pid := strOr(ex.PresetID); pid != "" {
		if resolve == nil {
			return TaskRunSpec{}, false
		}
		ps := resolve(pid)
		if ps == nil {
			return TaskRunSpec{}, false
		}
		spec := TaskRunSpec{
			Cli:             ps.Cli,
			Source:          ps.Source,
			AccountID:       ps.AccountID,
			Model:           ps.Model,
			ReasoningEffort: ps.ReasoningEffort,
		}
		// 统一同步与后台优先规则：显式值仅覆盖存在的字段，未指定时使用预设；
		// 预设被编辑切换成另一 CLI 时不沿用旧 CLI 的模型。
		if exCli := strOr(ex.Cli); exCli == "" || exCli == ps.Cli {
			if m := strOr(ex.Model); m != "" {
				spec.Model = m
			}
			if e := strOr(ex.ReasoningEffort); e != "" {
				spec.ReasoningEffort = e
			}
		}
		return spec, true
	}
	return TaskRunSpec{Cli: strOr(ex.Cli), Source: strOr(ex.Source), AccountID: strOr(ex.AccountID), Model: strOr(ex.Model), ReasoningEffort: strOr(ex.ReasoningEffort)}, true
}

// ResolvePresetCli：按 presetId 解析对应 CLI 名称（tasks.Update 脱离档位时回填 cli 用）
func (e *cliExecutor) ResolvePresetCli(presetID string) string {
	if presetID == "" || e.d.ResolvePreset == nil {
		return ""
	}
	if ps := e.d.ResolvePreset(presetID); ps != nil {
		return ps.Cli
	}
	return ""
}
