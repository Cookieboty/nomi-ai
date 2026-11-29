/**
 * 单条请求模型指纹核验与吞吐率计算（纯函数，无 React）：
 * 核验 model 名、system_fingerprint 冲突、特征响应头、响应 ID 格式、推理签名与质量信号。
 */
import { t } from '@nomi-ai/ui';

import type { QualityRequestItem } from '../../services/qualityClient';
import { cacheHitRate } from '../../utils/cacheHit';

import { classifyModelNameMatch, inferModelVendor, stripProviderPrefix } from './modelIdentity';
import type { AuditEvidence, ModelAuditVerdict, RequestModelAudit } from './types';

const SYS_FP_TOKENS: Array<[RegExp, string]> = [
  [/deepseek/i, 'DeepSeek'],
  [/qwen/i, 'Qwen'],
  [/claude|anthropic/i, 'Anthropic'],
  [/gemini/i, 'Google'],
  [/chatglm|zhipu|glm/i, 'Z.ai'],
  [/minimax/i, 'MiniMax'],
  [/moonshot|kimi/i, 'Moonshot'],
  [/\b(vllm|sglang|ollama|one-api|new-api)\b/i, 'self-hosted/proxy'],
];

const CLOSED_VENDORS = new Set(['OpenAI', 'Anthropic', 'Google', 'xAI']);

const HEADER_VENDOR_RULES: Array<[string, string]> = [
  ['x-ds-trace-id', 'DeepSeek'],
  ['x-deepseek-version', 'DeepSeek'],
  ['openai-version', 'OpenAI'],
  ['openai-processing-ms', 'OpenAI'],
  ['x-openai-proxy-wasm', 'OpenAI'],
  ['anthropic-version', 'Anthropic'],
  ['x-goog-api-version', 'Google'],
];

const HEADER_MODEL_KEYS = ['x-openrouter-model', 'x-upstream-model', 'x-model', 'openai-model'];

export function requestOutputTps(req: QualityRequestItem): number | undefined {
  const out = req.tokens.output ?? 0;
  if (out <= 0) return undefined;
  const startMs = req.timing.firstContentMs ?? 0;
  const endMs = req.timing.lastContentMs ?? req.timing.endMs;
  const genMs = endMs - startMs;
  if (!Number.isFinite(genMs) || genMs < 100) return undefined;
  return out / (genMs / 1000);
}

/** 对单条网关/CLI 请求做全维度模型指纹验真与质量分析 */
export function auditQualityRequest(
  req: QualityRequestItem,
  fallbackRequestedModel?: string,
  turnId?: string,
): RequestModelAudit {
  const fp = req.fingerprint;
  const requestedRaw = (req.upstreamModel || req.model || fallbackRequestedModel || '').trim();
  const requestedClean = stripProviderPrefix(requestedRaw) || requestedRaw;
  const observedRaw = (fp?.responseModel || req.responseModel || '').trim();
  const observedClean = observedRaw ? stripProviderPrefix(observedRaw) || observedRaw : '';
  const expectedVendor = inferModelVendor(requestedClean);
  const observedVendor = observedClean ? inferModelVendor(observedClean) : null;

  const evidences: AuditEvidence[] = [];
  let hasFingerprintFail = false;
  let hasFingerprintPass = false;
  let hasSuspectSignal = false;

  // 1. 模型返回名核验（区分精确 / 供应商别名 / 同系列 / 未知，同系列不等于版本一致）
  if (observedRaw && requestedRaw) {
    const nameMatch = classifyModelNameMatch(requestedRaw, observedRaw);
    const mismatchEvidence: AuditEvidence | null =
      expectedVendor && observedVendor && expectedVendor !== observedVendor
        ? {
            id: 'model-cross-vendor',
            status: 'fail',
            category: 'model',
            message: t(
              'ui.devtools.evidence-model-cross-vendor',
              requestedClean,
              expectedVendor,
              observedClean || observedRaw,
              observedVendor,
            ),
          }
        : nameMatch === 'family'
          ? {
              id: 'model-family',
              status: 'fail',
              category: 'model',
              message: t('ui.devtools.evidence-model-family-mismatch', requestedClean, observedRaw),
            }
          : {
              id: 'model-mismatch',
              status: 'fail',
              category: 'model',
              message: t('ui.devtools.evidence-model-mismatch', requestedClean, observedRaw),
            };
    if (nameMatch === 'exact' || nameMatch === 'alias') {
      hasFingerprintPass = true;
      evidences.push({
        id: 'model-match',
        status: 'pass',
        category: 'model',
        message: t('ui.devtools.evidence-model-match', observedRaw),
      });
      if (nameMatch === 'alias') {
        evidences.push({
          id: 'model-alias',
          status: 'info',
          category: 'model',
          message: t('ui.devtools.evidence-model-alias', requestedClean, observedRaw),
        });
      }
    } else if (mismatchEvidence) {
      hasFingerprintFail = true;
      evidences.push(mismatchEvidence);
    }
  } else {
    evidences.push({
      id: 'model-absent',
      status: 'info',
      category: 'model',
      message: t('ui.devtools.evidence-model-absent'),
    });
  }

  // 2. system_fingerprint 异厂或自托管关键字冲突检查
  if (fp?.systemFingerprint) {
    let fpConflictVendor: string | null = null;
    for (const [re, label] of SYS_FP_TOKENS) {
      if (!re.test(fp.systemFingerprint)) continue;
      if (label === 'self-hosted/proxy') {
        if (expectedVendor && CLOSED_VENDORS.has(expectedVendor)) {
          fpConflictVendor = label;
          break;
        }
      } else if (expectedVendor && label !== expectedVendor) {
        fpConflictVendor = label;
        break;
      }
    }
    if (fpConflictVendor && expectedVendor) {
      hasFingerprintFail = true;
      evidences.push({
        id: 'sysfp-conflict',
        status: 'fail',
        category: 'fingerprint',
        message: t(
          'ui.devtools.evidence-sysfp-conflict',
          fp.systemFingerprint,
          fpConflictVendor,
          expectedVendor,
        ),
      });
    } else {
      evidences.push({
        id: 'sysfp-present',
        status: 'info',
        category: 'fingerprint',
        message: t('ui.devtools.evidence-sysfp-present', fp.systemFingerprint),
      });
    }
  }

  // 3. 白名单响应头归属与模型声明检查
  const hdrs = fp?.headers;
  if (hdrs) {
    for (const hk of HEADER_MODEL_KEYS) {
      const hv = hdrs[hk];
      if (!hv || !requestedRaw) continue;
      const hdrMatch = classifyModelNameMatch(requestedRaw, hv);
      if (hdrMatch !== 'exact' && hdrMatch !== 'alias') {
        hasFingerprintFail = true;
        evidences.push({
          id: `hdr-model-${hk}`,
          status: 'fail',
          category: 'header',
          message: t('ui.devtools.evidence-header-model-mismatch', hk, hv, requestedClean),
        });
      }
    }

    for (const [hk, vendor] of HEADER_VENDOR_RULES) {
      if (!hdrs[hk]) continue;
      if (expectedVendor && vendor !== expectedVendor) {
        hasFingerprintFail = true;
        evidences.push({
          id: `hdr-vendor-${hk}`,
          status: 'fail',
          category: 'header',
          message: t('ui.devtools.evidence-header-conflict', hk, vendor, expectedVendor),
        });
      } else if (expectedVendor && vendor === expectedVendor) {
        hasFingerprintPass = true;
        evidences.push({
          id: `hdr-match-${hk}`,
          status: 'pass',
          category: 'header',
          message: t('ui.devtools.evidence-header-match', hk, vendor),
        });
      }
    }
  }

  // 4. 响应 ID 协议格式检查（仅在可识别上游协议与期望厂商时）
  if (fp?.responseId && expectedVendor) {
    const rid = fp.responseId;
    const wire = req.wire;
    if (req.mode !== 'convert') {
      const idRule: [string, string, string] | null =
        expectedVendor === 'OpenAI' && wire === 'chat'
          ? ['chatcmpl-', 'OpenAI Chat', 'OpenAI Chat (chatcmpl-)']
          : expectedVendor === 'OpenAI' && wire === 'responses'
            ? ['resp_', 'OpenAI Responses', 'OpenAI Responses (resp_)']
            : expectedVendor === 'Anthropic' && wire === 'messages'
              ? ['msg_', 'Anthropic', 'Anthropic (msg_)']
              : null;
      if (idRule) {
        const [prefix, label, expectedLabel] = idRule;
        if (rid.startsWith(prefix)) {
          hasFingerprintPass = true;
          evidences.push({
            id: 'rid-match',
            status: 'pass',
            category: 'responseId',
            message: t('ui.devtools.evidence-id-match', label, rid),
          });
        } else {
          hasSuspectSignal = true;
          evidences.push({
            id: 'rid-suspect',
            status: 'warn',
            category: 'responseId',
            message: t('ui.devtools.evidence-id-suspect', rid, expectedLabel),
          });
        }
      }
    }
  }

  // 5. 推理签名检查
  if (fp?.hasThinkSig || fp?.hasSealedReasoning) {
    hasFingerprintPass = true;
    const kinds = [fp.hasThinkSig ? 'signature' : '', fp.hasSealedReasoning ? 'sealed' : '']
      .filter(Boolean)
      .join('+');
    evidences.push({
      id: 'sig-present',
      status: 'pass',
      category: 'signature',
      message: t('ui.devtools.evidence-sig-present', kinds),
    });
  } else if (
    req.mode === 'passthrough' &&
    req.wire === 'messages' &&
    expectedVendor === 'Anthropic' &&
    fp?.hasReasoningText
  ) {
    hasSuspectSignal = true;
    evidences.push({
      id: 'sig-missing',
      status: 'warn',
      category: 'signature',
      message: t('ui.devtools.evidence-sig-missing'),
    });
  }

  // 6. 协议转换与运行质量异常信号（异常运行状态记入 suspect，与模型替换区分开）
  if (req.mode === 'convert' && req.ingress && req.wire) {
    evidences.push({
      id: 'mode-convert',
      status: 'info',
      category: 'quality',
      message: t('ui.devtools.evidence-converted-note', req.ingress, req.wire),
    });
  }
  if (req.burst) {
    hasSuspectSignal = true;
    evidences.push({
      id: 'burst',
      status: 'warn',
      category: 'quality',
      message: t('ui.devtools.evidence-burst'),
    });
  }
  if ((req.attempts?.length ?? 0) > 1) {
    hasSuspectSignal = true;
    evidences.push({
      id: 'fallback',
      status: 'warn',
      category: 'quality',
      message: t('ui.devtools.evidence-fallback', String(req.attempts!.length)),
    });
  }
  if (req.routeQuality === 'degraded' || (req.losses?.length ?? 0) > 0) {
    hasSuspectSignal = true;
    evidences.push({
      id: 'degraded',
      status: 'warn',
      category: 'quality',
      message: t('ui.devtools.evidence-degraded', req.losses?.join(', ') || 'degraded'),
    });
  }
  if (req.outcome !== 'ok' && req.outcome !== 'client-cancel') {
    hasSuspectSignal = true;
    evidences.push({
      id: 'outcome-fail',
      status: 'fail',
      category: 'quality',
      message: t('ui.devtools.evidence-outcome-fail', req.outcome),
    });
  }

  let verdict: ModelAuditVerdict = 'unverified';
  if (hasFingerprintFail) verdict = 'mismatch';
  else if (hasSuspectSignal) verdict = 'suspect';
  else if (hasFingerprintPass) verdict = 'verified';

  const inputTokens = req.tokens.input ?? 0;
  const cacheReadTokens = req.tokens.cacheRead ?? 0;

  return {
    reqId: req.id,
    ...(req.traceId ? { traceId: req.traceId } : {}),
    turnId,
    ts: req.ts,
    layer: req.layer,
    requestedModel: requestedClean || requestedRaw || req.display || t('ui.devtools.model-request'),
    upstreamModel: req.upstreamModel,
    observedModel: observedRaw || undefined,
    expectedVendor,
    observedVendor,
    providerName: req.providerName ?? req.provider,
    wire: req.wire,
    ingress: req.ingress,
    mode: req.mode,
    verdict,
    evidences,
    ttftMs: req.timing.firstContentMs,
    endMs: req.timing.endMs,
    tps: requestOutputTps(req),
    cacheHitRate: cacheHitRate(inputTokens, cacheReadTokens),
    outcome: req.outcome,
    inputTokens,
    outputTokens: req.tokens.output ?? 0,
    cacheReadTokens,
    fingerprint: fp,
  };
}
