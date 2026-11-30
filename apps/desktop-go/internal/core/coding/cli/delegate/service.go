package delegate

// DelegateService：Nomi 把 agent 当子代理调用（delegate_to_cli / delegate_status / delegate_followup / delegate_stop）。
// 2.1.0（docs/features/scheduling-calendar.md）：有持续任务时后台委派就是持续任务（executor: cli）——排队代替拒绝、
// 瞬时错误重试一次、重启后在同一 worktree 续跑、做完进验收（不自动回填）；`delegate_stop` 停止；
// 同步委派（background:false）照旧，名额满了排队等，不再拒绝。
// 派给 Nomi（docs/features/scheduling-calendar.md）：工具 `delegate_to_nomi` 建一个执行者为后台 Nomi 的任务（对话的工具集），
// 结果同样经 `delegate.completed` 回到来源对话；后台 Nomi 里再委派 agent 一律同步等结果。

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/sandbox"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// cliName：委派结果里的执行者名：agents，或派给 Nomi 的后台 Nomi
var cliName = func() map[string]string {
	m := map[string]string{"nomi": "后台的 Nomi"}
	for _, id := range builtin.Ordered {
		m[id] = builtin.DisplayName(id)
	}
	return m
}()

// PinTTL：/agent 钉住的有效期
const PinTTL = 10 * 60_000

// MaxPersistedTasks：tasks.json 最多保留的任务数
const MaxPersistedTasks = 200

// Harness：DelegateService 用到的 HarnessOrchestrator 子集（tab / state 为 *util.Obj）。
// SendTab 被停止时返回 *harness.StoppedError。
type Harness interface {
	State() *util.Obj
	ListTabs() *util.Obj
	RecentCwds() []string
	AutoApproveEnabled() bool
	CreateTab(opts harness.CreateTabOpts) (*util.Obj, error)
	SendTab(id, prompt string) (*util.Obj, error)
	CancelTab(id string)
	CloseTab(id string) error
	// RebindDelegation：把空闲的委派标签交给新的一次委派（接着用它的会话）：更新 callId / taskId / goal
	RebindDelegation(tabID string, opts harness.RebindDelegationOpts) error
}

// RecoverableHarness：编排器可选实现的出错标签恢复接口（拆半残常驻进程，连续崩溃时切换干净会话）
type RecoverableHarness interface {
	RecoverTab(id string, dropSession bool)
}

// DefaultCliMaxRetries：agent 委派遇瞬时 / 执行中断错误时默认自动重试次数（至少尝试 5 次重试）
const DefaultCliMaxRetries = 5

// Desktop：DesktopService 的 broker / audit / receiversFor 子集（PermissionBroker 是同步的）
type Desktop interface {
	WorkspaceOf(projectID any) desktop.Workspace
	Guard(p any, need string, allowMissing bool) desktop.GuardResult
	GuardIn(ws desktop.Workspace, p any, need string, allowMissing bool) desktop.GuardResult
	Authorize(i desktop.AuthorizeInput) desktop.Decision
	AuthorizeIn(i desktop.AuthorizeInput) desktop.Decision
	PermissionMode() string
	MarkRead(signal context.Context)
	CheckSend(p *desktop.Provider, signal context.Context, what string) string
	ReceiversFor(p *tools.ToolCallProvider, roles []string) []*desktop.Provider
	AuditAppend(e desktop.AuditEntry, rawArgs any)
}

// Gateway：Pick<HarnessGateway, 'defaults' | 'models'>
type Gateway interface {
	Defaults(cli string) *util.Obj
	Models() []*util.Obj
}

// Deps：DelegateDeps；Now / Random 缺省 = Date.now / Math.random
type Deps struct {
	Root    string
	Harness Harness
	Desktop Desktop
	Gateway Gateway // 可空
	Events  deps.Events
	Now     func() float64
	Random  func() float64
	// Tasks：持续任务；有它时后台委派建成任务（排队、重试、重启续跑、验收）
	Tasks TaskPort
	// Claims：同一仓库里直接改的并行任务按文件、按优先级裁决（可空）
	Claims *Claims
	// Edits：每个标签改文件的工具事件记录；可空（缺省用包级 Edits）
	Edits *EditLog
	// MaxRetries / RetryBackoff：同步委派遇瞬时或 CLI 执行中断错误时的自动重试次数（缺省 DefaultCliMaxRetries = 5）与退避时长
	MaxRetries   *int
	RetryBackoff func(retry int) time.Duration
	// MemoryCritical：系统内存紧张（或「全速」调度策略下 CPU 太忙）、看板在扣着新的 agent（Agent 看板）。后台委派照常建任务（排队，缓解后开始）；
	// 同步委派：后台 Nomi 里的等缓解，前台对话里的返回 memory_pressure（可空）
	MemoryCritical func() bool
	// HasOfficialAccount / DefaultOfficialAccountID / HasLocalLogin / OfficialModels / ThirdPartyMain：供给预设与路由派生/状态视图使用（可空）
	HasOfficialAccount       func(kind string) bool
	DefaultOfficialAccountID func(kind string) string
	HasLocalLogin            func(kind string) bool
	OfficialModels           func(kind, source string) []string
	ThirdPartyMain           func(kind string) string
	// SandboxStatus：返回当前 agent 系统沙箱状态（"on" | "off" | "unsupported"，可空）
	SandboxStatus func() string
	// ExternalBusy：检查同一 realGitRoot 下是否另有正在改写的外部会话/任务（需排除调用方自身）
	ExternalBusy func(realGitRoot, callerConvID, parentTaskID string) bool
	// InPlaceTracker：同仓原地写入租约表；nil 时使用 SharedInPlaceTracker
	InPlaceTracker *InPlaceTracker
}

func (s *Service) sandboxStatus() string {
	if s != nil && s.d.SandboxStatus != nil {
		if got := trim(s.d.SandboxStatus()); got != "" {
			return got
		}
	}
	if sandbox.Supported() {
		return "on"
	}
	return "unsupported"
}

func (s *Service) delegateConfirmMeta(cli, mode string) *desktop.DelegateConfirmMeta {
	return &desktop.DelegateConfirmMeta{
		Cli:            cli,
		PermissionMode: mode,
		SandboxStatus:  s.sandboxStatus(),
		WorkspaceGuard: true,
		EnvScrub:       true,
	}
}

func (s *Service) maxRetries() int {
	if s != nil && s.d.MaxRetries != nil {
		return *s.d.MaxRetries
	}
	return DefaultCliMaxRetries
}

func (s *Service) retryBackoff(retry int) time.Duration {
	if s != nil && s.d.RetryBackoff != nil {
		return s.d.RetryBackoff(retry)
	}
	ms := 2000
	for i := 1; i < retry && ms < 30_000; i++ {
		ms *= 2
	}
	if ms > 30_000 {
		ms = 30_000
	}
	return time.Duration(ms) * time.Millisecond
}

func (s *Service) edits() *EditLog {
	if s != nil && s.d.Edits != nil {
		return s.d.Edits
	}
	return Edits
}

// TaskPort：委派用到的持续任务能力（tasks.Service 的子集）
type TaskPort interface {
	CreateDelegated(i tasks.DelegatedInput) (tasks.Task, error)
	Get(id string) *tasks.Record
	// Command：cancel | reject{feedback}
	Command(id string, c tasks.Command) tasks.CmdResult
	Announced(id, attemptID string) bool
	MarkAnnounced(id, attemptID string)
	// OnChange：任务有变化（tasks.changed）。回调可能在任务运行时持锁时触发，委派这边转到别的 goroutine 再处理
	OnChange(fn func(id string)) func()
}

// DelegateErrorCodes：委派的错误码（工具返回的 error.code 与结果里的 errorCode；docs/features/scheduling-calendar.md）。
// 任务执行的错误码（upstream_transient、network、config_changed……）原样透传。
var DelegateErrorCodes = []string{
	"delegate_disabled", "delegation_depth", "cli_unavailable", "cwd_outside_workspace", "cwd_required",
	"cwd_not_granted", "isolation_failed", "mode_blocked", "user_denied", "timeout_denied", "invalid_model",
	"model_not_in_catalog", "unknown_task", "busy", "concurrency_limit", "taken_over", "not_followable",
	"cancelled", "executor_failed", "delegate_interrupted_by_restart", "internal_error",
}

// taskSettled：任务里「做完 / 结束」的状态：委派结果回报给来源对话
var taskSettled = []string{tasks.StatusAwaitingAccept, tasks.StatusDone, tasks.StatusFailed, tasks.StatusCancelled, tasks.StatusExpired}

type bgTask struct {
	o              *util.Obj // 持久化形状（键序固定）
	iso            *IsolationHandle
	projectID      string
	releaseInPlace func()
	ctx            *execCtx
	// lent：后台 Nomi 同步等它的结果，它在父任务的运行名额里跑（borrowSlot），不另算一个
	lent bool
	// stop：同步委派这一次运行自己的取消（从父这一轮的信号派生）；delegate_stop 用它停掉这一次，
	// 不动父这一轮。受 Service.mu 保护；nomi 取消（父信号）不走这里，标的是 cancelledByNomi
	stop context.CancelCauseFunc
}

type execCtx struct {
	sig context.Context
	ec  tools.ExecContext
}

func (t *bgTask) id() string       { return util.Str(t.o.Get("taskId")) }
func (t *bgTask) status() string   { return util.Str(t.o.Get("status")) }
func (t *bgTask) cli() string      { return util.Str(t.o.Get("cli")) }
func (t *bgTask) started() float64 { f, _ := t.o.Get("startedAt").(float64); return f }

// Service：DelegateService
type Service struct {
	d         Deps
	mu        sync.Mutex
	settings  *util.Obj
	pins      map[string]pin
	order     []string
	tasks     map[string]*bgTask
	followUps map[string]*util.Obj
	reserved  int
	// running：正在跑的同步委派 + 已占的名额（running + reserved），给持续任务那边合计上限用（不用拿 mu）
	running atomic.Int32
	// sharedLoad：同一个上限里别处在跑的（持续任务）；onFreed：名额空出来时通知别处再排一次队
	sharedLoad atomic.Pointer[func() int]
	onFreed    atomic.Pointer[func()]
	// waiters：排队等名额的同步委派 / 追问（先来先得）；放行时名额已经替它占好
	waiters []chan struct{}
	// lending：后台 Nomi 正借出自己名额的（同一个父任务同一时间只借给一个子委派；关闭 = 还回来了）
	lending map[*desktop.BackgroundRun]chan struct{}
	persist sync.Mutex
	wg      sync.WaitGroup
	// announceMu：任务结束的回报串行做（同一次结果只报一次）
	announceMu sync.Mutex
}

type pin struct {
	cli   string
	until float64
}

// DelegateError：带 code 的错误
type DelegateError struct{ Code, Msg string }

func (e *DelegateError) Error() string { return e.Msg }

func derr(code, msg string) error { return &DelegateError{code, msg} }

func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	if d.Random == nil {
		d.Random = rand.Float64
	}
	s := &Service{d: d, pins: map[string]pin{}, tasks: map[string]*bgTask{}, followUps: map[string]*util.Obj{}}
	s.settings = s.load()
	s.loadTasks()
	// 后台委派任务结束：把结果回报给来源对话（只报一次，记在任务日志里）。
	// 任务运行时可能持锁回调：转到新 goroutine，别在回调里回到运行时
	if d.Tasks != nil {
		d.Tasks.OnChange(func(id string) { go s.announceTask(id) })
	}
	return s
}

// WaitIdle：等后台 runChild 收尾（测试 / 退出用）
func (s *Service) WaitIdle() { s.wg.Wait() }

func (s *Service) file() string      { return filepath.Join(s.d.Root, "settings.json") }
func (s *Service) tasksFile() string { return filepath.Join(s.d.Root, "tasks.json") }

func (s *Service) load() *util.Obj {
	b, err := os.ReadFile(s.file())
	if err == nil {
		if v, err := util.Parse(b); err == nil {
			return SanitizeDelegateSettings(v)
		}
	}
	d := DefaultDelegateSettings()
	d.Set("defaults", util.NewObj())
	return d
}

func (s *Service) hasOfficialFor(kind string) bool {
	if s.d.HasOfficialAccount != nil {
		return s.d.HasOfficialAccount(kind)
	}
	if s.d.Gateway != nil {
		if def := s.d.Gateway.Defaults(kind); def != nil && util.Str(def.Get("source")) == "official" && util.Str(def.Get("accountId")) != "" {
			return true
		}
	}
	return false
}

func (s *Service) hasLocalLoginFor(kind string) bool {
	if s.d.HasLocalLogin != nil {
		return s.d.HasLocalLogin(kind)
	}
	return false
}

func (s *Service) thirdPartyMainFor(kind string) string {
	if s.d.ThirdPartyMain != nil {
		return s.d.ThirdPartyMain(kind)
	}
	if s.d.Gateway != nil {
		if def := s.d.Gateway.Defaults(kind); def != nil && util.Str(def.Get("source")) == "thirdParty" {
			return util.Str(def.Get("model"))
		}
	}
	return ""
}

func (s *Service) defaultOfficialIDFor(kind string) string {
	if s.d.DefaultOfficialAccountID != nil {
		return trim(s.d.DefaultOfficialAccountID(kind))
	}
	if s.d.Gateway != nil {
		if def := s.d.Gateway.Defaults(kind); def != nil && util.Str(def.Get("source")) == "official" {
			return trim(util.Str(def.Get("accountId")))
		}
	}
	return ""
}

func (s *Service) officialModelsFor(kind, source string) []string {
	if s.d.OfficialModels != nil {
		return s.d.OfficialModels(kind, source)
	}
	return nil
}

func (s *Service) gatewayModelRefs() []string {
	if s.d.Gateway == nil {
		return nil
	}
	models := s.d.Gateway.Models()
	out := make([]string, 0, len(models))
	seen := map[string]bool{}
	for _, m := range models {
		if m == nil {
			continue
		}
		ref := trim(util.Str(m.Get("ref")))
		if ref == "" {
			ref = trim(util.Str(m.Get("id")))
		}
		if ref != "" && !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	return out
}

func (s *Service) effectiveRouting(settings *util.Obj) (bool, []any, *util.Obj) {
	return DeriveEffectiveRoutingWithEnv(settings, RoutingEnv{
		Installed:         s.Installed(),
		HasOfficial:       s.hasOfficialFor,
		DefaultOfficialID: s.defaultOfficialIDFor,
		HasLocal:          s.hasLocalLoginFor,
		OfficialModels:    s.officialModelsFor,
		ThirdPartyMain:    s.thirdPartyMainFor,
		GatewayModels:     s.gatewayModelRefs(),
	})
}

// ResolvePresetForTask：按当前有效配置解析 presetId，供定时任务执行器在触发时使用。
func (s *Service) ResolvePresetForTask(presetID string) *tasks.CliPresetSpec {
	s.mu.Lock()
	settings := s.settings.Clone()
	s.mu.Unlock()
	_, presets, _ := s.effectiveRouting(settings)
	p := FindPreset(presets, presetID)
	if p == nil {
		return nil
	}
	return &tasks.CliPresetSpec{
		Cli:             util.Str(p.Get("cli")),
		Source:          util.Str(p.Get("source")),
		AccountID:       util.Str(p.Get("accountId")),
		Model:           util.Str(p.Get("model")),
		ReasoningEffort: util.Str(p.Get("reasoningEffort")),
	}
}

// Settings：{ ...settings, installed, pinned: null, availableProfiles, autoComplexity, presets, routes, localAvailable }
func (s *Service) Settings() *util.Obj {
	s.mu.Lock()
	c := s.settings.Clone()
	s.mu.Unlock()
	inst := s.Installed()
	ia := make([]any, len(inst))
	for i, x := range inst {
		ia[i] = x
	}
	c.Set("installed", ia)
	c.Set("pinned", nil)
	ps := MergeAgentProfiles(c.Get("profiles"))
	pa := make([]any, len(ps))
	for i, p := range ps {
		pa[i] = p
	}
	c.Set("availableProfiles", pa)
	autoComplexity, presets, routes := s.effectiveRouting(c)
	c.Set("autoComplexity", autoComplexity)
	c.Set("presets", presets)
	c.Set("routes", routes)
	localAvail := util.NewObj()
	for _, id := range DelegateClis {
		if builtin.WithAccounts(id) || builtin.LocalOnly(id) {
			localAvail.Set(id, s.hasLocalLoginFor(id))
		}
	}
	c.Set("localAvailable", localAvail)
	return c
}

// SetSettings：与缓存合并后 sanitize 并落盘
func (s *Service) SetSettings(raw any) (*util.Obj, error) {
	s.mu.Lock()
	merged := raw
	if o, ok := raw.(*util.Obj); ok && o != nil {
		merged = s.settings.Clone().Assign(o)
	} else if _, ok := raw.([]any); ok {
		m := s.settings.Clone()
		for i, v := range raw.([]any) {
			m.Set(strconv.Itoa(i), v)
		}
		merged = m
	}
	next := SanitizeDelegateSettings(merged)
	s.settings = next
	s.mu.Unlock()
	if err := os.MkdirAll(s.d.Root, 0o777); err != nil {
		return nil, err
	}
	if err := utils.WritePrivateFileAtomic(s.file(), []byte(util.StringifyIndent(next, "  "))); err != nil {
		return nil, err
	}
	return next, nil
}

// Installed：已安装、可以委派的 agent
func (s *Service) Installed() []string {
	bins, _ := s.d.Harness.State().Get("bins").(*util.Obj)
	out := []string{}
	for _, c := range DelegateClis {
		if bins != nil && util.Truthy(bins.Get(c)) {
			out = append(out, c)
		}
	}
	return out
}

func jsStringOf(v any) string {
	if v == nil {
		return ""
	}
	return jsString(v)
}

// CliAvailable：现在能不能委派 agent（设置里允许委派，且本机至少装了一个）
func (s *Service) CliAvailable() bool {
	s.mu.Lock()
	enabled := s.settings.Get("enabled") != false
	s.mu.Unlock()
	return enabled && len(s.Installed()) > 0
}

// Pin：/agent 名字 或 preset:<id> 钉住本轮；nil / "" / "off" 取消
func (s *Service) Pin(name any, turnID any) (string, error) {
	key := trim(jsStringOf(turnID))
	if key == "" {
		return "", errors.New("turnId required")
	}
	if name == nil || name == "" || name == "off" || name == util.Undefined {
		s.mu.Lock()
		delete(s.pins, key)
		s.mu.Unlock()
		return "", nil
	}
	sName := trim(jsStringOf(name))
	if strings.HasPrefix(sName, "preset:") {
		pid := trim(strings.TrimPrefix(sName, "preset:"))
		s.mu.Lock()
		settings := s.settings.Clone()
		s.mu.Unlock()
		_, presets, _ := s.effectiveRouting(settings)
		p := FindPreset(presets, pid)
		if p == nil {
			return "", errors.New("unknown preset: " + pid)
		}
		pCli := util.Str(p.Get("cli"))
		if !contains(s.Installed(), pCli) {
			return "", errors.New("not installed: " + pCli)
		}
		pinVal := "preset:" + pid
		s.mu.Lock()
		s.pins[key] = pin{pinVal, s.d.Now() + PinTTL}
		s.mu.Unlock()
		return pinVal, nil
	}
	cli := ResolveDelegateCli(name)
	if cli == "" {
		raw := strings.ToLower(trim(jsString(name)))
		if builtin.InteractiveOnly(raw) {
			return "", errors.New(builtin.DisplayName(raw) + " is interactive-only and cannot be used for delegation")
		}
		return "", errors.New("unknown cli: " + jsString(name))
	}
	if !contains(s.Installed(), cli) {
		return "", errors.New("not installed: " + cli)
	}
	s.mu.Lock()
	s.pins[key] = pin{cli, s.d.Now() + PinTTL}
	s.mu.Unlock()
	return cli, nil
}

// ClearPin：本轮结束且未委派时清除
func (s *Service) ClearPin(turnID any) {
	if key := trim(jsStringOf(turnID)); key != "" {
		s.mu.Lock()
		delete(s.pins, key)
		s.mu.Unlock()
	}
}

// PeekPin：偷看本轮钉住；过期删掉
func (s *Service) PeekPin(turnID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peekLocked(turnID)
}

func (s *Service) peekLocked(turnID string) string {
	if turnID == "" {
		return ""
	}
	p, ok := s.pins[turnID]
	if !ok {
		return ""
	}
	if p.until < s.d.Now() {
		delete(s.pins, turnID)
		return ""
	}
	return p.cli
}

// ConsumePin：消费钉住
func (s *Service) ConsumePin(turnID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.peekLocked(turnID)
	if turnID != "" {
		delete(s.pins, turnID)
	}
	return c
}

func ps(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func optStr(in *util.Obj, k string) string { return util.Str(in.Get(k)) }

func errResult(code, msg string) *util.Obj {
	return util.NewObj("ok", false, "error", util.NewObj("code", code, "message", msg))
}

func codeOf(err error) string {
	var de *DelegateError
	if errors.As(err, &de) {
		return de.Code
	}
	return "internal_error"
}

func (s *Service) audit(tool string, args *util.Obj, decision, result string, t0 float64) {
	ms := int64(s.d.Now() - t0)
	s.d.Desktop.AuditAppend(desktop.AuditEntry{Tool: tool, Decision: decision, Result: result, Ms: &ms, Source: "agent"}, args)
}

func toAnyList(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func strList(v any) []string {
	var out []string
	for _, x := range toList(v) {
		out = append(out, util.Str(x))
	}
	return out
}

func head(xs []string, n int) []string {
	if len(xs) > n {
		return xs[:n]
	}
	return xs
}

func joinComma(xs []string) string {
	s := ""
	for i, x := range xs {
		if i > 0 {
			s += ", "
		}
		s += x
	}
	return s
}
