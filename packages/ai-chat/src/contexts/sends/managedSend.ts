/**
 * 托管主对话发送与重发（`sendManagedConversation` / `rewindManagedConversation`），
 * 以及 sends 子模块共用的消息 id、取消错误判定与 options 类型。
 */
import { t } from '@nomi-ai/ui';
import { useCallback, type Dispatch, type MutableRefObject } from 'react';

import { api, hasTransport } from '../../services/api';
import { createManagedMessageId } from '../../services/managedMainChat';
import { maybeStartManagedSmartTitle } from '../../services/nomiSmartTitle';
import { stopReplySpeech } from '../../services/replySpeech';
import type { ImageAttachment } from '../../services/screenClient';
import type { ChatMessage } from '../../types/chat';
import type { IPCClient } from '../../types/ipc';
import {
  convoKey,
  errorMessage,
  type AiChatAction,
  type AiChatState,
  type ConvoOutcome,
} from '../aiChatState';
import {
  newReqId,
  openTurn,
  type ActiveStream,
  type ConversationTurn,
  type InflightTurn,
} from '../chatTurn';
import type { SteerLedger } from '../nomiSteer';

let lastMessageId = 0;

/** 生成单调递增的消息 id（同毫秒内连续调用也保证唯一） */
export function nextMessageId(): string {
  const now = Date.now();
  lastMessageId = now <= lastMessageId && lastMessageId - now < 60_000 ? lastMessageId + 1 : now;
  return String(lastMessageId);
}

/** 判断错误是否为流式中途取消（AbortError） */
export const isAbortError = (err: unknown): boolean =>
  err instanceof Error && err.name === 'AbortError';

export interface SendsOptions {
  stateRef: MutableRefObject<AiChatState>;
  dispatch: Dispatch<AiChatAction>;
  activeStream: MutableRefObject<Map<string, ActiveStream>>;
  inflight: MutableRefObject<Map<string, InflightTurn>>;
  maybeIngest: (msgs: ChatMessage[], convoId?: string) => void;
  /** 当前会话这一轮的工具开始订阅（见 contexts/nomiSteer） */
  notifyToolStart: (key: string) => void;
  /** 这一轮里交给模型的用户插入（按对话键；见 contexts/nomiSteer.DeliveredSteer） */
  steering: MutableRefObject<SteerLedger>;
}

export interface ManagedSendParams {
  client: IPCClient;
  turn: ConversationTurn & { convoId: string };
  reqId: string;
  content: string;
  images?: ImageAttachment[];
  encodedImages?: string[];
  baseMessagesOverride?: ChatMessage[];
  stateRef: MutableRefObject<AiChatState>;
  dispatch: Dispatch<AiChatAction>;
  inflight: MutableRefObject<Map<string, InflightTurn>>;
  signal?: AbortSignal;
}

/**
 * 托管主对话发送共享入口：仅在内存中乐观上屏（绝不写入旧视图存储或触发 ADD_MESSAGE），
 * 使用客户端预生成的幂等 messageId 登记 inflight 并在收到权威投影后整体替换；
 * 若在首帧权威投影前失败，则从权威存储对齐回滚未落盘的乐观消息。
 */
export async function runManagedSend({
  client,
  turn,
  reqId,
  content,
  images,
  encodedImages,
  baseMessagesOverride,
  stateRef,
  dispatch,
  inflight,
  signal,
}: ManagedSendParams): Promise<void> {
  if (typeof client.sendManagedConversation !== 'function')
    throw new Error(t('ui.chat-settings.managed-ingress'));

  const messageId = createManagedMessageId();
  const turnKey = convoKey(turn.convoId);
  const optimisticImages = images
    ?.filter((i) => typeof i.thumb === 'string' && i.thumb.length > 0)
    .map((i) => ({
      thumb: i.thumb,
      width: i.width,
      height: i.height,
      ...(i.source ? { source: i.source } : {}),
    }));
  const optimisticUser: ChatMessage = {
    id: messageId,
    role: 'user',
    content,
    timestamp: Date.now(),
    ...(optimisticImages?.length ? { images: optimisticImages } : {}),
  };
  const cachedMessages = client.conversationStore?.()?.getMessages?.(turn.convoId);
  const baseMessages: ChatMessage[] =
    baseMessagesOverride !== undefined
      ? baseMessagesOverride
      : turn.isActive()
        ? stateRef.current.messages
        : Array.isArray(cachedMessages)
          ? cachedMessages
          : [];

  inflight.current.set(turnKey, {
    reqId,
    convoId: turn.convoId,
    messages: [optimisticUser],
  });
  if (turn.isActive()) {
    dispatch({
      type: 'SET_MESSAGES',
      payload: [...baseMessages, optimisticUser],
      convoId: turn.convoId,
    });
  }
  void maybeStartManagedSmartTitle(client, turn.convoId, content);

  let authoritativeReceived = false;
  const onUpdate = (messages: ChatMessage[]): void => {
    authoritativeReceived = true;
    if (inflight.current.get(turnKey)?.reqId === reqId) {
      const liveTail = messages.filter((m) => m.id === messageId || m.id.startsWith('draft_'));
      if (liveTail.length) {
        inflight.current.set(turnKey, { reqId, convoId: turn.convoId, messages: liveTail });
      } else {
        inflight.current.delete(turnKey);
      }
    }
    if (turn.isActive()) {
      dispatch({ type: 'SET_MESSAGES', payload: messages, convoId: turn.convoId });
    }
  };

  try {
    await client.sendManagedConversation(turn.convoId, content, onUpdate, signal, {
      messageId,
      ...(encodedImages?.length ? { images: encodedImages } : {}),
    });
  } catch (err) {
    if (inflight.current.get(turnKey)?.reqId === reqId) {
      inflight.current.delete(turnKey);
    }
    if (!authoritativeReceived && turn.isActive()) {
      let reconciled: ChatMessage[] = baseMessages;
      if (typeof client.getChatHistory === 'function') {
        try {
          reconciled = await client.getChatHistory();
        } catch {
          reconciled = baseMessages;
        }
      }
      if (turn.isActive()) {
        dispatch({ type: 'SET_MESSAGES', payload: reconciled, convoId: turn.convoId });
      }
    }
    throw err;
  } finally {
    if (inflight.current.get(turnKey)?.reqId === reqId) {
      inflight.current.delete(turnKey);
    }
  }
}

export interface ManagedStreamSendParams {
  client: IPCClient;
  turn: ConversationTurn & { convoId: string };
  reqId: string;
  content: string;
  images?: ImageAttachment[];
  override?: { history: ChatMessage[]; backgroundFollowUp?: boolean };
  controller: AbortController;
  stateRef: MutableRefObject<AiChatState>;
  dispatch: Dispatch<AiChatAction>;
  activeStream: MutableRefObject<Map<string, ActiveStream>>;
  inflight: MutableRefObject<Map<string, InflightTurn>>;
  markOwned: () => void;
}

/** 托管主对话的流式发送入口（含附件能力校验与 data URL 编码） */
export async function runManagedStreamSend({
  client,
  turn,
  reqId,
  content,
  images,
  override,
  controller,
  stateRef,
  dispatch,
  activeStream,
  inflight,
  markOwned,
}: ManagedStreamSendParams): Promise<void> {
  if (override) throw new Error(t('ui.chat-settings.managed-unsupported'));
  if (!client.sendManagedConversation) throw new Error(t('ui.chat-settings.managed-ingress'));

  let encodedImages: string[] | undefined;
  if (images?.length) {
    if (!hasTransport()) throw new Error(t('ui.chat-settings.managed-unsupported'));
    const runtime = await api.conversations.runtimeState({ id: turn.convoId });
    if (!runtime.capabilities.attachments) {
      throw new Error(
        t('ui.chat-settings.managed-attachments-unsupported', runtime.backend || 'runtime'),
      );
    }
    encodedImages = images.map((img) => `data:${img.mime};base64,${img.data}`);
  }

  activeStream.current.set(convoKey(turn.convoId), {
    reqId,
    convoId: turn.convoId,
    controller,
  });
  markOwned();
  dispatch({ type: 'SET_STREAMING', payload: true, convoId: turn.convoId });
  await runManagedSend({
    client,
    turn,
    reqId,
    content,
    images,
    encodedImages,
    stateRef,
    dispatch,
    inflight,
    signal: controller.signal,
  });
}

/** 托管主对话编辑/重试重发 Hook */
export function useManagedResend({
  stateRef,
  dispatch,
  activeStream,
  inflight,
}: Pick<SendsOptions, 'stateRef' | 'dispatch' | 'activeStream' | 'inflight'>) {
  return useCallback(
    async (userMessageId: string, content: string) => {
      const s = stateRef.current;
      const client = s.ipcClient;
      const turn = openTurn(client);
      if (!turn.convoId || !client.isManagedConversation?.(turn.convoId)) return;
      const reqId = newReqId();
      const controller = new AbortController();
      let owned = false;
      let outcome: ConvoOutcome = 'done';
      stopReplySpeech();
      try {
        dispatch({ type: 'SET_LOADING', payload: true, convoId: turn.convoId });
        dispatch({ type: 'SET_ERROR', payload: undefined });
        if (
          typeof client.rewindManagedConversation !== 'function' ||
          typeof client.sendManagedConversation !== 'function'
        ) {
          throw new Error(t('ui.chat-settings.managed-ingress'));
        }
        activeStream.current.set(convoKey(turn.convoId), {
          reqId,
          convoId: turn.convoId,
          controller,
        });
        owned = true;
        dispatch({ type: 'SET_STREAMING', payload: true, convoId: turn.convoId });
        const rewound = await client.rewindManagedConversation(turn.convoId, userMessageId);
        if (turn.isActive()) {
          dispatch({ type: 'SET_MESSAGES', payload: rewound, convoId: turn.convoId });
        }
        if (controller.signal.aborted) {
          outcome = 'stopped';
          return;
        }
        await runManagedSend({
          client,
          turn: { ...turn, convoId: turn.convoId },
          reqId,
          content,
          baseMessagesOverride: rewound,
          stateRef,
          dispatch,
          inflight,
          signal: controller.signal,
        });
      } catch (error) {
        outcome = controller.signal.aborted || isAbortError(error) ? 'stopped' : 'error';
        dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
      } finally {
        if (controller.signal.aborted && outcome === 'done') outcome = 'stopped';
        const key = convoKey(turn.convoId);
        if (owned && activeStream.current.get(key)?.reqId === reqId)
          activeStream.current.delete(key);
        if (inflight.current.get(key)?.reqId === reqId) inflight.current.delete(key);
        dispatch({ type: 'SET_STREAMING', payload: false, convoId: turn.convoId });
        dispatch({ type: 'SET_LOADING', payload: false, convoId: turn.convoId, outcome });
      }
    },
    [stateRef, dispatch, activeStream, inflight],
  );
}
