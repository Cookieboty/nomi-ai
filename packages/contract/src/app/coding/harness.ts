import { z } from 'zod';

import type { ProcedureMap } from '../../contract';

import {
  ApprovePlanChoice,
  BackendModelCatalog,
  GeminiTrustResult,
  HarnessBackend,
  HarnessImageInput,
  HarnessSendReply,
  HarnessState,
  HarnessTabMessage,
  HarnessTabMeta,
  HarnessTabsState,
  PermissionMode,
  SlashDiscoveryResult,
  SlashExpansion,
  TabContext,
  TabSource,
} from './schemas';
import { byId, carry } from './shared';

export const PreviewResult = z.looseObject({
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

export const harnessSessionProcedures = {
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
    input: z.object({
      id: z.string(),
      on: z.boolean().nullable().optional(),
      tokens: z.number().int().positive().nullable().optional(),
    }),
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
} as const satisfies ProcedureMap;

export const harnessControlProcedures = {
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
