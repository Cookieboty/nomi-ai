import type { GatewayState } from './gatewayClient';
import { gatewayStateSnapshot, nomiMainRef, splitRef } from './nomiModel';

/** 一个模型在输入栏里可调的思考深度。default 是最高档降一档。 */
export interface ThinkingProfile {
  control: string;
  levels: string[];
  default: string;
}

/**
 * 不提供给用户选的档位：off / none 是「不思考」，产品上不要这一档。
 * 网关仍会按模型能力给出它，这里直接滤掉。
 */
const HIDDEN_LEVELS = new Set(['off', 'none']);

const LEVEL_RANK: Record<string, number> = {
  off: 0,
  none: 0,
  on: 1,
  minimal: 2,
  low: 3,
  medium: 4,
  high: 5,
  xhigh: 6,
  max: 7,
  ultra: 8,
};

/** 模型支持思考深度时，初始化默认比最高档降一档（开关型 ['off','on'] 仅剩 'on' 时返回 'on'）。 */
export function defaultThinkingLevel(levels: readonly string[]): string | undefined {
  const active = levels.filter((x) => !HIDDEN_LEVELS.has(x.toLowerCase()));
  if (active.length === 0) return undefined;
  if (active.length === 1) return active[0];
  return active[active.length - 2];
}

/**
 * 将已选档位按目标模型支持的档位列表就近钳制：
 * - 支持原档位时原样保留；
 * - 超出最高档时钳制到目标支持的最高档（如 xhigh -> high）；
 * - 低于最低档时钳制到目标支持的最低有效档。
 */
export function clampThinkingLevel(
  stored: string | null | undefined,
  levels: readonly string[],
): string | undefined {
  if (!stored || levels.length === 0) return undefined;
  const want = stored.trim().toLowerCase();
  if (!want) return undefined;
  const exact = levels.find((x) => x.toLowerCase() === want);
  if (exact) return exact;

  const wantRank = LEVEL_RANK[want];
  if (wantRank === undefined) return undefined;
  const active = levels.filter((x) => !HIDDEN_LEVELS.has(x.toLowerCase()));
  if (active.length === 0) return undefined;

  let bestUnder: { level: string; rank: number } | null = null;
  let lowest: { level: string; rank: number } | null = null;
  for (const level of active) {
    const rank = LEVEL_RANK[level.toLowerCase()];
    if (rank === undefined) continue;
    if (!lowest || rank < lowest.rank) {
      lowest = { level, rank };
    }
    if (rank <= wantRank && (!bestUnder || rank > bestUnder.rank)) {
      bestUnder = { level, rank };
    }
  }
  return bestUnder?.level ?? lowest?.level ?? active[0];
}

/** 网关状态里这个模型的思考深度；不支持或少于两档时没有选择器。 */
export function thinkingProfileOf(
  state: GatewayState | null,
  ref: string | null,
): ThinkingProfile | null {
  const parts = ref ? splitRef(ref) : null;
  if (!state || !parts) return null;
  const model = state.providers
    .find((p) => p.id === parts.provider)
    ?.models.find((m) => m.id === parts.model);
  const th = model?.effective?.thinking;
  if (!th || !Array.isArray(th.levels)) return null;
  const levels = th.levels
    .filter((x): x is string => typeof x === 'string' && x.length > 0)
    .filter((x) => !HIDDEN_LEVELS.has(x.toLowerCase()));
  if (levels.length < 2) return null;
  const def = defaultThinkingLevel(levels);
  if (!def) return null;
  return { control: th.control, levels, default: def };
}

/**
 * 会话里存的档位经就近钳制后落在目标模型的列表里就用它，否则用默认档（最高档降一档）。
 * 模型不支持思考深度时返回 undefined（请求不带参数）。
 */
export function resolveThinkingLevel(
  stored: string | undefined,
  profile: ThinkingProfile | null,
): string | undefined {
  if (!profile) return undefined;
  return clampThinkingLevel(stored, profile.levels) ?? profile.default;
}

const GPT_NATIVE_RE = /^(?:gpt(?:[-.]|$)|chatgpt(?:[-.]|$)|o[134](?:[-.]|$)|codex(?:[-.]|$))/;

/**
 * 判断第三方模型是否天然属于当前 CLI 家族（支持通过 model.like 识别中转改名模型）。
 * 同协议原生组合在未显式选档时与官方模式一致，保持透传。
 */
export function isNativeThirdPartyModel(
  backend: string,
  state: GatewayState | null,
  ref: string | null,
): boolean {
  if (!backend || !ref) return false;
  const parts = splitRef(ref);
  if (!parts) return false;
  const model = state?.providers
    .find((p) => p.id === parts.provider)
    ?.models.find((m) => m.id === parts.model);
  const lookup = model?.like?.trim() || model?.id || parts.model;
  const bare = lookup.slice(lookup.lastIndexOf('/') + 1).toLowerCase();
  let native = '';
  if (bare.startsWith('claude')) native = 'claude';
  else if (GPT_NATIVE_RE.test(bare)) native = 'codex';
  else if (bare.startsWith('gemini')) native = 'gemini';
  else if (bare.startsWith('grok')) native = 'grok';
  else if (bare.startsWith('kimi') || bare.startsWith('moonshot')) native = 'kimi';
  else if (bare.startsWith('minimax') || bare.startsWith('abab')) native = 'minimax';
  return native === backend;
}

/** 当前 Nomi 对话模型上，这一轮应该发出的档位。 */
export function currentNomiThinking(stored?: string): string | undefined {
  const state = gatewayStateSnapshot();
  return resolveThinkingLevel(stored, thinkingProfileOf(state, nomiMainRef(state)));
}
