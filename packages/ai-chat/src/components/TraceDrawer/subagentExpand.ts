/**
 * 子代理展开与轮次构建辅助函数（纯函数，无 React）：
 * - delegate 输出解析、消息配对成轮次、按调用时间窗切片；
 * - 已关闭 CLI 任务的 attempts + journal 回放；
 * - 轮次条目节点转换、并行扇出 wave 构建与递归子代理泳道展开。
 */
import { t } from '@nomi-ai/ui';

import type { DelegateResult } from '../../services/delegateClient';
import type { HarnessTraceEvent } from '../../services/harnessClient';
import { attemptStatusLabel, type Attempt } from '../../services/tasksClient';
import type { ConvMessage } from '../../types/conversation';
import { ENDPOINT_NAME } from '../../utils/endpointBadge';
import { thoughtTitle } from '../../utils/timelineShape';
import {
  baseToolName,
  bucketOf,
  callDuration,
  classifyTool,
  describeCall,
  diffStats,
  parseInput,
  reduceTrace,
  type ToolCall,
  type TraceEntry,
} from '../../utils/toolTrace';

import { extractAgentIds, extractNestedAgentMessages, firstText } from './queries';
import { buildSearchText, inferEndpoint } from './requestMatch';
import type {
  BuildTraceDocumentInput,
  TraceAgentLane,
  TraceNode,
  TraceNodeStatus,
  TraceWave,
} from './types';

/** 子代理最大递归展开层级，防止循环引用 */
export const MAX_SUBAGENT_DEPTH = 3;

export interface PairedTurnInput {
  user?: ConvMessage;
  assistant?: ConvMessage;
  liveTrace?: readonly HarnessTraceEvent[];
  liveText?: string;
  liveStartedAt?: number;
  label?: string;
  triggerNote?: string;
  attempt?: Attempt;
}

export type ProcessLaneTurnsFn = (
  laneId: string,
  turnInputs: readonly PairedTurnInput[],
  depth: number,
  isRoot: boolean,
) => string[];

export function parseDelegateOutput(output: string | undefined): {
  result?: DelegateResult;
  error?: { code: string; message: string };
} {
  if (!output) return {};
  try {
    const o = JSON.parse(output) as {
      ok?: boolean;
      data?: DelegateResult;
      error?: { code: string; message: string };
    };
    if (o.ok && o.data) return { result: o.data };
    if (o.ok === false && o.error) return { error: o.error };
  } catch {
    /* 截断输出按纯文本处理 */
  }
  return {};
}

export function pairMessagesIntoTurns(
  messages: readonly ConvMessage[],
  liveTrace?: readonly HarnessTraceEvent[],
  liveText?: string,
  liveStartedAt?: number,
): PairedTurnInput[] {
  const turns: PairedTurnInput[] = [];
  let pendingUser: ConvMessage | undefined;

  for (const m of messages) {
    if (m.role === 'user') {
      if (pendingUser) turns.push({ user: pendingUser });
      pendingUser = m;
      continue;
    }
    turns.push({
      ...(pendingUser ? { user: pendingUser } : {}),
      assistant: m,
    });
    pendingUser = undefined;
  }
  if (pendingUser || liveTrace?.length || liveText) {
    turns.push({
      ...(pendingUser ? { user: pendingUser } : {}),
      ...(liveTrace?.length ? { liveTrace } : {}),
      ...(liveText ? { liveText } : {}),
      ...(liveStartedAt !== undefined ? { liveStartedAt } : {}),
    });
  }
  return turns;
}

export function sliceTabMessagesForCall(
  tabMsgs: readonly ConvMessage[],
  call: ToolCall,
  siblings: readonly ToolCall[],
): ConvMessage[] {
  if (siblings.length <= 1 || call.startedAt === undefined) return [...tabMsgs];
  const idx = siblings.findIndex((s) => s.id === call.id);
  const prevEnd = idx > 0 ? siblings[idx - 1]!.endedAt : undefined;
  const nextStart =
    idx >= 0 && idx + 1 < siblings.length ? siblings[idx + 1]!.startedAt : undefined;
  const from = Math.max(call.startedAt - 2500, prevEnd !== undefined ? prevEnd : -Infinity);
  const to =
    call.endedAt !== undefined
      ? Math.min(call.endedAt + 2500, nextStart !== undefined ? nextStart : Infinity)
      : nextStart !== undefined
        ? nextStart
        : Infinity;
  const sliced = tabMsgs.filter((m) => m.at >= from && m.at <= to);
  return sliced.length > 0 ? sliced : [...tabMsgs];
}

export function collectDelegateCallsByTab(
  messages: readonly ConvMessage[],
  tabLookupByCallId?: Readonly<Record<string, string>>,
  tabLookupByTaskId?: Readonly<Record<string, string>>,
): Map<string, ToolCall[]> {
  const callsByTab = new Map<string, ToolCall[]>();
  for (const m of messages) {
    if (!m.trace?.length) continue;
    for (const e of reduceTrace(m.trace)) {
      if (e.type !== 'tool' || baseToolName(e.call.name) !== 'delegate_to_cli') continue;
      const parsed = parseDelegateOutput(e.call.output);
      const tabId =
        tabLookupByCallId?.[e.call.id] ??
        (parsed.result?.taskId ? tabLookupByTaskId?.[parsed.result.taskId] : undefined) ??
        parsed.result?.tabId;
      if (tabId) {
        const arr = callsByTab.get(tabId) ?? [];
        arr.push(e.call);
        callsByTab.set(tabId, arr);
      }
    }
  }
  return callsByTab;
}

/** 已关闭标签的 CLI 任务，由 attempts + journal 回放为主泳道轮次输入 */
export function buildAttemptTurnInputs(
  input: Pick<BuildTraceDocumentInput, 'attempts' | 'journal' | 'title'>,
): PairedTurnInput[] {
  const asc = [...(input.attempts ?? [])].reverse();
  return asc.map((a, idx) => {
    const files = (a.result?.artifacts ?? [])
      .filter((x) => x.kind === 'file' && x.ref)
      .map((x) => x.ref);
    const summary = [
      a.result?.summary ?? '',
      files.length
        ? `${t('ui.devtools.changed-files-list')}:\n${files.map((f) => `- ${f}`).join('\n')}`
        : '',
    ]
      .filter(Boolean)
      .join('\n\n');
    const jEvents = (input.journal ?? [])
      .filter((j) => j.attemptId === a.id)
      .map((j) => ({
        type: 'tool' as const,
        name: j.action ?? j.event ?? j.t,
        status: j.t === 'failed' ? ('error' as const) : ('done' as const),
        id: `j-${a.id}-${j.at}-${j.seq ?? 0}`,
        output: j.summary ?? j.msg ?? (j.from && j.to ? `${j.from} → ${j.to}` : undefined),
        at: j.at,
      }));
    return {
      user: {
        id: `att-u-${a.id}`,
        role: 'user' as const,
        text: a.cause.note ?? input.title,
        at: a.startedAt,
      },
      assistant: {
        id: `att-a-${a.id}`,
        role: 'assistant' as const,
        text: summary || attemptStatusLabel(a.status),
        at: a.endedAt ?? a.startedAt,
        durationMs: a.endedAt ? Math.max(0, a.endedAt - a.startedAt) : undefined,
        ...(jEvents.length ? { trace: jEvents } : {}),
        ...(a.error ? { error: a.error.message } : {}),
        ...(a.status === 'cancelled' ? { stopped: true } : {}),
      },
      attempt: a,
      triggerNote: idx > 0 ? a.cause.kind : undefined,
    };
  });
}

export function buildWavesFromNodes(nodes: readonly TraceNode[]): TraceWave[] {
  const waves: TraceWave[] = [];
  let i = 0;
  let seq = 0;
  while (i < nodes.length) {
    const cur = nodes[i]!;
    if (cur.kind !== 'tool') {
      waves.push({ id: `w-${cur.turnId}-${seq++}`, kind: 'single', nodeIds: [cur.id] });
      i += 1;
      continue;
    }
    // 连续有时间重叠（或同毫秒发起）的 tool 节点组成一个并行扇出波次
    const group = [cur];
    let maxEnd = cur.end ?? cur.start;
    let j = i + 1;
    while (j < nodes.length) {
      const nxt = nodes[j]!;
      if (nxt.kind !== 'tool') break;
      const overlapping =
        cur.start !== undefined &&
        nxt.start !== undefined &&
        maxEnd !== undefined &&
        (nxt.start < maxEnd || nxt.start === cur.start);
      if (!overlapping) break;
      group.push(nxt);
      if (nxt.end !== undefined) maxEnd = Math.max(maxEnd ?? nxt.end, nxt.end);
      j += 1;
    }
    waves.push({
      id: `w-${cur.turnId}-${seq++}`,
      kind: group.length > 1 ? 'parallel' : 'single',
      nodeIds: group.map((n) => n.id),
    });
    i = j;
  }
  return waves;
}

export interface SubagentExpandContext {
  input: BuildTraceDocumentInput;
  lanes: TraceAgentLane[];
  lanesById: Record<string, TraceAgentLane>;
  visitedTabs: Set<string>;
  visitedTasks: Set<string>;
  referencedTasks: Set<string>;
  callsByTab: Map<string, ToolCall[]>;
  nextId: (prefix: string) => string;
  processTurns: ProcessLaneTurnsFn;
}

function registerSubLane(
  ctx: SubagentExpandContext,
  prefix: string,
  lane: Omit<TraceAgentLane, 'id' | 'stepCount'>,
): string {
  const id = ctx.nextId(prefix);
  const full: TraceAgentLane = { id, stepCount: 0, ...lane };
  ctx.lanes.push(full);
  ctx.lanesById[id] = full;
  return id;
}

export interface ExpandSubagentCallParams {
  call: ToolCall;
  callStatus: TraceNodeStatus;
  laneId: string;
  turnId: string;
  depth: number;
  turnStart?: number;
  rawEvents: readonly HarnessTraceEvent[];
}

export function expandSubagentCall(
  ctx: SubagentExpandContext,
  params: ExpandSubagentCallParams,
): TraceNode {
  const { call: c, callStatus, laneId, turnId, depth, turnStart, rawEvents } = params;
  const { input, lanesById, visitedTabs, visitedTasks, referencedTasks, callsByTab, nextId } = ctx;

  const nodeId = nextId('n-sub');
  const desc = describeCall(c);
  const baseName = baseToolName(c.name);
  const dur = callDuration(c);

  let delegateRes: DelegateResult | undefined;
  let subLaneId: string | undefined;
  let childTurnIds: string[] = [];
  let subName = desc.verb;
  let subClosed = false;

  if (baseName === 'delegate_to_cli') {
    const parsed = parseDelegateOutput(c.output);
    const taskId = parsed.result?.taskId;
    const res = (taskId ? input.delegateResults?.[taskId] : undefined) ?? parsed.result;
    delegateRes = res;
    const tabId =
      input.tabLookupByCallId?.[c.id] ??
      (taskId ? input.tabLookupByTaskId?.[taskId] : undefined) ??
      res?.tabId;
    const parsedIn = parseInput(c.input);
    const cliId = (res?.cli ?? firstText(parsedIn?.cli)) || undefined;
    let subBackend = inferEndpoint(cliId);
    if (subBackend && ENDPOINT_NAME[subBackend]) subName = ENDPOINT_NAME[subBackend];

    const tabPayload = tabId ? input.subTabs?.[tabId] : undefined;
    const canExpand = Boolean(
      tabPayload && depth < MAX_SUBAGENT_DEPTH && !visitedTabs.has(tabPayload.tabId),
    );
    if (canExpand && tabPayload) {
      visitedTabs.add(tabPayload.tabId);
      subName = tabPayload.title || subName;
      subBackend = inferEndpoint(tabPayload.backend) ?? subBackend;
    } else {
      subClosed = true;
    }
    subLaneId = registerSubLane(ctx, 'lane-del', {
      name: subName,
      backend: subBackend,
      kind: 'delegate',
      parentLaneId: laneId,
      ...(canExpand && tabPayload ? { tabId: tabPayload.tabId } : {}),
      status: canExpand && tabPayload?.running ? 'running' : callStatus,
      closed: canExpand && tabPayload ? tabPayload.closed : true,
      durationMs: dur ?? res?.durationMs,
    });
    if (canExpand && tabPayload) {
      const scopedMsgs = sliceTabMessagesForCall(
        tabPayload.messages,
        c,
        callsByTab.get(tabPayload.tabId) ?? [c],
      );
      childTurnIds = ctx.processTurns(
        subLaneId,
        pairMessagesIntoTurns(scopedMsgs, tabPayload.liveTrace, tabPayload.liveText),
        depth + 1,
        false,
      );
    }
  } else if (baseName === 'delegate_to_nomi') {
    const parsed = parseDelegateOutput(c.output);
    const taskId = parsed.result?.taskId;
    if (taskId) referencedTasks.add(taskId);
    delegateRes = (taskId ? input.delegateResults?.[taskId] : undefined) ?? parsed.result;
    subName = ENDPOINT_NAME.nomi;
    const taskPayload = taskId ? input.subTasks?.[taskId] : undefined;
    if (taskPayload && depth < MAX_SUBAGENT_DEPTH && !visitedTasks.has(taskId!)) {
      visitedTasks.add(taskId!);
      subName = taskPayload.title || subName;
      subLaneId = registerSubLane(ctx, 'lane-nomi', {
        name: subName,
        backend: 'nomi',
        kind: 'nomi-task',
        parentLaneId: laneId,
        status: taskPayload.running ? 'running' : callStatus,
        durationMs: dur ?? delegateRes?.durationMs,
      });
      const subTurns = pairMessagesIntoTurns(
        taskPayload.messages,
        taskPayload.liveTrace,
        taskPayload.liveText,
        taskPayload.liveStartedAt,
      );
      childTurnIds = ctx.processTurns(subLaneId, subTurns, depth + 1, false);
    }
  } else {
    // 进程内子代理（Task / Agent / spawn_agent / subagent 等）
    const parsedIn = parseInput(c.input);
    const liveAg = Object.values(input.liveAgents ?? {}).find((a) => a.callId === c.id);
    const agentType = firstText(parsedIn?.subagent_type);
    subName = liveAg?.label || liveAg?.agentType || agentType || t('ui.usage-tools.subagent');
    const nestedMsgs = extractNestedAgentMessages(
      rawEvents,
      c.id,
      extractAgentIds(c),
      c.input,
      c.output,
      c.startedAt ?? turnStart ?? 0,
    );
    if (nestedMsgs.length > 0 && depth < MAX_SUBAGENT_DEPTH) {
      subLaneId = registerSubLane(ctx, 'lane-nest', {
        name: subName,
        backend: lanesById[laneId]?.backend ?? null,
        kind: 'nested',
        parentLaneId: laneId,
        status: callStatus,
        durationMs: dur,
      });
      childTurnIds = ctx.processTurns(
        subLaneId,
        pairMessagesIntoTurns(nestedMsgs),
        depth + 1,
        false,
      );
    }
  }

  const title = desc.target ? `${subName} · ${desc.target}` : subName;
  const subStart = c.startedAt ?? delegateRes?.startedAt;
  const subEnd =
    c.endedAt ??
    (delegateRes?.startedAt !== undefined && delegateRes?.durationMs !== undefined
      ? delegateRes.startedAt + delegateRes.durationMs
      : undefined);

  return {
    id: nodeId,
    kind: 'subagent',
    laneId,
    turnId,
    depth,
    title,
    subtitle: subClosed ? t('ui.devtools.subagent-closed-hint') : c.name,
    toolKind: 'subagent',
    bucket: 'other',
    status: callStatus,
    start: subStart,
    end: subEnd,
    durationMs: dur ?? delegateRes?.durationMs,
    call: c,
    delegateResult: delegateRes,
    subagentLaneId: subLaneId,
    childTurnIds,
    searchText: buildSearchText([
      subName,
      c.name,
      desc.target,
      c.input,
      c.output,
      delegateRes?.summary,
      delegateRes?.error,
    ]),
  };
}

/** 将单条 reduceTrace 条目（思考 / 插话 / 计划 / 工具 / 子代理）转为 TraceNode */
export function buildTurnEntryNode(
  ctx: SubagentExpandContext,
  params: {
    entries: readonly TraceEntry[];
    index: number;
    laneId: string;
    turnId: string;
    depth: number;
    isLive: boolean;
    turnStart?: number;
    turnEnd?: number;
    rawEvents: readonly HarnessTraceEvent[];
  },
): TraceNode | null {
  const { entries, index, laneId, turnId, depth, isLive, turnStart, turnEnd, rawEvents } = params;
  const entry = entries[index]!;
  const base = { laneId, turnId, depth };

  if (entry.type === 'thinking') {
    if (!entry.text.trim()) return null;
    const nextEntry = entries[index + 1];
    const nextAt = nextEntry
      ? nextEntry.type === 'tool'
        ? nextEntry.call.startedAt
        : nextEntry.at
      : undefined;
    const running = isLive && index === entries.length - 1;
    const end = running
      ? undefined
      : (nextAt ?? (nextEntry ? entry.lastAt : (turnEnd ?? entry.lastAt)));
    const dur =
      entry.at !== undefined && end !== undefined && end >= entry.at ? end - entry.at : undefined;
    const summary = thoughtTitle(entry.text, 'first', 72) || t('ui.devtools.thinking');
    return {
      ...base,
      id: ctx.nextId('n-think'),
      kind: 'thinking',
      title: summary,
      subtitle: t('ui.devtools.thinking'),
      status: running ? 'running' : 'done',
      start: entry.at,
      end,
      durationMs: dur,
      text: entry.text,
      searchText: buildSearchText([t('ui.devtools.thinking'), summary, entry.text]),
    };
  }

  if (entry.type === 'interject') {
    return {
      ...base,
      id: ctx.nextId('n-ij'),
      kind: 'interject',
      title: t('ui.session-workspace.inserted'),
      subtitle: entry.text.replace(/\s+/g, ' ').trim().slice(0, 72),
      status: 'done',
      start: entry.at,
      end: entry.at,
      text: entry.text,
      searchText: buildSearchText([t('ui.session-workspace.inserted'), entry.text]),
    };
  }

  if (entry.type === 'plan') {
    const total = entry.entries.length;
    const done = entry.entries.filter((x) => x.status === 'completed').length;
    const detailText =
      entry.entries
        .map((x) => `[${x.status}] ${x.content}`)
        .join('\n')
        .trim() ||
      entry.markdown ||
      entry.uri ||
      '';
    const progress =
      total > 0 ? t('ui.usage-tools.plan-progress', String(done), String(total)) : undefined;
    return {
      ...base,
      id: ctx.nextId('n-plan'),
      kind: 'status',
      toolKind: 'todo',
      title: progress
        ? `${t('ui.usage-tools.plan-title')} · ${progress}`
        : t('ui.usage-tools.plan-title'),
      subtitle: progress,
      status: entry.entries.some((x) => x.status === 'failed')
        ? 'error'
        : entry.entries.some((x) => x.status === 'in_progress')
          ? 'running'
          : 'done',
      start: entry.at,
      end: entry.at,
      text: detailText,
      searchText: buildSearchText([t('ui.usage-tools.plan-title'), progress, detailText]),
    };
  }

  const c = entry.call;
  const toolKind = classifyTool(c.name);
  const callStatus: TraceNodeStatus =
    c.status === 'error' ? 'error' : c.status === 'running' ? 'running' : 'done';
  if (toolKind === 'subagent') {
    return expandSubagentCall(ctx, {
      ...base,
      call: c,
      callStatus,
      turnStart,
      rawEvents,
    });
  }

  const desc = describeCall(c);
  const stats = diffStats(c);
  const title = desc.target ? `${desc.verb} · ${desc.target}` : `${desc.verb} ${c.name}`;
  return {
    ...base,
    id: ctx.nextId('n-tool'),
    kind: 'tool',
    title,
    subtitle: stats ? `${c.name} · +${stats.added} −${stats.removed}` : c.name,
    toolKind,
    bucket: bucketOf(toolKind),
    status: callStatus,
    start: c.startedAt,
    end: c.endedAt,
    durationMs: callDuration(c),
    call: c,
    searchText: buildSearchText([title, c.name, desc.verb, desc.target, c.input, c.output]),
  };
}

/** 会话级未直接挂在工具调用下的关联任务（例如 handoffFromChat） */
export function expandUnreferencedSubTasks(ctx: SubagentExpandContext): void {
  const { input, visitedTasks, referencedTasks } = ctx;
  if (input.scope !== 'session' || !input.subTasks) return;
  for (const [taskId, tp] of Object.entries(input.subTasks)) {
    if (referencedTasks.has(taskId) || visitedTasks.has(taskId)) continue;
    visitedTasks.add(taskId);
    const tLaneId = registerSubLane(ctx, 'lane-task', {
      name: tp.title,
      backend: tp.executorKind === 'nomi' ? 'nomi' : 'other',
      kind: 'task',
      parentLaneId: 'main',
      status: tp.running ? 'running' : 'done',
    });
    ctx.processTurns(
      tLaneId,
      pairMessagesIntoTurns(tp.messages, tp.liveTrace, tp.liveText, tp.liveStartedAt),
      1,
      true,
    );
  }
}
