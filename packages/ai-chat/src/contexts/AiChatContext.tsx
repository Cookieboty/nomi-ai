import type { ClientAIClient } from '@nomi-ai/ai-sdk-client';
import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';

import { startupBrandIntro } from '../components/BrandIntro/state';
import { api, hasTransport } from '../services/api';
import { notifyConversationsChanged, type ConversationStore } from '../services/conversationStore';
import { splitSteerContent } from '../services/history';
import { createIPCClient } from '../services/IPCClient';
import { applyManagedDefaultToConversation } from '../services/managedDefaultRuntime';
import { isActiveManagedPhase, type ManagedRuntimeState } from '../services/managedMainChat';
import { stopReplySpeech } from '../services/replySpeech';
import type { ImageAttachment } from '../services/screenClient';
import type { ChatConfig, ChatMessage } from '../types/chat';

import {
  aiChatReducer,
  buildInitialState,
  busyIn,
  convoKey,
  errorMessage,
  type AiChatAction,
  type AiChatState,
  type ConvoOutcome,
} from './aiChatState';
import { AiChatStoreContext, createAiChatStore, type AiChatStoreContextValue } from './aiChatStore';
import {
  openTurn,
  recoverSteerMessages,
  upsertById,
  withDeliveredSteers,
  withInterruptedReply,
  type ActiveStream,
  type InflightTurn,
} from './chatTurn';
import { compactHistory } from './compactHistory';
import { useNomiSteer, type SteerLedger } from './nomiSteer';
import { useAiChatBridges, type SendStreamFn } from './useAiChatBridges';
import { useMemoryIngest } from './useChatMemory';
import { useChatSends } from './useChatSends';
import { useExternalManagedSync } from './useExternalManagedSync';

export interface AiChatActionsValue {
  dispatch: React.Dispatch<AiChatAction>;
  actions: AiChatActions;
}

interface AiChatContextType extends AiChatActionsValue {
  state: AiChatState;
}

export interface AiChatActions {
  sendMessage: (content: string) => Promise<void>;
  sendStreamMessage: (
    content: string,
    images?: ImageAttachment[],
    override?: { history: ChatMessage[] },
  ) => Promise<void>;
  /** 将正在进行中的前台 Nomi 长程流主动转入后台持续执行 */
  handoffCurrentToBackground: () => Promise<string | null>;
  /** 直接发送一条任务到后台持续执行（如 `/bg` 命令） */
  sendAsBackgroundTask: (text: string) => Promise<string | null>;
  /**
   * 从某条用户消息重新来过（重新生成 / 编辑重发）：丢弃它及之后的消息，
   * 用原文（或 newText）重新发送；运行中无操作。
   */
  resendFrom: (userMessageId: string, newText?: string) => Promise<void>;
  /**
   * `/compact`：把当前 Nomi 对话较早的部分压缩成摘要。
   * 返回 done / nothing（没有可压缩的）/ busy（正在回复）/ failed（附原因）
   */
  compactConversation: (instructions?: string) => Promise<{
    status: 'done' | 'nothing' | 'busy' | 'failed';
    error?: string;
  }>;
  /** 停止当前流式生成：中止上游请求，已生成的内容落盘；没有进行中的流时无操作 */
  stopGeneration: () => void;
  /** 删除会话前调用：若进行中的流属于该会话则中止它（晚到的回调也不会再写回界面 / 记忆） */
  abortConversation: (convoId: string) => void;
  /** 进过这个会话：行首的「已完成」点消掉 */
  clearDone: (convoId: string) => void;
  /** 一轮进行中插入用户消息 / 有工具在跑 / 工具开始的订阅（见 contexts/nomiSteer） */
  steerStream: ReturnType<typeof useNomiSteer>['steerStream'];
  nomiToolRunning: ReturnType<typeof useNomiSteer>['nomiToolRunning'];
  onNomiToolStart: ReturnType<typeof useNomiSteer>['onNomiToolStart'];
  askKnowledge: (content: string, override?: { history: ChatMessage[] }) => Promise<void>;
  loadChatHistory: () => Promise<void>;
  clearChatHistory: () => Promise<void>;
  /** projectId：新 Nomi 对话的项目；缺省沿用当前 Nomi 对话的；notReuse：额外禁止复用的空对话 id */
  newConversation: (opts?: {
    projectId?: string | null;
    notReuse?: readonly string[];
  }) => Promise<void>;
  loadConfig: () => Promise<void>;
  updateConfig: (config: Partial<ChatConfig>) => Promise<void>;
}

const AiChatContext = createContext<AiChatStoreContextValue | undefined>(undefined);

export interface AiChatContextProviderProps {
  children: ReactNode;
  /** 由外层 <AIProvider> 提供的 ClientAIClient；若未提供则内部退化为 Mock。 */
  client?: ClientAIClient;
}

export { compactHistory, type CompactResult } from './compactHistory';
export {
  aiChatReducer,
  busyIn,
  convoKey,
  type AiChatAction,
  type AiChatState,
  type ConvoOutcome,
} from './aiChatState';
export { openTurn, type ConversationTurn } from './chatTurn';

export function AiChatContextProvider({ children, client }: AiChatContextProviderProps) {
  const [state, dispatch] = useReducer(aiChatReducer, client, buildInitialState);
  /** 首屏绑定的 client 与 IPCClient：client 未变时复用，不重复构造 */
  const [initial] = useState(() => ({ client, ipcClient: state.ipcClient }));
  // actions 保持引用稳定（useCallback）：读最新 state 一律走 ref，避免每次渲染重建 value
  const stateRef = useRef(state);
  useLayoutEffect(() => {
    stateRef.current = state;
  });
  /** 各会话进行中的流（不同会话可以同时回复）：停止只停当前会话的那一轮 */
  const activeStream = useRef(new Map<string, ActiveStream>());
  // 一轮进行中插入用户消息（只投给当前显示的会话）
  const { steerStream, nomiToolRunning, onNomiToolStart, notifyToolStart } = useNomiSteer(
    activeStream,
    () => convoKey(stateRef.current.ipcClient.currentConversationId?.()),
  );
  /**
   * 进行中这一轮的消息快照（用户消息 + 已生成的回复）：一轮结束才落盘，
   * 期间切走再切回时 loadChatHistory 从存储读不到它们，要从这里补回
   */
  const inflight = useRef(new Map<string, InflightTurn>());
  /** 这一轮里交给模型的用户插入（中途重启时补进对话记录，正常结束时随轨迹删掉，见 nomiSteer） */
  const steering = useRef<SteerLedger>(new Map());
  /** 历史加载序号：切换会话时后发起的加载为准，先发起的晚到结果直接丢弃 */
  const historySeq = useRef(0);
  /** 只按加载本身计数：新建 / 清空会话也会推进 historySeq，但不能因此让开屏的 nomi 任务永远等不到完成 */
  const historyLoadSeq = useRef(0);
  const observeExternalRuntimeRef = useRef<((state: ManagedRuntimeState) => void) | null>(null);

  // 当外部提供 ClientAIClient 时，使用绑定该 client 的 IPCClient（首屏已绑定的直接复用）；
  // 否则沿用初始化时通过工厂函数产出的实例（可能是 Mock）。
  const ipcClient = useMemo(() => {
    if (!client) return state.ipcClient;
    if (client === initial.client) return initial.ipcClient;
    return createIPCClient(client);
    // 只在 client 引用变化时重新绑定；state.ipcClient 用作首屏兜底。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [client]);

  useEffect(() => {
    if (ipcClient !== state.ipcClient) {
      dispatch({ type: 'SET_IPC_CLIENT', payload: ipcClient });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ipcClient]);

  // 长期记忆：最新消息的引用（窗口隐藏 / 新建会话时拿来做摘要）
  const { ingestCurrent, maybeIngest } = useMemoryIngest(stateRef);

  // 卸载时放弃仍在进行的流
  useEffect(
    () => () => {
      for (const a of activeStream.current.values()) a.controller.abort();
    },
    [],
  );

  const sendStreamRef = useRef<SendStreamFn | null>(null);
  useAiChatBridges({
    ipcClient,
    stateRef,
    dispatch,
    activeStream,
    inflight,
    sendStreamRef,
  });

  const {
    sendMessage,
    askKnowledge,
    sendStreamMessage,
    resendManagedMessage,
    handoffCurrentToBackground,
    sendAsBackgroundTask,
  } = useChatSends({
    stateRef,
    dispatch,
    activeStream,
    inflight,
    maybeIngest,
    notifyToolStart,
    steering,
  });
  useLayoutEffect(() => {
    sendStreamRef.current = sendStreamMessage;
  }, [sendStreamMessage]);

  const resendFrom = useCallback(
    async (userMessageId: string, newText?: string) => {
      const s = stateRef.current;
      const convoId = s.ipcClient.currentConversationId?.();
      if (busyIn(s, convoId)) return;
      const idx = s.messages.findIndex((m) => m.id === userMessageId && m.role === 'user');
      if (idx < 0) return;
      const target = s.messages[idx]!;
      // 这一轮被重启打断时，原句后面可能还跟着已经交给模型的插入：重试不能把它们丢下
      const steers: string[] = [];
      if (!newText) {
        for (let i = idx + 1; i < s.messages.length; i++) {
          const m = s.messages[i]!;
          if (m.role !== 'user' || !m.steer) break;
          steers.push(m.content);
        }
      }
      const extra = steers
        .map((c) => splitSteerContent(c).text.trim())
        .filter((text) => text && text !== (newText ?? target.content).trim());
      const body = extra.length
        ? `${newText ?? target.content}\n\n${extra.join('\n\n')}`
        : (newText ?? target.content);
      if (convoId && s.ipcClient.isManagedConversation?.(convoId)) {
        await resendManagedMessage(userMessageId, body);
        return;
      }
      const kept = s.messages.slice(0, idx);
      const store = s.ipcClient.conversationStore?.();
      if (store && convoId) store.setMessages(convoId, kept);
      dispatch({ type: 'SET_MESSAGES', payload: kept });
      // 知识库问答的消息重新生成 / 编辑重发时仍走带引用的问答，不能无提示降级成普通对话
      if (target.kb) await askKnowledge(body, { history: kept });
      else await sendStreamMessage(body, undefined, { history: kept });
    },
    [sendStreamMessage, askKnowledge, resendManagedMessage],
  );

  const compactConversation = useCallback(async (instructions?: string) => {
    const s = stateRef.current;
    if (busyIn(s, s.ipcClient.currentConversationId?.())) return { status: 'busy' as const };
    const turn = openTurn(s.ipcClient);
    dispatch({ type: 'SET_LOADING', payload: true, convoId: turn.convoId });
    let outcome: ConvoOutcome = 'done';
    try {
      const r = await compactHistory(
        s.ipcClient,
        s.messages,
        '',
        turn,
        true,
        dispatch,
        instructions,
      );
      if (r.error) {
        outcome = 'error';
        return { status: 'failed' as const, error: r.error };
      }
      return { status: r.next ? ('done' as const) : ('nothing' as const) };
    } catch (err) {
      outcome = 'error';
      throw err;
    } finally {
      dispatch({ type: 'SET_LOADING', payload: false, convoId: turn.convoId, outcome });
    }
  }, []);

  const stopGeneration = useCallback(() => {
    // 只停当前展示的会话的那一轮（别的会话还在回复不受影响）
    const a = activeStream.current.get(
      convoKey(stateRef.current.ipcClient.currentConversationId?.()),
    );
    stopReplySpeech();
    if (!a || a.controller.signal.aborted) return;
    a.controller.abort();
    // 兜底：即便客户端实现没有处理 signal，也直接通知主进程中止上游
    stateRef.current.ipcClient.abortStream?.(a.reqId);
  }, []);

  const abortConversation = useCallback((convoId: string) => {
    const a = activeStream.current.get(convoKey(convoId));
    if (!a || a.controller.signal.aborted) return;
    a.controller.abort();
    stateRef.current.ipcClient.abortStream?.(a.reqId);
  }, []);

  /** 点开会话就算看过了：把行首那个「已完成」点去掉（已经在看的会话不会重新加载历史，得单独清） */
  const clearDone = useCallback((convoId: string) => {
    dispatch({ type: 'CLEAR_DONE', convoId });
  }, []);

  // 加载对话历史
  const loadChatHistory = useCallback(async () => {
    startupBrandIntro.taskStart('nomi');
    const my = ++historySeq.current;
    const myLoad = ++historyLoadSeq.current;
    // 切换会话：停止朗读上一个会话的回复
    stopReplySpeech();
    // 换了会话：上一个会话的错误提示不再适用（#78）
    dispatch({ type: 'SET_ERROR', payload: undefined });
    try {
      const client = stateRef.current.ipcClient;
      const history = await client.getChatHistory();
      // 期间又发起了新的加载 / 清空 / 新建会话：这次结果已过期
      if (my !== historySeq.current) return;
      const convoId = client.currentConversationId?.();
      // 回到正在回复的会话：这一轮还没落盘，把它的用户消息与已生成的部分补回来
      const f = inflight.current.get(convoKey(convoId));
      let live = !!(
        f ||
        activeStream.current.has(convoKey(convoId)) ||
        busyIn(stateRef.current, convoId)
      );
      if (
        !live &&
        convoId &&
        hasTransport() &&
        typeof api.conversations?.runtimeState === 'function' &&
        client.isManagedConversation?.(convoId) &&
        history[history.length - 1]?.role === 'user'
      ) {
        const rt = await api.conversations.runtimeState({ id: convoId }).catch(() => null);
        if (my !== historySeq.current) return;
        if (rt && isActiveManagedPhase(rt.phase)) {
          live = true;
          observeExternalRuntimeRef.current?.(rt);
        }
      }
      // 重启后：把元信息里记下的、已经交给这一轮的插入补成用户消息（还在回复则只在轨迹里显示，不重复）。
      const storedSteers = convoId
        ? client.conversationStore?.()?.get(convoId)?.deliveredSteers
        : undefined;
      const applied = live
        ? { history, added: [] as const }
        : withDeliveredSteers(history, storedSteers);
      if (applied.added.length && convoId) {
        let afterId = storedSteers?.afterId ?? history[history.length - 1]?.id;
        for (const msg of applied.added) {
          if (client.saveMessageAfterTo && afterId)
            await client.saveMessageAfterTo(msg, convoId, afterId).catch(() => undefined);
          else if (client.saveMessageTo)
            await client.saveMessageTo(msg, convoId).catch(() => undefined);
          afterId = msg.id;
        }
        await client.saveDeliveredSteersTo?.(convoId, undefined);
      }
      const recovered = recoverSteerMessages(applied.history, live);
      // 不在回复中、却以用户消息结尾：上一轮被重启打断（用户消息发出时就已存下），补一张可重试的卡
      const payload = f
        ? upsertById(recovered, f.messages)
        : live
          ? recovered
          : withInterruptedReply(recovered);
      dispatch({ type: 'SET_MESSAGES', payload, convoId });
    } catch (error) {
      if (my !== historySeq.current) return;
      dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
    } finally {
      // 最新的一次加载结束就报完成；期间若被新建 / 清空会话打断（historySeq 变了）也要报，否则开屏一直等
      if (myLoad === historyLoadSeq.current) startupBrandIntro.taskDone('nomi');
    }
  }, []);

  // 清空对话历史
  const clearChatHistory = useCallback(async () => {
    historySeq.current++;
    dispatch({ type: 'SET_ERROR', payload: undefined });
    try {
      await stateRef.current.ipcClient.clearChatHistory();
      dispatch({
        type: 'CLEAR_MESSAGES',
        convoId: stateRef.current.ipcClient.currentConversationId?.(),
      });
    } catch (error) {
      dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
    }
  }, []);

  // 新建会话（旧会话保留在本地存储中；进行中的流继续写回旧会话）
  const newConversation = useCallback(
    async (opts?: { projectId?: string | null; notReuse?: readonly string[] }) => {
      historySeq.current++;
      stopReplySpeech();
      dispatch({ type: 'SET_ERROR', payload: undefined });
      try {
        ingestCurrent();
        // 不能当空对话复用：当前会话界面上有消息；任何正在准备 / 生成回复的会话（含切到后台的）——
        // 这一轮结束才落盘，期间存储里它们是零消息，复用会把旧轮的回包写回「新」对话（#276）
        const { messages, isLoading, busyConvos, ipcClient } = stateRef.current;
        const current = ipcClient.currentConversationId?.();
        const notReuse = [
          ...(opts?.notReuse ?? []),
          ...(busyConvos ?? []),
          ...inflight.current.keys(),
          ...activeStream.current.keys(),
          ...(current && (messages.length || isLoading) ? [current] : []),
        ].filter(Boolean);
        const convoId = await ipcClient.newConversation(undefined, {
          projectId: opts?.projectId,
          notReuse,
        });
        const store = ipcClient.conversationStore?.() as ConversationStore | undefined;
        await store?.flush?.();
        await applyManagedDefaultToConversation(convoId, store);
        historySeq.current++;
        dispatch({
          type: 'CLEAR_MESSAGES',
          convoId: stateRef.current.ipcClient.currentConversationId?.(),
        });
        notifyConversationsChanged();
      } catch (error) {
        dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
      }
    },
    [ingestCurrent],
  );

  // 加载配置
  const loadConfig = useCallback(async () => {
    try {
      const config = await stateRef.current.ipcClient.getConfig();
      dispatch({ type: 'SET_CONFIG', payload: config });
    } catch (error) {
      dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
    }
  }, []);

  // 更新配置
  const updateConfig = useCallback(async (config: Partial<ChatConfig>) => {
    try {
      await stateRef.current.ipcClient.updateConfig(config);
      dispatch({ type: 'SET_CONFIG', payload: { ...stateRef.current.config, ...config } });
    } catch (error) {
      dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
    }
  }, []);

  // 初始化数据（ipcClient 变化时重新加载，保证 SDK client 就绪后拉到最新数据）
  const observeExternalRuntime = useExternalManagedSync({
    ipcClient: state.ipcClient,
    dispatch,
    activeStream,
    inflight,
    loadChatHistory,
  });
  useLayoutEffect(() => {
    observeExternalRuntimeRef.current = observeExternalRuntime;
  }, [observeExternalRuntime]);

  useEffect(() => {
    loadConfig();
    void loadChatHistory();
  }, [state.ipcClient, loadConfig, loadChatHistory]);

  const actions = useMemo(
    () => ({
      sendMessage,
      sendStreamMessage,
      handoffCurrentToBackground,
      sendAsBackgroundTask,
      resendFrom,
      compactConversation,
      stopGeneration,
      abortConversation,
      clearDone,
      steerStream,
      nomiToolRunning,
      onNomiToolStart,
      askKnowledge,
      loadChatHistory,
      clearChatHistory,
      newConversation,
      loadConfig,
      updateConfig,
    }),
    [
      sendMessage,
      sendStreamMessage,
      handoffCurrentToBackground,
      sendAsBackgroundTask,
      resendFrom,
      compactConversation,
      stopGeneration,
      abortConversation,
      clearDone,
      steerStream,
      nomiToolRunning,
      onNomiToolStart,
      askKnowledge,
      loadChatHistory,
      clearChatHistory,
      newConversation,
      loadConfig,
      updateConfig,
    ],
  );

  // External store for selector subscribers (aiChatStore.tsx) and useAiChat():
  // published after commit so streaming frames never invalidate context provider references.
  const [store] = useState(() => createAiChatStore(state));
  useLayoutEffect(() => {
    store.set(state);
  }, [store, state]);
  const storeValue = useMemo<AiChatStoreContextValue>(
    () => ({ store, dispatch, actions }),
    [store, actions],
  );

  return (
    <AiChatStoreContext.Provider value={storeValue}>
      <AiChatContext.Provider value={storeValue}>{children}</AiChatContext.Provider>
    </AiChatStoreContext.Provider>
  );
}

const NOOP_SUBSCRIBE = () => () => undefined;
const EMPTY_STATE_GET = () => undefined as unknown as AiChatState;

export function useAiChat(): AiChatContextType {
  const primaryCtx = useContext(AiChatContext);
  const storeCtx = useContext(AiChatStoreContext);
  const ctx = primaryCtx ?? storeCtx;
  const state = useSyncExternalStore(
    ctx ? ctx.store.subscribe : NOOP_SUBSCRIBE,
    ctx ? ctx.store.get : EMPTY_STATE_GET,
    ctx ? ctx.store.get : EMPTY_STATE_GET,
  );
  const value = useMemo<AiChatContextType | undefined>(
    () => (ctx ? { state, dispatch: ctx.dispatch, actions: ctx.actions } : undefined),
    [state, ctx],
  );
  if (value === undefined) {
    throw new Error('useAiChat must be used within an AiChatContextProvider');
  }
  return value;
}
