/**
 * 右上角的模式切换（参考 Cursor 的「Agents Window」）：
 * - Agents 模式（默认）：只有 Nomi，底座可以自由切换；Nomi 派出的 agent 也在这里看；
 * - CLI 模式：CLI 的图形界面（原来的工作台：左侧端点、独立 CLI 会话、本机历史）。
 * 按钮写「要去的模式」。只在本机装了 agent 时出现。
 * 在 Agents 模式时，独立 CLI 会话还在后台跑 / 等授权，按钮上带数量，免得错过；
 * 本机已有独立 CLI 会话的用户第一次进 Agents 模式时，浮出一次「CLI 会话在 CLI 模式里」。
 */
import { brand } from '@nomi-ai/types';
import { Icon, IconButton, t } from '@nomi-ai/ui';
import { IconArrowUpRight as ArrowUpRight, IconX as Close } from '@tabler/icons-react';
import React, { useMemo, useSyncExternalStore } from 'react';

import { useHarnessTabs } from '../../contexts/HarnessTabsContext';
import { useChatMode } from '../../hooks/useChatMode';
import { getUiModeHintSeen, setUiModeHintSeen, subscribeChatMode } from '../../services/chatPrefs';
import { standaloneActivity } from '../../services/uiModeRouting';

import styles from './index.module.css';

export const ModeSwitch: React.FC = () => {
  const { hasAgents, uiMode, setUiMode } = useChatMode();
  const hintSeen = useSyncExternalStore(subscribeChatMode, getUiModeHintSeen, () => true);
  const tabs = useHarnessTabs();
  const list = tabs.state?.tabs;
  const { standalone, busy, attention } = useMemo(() => standaloneActivity(list), [list]);

  if (!hasAgents) return null;
  const inAgents = uiMode === 'agents';
  const label = inAgents
    ? t('ui.foundation.mode-switch-to-cli')
    : t('ui.foundation.mode-switch-to-agents');
  const showBadge = inAgents && (busy > 0 || attention);
  const ariaLabel = showBadge
    ? t('ui.foundation.mode-switch-to-cli-busy', String(busy))
    : inAgents
      ? t('ui.foundation.mode-switch-to-cli-aria')
      : t('ui.foundation.mode-switch-to-agents-aria', brand.appName);
  const showHint = inAgents && !hintSeen && standalone > 0;

  return (
    <div className={styles.wrap}>
      <button
        type="button"
        className={styles.pill}
        data-mode={uiMode}
        aria-label={ariaLabel}
        data-testid="mode-switch"
        onClick={() => {
          if (showHint) setUiModeHintSeen();
          setUiMode(inAgents ? 'cli' : 'agents');
        }}
      >
        <span className={styles.modeDot} aria-hidden="true" />
        <span className={styles.label}>{label}</span>
        <Icon icon={ArrowUpRight} size={12} />
        {showBadge && (
          <span
            className={styles.badge}
            data-attention={attention || undefined}
            data-testid="mode-switch-badge"
          >
            {busy > 0 ? busy : ''}
          </span>
        )}
      </button>
      {showHint && (
        <div className={styles.hint} role="status" data-testid="mode-switch-hint">
          <span>{t('ui.foundation.mode-switch-hint')}</span>
          <IconButton
            size="sm"
            variant="ghost"
            className={styles.hintClose}
            label={t('ui.foundation.mode-switch-hint-dismiss')}
            icon={<Icon icon={Close} size={12} />}
            onClick={setUiModeHintSeen}
            data-testid="mode-switch-hint-close"
          />
        </div>
      )}
    </div>
  );
};
