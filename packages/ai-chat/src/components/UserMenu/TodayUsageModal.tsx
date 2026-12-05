/**
 * 今日用量详情抽屉：从顶栏「个人信息 → 今日消耗」卡片点开，从右侧滑出。
 * 复用 ModalHostContext (mode: 'drawer') 与统一的头部「在设置中打开」「刷新」「关闭」布局；
 * 展示今日 4 项指标（含日预算进度）、按小时趋势柱状图、来源分布与模型排行 Top 5。
 */
import { Button, EmptyState, Modal, ModalHostContext, Tabs, t, type ModalHost } from '@nomi-ai/ui';
import { IconReceipt as ReceiptText, IconRefresh as RefreshCw } from '@tabler/icons-react';
import React, { useMemo, useState } from 'react';

import { usageClient, type UsageQueryResult, type UsageState } from '../../services/usageClient';
import { AppIcon } from '../AppIcons';
import { TrendChart, type TrendMetric } from '../UsagePanel/charts';
import {
  changePct,
  convert,
  formatMoney,
  formatPct,
  formatTokens,
  share,
} from '../UsagePanel/format';
import usageStyles from '../UsagePanel/index.module.css';
import { BreakdownList } from '../UsagePanel/Overview';
import { moneyOf, type Fx } from '../UsagePanel/shared';

import styles from './TodayUsageModal.module.css';

export interface TodayUsageModalProps {
  open: boolean;
  onClose: () => void;
  data: UsageQueryResult | null;
  state: UsageState | null;
  fx: Fx;
  onRefresh: () => Promise<void>;
  onOpenFull?: () => void;
}

export const TodayUsageModal: React.FC<TodayUsageModalProps> = ({
  open,
  onClose,
  data,
  state,
  fx,
  onRefresh,
  onOpenFull,
}) => {
  const [metric, setMetric] = useState<TrendMetric>('tokens');
  const [scanning, setScanning] = useState(false);

  const money = moneyOf(fx);
  const costOf = (usd: number) => convert(usd, fx.currency, fx.rate);

  const handleScan = async () => {
    setScanning(true);
    try {
      await usageClient.scan();
      await onRefresh();
    } finally {
      setScanning(false);
    }
  };

  const drawerHost = useMemo<ModalHost>(
    () => ({
      mode: 'drawer',
      onOpenSettings: onOpenFull
        ? () => {
            onClose();
            onOpenFull();
          }
        : undefined,
      actions: (
        <Button
          size="sm"
          variant="ghost"
          disabled={scanning}
          onClick={() => void handleScan()}
          aria-label={t('ui.usage-tools.rescan-local-logs')}
          data-testid="today-usage-refresh"
        >
          <AppIcon icon={RefreshCw} className={scanning ? usageStyles.spin : undefined} />
          {t('ui.knowledge-local.refresh')}
        </Button>
      ),
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [onOpenFull, onClose, scanning],
  );

  const s = data?.summary;
  const prev = data?.prev;
  const dailyBudget = state?.settings.dailyBudget ?? 0;
  const costInCur = s ? costOf(s.costUsd) : 0;
  const budgetPct =
    dailyBudget > 0 ? Math.min(100, Math.round((costInCur / dailyBudget) * 100)) : 0;

  const fmtTrend = (v: number) =>
    metric === 'tokens' ? formatTokens(v) : formatMoney(v / costOf(1), fx.currency, fx.rate);

  const deltaText = (cur: number, pre: number) => {
    const p = changePct(cur, pre);
    if (p == null) return t('ui.usage-tools.no-data-for-the-previous-period');
    return `${formatPct(p)} ${t('ui.usage-tools.vs-yesterday')}`;
  };

  return (
    <ModalHostContext.Provider value={drawerHost}>
      <Modal
        open={open}
        onClose={onClose}
        title={t('ui.usage-tools.today-usage-details')}
        drawerWidth={580}
        drawerStorageKey="nomi:drawer-width:today-usage"
        bodyClassName={styles.drawerBody}
        data-testid="today-usage-modal"
      >
        {!s || s.calls === 0 ? (
          <div className={styles.emptyWrap}>
            <EmptyState
              icon={ReceiptText}
              title={t('ui.usage-tools.no-usage-today')}
              description={t('ui.usage-tools.chat-with-nomi-or-use-a-coding-tool')}
              data-testid="today-usage-empty"
            />
          </div>
        ) : (
          <div className={styles.body}>
            <div className={styles.kpis}>
              <div className={styles.kpiCard} data-testid="today-kpi-cost">
                <div className={usageStyles.cardLabel}>{t('ui.usage-tools.estimated-cost')}</div>
                <div className={styles.kpiValue}>{money(s.costUsd)}</div>
                <div className={usageStyles.dim}>
                  {deltaText(s.costUsd, prev?.costUsd ?? 0)} · {t('ui.usage-tools.call-s', s.calls)}
                </div>
                {dailyBudget > 0 && (
                  <div className={usageStyles.budgetMiniWrap} data-testid="today-modal-budget">
                    <div className={usageStyles.budgetMiniBar} aria-hidden="true">
                      <i
                        style={{ width: `${Math.max(2, budgetPct)}%` }}
                        data-over={budgetPct >= 100 || undefined}
                      />
                    </div>
                    <span className={usageStyles.dim}>
                      {t(
                        'ui.usage-tools.today-budget-progress',
                        money(s.costUsd),
                        formatMoney(dailyBudget / costOf(1), fx.currency, fx.rate),
                      )}
                    </span>
                  </div>
                )}
              </div>
              <div className={styles.kpiCard} data-testid="today-kpi-total">
                <div className={usageStyles.cardLabel}>{t('ui.usage-tools.total-tokens')}</div>
                <div className={styles.kpiValue}>{formatTokens(s.total)}</div>
                <div className={usageStyles.dim}>{deltaText(s.total, prev?.total ?? 0)}</div>
              </div>
              <div className={styles.kpiCard} data-testid="today-kpi-input">
                <div className={usageStyles.cardLabel}>{t('ui.usage-tools.input-tokens')}</div>
                <div className={styles.kpiValue}>{formatTokens(s.input)}</div>
                <div className={usageStyles.dim}>
                  {s.cacheHitRate != null
                    ? t('ui.usage-tools.cache-hit-rate', share(s.cacheHitRate, 1))
                    : deltaText(s.input, prev?.input ?? 0)}
                </div>
              </div>
              <div className={styles.kpiCard} data-testid="today-kpi-output">
                <div className={usageStyles.cardLabel}>{t('ui.usage-tools.output-tokens')}</div>
                <div className={styles.kpiValue}>{formatTokens(s.output)}</div>
                <div className={usageStyles.dim}>{deltaText(s.output, prev?.output ?? 0)}</div>
              </div>
            </div>

            <section className={usageStyles.panel} data-testid="today-usage-trend">
              <header className={usageStyles.panelHead}>
                <h3>{t('ui.usage-tools.today-hourly-trend')}</h3>
                <Tabs
                  className={usageStyles.tabsSm}
                  value={metric}
                  onChange={setMetric}
                  aria-label={t('ui.usage-tools.trend-metric')}
                  items={[
                    { value: 'tokens', label: 'Token' },
                    { value: 'cost', label: t('ui.usage-tools.cost') },
                  ]}
                />
              </header>
              <TrendChart
                points={data.series}
                bucket="hour"
                metric={metric}
                fmt={fmtTrend}
                costOf={costOf}
              />
            </section>

            <div className={styles.sections}>
              <section className={usageStyles.panel} data-testid="today-usage-sources">
                <header className={usageStyles.panelHead}>
                  <h3>{t('ui.usage-tools.today-by-source')}</h3>
                </header>
                <BreakdownList rows={data.bySource} by="source" fx={fx} />
              </section>
              <section className={usageStyles.panel} data-testid="today-usage-models">
                <header className={usageStyles.panelHead}>
                  <h3>{t('ui.usage-tools.today-top-models')}</h3>
                </header>
                <BreakdownList rows={data.byModel} by="model" fx={fx} limit={5} />
              </section>
            </div>
          </div>
        )}
      </Modal>
    </ModalHostContext.Provider>
  );
};
