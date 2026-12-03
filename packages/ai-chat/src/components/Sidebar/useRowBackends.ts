/**
 * 侧栏每一行的 agent 底座（项目树每行标题左侧常驻的图标用）。
 *
 * 跟「当前会话」无关：每行都画自己那一行的底座。CLI 标签会话本来就是那个底座，直接用会话自己的
 * backend；Nomi 对话的会话元信息里 backend 恒为 'nomi'，真正的底座在托管运行时里（接管成
 * Claude Code / Codex… 或改回 Nomi 自己的 API），所以只对「托管中」的会话查一次 runtimeState，并订阅
 * runtimeChanged / 会话变更，底座一换图标就跟着换；接管 / 切回后内核会发 conversations.changed
 * （source: runtime），也会重新查。
 */
import { useEffect, useMemo, useState } from 'react';

import { api, hasTransport } from '../../services/api';
import { CONVERSATIONS_CHANGED_EVENT } from '../../services/conversationStore';
import type { ConversationBackend } from '../../types/chat';
import { isConversationBackend } from '../../types/chat';

type Store = { isManaged?: (id: string) => boolean } | undefined;

/** 运行时底座的字符串 → 端点：'api' 是 Nomi 自己的模型，其余按内置 agent 认，认不出就当 Nomi */
export function runtimeBackendToEndpoint(backend: string | undefined): ConversationBackend {
  if (!backend || backend === 'api') return 'nomi';
  return isConversationBackend(backend) ? backend : 'nomi';
}

/** 每行至少要带会话 id 和它元信息里的底座 */
type RowMeta = { id: string; backend: ConversationBackend };

/**
 * 侧栏整个列表的「行 → 实际底座」映射：一次查完所有被接管的会话，行组件只读结果，
 * 不再各自订阅运行时（100 行也只发有限的几次 runtimeState）。
 */
export function useRowBackends(
  items: readonly RowMeta[],
  store: Store,
): ReadonlyMap<string, ConversationBackend> {
  const [runtime, setRuntime] = useState<Readonly<Record<string, ConversationBackend>>>({});
  const [rev, setRev] = useState(0);
  // 任何会话列表或托管状态变更都递增 rev，让 managedKey 及时感知新接管或取消托管
  useEffect(() => {
    const bump = () => setRev((n) => n + 1);
    window.addEventListener(CONVERSATIONS_CHANGED_EVENT, bump);
    return () => window.removeEventListener(CONVERSATIONS_CHANGED_EVENT, bump);
  }, []);

  // 只有被接管成 CLI 的 Nomi 会话要问运行时；拼成一个键，让 effect 只在「要查的集合」变了才重跑
  const managedIds = useMemo(
    () => items.filter((x) => x.backend === 'nomi' && store?.isManaged?.(x.id)).map((x) => x.id),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- rev 触发重新读取 store.isManaged 状态
    [items, store, rev],
  );
  const managedKey = managedIds.join('\u0000');

  useEffect(() => {
    const managedSet = new Set(managedIds);
    // 取消托管后立刻清掉残留的旧底座映射，避免行首图标卡死
    setRuntime((prev) => {
      let changed = false;
      const next: Record<string, ConversationBackend> = {};
      for (const [k, v] of Object.entries(prev)) {
        if (managedSet.has(k)) next[k] = v;
        else changed = true;
      }
      return changed ? next : prev;
    });
    if (!hasTransport()) return;
    let alive = true;
    const put = (id: string, backend: string) => {
      const backend2 = runtimeBackendToEndpoint(backend);
      setRuntime((prev) => (prev[id] === backend2 ? prev : { ...prev, [id]: backend2 }));
    };
    const load = () => {
      if (!managedKey || typeof api.conversations?.runtimeState !== 'function') return;
      for (const id of managedIds) {
        if (store?.isManaged && !store.isManaged(id)) {
          if (alive) put(id, 'api');
          continue;
        }
        void api.conversations.runtimeState({ id }).then(
          (st) => {
            if (alive) put(id, st.backend);
          },
          () => {
            if (alive) put(id, 'api');
          },
        );
      }
    };
    load();
    const off =
      typeof api.on === 'function'
        ? api.on('conversations.runtimeChanged', (state) => {
            if (!managedSet.has(state.id) && !(store?.isManaged?.(state.id) ?? false)) return;
            setRuntime((prev) => {
              const backend = runtimeBackendToEndpoint(state.backend);
              return prev[state.id] === backend ? prev : { ...prev, [state.id]: backend };
            });
          })
        : () => undefined;
    return () => {
      alive = false;
      off();
    };
  }, [managedIds, managedKey, store, rev]);

  return useMemo(() => {
    const m = new Map<string, ConversationBackend>();
    for (const x of items) {
      const managed = x.backend === 'nomi' && (store?.isManaged?.(x.id) ?? false);
      m.set(
        x.id,
        x.backend === 'nomi' ? (managed ? (runtime[x.id] ?? 'nomi') : 'nomi') : x.backend,
      );
    }
    return m;
    // items 变了或运行时结果变了才重建；行组件只拿自己那条字符串，不受 map 引用影响
  }, [items, runtime, store, rev]);
}
