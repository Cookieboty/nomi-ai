import { z } from 'zod';

import type { ProcedureMap } from '../../contract';

import {
  CliAccount,
  CliEnvironment,
  CliInstallInfo,
  CliInstallPlan,
  CliInstallScope,
  CliJob,
  CliNetworkState,
  CliRegistrySnapshot,
  CliRunResult,
  LoginEvent,
} from './schemas';
import { byId, CliLauncherSettings, cliKind } from './shared';

export const cliProcedures = {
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

export const cliAccountProcedures = {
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

export const cliUpdateProcedures = {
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
