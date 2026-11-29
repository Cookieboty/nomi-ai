package harness

// orchestrator_api.go：契约 coding 域直接调用的几个公开方法
// （stopAgent / tabContext / answerPermission / answerApprovePlan）。

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// StopAgent = stopAgent：单独停止一个后台子代理（Claude stop_task）；其它 CLI 返回 false。
func (o *Orchestrator) StopAgent(tabID, agentID string) bool {
	o.mu.Lock()
	var codexDrv *drivers.AppServerDriver
	if cl := o.live.codex[tabID]; cl != nil {
		codexDrv = cl.driver
	}
	var claudeLive *claudeLiveSession
	if l := o.live.claude[tabID]; l != nil {
		if m := o.bgAgents[tabID]; m != nil {
			if _, ok := m.m[agentID]; ok {
				claudeLive = l
			}
		}
	}
	o.mu.Unlock()
	// Codex 子线程（包括用户直接对它说话后它接着跑的那一轮）：打断它自己的这一轮
	if codexDrv != nil && codexDrv.ChildRunning(agentID) {
		codexDrv.InterruptThread(agentID)
		return true
	}
	if claudeLive == nil {
		return false
	}
	return o.writeClaudeControl(claudeLive, util.NewObj("subtype", "stop_task", "task_id", agentID))
}

// TabContext：Claude 标签以 CLI 会话记录为准；没有时 null（读盘时让出事件循环）。
func (o *Orchestrator) TabContext(tabID string) *util.Future[*util.Obj] {
	o.mu.Lock()
	tab := o.tabLocked(tabID)
	var cwd, s, home string
	ok := false
	if tab != nil && str(tab, "backend") == "claude" {
		if sid := strP(tab, "cliSessionId"); sid != nil && *sid != "" {
			cwd, s, home = str(tab, "cwd"), *sid, o.home
			ok = true
		}
	}
	o.mu.Unlock()
	if !ok {
		return util.ResolvedFuture[*util.Obj](nil)
	}
	dir := usage.ClaudeConfigDir(home, usage.ProcessEnv())
	return util.AsyncFuture(func() (*util.Obj, error) {
		return cli.ClaudeTranscriptContext(dir, cwd, s), nil
	})
}

// AnswerPermission = answerPermission：带 approvePlan（三选一）时按计划处理，否则允许 / 拒绝（可带 ACP optionId）。
func (o *Orchestrator) AnswerPermission(tabID, requestID string, allow bool, approvePlan any) bool {
	return o.AnswerPermissionOption(tabID, requestID, allow, approvePlan, "")
}

// AnswerPermissionOption = 带可选 optionId 的权限答复。
func (o *Orchestrator) AnswerPermissionOption(tabID, requestID string, allow bool, approvePlan any, optionID string) bool {
	if p, ok := approvePlan.(string); ok && (p == "acceptEdits" || p == "manual" || p == "deny") {
		return o.ReplyApprovePlan(tabID, requestID, p)
	}
	return o.ReplyPermissionOption(tabID, requestID, allow, "", "", optionID)
}

// AnswerApprovePlan = answerApprovePlan：其他值报错。
func (o *Orchestrator) AnswerApprovePlan(tabID, requestID string, choice any) bool {
	c := util.JSString(choice)
	if c != "acceptEdits" && c != "manual" && c != "deny" {
		throw(i18n.T("electron.common.invalid-approve-plan-choice"))
	}
	return o.ReplyApprovePlan(tabID, requestID, c)
}
