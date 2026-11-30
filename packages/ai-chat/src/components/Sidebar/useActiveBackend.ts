/**
 * 当前会话实际使用的 agent 底座（侧栏标题左侧的图标用）。
 *
 * Nomi 对话的会话元信息里 backend 恒为 'nomi'，真正的底座在托管运行时里（接管成 Claude Code / Codex…
 * 或改回 Nomi 自己的 API）。这里按「托管中」查一次 runtimeState，并订阅 runtimeChanged / 会话变更，
 * 底座一换图标就跟着换；接管 / 切回后内核会发 conversations.changed（source: runtime），也会重新查。
 * CLI 标签会话本来就是那个底座，直接用会话自己的 backend。
 */
import { useEffect, useState } from 'react';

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

export function useActiveBackend(
  id: string | undefined,
  metaBackend: ConversationBackend | undefined,
  store: Store,
): ConversationBackend | undefined {
  const [runtime, setRuntime] = useState<ConversationBackend | undefined>(undefined);
  // 换了会话：先回到会话自己的底座，运行时的结果到了再覆盖（渲染期重置，避免一帧显示上一个会话的底座）
  const [runtimeFor, setRuntimeFor] = useState(id);
  if (runtimeFor !== id) {
    setRuntimeFor(id);
    setRuntime(undefined);
  }

  useEffect(() => {
    if (!id || !metaBackend) return;
    // CLI 标签会话的底座就是它自己，不需要问运行时；没有契约的会话运行时
    //（浏览器预览 / 旧内核）底座就是 Nomi 自己，一律保持默认的 'nomi'，不在这里同步 setState。
    if (metaBackend !== 'nomi' || !hasTransport()) return;
    if (typeof api.conversations?.runtimeState !== 'function') return;
    let alive = true;
    const load = () => {
      // 不是托管会话：底座就是 Nomi 自己，不必查运行时（查了也会报「不是托管会话」）
      if (store?.isManaged && !store.isManaged(id)) {
        if (alive) setRuntime('nomi');
        return;
      }
      void api.conversations.runtimeState({ id }).then(
        (st) => {
          if (alive) setRuntime(runtimeBackendToEndpoint(st.backend));
        },
        () => {
          if (alive) setRuntime('nomi');
        },
      );
    };
    load();
    const off =
      typeof api.on === 'function'
        ? api.on('conversations.runtimeChanged', (state) => {
            if (state.id !== id) return;
            setRuntime(runtimeBackendToEndpoint(state.backend));
          })
        : () => undefined;
    window.addEventListener(CONVERSATIONS_CHANGED_EVENT, load);
    return () => {
      alive = false;
      off();
      window.removeEventListener(CONVERSATIONS_CHANGED_EVENT, load);
    };
  }, [id, metaBackend, store]);

  if (!metaBackend) return undefined;
  return metaBackend === 'nomi' ? (runtime ?? 'nomi') : metaBackend;
}
