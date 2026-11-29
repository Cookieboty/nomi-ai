/**
 * HarnessTabsContext 的消息缓存、LRU 回收、工作目录变更失效与 ACP 斜杠命令拉取。
 */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';

import { startupBrandIntro } from '../components/BrandIntro/state';
import {
  MAIN_TAB_ID,
  harnessClient,
  type AcpSlashCommand,
  type HarnessLiveEvent,
  type HarnessTabMessage,
  type HarnessTabsState,
} from '../services/harnessClient';

import { createExternalStore, type ExternalStore } from './externalStore';

/** 内存里最多缓存几个标签的消息（含当前）：其余切走后丢弃，回来时重新从主进程读取 */
const MAX_CACHED_TABS = 4;

export type CacheStore = ExternalStore<Record<string, HarnessTabMessage[]>>;

export function createCacheStore(): CacheStore {
  return createExternalStore<Record<string, HarnessTabMessage[]>>({});
}

export interface CommandsStore extends ExternalStore<Record<string, AcpSlashCommand[]>> {
  setTab(tabId: string, commands: AcpSlashCommand[]): void;
  deleteTab(tabId: string): void;
}

export function createCommandsStore(): CommandsStore {
  const base = createExternalStore<Record<string, AcpSlashCommand[]>>({});
  return {
    get: base.get,
    set: base.set,
    subscribe: base.subscribe,
    setTab(tabId, commands) {
      base.set({ ...base.get(), [tabId]: commands });
    },
    deleteTab(tabId) {
      const current = base.get();
      if (!(tabId in current)) return;
      const next = { ...current };
      delete next[tabId];
      base.set(next);
    },
  };
}

export interface TabCacheApi {
  pin(id: string): void;
  unpin(id: string): void;
  seed(id: string, list: HarnessTabMessage[]): void;
}

export const EMPTY_CACHE_STORE = createCacheStore();
export const EMPTY_COMMANDS_STORE = createCommandsStore();
export const EMPTY_COMMANDS: readonly AcpSlashCommand[] = [];
export const EMPTY_MESSAGES: HarnessTabMessage[] = [];
export const EMPTY_PIN: TabCacheApi = { pin() {}, unpin() {}, seed() {} };

export interface UseHarnessTabCacheOptions {
  available: boolean;
  state: HarnessTabsState | null;
  activeId: string;
  isCliTab: boolean;
}

/** 管理 CLI 标签的消息缓存（LRU + pin）、cwd 失效与 ACP 斜杠命令拉取 */
export function useHarnessTabCache({
  available,
  state,
  activeId,
  isCliTab,
}: UseHarnessTabCacheOptions) {
  const [cache, setCache] = useState<Record<string, HarnessTabMessage[]>>({});
  const [cacheStore] = useState(createCacheStore);
  useLayoutEffect(() => {
    cacheStore.set(cache);
  }, [cache, cacheStore]);

  /** 每个标签最近一次已观察到的工作目录；换目录即丢弃旧会话的渲染缓存。 */
  const cwdRef = useRef<Record<string, string>>({});
  const [commandsStore] = useState(createCommandsStore);
  const fetchedCmdTabsRef = useRef<Set<string>>(new Set());

  // 标签工作目录变化时清除对应缓存
  useEffect(() => {
    if (!state) return;
    const previous = cwdRef.current;
    const changed = state.tabs
      .filter((tab) => previous[tab.id] !== undefined && previous[tab.id] !== tab.cwd)
      .map((tab) => tab.id);
    cwdRef.current = Object.fromEntries(state.tabs.map((tab) => [tab.id, tab.cwd]));
    if (!changed.length) return;
    setCache((cur) => {
      let next: Record<string, HarnessTabMessage[]> | null = null;
      for (const id of changed) {
        if (!cur[id]) continue;
        next ??= { ...cur };
        delete next[id];
      }
      return next ?? cur;
    });
  }, [state]);

  // 切到 CLI 标签时拉取消息（首次）
  useEffect(() => {
    if (!available || !isCliTab || cache[activeId]) return;
    void harnessClient
      .tabMessages(activeId)
      .then((list) => setCache((cur) => ({ ...cur, [activeId]: list })))
      .catch(() => startupBrandIntro.taskDone('tabs'));
  }, [available, isCliTab, activeId, cache]);

  useEffect(() => {
    if (state && (!isCliTab || cache[activeId])) startupBrandIntro.taskDone('tabs');
  }, [state, isCliTab, activeId, cache]);

  // 切到 CLI 标签时补拉一次缓存的 ACP 斜杠命令（每标签首次）
  useEffect(() => {
    if (!available || !isCliTab || fetchedCmdTabsRef.current.has(activeId)) return;
    fetchedCmdTabsRef.current.add(activeId);
    void harnessClient
      .tabCommands(activeId)
      .then((res) => {
        if (Array.isArray(res?.commands) && res.commands.length > 0) {
          commandsStore.setTab(activeId, res.commands);
        }
      })
      .catch(() => undefined);
  }, [available, isCliTab, activeId, commandsStore]);

  // 缓存只留最近用过的几个标签：切走后不再占内存，回来时重新读取。
  // 侧栏钉住的标签（委派会话）不在当前标签里，也不能被这轮回收丢掉。
  const recentRef = useRef<string[]>([]);
  const pinsRef = useRef(new Set<string>());
  useEffect(() => {
    recentRef.current = [activeId, ...recentRef.current.filter((x) => x !== activeId)].slice(
      0,
      MAX_CACHED_TABS,
    );
    setCache((cur) => {
      const keep = new Set([...recentRef.current, ...pinsRef.current]);
      const keys = Object.keys(cur);
      if (keys.every((k) => keep.has(k))) return cur;
      const next: Record<string, HarnessTabMessage[]> = {};
      for (const k of keys) if (keep.has(k) && cur[k]) next[k] = cur[k]!;
      return next;
    });
  }, [activeId, cache]);

  const tabCacheApi = useMemo<TabCacheApi>(
    () => ({
      pin(id: string) {
        pinsRef.current.add(id);
      },
      unpin(id: string) {
        pinsRef.current.delete(id);
      },
      seed(id: string, list: HarnessTabMessage[]) {
        setCache((cur) => (cur[id] ? cur : { ...cur, [id]: list }));
      },
    }),
    [],
  );

  const dropTabCache = useCallback(
    (id: string) => {
      if (id === MAIN_TAB_ID) return;
      fetchedCmdTabsRef.current.delete(id);
      commandsStore.deleteTab(id);
      setCache((cur) => {
        const next = { ...cur };
        delete next[id];
        return next;
      });
    },
    [commandsStore],
  );

  const applyRawCommands = useCallback(
    (raw: unknown) => {
      const ev = raw as Partial<HarnessLiveEvent> | null;
      if (
        ev &&
        typeof ev.tabId === 'string' &&
        ev.type === 'commands' &&
        Array.isArray(ev.commands)
      ) {
        commandsStore.setTab(ev.tabId, ev.commands);
      }
    },
    [commandsStore],
  );

  return {
    cache,
    setCache,
    cacheStore,
    commandsStore,
    tabCacheApi,
    dropTabCache,
    applyRawCommands,
  };
}
