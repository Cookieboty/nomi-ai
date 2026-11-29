/**
 * Nomi 原生流式回复回合：上下文压缩、记忆与技能召回、rAF+100ms 帧合批、
 * 中途 steer 插入与成功/失败/Handoff 收尾。
 */
import { t } from '@nomi-ai/ui';
import type { Dispatch, MutableRefObject } from 'react';

import { injectedMemoryIds, isCompaction } from '../../services/compaction';
import { extClient } from '../../services/extClient';
import type { HarnessTraceEvent, HarnessUsage } from '../../services/harnessClient';
import { imageLinksNote, STEER_TAG } from '../../services/history';
import { memoryContext } from '../../services/memClient';
import { nomiModelLabel, servedModelLabel } from '../../services/nomiModel';
import { maybeStartNomiSmartTitle } from '../../services/nomiSmartTitle';
import { startReplySpeech, type ReplySpeaker } from '../../services/replySpeech';
import { schedClient } from '../../services/schedClient';
import type { ImageAttachment } from '../../services/screenClient';
import type { ChatMessage } from '../../types/chat';
import type { IPCClient } from '../../types/ipc';
import { closeOpenCalls } from '../../utils/toolTrace';
import {
  convoKey,
  errorMessage,
  type AiChatAction,
  type AiChatState,
  type ConvoOutcome,
} from '../aiChatState';
import {
  finishDeliveredSteers,
  persistDeliveredSteer,
  type ActiveStream,
  type ConversationTurn,
  type InflightTurn,
} from '../chatTurn';
import { compactHistory } from '../compactHistory';
import { attachSteer, finishSteer, type DeliveredSteer, type SteerLedger } from '../nomiSteer';

import { isAbortError, nextMessageId } from './managedSend';

/** 转后台时随任务交给后台的原图上限（与契约 tasks.handoffFromChat.images 一致） */
const MAX_HANDOFF_IMAGES = 8;
/** 后台执行器认的原图类型（与服务端校验一致） */
const HANDOFF_IMAGE_MIMES = new Set<string>(['image/jpeg', 'image/png', 'image/webp', 'image/gif']);

/**
 * 结局时补进回复正文的「你加入了」分节：已经有分节的（重启后再交付时接进了回复的开头）续写在后面；
 * 没有的在开头加一节。文字里已经有的不重复加。
 */
export function fullSteerText(
  text: string,
  done: readonly DeliveredSteer[],
  trace: readonly HarnessTraceEvent[],
): string {
  for (const x of done) {
    if (x.traced) continue;
    const want = x.text.trim();
    if (
      trace.some(
        (e) =>
          e.type === 'interject' &&
          (e.text === x.text || e.text.split('\n\n').some((p) => p.trim() === want)),
      )
    ) {
      x.traced = true;
    }
  }
  const missing = done
    .filter((x) => !x.traced && !text.includes(`\n\n${STEER_TAG}\n\n${x.text}`))
    .map((x) => x.text);
  if (!missing.length) return text;
  const part = `${STEER_TAG}\n\n${missing.join('\n\n')}`;
  return text.includes(`\n\n${STEER_TAG}\n\n`)
    ? `${text}\n\n${missing.join('\n\n')}`
    : `${part}${text ? `\n\n${text}` : ''}`;
}

export interface NomiStreamTurnParams {
  client: IPCClient;
  turn: ConversationTurn;
  reqId: string;
  content: string;
  images?: ImageAttachment[];
  imageUrls: string[];
  userMessage: ChatMessage;
  initialHistory: ChatMessage[];
  bgFollow: boolean;
  controller: AbortController;
  stateRef: MutableRefObject<AiChatState>;
  dispatch: Dispatch<AiChatAction>;
  activeStream: MutableRefObject<Map<string, ActiveStream>>;
  inflight: MutableRefObject<Map<string, InflightTurn>>;
  steering: MutableRefObject<SteerLedger>;
  maybeIngest: (msgs: ChatMessage[], convoId?: string) => void;
  notifyToolStart: (key: string) => void;
  saveUser: (stage: 'early' | 'final', force?: boolean) => Promise<void>;
  markOwned: () => void;
}

/** 执行 Nomi 原生流式回合，返回本轮最终状态 */
export async function runNomiStreamTurn({
  client,
  turn,
  reqId,
  content,
  images,
  imageUrls,
  userMessage,
  initialHistory,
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
}: NomiStreamTurnParams): Promise<ConvoOutcome> {
  let history = initialHistory;
  // Nomi 对话：这一轮的上下文快到模型输入预算的 95% 时，先把较早的对话压缩成摘要。
  // 摘要要跑一次模型（几十秒），所以用户消息已经先上屏了，摘要卡插到它上方。
  {
    const compacted = await compactHistory(
      client,
      history,
      content,
      turn,
      false,
      dispatch,
      undefined,
      userMessage.id,
    );
    if (compacted.next) {
      history = compacted.next;
      // 摘要存在了先存的用户消息后面：按 id 再存一次，让它回到摘要之后（下一轮的上下文从摘要往后取）
      await saveUser('early', true);
    }
  }
  // 万一起手时不在这个会话（或已被切回），补一次：按 id upsert，不会重复
  if (!bgFollow && turn.isActive()) dispatch({ type: 'UPSERT_MESSAGES', payload: [userMessage] });
  const turnKey = convoKey(turn.convoId);
  inflight.current.set(turnKey, {
    reqId,
    convoId: turn.convoId,
    messages: bgFollow ? [] : [userMessage],
  });
  schedClient.activity();

  // 标题不等这一轮结束：用户消息已确定，和回复并行生成（长任务不再一直显示「新对话」）
  if (!bgFollow) maybeStartNomiSmartTitle(client, turn.convoId, userMessage.content);

  // 新召回的记忆跟着本轮用户消息走（存进消息、之后每轮原样带），已在上下文里的不再召回；
  // 技能目录每轮不变，留在 system
  const [mem, skills] = await Promise.all([
    memoryContext(content, injectedMemoryIds(history)),
    extClient.context(),
  ]);
  if (!bgFollow && mem.text.trim()) userMessage.memory = { text: mem.text, ids: mem.ids };
  // 准备期间（压缩 / 记忆召回等）发起会话被删了：不发送（没有地方落盘，也不能借用当前会话）
  if (!turn.exists()) return 'stopped';

  // 带上了召回的记忆：开始回复前更新先存的那份（中途重启后重试，记忆也还在）
  await saveUser('early');
  const aiMessageId = nextMessageId();
  const aiMessage: ChatMessage = {
    id: aiMessageId,
    role: 'assistant',
    content: '',
    timestamp: Date.now(),
    modelId: nomiModelLabel(),
    ...(bgFollow ? { origin: 'background' as const } : {}),
    ...(mem.used.length ? { memories: mem.used } : {}),
  };
  const pair = (ai: ChatMessage): ChatMessage[] => (bgFollow ? [ai] : [userMessage, ai]);
  // 用户消息一并 upsert：准备期间切走又切回时，用户消息还没上屏（顺序保持「问在前、答在后」）
  if (turn.isActive()) dispatch({ type: 'UPSERT_MESSAGES', payload: pair(aiMessage) });
  inflight.current.set(turnKey, {
    reqId,
    convoId: turn.convoId,
    messages: pair(aiMessage),
  });

  let accumulated = '';
  let thinking: boolean | undefined;
  const startedAt = Date.now();
  const trace: HarnessTraceEvent[] = [];
  let usage: HarnessUsage | undefined;
  let steps: string | undefined;

  const streamEntry: ActiveStream = {
    reqId,
    convoId: turn.convoId,
    projectId: turn.projectId,
    userGoal: userMessage.content,
    controller,
    getHandoffSnapshot: () => ({
      partialContent: accumulated,
      progressSummary: trace
        .filter((x) => x.type === 'tool')
        .slice(-15)
        .map((x) => `${x.name ?? 'tool'}(${x.status ?? 'start'})`)
        .join(' -> '),
      historyContext: history
        .filter((m) => !isCompaction(m) && !m.hidden && m.content.trim())
        .slice(-4)
        .map((m) => `${m.role}: ${m.content.slice(0, 300)}`)
        .join('\n'),
      // 用户这一轮附图的原图：后台接管时原样交给它（它读不到对话里的缩略图 / 素材库里的本地地址）
      images: (images ?? [])
        .slice(0, MAX_HANDOFF_IMAGES)
        .filter(
          (i): i is ImageAttachment & { data: string } =>
            typeof i.data === 'string' &&
            i.data.length > 0 &&
            !!i.mime &&
            HANDOFF_IMAGE_MIMES.has(i.mime),
        )
        .map((i) => ({ mime: i.mime, data: i.data })),
    }),
  };
  activeStream.current.set(turnKey, streamEntry);
  markOwned();
  // 朗读 AI 回复：只念普通 Nomi 对话（后台自动跟进不念）
  const speaker: ReplySpeaker | null = !bgFollow ? startReplySpeech(reqId) : null;
  dispatch({ type: 'SET_STREAMING', payload: true, convoId: turn.convoId });

  // 流式 UI 更新按帧合批：一帧内到达的文本 / 工具事件只 dispatch 一次（逐 chunk dispatch 会让整条消息列表重渲染）
  let raf = 0;
  let timer = 0;
  let traceSnap: HarnessTraceEvent[] | undefined;
  const traceNow = () => {
    if (!trace.length) return undefined;
    if (traceSnap?.length !== trace.length) traceSnap = [...trace];
    return traceSnap;
  };
  const steerList = () => steering.current.get(turnKey);
  const markSteerTraced = (text: string) => {
    for (const x of steerList() ?? []) {
      if (x.text === text || x.text.split('\n\n').some((p) => p.trim() === text.trim())) {
        x.traced = true;
      }
    }
  };
  const flushUi = () => {
    if (raf) cancelAnimationFrame(raf);
    if (timer) window.clearTimeout(timer);
    raf = 0;
    timer = 0;
    const payload = pair({
      ...aiMessage,
      content: accumulated,
      ...(thinking !== undefined ? { thinking } : {}),
      ...(trace.length ? { trace: traceNow() } : {}),
    });
    const f = inflight.current.get(turnKey);
    if (f?.reqId === reqId) f.messages = payload;
    // 用户已切到别的会话：只累积，不动当前界面；回到本会话时由 loadChatHistory 补回整轮消息
    if (!turn.isActive()) return;
    dispatch({ type: 'UPSERT_MESSAGES', payload });
  };
  const scheduleUi = () => {
    if (raf || timer) return;
    raf = requestAnimationFrame(flushUi);
    timer = window.setTimeout(flushUi, 100);
  };

  const stream = activeStream.current.get(turnKey);
  if (stream?.reqId === reqId) {
    attachSteer(stream, {
      trace,
      textLength: () => accumulated.length,
      deliver: (id, text) => stateRef.current.ipcClient.steerStream?.(id, text),
      onChange: () => {
        // 刚交给内核的插入记进元信息（中途重启后补成用户消息）。进行中的这一轮它们已经在
        // 回复轨迹的 interject 里，不再往消息列表插一份，免得和轨迹重复显示。
        const list = steerList() ?? [];
        if (list.length) void persistDeliveredSteer(turn, reqId, list, userMessage.id);
        scheduleUi();
      },
      ledger: steering.current,
      convoKey: turnKey,
      reqId,
    });
  }

  const finishAsHandoff = async (): Promise<boolean> => {
    if (!streamEntry.handoffPromise) return false;
    const handoffId = await streamEntry.handoffPromise.catch(() => null);
    if (!handoffId) return false;
    speaker?.stop();
    const doneSteers = finishSteer(steering.current, turnKey);
    const handoffMsg: ChatMessage = {
      ...aiMessage,
      ...(usage?.model ? { modelId: servedModelLabel(usage.model) } : {}),
      ...(usage?.responseModel ? { responseModel: usage.responseModel } : {}),
      content: fullSteerText(accumulated, doneSteers, trace),
      handoffTaskId: handoffId,
      durationMs: Date.now() - startedAt,
      ...(trace.length ? { trace: [...trace] } : {}),
      ...(usage ? { usage } : {}),
    };
    if (turn.isActive()) dispatch({ type: 'UPSERT_MESSAGES', payload: pair(handoffMsg) });
    if (!bgFollow) {
      maybeStartNomiSmartTitle(client, turn.convoId, userMessage.content);
      await saveUser('final');
    }
    await turn.save(handoffMsg);
    await finishDeliveredSteers(turn);
    return true;
  };

  try {
    const linked = imageUrls.filter(Boolean);
    const sent = linked.length ? `${content}\n\n${imageLinksNote(linked)}` : content;
    await client.sendStreamMessage(
      sent,
      (chunk: string) => {
        // 重启后再交付时内核把「你加入了」分节带在回复开头（记录里补的那条算进了它）：
        // 分节留在这条回复里（有序），不在正文里重复一遍
        if (!accumulated && chunk.startsWith(`${STEER_TAG}\n\n`)) accumulated = `${STEER_TAG}\n\n`;
        else accumulated += chunk;
        if (speaker) {
          // 已切到别的会话：不再朗读这一轮
          if (turn.isActive()) speaker.push(chunk);
          else speaker.stop();
        }
        scheduleUi();
      },
      history,
      skills,
      images?.map((i) => ({ mime: i.mime, data: i.data })),
      {
        reqId,
        memory: mem.text,
        onSteps: (s) => {
          steps = s;
        },
        signal: controller.signal,
        conversation: {
          id: turn.convoId,
          projectId: turn.projectId,
          userMessageId: userMessage.id,
        },
        onThinking: (active) => {
          thinking = active;
          scheduleUi();
        },
        onTrace: (ev) => {
          // 插入的消息到了回复的轨迹：补进对话记录的那条记成「已进回复」（结局时按 id 删掉）
          if (ev.type === 'interject') markSteerTraced(ev.text);
          trace.push(ev.textAt === undefined ? { ...ev, textAt: accumulated.length } : ev);
          scheduleUi();
          if (ev.type === 'tool' && ev.status === 'start') notifyToolStart(turnKey);
        },
        onUsage: (u) => {
          usage = { ...usage, ...u };
        },
      },
    );
  } catch (err) {
    flushUi();
    // 还在跑的工具调用不会再有结果：标成已停止，否则时间线一直转圈
    trace.push(...closeOpenCalls(trace, Date.now(), t('ui.chat-settings.stopped')));
    if (await finishAsHandoff()) return 'stopped';
    const aborted = controller.signal.aborted || isAbortError(err);
    const outcome: ConvoOutcome = aborted ? 'stopped' : 'error';
    // 这一轮失败：保留已生成的部分与轨迹，作为「错误卡片」留在对话里（可重试），不进模型上下文
    // 插入的消息已经进了这条（轨迹里 / 正文开头「你加入了」分节）：补进记录的那几条不再需要
    const done = finishSteer(steering.current, turnKey);
    const failed: ChatMessage = {
      ...aiMessage,
      content: fullSteerText(accumulated, done, trace),
      error: errorMessage(err),
      durationMs: Date.now() - startedAt,
      ...(usage?.responseModel ? { responseModel: usage.responseModel } : {}),
      ...(trace.length ? { trace: [...trace] } : {}),
      ...(steps ? { steps } : {}),
    };
    if (turn.isActive()) dispatch({ type: 'UPSERT_MESSAGES', payload: pair(failed) });
    if (!bgFollow) {
      maybeStartNomiSmartTitle(client, turn.convoId, userMessage.content);
      await saveUser('final');
    }
    await turn.save(failed);
    await finishDeliveredSteers(turn);
    // 错误已经显示在这一轮的卡片里（含详情 / 重试 / 复制）：不再抛给外层，避免底部再弹一条同样的提示（#78）
    return outcome;
  }

  flushUi();
  // 停止时还在跑的工具调用（内核已随这一轮中止它们）：标成已停止，否则时间线一直显示运行中
  trace.push(...closeOpenCalls(trace, Date.now(), t('ui.chat-settings.stopped')));
  if (await finishAsHandoff()) return 'stopped';

  const stopped = controller.signal.aborted;
  if (stopped) {
    speaker?.stop();
  } else {
    speaker?.finish();
  }
  try {
    // 中途插入的消息已经进了这条回复（轨迹里的 interject / 正文开头的「你加入了」分节）：
    // 补进对话记录的那几条按 id 删掉（正常结束时只留轨迹里的一份，不重复显示、不重复进上下文）
    const doneSteers = finishSteer(steering.current, turnKey);
    const finalAiMessage: ChatMessage = {
      ...aiMessage,
      // 故障转移后实际回答的可能是另一家：按网关报回的写
      ...(usage?.model ? { modelId: servedModelLabel(usage.model) } : {}),
      ...(usage?.responseModel ? { responseModel: usage.responseModel } : {}),
      content: fullSteerText(accumulated, doneSteers, trace),
      durationMs: Date.now() - startedAt,
      ...(trace.length ? { trace: [...trace] } : {}),
      ...(usage ? { usage } : {}),
      ...(steps && !stopped ? { steps } : {}),
      ...(stopped ? { stopped: true } : {}),
    };
    if (turn.isActive()) {
      dispatch({ type: 'UPSERT_MESSAGES', payload: pair(finalAiMessage) });
    }
    if (!bgFollow) {
      maybeStartNomiSmartTitle(client, turn.convoId, userMessage.content);
      await saveUser('final');
    }
    await turn.save(finalAiMessage);
    await finishDeliveredSteers(turn);
    if (!stopped && turn.exists()) {
      maybeIngest(
        [
          ...history.filter((m) => !isCompaction(m)),
          ...(bgFollow ? [finalAiMessage] : [userMessage, finalAiMessage]),
        ],
        turn.convoId,
      );
    }
    return stopped ? 'stopped' : 'done';
  } catch (err) {
    speaker?.stop();
    throw err;
  }
}
