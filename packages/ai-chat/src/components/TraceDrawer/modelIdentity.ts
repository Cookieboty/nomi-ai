/**
 * 模型名称归一化与厂商身份识别（纯函数，无外部依赖）：
 * - 去除厂商/Vertex/Gemini 路径前缀并归一化版本形态（与 Go gateway/modelid Canonical 同口径）；
 * - 区分 exact / alias / family / unknown 名称匹配关系；
 * - 按模型名模式识别期望厂商。
 */

const SLUG_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const GEMINI_PATH_RE = /^(?:projects\/[^/]+\/locations\/[^/]+\/)?(?:publishers\/[^/]+\/)?models\//;
const LATEST_RE = /(?:-latest|:latest|@latest)$/;
const DATE8_RE = /-\d{8}$/;
const DATE_ISO_RE = /-\d{4}-\d{2}-\d{2}$/;
const AT_DATE_RE = /[@:]\d{8}$/;
const DOT_VER_RE = /(\d)\.(\d)/g;

const DATE_SUFFIX_RE =
  /-(?:(\d{4})-(\d{2})-(\d{2})|(\d{4})(\d{2})(\d{2}))$|[@:](?:(\d{4})(\d{2})(\d{2}))$/;
const LATEST_SUFFIX_RE = /(?:-latest|:latest|@latest)$/;

/** 模型大小 / 档位变体，不属于同系列的版本差异 */
const MODEL_SIZE_SET = new Set([
  'mini',
  'nano',
  'pro',
  'turbo',
  'flash',
  'plus',
  'high',
  'medium',
  'low',
  'air',
  'lite',
  'max',
  'ultra',
]);
const VERSION_SEGMENT_RE = /^\d+$/;

const VENDOR_PATTERNS: Array<[RegExp, string]> = [
  [/^(gpt|chatgpt|o\d|codex|davinci|text-embedding)/, 'OpenAI'],
  [/^claude/, 'Anthropic'],
  [/^(gemini|gemma)/, 'Google'],
  [/^(deepseek|ds-)/, 'DeepSeek'],
  [/^(glm|chatglm|codegeex)/, 'Z.ai'],
  [/^grok/, 'xAI'],
  [/^(kimi|moonshot)/, 'Moonshot'],
  [/^(qwen|qwq|qvq)/, 'Qwen'],
  [/^(minimax|abab)/, 'MiniMax'],
  [/^doubao/, 'ByteDance'],
  [/^(llama|meta-llama)/, 'Meta'],
  [/^(mistral|mixtral|codestral|magistral|devstral)/, 'Mistral'],
  [/^ernie/, 'Baidu'],
  [/^hunyuan/, 'Tencent'],
];

export type ModelNameMatch = 'exact' | 'alias' | 'family' | 'unknown';

/** 去除最前面一段 `provider/` 前缀用于页面清晰展示 */
export function stripProviderPrefix(model: string): string {
  const s = model.trim();
  if (!s) return '';
  const cleaned = s.replace(GEMINI_PATH_RE, '');
  const parts = cleaned.split('/');
  if (parts.length === 2 && parts[0] && parts[1] && SLUG_RE.test(parts[0].toLowerCase())) {
    return parts[1];
  }
  return cleaned;
}

function lowerBareModelName(model: string): string {
  let s = model.trim().toLowerCase().replace(/_/g, '-').replace(GEMINI_PATH_RE, '');
  if (s.includes('/')) {
    const idx = s.indexOf('/');
    const lastIdx = s.lastIndexOf('/');
    if (idx > 0 && idx === lastIdx) {
      const left = s.slice(0, idx);
      const right = s.slice(idx + 1);
      if (left && right && SLUG_RE.test(left)) {
        s = right;
      }
    }
  }
  return s;
}

/** 与 Go gateway/modelid Canonical 同口径 模型名归一化 */
export function canonicalModelName(model: string): string {
  let s = lowerBareModelName(model);
  if (!s) return '';
  s = s.replace(DOT_VER_RE, '$1-$2');
  for (;;) {
    let next = s;
    for (const re of [LATEST_RE, DATE_ISO_RE, DATE8_RE, AT_DATE_RE]) {
      const m = re.exec(next);
      if (m && m.index > 0) {
        next = next.slice(0, m.index);
        break;
      }
    }
    if (next === s || !next) break;
    s = next;
  }
  return s;
}

/** 保留显式版本标识（日期 / latest）的模型 ID，只去前缀、下划线与点版本号形态 */
export function explicitModelId(model: string): string {
  return lowerBareModelName(model).replace(DOT_VER_RE, '$1-$2');
}

function snapshotDate(id: string): string | undefined {
  const m = DATE_SUFFIX_RE.exec(id);
  if (!m) return undefined;
  if (m[1]) return `${m[1]}${m[2]}${m[3]}`;
  if (m[4]) return `${m[4]}${m[5]}${m[6]}`;
  return m[7] ? `${m[7]}${m[8]}${m[9]}` : undefined;
}

/** 去掉日期快照与 latest 后缀后的系列 ID（如 gpt-4o / claude-sonnet-4-5） */
function seriesIdOf(id: string): string {
  const s = id.replace(LATEST_SUFFIX_RE, '').replace(DATE_SUFFIX_RE, '').trim();
  return s || id;
}

/** 相邻的大版本编号（claude-3-7 → claude-3、claude-4 → claude-3、gemini-2-5 → gemini-2） */
function adjacentMajorSeries(series: string): string[] {
  const m = /^(.*?)(\d+)$/.exec(series);
  if (!m || !m[1]) return [];
  const major = Number(m[2]);
  return major > 1 ? [`${m[1]}${major - 1}`] : [];
}

function sameFamily(a: string, b: string): boolean {
  const [lo, hi] = a.length <= b.length ? [a, b] : [b, a];
  if (!lo.includes('-') || !hi.startsWith(`${lo}-`)) return false;
  // 基础名必须落在版本段或已知变体前（o3-mini、claude-sonnet-4-5-...），
  // 避免把 gemini-2-5-pro 与 gemini-2-5-flash 这类不同型号判成同系列。
  return /^-(?:\d+|mini|nano|pro|turbo|flash|plus|high|medium)(?:-|:|$)/.test(hi.slice(lo.length));
}

/**
 * 同一版本线判定：head 相同、版本段按位相同、大小档位相同、其余修饰词相同。
 * 因为 head 已相同，版本段只可能来自多级版本（gemini-2-5-pro 与 gemini-2-5-flash、claude-3-5 与 claude-3-7），
 * 这里再按版本相同时的大小档位细分，避免把 pro 与 flash 这类不同型号当成同系列。
 */
function sameVersionLine(a: string, b: string): boolean {
  const sa = a.split('-').filter(Boolean);
  const sb = b.split('-').filter(Boolean);
  if (!sa[0] || sa[0] !== sb[0]) return false;
  const pick = (segs: string[], keep: (seg: string) => boolean) => segs.filter(keep).join('.');
  const versionA = pick(sa, (seg) => VERSION_SEGMENT_RE.test(seg));
  const versionB = pick(sb, (seg) => VERSION_SEGMENT_RE.test(seg));
  const sizeA = pick(sa, (seg) => MODEL_SIZE_SET.has(seg));
  const sizeB = pick(sb, (seg) => MODEL_SIZE_SET.has(seg));
  const other = (seg: string) => !VERSION_SEGMENT_RE.test(seg) && !MODEL_SIZE_SET.has(seg);
  const restA = sa.filter(other).sort();
  const restB = sb.filter(other).sort();
  return versionA === versionB && sizeA === sizeB && restA.join('.') === restB.join('.');
}

/**
 * 区分请求模型与返回模型的关系，只认有依据的供应商别名：
 * - exact：去掉前缀 / 大小写 / 下划线差异后完全相同；
 * - alias：未写日期的系列名 vs 该系列自己的日期快照或 latest（绝不跨版本）；
 * - family：同系列的其他版本（含 claude-3-7 vs claude-3-5 这类相邻代）；
 * - unknown：其余一切。
 * 两个不同的显式日期版、两个不同的显式版本号都属于 family，不是版本一致。
 */
export function classifyModelNameMatch(requested: string, observed: string): ModelNameMatch {
  const reqId = explicitModelId(requested);
  const obsId = explicitModelId(observed);
  if (!reqId || !obsId) return 'unknown';
  if (reqId === obsId) return 'exact';
  const reqSeries = seriesIdOf(reqId);
  const obsSeries = seriesIdOf(obsId);
  // 两边的显式快照 / 版本号都互不相同：是同系列的其他快照，不是别名
  const bothSnapshot = snapshotDate(reqId) !== undefined && snapshotDate(obsId) !== undefined;
  const bothLatest = LATEST_SUFFIX_RE.test(reqId) && LATEST_SUFFIX_RE.test(obsId);
  if (reqSeries === obsSeries) return bothSnapshot || bothLatest ? 'family' : 'alias';
  const reqIsSeries = reqSeries === reqId;
  const obsIsSeries = obsSeries === obsId;
  if ((reqIsSeries && obsSeries === reqId) || (obsIsSeries && reqSeries === obsId)) return 'alias';
  if (
    reqSeries === obsSeries ||
    adjacentMajorSeries(reqSeries).includes(obsSeries) ||
    adjacentMajorSeries(obsSeries).includes(reqSeries) ||
    sameFamily(reqSeries, obsSeries) ||
    sameFamily(reqId, obsId) ||
    sameVersionLine(reqSeries, obsSeries)
  ) {
    return 'family';
  }
  return 'unknown';
}

export function inferModelVendor(model?: string): string | null {
  if (!model) return null;
  const bare = stripProviderPrefix(model).toLowerCase();
  if (!bare) return null;
  for (const [re, vendor] of VENDOR_PATTERNS) {
    if (re.test(bare)) return vendor;
  }
  return null;
}
