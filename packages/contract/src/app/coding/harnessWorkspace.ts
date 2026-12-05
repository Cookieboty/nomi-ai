import { z } from 'zod';

import type { ProcedureMap } from '../../contract';

import {
  GitBranchList,
  GitBranchResult,
  GitDiffResult,
  GitOpResult,
  GitRepoList,
  GitSummaryResult,
  GitSyncStatus,
  GitWorktreeList,
  WorkspaceFileResult,
  WorkspaceTreeResult,
} from './schemas';
import { cwd, cwdFile, cwdPaths } from './shared';

export const harnessWorkspaceProcedures = {
  // 右栏「改动」（cli/gitOps.ts）：cwd 必须是已知工作区，主进程核对
  'harness.gitDiff': { kind: 'query', surfaces: ['chat'], input: cwd, output: GitDiffResult },
  'harness.gitSummary': { kind: 'query', surfaces: ['chat'], input: cwd, output: GitSummaryResult },
  /** 一个文件夹下直接子目录里各自是 git 仓库（一个目录放了多个项目）：右栏按这些子仓库分段；空数组 = 照常显示 cwd */
  'harness.gitRepos': { kind: 'query', surfaces: ['chat'], input: cwd, output: GitRepoList },
  'harness.gitBranch': {
    kind: 'query',
    surfaces: ['chat'],
    input: cwd,
    output: GitBranchResult.nullable(),
  },
  /** 分支切换下拉：本地分支列表；不是 git 仓库时 null */
  'harness.gitBranches': {
    kind: 'query',
    surfaces: ['chat'],
    input: cwd,
    output: GitBranchList.nullable(),
  },
  /** 切到已有分支，或 create 时从当前 HEAD 新建并切过去；有会被覆盖的改动时 code dirty（不丢改动） */
  'harness.gitCheckout': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      cwd: z.string(),
      branch: z.string().max(255),
      create: z.boolean().optional(),
    }),
    output: GitOpResult,
  },
  'harness.gitSyncStatus': {
    kind: 'query',
    surfaces: ['chat'],
    input: cwd,
    output: GitSyncStatus.nullable(),
  },
  'harness.gitStage': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwdPaths,
    output: GitOpResult,
  },
  'harness.gitUnstage': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwdPaths,
    output: GitOpResult,
  },
  /** 给了 paths 就先暂存它们再提交，否则只提交已暂存的 */
  'harness.gitCommit': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      cwd: z.string(),
      message: z.string(),
      paths: z.array(z.string()).nullable().optional(),
    }),
    output: GitOpResult,
  },
  'harness.gitCommitUndo': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ cwd: z.string(), sha: z.string() }),
    output: GitOpResult,
  },
  'harness.gitFetch': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwd,
    output: GitOpResult,
  },
  'harness.gitPull': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwd,
    output: GitOpResult,
  },
  'harness.gitPush': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwd,
    output: GitOpResult,
  },
  /** 放弃未暂存的改动（存进 stash，可撤销） */
  'harness.gitDiscard': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwdPaths,
    output: GitOpResult,
  },
  'harness.gitDiscardUndo': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ cwd: z.string(), stashes: z.array(z.string()) }),
    output: GitOpResult,
  },
  /** 辅助模型根据要提交的 diff 写提交信息（经网关，受外发保护） */
  'harness.gitSuggestMessage': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ cwd: z.string(), paths: z.array(z.string()).nullable().optional() }),
    output: GitOpResult,
  },
  /** 同一仓库的 worktree；列出来的目录之后也算已知工作区（所以是 mutation） */
  'harness.gitWorktrees': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwd,
    output: GitWorktreeList.nullable(),
  },

  // 工作区文件（cli/workspaceFiles.ts）
  'harness.workspaceList': {
    kind: 'query',
    surfaces: ['chat'],
    input: cwd,
    output: WorkspaceTreeResult,
  },
  'harness.workspaceRead': {
    kind: 'query',
    surfaces: ['chat'],
    input: cwdFile,
    output: WorkspaceFileResult,
  },
  'harness.workspaceWrite': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ cwd: z.string(), path: z.string(), content: z.string() }),
    output: WorkspaceFileResult,
  },
  'harness.workspaceDelete': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwdFile,
    output: WorkspaceFileResult,
  },
  'harness.workspaceGitCheckout': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: cwdFile,
    output: WorkspaceFileResult,
  },
} as const satisfies ProcedureMap;
