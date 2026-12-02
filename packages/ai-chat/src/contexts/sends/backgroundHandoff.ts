/**
 * 前台长程对话主动转后台（`handoffCurrentToBackground`）与直接发后台任务（`sendAsBackgroundTask`）。
 */
import { t } from '@nomi-ai/ui';
import { useCallback, type Dispatch } from 'react';

import { createManagedMessageId, formatManagedRuntimeError } from '../../services/managedMainChat';
import { nomiModelLabel } from '../../services/nomiModel';
import {
  maybeStartManagedSmartTitle,
  maybeStartNomiSmartTitle,
} from '../../services/nomiSmartTitle';
import { schedClient } from '../../services/schedClient';
import { tasksApi } from '../../services/tasksClient';
import type { ChatMessage } from '../../types/chat';
import type { IPCClient } from '../../types/ipc';
import { convoKey, errorMessage, type AiChatAction } from '../aiChatState';
import { openTurn, userMessageSaver, type ConversationTurn } from '../chatTurn';

import { nextMessageId, type SendsOptions } from './managedSend';

/** 前台流转后台与直接派发后台任务 */
export function useBackgroundHandoff({
  stateRef,
  dispatch,
  activeStream,
}: Pick<SendsOptions, 'stateRef' | 'dispatch' | 'activeStream'>) {
  /**
   * 前台长程对话主动转后台：把用户这一轮的原图、已生成的部分与进度交给后台任务（tasks.handoffFromChat）。
   * 只有后台**真的接管了**（拿到 task.id）才中止前台这一轮；存储失败 / 图片不可用 / 这一轮已结束等
   * 情况前台照常继续已输出的内容，这里只给出明确提示（返回 null，界面据此不停流）。
   * 同一轮（reqId）重复点击只接管一次：成功复用同一个任务 id，失败复用同一次失败结果，不再重发。
   */
  const handoffCurrentToBackground = useCallback(async (): Promise<string | null> => {
    const s = stateRef.current;
    if (s.ipcClient.isManagedConversation?.(s.ipcClient.currentConversationId?.() ?? ''))
      return null;
    const key = convoKey(s.ipcClient.currentConversationId?.());
    const stream = activeStream.current.get(key);
    // 没有进行中的这一轮（已结束 / 期间切了会话）：没有可接管的内容，也不停任何东西
    if (!stream || stream.controller.signal.aborted) return null;
    if (!stream.handoffPromise) {
      const run = async (): Promise<string | null> => {
        const snap = stream.getHandoffSnapshot?.();
        try {
          const task = await tasksApi.handoffFromChat({
            reqId: stream.reqId,
            conversationId: stream.convoId ?? 'default',
            ...(stream.projectId ? { projectId: stream.projectId } : {}),
            userGoal: stream.userGoal ?? '',
            ...(snap?.partialContent ? { partialContent: snap.partialContent } : {}),
            ...(snap?.progressSummary ? { progressSummary: snap.progressSummary } : {}),
            ...(snap?.historyContext ? { historyContext: snap.historyContext } : {}),
            ...(snap?.images?.length ? { images: snap.images } : {}),
          });
          const taskId = typeof task?.id === 'string' && task.id ? task.id : null;
          if (!taskId) throw new Error(t('ui.providers-schedule.task-handoff-failed-to-take-over'));
          // 接管成功：才中止前台这一轮（内核建好任务后已自己中止上游；这里让本地循环立即退出）。
          // 只有 task.id 不算数——抛错 / 没返回 id 的都走下面的失败分支，前台照常继续
          stream.controller.abort();
          return taskId;
        } catch (err) {
          // 没接管成：前台流保留已输出的内容，只提示失败原因
          if (!stream.controller.signal.aborted)
            dispatch({
              type: 'SET_ERROR',
              payload: t(
                'ui.providers-schedule.task-handoff-failed-kept-foreground',
                errorMessage(err),
              ),
            });
          return null;
        }
      };
      stream.handoffPromise = run();
    }
    return stream.handoffPromise;
  }, [stateRef, activeStream, dispatch]);

  const sendAsBackgroundTask = useCallback(
    async (text: string): Promise<string | null> => {
      const trimmed = text.trim();
      if (!trimmed) return null;
      const s = stateRef.current;
      const turn = openTurn(s.ipcClient);
      if (turn.convoId && s.ipcClient.isManagedConversation?.(turn.convoId)) {
        return sendManagedBackgroundTask(
          s.ipcClient,
          { ...turn, convoId: turn.convoId },
          trimmed,
          turn.isActive() ? s.messages : undefined,
          dispatch,
        );
      }
      const userMessage: ChatMessage = {
        id: nextMessageId(),
        role: 'user',
        content: trimmed,
        timestamp: Date.now(),
        modelId: nomiModelLabel(),
      };
      dispatch({ type: 'ADD_MESSAGE', payload: userMessage });
      const userSaver = userMessageSaver(turn, userMessage);
      await userSaver.early();
      schedClient.activity();
      try {
        const task = await tasksApi.handoffFromChat({
          conversationId: turn.convoId ?? 'default',
          ...(turn.projectId ? { projectId: turn.projectId } : {}),
          userGoal: trimmed,
        });
        await userSaver.final();
        maybeStartNomiSmartTitle(s.ipcClient, turn.convoId, trimmed);
        const aiMessage: ChatMessage = {
          id: nextMessageId(),
          role: 'assistant',
          content: t('ui.providers-schedule.task-handoff-initial-reply'),
          timestamp: Date.now(),
          modelId: nomiModelLabel(),
          handoffTaskId: task.id,
        };
        if (turn.isActive()) dispatch({ type: 'ADD_MESSAGE', payload: aiMessage });
        await turn.save(aiMessage);
        return task.id;
      } catch (e) {
        await userSaver.final();
        const errMsg: ChatMessage = {
          id: nextMessageId(),
          role: 'assistant',
          content: '',
          error: errorMessage(e),
          timestamp: Date.now(),
        };
        if (turn.isActive()) dispatch({ type: 'ADD_MESSAGE', payload: errMsg });
        await turn.save(errMsg);
        return null;
      }
    },
    [stateRef, dispatch],
  );

  return { handoffCurrentToBackground, sendAsBackgroundTask };
}

/**
 * 托管会话（内核单写者：底座是 CLI / 托管 API）里直接发后台任务。视图不能写这种会话，
 * 「用户目标 + 任务卡回复」两条记录由内核在建任务时一并写入（tasks.handoffFromChat 带 messageId）；
 * 会话正忙时内核拒绝（RUNTIME_BUSY）且不建任务。这里只在内存里乐观显示用户这条，最终以内核投影为准。
 */
async function sendManagedBackgroundTask(
  client: IPCClient,
  turn: ConversationTurn & { convoId: string },
  text: string,
  activeMessages: ChatMessage[] | undefined,
  dispatch: Dispatch<AiChatAction>,
): Promise<string | null> {
  const messageId = createManagedMessageId();
  const store = client.conversationStore?.();
  const cached: unknown = store?.getMessages?.(turn.convoId);
  const baseMessages: ChatMessage[] =
    activeMessages ?? (Array.isArray(cached) ? (cached as ChatMessage[]) : []);
  const optimisticUser: ChatMessage = {
    id: messageId,
    role: 'user',
    content: text,
    timestamp: Date.now(),
  };
  if (turn.isActive()) {
    dispatch({
      type: 'SET_MESSAGES',
      payload: [...baseMessages, optimisticUser],
      convoId: turn.convoId,
    });
  }
  schedClient.activity();
  /** 从内核权威投影对齐（刷新缓存后读这个会话的消息）；读不到时退回 fallback */
  const reconcile = async (fallback: ChatMessage[]): Promise<void> => {
    try {
      await store?.refreshManaged?.(turn.convoId);
    } catch {
      // 刷新失败：下面按读到的 / fallback 显示，内核的 conversations.changed 之后还会再对齐
    }
    if (!turn.isActive()) return;
    let messages = fallback;
    if (typeof client.getChatHistory === 'function') {
      try {
        messages = await client.getChatHistory();
      } catch {
        messages = fallback;
      }
    }
    if (turn.isActive())
      dispatch({ type: 'SET_MESSAGES', payload: messages, convoId: turn.convoId });
  };
  try {
    const task = await tasksApi.handoffFromChat({
      conversationId: turn.convoId,
      messageId,
      ...(turn.projectId ? { projectId: turn.projectId } : {}),
      userGoal: text,
    });
    const taskId = typeof task?.id === 'string' && task.id ? task.id : null;
    if (taskId) void maybeStartManagedSmartTitle(client, turn.convoId, text);
    await reconcile(
      taskId
        ? [
            ...baseMessages,
            optimisticUser,
            {
              id: `${messageId}__bg_task`,
              role: 'assistant',
              content: t('ui.providers-schedule.task-handoff-initial-reply'),
              timestamp: Date.now(),
              handoffTaskId: taskId,
            },
          ]
        : baseMessages,
    );
    return taskId;
  } catch (err) {
    // 没发成（会话正忙 / 存储失败等）：撤掉乐观显示的那条，提示原因；内核没有写任何记录
    await reconcile(baseMessages);
    dispatch({ type: 'SET_ERROR', payload: formatManagedRuntimeError(err) });
    return null;
  }
}
