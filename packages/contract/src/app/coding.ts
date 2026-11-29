/**
 * D3 · agents（docs/development/architecture.md）。
 *
 * 本文件只属于 D3：过程、事件、业务错误码都在这里声明，`app/index.ts` 负责汇总。
 * 命名空间：project、harness、cli、cliAccount、cliUpdate、delegate、agents、history（过程 / 事件名 `<命名空间>.<方法>`，驼峰，不用连字符）。
 *
 * 旧面（迁入后由收尾批次删除）：
 * - `ai:harness:*`（cli/harness/Orchestrator.ts + rendererSubscribers.ts）
 * - `ai:cli:*`（CliPluginHost）、`ai:cli-account:*`（AccountService / AccountLogin）、`ai:cli-update:*`
 * - `ai:delegate:*`、`ai:agents:*`、`ai:history:*`
 *
 * 约定见设计稿「P1b 实施约定」：zod schema 从现有类型写、只用可序列化值；
 * 读用 query、写用 mutation、进度流用 stream；只给一个窗口用的过程写 `surfaces`，
 * 原来要用户确认的写 `dangerous: true`。旧通道都在 `window.aiIPC` 上（两个窗口都有），所以不写 surfaces。
 */

import { z } from 'zod';

import type { EventMap, ProcedureMap, Surface } from '../contract';

import {
  AgentWatchSettings,
  AgentWatchSettingsPatch,
  AgentWatchState,
  FleetPolicyMode,
  FleetState,
  ApprovePlanChoice,
  BackendModelCatalog,
  CliAccount,
  CliEnvironment,
  CliInstallInfo,
  CliInstallPlan,
  CliInstallScope,
  CliJob,
  CliRegistrySnapshot,
  CliRunResult,
  CliUpdateEvent,
  DelegateResult,
  DelegateSettings,
  DelegateSettingsView,
  GeminiTrustResult,
  GitBranchList,
  GitBranchResult,
  GitDiffResult,
  GitSummaryResult,
  GitOpResult,
  GitSyncStatus,
  GitWorktreeList,
  HarnessBackend,
  HarnessImageInput,
  HarnessLiveEvent,
  HarnessSendReply,
  HarnessState,
  HarnessTabMessage,
  HarnessTabMeta,
  HarnessTabsState,
  HistoryDeleteResult,
  HistoryOpenResult,
  HistoryPage,
  HistoryPageOptions,
  CliNetworkState,
  LoginEvent,
  PermissionMode,
  Project,
  ProjectCreateInput,
  ProjectUpdateInput,
  SlashDiscoveryResult,
  SlashExpansion,
  TabContext,
  TabSource,
  WorkspaceCheckpointInput,
  WorkspaceCheckpointRestoreResult,
  WorkspaceCheckpointStatus,
  WorkspaceFileResult,
  WorkspaceTreeResult,
} from './coding/schemas';

const byId = z.object({ id: z.string() });
const cwd = z.object({ cwd: z.string() });
const cwdPaths = z.object({ cwd: z.string(), paths: z.array(z.string()) });
const cwdFile = z.object({ cwd: z.string(), path: z.string() });
const carry = { carry: z.boolean().optional() };
/** 内置 CLI id（未知值由主进程按原规则处理：更新退回 claude，账号报错） */
const cliKind = z.string();

/**
 * 项目（core/projects，userData/projects.json）。项目里的文件夹就是 Nomi 与 agent 被授权读写的范围：
 * 新建 / 编辑时内核逐个校验（拒绝过宽的根、受保护目录、不存在的目录、彼此嵌套），所以算 dangerous。
 * 移除只删记录，不碰磁盘上的文件；引用它的会话变成没有项目。
 */
const projectProcedures = {
  'project.list': { kind: 'query', surfaces: ['chat'], input: z.void(), output: z.array(Project) },
  'project.create': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: ProjectCreateInput,
    output: Project,
  },
  'project.update': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: ProjectUpdateInput,
    output: Project,
  },
  'project.remove': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: byId,
    output: z.void(),
  },
} as const satisfies ProcedureMap;

const PreviewResult = z.looseObject({
  ok: z.boolean(),
  code: z.string().optional(),
  path: z.string().optional(),
  kind: z.string().optional(),
  mime: z.string().optional(),
  url: z.string().optional(),
  content: z.string().optional(),
  truncated: z.boolean().optional(),
  editable: z.boolean().optional(),
  revision: z.string().optional(),
});

const harnessProcedures = {
  'harness.previewOpen': {
    kind: 'query',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      cwd: z.string(),
      path: z.string().max(8192),
      allowOutside: z.boolean().optional(),
      source: z.boolean().optional(),
    }),
    output: PreviewResult,
  },
  'harness.previewListDirectory': {
    kind: 'query',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ url: z.string().max(8192), path: z.string().max(8192) }),
    output: z.object({
      ok: z.boolean(),
      code: z.string().optional(),
      entries: z
        .array(z.object({ name: z.string(), path: z.string(), kind: z.enum(['file', 'dir']) }))
        .optional(),
      truncated: z.boolean().optional(),
    }),
  },
  'harness.previewRenew': {
    kind: 'query',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ url: z.string().max(8192) }),
    output: PreviewResult,
  },
  'harness.previewSave': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      url: z.string().max(8192),
      revision: z.string().length(64),
      content: z.string().max(1500000),
    }),
    output: z.object({
      ok: z.boolean(),
      code: z.string().optional(),
      revision: z.string().optional(),
    }),
  },
  'harness.previewWeb': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.object({ url: z.string().max(8192) }),
    output: PreviewResult,
  },
  'harness.previewExternal': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      cwd: z.string(),
      path: z.string().max(8192),
      allowOutside: z.boolean().optional(),
    }),
    output: PreviewResult,
  },
  'harness.previewClose': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ url: z.string() }),
    output: z.boolean(),
  },

  'harness.state': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: HarnessState,
  },
  'harness.tabs': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: HarnessTabsState,
  },
  'harness.tabCreate': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.looseObject({
      backend: HarnessBackend.optional(),
      /** 在哪个项目里开（工作目录 = 主文件夹，其余文件夹一并带上）；不给 = 默认目录 */
      projectId: z.string().optional(),
      title: z.string().optional(),
      messages: z.array(HarnessTabMessage).optional(),
      permissionMode: PermissionMode.optional(),
    }),
    output: HarnessTabMeta,
  },
  'harness.tabSeed': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ id: z.string(), messages: z.array(HarnessTabMessage) }),
    output: HarnessTabMeta,
  },
  'harness.tabClose': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: byId,
    output: HarnessTabsState,
  },
  'harness.tabRename': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string(), title: z.string() }),
    output: HarnessTabMeta,
  },
  'harness.tabApplyAutoTitle': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string(), title: z.string() }),
    output: HarnessTabMeta.nullable(),
  },
  'harness.tabActivate': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: byId,
    output: HarnessTabsState,
  },
  'harness.tabBackend': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ id: z.string(), backend: HarnessBackend }),
    output: HarnessTabMeta,
  },
  /** 把标签换到另一个项目（工作目录换成它的主文件夹，开新会话；carry = 带上前文）；projectId 为 null = 不用项目 */
  'harness.tabProject': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ id: z.string(), projectId: z.string().nullable(), ...carry }),
    output: HarnessTabMeta,
  },
  /**
   * 标签权限模式；「完全放开」必须带 confirmed（界面先弹确认框），expect 是确认时看到的后端 / 目录，
   * 主进程核对不一致则拒绝。回答用户确认 → dangerous。
   */
  'harness.tabPermissionMode': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      id: z.string(),
      mode: PermissionMode,
      confirmed: z.boolean().optional(),
      expect: z.object({ backend: z.string().optional(), cwd: z.string().optional() }).optional(),
    }),
    output: HarnessTabMeta,
  },
  'harness.permissionDefaults': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({
      defaultPermissionMode: PermissionMode.optional(),
      codexNetwork: z.boolean().optional(),
      autoApprove: z.boolean().optional(),
      aiReview: z.boolean().optional(),
      nomiAutoApprove: z.boolean().optional(),
    }),
    output: HarnessTabsState,
  },
  /** 官方来源从 CLI 读（主进程缓存），第三方是网关的模型；不支持切换模型的后端返回 null */
  'harness.modelCatalog': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.object({
      backend: HarnessBackend,
      refresh: z.boolean().optional(),
      source: TabSource.optional(),
    }),
    output: BackendModelCatalog.nullable(),
  },
  'harness.tabSource': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({
      id: z.string(),
      source: TabSource,
      model: z.string().optional(),
      accountId: z.string().nullable().optional(),
    }),
    output: HarnessTabMeta,
  },
  'harness.tabModel': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string(), model: z.string(), expectSource: TabSource.optional() }),
    output: HarnessTabMeta,
  },
  'harness.tabAccount': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string(), accountId: z.string().nullable() }),
    output: HarnessTabMeta,
  },
  'harness.tabLongContext': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string(), on: z.boolean().nullable() }),
    output: HarnessTabMeta,
  },
  'harness.tabEffort': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string(), effort: z.string().nullable() }),
    output: HarnessTabMeta,
  },
  'harness.tabCarryClear': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: byId,
    output: HarnessTabMeta,
  },
  /** 删掉这条用户消息及之后的全部消息并丢弃 CLI 会话；返回截断后的消息 */
  'harness.tabRewind': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ id: z.string(), messageId: z.string() }),
    output: z.array(HarnessTabMessage),
  },
  /** 原生文件夹选择器（不绑定标签）；取消返回 null */
  'harness.pickDir': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ defaultPath: z.string().optional() }),
    output: z.string().nullable(),
  },
  'harness.recentCwds': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.void(),
    output: z.array(z.string()),
  },
  'harness.tabMessages': {
    kind: 'query',
    surfaces: ['chat'],
    input: byId,
    output: z.array(HarnessTabMessage),
  },
  'harness.tabSend': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      id: z.string(),
      prompt: z.string(),
      images: z.array(HarnessImageInput).optional(),
    }),
    output: HarnessSendReply,
  },
  'harness.tabCancel': { kind: 'mutation', surfaces: ['chat'], input: byId, output: z.boolean() },
  /**
   * 一轮进行中插入一条用户消息（不打断这一轮，CLI 在下一个工具 / 模型步骤取走）。
   * 没有进行中的轮次或后端不支持时 false：视图改为排队到这一轮结束。
   */
  'harness.tabSteer': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ id: z.string(), text: z.string().max(200_000) }),
    output: z.boolean(),
  },
  /** 单独停止一个后台子代理（Claude stop_task）；不支持时 false */
  'harness.stopAgent': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string(), agentId: z.string() }),
    output: z.boolean(),
  },
  /**
   * 子任务侧栏里直接对一个 CLI 子代理说话（不经主代理转述）。callId = 派出它的调用；agentId = 子代理自己的
   * 会话 / 线程 id（Codex 子线程 id、Claude Code 的 agentId）。mode = steer（默认，在跑时插进它这一轮）/
   * queue（在跑时不插，返回 busy）。
   * 结果：ok + via（steer / start / fork / resume）、tabId（Claude：接着它自己会话的关联标签）；
   * 不行时 reason：busy / running / unsupported / not_found / empty / error（message）。
   */
  'harness.messageAgent': {
    kind: 'mutation',
    // 会把用户消息注入子代理线程（子代理能跑命令）；只允许对话窗口（含弹出的子任务窗口）调用。
    // 内核还会校验 thread / agent 是当前标签已发现的子代理，拒绝主线程和未登记的 id。
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      id: z.string(),
      callId: z.string().optional(),
      agentId: z.string().optional(),
      text: z.string(),
      images: z.array(HarnessImageInput).optional(),
      mode: z.enum(['steer', 'queue']).optional(),
    }),
    output: z.looseObject({
      ok: z.boolean(),
      via: z.string().optional(),
      reason: z.string().optional(),
      message: z.string().optional(),
      tabId: z.string().optional(),
    }),
  },
  /** Claude 标签：从 CLI 自己的会话记录读当前上下文；没有时 null */
  'harness.tabContext': {
    kind: 'query',
    surfaces: ['chat'],
    input: byId,
    output: TabContext.nullable(),
  },

  // 斜杠命令（只读发现 / 按 id 展开，见 cli/slashDiscovery.ts）
  'harness.slashDiscover': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.object({ backend: z.string(), cwd: z.string() }),
    output: SlashDiscoveryResult,
  },
  'harness.slashExpand': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.object({ backend: z.string(), cwd: z.string(), id: z.string(), args: z.string() }),
    output: SlashExpansion.nullable(),
  },

  // 右栏「改动」（cli/gitOps.ts）：cwd 必须是已知工作区，主进程核对
  'harness.gitDiff': { kind: 'query', surfaces: ['chat'], input: cwd, output: GitDiffResult },
  'harness.gitSummary': { kind: 'query', surfaces: ['chat'], input: cwd, output: GitSummaryResult },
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

  // 回答用户确认 / 授予权限
  /** 用户确认后，把这条错误消息记录的文件夹加入 Gemini 的受信任文件夹（文件夹由主进程按消息查出） */
  'harness.geminiTrustFolder': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      tabId: z.string(),
      messageId: z.string(),
      confirmed: z.boolean().optional(),
    }),
    output: GeminiTrustResult,
  },
  /** 允许 / 拒绝工具权限请求；带 approvePlan 时按「批准计划」三选一处理 */
  'harness.replyPermission': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      tabId: z.string(),
      requestId: z.string(),
      allow: z.boolean(),
      approvePlan: ApprovePlanChoice.optional(),
      optionId: z.string().optional(),
    }),
    output: z.boolean(),
  },
  /** 返回活跃 ACP 标签缓存的动态斜杠命令 */
  'harness.tabCommands': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.object({ tabId: z.string() }),
    output: z.object({
      commands: z.array(
        z.object({
          name: z.string(),
          description: z.string().optional(),
          hint: z.string().optional(),
        }),
      ),
    }),
  },
  /** 按需经 ACP session/list 列举对端历史会话 */
  'harness.listAcpSessions': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.object({
      backend: z.string(),
      cwd: z.string(),
      cursor: z.string().optional(),
    }),
    output: z.object({
      supported: z.boolean(),
      sessions: z.array(
        z.object({
          sessionId: z.string(),
          cwd: z.string().optional(),
          title: z.string().optional(),
          updatedAt: z.union([z.number(), z.string()]).optional(),
        }),
      ),
      nextCursor: z.string().optional(),
    }),
  },
  /**
   * 回答沙箱挡下后挂在标签上的授权请求（标签状态的 sandboxPending）：session = 本会话允许、
   * always = 始终允许（记进桌面设置）、deny = 不允许（本会话不再问）；允许后这个标签的 CLI 重开并接着做
   */
  /**
   * 在 cwd 打开一个新的终端窗口（会话里的「在终端打开当前项目」快捷键）。cwd 由视图带来，内核按 agent 工作目录
   * 同一套规则再校验（不能过宽、不能在受保护文件夹里），不认时 TERMINAL_CWD_DENIED；本机找不到终端程序时
   * TERMINAL_NOT_FOUND。只启动终端，不在里面执行任何命令
   */
  'harness.openTerminal': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ cwd: z.string() }),
    output: z.boolean(),
  },
  'harness.sandboxReply': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      tabId: z.string(),
      requestId: z.string(),
      choice: z.enum(['session', 'always', 'deny']),
    }),
    output: z.boolean(),
  },
  'harness.replyApprovePlan': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ tabId: z.string(), requestId: z.string(), choice: ApprovePlanChoice }),
    output: z.boolean(),
  },
} as const satisfies ProcedureMap;

const CliLauncherSettings = z.object({
  enabled: z.boolean(),
  command: z.string().max(8192),
  accountSource: z.enum(['local', 'nomi']).optional(),
  hasLocalLogin: z.boolean().optional(),
});

const cliProcedures = {
  'cli.registry': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: CliRegistrySnapshot,
  },
  'cli.launcherGet': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.void(),
    output: z.record(z.string(), CliLauncherSettings),
  },
  'cli.launcherSet': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ kind: cliKind, settings: CliLauncherSettings }),
    output: CliLauncherSettings,
  },
  'cli.launcherTest': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({ kind: cliKind, command: z.string().max(8192) }),
    output: z.object({ version: z.string() }),
  },
  'cli.localAuthStatus': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind, probe: z.boolean().optional() }),
    output: z.object({
      kind: cliKind,
      loggedIn: z.boolean(),
      canLogin: z.boolean(),
      canLogout: z.boolean(),
      detail: z.string().optional(),
    }),
  },
  'cli.localAuthLoginStart': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind }),
    output: LoginEvent,
  },
  'cli.localAuthLoginCancel': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: byId,
    output: z.boolean(),
  },
  'cli.localAuthLogout': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind }),
    output: z.object({ loggedIn: z.boolean() }),
  },
} as const satisfies ProcedureMap;

const cliAccountProcedures = {
  /** kind 缺省 = 所有 agent 的账号 */
  'cliAccount.list': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind.optional() }),
    output: z.array(CliAccount),
  },
  /** 用 CLI 自己的状态命令重新读各账号的身份（不读凭据） */
  'cliAccount.refresh': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind }),
    output: z.array(CliAccount),
  },
  'cliAccount.setDefault': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind, id: z.string() }),
    output: CliAccount,
  },
  'cliAccount.rename': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: z.object({ id: z.string(), label: z.string() }),
    output: CliAccount,
  },
  /**
   * force：读不到是否还有 CLI 进程在用时也删除（界面先确认）；
   * stopExternal：先结束 Nomi 之外还在用这个账号的 CLI 进程（ACCOUNT_EXTERNAL_BUSY 时界面让用户确认）再删除；
   * stopPids：用户确认过的进程号快照（ACCOUNT_EXTERNAL_BUSY 的 data.pids）。只结束这几个；提交时重新扫描，
   * 范围变了（有新进程出现 / 旧的已经不是原来那个）就再报 ACCOUNT_EXTERNAL_BUSY 让界面重新确认。不带 stopPids
   * 等于没有确认过，不会结束任何进程。
   */
  'cliAccount.remove': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({
      id: z.string(),
      force: z.boolean().optional(),
      stopExternal: z.boolean().optional(),
      stopPids: z.array(z.number().int().positive()).max(256).optional(),
    }),
    output: z.void(),
  },
  /** accountId 为空：新建账号并登录；否则在这个账号的目录里（重新）登录 */
  'cliAccount.loginStart': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind, accountId: z.string().optional() }),
    output: LoginEvent,
  },
  'cliAccount.loginInput': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ id: z.string(), text: z.string() }),
    output: z.boolean(),
  },
  'cliAccount.loginCancel': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: byId,
    output: z.boolean(),
  },
  /** 只能打开官方登录页（主进程校验）；不是登录页时 false */
  'cliAccount.openUrl': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ url: z.string() }),
    output: z.boolean(),
  },
  /** agent 是否沿用终端（登录 shell）里的代理变量；shellProxy = 检测到的代理地址（已去掉账号密码） */
  'cliAccount.networkGet': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: CliNetworkState,
  },
  'cliAccount.networkSet': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ useShellProxy: z.boolean() }),
    output: CliNetworkState,
  },
} as const satisfies ProcedureMap;

const cliUpdateProcedures = {
  'cliUpdate.inspect': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.object({ refresh: z.boolean().optional() }),
    output: z.array(CliInstallInfo),
  },
  'cliUpdate.preview': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind, scope: CliInstallScope.optional() }),
    output: CliInstallPlan,
  },
  /** 安装 / 更新所需的运行环境（Node.js / npm），agent 页顶部展示 */
  'cliUpdate.environment': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: CliEnvironment,
  },
  /** 安装 / 更新；进度经事件 `cliUpdate.event` 推给所有订阅的窗口（任务快照见 `cliUpdate.job`） */
  'cliUpdate.run': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind, scope: CliInstallScope.optional() }),
    output: CliRunResult,
  },
  'cliUpdate.job': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind }),
    output: CliJob.nullable(),
  },
  'cliUpdate.busy': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: z.array(z.string()),
  },
  'cliUpdate.dismiss': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: z.object({ kind: cliKind }),
    output: z.boolean(),
  },
} as const satisfies ProcedureMap;

const delegateProcedures = {
  'delegate.settings': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: DelegateSettingsView,
  },
  /** 设置补丁（主进程逐项校验） */
  'delegate.setSettings': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat', 'settings'],
    input: z.object({ settings: z.looseObject({}) }),
    output: DelegateSettings,
  },
  /** 按 turnId 把下一个需求钉给某个 agent（cli = null 且 presetId = null 清除）；名字认不出时报错 */
  'delegate.pin': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({
      cli: z.string().nullable().optional(),
      presetId: z.string().nullable().optional(),
      turnId: z.string(),
    }),
    output: z.string().nullable(),
  },
  'delegate.clearPin': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ turnId: z.string() }),
    output: z.boolean(),
  },
  /**
   * `/agent 名字 需求` 直接派出 agent（后台任务），不经过对话模型。
   * 没安装、关了委派、用户拒绝或没有工作目录时失败，调用方要告诉用户没有派出去。
   */
  'delegate.dispatch': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: z.object({
      cli: z.string().min(1).optional(),
      presetId: z.string().min(1).optional(),
      source: TabSource.optional(),
      accountId: z.string().nullable().optional(),
      model: z.string().optional(),
      reasoningEffort: z.string().optional(),
      goal: z.string().min(1).max(4000),
      /** 需求之外的背景（如消息附图的地址），交给 agent */
      context: z.string().max(8000).optional(),
      conversationId: z.string().optional(),
      projectId: z.string().optional(),
      turnId: z.string().optional(),
    }),
    output: DelegateResult,
  },
  /** 后台委派任务的状态；没有时 null */
  'delegate.status': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.object({ taskId: z.string() }),
    output: DelegateResult.nullable(),
  },
} as const satisfies ProcedureMap;

const agentsProcedures = {
  'agents.state': {
    kind: 'query',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: AgentWatchState,
  },
  /** 立刻扫描一轮再返回状态 */
  'agents.scan': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: z.void(),
    output: AgentWatchState,
  },
  'agents.setSettings': {
    kind: 'mutation',
    surfaces: ['chat', 'settings'],
    input: AgentWatchSettingsPatch,
    output: AgentWatchSettings,
  },
} as const satisfies ProcedureMap;

const fleetProcedures = {
  /** 看板数据：资源占用最多 1 秒前采的（打开看板时视图每几秒拉一次刷新占用） */
  'fleet.state': {
    kind: 'query',
    surfaces: ['chat'],
    input: z.void(),
    output: FleetState,
  },
  /** 归档已完成的一项：从看板上拿掉（标签与会话不动，再跑起来会重新出现）；不在已完成列时不动 */
  'fleet.archive': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string() }),
    output: FleetState,
  },
  /**
   * 用户手动关闭一棵空闲的外部 agent 进程树（externalIdle.items 里的）：内核先确认它此刻仍是同一种助手的空闲树、
   * 不在 Nomi 的进程树里，再 SIGTERM，过几秒还在的 SIGKILL；对不上时 FLEET_NOT_IDLE，没有权限结束时
   * FLEET_CLOSE_DENIED，其他原因结束不了时 FLEET_CLOSE_FAILED；读不到新的进程表、没法确认时 FLEET_CLOSE_UNVERIFIED
   * （一个信号都不发）。调度从不调用。
   */
  'fleet.closeIdle': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ pid: z.number(), backend: z.string() }),
    output: FleetState,
    dangerous: true,
  },
  /** 暂停一个纳管的、正在跑的 CLI 标签（冻结它的进程树，不占 CPU；恢复后这一轮从原处接着跑）；不能暂停时 FLEET_NOT_PAUSABLE */
  'fleet.pause': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string() }),
    output: FleetState,
    dangerous: true,
  },
  /** 恢复一个暂停中的标签（自动或手动暂停的都行）；不在暂停中时 FLEET_NOT_PAUSABLE */
  'fleet.resume': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ id: z.string() }),
    output: FleetState,
    dangerous: true,
  },
  /** 打开 / 关闭内存紧张时的自动处理（存盘）；关掉时恢复内存守护暂停的标签 */
  'fleet.setAutoPause': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ enabled: z.boolean() }),
    output: FleetState,
    dangerous: true,
  },
  /** 换调度策略（存盘，立即生效：调大后排队的马上开始，调小后正在跑的不打断，新的排队） */
  'fleet.setPolicy': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: z.object({ mode: FleetPolicyMode }),
    output: FleetState,
    dangerous: true,
  },
} as const satisfies ProcedureMap;

const historySession = z.object({ backend: z.string(), sessionId: z.string() });
const historyPage = z.object({ backend: z.string(), options: HistoryPageOptions.optional() });

const historyProcedures = {
  'history.list': {
    kind: 'query',
    surfaces: ['chat'],
    input: historyPage,
    output: HistoryPage,
  },
  /** 搜索用的紧凑索引（主进程增量解析，分块返回） */
  'history.index': {
    kind: 'query',
    surfaces: ['chat'],
    input: historyPage,
    output: HistoryPage,
  },
  'history.open': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: historySession,
    output: HistoryOpenResult,
  },
  /** 终止对应会话进程并等待退出，再永久删除 CLI 的会话记录 */
  'history.delete': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: historySession,
    output: HistoryDeleteResult,
  },
  /** 按标签当前的原生会话标识终止进程并删除记录 */
  'history.deleteTab': {
    kind: 'mutation',
    surfaces: ['chat'],
    input: byId,
    output: HistoryDeleteResult,
    dangerous: true,
  },
} as const satisfies ProcedureMap;

const workspaceProcedures = {
  'workspace.checkpointStatus': {
    kind: 'query',
    surfaces: ['chat'],
    input: WorkspaceCheckpointInput,
    output: WorkspaceCheckpointStatus,
  },
  'workspace.checkpointRestore': {
    kind: 'mutation',
    dangerous: true,
    surfaces: ['chat'],
    input: WorkspaceCheckpointInput,
    output: WorkspaceCheckpointRestoreResult,
  },
} as const satisfies ProcedureMap;

export const codingProcedures = {
  ...projectProcedures,
  ...harnessProcedures,
  ...cliProcedures,
  ...cliAccountProcedures,
  ...cliUpdateProcedures,
  ...delegateProcedures,
  ...agentsProcedures,
  ...fleetProcedures,
  ...historyProcedures,
  ...workspaceProcedures,
} as const satisfies ProcedureMap;

export const codingEvents = {
  /** 项目列表变了（整份） */
  'project.changed': z.array(Project),
  /** 主标签状态（ai:harness:changed） */
  'harness.changed': HarnessState,
  /** 标签列表（ai:harness:tabs） */
  'harness.tabsChanged': HarnessTabsState,
  /** 实时事件，按帧合批（ai:harness:events） */
  'harness.events': z.array(HarnessLiveEvent),
  /** 某个标签新增 / 更新了一条消息（ai:harness:tab-message） */
  'harness.tabMessage': z.looseObject({ tabId: z.string(), message: HarnessTabMessage }),
  /** 插件注册表变化（ai:cli:registry-changed） */
  'cli.registryChanged': CliRegistrySnapshot,
  /** CLI 启动与账号源设置变化（主窗与独立弹窗实时同步） */
  'cli.launcherChanged': z.record(z.string(), CliLauncherSettings),
  /** 本机 CLI 登录进度 */
  'cli.localAuthEvent': LoginEvent,
  /** 账号列表变化，不带数据（ai:cli-account:changed） */
  'cliAccount.changed': z.null(),
  /** 登录进度（ai:cli-account:login） */
  'cliAccount.login': LoginEvent,
  /** 安装 / 更新进度（ai:cli-update:event） */
  'cliUpdate.event': CliUpdateEvent,
  /** 后台委派完成（ai:delegate:completed） */
  'delegate.completed': DelegateResult,
  /** 监视状态变化，不带数据（ai:agents:changed） */
  'agents.changed': z.null(),
  /** Agent 看板的成员或状态变了（标签、任务变化时推；资源占用不推，视图打开看板时自己拉） */
  'fleet.changed': FleetState,
} as const satisfies EventMap;

/** 事件的订阅白名单：agent 的会话内容（标签、消息、实时事件）只给对话窗口 */
export const codingEventSurfaces = {
  'project.changed': ['chat', 'settings'],
  'harness.changed': ['chat', 'settings'],
  'harness.tabsChanged': ['chat', 'settings'],
  'harness.events': ['chat', 'settings'],
  'harness.tabMessage': ['chat', 'settings'],
  'cli.launcherChanged': ['chat'],
  'cli.localAuthEvent': ['chat', 'settings'],
  'fleet.changed': ['chat', 'settings'],
} as const satisfies Partial<Record<keyof typeof codingEvents, readonly Surface[]>>;

/**
 * 业务错误码（UPPER_SNAKE_CASE，不得与其他域重名）；处理函数用 `ctx.fail(code, message)` 抛出。
 * 账号操作（AccountError 的 kebab code）：not-found / in-use / unsupported / unknown-live / external-busy。
 * 没有「本机登录」这一项：agent 只用 Nomi 管理的官方账号或第三方模型。
 */
export const codingErrors = [
  'ACCOUNT_NOT_FOUND',
  'ACCOUNT_IN_USE',
  'ACCOUNT_UNSUPPORTED',
  'ACCOUNT_UNKNOWN_LIVE',
  /**
   * cliAccount.remove：Nomi 之外还有 CLI 进程在用这个账号目录（data.pids）；可以带 stopExternal + stopPids（这批进程号）
   * 结束它们再删除。确认后进程范围变了也会再报这个错误，界面要按新的 pids 重新确认
   */
  'ACCOUNT_EXTERNAL_BUSY',
  /** project.*：项目不存在 */
  'PROJECT_NOT_FOUND',
  /** project.create / update：某个文件夹不能当项目目录（message 里是哪个、为什么） */
  'PROJECT_FOLDER_DENIED',
  /** fleet.closeIdle：要关的进程已经不是空闲的外部 agent */
  'FLEET_NOT_IDLE',
  /** harness.openTerminal：目录不符合工作目录规则（过宽、受保护、不存在） */
  'TERMINAL_CWD_DENIED',
  /** harness.openTerminal：本机找不到能打开的终端程序 */
  'TERMINAL_NOT_FOUND',
  /** fleet.closeIdle：没有权限结束它（Windows 上多半是在以管理员身份运行的终端里开的） */
  'FLEET_CLOSE_DENIED',
  /** fleet.closeIdle：其他原因结束不了（message 里是系统给的原因） */
  'FLEET_CLOSE_FAILED',
  /** fleet.closeIdle：这会儿读不到进程表，没法确认它此刻仍是那个空闲进程（没发任何信号，稍后再试） */
  'FLEET_CLOSE_UNVERIFIED',
  /** fleet.pause / resume：不能暂停或恢复（外部的、内核里跑的、没在跑、或已经是这个状态） */
  'FLEET_NOT_PAUSABLE',
  /** workspace.checkpoint*：目标工作目录不在已授权范围或项目文件夹内 */
  'CHECKPOINT_CWD_DENIED',
] as const satisfies readonly string[];

export type CodingProcedureName = keyof typeof codingProcedures & string;
export type CodingEventName = keyof typeof codingEvents & string;
