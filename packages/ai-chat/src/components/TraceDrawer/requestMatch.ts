/**
 * 请求端点归一化、后端推断、请求归属打分匹配与 request 节点构建（纯函数，无 React）。
 */
import { t } from '@nomi-ai/ui';

import type { QualityRequestItem } from '../../services/qualityClient';
import type { ConvMessage } from '../../types/conversation';
import { ENDPOINT_NAME, type EndpointKey } from '../../utils/endpointBadge';

import { canonicalModelName, stripProviderPrefix } from './modelIdentity';
import type { TraceAgentLane, TraceNode, TraceTurn } from './types';

export function buildSearchText(parts: Array<string | number | undefined | null>): string {
  return parts
    .filter((p): p is string | number => p !== undefined && p !== null && p !== '')
    .join(' ')
    .toLowerCase();
}

export function normalizeEndpointKey(raw?: string | null): EndpointKey | null {
  const b = raw?.trim().toLowerCase() ?? '';
  if (!b) return null;
  if (b === 'api' || b === 'nomi') return 'nomi';
  if (b in ENDPOINT_NAME) return b as EndpointKey;
  if (b.endsWith('-code')) {
    const base = b.slice(0, -5);
    if (base in ENDPOINT_NAME) return base as EndpointKey;
  }
  return 'other';
}

export function inferEndpoint(backend?: string | null): EndpointKey | null {
  return normalizeEndpointKey(backend);
}

/** 识别单条消息的实际执行底座（优先读取消息自带的 runtimeBackend / label，否则回退泳道底座）。 */
export function inferMessageBackend(
  msg?: ConvMessage,
  fallback?: EndpointKey | null,
): EndpointKey | null {
  const rawB =
    msg?.raw && typeof msg.raw === 'object'
      ? (msg.raw as { runtimeBackend?: unknown }).runtimeBackend
      : undefined;
  if (typeof rawB === 'string' && rawB.trim()) return normalizeEndpointKey(rawB);
  const label = msg?.label?.trim();
  if (label) {
    for (const [k, v] of Object.entries(ENDPOINT_NAME)) {
      if (v === label) return k as EndpointKey;
    }
  }
  return fallback ?? null;
}

function requestMatchesTurnBackend(r: QualityRequestItem, tr: TraceTurn): boolean {
  if (!tr.backend) return true;
  const reqBackend = normalizeEndpointKey(r.client);
  if (!reqBackend || reqBackend === 'other') return true;
  if (reqBackend === 'nomi' && tr.backend !== 'nomi') return false;
  if (reqBackend !== 'nomi' && tr.backend !== reqBackend) return false;
  return true;
}

function pickTurnForRequest(
  r: QualityRequestItem,
  turns: readonly TraceTurn[],
  lanesById: Readonly<Record<string, TraceAgentLane>>,
  hasTaggedLane: boolean,
): TraceTurn | undefined {
  const laneMatches = r.tabId ? turns.filter((tr) => lanesById[tr.laneId]?.tabId === r.tabId) : [];
  if (r.tabId && laneMatches.length === 0 && hasTaggedLane) return undefined;
  const pool = laneMatches.length ? laneMatches : turns;
  const reqCanon = canonicalModelName(r.upstreamModel || r.model || '');

  let best: TraceTurn | undefined;
  let bestScore = -Infinity;
  for (const tr of pool) {
    if (!requestMatchesTurnBackend(r, tr)) continue;
    if (tr.startedAt === undefined) continue;
    const turnEndBound =
      tr.endedAt ?? (tr.status === 'running' ? Number.POSITIVE_INFINITY : tr.startedAt);
    if (r.ts < tr.startedAt - 2000 || r.ts > turnEndBound + 2000) continue;
    const inside = r.ts >= tr.startedAt && r.ts <= turnEndBound;
    const modelOk =
      reqCanon !== '' && tr.model !== undefined && canonicalModelName(tr.model) === reqCanon;
    const mid = Number.isFinite(turnEndBound) ? (tr.startedAt + turnEndBound) / 2 : tr.startedAt;
    const distPenalty = Math.abs(r.ts - mid) / 100_000;
    const score = (inside ? 10 : 0) + (modelOk ? 5 : 0) - distPenalty;
    if (score > bestScore) {
      bestScore = score;
      best = tr;
    }
  }
  return best;
}

export interface AttachRequestsParams {
  requests?: readonly QualityRequestItem[];
  lanes: readonly TraceAgentLane[];
  lanesById: Readonly<Record<string, TraceAgentLane>>;
  turns: readonly TraceTurn[];
  nextId: (prefix: string) => string;
  addNode: (node: TraceNode) => void;
}

/**
 * 关联网关请求到最近匹配的 Turn（先验证底座与 tabId 一致性，再按严格时间窗 + 模型匹配度打分；绝不硬塞 pool[0]）。
 */
export function attachRequestsToTurns(params: AttachRequestsParams): string[] {
  const { requests, lanes, lanesById, turns, nextId, addNode } = params;
  const unassignedRequestIds: string[] = [];
  const sortedReqs = [...(requests ?? [])].sort((a, b) => a.ts - b.ts);
  const hasTaggedLane = lanes.some((l) => Boolean(l.tabId));

  for (const r of sortedReqs) {
    const matchedTurn = pickTurnForRequest(r, turns, lanesById, hasTaggedLane);
    if (!matchedTurn && turns.length > 0) {
      unassignedRequestIds.push(r.id);
      continue;
    }
    const reqEnd = r.ts + r.timing.endMs;
    const reqId = nextId('n-req');
    const observedResp = r.fingerprint?.responseModel || r.responseModel;
    const baseReqTitle = r.display ?? r.model ?? t('ui.devtools.model-request');
    const isRespDiff =
      !!observedResp &&
      canonicalModelName(observedResp) !==
        canonicalModelName(r.upstreamModel || r.model || baseReqTitle);
    const reqTitle = isRespDiff
      ? `${stripProviderPrefix(baseReqTitle) || baseReqTitle} → ${stripProviderPrefix(observedResp!) || observedResp}`
      : baseReqTitle;
    const reqSub = [
      r.providerName ?? r.provider,
      r.timing.firstContentMs !== undefined ? `TTFT ${Math.round(r.timing.firstContentMs)}ms` : '',
    ]
      .filter(Boolean)
      .join(' · ');
    const reqNode: TraceNode = {
      id: reqId,
      kind: 'request',
      laneId: matchedTurn?.laneId ?? 'main',
      turnId: matchedTurn?.id ?? 'unassigned',
      depth: 0,
      title: reqTitle,
      subtitle: reqSub || undefined,
      status: r.outcome === 'ok' ? 'done' : 'error',
      start: r.ts,
      end: reqEnd,
      durationMs: r.timing.endMs,
      firstAt: r.timing.firstContentMs !== undefined ? r.ts + r.timing.firstContentMs : undefined,
      req: r,
      searchText: buildSearchText([
        reqTitle,
        r.model,
        r.upstreamModel,
        r.responseModel,
        r.fingerprint?.responseModel,
        r.fingerprint?.responseId,
        r.fingerprint?.systemFingerprint,
        r.providerName,
        r.provider,
        r.traceId,
        r.errorKind,
      ]),
    };
    addNode(reqNode);
    if (matchedTurn) matchedTurn.requestNodeIds.push(reqId);
    else unassignedRequestIds.push(reqId);
  }

  return unassignedRequestIds;
}
