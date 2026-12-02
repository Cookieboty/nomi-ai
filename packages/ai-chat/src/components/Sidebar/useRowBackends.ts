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
  // 只有被接管成 CLI 的 Nomi 会话要问运行时；拼成一个键，让 effect 只在「要查的集合」变了才重跑
  const managedKey = items
    .filter((x) => x.backend === 'nomi' && store?.isManaged?.(x.id))
    .map((x) => x.id)
    .join('\u0000');

  useEffect(() => {
    // CLI 标签会话的底座就是它自己；没有契约的会话运行时（浏览器预览 / 旧内核）底座就是 Nomi 自己
    if (!managedKey || !hasTransport()) return;
    if (typeof api.conversations?.runtimeState !== 'function') return;
    const ids = managedKey.split('\u0000');
    let alive = true;
    const put = (id: string, backend: string) => {
      const backend2 = runtimeBackendToEndpoint(backend);
      setRuntime((prev) => (prev[id] === backend2 ? prev : { ...prev, [id]: backend2 }));
    };
    const load = () => {
      for (const id of ids) {
        // 已经不是托管会话了：底座就是 Nomi 自己，不必查运行时（查了也会报「不是托管会话」）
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
            if (!ids.includes(state.id)) return;
            setRuntime((prev) => {
              const backend = runtimeBackendToEndpoint(state.backend);
              return prev[state.id] === backend ? prev : { ...prev, [state.id]: backend };
            });
          })
        : () => undefined;
    window.addEventListener(CONVERSATIONS_CHANGED_EVENT, load);
    return () => {
      alive = false;
      off();
      window.removeEventListener(CONVERSATIONS_CHANGED_EVENT, load);
    };
  }, [managedKey, store]);

  return useMemo(() => {
    const m = new Map<string, ConversationBackend>();
    for (const x of items)
      m.set(x.id, x.backend === 'nomi' ? (runtime[x.id] ?? 'nomi') : x.backend);
    return m;
    // items 变了或运行时结果变了才重建；行组件只拿自己那条字符串，不受 map 引用影响
  }, [items, runtime]);
}
