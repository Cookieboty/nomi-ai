/**
 * 用量与分析 · 主面板：
 * - 支持受控（由外层 SettingsView 的一级 Tab 驱动：概览 / 订阅额度 / 用量明细 / 定价与预算）
 *   和非受控（独立渲染测试时自管理标签）；
 * - 顶部单行紧凑工具条：已检测工具提示 + 时间范围 + 币种切换 + 刷新。
 * - 「定价与预算」内用轻量下划线子标签切换「预算与隐私 / 价格与模型数据」。
 */
import { Button, EmptyState, ErrorState, Notice, Skeleton, Tabs, Tooltip, t } from '@nomi-ai/ui';
import {
  IconActivity as Activity,
  IconCoins as Coins,
  IconRefresh as RefreshCw,
  IconTerminal2 as Terminal2,
} from '@tabler/icons-react';
import React, { useCallback, useEffect, useMemo, useState } from 'react';

import {
  USAGE_SOURCE_LABEL,
  usageClient,
  type UsageHeatDay,
  type UsageQueryResult,
  type UsageRangeId,
  type UsageSettings,
  type UsageState,
} from '../../services/usageClient';
import { AppIcon } from '../AppIcons';

import { Budget } from './Budget';
import { Details, type DetailRange } from './Details';
import { listSep } from './format';
import styles from './index.module.css';
import { Overview } from './Overview';
import { Pricing } from './Pricing';
import { QuotaCard } from './Quota';
import type { Fx } from './shared';

export type UsagePanelTab = 'overview' | 'quota' | 'details' | 'config';
export type ConfigSubTab = 'budget' | 'pricing';

export const UsagePanel: React.FC<{
  /** 受控一级标签（传入时由外层 SectionPage 负责切换，不再渲染内层第二排胶囊标签） */
  activeTab?: UsagePanelTab;
  onTabChange?: (tab: UsagePanelTab) => void;
  configSubTab?: ConfigSubTab;
  onConfigSubTab?: (sub: ConfigSubTab) => void;
  /** 跳到「模型质量 → 请求明细」 */
  onOpenRequests?: () => void;
  /** 跳到「模型与 Agents → Agents 与账号」并选中对应 Agent */
  onOpenAgentAccount?: (kind: string) => void;
}> = ({
  activeTab,
  onTabChange,
  configSubTab,
  onConfigSubTab,
  onOpenRequests,
  onOpenAgentAccount,
}) => {
  const controlled = activeTab !== undefined;
  const [innerTab, setInnerTab] = useState<UsagePanelTab>('overview');
  const [innerConfigSub, setInnerConfigSub] = useState<ConfigSubTab>('budget');
  const tab = activeTab ?? innerTab;
  const setTab = (next: UsagePanelTab) => {
    if (onTabChange) onTabChange(next);
    if (!controlled) setInnerTab(next);
  };
  const cfgSub = configSubTab ?? innerConfigSub;
  const setCfgSub = (next: ConfigSubTab) => {
    if (onConfigSubTab) onConfigSubTab(next);
    if (configSubTab === undefined) setInnerConfigSub(next);
  };

  const [range, setRange] = useState<UsageRangeId>('7d');
  const [state, setState] = useState<UsageState | null>(null);
  const [data, setData] = useState<UsageQueryResult | null>(null);
  const [heat, setHeat] = useState<{ days: UsageHeatDay[]; today: string } | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [scanning, setScanning] = useState(false);
  const [detailRange, setDetailRange] = useState<DetailRange>({ kind: 'preset', id: '7d' });

  const refresh = useCallback(
    () =>
      Promise.all([usageClient.state(), usageClient.query(range), usageClient.heatmap()])
        .then(([s, q, h]) => {
          setState(s);
          setData(q);
          setHeat(h);
          setErr(null);
        })
        .catch((e: unknown) => setErr(e instanceof Error ? e.message : String(e))),
    [range],
  );

  useEffect(() => {
    if (!usageClient.available()) return;
    void refresh();
    return usageClient.onChanged(() => void refresh());
  }, [refresh]);

  const scan = async () => {
    setScanning(true);
    try {
      await usageClient.scan();
      await refresh();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setScanning(false);
    }
  };

  const fx: Fx = useMemo(
    () => ({
      currency: state?.settings.currency ?? 'USD',
      rate: state?.settings.cnyPerUsd ?? 7.2,
    }),
    [state?.settings.currency, state?.settings.cnyPerUsd],
  );

  if (!usageClient.available())
    return (
      <section className={styles.root} data-testid="settings-usage">
        <EmptyState
          icon={Coins}
          title={t('ui.usage-tools.usage-statistics-are-only-available-in-the-desktop')}
          description={t('ui.usage-tools.token-usage-and-cost-statistics-rely-on-the')}
        />
      </section>
    );

  const setSettings = (s: UsageSettings) => setState((p) => (p ? { ...p, settings: s } : p));
  const setCurrency = (c: 'USD' | 'CNY') =>
    void usageClient
      .setSettings({ currency: c })
      .then(setSettings)
      .catch((e: unknown) => setErr(e instanceof Error ? e.message : String(e)));

  const detectedNames = state?.detected.map((s) => t(USAGE_SOURCE_LABEL[s] ?? s)) ?? [];

  return (
    <section className={styles.root} data-testid="settings-usage">
      {!controlled && (
        <div className={styles.head}>
          <Tabs<UsagePanelTab>
            aria-label={t('ui.usage-tools.usage-sections')}
            value={tab}
            onChange={setTab}
            items={[
              { value: 'overview', label: t('ui.usage-tools.overview') },
              { value: 'quota', label: t('ui.usage-tools.subscription-quota') },
              { value: 'details', label: t('ui.usage-tools.usage-details') },
              { value: 'config', label: t('ui.usage-tools.pricing-and-budget') },
            ]}
          />
        </div>
      )}

      <header className={styles.toolbar}>
        {detectedNames.length > 0 && (
          <Tooltip
            content={t('ui.usage-tools.detected-local-tools', detectedNames.join(listSep()))}
          >
            <span className={styles.detectedChip} data-testid="usage-detected">
              <AppIcon icon={Terminal2} size={13} />
              <span>{t('ui.usage-tools.detected-tools-count', detectedNames.length)}</span>
              <span className={styles.detectedNames}>{detectedNames.join(listSep())}</span>
            </span>
          </Tooltip>
        )}
        <span className={styles.grow} />
        {(tab === 'overview' || tab === 'quota') && (
          <Tabs<UsageRangeId>
            aria-label={t('ui.usage-tools.statistics-time-range')}
            value={range}
            onChange={setRange}
            items={[
              { value: 'today', label: t('ui.usage-tools.today') },
              { value: '7d', label: t('ui.usage-tools.7-days') },
              { value: '30d', label: t('ui.usage-tools.30-days') },
              { value: '90d', label: t('ui.usage-tools.90-days') },
            ]}
          />
        )}
        <Tabs<'USD' | 'CNY'>
          aria-label={t('ui.usage-tools.currency')}
          value={fx.currency}
          onChange={setCurrency}
          items={[
            { value: 'USD', label: 'USD' },
            { value: 'CNY', label: 'CNY' },
          ]}
        />
        {onOpenRequests && (
          <Button
            size="sm"
            variant="ghost"
            onClick={onOpenRequests}
            data-testid="usage-open-requests"
            title={t('ui.model-quality.gateway-request-success-rate-latency-and-per-request')}
          >
            <AppIcon icon={Activity} />
            {t('ui.model-quality.recent-requests-model-quality')}
          </Button>
        )}
        <Button
          size="sm"
          onClick={() => void scan()}
          disabled={scanning}
          data-testid="usage-scan"
          aria-label={t('ui.usage-tools.rescan-local-logs')}
        >
          <AppIcon icon={RefreshCw} />
          {t('ui.knowledge-local.refresh')}
        </Button>
      </header>

      {state?.persist?.degraded && (
        <Notice tone="warning" data-testid="usage-persist-degraded">
          {t(
            'ui.usage-tools.usage-records-can-t-be-written-to-disk',
            String(state.persist.pendingRecords),
          )}
        </Notice>
      )}

      {err && !state ? (
        <ErrorState detail={err} onRetry={() => void refresh()} />
      ) : !state || !data ? (
        <div className={styles.loading} role="status">
          <Skeleton height={92} />
          <Skeleton height={200} />
        </div>
      ) : (
        <>
          {!state.settings.enabled && (
            <Notice tone="warning" data-testid="usage-disabled">
              {t('ui.usage-tools.usage-statistics-are-off-new-calls-are-not')}
            </Notice>
          )}
          {err && <p className={styles.err}>{err}</p>}
          {tab === 'overview' && (
            <Overview
              state={state}
              data={data}
              heat={heat}
              fx={fx}
              onPricing={() => {
                setCfgSub('pricing');
                setTab('config');
              }}
              onOpenQuota={() => setTab('quota')}
              onScan={() => void scan()}
              onDay={(date) => {
                setDetailRange({ kind: 'day', date });
                setTab('details');
              }}
            />
          )}
          {tab === 'quota' && (
            <QuotaCard
              usageBySource={data.bySource}
              rangeId={range}
              fx={fx}
              onOpenAgentAccount={onOpenAgentAccount}
            />
          )}
          {tab === 'details' && <Details fx={fx} range={detailRange} onRange={setDetailRange} />}
          {tab === 'config' && (
            <div className={styles.stack} data-testid="usage-config">
              <Tabs<ConfigSubTab>
                variant="underline"
                aria-label={t('ui.usage-tools.pricing-and-budget')}
                value={cfgSub}
                onChange={setCfgSub}
                items={[
                  { value: 'budget', label: t('ui.usage-tools.budget-and-privacy') },
                  { value: 'pricing', label: t('ui.usage-tools.pricing') },
                ]}
              />
              {cfgSub === 'budget' ? (
                <Budget
                  state={state}
                  onSettings={setSettings}
                  onCleared={(s) => {
                    setState(s);
                    void refresh();
                  }}
                />
              ) : (
                <Pricing
                  state={state}
                  unpriced={data.summary.unpriced}
                  onSettings={setSettings}
                  onState={(s) => {
                    setState(s);
                    void refresh();
                  }}
                />
              )}
            </div>
          )}
        </>
      )}
    </section>
  );
};

export default UsagePanel;
