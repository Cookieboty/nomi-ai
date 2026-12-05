package harness

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func (o *Orchestrator) GitDiffIn(cwd any) *util.Obj { return cli.GitDiff(o.KnownDir(cwd)) }
func (o *Orchestrator) GitReposIn(cwd any) []any {
	var out []any
	for _, r := range cli.GitRepos(o.KnownDir(cwd)) {
		out = append(out, r)
	}
	return out
}
func (o *Orchestrator) GitSummaryIn(cwd any) *util.Obj    { return cli.GitSummary(o.KnownDir(cwd)) }
func (o *Orchestrator) GitBranchIn(cwd any) *util.Obj     { return cli.GitBranch(o.KnownDir(cwd)) }
func (o *Orchestrator) GitSyncStatusIn(cwd any) *util.Obj { return cli.GitSyncStatus(o.KnownDir(cwd)) }
func (o *Orchestrator) GitStageIn(cwd, paths any) *util.Obj {
	return cli.GitStage(o.KnownDir(cwd), paths)
}
func (o *Orchestrator) GitUnstageIn(cwd, paths any) *util.Obj {
	return cli.GitUnstage(o.KnownDir(cwd), paths)
}

// GitCommitIn：paths 为 null / 缺省 = 只提交已暂存的（界面有已暂存内容时传 null），原样交给 GitCommit
func (o *Orchestrator) GitCommitIn(cwd, message, paths any) *util.Obj {
	return cli.GitCommit(o.KnownDir(cwd), message, paths)
}
func (o *Orchestrator) GitCommitUndoIn(cwd, sha any) *util.Obj {
	return cli.GitCommitUndo(o.KnownDir(cwd), sha)
}
func (o *Orchestrator) GitFetchIn(cwd any) *util.Obj    { return cli.GitFetch(o.KnownDir(cwd)) }
func (o *Orchestrator) GitPullIn(cwd any) *util.Obj     { return cli.GitPull(o.KnownDir(cwd)) }
func (o *Orchestrator) GitPushIn(cwd any) *util.Obj     { return cli.GitPush(o.KnownDir(cwd)) }
func (o *Orchestrator) GitBranchesIn(cwd any) *util.Obj { return cli.GitBranches(o.KnownDir(cwd)) }
func (o *Orchestrator) GitCheckoutIn(cwd, branch, create any) *util.Obj {
	return cli.GitCheckout(o.KnownDir(cwd), branch, create)
}
func (o *Orchestrator) GitDiscardIn(cwd, paths any) *util.Obj {
	return cli.GitDiscard(o.KnownDir(cwd), paths)
}
func (o *Orchestrator) GitDiscardUndoIn(cwd, stashes any) *util.Obj {
	return cli.GitDiscardUndo(o.KnownDir(cwd), stashes)
}
