import { Badge, Button, EmptyState, Notice, Tabs, Tooltip, t } from '@nomi-ai/ui';
import {
  IconChevronRight as ChevronRight,
  IconGauge as Gauge,
  IconInfoCircle as Info,
  IconLoader2 as LoaderCircle,
  IconReceipt as ReceiptText,
  IconRefresh as RefreshCw,
  IconAlertTriangle as TriangleAlert,
} from '@tabler/icons-react';
import React, { useMemo, useState } from 'react';

import { useActiveCliAccounts, type ActiveCliAccountInfo } from '../../hooks/useActiveCliAccounts';
import { isQuotaTool, useToolQuota } from '../../hooks/useToolQuota';
import { isCliKind } from '../../services/cliSource';
import {
  USAGE_SOURCE_LABEL,
  type UsageBreakdownRow,
  type UsageHeatDay,
  type UsageQuotaEntry,
  type UsageQueryResult,
  type UsageState,
} from '../../services/usageClient';
import { localOnly } from '../../utils/cliCaps';
import { AppIcon } from '../AppIcons';

import { Heatmap, Sparkline, TrendChart, type TrendMetric } from './charts';
import {
  changePct,
  convert,
  formatInt,
  formatMoney,
  formatPct,
  formatTokens,
  listSep,
  quotaWindowShort,
  share,
} from './format';
import styles from './index.module.css';
import { compactResetShort, isSignedInSubscriptionEntry } from './quotaHelpers';
import { quotaRemainingPct, quotaTone } from './QuotaWindows';
import { CostCell, SourceIcon, moneyOf, type Fx } from './shared';

interface Props {
  state: UsageState;
  data: UsageQueryResult | null;
  heat: { days: UsageHeatDay[]; today: string } | null;
  fx: Fx;
  onPricing: () => void;
  onOpenQuota?: () => void;
  onDay: (day: string) => void;
  onScan: () => void;
}

const Delta: React.FC<{ cur: number; prev: number; vs: string }> = ({ cur, prev, vs }) => {
  const p = changePct(cur, prev);
  if (p == null)
    return (
      <span className={styles.dim}>{t('ui.usage-tools.no-data-for-the-previous-period')}</span>
    );
  return (
    <span className={p > 0 ? styles.up : p < 0 ? styles.down : styles.dim}>
      {formatPct(p)} <span className={styles.dim}>{vs}</span>
    </span>
  );
};

export const BreakdownList: React.FC<{
  rows: UsageBreakdownRow[];
  by: 'source' | 'provider' | 'model';
  fx: Fx;
  limit?: number;
  rankBy?: 'tokens' | 'cost';
}> = ({ rows, by, fx, limit, rankBy = 'tokens' }) => {
  const sorted = useMemo(() => {
    const r = [...rows].sort((a, b) =>
      rankBy === 'cost'
        ? Number(a.hasUnpriced) - Number(b.hasUnpriced) || b.costUsd - a.costUsd
        : b.tokens - a.tokens,
    );
    return limit ? r.slice(0, limit) : r;
  }, [rows, limit, rankBy]);
  const totalTokens = rows.reduce((s, r) => s + r.tokens, 0);
  const totalCost = rows.reduce((s, r) => s + r.costUsd, 0);
  const useCost = rankBy === 'cost' && totalCost > 0;
  return (
    <ul className={styles.rows} data-testid={`usage-breakdown-${by}`}>
      {sorted.map((r, i) => {
        const frac = useCost ? r.costUsd / totalCost : totalTokens > 0 ? r.tokens / totalTokens : 0;
        return (
          <li key={r.key} className={styles.row}>
            <div className={styles.rowHead}>
              {by === 'model' && <span className={styles.rank}>{i + 1}</span>}
              {by === 'source' && <SourceIcon source={r.key} />}
              <span className={styles.rowName} title={r.key}>
                {by === 'source' ? t(USAGE_SOURCE_LABEL[r.key] ?? r.key) : r.key}
              </span>
              <span className={styles.rowNum}>{formatTokens(r.tokens)}</span>
              <span className={styles.rowShare}>{share(r.tokens, totalTokens)}</span>
              <span className={styles.rowCost}>
                {by === 'model' ? (
                  <CostCell usd={r.hasUnpriced ? null : r.costUsd} fx={fx} />
                ) : (
                  <>
                    <CostCell usd={r.hasUnpriced && r.costUsd === 0 ? null : r.costUsd} fx={fx} />
                    {r.hasUnpriced && r.costUsd > 0 && (
                      <Tooltip
                        content={t('ui.usage-tools.includes-unpriced-models-cost-is-incomplete')}
                      >
                        <span
                          className={styles.warnMark}
                          aria-label={t(
                            'ui.usage-tools.includes-unpriced-models-cost-is-incomplete',
                          )}
                        >
                          *
                        </span>
                      </Tooltip>
                    )}
                  </>
                )}
              </span>
            </div>
            <div className={styles.bar} aria-hidden>
              <i style={{ width: `${Math.max(frac > 0 ? 1 : 0, frac * 100)}%` }} />
            </div>
          </li>
        );
      })}
    </ul>
  );
};

const OverviewQuotaItem: React.FC<{
  entry: UsageQuotaEntry;
  account?: ActiveCliAccountInfo;
  now: number;
  loading: boolean;
  onRefresh: () => void;
}> = ({ entry: e, account, now, loading, onRefresh }) => {
  const k = USAGE_SOURCE_LABEL[e.id];
  const name = k ? t(k) : e.label;
  const refreshable = isQuotaTool(e.id);
  const windows = e.status === 'ok' ? e.windows.filter((w) => !w.expired).slice(0, 4) : [];
  const plan = e.plan || account?.plan;
  const showLocalBadge = !plan && isCliKind(e.id) && localOnly(e.id);
  const showAccount =
    account?.label && account.label.trim().toLowerCase() !== name.trim().toLowerCase();

  return (
    <div className={styles.quotaMiniCard} data-testid={`usage-overview-quota-${e.id}`}>
      <div className={styles.quotaMiniHead}>
        <SourceIcon source={e.id} size={15} />
        <b className={styles.quotaMiniName}>{name}</b>
        {plan ? (
          <Badge tone="neutral">{plan}</Badge>
        ) : showLocalBadge ? (
          <Badge tone="neutral">{t('ui.models.runner-picker-local-label')}</Badge>
        ) : null}
        <span className={styles.grow} />
        {refreshable && (
          <button
            type="button"
            className={styles.miniRefreshBtn}
            disabled={loading}
            onClick={onRefresh}
            aria-label={t('ui.usage-tools.refresh-quota', name)}
            data-testid={`usage-overview-quota-refresh-${e.id}`}
          >
            <AppIcon
              icon={loading ? LoaderCircle : RefreshCw}
              size={13}
              className={loading ? styles.spin : undefined}
            />
          </button>
        )}
      </div>
      {showAccount && <div className={styles.quotaMiniAccount}>{account.label}</div>}
      {windows.length > 0 ? (
        <ul className={styles.quotaMiniRows}>
          {windows.map((w) => {
            const usedPct = Math.round(w.usedPercent);
            const remPct = quotaRemainingPct(w.usedPercent);
            return (
              <li key={w.id} className={styles.quotaMiniRow}>
                <div className={styles.quotaMiniMeta}>
                  <span className={styles.quotaMiniWin}>
                    {quotaWindowShort(w.id, w.windowMinutes)}
                  </span>
                  {w.resetAt ? (
                    <span className={styles.dim}>{compactResetShort(w.resetAt, now)}</span>
                  ) : null}
                  <span className={styles.quotaMiniPct}>
                    {t('ui.usage-tools.remaining', remPct)}
                  </span>
                </div>
                <div className={`${styles.bar} ${quotaTone(usedPct)}`} aria-hidden="true">
                  <i style={{ width: remPct <= 0 ? '0%' : `${Math.max(2, remPct)}%` }} />
                </div>
              </li>
            );
          })}
        </ul>
      ) : (
        <span className={styles.dim}>
          {e.status === 'ok'
            ? t('ui.usage-tools.window-reset-updates-after-next-use')
            : t('ui.usage-tools.no-usable-quota-returned-yet')}
        </span>
      )}
    </div>
  );
};

/** 概览首屏「订阅额度速览带」：只读本机缓存，只显示已登录的订阅账号 */
const OverviewQuotaStrip: React.FC<{ onOpenQuota?: () => void }> = ({ onOpenQuota }) => {
  const { rows, cards, now, refreshTool } = useToolQuota({ poll: false });
  const activeAccounts = useActiveCliAccounts();
  const subEntries = useMemo(() => (rows ?? []).filter(isSignedInSubscriptionEntry), [rows]);
  if (subEntries.length === 0) return null;

  return (
    <section className={styles.panel} data-testid="usage-overview-quota">
      <header className={styles.panelHead}>
        <AppIcon icon={Gauge} size={15} />
        <h3>{t('ui.usage-tools.subscription-quota')}</h3>
        {onOpenQuota && (
          <Button
            size="sm"
            variant="ghost"
            onClick={onOpenQuota}
            data-testid="usage-overview-quota-all"
          >
            {t('ui.usage-tools.view-all-quotas')}
            <AppIcon icon={ChevronRight} size={14} />
          </Button>
        )}
      </header>
      <div className={styles.quotaStripGrid}>
        {subEntries.map((e) => (
          <OverviewQuotaItem
            key={e.id}
            entry={e}
            account={activeAccounts[e.id]}
            now={now}
            loading={cards[e.id]?.phase === 'loading'}
            onRefresh={() => isQuotaTool(e.id) && void refreshTool(e.id)}
          />
        ))}
      </div>
    </section>
  );
};

export const Overview: React.FC<Props> = ({
  state,
  data,
  heat,
  fx,
  onPricing,
  onOpenQuota,
  onDay,
  onScan,
}) => {
  const [metric, setMetric] = useState<TrendMetric>('tokens');
  const [heatMetric, setHeatMetric] = useState<TrendMetric>('tokens');
  const [dist, setDist] = useState<'source' | 'provider'>('source');
  const [rankBy, setRankBy] = useState<'tokens' | 'cost'>('tokens');
  const [pick, setPick] = useState<string | null>(null);
  const money = moneyOf(fx);
  const costOf = (usd: number) => convert(usd, fx.currency, fx.rate);

  if (!data) return null;
  const s = data.summary;
  const vs =
    data.range.id === 'today'
      ? t('ui.usage-tools.vs-yesterday')
      : t('ui.usage-tools.vs-previous-period');
  const empty = s.calls === 0 && state.records === 0;
  const fmtTrend = (v: number) =>
    metric === 'tokens' ? formatTokens(v) : formatMoney(v / costOf(1), fx.currency, fx.rate);
  const fmtHeat = (v: number, m: TrendMetric) =>
    m === 'tokens' ? `${formatInt(v)} tokens` : formatMoney(v / costOf(1), fx.currency, fx.rate);

  const showDailyBudget = data.range.id === 'today' && state.settings.dailyBudget > 0;
  const costInCurrency = costOf(s.costUsd);
  const budgetPct = showDailyBudget
    ? Math.min(100, Math.round((costInCurrency / state.settings.dailyBudget) * 100))
    : 0;

  const cards: Array<{
    id: string;
    tone: 1 | 2 | 3 | 4;
    label: string;
    value: string;
    cur: number;
    prev: number;
    spark: number[];
    note?: React.ReactNode;
    extra?: React.ReactNode;
  }> = [
    {
      id: 'cost',
      tone: 1,
      label: t('ui.usage-tools.estimated-cost'),
      value: money(s.costUsd),
      cur: s.costUsd,
      prev: data.prev.costUsd,
      spark: data.series.map((p) => p.costUsd),
      note: <span className={styles.dim}>{t('ui.usage-tools.call-s', s.calls)}</span>,
      extra: showDailyBudget ? (
        <div className={styles.budgetMiniWrap} data-testid="usage-card-daily-budget">
          <div className={styles.budgetMiniBar} aria-hidden="true">
            <i
              style={{ width: `${Math.max(2, budgetPct)}%` }}
              data-over={budgetPct >= 100 || undefined}
            />
          </div>
          <span className={styles.dim}>
            {t(
              'ui.usage-tools.today-budget-progress',
              money(s.costUsd),
              formatMoney(state.settings.dailyBudget / costOf(1), fx.currency, fx.rate),
            )}
          </span>
        </div>
      ) : undefined,
    },
    {
      id: 'total',
      tone: 2,
      label: t('ui.usage-tools.total-tokens'),
      value: formatTokens(s.total),
      cur: s.total,
      prev: data.prev.total,
      spark: data.series.map((p) => p.tokens),
    },
    {
      id: 'input',
      tone: 3,
      label: t('ui.usage-tools.input-tokens'),
      value: formatTokens(s.input),
      cur: s.input,
      prev: data.prev.input,
      spark: data.series.map((p) => p.input),
      note:
        s.cacheRead + s.cacheWrite > 0 ? (
          <span className={styles.dim}>
            {t('ui.usage-tools.incl-cache', formatTokens(s.cacheRead + s.cacheWrite))}
            {s.cacheHitRate != null && (
              <span data-testid="usage-cache-hit">
                {' · '}
                {t('ui.usage-tools.cache-hit-rate', share(s.cacheHitRate, 1))}
              </span>
            )}
          </span>
        ) : undefined,
    },
    {
      id: 'output',
      tone: 4,
      label: t('ui.usage-tools.output-tokens'),
      value: formatTokens(s.output),
      cur: s.output,
      prev: data.prev.output,
      spark: data.series.map((p) => p.output),
    },
  ];

  if (empty)
    return (
      <EmptyState
        icon={ReceiptText}
        title={t('ui.usage-tools.no-usage-data-yet')}
        description={t('ui.usage-tools.chat-with-nomi-or-use-a-coding-tool')}
        action={
          <button type="button" className="cd-btn cd-btn--sm" onClick={onScan}>
            {t('ui.usage-tools.scan-local-logs-now')}
          </button>
        }
        data-testid="usage-empty"
      />
    );

  const day = pick ? heat?.days.find((d) => d.date === pick) : undefined;

  return (
    <>
      {s.unpriced.length > 0 && (
        <Notice tone="warning" icon={TriangleAlert} data-testid="usage-unpriced-notice">
          {t('ui.usage-tools.these-models-have-no-price-and-are-not')}
          {s.unpriced
            .slice(0, 5)
            .map((u) => u.model)
            .join(listSep())}
          {s.unpriced.length > 5 ? t('ui.usage-tools.and-more', s.unpriced.length) : ''}{' '}
          <button type="button" className={styles.link} onClick={onPricing}>
            {t('ui.usage-tools.add-a-price')}
          </button>
        </Notice>
      )}
      {s.estimatedCalls > 0 && (
        <Notice tone="info" icon={Info} data-testid="usage-estimated-notice">
          {t('ui.usage-tools.call-s-came-back-without-usage-from-the', s.estimatedCalls)}
        </Notice>
      )}

      <div className={styles.cards}>
        {cards.map((c) => (
          <div key={c.id} className={styles.card} data-testid={`usage-card-${c.id}`}>
            <div className={styles.cardLabel}>{c.label}</div>
            <div className={styles.cardValue}>{c.value}</div>
            <div className={styles.cardMeta}>
              <Delta cur={c.cur} prev={c.prev} vs={vs} />
              {c.note}
            </div>
            {c.extra}
            <Sparkline values={c.spark} className={styles.spark} tone={c.tone} />
          </div>
        ))}
      </div>

      <OverviewQuotaStrip onOpenQuota={onOpenQuota} />

      <section className={styles.panel} data-testid="usage-trend-card">
        <header className={styles.panelHead}>
          <h3>{t('ui.usage-tools.trend')}</h3>
          <span className={styles.dim}>
            {data.range.bucket === 'hour' ? t('ui.usage-tools.hourly') : t('ui.usage-tools.daily')}
          </span>
          <Tabs
            className={styles.tabsSm}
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
          bucket={data.range.bucket}
          metric={metric}
          fmt={fmtTrend}
          costOf={costOf}
        />
      </section>

      <div className={styles.two}>
        <section className={styles.panel}>
          <header className={styles.panelHead}>
            <h3>{t('ui.usage-tools.source-breakdown')}</h3>
            <Tabs
              className={styles.tabsSm}
              value={dist}
              onChange={setDist}
              aria-label={t('ui.usage-tools.breakdown-by')}
              items={[
                { value: 'source', label: t('ui.usage-tools.by-source') },
                { value: 'provider', label: t('ui.usage-tools.by-provider') },
              ]}
            />
          </header>
          <BreakdownList
            rows={dist === 'source' ? data.bySource : data.byProvider}
            by={dist}
            fx={fx}
          />
        </section>
        <section className={styles.panel}>
          <header className={styles.panelHead}>
            <h3>{t('ui.usage-tools.model-ranking')}</h3>
            <Tabs
              className={styles.tabsSm}
              value={rankBy}
              onChange={setRankBy}
              aria-label={t('ui.usage-tools.rank-by')}
              items={[
                { value: 'tokens', label: 'Token' },
                { value: 'cost', label: t('ui.usage-tools.cost') },
              ]}
            />
          </header>
          <BreakdownList rows={data.byModel} by="model" fx={fx} limit={10} rankBy={rankBy} />
        </section>
      </div>

      <section className={styles.panel} data-testid="usage-heat-card">
        <header className={styles.panelHead}>
          <h3>{t('ui.usage-tools.yearly-heatmap')}</h3>
          <Tabs
            className={styles.tabsSm}
            value={heatMetric}
            onChange={setHeatMetric}
            aria-label={t('ui.usage-tools.heatmap-metric')}
            items={[
              { value: 'tokens', label: 'Token' },
              { value: 'cost', label: t('ui.usage-tools.cost') },
            ]}
          />
        </header>
        {heat ? (
          <Heatmap
            days={heat.days}
            metric={heatMetric}
            selected={pick}
            onSelect={(d) => setPick(d.date === pick ? null : d.date)}
            costOf={costOf}
            fmt={fmtHeat}
          />
        ) : null}
        {day && (
          <div className={styles.dayBox} data-testid="usage-day">
            <b>{day.date}</b>
            <span>{formatTokens(day.tokens)} tokens</span>
            <span>{money(day.costUsd)}</span>
            <span>{t('ui.usage-tools.call-s', day.calls)}</span>
            <button
              type="button"
              className="cd-btn cd-btn--sm"
              data-testid="usage-day-details"
              onClick={() => onDay(day.date)}
            >
              {t('ui.usage-tools.view-this-day-s-details')}
            </button>
          </div>
        )}
      </section>
      {fx.currency === 'CNY' && (
        <p className={styles.dim}>
          {t('ui.usage-tools.cny-amounts-use-1-usd-cny-a-placeholder', fx.rate)}{' '}
          <Badge tone="neutral">{t('ui.usage-tools.customizable')}</Badge>
        </p>
      )}
    </>
  );
};
