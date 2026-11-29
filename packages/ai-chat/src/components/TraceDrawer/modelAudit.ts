/**
 * 模型切换追踪与指纹验真/质量分析引擎（纯函数，无 React）：
 * - 模型名称归一化与厂商识别见 `./modelIdentity`；
 * - 单条请求指纹核验见 `./requestAudit`；
 * - 本模块负责会话内跨轮模型切换识别、时间连续分段统计、分模型运行质量对比与整体汇总；
 * - 严格区隔「指纹不符(mismatch)」与「质量疑点/运行异常(suspect)」，避免把超时/网络错误误判为模型替换。
 */
import { t } from '@nomi-ai/ui';

import type { QualityRequestItem } from '../../services/qualityClient';
import { cacheHitRate } from '../../utils/cacheHit';

import {
  canonicalModelName,
  classifyModelNameMatch,
  inferModelVendor,
  stripProviderPrefix,
} from './modelIdentity';
import { auditQualityRequest } from './requestAudit';
import type {
  AuditEvidence,
  ModelAuditVerdict,
  RequestModelAudit,
  TraceAgentLane,
  TraceModelAnalysis,
  TraceModelSegment,
  TraceModelSummary,
  TraceModelSwitch,
  TraceNode,
  TraceTurn,
  TurnModelAudit,
} from './types';

export type {
  AuditEvidence,
  AuditEvidenceStatus,
  ModelAuditVerdict,
  RequestModelAudit,
  TraceModelAnalysis,
  TraceModelAuditSummary,
  TraceModelSegment,
  TraceModelSummary,
  TraceModelSwitch,
  TurnModelAudit,
} from './types';
export {
  canonicalModelName,
  classifyModelNameMatch,
  explicitModelId,
  inferModelVendor,
  stripProviderPrefix,
  type ModelNameMatch,
} from './modelIdentity';
export { auditQualityRequest, requestOutputTps } from './requestAudit';

const VERDICT_RANK: Record<ModelAuditVerdict, number> = {
  mismatch: 4,
  suspect: 3,
  verified: 2,
  unverified: 1,
};

export function worstVerdict(list: readonly ModelAuditVerdict[]): ModelAuditVerdict {
  let best: ModelAuditVerdict = 'unverified';
  for (const v of list) {
    if (VERDICT_RANK[v] > VERDICT_RANK[best]) best = v;
  }
  return best;
}

function reportedModel(
  tr: TraceTurn,
  replyMsg?: { model?: string; responseModel?: string },
): string | undefined {
  return (tr.responseModel || tr.model || replyMsg?.model || '').trim() || undefined;
}

/**
 * 仅凭回复消息（无网关请求）比对请求模型与回复记录：exact / alias 一致，mismatch 才是跨厂商冲突。
 */
function historyModelVerdict(
  tr: TraceTurn,
  replyMsg?: { model?: string; responseModel?: string },
): ModelAuditVerdict {
  const recorded = (replyMsg?.responseModel || '').trim();
  const requested = reportedModel(tr, replyMsg);
  if (!recorded || !requested) return 'unverified';
  const expV = inferModelVendor(stripProviderPrefix(requested) || requested);
  const obsV = inferModelVendor(stripProviderPrefix(recorded) || recorded);
  if (expV && obsV && expV !== obsV) return 'mismatch';
  return 'verified';
}

function modelKeyAndName(
  rawModel?: string,
  req?: QualityRequestItem,
): { key: string; name: string } | null {
  const raw = (rawModel || req?.upstreamModel || req?.model || '').trim();
  if (!raw && !req?.display) return null;
  const clean = raw ? stripProviderPrefix(raw) || raw : req!.display!;
  const key = canonicalModelName(raw || clean) || clean.toLowerCase();
  const name = req?.display && clean === req.model ? req.display : clean;
  return { key, name };
}

function formatTurnsRange(turns: readonly TraceTurn[]): string {
  if (!turns.length) return '';
  if (turns.length === 1) return turns[0]!.label;
  return `${turns[0]!.label} – ${turns[turns.length - 1]!.label}`;
}

/**
 * 扫描整份轨迹的 Turn / Request，生成会话内模型切换链、分模型质量对比与整体指纹验真结论。
 */
export function analyzeTraceModels(
  turns: readonly TraceTurn[],
  nodesById: Readonly<Record<string, TraceNode>>,
  lanesById: Readonly<Record<string, TraceAgentLane>>,
): TraceModelAnalysis {
  const requestAudits: RequestModelAudit[] = [];
  const requestAuditsByReqId: Record<string, RequestModelAudit> = {};
  const turnAuditsByTurnId: Record<string, TurnModelAudit> = {};
  const switches: TraceModelSwitch[] = [];
  const segments: TraceModelSegment[] = [];

  interface ModelAcc {
    key: string;
    name: string;
    vendor: string | null;
    turnIds: string[];
    reqAudits: RequestModelAudit[];
    verdicts: ModelAuditVerdict[];
    observedModels: Set<string>;
    fallbackTtfts: number[];
    fallbackInputs: number;
    fallbackOutputs: number;
    fallbackCacheRead: number;
    fallbackOk: number;
    fallbackFailed: number;
  }
  const byModelMap = new Map<string, ModelAcc>();

  // 按泳道分组并保持时间序
  const turnsByLane = new Map<string, TraceTurn[]>();
  for (const tr of turns) {
    const list = turnsByLane.get(tr.laneId) ?? [];
    list.push(tr);
    turnsByLane.set(tr.laneId, list);
  }

  for (const [laneId, laneTurns] of turnsByLane) {
    const lane = lanesById[laneId];
    let prevModelInfo: { key: string; name: string } | null = null;
    let curSeg: {
      modelKey: string;
      modelName: string;
      vendor: string | null;
      turns: TraceTurn[];
      verdicts: ModelAuditVerdict[];
      observed: Set<string>;
      switchedFrom?: string;
    } | null = null;

    const flushSegment = () => {
      if (!curSeg || !curSeg.turns.length) return;
      segments.push({
        id: `seg-${laneId}-${segments.length + 1}`,
        laneId,
        modelKey: curSeg.modelKey,
        modelName: curSeg.modelName,
        vendor: curSeg.vendor,
        turnIds: curSeg.turns.map((tItem) => tItem.id),
        turnRangeLabel: formatTurnsRange(curSeg.turns),
        verdict: worstVerdict(curSeg.verdicts),
        observedModels: [...curSeg.observed],
        ...(curSeg.switchedFrom ? { switchedFromModel: curSeg.switchedFrom } : {}),
      });
      curSeg = null;
    };

    for (const tr of laneTurns) {
      const reqNodes = tr.requestNodeIds
        .map((id) => nodesById[id])
        .filter((n): n is TraceNode => !!n && n.kind === 'request' && !!n.req);
      const replyNode = tr.nodeIds
        .map((id) => nodesById[id])
        .find((n) => n && (n.kind === 'reply' || n.kind === 'error') && n.message);
      const replyMsg = replyNode?.message;
      const turnRawModel =
        tr.model || replyMsg?.model || reqNodes[0]?.req?.upstreamModel || reqNodes[0]?.req?.model;
      const modelInfo = modelKeyAndName(turnRawModel, reqNodes[0]?.req);

      const auditsForTurn: RequestModelAudit[] = [];
      for (const rn of reqNodes) {
        const audit = auditQualityRequest(rn.req!, tr.model || replyMsg?.model, tr.id);
        auditsForTurn.push(audit);
        requestAudits.push(audit);
        requestAuditsByReqId[rn.req!.id] = audit;
      }

      // 若当轮无网关请求记录但消息自身携带了 responseModel（历史兼容或直连反馈），补一条核验依据；
      // 只有模型名本身，没有响应头 / 指纹，所以不一致时按证据强度记为 suspect 而不是 mismatch。
      const fallbackEvidences: AuditEvidence[] = [];
      let fallbackVerdict: ModelAuditVerdict = 'unverified';
      const msgRespModel = replyMsg?.responseModel?.trim();
      if (!auditsForTurn.length && msgRespModel && turnRawModel) {
        const reqClean = stripProviderPrefix(turnRawModel) || turnRawModel;
        const obsClean = stripProviderPrefix(msgRespModel) || msgRespModel;
        const expV = inferModelVendor(reqClean);
        const obsV = inferModelVendor(obsClean);
        const msgMatch = classifyModelNameMatch(turnRawModel, msgRespModel);
        if (msgMatch === 'exact' || msgMatch === 'alias') {
          fallbackVerdict = 'verified';
          fallbackEvidences.push({
            id: 'msg-model-match',
            status: 'pass',
            category: 'model',
            message: t('ui.devtools.evidence-model-match', msgRespModel),
          });
          if (msgMatch === 'alias') {
            fallbackEvidences.push({
              id: 'msg-model-alias',
              status: 'info',
              category: 'model',
              message: t('ui.devtools.evidence-model-alias', reqClean, msgRespModel),
            });
          }
        } else if (expV && obsV && expV !== obsV) {
          fallbackVerdict = 'mismatch';
          fallbackEvidences.push({
            id: 'msg-model-cross',
            status: 'fail',
            category: 'model',
            message: t('ui.devtools.evidence-model-cross-vendor', reqClean, expV, obsClean, obsV),
          });
        } else if (msgMatch === 'family') {
          fallbackVerdict = 'suspect';
          fallbackEvidences.push({
            id: 'msg-model-diff',
            status: 'warn',
            category: 'model',
            message: t('ui.devtools.evidence-model-history-diff', reqClean, msgRespModel),
          });
        } else {
          fallbackVerdict = 'mismatch';
          fallbackEvidences.push({
            id: 'msg-model-diff',
            status: 'fail',
            category: 'model',
            message: t('ui.devtools.evidence-model-mismatch', reqClean, msgRespModel),
          });
        }
      }

      const observedFromReqs = auditsForTurn
        .map((a) => a.observedModel)
        .filter((x): x is string => !!x);
      const turnObservedModel =
        observedFromReqs.find(
          (m) => !turnRawModel || canonicalModelName(m) !== canonicalModelName(turnRawModel),
        ) ??
        observedFromReqs[0] ??
        msgRespModel;

      const historyEvidence: AuditEvidence[] = [];
      if (auditsForTurn.some((a) => a.verdict !== 'mismatch') && msgRespModel && turnRawModel) {
        const expV = inferModelVendor(stripProviderPrefix(turnRawModel) || turnRawModel);
        const obsV = inferModelVendor(stripProviderPrefix(msgRespModel) || msgRespModel);
        if (expV && obsV && expV !== obsV && !auditsForTurn.some((a) => a.verdict === 'mismatch')) {
          historyEvidence.push({
            id: 'msg-model-cross',
            status: 'fail',
            category: 'model',
            message: t(
              'ui.devtools.evidence-model-cross-vendor',
              stripProviderPrefix(turnRawModel) || turnRawModel,
              expV,
              stripProviderPrefix(msgRespModel) || msgRespModel,
              obsV,
            ),
          });
        }
      }

      // 已被请求覆盖的回合只取请求侧判定，回复记录里的冲突出 historyVerdict 进总览，不重复加码
      const turnVerdict = auditsForTurn.length
        ? worstVerdict(auditsForTurn.map((a) => a.verdict))
        : fallbackVerdict;

      let switchedFrom: string | undefined;
      if (modelInfo && prevModelInfo && prevModelInfo.key !== modelInfo.key) {
        switchedFrom = prevModelInfo.name;
        switches.push({
          turnId: tr.id,
          turnLabel: tr.label,
          laneId,
          laneName: lane?.name ?? laneId,
          fromModel: prevModelInfo.name,
          toModel: modelInfo.name,
          at: tr.startedAt,
        });
      }

      const ttfts = auditsForTurn
        .map((a) => a.ttftMs)
        .filter((x): x is number => x !== undefined && Number.isFinite(x));
      const tpsVals = auditsForTurn
        .map((a) => a.tps)
        .filter((x): x is number => x !== undefined && Number.isFinite(x));
      // 有请求的回合：回复消息记录与请求模型冲突（且请求本身没抓到时）也按回复证据记一次
      const combinedEvidences = auditsForTurn.length
        ? [...auditsForTurn.flatMap((a) => a.evidences), ...historyEvidence]
        : fallbackEvidences;
      const historyVerdict = auditsForTurn.length
        ? historyEvidence.length
          ? ('mismatch' as const)
          : ('unverified' as const)
        : turnVerdict === 'unverified'
          ? historyModelVerdict(tr, replyMsg)
          : 'unverified';

      turnAuditsByTurnId[tr.id] = {
        turnId: tr.id,
        verdict: turnVerdict,
        requestedModel: modelInfo?.name ?? turnRawModel,
        observedModel: turnObservedModel,
        ...(switchedFrom ? { switchedFromModel: switchedFrom } : {}),
        requestCount: auditsForTurn.length,
        okCount: auditsForTurn.filter((a) => a.outcome === 'ok').length,
        ...(ttfts.length ? { avgTtftMs: ttfts.reduce((s, x) => s + x, 0) / ttfts.length } : {}),
        ...(tpsVals.length ? { avgTps: tpsVals.reduce((s, x) => s + x, 0) / tpsVals.length } : {}),
        evidences: combinedEvidences,
        historyVerdict,
      };

      if (modelInfo) {
        // 更新分模型累计
        let acc = byModelMap.get(modelInfo.key);
        if (!acc) {
          acc = {
            key: modelInfo.key,
            name: modelInfo.name,
            vendor: inferModelVendor(modelInfo.name),
            turnIds: [],
            reqAudits: [],
            verdicts: [],
            observedModels: new Set<string>(),
            fallbackTtfts: [],
            fallbackInputs: 0,
            fallbackOutputs: 0,
            fallbackCacheRead: 0,
            fallbackOk: 0,
            fallbackFailed: 0,
          };
          byModelMap.set(modelInfo.key, acc);
        }
        acc.turnIds.push(tr.id);
        acc.reqAudits.push(...auditsForTurn);
        acc.verdicts.push(turnVerdict);
        if (turnObservedModel) acc.observedModels.add(turnObservedModel);
        if (!auditsForTurn.length) {
          if (tr.durationMs !== undefined) acc.fallbackTtfts.push(tr.durationMs);
          if (tr.usage) {
            acc.fallbackInputs += tr.usage.inputTokens ?? 0;
            acc.fallbackOutputs += tr.usage.outputTokens ?? 0;
            acc.fallbackCacheRead += tr.usage.cacheReadTokens ?? 0;
          }
          if (tr.status === 'error') acc.fallbackFailed += 1;
          else if (tr.status === 'done') acc.fallbackOk += 1;
        }

        // 维护连续分段
        if (!curSeg || curSeg.modelKey !== modelInfo.key) {
          flushSegment();
          curSeg = {
            modelKey: modelInfo.key,
            modelName: modelInfo.name,
            vendor: inferModelVendor(modelInfo.name),
            turns: [tr],
            verdicts: [turnVerdict],
            observed: new Set(turnObservedModel ? [turnObservedModel] : []),
            switchedFrom,
          };
        } else {
          curSeg.turns.push(tr);
          curSeg.verdicts.push(turnVerdict);
          if (turnObservedModel) curSeg.observed.add(turnObservedModel);
        }

        prevModelInfo = modelInfo;
      }
    }
    flushSegment();
  }

  const byModel: TraceModelSummary[] = [...byModelMap.values()].map((acc) => {
    const reqs = acc.reqAudits;
    const reqCount = reqs.length;
    const okCount = reqCount ? reqs.filter((r) => r.outcome === 'ok').length : acc.fallbackOk;
    const failedCount = reqCount
      ? reqs.filter((r) => r.outcome !== 'ok' && r.outcome !== 'client-cancel').length
      : acc.fallbackFailed;
    const denom = okCount + failedCount;
    const ttfts = reqs
      .map((r) => r.ttftMs)
      .filter((x): x is number => x !== undefined && Number.isFinite(x));
    const e2es = reqs.map((r) => r.endMs).filter((x) => Number.isFinite(x) && x > 0);
    const tpss = reqs
      .map((r) => r.tps)
      .filter((x): x is number => x !== undefined && Number.isFinite(x));
    const inputTokens = reqCount ? reqs.reduce((s, r) => s + r.inputTokens, 0) : acc.fallbackInputs;
    const outputTokens = reqCount
      ? reqs.reduce((s, r) => s + r.outputTokens, 0)
      : acc.fallbackOutputs;
    const cacheReadTokens = reqCount
      ? reqs.reduce((s, r) => s + r.cacheReadTokens, 0)
      : acc.fallbackCacheRead;
    const verdict = worstVerdict(acc.verdicts);
    const anomalyCount = reqCount
      ? reqs.filter((r) => r.verdict === 'mismatch' || r.verdict === 'suspect').length
      : acc.verdicts.filter((v) => v === 'mismatch' || v === 'suspect').length;

    return {
      modelKey: acc.key,
      modelName: acc.name,
      vendor: acc.vendor,
      turnCount: acc.turnIds.length,
      turnIds: acc.turnIds,
      requestCount: reqCount,
      okCount,
      failedCount,
      ...(denom > 0 ? { successRate: okCount / denom } : {}),
      ...(ttfts.length ? { avgTtftMs: ttfts.reduce((s, x) => s + x, 0) / ttfts.length } : {}),
      ...(e2es.length ? { avgE2eMs: e2es.reduce((s, x) => s + x, 0) / e2es.length } : {}),
      ...(tpss.length ? { avgTps: tpss.reduce((s, x) => s + x, 0) / tpss.length } : {}),
      cacheHitRate: cacheHitRate(inputTokens, cacheReadTokens),
      inputTokens,
      outputTokens,
      cacheReadTokens,
      verdict,
      anomalyCount,
      observedModels: [...acc.observedModels],
    };
  });

  // 请求证据与未被请求覆盖的历史回合（仅回复消息回退）一起参与总览：
  // 已被请求覆盖的回合只计请求，避免同一回合双计；没有请求记录的历史回合不能因新请求的出现而被忽略。
  const requestPool = requestAudits.map((r) => r.verdict);
  const uncoveredTurnAudits = Object.values(turnAuditsByTurnId).filter(
    (tItem) => tItem.requestCount === 0,
  );
  const historyPool: ModelAuditVerdict[] = Object.values(turnAuditsByTurnId)
    .filter(
      (tItem) =>
        tItem.requestCount > 0 && tItem.historyVerdict && tItem.historyVerdict !== 'unverified',
    )
    .map((tItem) => tItem.historyVerdict!);
  const auditedPool: ModelAuditVerdict[] = [
    ...requestPool,
    ...historyPool,
    ...uncoveredTurnAudits.map((tItem) => tItem.verdict),
  ];
  const modelNameMismatchRequests = requestAudits.filter((r) =>
    r.evidences.some((e) => e.status === 'fail' && e.category === 'model'),
  ).length;

  const verifiedCount = auditedPool.filter((v) => v === 'verified').length;
  const suspectCount = auditedPool.filter((v) => v === 'suspect').length;
  const mismatchCount = auditedPool.filter((v) => v === 'mismatch').length;
  const unverifiedCount = auditedPool.filter((v) => v === 'unverified').length;

  return {
    summary: {
      distinctModels: byModel.map((m) => ({
        key: m.modelKey,
        name: m.modelName,
        vendor: m.vendor,
        verdict: m.verdict,
      })),
      switchCount: switches.length,
      totalAuditedRequests: requestAudits.length,
      totalAuditedTurns:
        Object.values(turnAuditsByTurnId).filter((tItem) => tItem.requestCount > 0).length +
        uncoveredTurnAudits.length,
      modelNameMismatchRequests,
      historicalModelDiffTurns: uncoveredTurnAudits.filter(
        (tItem) => tItem.verdict === 'mismatch' || tItem.verdict === 'suspect',
      ).length,
      verifiedCount,
      suspectCount,
      mismatchCount,
      unverifiedCount,
      overallVerdict: worstVerdict(auditedPool),
    },
    switches,
    segments,
    byModel,
    requestAudits,
    requestAuditsByReqId,
    turnAuditsByTurnId,
  };
}
