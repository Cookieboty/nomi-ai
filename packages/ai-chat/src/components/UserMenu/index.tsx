/**
 * 顶栏的「用户」入口：
 * - 桌面环境顶部集成「今日消耗」摘要卡（点击从右侧滑出今日详情抽屉）与「已登录账号订阅额度」列表；
 * - 点开菜单时若开启了「主动刷新额度」，对无有效缓存或缓存 > 5 分钟的订阅账号自动静默刷新一次（60 秒冷却）；
 * - 订阅账号 ≥ 3 个时默认折叠为单行摘要，点击任意工具原地展开查看全部窗口；
 * - 下半部分保留原整页入口（任务 / Agent 看板 / 素材库）与设置；
 * - 任意账号剩余额度 ≤ 20% 时在人像按钮右上角显示低额度预警圆点；
 * - 菜单挂在 body 上（fixed）：顶栏有 overflow 裁切，原地展开会被切掉。
 */
import { Badge, Icon, t } from '@nomi-ai/ui';
import {
  IconChevronDown as ChevronDown,
  IconChevronRight as ChevronRight,
  IconChevronUp as ChevronUp,
  IconLoader2 as LoaderCircle,
  IconLogout as LeaveIcon,
  IconRefresh as RefreshCw,
  IconSettings as SettingsIcon,
  IconUser as UserIcon,
} from '@tabler/icons-react';
import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

import { useActiveCliAccounts, type ActiveCliAccountInfo } from '../../hooks/useActiveCliAccounts';
import { useTodayUsage } from '../../hooks/useTodayUsage';
import { isQuotaTool, useToolQuota } from '../../hooks/useToolQuota';
import { isCliKind } from '../../services/cliSource';
import { USAGE_SOURCE_LABEL, usageClient, type UsageQuotaEntry } from '../../services/usageClient';
import { localOnly } from '../../utils/cliCaps';
import { AppIcon } from '../AppIcons';
import type { SettingsTab } from '../SettingsView/sections';
import {
  changePct,
  convert,
  formatMoney,
  formatPct,
  formatTokens,
  quotaWindowShort,
} from '../UsagePanel/format';
import {
  compactResetShort,
  getLowestRemainingPct,
  isSignedInSubscriptionEntry,
} from '../UsagePanel/quotaHelpers';
import { quotaRemainingPct } from '../UsagePanel/QuotaWindows';
import { moneyOf, SourceIcon } from '../UsagePanel/shared';

import styles from './index.module.css';
import { TodayUsageModal } from './TodayUsageModal';

const GAP = 6;
const EDGE = 8;
const USER_MENU_AUTO_REFRESH_COOLDOWN_MS = 60_000;
const USER_MENU_CACHE_STALE_MS = 5 * 60_000;
const userMenuAutoRefreshedAt = new Map<string, number>();

/** 测试用：清空个人菜单按需自动刷新的冷却记录 */
export function resetUserMenuAutoRefreshMemo(): void {
  userMenuAutoRefreshedAt.clear();
}

function getEntryLowestWindow(e: UsageQuotaEntry): { usedPct: number; remPct: number } | null {
  if (e.status !== 'ok') return null;
  let worst: { usedPct: number; remPct: number } | null = null;
  for (const w of e.windows) {
    if (w.expired) continue;
    const usedPct = Math.round(w.usedPercent);
    const remPct = quotaRemainingPct(w.usedPercent);
    if (!worst || remPct < worst.remPct) worst = { usedPct, remPct };
  }
  return worst;
}

export interface UserMenuProps {
  /** 任务 / Agents / 素材库的入口行（由 useMainPages 生成，点一下自己打开对应整页） */
  nav?: React.ReactNode;
  onSettings: () => void;
  /** 跳到「设置 → 用量与分析」的指定标签（如 'overview' / 'quota'） */
  onOpenUsage?: (tab?: SettingsTab) => void;
  settingsActive?: boolean;
  /** 菜单开合（顶栏据此避让 / 上报） */
  onOpenChange?: (open: boolean) => void;
}

const QuotaCompactCard: React.FC<{
  entry: UsageQuotaEntry;
  account?: ActiveCliAccountInfo;
  now: number;
  loading: boolean;
  collapsible: boolean;
  expanded: boolean;
  onToggleExpand: () => void;
  onRefresh: () => void;
}> = ({ entry: e, account, now, loading, collapsible, expanded, onToggleExpand, onRefresh }) => {
  const k = USAGE_SOURCE_LABEL[e.id];
  const name = k ? t(k) : e.label;
  const refreshable = isQuotaTool(e.id);
  const windows = e.status === 'ok' ? e.windows.slice(0, 4) : [];
  const plan = e.plan || account?.plan;
  const showLocalBadge = !plan && isCliKind(e.id) && localOnly(e.id);
  const showAccount =
    account?.label && account.label.trim().toLowerCase() !== name.trim().toLowerCase();
  const worst = getEntryLowestWindow(e);
  const worstTone = worst
    ? worst.usedPct >= 90
      ? 'high'
      : worst.usedPct >= 70
        ? 'mid'
        : undefined
    : undefined;

  const titleContent = (
    <>
      <SourceIcon source={e.id} size={14} />
      <span className={styles.quotaCardName}>{name}</span>
      {plan ? (
        <Badge tone="neutral">{plan}</Badge>
      ) : showLocalBadge ? (
        <Badge tone="neutral" data-testid={`user-menu-quota-local-${e.id}`}>
          {t('ui.models.runner-picker-local-label')}
        </Badge>
      ) : null}
    </>
  );

  return (
    <div
      className={styles.quotaCard}
      data-collapsed={collapsible && !expanded ? 'true' : undefined}
      data-testid={`user-menu-quota-${e.id}`}
    >
      <div className={styles.quotaCardHead}>
        {collapsible ? (
          <button
            type="button"
            className={styles.quotaCompactToggle}
            data-keep-open="true"
            aria-expanded={expanded}
            onClick={onToggleExpand}
            data-testid={`user-menu-quota-toggle-${e.id}`}
          >
            {titleContent}
            <span className={styles.grow} />
            {!expanded && worst && (
              <span className={styles.quotaMiniSummary}>
                <span className={styles.quotaMiniBar} data-tone={worstTone} aria-hidden="true">
                  <i
                    style={{ width: worst.remPct <= 0 ? '0%' : `${Math.max(4, worst.remPct)}%` }}
                  />
                </span>
                <span className={styles.quotaWinPct} data-tone={worstTone}>
                  {t('ui.usage-tools.remaining', worst.remPct)}
                </span>
              </span>
            )}
            <AppIcon
              icon={expanded ? ChevronUp : ChevronDown}
              size={13}
              className={styles.quotaChevron}
            />
          </button>
        ) : (
          <div className={styles.quotaCardTitle}>
            {titleContent}
            <span className={styles.grow} />
          </div>
        )}
        {refreshable && (
          <button
            type="button"
            className={styles.iconActionBtn}
            data-keep-open="true"
            disabled={loading}
            onClick={onRefresh}
            aria-label={t('ui.usage-tools.refresh-quota', name)}
            data-testid={`user-menu-quota-refresh-${e.id}`}
          >
            <AppIcon
              icon={loading ? LoaderCircle : RefreshCw}
              size={12}
              className={loading ? styles.spin : undefined}
            />
          </button>
        )}
      </div>

      {(!collapsible || expanded) && (
        <>
          {showAccount && (
            <div className={styles.quotaAccount} data-testid={`user-menu-quota-account-${e.id}`}>
              {account.label}
            </div>
          )}

          {e.status === 'ok' && windows.length > 0 ? (
            <ul className={styles.quotaWinList}>
              {windows.map((w) => {
                const usedPct = Math.round(w.usedPercent);
                const remPct = quotaRemainingPct(w.usedPercent);
                const tone = usedPct >= 90 ? 'high' : usedPct >= 70 ? 'mid' : undefined;
                return (
                  <li key={w.id} className={styles.quotaWinRow}>
                    <div className={styles.quotaWinMeta}>
                      <span className={styles.quotaWinLabel}>
                        {quotaWindowShort(w.id, w.windowMinutes)}
                      </span>
                      {w.expired ? (
                        <span className={styles.dimText}>
                          {t('ui.usage-tools.window-reset-updates-after-next-use')}
                        </span>
                      ) : (
                        <>
                          {w.resetAt ? (
                            <span className={styles.dimText}>
                              {compactResetShort(w.resetAt, now)}
                            </span>
                          ) : null}
                          <span className={styles.quotaWinPct} data-tone={tone}>
                            {t('ui.usage-tools.remaining', remPct)}
                          </span>
                        </>
                      )}
                    </div>
                    {!w.expired && (
                      <div className={styles.quotaBar} data-tone={tone} aria-hidden="true">
                        <i style={{ width: remPct <= 0 ? '0%' : `${Math.max(2, remPct)}%` }} />
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          ) : (
            <span className={styles.dimText}>
              {t('ui.usage-tools.no-usable-quota-returned-yet')}
            </span>
          )}
        </>
      )}
    </div>
  );
};

export const UserMenu: React.FC<UserMenuProps> = ({
  nav,
  onSettings,
  onOpenUsage,
  settingsActive,
  onOpenChange,
}) => {
  const [open, setOpen] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});
  const [pos, setPos] = useState<React.CSSProperties>({ visibility: 'hidden' });
  const trigger = useRef<HTMLButtonElement>(null);
  const pop = useRef<HTMLDivElement>(null);

  const hasUsage = usageClient.available();
  const {
    data: todayData,
    state: usageState,
    fx,
    refresh: refreshToday,
  } = useTodayUsage({
    enabled: hasUsage,
  });
  const activeAccounts = useActiveCliAccounts({ enabled: hasUsage });
  const {
    rows: quotaRows,
    cards: quotaCards,
    active,
    now,
    refreshTool,
    refreshAll,
    anyLoading,
  } = useToolQuota({ poll: false });

  const subEntries = useMemo(
    () => (quotaRows ?? []).filter(isSignedInSubscriptionEntry),
    [quotaRows],
  );
  const collapsible = subEntries.length >= 3;
  const lowestPct = useMemo(() => getLowestRemainingPct(quotaRows), [quotaRows]);
  const lowQuotaLevel =
    lowestPct !== null && lowestPct <= 10
      ? 'high'
      : lowestPct !== null && lowestPct <= 20
        ? 'mid'
        : null;

  // 点开个人菜单时，若开启了主动刷新，对无有效缓存或缓存已过期的订阅账号自动静默拉取一次（60 秒冷却）
  useEffect(() => {
    if (!open || !hasUsage || !active || quotaRows === null) return;
    const ts = Date.now();
    for (const e of subEntries) {
      if (!isQuotaTool(e.id)) continue;
      if (quotaCards[e.id]?.phase === 'loading') continue;
      const hasUsableWindow =
        e.status === 'ok' && e.windows.length > 0 && e.windows.some((w) => !w.expired);
      const cacheFresh =
        hasUsableWindow && (!e.updatedAt || ts - e.updatedAt <= USER_MENU_CACHE_STALE_MS);
      if (cacheFresh) continue;
      const prev = userMenuAutoRefreshedAt.get(e.id) ?? 0;
      if (ts - prev < USER_MENU_AUTO_REFRESH_COOLDOWN_MS) continue;
      userMenuAutoRefreshedAt.set(e.id, ts);
      void refreshTool(e.id);
    }
  }, [open, hasUsage, active, quotaRows, subEntries, quotaCards, refreshTool]);

  const show = useCallback(
    (next: boolean) => {
      setOpen(next);
      onOpenChange?.(next);
    },
    [onOpenChange],
  );

  // 贴着按钮下方展开（左对齐按钮）；右边放不下就往左推，上下不超出窗口
  useLayoutEffect(() => {
    if (!open) return;
    const el = pop.current;
    const btn = trigger.current;
    if (!el || !btn) return;
    const b = btn.getBoundingClientRect();
    const w = el.offsetWidth;
    const h = el.offsetHeight;
    const left = Math.max(EDGE, Math.min(b.left, window.innerWidth - EDGE - w));
    const top = Math.max(EDGE, Math.min(b.bottom + GAP, window.innerHeight - EDGE - h));
    setPos({ left, top });
  }, [open, todayData, subEntries.length, expandedIds]);

  // 点外面 / Esc / 窗口缩放时关掉（位置会失效）
  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      const target = e.target as Node;
      if (pop.current?.contains(target) || trigger.current?.contains(target)) return;
      show(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        show(false);
        trigger.current?.focus();
      }
    };
    const onResize = () => show(false);
    window.addEventListener('pointerdown', onDown, true);
    window.addEventListener('keydown', onKey);
    window.addEventListener('resize', onResize);
    return () => {
      window.removeEventListener('pointerdown', onDown, true);
      window.removeEventListener('keydown', onKey);
      window.removeEventListener('resize', onResize);
    };
  }, [open, show]);

  // 点菜单里的整页入口后自动收起；带 data-keep-open="true" 的按钮（刷新/展开）保持菜单展开
  const onPopClick = (e: React.MouseEvent) => {
    const btn = (e.target as HTMLElement).closest('button');
    if (btn && btn.dataset.keepOpen !== 'true') show(false);
  };

  const baseLabel = t('ui.foundation.app-menu');
  const label = lowQuotaLevel
    ? `${baseLabel} · ${t('ui.usage-tools.quota-low-warning')}`
    : baseLabel;

  const money = moneyOf(fx);
  const costOf = (usd: number) => convert(usd, fx.currency, fx.rate);
  const s = todayData?.summary;
  // 今日尚无消耗（$0.00）时不展示毫无意义的「-100%」环比
  const costDelta =
    s && s.calls > 0 && s.costUsd > 0 ? changePct(s.costUsd, todayData?.prev.costUsd ?? 0) : null;
  const dailyBudget = usageState?.settings.dailyBudget ?? 0;
  const budgetPct =
    s && dailyBudget > 0 ? Math.min(100, Math.round((costOf(s.costUsd) / dailyBudget) * 100)) : 0;

  return (
    <>
      <button
        ref={trigger}
        type="button"
        className={styles.trigger}
        onClick={() => show(!open)}
        aria-label={label}
        aria-expanded={open}
        aria-haspopup="menu"
        data-testid="user-menu-toggle"
        data-open={open || undefined}
      >
        <Icon icon={UserIcon} size={16} />
        {lowQuotaLevel && (
          <span
            className={styles.warnDot}
            data-level={lowQuotaLevel}
            data-testid="user-menu-quota-dot"
            aria-hidden="true"
          />
        )}
      </button>
      {open &&
        createPortal(
          <div
            ref={pop}
            className={styles.menu}
            style={pos}
            role="menu"
            aria-label={baseLabel}
            data-testid="user-menu"
            onClick={onPopClick}
          >
            {hasUsage && (
              <>
                <button
                  type="button"
                  className={styles.todayCard}
                  onClick={() => {
                    show(false);
                    setModalOpen(true);
                  }}
                  data-testid="user-menu-today-usage"
                >
                  <div className={styles.todayHead}>
                    <span className={styles.todayTitle}>{t('ui.usage-tools.today-usage')}</span>
                    {costDelta !== null && (
                      <span
                        className={
                          costDelta > 0
                            ? styles.deltaUp
                            : costDelta < 0
                              ? styles.deltaDown
                              : styles.dimText
                        }
                        data-testid="user-menu-today-delta"
                      >
                        {t('ui.usage-tools.vs-yesterday')} {formatPct(costDelta)}
                      </span>
                    )}
                    <span className={styles.grow} />
                    <AppIcon icon={ChevronRight} size={14} className={styles.todayArrow} />
                  </div>
                  <div className={styles.todayMetrics}>
                    <span className={styles.todayMoney} data-testid="user-menu-today-cost">
                      {s ? money(s.costUsd) : money(0)}
                    </span>
                    <span className={styles.todayTokens} data-testid="user-menu-today-tokens">
                      {s ? `${formatTokens(s.total)} Token` : '0 Token'}
                    </span>
                  </div>
                  {s && dailyBudget > 0 && (
                    <div className={styles.todayBudget} data-testid="user-menu-today-budget">
                      <div
                        className={styles.quotaBar}
                        data-tone={budgetPct >= 100 ? 'high' : undefined}
                      >
                        <i style={{ width: `${Math.max(2, budgetPct)}%` }} />
                      </div>
                      <span className={styles.dimText}>
                        {t(
                          'ui.usage-tools.today-budget-progress',
                          money(s.costUsd),
                          formatMoney(dailyBudget / costOf(1), fx.currency, fx.rate),
                        )}
                      </span>
                    </div>
                  )}
                </button>

                <div className={styles.quotaSection} data-testid="user-menu-quotas">
                  <div className={styles.quotaSectionHead}>
                    <span className={styles.quotaSectionTitle}>
                      {t('ui.usage-tools.account-quotas')}
                    </span>
                    <span className={styles.grow} />
                    {subEntries.length > 0 && (
                      <button
                        type="button"
                        className={styles.iconActionBtn}
                        data-keep-open="true"
                        disabled={anyLoading}
                        onClick={() => void refreshAll()}
                        aria-label={t('ui.usage-tools.refresh-all-quotas')}
                        data-testid="user-menu-quota-refresh-all"
                      >
                        <AppIcon
                          icon={anyLoading ? LoaderCircle : RefreshCw}
                          size={12}
                          className={anyLoading ? styles.spin : undefined}
                        />
                      </button>
                    )}
                    {onOpenUsage && (
                      <button
                        type="button"
                        className={styles.manageLink}
                        onClick={() => {
                          show(false);
                          onOpenUsage('quota');
                        }}
                        data-testid="user-menu-quota-manage"
                      >
                        {t('ui.usage-tools.manage')}
                      </button>
                    )}
                  </div>
                  {subEntries.length > 0 ? (
                    <div className={styles.quotaScroll}>
                      {subEntries.map((e) => (
                        <QuotaCompactCard
                          key={e.id}
                          entry={e}
                          account={activeAccounts[e.id]}
                          now={now}
                          loading={quotaCards[e.id]?.phase === 'loading'}
                          collapsible={collapsible}
                          expanded={Boolean(expandedIds[e.id])}
                          onToggleExpand={() => setExpandedIds((p) => ({ ...p, [e.id]: !p[e.id] }))}
                          onRefresh={() => isQuotaTool(e.id) && void refreshTool(e.id)}
                        />
                      ))}
                    </div>
                  ) : (
                    <p className={styles.quotaEmpty} data-testid="user-menu-quotas-empty">
                      {t('ui.usage-tools.no-subscription-accounts')}
                    </p>
                  )}
                </div>

                <div className={styles.divider} role="separator" />
              </>
            )}

            {nav}
            {nav ? <div className={styles.divider} role="separator" /> : null}
            <button
              type="button"
              className={styles.row}
              onClick={() => {
                show(false);
                onSettings();
              }}
              aria-current={settingsActive ? 'page' : undefined}
              role="menuitem"
              data-testid="user-menu-settings"
            >
              <span className={styles.rowIcon}>
                <Icon icon={SettingsIcon} size={16} />
              </span>
              <span className={styles.rowLabel}>{t('ui.foundation.settings')}</span>
            </button>
          </div>,
          document.body,
        )}

      {hasUsage && (
        <TodayUsageModal
          open={modalOpen}
          onClose={() => setModalOpen(false)}
          data={todayData}
          state={usageState}
          fx={fx}
          onRefresh={refreshToday}
          onOpenFull={onOpenUsage ? () => onOpenUsage('overview') : undefined}
        />
      )}
    </>
  );
};

/** 菜单里给「退出 / 离开当前页」这类次要动作留的图标（其他入口按需复用） */
export const USER_MENU_LEAVE_ICON = LeaveIcon;
