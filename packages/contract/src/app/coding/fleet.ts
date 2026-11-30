import { z } from 'zod';

import type { ProcedureMap } from '../../contract';

import {
  AgentWatchSettings,
  AgentWatchSettingsPatch,
  AgentWatchState,
  DelegateResult,
  DelegateSettings,
  DelegateSettingsView,
  FleetPolicyMode,
  FleetState,
  TabSource,
} from './schemas';

export const delegateProcedures = {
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

export const agentsProcedures = {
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

export const fleetProcedures = {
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
