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

import { cliAccountProcedures, cliProcedures, cliUpdateProcedures } from './coding/cli';
import { agentsProcedures, delegateProcedures, fleetProcedures } from './coding/fleet';
import { harnessControlProcedures, harnessSessionProcedures } from './coding/harness';
import { harnessWorkspaceProcedures } from './coding/harnessWorkspace';
import { historyProcedures, projectProcedures, workspaceProcedures } from './coding/projectHistory';
import {
  CliRegistrySnapshot,
  CliUpdateEvent,
  DelegateResult,
  FleetState,
  HarnessLiveEvent,
  HarnessState,
  HarnessTabMessage,
  HarnessTabsState,
  LoginEvent,
  Project,
} from './coding/schemas';
import { CliLauncherSettings } from './coding/shared';

export const codingProcedures = {
  ...projectProcedures,
  ...harnessSessionProcedures,
  ...harnessWorkspaceProcedures,
  ...harnessControlProcedures,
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
