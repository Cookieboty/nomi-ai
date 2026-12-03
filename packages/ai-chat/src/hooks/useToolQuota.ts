/**
 * 订阅额度（每个工具独立的加载 / 失败 / 最后更新状态）。
 * - `refreshTool(id)`：只让这一个工具的官方 CLI 去取额度（IPC 参数化），不影响其他工具；
 * - `refreshAll()`：次要入口，主进程内并行刷新各支持工具；
 * - 上一次结果及进行中的单工具拉取均同步保留在模块级 `memo` 中：
 *   即使浮窗在异步刷新途中关闭卸载，返回的数据仍会写入缓存，下次打开直接秒显。
 *   （跨重启的持久化保存在 Go 内核 UsageService 的 quota.json。）
 */
import { useCallback, useEffect, useRef, useState } from 'react';

import { refreshNote, type Note } from '../components/UsagePanel/quotaNote';
import {
  USAGE_QUOTA_TOOLS,
  usageClient,
  type UsageQuotaEntry,
  type UsageQuotaRefresh,
  type UsageQuotaTool,
} from '../services/usageClient';

export type CardPhase = 'idle' | 'loading' | 'ok' | 'error';

export interface ToolCardState {
  phase: CardPhase;
  note: Note | null;
  /** 这张卡最近一次点刷新完成的时间（成功或失败） */
  refreshedAt: number | null;
}

const IDLE: ToolCardState = { phase: 'idle', note: null, refreshedAt: null };

/** 上一次的显示状态（同一个窗口内跨组件挂载保留） */
const memo: {
  rows: UsageQuotaEntry[] | null;
  cards: Record<string, ToolCardState>;
  active: boolean;
} = { rows: null, cards: {}, active: true };

/** 模块级进行中按工具去重表（组件卸载后不丢结果） */
const inflightTools = new Map<UsageQuotaTool, Promise<void>>();
let inflightAll: Promise<void> | null = null;
const rowListeners = new Set<() => void>();

function notifyMemoChange(): void {
  for (const fn of rowListeners) fn();
}

/** 测试用：清掉上一次的显示状态与去重态 */
export function resetToolQuotaMemo(): void {
  memo.rows = null;
  memo.cards = {};
  memo.active = true;
  inflightTools.clear();
  inflightAll = null;
}

function writeMemoRows(next: UsageQuotaEntry[]): void {
  memo.rows = next;
}

function mergeMemoEntry(id: string, r: UsageQuotaRefresh): UsageQuotaEntry[] {
  const next = r.entries.find((e) => e.id === id);
  if (!next) return memo.rows ?? r.entries;
  const prev = memo.rows;
  const merged = prev
    ? prev.some((e) => e.id === id)
      ? prev.map((e) => (e.id === id ? next : e))
      : [...prev, next]
    : r.entries;
  memo.rows = merged;
  return merged;
}

function patchMemoCard(id: string, p: Partial<ToolCardState>): Record<string, ToolCardState> {
  memo.cards = { ...memo.cards, [id]: { ...(memo.cards[id] ?? IDLE), ...p } };
  return memo.cards;
}

/** 挂载时复制当前卡片快照（仍在进行中的保持 loading，已结束的直接反映最新缓存态） */
function restoredCards(): Record<string, ToolCardState> {
  const out: Record<string, ToolCardState> = {};
  for (const [id, c] of Object.entries(memo.cards)) {
    const busy = Boolean(inflightAll) || (isQuotaTool(id) && inflightTools.has(id));
    out[id] = c.phase === 'loading' && !busy ? { ...c, phase: 'idle' } : c;
  }
  return out;
}

export const isQuotaTool = (id: string): id is UsageQuotaTool =>
  (USAGE_QUOTA_TOOLS as readonly string[]).includes(id);

export function useToolQuota(opts: { poll?: boolean } = {}) {
  const { poll = true } = opts;
  const [rows, setRows] = useState<UsageQuotaEntry[] | null>(() => memo.rows);
  const [cards, setCards] = useState<Record<string, ToolCardState>>(restoredCards);
  const [active, setActive] = useState(() => memo.active);
  const [now, setNow] = useState(() => Date.now());
  const alive = useRef(true);

  const syncFromMemo = useCallback(() => {
    if (!alive.current) return;
    setRows(memo.rows);
    setCards(restoredCards());
    setActive(memo.active);
    setNow(Date.now());
  }, []);

  const load = useCallback(
    () =>
      Promise.all([usageClient.quota(), usageClient.state().catch(() => null)])
        .then(([r, st]) => {
          writeMemoRows(Array.isArray(r) ? r : []);
          if (st?.settings) memo.active = st.settings.activeQuotaRefresh !== false;
          notifyMemoChange();
        })
        .catch(() => {
          if (memo.rows === null) writeMemoRows([]);
          notifyMemoChange();
        }),
    [],
  );

  useEffect(() => {
    alive.current = true;
    rowListeners.add(syncFromMemo);
    if (!usageClient.available()) {
      return () => {
        alive.current = false;
        rowListeners.delete(syncFromMemo);
      };
    }
    void load();
    const off = usageClient.onChanged(() => void load());
    const timer = poll ? setInterval(() => void load(), 30_000) : null;
    return () => {
      alive.current = false;
      rowListeners.delete(syncFromMemo);
      off();
      if (timer) clearInterval(timer);
    };
  }, [load, poll, syncFromMemo]);

  const refreshTool = useCallback(async (id: UsageQuotaTool) => {
    const existing = inflightTools.get(id);
    if (existing) {
      await existing;
      return;
    }
    patchMemoCard(id, { phase: 'loading', note: null });

    const task = (async () => {
      try {
        const r = await usageClient.quotaRefresh(id);
        mergeMemoEntry(id, r);
        const res = r.tools[id];
        const note = res ? refreshNote(id, res) : null;
        patchMemoCard(id, {
          phase: note?.tone === 'err' ? 'error' : 'ok',
          note,
          refreshedAt: Date.now(),
        });
      } catch (e) {
        patchMemoCard(id, {
          phase: 'error',
          note: { tone: 'err', text: e instanceof Error ? e.message : String(e) },
          refreshedAt: Date.now(),
        });
      } finally {
        inflightTools.delete(id);
        notifyMemoChange();
      }
    })();

    inflightTools.set(id, task);
    notifyMemoChange();
    await task;
  }, []);

  const refreshAll = useCallback(async () => {
    if (inflightAll) {
      await inflightAll;
      return;
    }
    const ids = USAGE_QUOTA_TOOLS.filter(
      (id) => (memo.rows ?? rows)?.some((e) => e.id === id) ?? true,
    );
    for (const id of ids) patchMemoCard(id, { phase: 'loading', note: null });

    const task = (async () => {
      try {
        const r = await usageClient.quotaRefresh();
        writeMemoRows(r.entries);
        for (const id of ids) {
          const res = r.tools[id];
          const note = res ? refreshNote(id, res) : null;
          patchMemoCard(id, {
            phase: note?.tone === 'err' ? 'error' : 'ok',
            note,
            refreshedAt: Date.now(),
          });
        }
      } catch (e) {
        const text = e instanceof Error ? e.message : String(e);
        for (const id of ids) {
          patchMemoCard(id, {
            phase: 'error',
            note: { tone: 'err', text },
            refreshedAt: Date.now(),
          });
        }
      } finally {
        inflightAll = null;
        notifyMemoChange();
      }
    })();

    inflightAll = task;
    notifyMemoChange();
    await task;
  }, [rows]);

  const anyLoading = Object.values(cards).some((c) => c.phase === 'loading');

  return { rows, cards, active, now, load, refreshTool, refreshAll, anyLoading };
}
