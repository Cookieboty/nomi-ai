/**
 * AiChatContext 的外部事件桥接：
 * - 定时任务结果推送（每日简报等）
 * - 异步委派完成处理与自动恢复状态机
 * - 桌面文件拖拽总结结果写入对话
 */
import { t } from '@nomi-ai/ui';
import { useEffect, useRef, type Dispatch, type MutableRefObject } from 'react';

import { collectDelegateChanges, reportedFiles } from '../services/delegateChanges';
import { delegateClient, type DelegateResult } from '../services/delegateClient';
import { delegateResultMessage, hasDelegateCardForTask } from '../services/delegateMessage';
import { emitDelegateNotice } from '../services/delegateNotice';
import { desktopClient } from '../services/desktopClient';
import { harnessClient } from '../services/harnessClient';
import { schedClient } from '../services/schedClient';
import type { ImageAttachment } from '../services/screenClient';
import type { ChatMessage } from '../types/chat';
import type { IPCClient } from '../types/ipc';
import { delegateAlias } from '../utils/delegateAlias';
import { ENDPOINT_NAME } from '../utils/endpointBadge';

import { busyIn, convoKey, type AiChatAction, type AiChatState } from './aiChatState';
import type { ActiveStream, InflightTurn } from './chatTurn';

// 给模型看的后台委派异常兜底说明（同 services/history.ts 的 CLI_OUTPUT_NOTE，不随界面语言变化）
const DELEGATE_RECOVERY_PROMPT =
  'The background coding-assistant delegation failed even after automatic kernel retries (see <cli-output> above for the error and any files already modified). Inspect the error and current workspace state: if another healthy agent is available you may re-delegate, or finish the remaining work directly with your own file/command tools; if user action is required (such as login or quota), explain briefly in the user’s language.';

export type SendStreamFn = (
  content: string,
  images?: ImageAttachment[],
  override?: { history: ChatMessage[]; backgroundFollowUp?: boolean },
) => Promise<void>;

export interface AiChatBridgesOptions {
  ipcClient: IPCClient;
  stateRef: MutableRefObject<AiChatState>;
  dispatch: Dispatch<AiChatAction>;
  activeStream: MutableRefObject<Map<string, ActiveStream>>;
  inflight: MutableRefObject<Map<string, InflightTurn>>;
  sendStreamRef: MutableRefObject<SendStreamFn | null>;
}

/** 订阅定时任务简报、异步委派完成回流与桌面拖拽总结事件 */
export function useAiChatBridges({
  ipcClient,
  stateRef,
  dispatch,
  activeStream,
  inflight,
  sendStreamRef,
}: AiChatBridgesOptions): void {
  // 定时任务结果（每日简报等）→ 写进当前对话
  useEffect(
    () =>
      schedClient.onResult((r) => {
        if (!r.ok) return;
        const m: ChatMessage = {
          id: `sched-${r.id}`,
          role: 'assistant',
          content: t(
            '**{0}**{1}\n\n{2}',
            r.name,
            r.catchUp ? t('ui.chat-settings.added') : '',
            r.text,
          ),
          timestamp: r.at,
        };
        dispatch({ type: 'ADD_MESSAGE', payload: m });
        void ipcClient.saveMessage(m);
      }),
    [ipcClient, dispatch],
  );

  // 异步委派完成：已停止仅弹短暂轻提示，完成/失败按场景静默注入或更新上下文，不再往会话底部堆积无意义气泡
  const autoRecoverRef = useRef(new Map<string, { userId: string; count: number }>());
  useEffect(() => {
    let alive = true;
    const streamingBeforeId = (targetId: string | undefined): string | undefined =>
      inflight.current.get(convoKey(targetId))?.messages[0]?.id;
    const messagesForConvo = (targetId: string | undefined): readonly ChatMessage[] => {
      const currentId = ipcClient.currentConversationId?.();
      if (!targetId || targetId === currentId) return stateRef.current.messages;
      return ipcClient.conversationStore?.()?.getMessages(targetId) ?? [];
    };
    const off = delegateClient.onCompleted((r: DelegateResult) => {
      const completedAt = Date.now();
      const targetId = r.conversationId;
      const currentId = ipcClient.currentConversationId?.();
      const isCurrent = !targetId || currentId === targetId;
      const agentName =
        r.cli !== 'nomi' && r.tabId ? delegateAlias(r.tabId) : t(ENDPOINT_NAME[r.cli] ?? r.cli);

      // 1. 被停止的委派：卡片已显示「已停止」，绝不再塞会话消息与落盘，只发短暂轻提示（连续停止自动聚合）
      if (r.status === 'cancelled') {
        if (isCurrent) {
          emitDelegateNotice({
            kind: 'stopped',
            agentName,
            ...(r.cancelledBy ? { cancelledBy: r.cancelledBy } : {}),
          });
        }
        return;
      }

      // 2. 同步委派：结果已直接交回当前轮模型并在卡片展示，不再重复塞后台跟进消息
      if (!r.background && !r.followUp) return;

      const deliver = async (m: ChatMessage) => {
        if (!alive) return;
        const liveCurrentId = ipcClient.currentConversationId?.();
        const liveIsCurrent = !targetId || liveCurrentId === targetId;
        const key = convoKey(targetId ?? liveCurrentId);
        const beforeId = streamingBeforeId(targetId ?? liveCurrentId);
        const effectiveTargetId = targetId ?? liveCurrentId;
        const managed = Boolean(
          effectiveTargetId && ipcClient.isManagedConversation?.(effectiveTargetId),
        );
        const persist = (msg: ChatMessage) => {
          if (!alive) return;
          const addOpts = !msg.hidden && beforeId ? { beforeId } : undefined;
          if (targetId && ipcClient.saveMessageTo) {
            // 只在目标会话仍是当前展示时更新 UI，避免污染另一会话（#116）
            if (ipcClient.currentConversationId?.() === targetId) {
              dispatch({ type: 'ADD_MESSAGE', payload: msg, ...addOpts });
            }
            if (!managed) {
              void ipcClient.saveMessageTo(msg, targetId).catch(() => undefined);
            }
          } else {
            dispatch({ type: 'ADD_MESSAGE', payload: msg, ...addOpts });
            if (!managed) {
              void ipcClient.saveMessage(msg).catch(() => undefined);
            }
          }
        };

        // 3a. 主模型正在流式执行中：静默 steer 实时告知当前轮模型（无图片产出则不再往会话流插气泡，只发轻提示）
        const running = r.background && !r.followUp ? activeStream.current.get(key) : undefined;
        if (running?.steer && !running.controller.signal.aborted) {
          const steered = await running
            .steer(`<cli-output>\n${m.content}\n</cli-output>`, { silent: true })
            .catch(() => false);
          if (!alive) return;
          if (steered) {
            if (r.images?.length) {
              persist(m);
            } else if (liveIsCurrent) {
              emitDelegateNotice({
                kind: r.status === 'error' ? 'failed' : 'done',
                agentName,
              });
            }
            return;
          }
        }

        // 3b. 主会话空闲（或 steer 未能注入、或 followUp）
        const msgs = messagesForConvo(targetId);
        const canAutoRecover =
          r.background &&
          !r.followUp &&
          r.status === 'error' &&
          (!r.conversationId || r.conversationId === liveCurrentId) &&
          !busyIn(stateRef.current, targetId ?? liveCurrentId);
        if (canAutoRecover) {
          const lastUser = [...msgs].reverse().find((x) => x.role === 'user');
          if (lastUser) {
            const rec = autoRecoverRef.current.get(key);
            const used = rec?.userId === lastUser.id ? rec.count : 0;
            if (used < 2) {
              autoRecoverRef.current.set(key, { userId: lastUser.id, count: used + 1 });
              persist({ ...m, hidden: true });
              if (liveIsCurrent) emitDelegateNotice({ kind: 'failed', agentName });
              void sendStreamRef.current?.(DELEGATE_RECOVERY_PROMPT, undefined, {
                history: [...msgs, m],
                backgroundFollowUp: true,
              });
              return;
            }
          }
        }

        // 原位已有 DelegateCard 实时展示状态/总结/改动且无图片产出：写静默上下文留给下一轮模型，不在底部堆气泡
        const hasCard = !r.followUp && !r.images?.length && hasDelegateCardForTask(msgs, r.taskId);
        if (hasCard) {
          persist({ ...m, hidden: true });
          if (liveIsCurrent) {
            emitDelegateNotice({
              kind: r.status === 'error' ? 'failed' : 'done',
              agentName,
            });
          }
          return;
        }

        // 无原位卡片（如 `/agent` 直接派出）、followUp 续聊或有生成图片：作为可见消息写入，确保产出不丢失
        persist(m);
      };

      // 没有改动文件：直接处理；有改动：先从子任务会话里补上每个文件的 +/− 与 Diff（读不到就只带文件列表）
      if (!reportedFiles(r).length) {
        void deliver(delegateResultMessage(r, completedAt));
        return;
      }
      void collectDelegateChanges(r, {
        tabs: () => harnessClient.tabs(),
        tabMessages: (id) => harnessClient.tabMessages(id),
        gitDiff: (c) => harnessClient.gitDiff(c),
        readFile: (c, p) => harnessClient.workspaceRead(c, p),
        now: () => completedAt,
      })
        .catch(() => null)
        .then((changes) => deliver(delegateResultMessage(r, completedAt, changes)));
    });
    return () => {
      alive = false;
      off();
    };
  }, [ipcClient, stateRef, dispatch, activeStream, inflight, sendStreamRef]);

  // 把文件拖到桌面角色身上 → 主进程总结完成后推送到对话窗口
  useEffect(
    () =>
      desktopClient.onSummary((e) => {
        const userMessage: ChatMessage = {
          id: `desk-${e.at}`,
          role: 'user',
          content: t('ui.chat-settings.summarize-file', e.name),
          timestamp: e.at,
        };
        const aiMessage: ChatMessage = {
          id: `desk-${e.at}-a`,
          role: 'assistant',
          content: e.summary,
          timestamp: e.at + 1,
        };
        dispatch({ type: 'ADD_MESSAGE', payload: userMessage });
        dispatch({ type: 'ADD_MESSAGE', payload: aiMessage });
        void ipcClient.saveMessage(userMessage).then(() => ipcClient.saveMessage(aiMessage));
      }),
    [ipcClient, dispatch],
  );
}
