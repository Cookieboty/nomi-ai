/**
 * 订阅额度共享判断与格式化工具函数：
 * 供「用量与分析」概览速览带、完整额度页及顶栏个人菜单共用。
 */
import { t } from '@nomi-ai/ui';

import type { UsageQuotaEntry, UsageRangeId } from '../../services/usageClient';

import { quotaRemainingPct } from './QuotaWindows';

/** 是否归类为订阅账号卡片（包含订阅登录、未知登录方式以及已有额度窗口的工具；仅明确 API 计费走紧凑行） */
export function isSubscriptionEntry(e: UsageQuotaEntry): boolean {
  return e.status !== 'api' && e.auth !== 'api';
}

/** 是否已确认以账号/订阅方式登录且具备额度能力（用于概览速览带与个人菜单） */
export function isSignedInSubscriptionEntry(e: UsageQuotaEntry): boolean {
  if (e.status === 'api' || e.auth === 'api') return false;
  return e.auth === 'subscription' || e.status === 'ok';
}

/** 计算所有已登录订阅账号非过期窗口中的最低剩余百分比；无有效窗口返回 null */
export function getLowestRemainingPct(
  entries: UsageQuotaEntry[] | null | undefined,
): number | null {
  if (!entries?.length) return null;
  let min: number | null = null;
  for (const e of entries) {
    if (!isSubscriptionEntry(e) || e.status !== 'ok') continue;
    for (const w of e.windows) {
      if (w.expired) continue;
      const rem = quotaRemainingPct(w.usedPercent);
      if (min === null || rem < min) min = rem;
    }
  }
  return min;
}

/** 紧凑重置倒计时（如 45m / 3h / 2d），供个人菜单和概览速览带使用 */
export function compactResetShort(resetAt: number, now: number): string {
  const d = Math.max(0, resetAt - now);
  if (d < 3_600_000) return `${Math.max(1, Math.round(d / 60_000))}m`;
  if (d < 86_400_000) return `${Math.max(1, Math.round(d / 3_600_000))}h`;
  return `${Math.max(1, Math.round(d / 86_400_000))}d`;
}

/** 将查询时间范围 ID 转为展示文案 */
export function rangeLabel(range: UsageRangeId): string {
  switch (range) {
    case 'today':
      return t('ui.usage-tools.today');
    case '7d':
      return t('ui.usage-tools.last-7-days');
    case '30d':
      return t('ui.usage-tools.30-days');
    case '90d':
      return t('ui.usage-tools.90-days');
  }
}
