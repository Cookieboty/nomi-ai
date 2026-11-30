/**
 * 看板空态的「派出」：
 * - 「派出 Nomi」：写下要做什么，交给 Nomi 作为后台任务，由 Nomi 自己调度（需要时再派出 CLI agent）。
 *   Agents 模式与 CLI 模式都有，是主按钮。
 * - 直接开某个 CLI（目录里排在前面的两个：Claude Code、Codex）：只在 CLI 模式下有，开的是独立 CLI 会话。
 * 名字来自清单，不在这里写死 id 名单。
 */
import { BUILTIN_CLI_ORDER, cliName, type BuiltinCliId } from '@nomi-ai/cli-catalog';
import { brand } from '@nomi-ai/types';
import { Button, t } from '@nomi-ai/ui';
import React from 'react';

import styles from './index.module.css';

/** 看板空态（CLI 模式）和引导页共用的两个助手 */
export const DISPATCH_CLIS: readonly BuiltinCliId[] = BUILTIN_CLI_ORDER.slice(0, 2);

export type DispatchBackend = (typeof DISPATCH_CLIS)[number];

export const DispatchCli: React.FC<{
  /** 派出 Nomi（后台任务） */
  onDispatchNomi?: () => void;
  /** 只在 CLI 模式下传：直接开一个独立 CLI 会话 */
  onDispatch?: (backend: DispatchBackend) => void;
}> = ({ onDispatchNomi, onDispatch }) => (
  <div
    className={styles.row}
    role="group"
    aria-label={t(
      onDispatch ? 'ui.cli-monitor.fleet-dispatch' : 'ui.cli-monitor.fleet-dispatch-agents',
      brand.appName,
    )}
    data-testid="fleet-dispatch"
  >
    {onDispatchNomi && (
      <Button size="sm" variant="primary" data-testid="dispatch-nomi" onClick={onDispatchNomi}>
        {t('ui.cli-monitor.fleet-dispatch-one', brand.appName)}
      </Button>
    )}
    {onDispatch &&
      DISPATCH_CLIS.map((id, i) => (
        <Button
          key={id}
          size="sm"
          variant={!onDispatchNomi && i === 0 ? 'primary' : 'secondary'}
          data-testid={`dispatch-cli-${id}`}
          onClick={() => onDispatch(id)}
        >
          {t('ui.cli-monitor.fleet-dispatch-one', cliName(id))}
        </Button>
      ))}
  </div>
);
