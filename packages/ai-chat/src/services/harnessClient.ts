import type { BuiltinCliId } from '@nomi-ai/cli-catalog';
import type { ReasoningEffort } from '@nomi-ai/types';
import { t } from '@nomi-ai/ui';

import type { PermissionMode } from '../utils/permissionModes';

import { api, hasTransport } from './api';
import { clearModelSwitch, noteModelSwitch } from './modelSwitchTip';

export type HarnessBackend = 'nomi' | BuiltinCliId;

export interface HarnessState {
  backend: HarnessBackend;
  cwd: string;
  cliSessionId: string | null;
  busy: boolean;
  toolsDisabled: boolean;
  /** 主标签（Nomi 对话）的权限模式 */
  permissionMode?: PermissionMode;
  bins: Record<string, string | null>;
}

export type HarnessTabStatus = 'idle' | 'queued' | 'running' | 'error';

/** 由 Nomi 委派开的标签（docs/development/coding-agents.md） */
export interface HarnessDelegation {
  by: 'nomi';
  /** 派出它的 Nomi 工具调用 id */
  callId?: string;
  goal: string;
  /** 持续任务开的标签（后台委派 = 任务）：停止、审批经任务走 */
  taskId?: string;
  /** 该标签复用前曾承载过的历史工具调用 id / 任务 id */
  prevCallIds?: string[];
  prevTaskIds?: string[];
  takenOver?: boolean;
  approvals: { asked: number; denied: number; timedOut: number };
}

/** Nomi 委派出去的标签：只在 Nomi 里看（对话里的子任务卡片、任务页），不进侧栏与 agent 的标签计数 */
export const isNomiDelegated = (tab: { delegation?: HarnessDelegation }): boolean =>
  tab.delegation?.by === 'nomi';

/** 沙箱挡下、等用户授权的一项（内核标签状态，不落盘） */
export interface SandboxPendingItem {
  id: string;
  /** category：按类别读写；read：读这一个密钥文件；folder / file：写入；protected：受保护文件夹（只能去设置里取消保护） */
  kind: 'category' | 'read' | 'folder' | 'file' | 'protected';
  value: string;
  op: 'read' | 'write';
  path: string;
  at: number;
}

export type SandboxChoice = 'session' | 'always' | 'deny';

export interface HarnessTabMeta {
  id: string;
  title: string;
  /** 沙箱挡下、等授权的项 */
  sandboxPending?: SandboxPendingItem[];
  /** 由 Nomi 委派开的标签 */
  delegation?: HarnessDelegation;
  backend: HarnessBackend;
  /** 工作目录：项目的主文件夹（委派开的 worktree 标签是 worktree） */
  cwd: string;
  /** 标签所在的项目 */
  projectId?: string;
  cliSessionId: string | null;
  status: HarnessTabStatus;
  unread: number;
  /**
   * 刚刚成功跑完一轮（侧栏行首的「已完成」点）。进这个会话就清除；
   * 失败 / 取消不会留，切换轮次时由下一次完成覆盖。
   */
  finished?: boolean;
  createdAt: number;
  updatedAt: number;
  lastError?: string;
  /** agent 进程因空闲被回收；下一条消息会自动续接会话 */
  dormant?: boolean;
  /** 换工作目录 / 分叉后，下一条消息会连同这么多条之前的对话一起发给新会话 */
  carriedMessages?: number;
  /** 权限模式（主进程已按后端降级）；「完全放开」不跨重启保留 */
  permissionMode?: PermissionMode;
  /**
   * 标签的来源（docs/development/gateway.md）：官方账号 / 第三方（经网关）；缺省 = 官方。
   * 切换走 setTabSource，规则由主进程执行（空标签直接切；官方 → 第三方续接；第三方 → 官方带上下文新开）。
   */
  source?: TabSource;
  /** 官方来源下用哪个官方账号；null / 缺省 = 跟随默认账号（docs/development/coding-agents.md） */
  accountId?: string | null;
  /**
   * 标签级模型覆盖。官方来源：CLI 的模型 id，null/缺省 = 沿用 CLI 默认模型（进程级参数注入，不改全局配置）；
   * 第三方来源：网关的 `供应商/模型`，null = 会话上次用的模型（lastServedRef），没有时用这个 CLI
   * 在「模型」页分配的默认模型。
   */
  modelOverride?: string | null;
  /** 第三方来源下这个会话最近一次成功一轮用的模型 `供应商/模型`（主进程记录） */
  lastServedRef?: string;
  /** 标签级思考深度覆盖（仅推理模型）；null = 沿用 CLI 默认档位 */
  reasoningEffort?: string | null;
  /** 第三方模型的上下文选择：只对记下的模型生效；null / 缺省 = 跟随模型默认 */
  longContext?: { model: string; on: boolean; tokens?: number } | null;
  /** 仍在运行的后台子代理 / 后台任务数 */
  background?: number;
  /** 仍在运行的后台子代理；stoppable = 可以单独停止（Claude） */
  backgroundAgents?: Array<{ id: string; label?: string; startedAt: number; stoppable: boolean }>;
  /**
   * 接着某个子代理自己的会话往下说的标签（子任务侧栏里直接对一个已结束的 Claude Code 子代理说话时开的）：
   * 来源标签 + 派出它的调用 + 子代理 id
   */
  subagentOf?: { tabId: string; callId?: string; agentId?: string };
}

export interface HarnessTabsState {
  tabs: HarnessTabMeta[];
  activeTabId: string;
  running: number;
  queued: number;
  /** 新标签默认权限模式（不会是「完全放开」） */
  defaultPermissionMode?: PermissionMode;
  /** Codex 在自动改文件档允许联网 */
  codexNetwork?: boolean;
  /**
   * 「全部自动」（默认开）：新标签与 Nomi 委派的 agent 默认完全放开，
   * Nomi 对话工作区里的文件操作不确认（命令始终确认）；关掉后回到逐项询问
   */
  autoApprove?: boolean;
  /** 命令自动审核；缺省 = 开（只在关掉时出现） */
  aiReview?: boolean;
  /** Nomi 工作区文件操作免确认；缺省 = 跟随 autoApprove（只在单独设过时出现） */
  nomiAutoApprove?: boolean;
  /** agent 的系统沙箱：on / off（用户关了）/ unsupported（当前平台不支持） */
  sandbox?: 'on' | 'off' | 'unsupported';
}

export interface HarnessImageInput {
  mime: string;
  data: string;
  width?: number;
  height?: number;
  thumb?: string;
  source?: string;
  /** 原图存进素材库后的 chat-asset 地址（气泡预览用） */
  url?: string;
}

export interface HarnessTabMessage {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  /** 用户附图缩略图 */
  images?: Array<{
    thumb: string;
    width: number;
    height: number;
    source?: string;
    url?: string;
    name?: string;
    path?: string;
    unavailable?: boolean;
  }>;
  timestamp: number;
  error?: boolean;
  tools?: string[];
  /** 本轮工具调用 / 思考的结构化轨迹 */
  trace?: HarnessTraceEvent[];
  /** 助手正文里后一段消息的起始下标 */
  textBreaks?: number[];
  durationMs?: number;
  usage?: HarnessUsage;
  /** 产生这条助手消息的模型（主进程在一轮结束时记下；旧消息没有） */
  model?: string;
  /** 上游实际返回的模型（和请求的不是同一个时才有） */
  responseModel?: string;
  stopped?: true;
  /** CLI 自发的一轮（后台子代理完成后主代理的跟进） */
  origin?: 'background';
  /** Gemini 不信任这个文件夹（错误卡片上提供「信任此文件夹」） */
  geminiTrust?: { folder: string; broad?: boolean };
}

export interface HarnessUsage {
  inputTokens?: number;
  outputTokens?: number;
  cacheReadTokens?: number;
  cacheWriteTokens?: number;
  thoughtTokens?: number;
  totalTokens?: number;
  costUsd?: number;
  durationMs?: number;
  /**
   * 当前上下文占用：这一轮**最后一次**模型请求的全部输入（含缓存读 / 写）+ 该次输出。
   * 上面几项是整轮累计（计费口径），一轮里多次请求时远大于真实上下文；CLI 给了逐请求用量才有此值。
   */
  contextTokens?: number;
  /** CLI 上报的模型上下文窗口（如 Claude modelUsage.contextWindow），优先于前端经验表 */
  contextWindow?: number;
  /** CLI 实际使用的主模型（标签没指定模型时据此查窗口经验表） */
  model?: string;
  /** 上游响应里的模型名（和请求的不是同一个时才有） */
  responseModel?: string;
  /** 仅 Nomi 对话：隐私模式在这一轮发给第三方供应商的内容里隐藏了几个密钥（含历史消息里的） */
  redacted?: number;
  /**
   * 仅渲染端：从 CLI 会话记录算出的分项（加起来等于 contextTokens，见主进程 transcriptContext.ts）。
   * 有它时上下文环直接用，不再按 Nomi 落盘的消息估算。
   */
  breakdown?: ContextBreakdown;
}

/** 消息里的附图缩略图 */
export type HarnessMessageImage = NonNullable<HarnessTabMessage['images']>[number];

/** harness.messageAgent 的结果 */
export interface MessageAgentResult {
  ok: boolean;
  via?: 'steer' | 'start' | 'fork' | 'resume' | string;
  reason?: 'busy' | 'running' | 'unsupported' | 'not_found' | 'empty' | 'error' | string;
  message?: string;
  tabId?: string;
}

export type PlanEntryStatus = 'pending' | 'in_progress' | 'completed' | 'failed' | 'skipped';
export type PlanEntryPriority = 'high' | 'medium' | 'low';

export interface PlanEntry {
  content: string;
  status: PlanEntryStatus;
  priority?: PlanEntryPriority;
}

/** 工具调用 / 思考事件（主进程 stampEvent 带 at 时间戳；detail 为调用 id，codex 为命令行） */
export type HarnessTraceEvent =
  | {
      type: 'tool';
      name: string;
      status: 'start' | 'done' | 'error';
      title?: string;
      detail?: string;
      id?: string;
      input?: string;
      output?: string;
      parentId?: string;
      at?: number;
      endedAt?: number;
      /** 事件发生时助手正文的字符下标 */
      textAt?: number;
    }
  /** 思考；parentId = 子代理的思考（主时间线不画，子任务侧栏里显示） */
  | {
      type: 'thinking';
      text: string;
      parentId?: string;
      at?: number;
      endedAt?: number;
      textAt?: number;
    }
  /** 一轮进行中用户插入的消息（已交给 CLI / Nomi，下一步取走），按 textAt 显示在回复中间 */
  | { type: 'interject'; text: string; at?: number; textAt?: number }
  /** 结构化执行计划（ACP sessionUpdate: plan / plan_update） */
  | {
      type: 'plan';
      planId?: string;
      entries: PlanEntry[];
      markdown?: string;
      uri?: string;
      at?: number;
      textAt?: number;
    }
  /** 子代理（Task / Agent）自己说的话，parentId 是派生它的调用；主时间线不画，子任务侧栏里是它的正文 */
  | {
      type: 'agent-text';
      text: string;
      parentId: string;
      /** 正文条目 id（有逐字增量的 CLI 才有）：到了完整正文就丢掉这一条的增量 */
      itemId?: string;
      at?: number;
      textAt?: number;
    }
  /** 用户在子任务侧栏里直接对子代理说的话（不经主代理）；子代理的会话里是一条用户消息 */
  | {
      type: 'agent-input';
      text: string;
      parentId: string;
      images?: HarnessMessageImage[];
      at?: number;
      textAt?: number;
    };

/** 子代理正文的逐字增量（只实时推送，不落盘；完整正文到了就换成 agent-text） */
export interface AgentTextDelta {
  type: 'agent-text-delta';
  text: string;
  parentId: string;
  itemId: string;
}

export interface AcpPermissionOption {
  id: string;
  kind?: string;
  name?: string;
}

export interface AcpSlashCommand {
  name: string;
  description?: string;
  hint?: string;
}

export interface AcpSessionSummary {
  sessionId: string;
  cwd?: string;
  title?: string;
  updatedAt?: number | string;
}

export type HarnessLiveEvent =
  | { tabId: string; type: 'text-delta' | 'text'; text: string }
  | ({ tabId: string } & Extract<HarnessTraceEvent, { type: 'tool' }>)
  | ({ tabId: string } & Extract<HarnessTraceEvent, { type: 'thinking' }>)
  | ({ tabId: string } & Extract<HarnessTraceEvent, { type: 'interject' }>)
  | ({ tabId: string } & Extract<HarnessTraceEvent, { type: 'plan' }>)
  | { tabId: string; type: 'plan-removed'; planId?: string }
  | ({ tabId: string } & Extract<HarnessTraceEvent, { type: 'agent-text' }>)
  | ({ tabId: string } & Extract<HarnessTraceEvent, { type: 'agent-input' }>)
  | ({ tabId: string } & AgentTextDelta)
  | {
      tabId: string;
      type: 'status';
      kind: 'retry' | 'reconnect' | 'compact' | 'clear' | 'blocked' | 'working';
      text?: string;
      attempt?: number;
      max?: number;
    }
  /** 某个动作被权限系统拒了（自动模式校验不了 / 策略拒绝）；不然这类拒绝会整个消失 */
  | { tabId: string; type: 'permission-denied'; tool: string; code?: string; reason?: string }
  /** 会话级提示（Claude / ACP 会话提示） */
  | { tabId: string; type: 'notice'; tag: string; text: string }
  /** ACP 推送的可用斜杠命令列表 */
  | { tabId: string; type: 'commands'; commands: AcpSlashCommand[] }
  /** 一轮进行中的实时上下文占用（每次主线程请求 / 压缩后）；null = 压缩了但大小未知 */
  | { tabId: string; type: 'context'; tokens: number | null; model?: string; window?: number }
  | { tabId: string; type: 'done'; text: string; sessionId?: string; usage?: HarnessUsage }
  | { tabId: string; type: 'error'; message: string }
  | {
      tabId: string;
      type: 'permission';
      id: string;
      summary: string;
      toolUseId?: string;
      /** 发起请求的子代理（描述）；主代理自己的请求没有 */
      agent?: string;
      /** 超时自动拒绝的时间点（ms） */
      expiresAt?: number;
      /** ExitPlanMode / 按此方案执行（PR3） */
      kind?: 'tool' | 'approve-plan';
      toolName?: string;
      /** ACP 协议的多选项权限 */
      options?: AcpPermissionOption[];
    }
  | ({ tabId: string } & LiveAgentEvent)
  | {
      tabId: string;
      type: 'permission-resolved';
      id: string;
      reason: 'allowed' | 'denied' | 'timeout';
    };

/** 子代理生命周期（主进程统一的 agent 事件，见 docs/development/coding-agents.md） */
export interface LiveAgentEvent {
  type: 'agent';
  op: 'start' | 'progress' | 'end';
  id: string;
  callId?: string;
  label?: string;
  agentType?: string;
  background?: boolean;
  status?: 'running' | 'completed' | 'failed' | 'stopped';
  progress?: string;
  summary?: string;
  usage?: { toolUses?: number; tokens?: number; durationMs?: number };
}

export const MAIN_TAB_ID = 'main';

/** CLI 标签的来源：本机登录（沿用终端配置）/ 官方账号（Nomi 托管目录）/ 第三方（经网关） */
export type TabSource = 'local' | 'official' | 'thirdParty';

/** 思考深度档位：与主进程共用 @nomi-ai/types 里的唯一定义 */
export type { ReasoningEffort };

/** 从 CLI 读到的可选模型 */
export interface ModelCatalogModel {
  /** 传给 CLI 的模型值 */
  id: string;
  label?: string;
  description?: string;
  /** CLI 声明支持思考深度 */
  reasoning: boolean;
  efforts: ReasoningEffort[];
  /** CLI 对该模型的默认档位（仅显示） */
  defaultEffort?: ReasoningEffort;
  /** 能不能看图：CLI / 网关明确说了才有（Codex input_modalities、网关模型的 vision）；没有 = 不知道 */
  vision?: boolean;
}
/** 主进程从 CLI 读到的模型目录（不写死） */
export interface BackendModelCatalog {
  backend: HarnessBackend;
  models: ModelCatalogModel[];
  /** 不传模型参数时 CLI 实际使用的模型（CLI 能告诉我们时才有） */
  defaultModel: ModelCatalogModel | null;
  /** CLI 返回的原生安全模式 id；缺省时由兼容层提供默认集合。 */
  permissionModes?: string[];
  /** 读取失败的原因（此时 models 为空） */
  error?: string;
  /** 刷新失败时的警告（此时 models 仍保留后端未过期的有效缓存） */
  refreshError?: string;
  /** 目录来自第三方（网关的模型，id 是 `供应商/模型`；没有思考深度） */
  provider?: { id: string; name: string };
}

export interface HarnessSendResult {
  text: string;
  sessionId: string | null;
  /** 本轮轨迹 / 耗时 / 用量（主进程 sendTab 填充） */
  trace?: HarnessTraceEvent[];
  durationMs?: number;
  usage?: HarnessUsage;
}

/** 没有契约传输（浏览器预览 / 测试）时调用失败；契约错误换成普通 Error（只保留文案，与原 IPC 一致） */
async function call<T>(run: () => Promise<unknown>): Promise<T> {
  if (!hasTransport())
    throw new Error(t('ui.mascot-theme.coding-agent-harness-requires-the-desktop-app'));
  try {
    return (await run()) as T;
  } catch (e) {
    throw e instanceof Error ? new Error(e.message) : e;
  }
}

/** 订阅主进程推送；没有契约传输时不订阅 */
function on(subscribe: () => () => void): () => void {
  return hasTransport() ? subscribe() : () => undefined;
}

const MODEL_CATALOG_CACHE_KEY = '__nomiHarnessModelCatalogCache';
const MODEL_CATALOG_FRESH_MS = 60_000;

interface ModelCatalogCacheEntry {
  at: number;
  catalog: BackendModelCatalog | null;
}

interface ModelCatalogCacheStore {
  entries: Map<string, ModelCatalogCacheEntry>;
  inflight: Map<string, Promise<BackendModelCatalog | null>>;
}

function getModelCatalogStore(): ModelCatalogCacheStore {
  const g = globalThis as unknown as Record<string, ModelCatalogCacheStore | undefined>;
  return (g[MODEL_CATALOG_CACHE_KEY] ??= {
    entries: new Map<string, ModelCatalogCacheEntry>(),
    inflight: new Map<string, Promise<BackendModelCatalog | null>>(),
  });
}

function modelCatalogCacheKey(backend: string, source?: TabSource): string {
  return `${backend}|${source ?? ''}`;
}

export function clearModelCatalogCache(): void {
  const s = getModelCatalogStore();
  s.entries.clear();
  s.inflight.clear();
}

function readModelCatalogCache(
  backend: HarnessBackend,
  source?: TabSource,
): BackendModelCatalog | null | undefined {
  const entry = getModelCatalogStore().entries.get(modelCatalogCacheKey(backend, source));
  return entry ? entry.catalog : undefined;
}

function isModelCatalogFresh(backend: HarnessBackend, source?: TabSource): boolean {
  if (source === 'thirdParty') return false;
  const entry = getModelCatalogStore().entries.get(modelCatalogCacheKey(backend, source));
  if (!entry) return false;
  if (entry.catalog && (entry.catalog.error || entry.catalog.refreshError)) return false;
  return Date.now() - entry.at < MODEL_CATALOG_FRESH_MS;
}

function fetchModelCatalogCached(
  backend: HarnessBackend,
  opts: { refresh?: boolean; source?: TabSource } = {},
): Promise<BackendModelCatalog | null> {
  const store = getModelCatalogStore();
  const key = modelCatalogCacheKey(backend, opts.source);
  if (!opts.refresh && opts.source !== 'thirdParty') {
    const entry = store.entries.get(key);
    if (
      entry &&
      Date.now() - entry.at < MODEL_CATALOG_FRESH_MS &&
      (!entry.catalog || (!entry.catalog.error && !entry.catalog.refreshError))
    ) {
      return Promise.resolve(entry.catalog);
    }
    const pending = store.inflight.get(key);
    if (pending) return pending;
  }
  const req = call<BackendModelCatalog | null>(() =>
    api.harness.modelCatalog({ backend, refresh: opts.refresh, source: opts.source }),
  ).then(
    (res) => {
      if (store.inflight.get(key) === req) store.inflight.delete(key);
      if (res && res.error) {
        store.entries.delete(key);
      } else if (!res || !res.refreshError) {
        store.entries.set(key, { at: Date.now(), catalog: res ?? null });
      }
      return res ?? null;
    },
    (err) => {
      if (store.inflight.get(key) === req) store.inflight.delete(key);
      throw err;
    },
  );
  if (!opts.refresh) {
    store.inflight.set(key, req);
  }
  return req;
}

/** 斜杠命令 / skill / 插件的只读发现结果（主进程只读文件名与 frontmatter；见 cli/slashDiscovery） */
export interface SlashDiscoveryEntry {
  id: string;
  name: string;
  kind: 'command' | 'skill' | 'agent' | 'plugin' | 'mcp';
  scope: 'project' | 'user' | 'plugin' | 'bundled';
  description: string;
  argumentHint?: string;
  userInvocable: boolean;
  plugin?: string;
  /** 相对项目 / 用户目录的位置，用于展示（不含绝对路径） */
  where: string;
  transport?: string;
}
export interface SlashDiscoveryResult {
  backend: string;
  entries: SlashDiscoveryEntry[];
  supported: boolean;
}
export interface SlashExpansion {
  text: string;
  /** 模板里含 !`cmd` 动态注入：Nomi 不执行，原样保留并提示 */
  shellInjection: boolean;
}
/** 只要改动规模（会话详情）：status 原文与相对 HEAD 的增删行，不带整份 diff */
export interface GitSummaryResult {
  ok: boolean;
  status: string;
  added: number;
  removed: number;
  error?: string;
}

export interface GitDiffResult {
  ok: boolean;
  status: string;
  stat: string;
  diff: string;
  /** 暂存区相对 HEAD（`git diff --cached`）；右栏「已暂存」分组用 */
  staged?: string;
  /** 工作区相对暂存区（`git diff`）；右栏「未暂存」分组用 */
  unstaged?: string;
  truncated: boolean;
  /** 每个文件的增删行数（`git diff --numstat`，不受 diff 文本上限影响）；老版本主进程没有 */
  numstat?: { head: GitNumstat; staged: GitNumstat; unstaged: GitNumstat };
  /** 仓库根目录（项目里多个文件夹同属一个仓库时合成一段） */
  gitRoot?: string;
  error?: string;
}
export type GitNumstat = Record<string, { added: number; removed: number }>;

/** 右栏「改动」写操作的失败原因（主进程 cli/gitOps.ts） */
export type GitOpCode =
  | 'busy'
  | 'invalid'
  | 'auth'
  | 'diverged'
  | 'rejected'
  | 'dirty'
  | 'hook'
  | 'nothing'
  | 'detached'
  | 'no-remote'
  | 'no-upstream'
  | 'mismatch'
  | 'moved'
  | 'pushed'
  | 'no-model'
  | 'timeout'
  | 'exists'
  | 'error';

/** 本地分支（分支切换下拉用）：按最近提交倒序；游离 HEAD 时 current 为 null */
export interface GitBranchList {
  current: string | null;
  detached?: string;
  branches: string[];
}

export interface GitOpResult {
  ok: boolean;
  code?: GitOpCode;
  /** git 的原始输出（截到最后 8 KB） */
  output?: string;
  /** 提交：新提交的完整 sha */
  sha?: string;
  /** 生成的提交信息 */
  message?: string;
  /** 放弃改动：存改动的 stash（撤销时原样传回） */
  stashes?: string[];
}

export interface GitSyncStatus {
  branch: string | null;
  detached?: string;
  /** 上游分支（如 origin/feat/x） */
  upstream?: string;
  ahead: number;
  behind: number;
  remotes: string[];
  /** 没有上游时推送会用的远端 */
  pushRemote?: string;
}

export interface GitWorktree {
  path: string;
  branch?: string;
  head?: string;
  detached?: boolean;
  /** 主工作区 */
  main?: boolean;
  /** 查询用的 cwd 所在的 worktree */
  current?: boolean;
  /** Nomi 委派任务的隔离目录（.nomi-delegate/<id>） */
  delegate?: boolean;
  locked?: boolean;
  prunable?: boolean;
}

export interface GitWorktreeList {
  /** cwd 是附属 worktree */
  linked: boolean;
  worktrees: GitWorktree[];
}
export interface ContextBreakdown {
  /** 系统提示（没有 toolDefs / memory 时也含工具定义与记忆：CLI 会话记录分不出来） */
  system: number;
  /** 工具定义（Nomi 对话由内核分开计） */
  toolDefs?: number;
  /** 长期记忆（Nomi 对话由内核分开计） */
  memory?: number;
  user: number;
  assistant: number;
  tools: number;
  thinking: number;
}

export interface WorkspaceFileResult {
  ok: boolean;
  path?: string;
  rel?: string;
  content?: string;
  truncated?: boolean;
  binary?: boolean;
  size?: number;
  mtimeMs?: number;
  error?: string;
  code?: 'outside' | 'not-found' | 'is-dir' | 'too-large' | 'io' | 'invalid' | 'not-git';
}

export interface WorkspaceTreeNode {
  kind: 'file' | 'dir';
  name: string;
  path: string;
  /** 被 .gitignore 忽略（仍展示，置灰） */
  ignored?: boolean;
  children?: WorkspaceTreeNode[];
}

export interface WorkspaceTreeResult {
  ok: boolean;
  entries?: WorkspaceTreeNode[];
  error?: string;
  code?: WorkspaceFileResult['code'];
}

export const harnessClient = {
  available: () => hasTransport(),
  state: () => call<HarnessState>(() => api.harness.state()),
  slashDiscover: (backend: string, cwd: string) =>
    call<SlashDiscoveryResult>(() => api.harness.slashDiscover({ backend, cwd })),
  slashExpand: (backend: string, cwd: string, id: string, args: string) =>
    call<SlashExpansion | null>(() => api.harness.slashExpand({ backend, cwd, id, args })),
  gitDiff: (cwd: string) => call<GitDiffResult>(() => api.harness.gitDiff({ cwd })),
  /** 一个文件夹下直接子目录各自是 git 仓库（一个目录放了多个项目）时列出来：右栏按这些子仓库分段 */
  gitRepos: (cwd: string) =>
    call<unknown>(() => api.harness.gitRepos({ cwd })).then((r) =>
      Array.isArray(r) ? r.filter((x): x is string => typeof x === 'string' && !!x) : [],
    ),
  /** 只取文件数与增删行（两条 git 命令），不取整份 diff */
  gitSummary: (cwd: string) => call<GitSummaryResult>(() => api.harness.gitSummary({ cwd })),
  /** 当前分支（只读，对话顶栏用）；不是 git 仓库时 null */
  gitBranch: (cwd: string) =>
    call<{ branch: string | null; detached?: string } | null>(() => api.harness.gitBranch({ cwd })),
  /** 分支、上游、ahead / behind；不是 git 仓库时 null */
  gitBranches: (cwd: string) => call<GitBranchList | null>(() => api.harness.gitBranches({ cwd })),
  /** 切到已有分支，或 create 时从当前 HEAD 新建并切过去 */
  gitCheckout: (cwd: string, branch: string, create = false) =>
    call<GitOpResult>(() => api.harness.gitCheckout({ cwd, branch, create })),
  gitSyncStatus: (cwd: string) =>
    call<GitSyncStatus | null>(() => api.harness.gitSyncStatus({ cwd })),
  /** 路径都相对 cwd（同 git status） */
  gitStage: (cwd: string, paths: string[]) =>
    call<GitOpResult>(() => api.harness.gitStage({ cwd, paths })),
  gitUnstage: (cwd: string, paths: string[]) =>
    call<GitOpResult>(() => api.harness.gitUnstage({ cwd, paths })),
  /** 给了 paths 就先暂存它们再提交，否则只提交已暂存的 */
  gitCommit: (cwd: string, message: string, paths?: string[]) =>
    call<GitOpResult>(() => api.harness.gitCommit({ cwd, message, paths: paths ?? null })),
  gitCommitUndo: (cwd: string, sha: string) =>
    call<GitOpResult>(() => api.harness.gitCommitUndo({ cwd, sha })),
  gitFetch: (cwd: string) => call<GitOpResult>(() => api.harness.gitFetch({ cwd })),
  gitPull: (cwd: string) => call<GitOpResult>(() => api.harness.gitPull({ cwd })),
  gitPush: (cwd: string) => call<GitOpResult>(() => api.harness.gitPush({ cwd })),
  /** 辅助模型根据要提交的 diff 写提交信息；paths 同 gitCommit */
  gitSuggestMessage: (cwd: string, paths?: string[]) =>
    call<GitOpResult>(() => api.harness.gitSuggestMessage({ cwd, paths: paths ?? null })),
  /** 放弃未暂存的改动（存进 stash，可撤销） */
  gitDiscard: (cwd: string, paths: string[]) =>
    call<GitOpResult>(() => api.harness.gitDiscard({ cwd, paths })),
  gitDiscardUndo: (cwd: string, stashes: string[]) =>
    call<GitOpResult>(() => api.harness.gitDiscardUndo({ cwd, stashes })),
  /** 同一仓库的 worktree；列出来的目录之后也能传给上面这些接口 */
  /**
   * 在 cwd 打开终端（快捷键「在终端打开当前项目」）。不经 call()：调用方要按错误码区分
   * TERMINAL_CWD_DENIED（目录不认）与 TERMINAL_NOT_FOUND（找不到终端）
   */
  openTerminal: (cwd: string) => api.harness.openTerminal({ cwd }),
  gitWorktrees: (cwd: string) =>
    call<GitWorktreeList | null>(() => api.harness.gitWorktrees({ cwd })),
  workspaceRead: (cwd: string, filePath: string) =>
    call<WorkspaceFileResult>(() => api.harness.workspaceRead({ cwd, path: filePath })),
  workspaceWrite: (cwd: string, filePath: string, content: string) =>
    call<WorkspaceFileResult>(() => api.harness.workspaceWrite({ cwd, path: filePath, content })),
  workspaceDelete: (cwd: string, filePath: string) =>
    call<WorkspaceFileResult>(() => api.harness.workspaceDelete({ cwd, path: filePath })),
  workspaceGitCheckout: (cwd: string, filePath: string) =>
    call<WorkspaceFileResult>(() => api.harness.workspaceGitCheckout({ cwd, path: filePath })),
  workspaceList: (cwd: string) =>
    call<WorkspaceTreeResult>(() => api.harness.workspaceList({ cwd })),
  /** Claude 标签：从 CLI 自己的会话记录读当前上下文（最近一次请求 / 压缩后），没有时 null */
  tabContext: (tabId: string) =>
    call<{
      contextTokens: number;
      model?: string;
      compacted?: boolean;
      breakdown?: ContextBreakdown;
    } | null>(() => api.harness.tabContext({ id: tabId })),
  onChanged: (fn: (s: HarnessState) => void) =>
    on(() => api.on('harness.changed', (p) => fn(p as unknown as HarnessState))),
  /** 逐条实时事件：主进程只发按帧合批的 onEvents，这里保留签名（不会触发） */
  onEvent:
    (_fn: (e: unknown) => void): (() => void) =>
    () =>
      undefined,
  /** 主进程按帧合批后的实时事件（相邻 text-delta 已拼接） */
  onEvents: (fn: (batch: unknown[]) => void) =>
    on(() =>
      api.on('harness.events', (p) => {
        if (Array.isArray(p)) fn(p);
      }),
    ),
  tabs: () => call<HarnessTabsState>(() => api.harness.tabs()),
  createTab: (o: {
    backend: HarnessBackend;
    /** 在哪个项目里开；不给 = 默认目录 */
    projectId?: string;
    title?: string;
    messages?: HarnessTabMessage[];
  }) => call<HarnessTabMeta>(() => api.harness.tabCreate(o as never)),
  seedTabMessages: (id: string, messages: HarnessTabMessage[]) =>
    call<HarnessTabMeta>(() => api.harness.tabSeed({ id, messages: messages as never })),
  closeTab: (id: string) => call<HarnessTabsState>(() => api.harness.tabClose({ id })),
  renameTab: (id: string, title: string) =>
    call<HarnessTabMeta>(() => api.harness.tabRename({ id, title })),
  /** Smart title write: host only applies while autoTitlePending; null if gated/missing. */
  applyAutoTitle: (id: string, title: string) =>
    call<HarnessTabMeta | null>(() => api.harness.tabApplyAutoTitle({ id, title })),
  /** 切换标签权限模式；「完全放开」必须带 confirmed（界面先弹确认框）。degraded = 后端不支持、已降级 */
  /** expect：「完全放开」确认时的标签后端 / 目录；主进程核对不一致则拒绝（确认不能漂移到别处） */
  setTabPermissionMode: (
    id: string,
    mode: PermissionMode,
    opts: { confirmed?: boolean; expect?: { backend: HarnessBackend; cwd: string } } = {},
  ) =>
    call<HarnessTabMeta & { degraded?: boolean }>(() =>
      api.harness.tabPermissionMode({ id, mode, confirmed: opts.confirmed, expect: opts.expect }),
    ),
  setPermissionDefaults: (o: {
    defaultPermissionMode?: PermissionMode;
    codexNetwork?: boolean;
    autoApprove?: boolean;
    aiReview?: boolean;
    nomiAutoApprove?: boolean;
  }) => call<HarnessTabsState>(() => api.harness.permissionDefaults(o)),
  /**
   * 模型目录：官方来源从 CLI 读（主进程缓存），第三方来源（source: 'thirdParty'）是网关里能给 agent 用的模型；
   * 不支持切换模型的后端返回 null；refresh 强制重读
   */
  cachedModelCatalog: (backend: HarnessBackend, opts: { source?: TabSource } = {}) =>
    readModelCatalogCache(backend, opts.source),
  isModelCatalogFresh: (backend: HarnessBackend, opts: { source?: TabSource } = {}) =>
    isModelCatalogFresh(backend, opts.source),
  modelCatalog: (backend: HarnessBackend, opts: { refresh?: boolean; source?: TabSource } = {}) =>
    fetchModelCatalogCached(backend, opts),
  /** 切换标签来源；第三方时 model 是网关的 `供应商/模型`（省略 = 这个 CLI 分配的默认模型）；官方时可带 accountId */
  setTabSource: (id: string, source: TabSource, model?: string, accountId?: string | null) =>
    call<HarnessTabMeta>(() =>
      api.harness.tabSource({
        id,
        source,
        ...(model ? { model } : {}),
        ...(accountId !== undefined ? { accountId } : {}),
      }),
    ).then((tab) => {
      // 换来源同时选了模型：同样是会话中途换模型
      if (model) noteModelSwitch(id, model);
      return tab;
    }),
  /** 设置标签模型覆盖；传空串清除（沿用 CLI 默认模型），非推理模型会同步清除思考深度 */
  /** expectSource：选模型时看到的目录来源；主进程发现标签来源已变就拒绝（#83） */
  setTabModel: (id: string, model: string, opts: { expectSource?: TabSource } = {}) =>
    call<HarnessTabMeta>(() =>
      api.harness.tabModel({ id, model, expectSource: opts.expectSource }),
    ).then((tab) => {
      noteModelSwitch(id, model);
      return tab;
    }),
  /** 设置标签思考深度；传 null 清除（沿用 CLI 默认档位） */
  setTabEffort: (id: string, effort: ReasoningEffort | null) =>
    call<HarnessTabMeta>(() => api.harness.tabEffort({ id, effort })),
  /** 第三方标签开 / 关长上下文与精确上下文窗口（null = 跟随模型默认）：下一条消息起按新窗口重启进程，对话保留 */
  setTabLongContext: (id: string, on: boolean | null, tokens?: number | null) =>
    call<HarnessTabMeta>(() =>
      api.harness.tabLongContext(tokens !== undefined ? { id, on, tokens } : { id, on }),
    ),
  /** 官方标签换账号（null = 跟随默认账号）：只重启这个标签，下一条消息起生效 */
  setTabAccount: (id: string, accountId: string | null) =>
    call<HarnessTabMeta>(() => api.harness.tabAccount({ id, accountId })),
  activateTab: (id: string) => call<HarnessTabsState>(() => api.harness.tabActivate({ id })),
  setTabBackend: (id: string, b: HarnessBackend) =>
    call<HarnessTabMeta>(() => api.harness.tabBackend({ id, backend: b })),
  /** 把标签换到另一个项目（null = 不用项目）；工作目录换成主文件夹、开新会话，carry = 带上前文 */
  setTabProject: (id: string, projectId: string | null, opts: { carry?: boolean } = {}) =>
    call<HarnessTabMeta>(() => api.harness.tabProject({ id, projectId, carry: opts.carry })),
  clearTabCarry: (id: string) => call<HarnessTabMeta>(() => api.harness.tabCarryClear({ id })),
  /** 删掉这条用户消息及之后的全部消息并丢弃 CLI 会话（重试 / 编辑前）；返回截断后的消息 */
  rewindTab: (id: string, messageId: string) =>
    call<HarnessTabMessage[]>(() => api.harness.tabRewind({ id, messageId })),
  /** 原生文件夹选择器（不绑定标签）；取消返回 null */
  pickDir: (defaultPath?: string) =>
    call<string | null>(() => api.harness.pickDir({ defaultPath })),
  recentCwds: () => call<string[]>(() => api.harness.recentCwds()),
  tabMessages: (id: string) => call<HarnessTabMessage[]>(() => api.harness.tabMessages({ id })),
  sendTab: (id: string, prompt: string, images?: HarnessImageInput[]) => {
    clearModelSwitch(id);
    return call<HarnessSendResult>(() =>
      api.harness.tabSend({ id, prompt, images: images as never }),
    );
  },
  cancelTab: (id: string) => call<boolean>(() => api.harness.tabCancel({ id })),
  /** 一轮进行中插入用户消息；没有进行中的轮次 / 后端不支持时 false（改为排队） */
  steerTab: (id: string, text: string) =>
    call<boolean>(() => api.harness.tabSteer({ id, text })).catch(() => false),
  /** 单独停止一个后台子代理（Claude stop_task）；不支持时返回 false */
  stopAgent: (tabId: string, agentId: string) =>
    call<boolean>(() => api.harness.stopAgent({ id: tabId, agentId })),
  /**
   * 子任务侧栏里直接对一个 CLI 子代理说话（不经主代理）。reason：busy（在跑，等它这一步结束再发）/
   * running（还在跑，结束后才能接着它的会话说）/ unsupported（这个 CLI 没有直接通道，改由主代理转达）/
   * not_found / empty / error。tabId：接着这个子代理自己会话的关联标签。
   */
  messageAgent: (input: {
    id: string;
    callId?: string;
    agentId?: string;
    text: string;
    images?: HarnessImageInput[];
    mode?: 'steer' | 'queue';
  }) =>
    call<MessageAgentResult>(() =>
      api.harness.messageAgent({ ...input, images: input.images as never }),
    ),
  /**
   * 用户确认后，把这条错误消息记录的文件夹（只此一个）加入 Gemini 的受信任文件夹列表。
   * 文件夹由主进程按消息查出，界面不传路径。
   */
  trustGeminiFolder: (tabId: string, messageId: string) =>
    call<{ folder: string; file: string; previous: string | null }>(() =>
      api.harness.geminiTrustFolder({ tabId, messageId, confirmed: true }),
    ),
  /** 允许/拒绝工具权限请求；approvePlan 用于 PR3「批准计划」三选一 */
  /** 回答沙箱挡下的授权请求：本会话允许 / 始终允许 / 不允许 */
  sandboxReply: (tabId: string, requestId: string, choice: SandboxChoice) =>
    call<boolean>(() => api.harness.sandboxReply({ tabId, requestId, choice })),
  checkpointStatus: (input: {
    scopeId: string;
    turnId: string;
    cwd?: string;
    projectId?: string;
  }) =>
    call<{ available: boolean; changedCount: number; files: string[] }>(() =>
      api.workspace.checkpointStatus(input),
    ),
  checkpointRestore: (input: {
    scopeId: string;
    turnId: string;
    cwd?: string;
    projectId?: string;
  }) =>
    call<{ ok: boolean; restoredCount: number; error?: string }>(() =>
      api.workspace.checkpointRestore(input),
    ),
  replyPermission: (
    tabId: string,
    requestId: string,
    allow: boolean,
    opts?: { approvePlan?: 'acceptEdits' | 'manual' | 'deny'; optionId?: string },
  ) =>
    call<boolean>(() =>
      api.harness.replyPermission({
        tabId,
        requestId,
        allow,
        approvePlan: opts?.approvePlan,
        ...(opts?.optionId ? { optionId: opts.optionId } : {}),
      }),
    ),
  tabCommands: (tabId: string) =>
    call<{ commands: AcpSlashCommand[] }>(() => api.harness.tabCommands({ tabId })),
  listAcpSessions: (input: { backend: string; cwd: string; cursor?: string }) =>
    call<{ sessions: AcpSessionSummary[]; nextCursor?: string }>(() =>
      api.harness.listAcpSessions(input),
    ),
  /** PR3：批准计划卡（批准并自动改文件 / 批准并逐项确认 / 继续修改） */
  replyApprovePlan: (tabId: string, requestId: string, choice: 'acceptEdits' | 'manual' | 'deny') =>
    call<boolean>(() => api.harness.replyApprovePlan({ tabId, requestId, choice })),
  onTabs: (fn: (s: HarnessTabsState) => void) =>
    on(() => api.on('harness.tabsChanged', (p) => fn(p as unknown as HarnessTabsState))),
  /** updated：已有的一条消息更新了（子代理在来源标签空闲时接着跑，轨迹追加进派出它的那条消息） */
  onTabMessage: (
    fn: (e: { tabId: string; message: HarnessTabMessage; updated?: boolean }) => void,
  ) =>
    on(() =>
      api.on('harness.tabMessage', (p) =>
        fn(p as unknown as { tabId: string; message: HarnessTabMessage; updated?: boolean }),
      ),
    ),
};
