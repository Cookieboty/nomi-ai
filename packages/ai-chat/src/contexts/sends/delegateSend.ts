/**
 * `/agent` 委派发送路径：消费主进程 turn pin 并直接派出 coding-assistant。
 */
import { t } from '@nomi-ai/ui';
import type { Dispatch, MutableRefObject } from 'react';

import {
  bindNextDelegateConversation,
  consumeNextDelegate,
  DELEGATE_GOAL_MAX,
  delegateClient,
  formatRunnerSummary,
  getNextDelegateMeta,
  isPresetPin,
  presetDisplayLabel,
  type DelegateCli,
} from '../../services/delegateClient';
import { imageLinksNote } from '../../services/history';
import { gatewayStateSnapshot } from '../../services/nomiModel';
import { maybeStartNomiSmartTitle } from '../../services/nomiSmartTitle';
import type { ChatMessage } from '../../types/chat';
import type { IPCClient } from '../../types/ipc';
import { ENDPOINT_NAME } from '../../utils/endpointBadge';
import { convoKey, errorMessage, type AiChatAction, type ConvoOutcome } from '../aiChatState';
import type { ActiveStream, ConversationTurn } from '../chatTurn';

import { isAbortError, nextMessageId } from './managedSend';

export type DelegatePinResult = Awaited<ReturnType<typeof consumeNextDelegate>>;

/** 消费本轮 `/agent` pin；后台自动跟进不消费用户的 pin */
export async function resolveDelegatePin(
  convoId: string | undefined,
  reqId: string,
  bgFollow: boolean,
): Promise<DelegatePinResult> {
  if (bgFollow) return null;
  bindNextDelegateConversation(convoId);
  try {
    return await consumeNextDelegate(reqId);
  } catch (pinErr) {
    const msg =
      pinErr instanceof Error
        ? pinErr.message
        : t('ui.slash-commands.couldn-t-pin-the-coding-assistant-the-message');
    throw Object.assign(new Error(msg), { cause: pinErr });
  }
}

export interface DelegateTurnParams {
  client: IPCClient;
  turn: ConversationTurn;
  reqId: string;
  content: string;
  imageUrls: string[];
  userMessage: ChatMessage;
  delegateTo: NonNullable<DelegatePinResult>;
  controller: AbortController;
  dispatch: Dispatch<AiChatAction>;
  activeStream: MutableRefObject<Map<string, ActiveStream>>;
  saveUser: (stage: 'early' | 'final', force?: boolean) => Promise<void>;
  markOwned: () => void;
}

/** 执行 `/agent` 直接委派：解析预设或后端，派发任务并写回确认或失败消息 */
export async function runDelegateTurn({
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
}: DelegateTurnParams): Promise<ConvoOutcome> {
  maybeStartNomiSmartTitle(client, turn.convoId, userMessage.content);
  // 等确认时可以停止：停止键中止这次调用，内核里的确认随之取消
  activeStream.current.set(convoKey(turn.convoId), {
    reqId,
    convoId: turn.convoId,
    controller,
  });
  markOwned();
  dispatch({ type: 'SET_STREAMING', payload: true, convoId: turn.convoId });
  // 附图的地址作为背景交给 agent（它读不到对话里的缩略图）
  const linked = imageUrls.filter(Boolean);
  let outcome: ConvoOutcome = 'done';
  try {
    if (content.length > DELEGATE_GOAL_MAX) {
      throw new Error(t('ui.slash-commands.handoff-request-too-long', String(DELEGATE_GOAL_MAX)));
    }
    let dispatchCli: DelegateCli;
    let dispatchPresetId: string | undefined;
    let targetLabel: string;
    if (isPresetPin(delegateTo)) {
      dispatchPresetId = delegateTo.slice('preset:'.length);
      const meta = getNextDelegateMeta(delegateTo, turn.convoId);
      if (meta) {
        dispatchCli = meta.cli;
        targetLabel = meta.label;
      } else {
        const settings = await delegateClient.settings();
        const preset = settings.presets?.find((x) => x.id === dispatchPresetId);
        dispatchCli = (preset?.cli ?? settings.installed[0] ?? 'claude') as DelegateCli;
        targetLabel = preset
          ? `${formatRunnerSummary(preset, gatewayStateSnapshot())} (${presetDisplayLabel(preset)})`
          : dispatchPresetId;
      }
    } else {
      dispatchCli = delegateTo;
      targetLabel = t(ENDPOINT_NAME[delegateTo]);
    }
    await delegateClient.dispatch(
      {
        cli: dispatchCli,
        ...(dispatchPresetId ? { presetId: dispatchPresetId } : {}),
        goal: content,
        ...(linked.length ? { context: imageLinksNote(linked).slice(0, 8000) } : {}),
        ...(turn.convoId ? { conversationId: turn.convoId } : {}),
        ...(turn.projectId ? { projectId: turn.projectId } : {}),
        turnId: reqId,
      },
      controller.signal,
    );
    userMessage.delegateTo = dispatchCli;
    const ack: ChatMessage = {
      id: nextMessageId(),
      role: 'assistant',
      content: t('ui.slash-commands.handed-off-started', targetLabel, content),
      timestamp: Date.now(),
    };
    if (turn.isActive()) dispatch({ type: 'UPSERT_MESSAGES', payload: [userMessage, ack] });
    await saveUser('final');
    await turn.save(ack);
  } catch (err) {
    const stoppedDelegate = controller.signal.aborted || isAbortError(err);
    outcome = stoppedDelegate ? 'stopped' : 'error';
    const failed: ChatMessage = {
      id: nextMessageId(),
      role: 'assistant',
      content: '',
      error: t(
        'ui.slash-commands.handoff-not-dispatched',
        stoppedDelegate ? t('ui.chat-settings.stopped') : errorMessage(err),
      ),
      timestamp: Date.now(),
    };
    if (turn.isActive()) dispatch({ type: 'UPSERT_MESSAGES', payload: [userMessage, failed] });
    await saveUser('final');
    await turn.save(failed);
  }
  return outcome;
}
