import { useCallback, useMemo } from 'react';

import type { useHarnessTabs } from '../../contexts/HarnessTabsContext';
import { useCliHistory } from '../../hooks/useCliHistory';
import { MAIN_TAB_ID } from '../../services/harnessClient';
import {
  HISTORY_BACKENDS,
  type HistoryBackend,
  type HistorySession,
} from '../../services/historyClient';
import type { ConversationBackend } from '../../types/chat';

import type { Meta } from './types';

type Tabs = ReturnType<typeof useHarnessTabs>;

interface SidebarHistoryOptions {
  isDev: boolean;
  list: Meta[];
  bins: Record<string, string | null>;
  tabs: Tabs;
  /** 顶部图标条当前选中的 agent（null = 全部）：本机历史跟着一起隔离 */
  activeAgent?: ConversationBackend | null;
}

/**
 * 侧栏的本机历史：磁盘历史、已打开会话键与历史过滤。
 * 项目树全项目唯一，但顶部选中某个 agent 时，磁盘历史也只显示这个 agent 的会话。
 */
export function useSidebarHistory({ isDev, list, bins, tabs, activeAgent }: SidebarHistoryOptions) {
  // 开发模式：磁盘上的 CLI 历史会话（每端 50 条一页）
  // 数据还是按已装端点全量拉（切回去不用再等），展示与搜索按当前 agent 收窄。
  const installed = useMemo(() => HISTORY_BACKENDS.filter((b) => Boolean(bins[b])), [bins]);
  // Nomi 没有磁盘历史：筛它时这一段整段不出现
  const scope = activeAgent ?? null;
  const cliScope = scope && scope !== 'nomi' ? scope : null;
  const histBackends = useMemo(
    () => (scope === 'nomi' ? [] : cliScope ? installed.filter((b) => b === cliScope) : installed),
    [installed, scope, cliScope],
  );
  const tabsKey = (tabs.state?.tabs ?? []).map((x) => `${x.id}:${x.cliSessionId ?? ''}`).join('|');
  const history = useCliHistory(isDev, installed, tabsKey);

  // 镜像条目与本机历史使用同一个稳定键：CLI 后端 + 原生会话 id。
  // 主进程会尽量提前排除已打开的会话，但这里还要防住历史扫描与标签同步的竞态，
  // 也要覆盖搜索索引返回得比侧栏列表更早的情况。
  const openSessionKeys = useMemo(() => {
    const keys = new Set(
      list.filter((c) => c.tabId && c.cliSessionId).map((c) => `${c.backend}:${c.cliSessionId}`),
    );
    // 标签状态先于 ConversationStore 镜像到达时，也要立即隐藏本机历史。
    for (const tab of tabs.state?.tabs ?? []) {
      if (tab.id !== MAIN_TAB_ID && tab.cliSessionId)
        keys.add(`${tab.backend}:${tab.cliSessionId}`);
    }
    return keys;
  }, [list, tabs.state]);

  const historyItems = useCallback(
    (backend?: HistoryBackend) =>
      history
        .items(backend)
        .filter((h) => !openSessionKeys.has(h.key) && (!scope || h.backend === scope)),
    [history, openSessionKeys, scope],
  );

  const histScope: HistoryBackend | undefined = undefined;
  // 磁盘历史扫描由主进程按各 CLI 的本地格式完成，包含 Grok 的 updates.jsonl。
  const histScopeSupported = true;
  const histItems: HistorySession[] = historyItems(undefined);

  // 本机历史随最近的会话合在同一个列表里：Nomi 没有磁盘历史，不显示
  const histVisible = isDev && history.available && histBackends.length > 0;
  const histScanning = histVisible && histItems.length === 0 && history.loading && !history.loaded;
  // 「加载更多」也只翻当前 agent 的那一页（否则会一次把别的 agent 也翻上去）
  const histHasMore = useCallback(
    () => (cliScope ? history.hasMore(cliScope as HistoryBackend) : history.hasMore()),
    [history, cliScope],
  );
  const histLoadMore = useCallback(() => {
    if (cliScope) history.loadMore(cliScope as HistoryBackend);
    else history.loadMore();
  }, [history, cliScope]);

  return {
    histBackends,
    tabsKey,
    history,
    openSessionKeys,
    historyItems,
    histScope,
    histScopeSupported,
    histItems,
    histVisible,
    histScanning,
    histHasMore,
    histLoadMore,
  };
}
