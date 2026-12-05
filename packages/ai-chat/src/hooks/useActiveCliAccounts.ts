/**
 * 读取各 CLI 工具当前默认活跃官方账号的非敏感展示信息（显示名、邮箱、套餐）。
 * 使用模块级缓存并订阅 cliAccount.changed，供个人菜单与用量与分析页面复用。
 */
import { useCallback, useEffect, useRef, useState } from 'react';

import { hasTransport } from '../services/api';
import {
  accountDisplayLabel,
  cliAccountClient,
  type CliAccount,
} from '../services/cliAccountClient';

export interface ActiveCliAccountInfo {
  id: string;
  label: string;
  email?: string;
  plan?: string;
}

let memo: Record<string, ActiveCliAccountInfo> = {};
let inflight: Promise<void> | null = null;
const listeners = new Set<() => void>();

function notify(): void {
  for (const fn of listeners) fn();
}

function buildActiveMap(list: readonly CliAccount[]): Record<string, ActiveCliAccountInfo> {
  const byKind = new Map<string, CliAccount[]>();
  for (const a of list) {
    const arr = byKind.get(a.kind);
    if (arr) arr.push(a);
    else byKind.set(a.kind, [a]);
  }
  const out: Record<string, ActiveCliAccountInfo> = {};
  for (const [kind, accounts] of byKind) {
    const picked =
      accounts.find((a) => a.active && a.loggedIn) ?? accounts.find((a) => a.active) ?? null;
    if (!picked) continue;
    out[kind] = {
      id: picked.id,
      label: accountDisplayLabel(picked),
      ...(picked.identity?.email?.trim() ? { email: picked.identity.email.trim() } : {}),
      ...(picked.identity?.plan?.trim() ? { plan: picked.identity.plan.trim() } : {}),
    };
  }
  return out;
}

/** 测试用：清掉活跃官方账号模块缓存 */
export function resetActiveCliAccountsMemo(): void {
  memo = {};
  inflight = null;
}

export function useActiveCliAccounts(
  opts: { enabled?: boolean } = {},
): Record<string, ActiveCliAccountInfo> {
  const { enabled = true } = opts;
  const [accounts, setAccounts] = useState<Record<string, ActiveCliAccountInfo>>(() => memo);
  const alive = useRef(true);

  const sync = useCallback(() => {
    if (!alive.current) return;
    setAccounts(memo);
  }, []);

  const refresh = useCallback(() => {
    if (!hasTransport()) return Promise.resolve();
    if (inflight) return inflight;
    const task = cliAccountClient
      .list()
      .then((list) => {
        memo = buildActiveMap(list);
        notify();
      })
      .catch(() => undefined)
      .finally(() => {
        inflight = null;
      });
    inflight = task;
    return task;
  }, []);

  useEffect(() => {
    alive.current = true;
    listeners.add(sync);
    if (!enabled || !hasTransport()) {
      return () => {
        alive.current = false;
        listeners.delete(sync);
      };
    }
    void refresh();
    const off = cliAccountClient.onChanged(() => void refresh());
    return () => {
      alive.current = false;
      listeners.delete(sync);
      off();
    };
  }, [enabled, refresh, sync]);

  return accounts;
}
