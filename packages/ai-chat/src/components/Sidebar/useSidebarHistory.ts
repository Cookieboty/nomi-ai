import { useCallback, useMemo } from 'react';

import type { useHarnessTabs } from '../../contexts/HarnessTabsContext';
import { useCliHistory } from '../../hooks/useCliHistory';
import { MAIN_TAB_ID } from '../../services/harnessClient';
import {
  HISTORY_BACKENDS,
  type HistoryBackend,
  type HistorySession,
} from '../../services/historyClient';

import type { Meta } from './types';

type Tabs = ReturnType<typeof useHarnessTabs>;

interface SidebarHistoryOptions {
  isDev: boolean;
  list: Meta[];
  bins: Record<string, string | null>;
  tabs: Tabs;
}

/**
 * 侧栏的本机历史：磁盘历史、已打开会话键与历史过滤。
 * 项目树全项目唯一，不再按端点分页筛选，历史与最近会话合并展示。
 */
export function useSidebarHistory({ isDev, list, bins, tabs }: SidebarHistoryOptions) {
  // 开发模式：磁盘上的 CLI 历史会话（每端 50 条一页）
  const histBackends = useMemo(() => HISTORY_BACKENDS.filter((b) => Boolean(bins[b])), [bins]);
  const tabsKey = (tabs.state?.tabs ?? []).map((x) => `${x.id}:${x.cliSessionId ?? ''}`).join('|');
  const history = useCliHistory(isDev, histBackends, tabsKey);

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
    (backend?: HistoryBackend) => history.items(backend).filter((h) => !openSessionKeys.has(h.key)),
    [history, openSessionKeys],
  );

  const histScope: HistoryBackend | undefined = undefined;
  // 磁盘历史扫描由主进程按各 CLI 的本地格式完成，包含 Grok 的 updates.jsonl。
  const histScopeSupported = true;
  const histItems: HistorySession[] = historyItems(undefined);

  // 本机历史随最近的会话合在同一个列表里：Nomi 没有磁盘历史，不显示
  const histVisible = isDev && history.available && histBackends.length > 0;
  const histScanning = histVisible && histItems.length === 0 && history.loading && !history.loaded;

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
  };
}
