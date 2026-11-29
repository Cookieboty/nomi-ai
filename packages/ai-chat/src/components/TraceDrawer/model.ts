/**
 * 执行轨迹数据模型（纯函数，无 React，便于单测）：
 * - 向后兼容原有单轮瀑布图工具函数（turnWindow / waterfallRows / barOf 等）；
 * - 统一建模单轮（turn）、整次会话（session）与后台任务（task）的多层级轨迹文档；
 * - 完整还原主代理与子代理（进程内 parentId / delegate_to_cli / delegate_to_nomi）的思考与工具调用；
 * - 提供全文检索、多维筛选、思考脉络提取与耗时洞察计算。
 */
import { t } from '@nomi-ai/ui';

import type { ConvMessage } from '../../types/conversation';
import { cacheHitRate } from '../../utils/cacheHit';
import type { EndpointKey } from '../../utils/endpointBadge';
import { reduceTrace } from '../../utils/toolTrace';

import { analyzeTraceModels } from './modelAudit';
import { SLOW_STEP_MS } from './queries';
import { attachRequestsToTurns, buildSearchText, inferMessageBackend } from './requestMatch';
import {
  buildAttemptTurnInputs,
  buildTurnEntryNode,
  buildWavesFromNodes,
  collectDelegateCallsByTab,
  expandUnreferencedSubTasks,
  pairMessagesIntoTurns,
  type PairedTurnInput,
  type SubagentExpandContext,
} from './subagentExpand';
import type {
  BuildTraceDocumentInput,
  TraceAgentLane,
  TraceDocument,
  TraceModelAnalysis,
  TraceNode,
  TraceNodeStatus,
  TraceStats,
  TraceTurn,
} from './types';
import { FALLBACK_WINDOW_MS, turnWindow } from './waterfall';

export type {
  BuildTraceDocumentInput,
  SubTabPayload,
  SubTaskPayload,
  TraceAgentLane,
  TraceDocument,
  TraceNode,
  TraceNodeKind,
  TraceNodeStatus,
  TraceScope,
  TraceStats,
  TraceTurn,
  TraceWave,
} from './types';
export * from './waterfall';
export * from './queries';
export * from './modelAudit';
export { inferMessageBackend };

function computeWindowAndStats(
  messages: readonly ConvMessage[],
  mainBackend: EndpointKey | null | undefined,
  orderedNodeIds: readonly string[],
  nodesById: Readonly<Record<string, TraceNode>>,
  rootTurnIds: readonly string[],
  modelAnalysis: TraceModelAnalysis,
): { from: number; to: number; stats: TraceStats } {
  let minAt = Number.POSITIVE_INFINITY;
  let maxAt = Number.NEGATIVE_INFINITY;
  let thinkingCount = 0;
  let toolCount = 0;
  let subagentCount = 0;
  let failedCount = 0;
  let slowCount = 0;
  let requestCount = 0;

  for (const id of orderedNodeIds) {
    const n = nodesById[id]!;
    if (n.start !== undefined && Number.isFinite(n.start)) {
      minAt = Math.min(minAt, n.start);
      maxAt = Math.max(maxAt, n.end ?? n.start);
    }
    if (n.kind === 'thinking') thinkingCount += 1;
    else if (n.kind === 'tool') toolCount += 1;
    else if (n.kind === 'subagent') subagentCount += 1;
    else if (n.kind === 'request') requestCount += 1;
    if (n.status === 'error') failedCount += 1;
    if (n.durationMs !== undefined && n.durationMs >= SLOW_STEP_MS) slowCount += 1;
  }
  if (!Number.isFinite(minAt)) {
    const lastMsg = messages[messages.length - 1];
    if (lastMsg) ({ from: minAt, to: maxAt } = turnWindow(lastMsg));
    else {
      maxAt = Date.now();
      minAt = maxAt - FALLBACK_WINDOW_MS;
    }
  }

  let inputTokens = 0;
  let outputTokens = 0;
  let cacheReadTokens = 0;
  let costUsd = 0;
  let hasCost = false;
  for (const m of messages) {
    if (m.role !== 'assistant' || !m.usage) continue;
    inputTokens += m.usage.inputTokens ?? 0;
    outputTokens += m.usage.outputTokens ?? 0;
    cacheReadTokens += m.usage.cacheReadTokens ?? 0;
    if (m.usage.costUsd !== undefined) {
      costUsd += m.usage.costUsd;
      hasCost = true;
    }
  }
  const hitRate =
    mainBackend === 'nomi' && inputTokens > 0
      ? cacheHitRate(inputTokens, cacheReadTokens)
      : undefined;

  return {
    from: minAt,
    to: Math.max(maxAt, minAt + 1),
    stats: {
      turns: rootTurnIds.length,
      thinkingCount,
      toolCount,
      subagentCount,
      failedCount,
      slowCount,
      requestCount,
      modelAnomalyCount: modelAnalysis.summary.mismatchCount + modelAnalysis.summary.suspectCount,
      inputTokens,
      outputTokens,
      cacheReadTokens,
      ...(hitRate !== undefined ? { hitRate } : {}),
      ...(hasCost ? { costUsd } : {}),
    },
  };
}

/**
 * 构建统一 TraceDocument（同时服务轨迹图、时间线、思考脉络、搜索、检查器）。
 */
export function buildTraceDocument(input: BuildTraceDocumentInput): TraceDocument {
  const lanes: TraceAgentLane[] = [];
  const lanesById: Record<string, TraceAgentLane> = {};
  const turns: TraceTurn[] = [];
  const turnsById: Record<string, TraceTurn> = {};
  const nodesById: Record<string, TraceNode> = {};
  const orderedNodeIds: string[] = [];
  const rootTurnIds: string[] = [];

  const mainLane: TraceAgentLane = {
    id: 'main',
    name: input.mainLaneName,
    backend: input.mainBackend ?? null,
    kind: input.scope === 'task' ? 'task' : 'main',
    ...(input.mainTabId ? { tabId: input.mainTabId } : {}),
    status: 'done',
    stepCount: 0,
  };
  lanes.push(mainLane);
  lanesById[mainLane.id] = mainLane;

  let seq = 0;
  const nextId = (prefix: string) => `${prefix}-${++seq}`;
  const addNode = (node: TraceNode) => {
    nodesById[node.id] = node;
    orderedNodeIds.push(node.id);
    const lane = lanesById[node.laneId];
    if (lane && node.kind !== 'request') lane.stepCount += 1;
  };

  // 统计所有委派 tab 的调用列表，用于同一 tab 复用时的时间窗切片
  const callsByTab = collectDelegateCallsByTab(
    input.messages,
    input.tabLookupByCallId,
    input.tabLookupByTaskId,
  );

  const processTurnsForLane = (
    laneId: string,
    turnInputs: readonly PairedTurnInput[],
    depth: number,
    isRoot: boolean,
  ): string[] => {
    const laneTurnIds: string[] = [];
    turnInputs.forEach((ti, idx) => {
      const turnId = nextId(`turn-${laneId}`);
      const msg = ti.assistant;
      const isLive = !msg && !!(ti.liveTrace?.length || ti.liveText);
      const rawEvents = msg?.trace ?? ti.liveTrace ?? [];
      const entries = reduceTrace(rawEvents);
      const turnEnd = msg?.at;
      const turnStart = ti.liveStartedAt ?? ti.user?.at ?? (msg ? turnWindow(msg).from : undefined);
      const status: TraceNodeStatus = isLive
        ? 'running'
        : msg?.stopped
          ? 'stopped'
          : msg?.error
            ? 'error'
            : 'done';
      const turnLabel =
        input.scope === 'task' && ti.attempt
          ? t('ui.devtools.attempt-n', String(idx + 1))
          : msg?.origin === 'background'
            ? t('ui.devtools.background-follow-up')
            : t('ui.devtools.turn-n', String(idx + 1));

      const turnNodes: TraceNode[] = [];
      const pushTurnNode = (node: TraceNode) => {
        turnNodes.push(node);
        addNode(node);
      };

      // 1. 用户输入节点
      if (ti.user?.text) {
        pushTurnNode({
          id: nextId('n-user'),
          kind: 'user',
          laneId,
          turnId,
          depth,
          title: t('ui.devtools.user-input'),
          subtitle: ti.user.text.replace(/\s+/g, ' ').trim().slice(0, 72),
          status: 'done',
          start: ti.user.at,
          end: ti.user.at,
          text: ti.user.text,
          message: ti.user,
          searchText: buildSearchText([t('ui.devtools.user-input'), ti.user.text]),
        });
      }

      // 2. 轨迹条目（思考 / 插话 / 计划 / 工具 / 子代理）
      for (let ei = 0; ei < entries.length; ei++) {
        const node = buildTurnEntryNode(expandCtx, {
          entries,
          index: ei,
          laneId,
          turnId,
          depth,
          isLive,
          turnStart,
          turnEnd,
          rawEvents,
        });
        if (node) pushTurnNode(node);
      }

      // 3. 错误或助手正文节点
      const replyText = msg?.text ?? ti.liveText ?? '';
      if (msg?.error) {
        pushTurnNode({
          id: nextId('n-err'),
          kind: 'error',
          laneId,
          turnId,
          depth,
          title: t('ui.foundation.failed'),
          subtitle: msg.error.replace(/\s+/g, ' ').trim().slice(0, 80),
          status: 'error',
          start: turnEnd,
          end: turnEnd,
          text: msg.error,
          message: msg,
          searchText: buildSearchText([t('ui.foundation.failed'), msg.error]),
        });
      } else if (replyText.trim() || msg) {
        const preview = replyText.replace(/\s+/g, ' ').trim().slice(0, 72);
        pushTurnNode({
          id: nextId('n-reply'),
          kind: 'reply',
          laneId,
          turnId,
          depth,
          title: t('ui.slash-commands.assistant-replies'),
          subtitle: preview || (msg?.stopped ? t('ui.chat-settings.stopped') : undefined),
          status: isLive ? 'running' : msg?.stopped ? 'stopped' : 'done',
          start: turnEnd,
          end: turnEnd,
          durationMs: msg?.durationMs,
          text: replyText,
          message: msg,
          attempt: ti.attempt,
          searchText: buildSearchText([
            t('ui.slash-commands.assistant-replies'),
            replyText,
            msg?.model,
          ]),
        });
      }

      const timedStarts = turnNodes
        .map((n) => n.start)
        .filter((x): x is number => x !== undefined && Number.isFinite(x));
      const timedEnds = turnNodes
        .map((n) => n.end ?? n.start)
        .filter((x): x is number => x !== undefined && Number.isFinite(x));
      const tStart = turnStart ?? (timedStarts.length ? Math.min(...timedStarts) : undefined);
      const tEnd = turnEnd ?? (timedEnds.length ? Math.max(...timedEnds) : undefined);

      const turnObj: TraceTurn = {
        id: turnId,
        laneId,
        index: idx + 1,
        label: turnLabel,
        startedAt: tStart,
        endedAt: tEnd,
        durationMs:
          msg?.durationMs ??
          (tStart !== undefined && tEnd !== undefined && tEnd >= tStart
            ? tEnd - tStart
            : undefined),
        status,
        backend: inferMessageBackend(msg, lanesById[laneId]?.backend ?? null),
        model: msg?.model,
        usage: msg?.usage,
        nodeIds: turnNodes.map((n) => n.id),
        requestNodeIds: [],
        waves: buildWavesFromNodes(turnNodes),
        ...(ti.triggerNote ? { triggerNote: ti.triggerNote } : {}),
      };
      turns.push(turnObj);
      turnsById[turnId] = turnObj;
      laneTurnIds.push(turnId);
      if (isRoot) rootTurnIds.push(turnId);
    });
    return laneTurnIds;
  };

  const expandCtx: SubagentExpandContext = {
    input,
    lanes,
    lanesById,
    visitedTabs: new Set<string>(),
    visitedTasks: new Set<string>(),
    referencedTasks: new Set<string>(),
    callsByTab,
    nextId,
    processTurns: processTurnsForLane,
  };

  const mainTurnInputs =
    input.messages.length === 0 && input.attempts?.length
      ? buildAttemptTurnInputs(input)
      : pairMessagesIntoTurns(input.messages, input.liveTrace, input.liveText, input.liveStartedAt);

  processTurnsForLane('main', mainTurnInputs, 0, true);
  expandUnreferencedSubTasks(expandCtx);

  const unassignedRequestIds = attachRequestsToTurns({
    requests: input.requests,
    lanes,
    lanesById,
    turns,
    nextId,
    addNode,
  });

  // 模型切换追踪与指纹/质量核验分析，并将结论回填至各个 Turn
  const modelAnalysis = analyzeTraceModels(turns, nodesById, lanesById);
  for (const tr of turns) {
    const audit = modelAnalysis.turnAuditsByTurnId[tr.id];
    if (!audit) continue;
    tr.modelAudit = audit;
    if (audit.observedModel) tr.responseModel = audit.observedModel;
    if (audit.switchedFromModel) tr.switchedFromModel = audit.switchedFromModel;
    if (audit.verdict === 'mismatch') {
      for (const reqNid of tr.requestNodeIds) {
        const rn = nodesById[reqNid];
        if (rn) rn.searchText = `${rn.searchText} mismatch fingerprint`;
      }
    }
  }

  if (turns.some((tr) => tr.status === 'running')) mainLane.status = 'running';
  else if (turns.some((tr) => tr.status === 'error')) mainLane.status = 'error';

  const { from, to, stats } = computeWindowAndStats(
    input.messages,
    input.mainBackend,
    orderedNodeIds,
    nodesById,
    rootTurnIds,
    modelAnalysis,
  );

  return {
    scope: input.scope,
    title: input.title,
    subtitle: input.subtitle,
    from,
    to,
    lanes,
    lanesById,
    turns,
    turnsById,
    nodesById,
    orderedNodeIds,
    rootTurnIds,
    unassignedRequestIds,
    stats,
    modelAnalysis,
  };
}
