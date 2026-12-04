/**
 * 观察外部（例如手机端 mobilecp）触发的托管会话运行时状态变化与历史落盘通知：
 * - 当外部正在运行某托管会话而本窗口没有本地发起的 activeStream 时，将该会话标记为忙碌并实时投影用户消息与流式草稿；
 * - 外部轮次结束时自动刷新权威消息与 convStore 缓存，避免桌面端误插「这一轮没有完成…重启了」错误卡；
 * - 收到外部 `conversations.changed`（如底座切换提示消息）且不在流式中时自动刷新当前展示会话。
 */
import { useCallback, useEffect, useRef, type Dispatch, type MutableRefObject } from 'react';

import { api, hasTransport } from '../services/api';
import {
  isActiveManagedPhase,
  projectManagedDraftMessage,
  type ManagedRuntimeState,
} from '../services/managedMainChat';
import type { ChatMessage } from '../types/chat';
import type { IPCClient } from '../types/ipc';

import { convoKey, type AiChatAction, type ConvoOutcome } from './aiChatState';
import { newReqId, type ActiveStream, type InflightTurn } from './chatTurn';

interface ExternalRun {
  reqId: string;
  attemptId: string;
  generation: number;
  startedAt: number;
  rev: number;
  baseMessages: ChatMessage[] | null;
  basePromise: Promise<ChatMessage[]> | null;
  controller: AbortController;
}

export interface ExternalManagedSyncOptions {
  ipcClient: IPCClient;
  dispatch: Dispatch<AiChatAction>;
  activeStream: MutableRefObject<Map<string, ActiveStream>>;
  inflight: MutableRefObject<Map<string, InflightTurn>>;
  loadChatHistory: () => Promise<void>;
}

/** 订阅 `conversations.runtimeChanged` 与 `conversations.changed`，同步外部发起的托管会话轮次。 */
export function useExternalManagedSync({
  ipcClient,
  dispatch,
  activeStream,
  inflight,
  loadChatHistory,
}: ExternalManagedSyncOptions): (state: ManagedRuntimeState) => void {
  const externalRuns = useRef(new Map<string, ExternalRun>());
  const loadHistoryRef = useRef(loadChatHistory);
  loadHistoryRef.current = loadChatHistory;

  const cleanupRun = useCallback(
    (id: string, run: ExternalRun) => {
      const key = convoKey(id);
      externalRuns.current.delete(id);
      if (activeStream.current.get(key)?.reqId === run.reqId) {
        activeStream.current.delete(key);
      }
      if (inflight.current.get(key)?.reqId === run.reqId) {
        inflight.current.delete(key);
      }
    },
    [activeStream, inflight],
  );

  const handleRuntimeState = useCallback(
    async (state: ManagedRuntimeState, alive: () => boolean = () => true) => {
      const id = state?.id;
      if (!id || !alive()) return;
      const key = convoKey(id);
      const existingStream = activeStream.current.get(key);
      if (existingStream && !existingStream.external) {
        return;
      }

      if (isActiveManagedPhase(state.phase)) {
        const attemptId = state.token?.attemptId ?? `ext_${state.generation ?? 0}`;
        let run = externalRuns.current.get(id);
        if (!run || run.attemptId !== attemptId) {
          const reqId = newReqId();
          const controller = new AbortController();
          const generation = state.generation ?? 0;
          controller.signal.addEventListener(
            'abort',
            () => {
              void api.conversations.runtimeCancel({ id }).catch(() => undefined);
            },
            { once: true },
          );
          run = {
            reqId,
            attemptId,
            generation,
            startedAt: Date.now(),
            rev: 0,
            baseMessages: null,
            basePromise: null,
            controller,
          };
          externalRuns.current.set(id, run);
          activeStream.current.set(key, {
            reqId,
            convoId: id,
            controller,
            external: true,
          });
          dispatch({ type: 'SET_LOADING', payload: true, convoId: id });
          dispatch({ type: 'SET_STREAMING', payload: true, convoId: id });
          void ipcClient
            .conversationStore?.()
            ?.refreshManaged?.(id)
            ?.catch(() => undefined);
        } else {
          run.generation = state.generation ?? run.generation;
        }

        const rev = ++run.rev;
        let baseMessages = run.baseMessages;
        if (baseMessages === null) {
          if (!run.basePromise) {
            run.basePromise = api.conversations.messages({ id }).then(
              (res) => {
                const fetched = (res.messages ?? []) as unknown as ChatMessage[];
                if (run && externalRuns.current.get(id) === run) {
                  run.baseMessages = fetched;
                  run.basePromise = null;
                }
                return fetched;
              },
              () => {
                if (run) run.basePromise = null;
                return [] as ChatMessage[];
              },
            );
          }
          baseMessages = await run.basePromise;
          if (!alive() || externalRuns.current.get(id) !== run || run.rev !== rev) return;
        }

        const draft = projectManagedDraftMessage(state, run.startedAt);
        const tailUsers = baseMessages.length
          ? baseMessages.slice(-1).filter((m) => m.role === 'user')
          : [];
        const liveTail = draft ? [...tailUsers, draft] : tailUsers;
        if (liveTail.length) {
          inflight.current.set(key, { reqId: run.reqId, convoId: id, messages: liveTail });
        }
        if (ipcClient.currentConversationId?.() === id) {
          dispatch({
            type: 'SET_MESSAGES',
            payload: draft ? [...baseMessages, draft] : baseMessages,
            convoId: id,
          });
        }
        return;
      }

      const run = externalRuns.current.get(id);
      if (!run) return;
      cleanupRun(id, run);
      await ipcClient
        .conversationStore?.()
        ?.refreshManaged?.(id)
        ?.catch(() => undefined);
      const outcome: ConvoOutcome =
        state.phase === 'completed' || state.phase === 'idle'
          ? 'done'
          : state.phase === 'canceled'
            ? 'stopped'
            : 'error';
      if (!alive()) return;
      dispatch({ type: 'SET_STREAMING', payload: false, convoId: id });
      dispatch({ type: 'SET_LOADING', payload: false, convoId: id, outcome });

      if (ipcClient.currentConversationId?.() === id) {
        if (state.phase === 'uncertain' || state.phase === 'failed-pre-submit') {
          void loadHistoryRef.current();
          return;
        }
        const res = await api.conversations.messages({ id }).catch(() => null);
        if (!alive() || ipcClient.currentConversationId?.() !== id) return;
        if (res && Array.isArray(res.messages)) {
          dispatch({
            type: 'SET_MESSAGES',
            payload: res.messages as unknown as ChatMessage[],
            convoId: id,
          });
        } else {
          void loadHistoryRef.current();
        }
      }
    },
    [activeStream, cleanupRun, dispatch, inflight, ipcClient],
  );

  useEffect(() => {
    if (!hasTransport() || typeof api.on !== 'function') return;
    let alive = true;
    const isAlive = () => alive;
    const offRuntime = api.on('conversations.runtimeChanged', (payload) => {
      void handleRuntimeState(payload as ManagedRuntimeState, isAlive);
    });

    let reloadTimer: ReturnType<typeof setTimeout> | undefined;
    const offChanged = api.on('conversations.changed', (payload) => {
      if (!alive) return;
      const evt = payload as { source?: string; ids?: string[] } | undefined;
      if (evt?.source === 'desktop-view') return;
      const currentId = ipcClient.currentConversationId?.();
      if (!currentId) return;
      if (Array.isArray(evt?.ids) && evt.ids.length > 0 && !evt.ids.includes(currentId)) return;
      const key = convoKey(currentId);
      if (activeStream.current.has(key) || externalRuns.current.has(currentId)) return;
      if (reloadTimer !== undefined) clearTimeout(reloadTimer);
      reloadTimer = setTimeout(() => {
        reloadTimer = undefined;
        if (!alive) return;
        const liveCurrent = ipcClient.currentConversationId?.();
        if (!liveCurrent) return;
        const liveKey = convoKey(liveCurrent);
        if (activeStream.current.has(liveKey) || externalRuns.current.has(liveCurrent)) return;
        void loadHistoryRef.current();
      }, 50);
    });

    const runsSnapshot = externalRuns.current;
    return () => {
      alive = false;
      if (reloadTimer !== undefined) clearTimeout(reloadTimer);
      offRuntime();
      offChanged();
      for (const [id, run] of runsSnapshot.entries()) {
        cleanupRun(id, run);
      }
    };
  }, [activeStream, cleanupRun, handleRuntimeState, ipcClient]);

  return useCallback(
    (state: ManagedRuntimeState) => {
      void handleRuntimeState(state);
    },
    [handleRuntimeState],
  );
}
