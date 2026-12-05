/**
 * 读取今日用量聚合数据（总 Token、预估费用、按小时趋势、来源与模型分布）及当前币种/预算设置。
 * 使用模块级缓存 + 订阅 usage.changed，保证顶栏个人菜单与今日详情弹窗打开即显且与设置页实时同步。
 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import type { Fx } from '../components/UsagePanel/shared';
import { usageClient, type UsageQueryResult, type UsageState } from '../services/usageClient';

const DEFAULT_FX: Fx = { currency: 'USD', rate: 7.2 };

const todayMemo: {
  data: UsageQueryResult | null;
  state: UsageState | null;
} = {
  data: null,
  state: null,
};

let inflight: Promise<void> | null = null;
const listeners = new Set<() => void>();

function notify(): void {
  for (const fn of listeners) fn();
}

/** 测试用：清掉今日用量模块缓存 */
export function resetTodayUsageMemo(): void {
  todayMemo.data = null;
  todayMemo.state = null;
  inflight = null;
}

export function useTodayUsage(opts: { enabled?: boolean } = {}) {
  const { enabled = true } = opts;
  const [data, setData] = useState<UsageQueryResult | null>(() => todayMemo.data);
  const [state, setState] = useState<UsageState | null>(() => todayMemo.state);
  const [error, setError] = useState<string | null>(null);
  const alive = useRef(true);

  const sync = useCallback(() => {
    if (!alive.current) return;
    setData(todayMemo.data);
    setState(todayMemo.state);
  }, []);

  const refresh = useCallback(async () => {
    if (!usageClient.available()) return;
    if (inflight) {
      await inflight;
      return;
    }
    const task = Promise.all([usageClient.query('today'), usageClient.state()])
      .then(([q, s]) => {
        todayMemo.data = q;
        todayMemo.state = s;
        if (alive.current) setError(null);
        notify();
      })
      .catch((e: unknown) => {
        if (alive.current) {
          setError(e instanceof Error ? e.message : String(e));
        }
      })
      .finally(() => {
        inflight = null;
      });
    inflight = task;
    await task;
  }, []);

  useEffect(() => {
    alive.current = true;
    listeners.add(sync);
    if (!enabled || !usageClient.available()) {
      return () => {
        alive.current = false;
        listeners.delete(sync);
      };
    }
    void refresh();
    const off = usageClient.onChanged(() => void refresh());
    return () => {
      alive.current = false;
      listeners.delete(sync);
      off();
    };
  }, [enabled, refresh, sync]);

  const currency = state?.settings.currency;
  const rate = state?.settings.cnyPerUsd;
  const fx: Fx = useMemo(
    () => (currency && rate ? { currency, rate } : DEFAULT_FX),
    [currency, rate],
  );

  return { data, state, fx, error, refresh };
}
