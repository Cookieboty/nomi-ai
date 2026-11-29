/**
 * 发送一轮对话（普通 / 流式 / `/agent` 委派）：逻辑已垂直拆分至 `contexts/sends/`。
 * 会话在发起时固定（openTurn），准备期间切走也只写回发起它的会话。
 */
import { t } from '@nomi-ai/ui';
import { useCallback } from 'react';

import { importChatImages } from '../services/chatImages';
import { clearTurnPin } from '../services/delegateClient';
import { nomiModelLabel } from '../services/nomiModel';
import { stopReplySpeech } from '../services/replySpeech';
import { screenClient, type ImageAttachment } from '../services/screenClient';
import type { ChatMessage } from '../types/chat';

import { convoKey, errorMessage, type ConvoOutcome } from './aiChatState';
import { newReqId, openTurn, userMessageSaver } from './chatTurn';
import { useBackgroundHandoff } from './sends/backgroundHandoff';
import { resolveDelegatePin, runDelegateTurn } from './sends/delegateSend';
import {
  isAbortError,
  nextMessageId,
  runManagedStreamSend,
  useManagedResend,
  type SendsOptions,
} from './sends/managedSend';
import { runNomiStreamTurn } from './sends/nomiStreamTurn';
import { usePlainSends } from './sends/plainSends';

export type { SendsOptions };

function buildStreamUserMessage(
  content: string,
  images: ImageAttachment[] | undefined,
  imageUrls: string[],
): ChatMessage {
  return {
    id: nextMessageId(),
    role: 'user',
    content,
    timestamp: Date.now(),
    modelId: nomiModelLabel(),
    ...(images?.length
      ? {
          images: images.map((i, k) => ({
            thumb: i.thumb,
            width: i.width,
            height: i.height,
            source: i.source,
            ...(imageUrls[k] ? { url: imageUrls[k] } : {}),
          })),
        }
      : {}),
  };
}

/** 发送相关的全部动作 */
export function useChatSends(options: SendsOptions) {
  const { stateRef, dispatch, activeStream, inflight, maybeIngest, notifyToolStart, steering } =
    options;
  const { sendMessage, askKnowledge } = usePlainSends(options);
  const { handoffCurrentToBackground, sendAsBackgroundTask } = useBackgroundHandoff(options);
  const resendManagedMessage = useManagedResend(options);

  const sendStreamMessage = useCallback(
    async (
      content: string,
      images?: ImageAttachment[],
      override?: { history: ChatMessage[]; backgroundFollowUp?: boolean },
    ) => {
      const bgFollow = override?.backgroundFollowUp === true;
      const s = stateRef.current;
      const client = s.ipcClient;
      // 发起时固定会话：之后无论用户切到哪个会话，这一轮都写回这里
      const turn = openTurn(client);
      const reqId = newReqId();
      const controller = new AbortController();
      let owned = false;
      let outcome: ConvoOutcome = 'done';
      // 用户发了新消息：正在朗读的上一条回复立即停
      if (!bgFollow) stopReplySpeech();
      const managed = !!(turn.convoId && client.isManagedConversation?.(turn.convoId));
      const markOwned = () => {
        owned = true;
      };
      try {
        dispatch({ type: 'SET_LOADING', payload: true, convoId: turn.convoId });
        dispatch({ type: 'SET_ERROR', payload: undefined });
        if (turn.convoId && managed) {
          await runManagedStreamSend({
            client,
            turn: { ...turn, convoId: turn.convoId },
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
          });
          return;
        }

        // 图片要离开本机前：云端模型首次告知 / 仅本地模式拦截
        if (images?.length && screenClient.available()) {
          const check = await screenClient.checkSend();
          if (check === 'local_only')
            throw new Error(t('ui.chat-settings.local-models-only-is-on-and-the-current'));
          if (check === 'user_denied')
            throw new Error(t('ui.chat-settings.cancelled-the-image-wasn-t-sent-to-the'));
        }

        // `/agent`：按会话 chip → 按 turnId 钉到主进程；钉住失败则中止发送（后台自动跟进不消费用户的 pin）
        const delegateTo = await resolveDelegatePin(turn.convoId, reqId, bgFollow);

        const imageUrls = images?.length ? await importChatImages(images, turn.convoId) : [];
        const userMessage = buildStreamUserMessage(content, images, imageUrls);
        // 先上屏：后面的后端探测、压缩摘要、记忆召回都要等，不能让输入框把刚发的话吞进去
        if (!bgFollow && turn.isActive()) dispatch({ type: 'ADD_MESSAGE', payload: userMessage });
        const user = userMessageSaver(turn, userMessage);
        const saveUser = (stage: 'early' | 'final', force = false): Promise<void> =>
          bgFollow ? Promise.resolve() : stage === 'early' ? user.early(force) : user.final();
        if (!bgFollow) {
          inflight.current.set(convoKey(turn.convoId), {
            reqId,
            convoId: turn.convoId,
            messages: [userMessage],
          });
          await saveUser('early');
        }

        if (delegateTo) {
          outcome = await runDelegateTurn({
            client,
            turn,
            reqId,
            content,
            imageUrls,
            userMessage,
            delegateTo,
            controller,
            dispatch,
            activeStream,
            saveUser,
            markOwned,
          });
          return;
        }

        outcome = await runNomiStreamTurn({
          client,
          turn,
          reqId,
          content,
          images,
          imageUrls,
          userMessage,
          initialHistory: override?.history ?? s.messages,
          bgFollow,
          controller,
          stateRef,
          dispatch,
          activeStream,
          inflight,
          steering,
          maybeIngest,
          notifyToolStart,
          saveUser,
          markOwned,
        });
      } catch (error) {
        outcome = controller.signal.aborted || isAbortError(error) ? 'stopped' : 'error';
        dispatch({ type: 'SET_ERROR', payload: errorMessage(error) });
      } finally {
        // 本轮未委派时清掉主进程 turn pin，避免泄漏到下一轮
        if (!managed) void clearTurnPin(reqId);
        if (controller.signal.aborted && outcome === 'done') outcome = 'stopped';
        const key = convoKey(turn.convoId);
        if (owned && activeStream.current.get(key)?.reqId === reqId)
          activeStream.current.delete(key);
        if (inflight.current.get(key)?.reqId === reqId) inflight.current.delete(key);
        dispatch({ type: 'SET_STREAMING', payload: false, convoId: turn.convoId });
        dispatch({ type: 'SET_LOADING', payload: false, convoId: turn.convoId, outcome });
      }
    },
    [stateRef, dispatch, activeStream, inflight, maybeIngest, notifyToolStart, steering],
  );

  return {
    sendMessage,
    askKnowledge,
    sendStreamMessage,
    resendManagedMessage,
    handoffCurrentToBackground,
    sendAsBackgroundTask,
  };
}
