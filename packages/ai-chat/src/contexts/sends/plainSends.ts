/**
 * 普通发送与知识库问答：一次性返回整段回复。
 */
import { t } from '@nomi-ai/ui';
import { useCallback } from 'react';

import { injectedMemoryIds } from '../../services/compaction';
import { kbClient } from '../../services/kbClient';
import { memoryContext } from '../../services/memClient';
import { nomiModelLabel } from '../../services/nomiModel';
import { maybeStartNomiSmartTitle } from '../../services/nomiSmartTitle';
import { schedClient } from '../../services/schedClient';
import type { ChatMessage } from '../../types/chat';
import { errorMessage, type ConvoOutcome } from '../aiChatState';
import { newReqId, openTurn, userMessageSaver } from '../chatTurn';

import { isAbortError, nextMessageId, runManagedSend, type SendsOptions } from './managedSend';

/** 普通发送与知识库问答 Hook */
export function usePlainSends({ stateRef, dispatch, inflight, maybeIngest }: SendsOptions) {
  // 发送普通消息
  const sendMessage = useCallback(
    async (content: string) => {
      const s = stateRef.current;
      const turn = openTurn(s.ipcClient);
      let outcome: ConvoOutcome = 'done';
      try {
        dispatch({ type: 'SET_LOADING', payload: true, convoId: turn.convoId });
        dispatch({ type: 'SET_ERROR', payload: undefined });
        if (turn.convoId && s.ipcClient.isManagedConversation?.(turn.convoId)) {
          await runManagedSend({
            client: s.ipcClient,
            turn: { ...turn, convoId: turn.convoId },
            reqId: newReqId(),
            content,
            stateRef,
            dispatch,
            inflight,
          });
          return;
        }

        const userMessage: ChatMessage = {
          id: nextMessageId(),
          role: 'user',
          content,
          timestamp: Date.now(),
          modelId: nomiModelLabel(),
        };
        // 本轮之前的会话消息作为多轮上下文（state.messages 尚未包含本轮 userMessage）
        const history = s.messages;
        dispatch({ type: 'ADD_MESSAGE', payload: userMessage });
        // 用户消息先落盘（不等这一轮结束）：中途重启也不丢
        const user = userMessageSaver(turn, userMessage);
        await user.early();
        schedClient.activity();

        // 标题与回复并行：不等请求回来（名字仍是默认名时才会真的请求模型）
        maybeStartNomiSmartTitle(s.ipcClient, turn.convoId, userMessage.content);
        const mem = await memoryContext(content, injectedMemoryIds(history));
        if (mem.text.trim()) userMessage.memory = { text: mem.text, ids: mem.ids };
        await user.early();
        const response = await s.ipcClient.sendMessage(
          content,
          history,
          undefined,
          mem.text,
          turn.convoId ? { id: turn.convoId } : undefined,
        );

        const aiMessage: ChatMessage = {
          id: nextMessageId(),
          role: 'assistant',
          content: response,
          timestamp: Date.now(),
          modelId: nomiModelLabel(),
          ...(mem.used.length ? { memories: mem.used } : {}),
        };
        if (turn.isActive()) dispatch({ type: 'ADD_MESSAGE', payload: aiMessage });

        await user.final();
        await turn.save(aiMessage);
        if (turn.exists()) maybeIngest([...history, userMessage, aiMessage], turn.convoId);
      } catch (error) {
        outcome = isAbortError(error) ? 'stopped' : 'error';
        dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
      } finally {
        dispatch({ type: 'SET_LOADING', payload: false, convoId: turn.convoId, outcome });
      }
    },
    [stateRef, dispatch, inflight, maybeIngest],
  );

  // 知识库问答：主进程检索本地索引 → 模型带引用回答
  const askKnowledge = useCallback(
    async (content: string, override?: { history: ChatMessage[] }) => {
      const s = stateRef.current;
      const turn = openTurn(s.ipcClient);
      let outcome: ConvoOutcome = 'done';
      try {
        dispatch({ type: 'SET_LOADING', payload: true, convoId: turn.convoId });
        dispatch({ type: 'SET_ERROR', payload: undefined });
        if (turn.convoId && s.ipcClient.isManagedConversation?.(turn.convoId))
          throw new Error(t('ui.chat-settings.managed-unsupported'));
        const userMessage: ChatMessage = {
          id: nextMessageId(),
          role: 'user',
          content,
          timestamp: Date.now(),
          kb: true,
        };
        const history = (override?.history ?? s.messages)
          .filter((m) => !m.error && (m.role === 'user' || m.role === 'assistant'))
          .slice(-6)
          .map((m) => ({ role: m.role, content: m.content }));
        dispatch({ type: 'ADD_MESSAGE', payload: userMessage });
        // 用户消息先落盘（不等这一轮结束）：中途重启也不丢
        const user = userMessageSaver(turn, userMessage);
        await user.early();
        // 标题与检索并行（名字仍是默认名时才会真的请求模型）
        maybeStartNomiSmartTitle(s.ipcClient, turn.convoId, userMessage.content);
        const r = await kbClient.ask(content, history);
        const aiMessage: ChatMessage = {
          id: nextMessageId(),
          role: 'assistant',
          content: r.answer,
          timestamp: Date.now(),
          modelId: nomiModelLabel(),
          sources: r.sources,
          kb: true,
        };
        if (turn.isActive()) dispatch({ type: 'ADD_MESSAGE', payload: aiMessage });
        await user.final();
        await turn.save(aiMessage);
      } catch (error) {
        outcome = isAbortError(error) ? 'stopped' : 'error';
        dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
      } finally {
        dispatch({ type: 'SET_LOADING', payload: false, convoId: turn.convoId, outcome });
      }
    },
    [stateRef, dispatch],
  );

  return { sendMessage, askKnowledge };
}
