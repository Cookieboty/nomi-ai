/**
 * Agents 与账号页内嵌订阅额度块：
 * 挂在当前默认活跃账号（OfficialAccounts）或本机已登录工具（CliLocalAuthCard）下方，
 * 让用户在账号页登录/切换默认账号后直接看到剩余额度并可单工具刷新。
 */
import { Badge, Button, t } from '@nomi-ai/ui';
import {
  IconGauge as Gauge,
  IconLoader2 as LoaderCircle,
  IconRefresh as RefreshCw,
  IconAlertTriangle as TriangleAlert,
} from '@tabler/icons-react';
import React from 'react';

import { isQuotaTool, useToolQuota } from '../../hooks/useToolQuota';
import { USAGE_SOURCE_LABEL, usageClient } from '../../services/usageClient';
import { localOnly } from '../../utils/cliCaps';
import { AppIcon } from '../AppIcons';
import { relTime } from '../CodingMonitor';
import { ORIGIN_LABEL } from '../UsagePanel/quotaNote';
import { QuotaWindowList } from '../UsagePanel/QuotaWindows';

import styles from './index.module.css';

export const InlineAccountQuota: React.FC<{ kind: string }> = ({ kind }) => {
  const available = isQuotaTool(kind) && usageClient.available();
  const { rows, cards, now, refreshTool } = useToolQuota({ poll: false });
  if (!available) return null;

  const entry = rows?.find((r) => r.id === kind) ?? null;
  if (!entry || entry.status === 'api' || entry.auth === 'api') return null;

  const cardState = cards[kind] ?? { phase: 'idle', note: null, refreshedAt: null };
  const loading = cardState.phase === 'loading';
  const nameKey = USAGE_SOURCE_LABEL[kind];
  const name = nameKey ? t(nameKey) : entry.label;
  const isLocal = localOnly(kind);

  return (
    <div
      className={styles.inlineQuota}
      data-testid={`account-inline-quota-${kind}`}
      data-phase={cardState.phase}
    >
      <div className={styles.inlineQuotaHead}>
        <div className={styles.inlineQuotaTitle}>
          <AppIcon icon={Gauge} size={13} />
          <span>{t('ui.usage-tools.subscription-quota')}</span>
          {entry.plan ? (
            <Badge tone="neutral">{entry.plan}</Badge>
          ) : isLocal ? (
            <Badge tone="neutral">{t('ui.models.runner-picker-local-label')}</Badge>
          ) : null}
          {entry.origin && (
            <span className={styles.inlineQuotaDim}>{t(ORIGIN_LABEL[entry.origin])}</span>
          )}
        </div>
        <Button
          size="sm"
          variant="ghost"
          disabled={loading}
          onClick={() => isQuotaTool(kind) && void refreshTool(kind)}
          aria-label={t('ui.usage-tools.refresh-quota', name)}
          data-testid={`account-inline-quota-refresh-${kind}`}
        >
          <AppIcon
            icon={loading ? LoaderCircle : RefreshCw}
            size={13}
            className={loading ? styles.spin : undefined}
          />
          {loading ? t('ui.chat-settings.refreshing') : t('ui.knowledge-local.refresh')}
        </Button>
      </div>

      {entry.status === 'ok' && entry.windows.length > 0 ? (
        <QuotaWindowList
          windows={entry.windows}
          now={now}
          label={t('ui.usage-tools.quota-windows', name)}
        />
      ) : (
        <span className={styles.inlineQuotaDim}>
          {t('ui.usage-tools.no-usable-quota-returned-yet')}
        </span>
      )}

      {(loading || cardState.note || entry.updatedAt) && (
        <div className={styles.inlineQuotaFoot}>
          {loading ? (
            <span className={styles.inlineQuotaDim}>{t('ui.usage-tools.refreshing')}</span>
          ) : cardState.note ? (
            <span
              className={
                cardState.note.tone === 'err' ? styles.inlineQuotaErr : styles.inlineQuotaDim
              }
            >
              {cardState.note.tone === 'err' && <AppIcon icon={TriangleAlert} size={12} />}{' '}
              {cardState.note.text}
            </span>
          ) : (
            <span />
          )}
          {entry.updatedAt && (
            <span className={styles.inlineQuotaDim}>
              {t('ui.usage-tools.updated', relTime(entry.updatedAt, now))}
            </span>
          )}
        </div>
      )}
    </div>
  );
};
