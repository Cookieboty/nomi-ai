import {
  BUILTIN_CLI_ORDER,
  byCli,
  cliFullName,
  cliName,
  isBuiltinCliId,
} from '@nomi-ai/cli-catalog';
/**
 * 端点徽标：短标签 + 与灵动岛一致的色调（claude 橙、codex 蓝、dsh 蓝紫、grok 黑、nomi 珊瑚）。
 */
import { brand } from '@nomi-ai/types';

import type { ConversationBackend } from '../types/chat';

/** 图标与名称用的端点：对话后端，加上「other」（舰队等处认出的非内置 agent，统称 CLI、画通用终端图标） */
export type EndpointKey = ConversationBackend | 'other';

/** 端点名称：统一为 Nomi / Claude Code / Codex / dsh / Grok / Gemini（专有名词不翻译） */
export const ENDPOINT_NAME: Record<EndpointKey, string> = {
  nomi: brand.appName,
  ...byCli(cliName),
  other: 'CLI',
};

export const ENDPOINT_FULL: Record<ConversationBackend, () => string> = {
  nomi: () => brand.appName,
  ...byCli((id) => () => cliFullName(id)),
};

/** CSS 变量友好的 data-ep 值，样式见 Sidebar */
export const ENDPOINT_CSS: Record<ConversationBackend, string> = {
  nomi: 'nomi',
  ...byCli((id) => id),
};

export const CLI_BACKENDS: readonly ConversationBackend[] = BUILTIN_CLI_ORDER;

export function isCliBackend(b: ConversationBackend): boolean {
  return b !== 'nomi';
}

/** 将托管运行时标识（如 'api' / 'claude' / 自定义 id）映射为展示用的端点键。 */
export function runtimeEndpointKey(runtimeBackend: string | undefined): EndpointKey {
  const id = runtimeBackend?.trim();
  if (!id || id === 'api' || id === 'nomi') return 'nomi';
  return isBuiltinCliId(id) ? id : 'other';
}

/** 解析会话在列表中实际使用的执行底座图标键：CLI 会话取自身 backend，Nomi 会话取当前托管底座。 */
export function sessionEndpointKey(meta: {
  backend: ConversationBackend;
  runtimeBackend?: string;
}): EndpointKey {
  return meta.backend !== 'nomi' ? meta.backend : runtimeEndpointKey(meta.runtimeBackend);
}

/** 解析会话底座的展示名称（用于辅助无障碍标签）。 */
export function sessionEndpointLabel(meta: {
  backend: ConversationBackend;
  runtimeBackend?: string;
}): string {
  const key = sessionEndpointKey(meta);
  if (key === 'other') {
    const raw = meta.runtimeBackend?.trim();
    if (raw) return raw;
  }
  return ENDPOINT_NAME[key];
}
