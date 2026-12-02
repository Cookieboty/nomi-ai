import { hasBrandIcon } from './BrandIcon';

/**
 * 模型 id → 厂商（OpenAI、Anthropic …），给模型选择器按厂商快速筛选用。
 * 规则与内核的 usage/quality/modelNames.ts 一致；只看名字，认不出返回 undefined。
 */

/** 厂商：稳定 id + 显示名 + 品牌图标 id（brand/icons.ts） */
export interface ModelVendor {
  id: string;
  name: string;
  brand?: string;
}

const VENDORS: Array<[RegExp, ModelVendor]> = [
  [
    /^(gpt|chatgpt|o\d|codex|davinci|text-embedding)/,
    { id: 'openai', name: 'OpenAI', brand: 'openai' },
  ],
  [/^claude/, { id: 'anthropic', name: 'Anthropic', brand: 'claude' }],
  [/^(gemini|gemma)/, { id: 'google', name: 'Google', brand: 'gemini' }],
  [/^deepseek/, { id: 'deepseek', name: 'DeepSeek', brand: 'deepseek' }],
  [/^(glm|chatglm|codegeex)/, { id: 'zai', name: 'Z.ai', brand: 'zhipu' }],
  [/^grok/, { id: 'xai', name: 'xAI', brand: 'xai' }],
  [/^(kimi|moonshot)/, { id: 'moonshot', name: 'Moonshot', brand: 'kimi' }],
  [/^(qwen|qwq|qvq)/, { id: 'qwen', name: 'Qwen', brand: 'qwen' }],
  [/^(minimax|abab)/, { id: 'minimax', name: 'MiniMax', brand: 'minimax' }],
  [/^doubao/, { id: 'bytedance', name: 'ByteDance', brand: 'doubao' }],
  [/^(llama|meta-llama)/, { id: 'meta', name: 'Meta' }],
  [/^(mistral|mixtral|codestral|magistral|devstral)/, { id: 'mistral', name: 'Mistral' }],
  [/^ernie/, { id: 'baidu', name: 'Baidu' }],
  [/^hunyuan/, { id: 'tencent', name: 'Tencent' }],
];

/** 聚合供应商常用的厂商前缀（`z-ai/glm-5`、`anthropic/claude-…`）→ 匹配用的名字 */
const PREFIX_ALIAS: Record<string, string> = {
  openai: 'gpt',
  anthropic: 'claude',
  google: 'gemini',
  'z-ai': 'glm',
  zhipu: 'glm',
  zhipuai: 'glm',
  'x-ai': 'grok',
  xai: 'grok',
  moonshotai: 'kimi',
  alibaba: 'qwen',
  bytedance: 'doubao',
  'meta-llama': 'llama',
  mistralai: 'mistral',
};

const ORCHESTRATOR_RE = /(?:^|[-_/\s(])orchestrator(?:$|[-_/\s)])|^auto$/i;

const match = (s: string) => VENDORS.find(([re]) => re.test(s))?.[1];

/** 先认模型名本身（最后一段），再认 `厂商/` 前缀；调度器不归入具体模型厂商 */
export function modelVendorOf(modelId: string): ModelVendor | undefined {
  if (ORCHESTRATOR_RE.test(modelId.trim())) return undefined;
  const parts = modelId.toLowerCase().split('/');
  const name = parts[parts.length - 1];
  const found = match(name);
  if (found || parts.length < 2) return found;
  const prefix = parts[parts.length - 2];
  return match(PREFIX_ALIAS[prefix] ?? prefix);
}

/**
 * 胶囊里还要不要加画模型图标（同品牌不重复展示双图标）：模型认出的品牌与底座「自家模型的品牌」相同时只留底座的图标。
 * 底座的自家品牌不是这里的表单：它来自 cli-catalog 清单的 `branding.modelBrand`（调用方传入），本函数只做品牌 id 比较。
 * 认不出模型厂商（显示通用图标）、别家的模型、底座没有自家品牌时返回 false（照样画）。
 */
export function modelBrandIsNative(
  modelBrand: string | undefined,
  backendBrand: string | undefined,
): boolean {
  return !!modelBrand && !!backendBrand && modelBrand === backendBrand;
}

/** 厂商在筛选栏里的顺序（认不出的排最后） */
export function modelVendorRank(id: string): number {
  const i = VENDORS.findIndex(([, v]) => v.id === id);
  return i < 0 ? VENDORS.length : i;
}

/**
 * 模型按钮 / 模型行上的图标：先认模型厂商（kimi-k3 → Kimi），认不出或属于调度器时再用供应商/底座品牌（预设 id），都没有返回 undefined
 * （调用方显示通用图标）
 */
export function modelBrandOf(
  modelId: string,
  providerBrand?: string,
  modelLabel?: string,
): string | undefined {
  if (
    ORCHESTRATOR_RE.test(modelId.trim()) ||
    (modelLabel && ORCHESTRATOR_RE.test(modelLabel.trim()))
  ) {
    return hasBrandIcon(providerBrand) ? providerBrand : undefined;
  }
  const b =
    modelVendorOf(modelId)?.brand ?? (modelLabel ? modelVendorOf(modelLabel)?.brand : undefined);
  if (hasBrandIcon(b)) return b;
  return hasBrandIcon(providerBrand) ? providerBrand : undefined;
}
