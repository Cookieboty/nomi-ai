// Package tasks：持续任务的数据模型、错误码与状态机
// （docs/features/scheduling-calendar.md）。JSON 形状与旧版写出的文件兼容：可选字段用指针 + omitempty，
// 值为 undefined 的键被去掉；空数组照常输出 []。
package tasks

import (
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/schedule"
)

const SchemaVersion = 1

// 任务状态（TaskStatus）
const (
	StatusIdle           = "idle"
	StatusQueued         = "queued"
	StatusRunning        = "running"
	StatusWaitingUser    = "waiting_user"
	StatusNeedsReconcile = "needs_reconcile"
	StatusAwaitingAccept = "awaiting_accept"
	StatusDone           = "done"
	StatusFailed         = "failed"
	StatusCancelled      = "cancelled"
	StatusExpired        = "expired"
)

// TerminalStatuses：结束态，不再触发、不再接受执行回报
var TerminalStatuses = []string{StatusDone, StatusFailed, StatusCancelled, StatusExpired}

// InboxStatuses：需要用户处理、出现在收件箱里的状态
var InboxStatuses = []string{
	StatusWaitingUser, StatusNeedsReconcile, StatusAwaitingAccept, StatusFailed, StatusExpired,
}

// Trigger：触发器的判别联合：manual | schedule{at,repeat?,catchUpMs?} | event{sourceId,filter,cooldownMs?,mode}
type Trigger struct {
	Kind       string           `json:"kind"`
	At         *int64           `json:"at,omitempty"`
	Repeat     *schedule.Repeat `json:"repeat,omitempty"`
	CatchUpMs  *int64           `json:"catchUpMs,omitempty"`
	SourceID   *string          `json:"sourceId,omitempty"`
	Filter     json.RawMessage  `json:"filter,omitempty"`
	CooldownMs *int64           `json:"cooldownMs,omitempty"`
	Mode       *string          `json:"mode,omitempty"`
}

// ExecutorSpec：notify{text} | nomi{model?,tools,scenario?,toolset?,cwd?,brief?,callId?} |
// cli{cli,model?,cwd,isolation,baseBranch?}
type ExecutorSpec struct {
	Kind     string    `json:"kind"`
	Text     *string   `json:"text,omitempty"`
	Model    *string   `json:"model,omitempty"`
	Tools    *[]string `json:"tools,omitempty"`
	Scenario *string   `json:"scenario,omitempty"`
	// Toolset：nomi 的 "conversation" = 对话里派给 Nomi 的：用对话的工具集（去掉不能在后台用的），不按 tools 裁剪；
	// 高级权限：L4、已装的 MCP 工具全部授权、读过外部内容后的写入不再一律问人
	Toolset *string `json:"toolset,omitempty"`
	Cli     *string `json:"cli,omitempty"`
	// Cwd：cli 的工作目录；nomi 的发起对话的项目主文件夹（只给提示词看）
	Cwd *string `json:"cwd,omitempty"`
	// Project：发起对话的项目（nomi：文件工具按它取全部文件夹；cli：标签按它带上其余文件夹）
	Project   *string `json:"projectId,omitempty"`
	Isolation *string `json:"isolation,omitempty"`
	// BaseBranch：cli 的基线分支：是别的分支（不在当前分支历史里）时才开 worktree，否则直接在 cwd 里改
	BaseBranch *string `json:"baseBranch,omitempty"`
	// ReasoningEffort：思考深度（nomi 与 cli 共用）
	ReasoningEffort *string `json:"reasoningEffort,omitempty"`
	// Source / AccountID / PresetID：多来源路由信息（local | official | thirdParty）
	Source    *string `json:"source,omitempty"`
	AccountID *string `json:"accountId,omitempty"`
	PresetID  *string `json:"presetId,omitempty"`
	// Brief：对话里委派过来的任务的完成标准、背景、不要碰的范围（提示词用）
	Brief *Brief `json:"brief,omitempty"`
	// AskCommands：跑命令一律问人（Nomi 没开「全部自动」时委派出来的任务）
	AskCommands *bool `json:"askCommands,omitempty"`
	// CallID：对话里派出它的工具调用 id：对话里的子任务卡片据此找到标签（查看、停止、审批）
	CallID *string `json:"callId,omitempty"`
	// Attachments：handoff 带过来的附图（这一轮用户已发给前台的图；存 <Root>/attachments/<任务 id>/），
	// 只在首轮交给模型（#414）
	Attachments []string `json:"attachments,omitempty"`
}

// Brief：ExecutorSpec cli / nomi 的 brief（nomi 只用 doneWhen、context）
type Brief struct {
	DoneWhen   string  `json:"doneWhen"`
	Context    *string `json:"context,omitempty"`
	OutOfScope *string `json:"outOfScope,omitempty"`
}

// 重要程度（看板按它分组；不影响执行顺序）与任务类型（TASK_PRIORITIES / TASK_CATEGORIES）
var (
	TaskPriorities = []string{"urgent", "high", "medium", "low"}
	TaskCategories = []string{"coding", "review", "research", "writing", "monitor", "chore"}
)

type ConnectionGrant struct {
	ConnectionID string   `json:"connectionId"`
	Capabilities []string `json:"capabilities"`
	Resources    []string `json:"resources"`
}

type Grant struct {
	Version     int               `json:"version"`
	Level       int               `json:"level"`
	Paths       []string          `json:"paths"`
	Connections []ConnectionGrant `json:"connections"`
	Clis        *[]string         `json:"clis,omitempty"`
	// AutoJudge：按风险自动判断（缺省就开，L3 及以上生效）：命令交给命令审核判定，放行就直接跑，
	// 只有高风险（破坏性、凭据 / 永不放行类、审核不放行、事件触发读过外部内容）才问人；
	// 用户在授权卡片上取消勾选时显式写 false = 每条命令都问我（旧数据没有这个字段，按开处理）
	AutoJudge *bool `json:"autoJudge,omitempty"`
	// Sandbox：agent 沙箱里预先允许的类别（ssh / cloud / …），跑的时候不用再问
	Sandbox   []string `json:"sandbox,omitempty"`
	GrantedAt int64    `json:"grantedAt"`
	ExpiresAt *int64   `json:"expiresAt,omitempty"`
	RevokedAt *int64   `json:"revokedAt,omitempty"`
}

// Budget：只剩重试次数。不按 token / 时长 / 费用拦截任务（旧数据里的这些字段读入时忽略）；
// 卡住的执行靠心跳超时发现。
type Budget struct {
	MaxRetries int `json:"maxRetries"`
}

// Wait：任务停在 waiting_user 的原因
type Wait struct {
	Kind      string  `json:"kind"`
	RequestID *string `json:"requestId,omitempty"`
	Detail    *string `json:"detail,omitempty"`
	// ResumeTo：running | queued | idle | awaiting_accept
	ResumeTo string `json:"resumeTo"`
}

type ExecutionSnapshot struct {
	GrantVersion    int     `json:"grantVersion"`
	ProviderID      *string `json:"providerId,omitempty"`
	Endpoint        *string `json:"endpoint,omitempty"`
	Model           *string `json:"model,omitempty"`
	Cli             *string `json:"cli,omitempty"`
	Source          *string `json:"source,omitempty"`
	AccountID       *string `json:"accountId,omitempty"`
	Cwd             *string `json:"cwd,omitempty"`
	ReasoningEffort *string `json:"reasoningEffort,omitempty"`
	Worktree        *string `json:"worktree,omitempty"`
}

type TaskError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Artifact struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

type AttemptResult struct {
	Summary   string     `json:"summary"`
	Artifacts []Artifact `json:"artifacts"`
}

type AttemptCause struct {
	Kind     string  `json:"kind"`
	EventKey *string `json:"eventKey,omitempty"`
	Note     *string `json:"note,omitempty"`
	Answer   *Answer `json:"answer,omitempty"`
	// Images：追问带的图片（存在 <Root>/attachments/<任务 id>/ 下的文件路径）
	Images []string `json:"images,omitempty"`
	// FollowUp：追问的原始输入与追问之前的结论；重试 / 恢复时沿用，不被错误码覆盖。
	FollowUp *FollowUpContext `json:"followUp,omitempty"`
}

// FollowUpContext 与执行记录一起持久化；Cause.Kind 仍区分 followup / retry / resume。
type FollowUpContext struct {
	Text            string `json:"text"`
	PreviousSummary string `json:"previousSummary,omitempty"`
}

// FromExternalEvent = fromExternalEvent：这次执行带着事件的外部内容——事件触发的，以及接着它
// 重试 / 续跑 / 退回的（继承了 eventKey）。恢复原因变了不能让审批变宽（#250）
func (c AttemptCause) FromExternalEvent() bool {
	return c.Kind == "event" || (c.EventKey != nil && *c.EventKey != "")
}

type Usage struct {
	InputTokens  int64    `json:"inputTokens"`
	OutputTokens int64    `json:"outputTokens"`
	CostUsd      *float64 `json:"costUsd,omitempty"`
	CostKnown    bool     `json:"costKnown"`
}

type Carrier struct {
	TabID       *string  `json:"tabId,omitempty"`
	SessionID   *string  `json:"sessionId,omitempty"`
	Cwd         *string  `json:"cwd,omitempty"`
	Worktree    *string  `json:"worktree,omitempty"`
	SourceCwd   *string  `json:"sourceCwd,omitempty"`
	GitRoot     *string  `json:"gitRoot,omitempty"`
	BeforeFiles []string `json:"beforeFiles,omitempty"`
}

type Attempt struct {
	ID        string            `json:"id"`
	TaskID    string            `json:"taskId"`
	Gen       int               `json:"gen"`
	Cause     AttemptCause      `json:"cause"`
	Snapshot  ExecutionSnapshot `json:"snapshot"`
	Status    string            `json:"status"`
	StartedAt int64             `json:"startedAt"`
	EndedAt   *int64            `json:"endedAt,omitempty"`
	Usage     Usage             `json:"usage"`
	Result    *AttemptResult    `json:"result,omitempty"`
	Error     *TaskError        `json:"error,omitempty"`
	Carrier   *Carrier          `json:"carrier,omitempty"`
}

// Answer：重启后才收到的用户回答，交给续跑的执行
type Answer struct {
	RequestID *string `json:"requestId,omitempty"`
	Approve   bool    `json:"approve"`
	Input     *string `json:"input,omitempty"`
}

type PendingRun struct {
	Cause     string  `json:"cause"`
	EventKey  *string `json:"eventKey,omitempty"`
	Note      *string `json:"note,omitempty"`
	Answer    *Answer `json:"answer,omitempty"`
	NotBefore *int64  `json:"notBefore,omitempty"`
	// Images：追问带的图片文件
	Images []string `json:"images,omitempty"`
}

type Origin struct {
	ConversationID *string `json:"conversationId,omitempty"`
	CreatedBy      string  `json:"createdBy"`
	CreatedAt      int64   `json:"createdAt"`
	// Via："delegate" = 对话里 delegate_to_cli/nomi 后台派出的；"handoff" = 前台长程任务主动转后台（完成后结果回到来源对话）
	Via *string `json:"via,omitempty"`
	// SourceID：handoff 的来源轮次（来源会话 + reqId，即接管键 handoffSource(来源会话, reqId)）：同一轮的重试复用
	// 同一个任务（#413）。落盘的就是查找用的那个键，重启后内存里的接管记录丢了也能凭快照找回同一任务身份
	SourceID *string `json:"sourceId,omitempty"`
}

// QueueInfo：任务在队列中的等待原因与顺位（运行时实时计算，不落盘）
type QueueInfo struct {
	Reason        string `json:"reason"`
	Position      int    `json:"position"`
	RetryAt       *int64 `json:"retryAt,omitempty"`
	ActiveCount   int    `json:"activeCount"`
	MaxConcurrent int    `json:"maxConcurrent"`
}

// IsConversationBacked：从对话发起的一次性后台任务（delegate / handoff），结果直接回传来源对话，无需看板检验
func IsConversationBacked(t Task) bool {
	return t.Origin.Via != nil && (*t.Origin.Via == "delegate" || *t.Origin.Via == "handoff")
}

// NeedsUserAction：是否需要用户在任务看板处理（计入待处理收件箱与角标）
func NeedsUserAction(t Task, conversationOwns bool) bool {
	if t.ArchivedAt != nil {
		return false
	}
	switch t.Status {
	case StatusWaitingUser, StatusNeedsReconcile:
		return true
	case StatusAwaitingAccept:
		return !conversationOwns
	case StatusFailed, StatusExpired:
		return !IsConversationBacked(t) && t.AckedAt == nil
	default:
		return false
	}
}

type Task struct {
	ID                  string       `json:"id"`
	Title               string       `json:"title"`
	Goal                string       `json:"goal"`
	Origin              Origin       `json:"origin"`
	Trigger             Trigger      `json:"trigger"`
	Executor            ExecutorSpec `json:"executor"`
	Grant               Grant        `json:"grant"`
	Budget              Budget       `json:"budget"`
	Acceptance          string       `json:"acceptance"`
	Priority            *string      `json:"priority,omitempty"`
	Category            *string      `json:"category,omitempty"`
	Status              string       `json:"status"`
	Enabled             bool         `json:"enabled"`
	Gen                 int          `json:"gen"`
	RetryCount          int          `json:"retryCount"`
	ConsecutiveFailures int          `json:"consecutiveFailures"`
	Wait                *Wait        `json:"wait,omitempty"`
	Pending             *PendingRun  `json:"pending,omitempty"`
	LastAttemptID       *string      `json:"lastAttemptId,omitempty"`
	NextRunAt           *int64       `json:"nextRunAt,omitempty"`
	LastError           *TaskError   `json:"lastError,omitempty"`
	EndedAt             *int64       `json:"endedAt,omitempty"`
	ArchivedAt          *int64       `json:"archivedAt,omitempty"`
	ArchiveReason       *string      `json:"archiveReason,omitempty"`
	AckedAt             *int64       `json:"ackedAt,omitempty"`
	LastRunStatus       *string      `json:"lastRunStatus,omitempty"`
	LastRunAt           *int64       `json:"lastRunAt,omitempty"`
	UpdatedAt           int64        `json:"updatedAt"`
	SchemaVersion       int          `json:"schemaVersion"`
}
