import { t } from '@nomi-ai/ui';

import type { ReasoningEffort } from '../../services/harnessClient';

/** 思考深度档位的显示名（agent 的档位，以及 Nomi 对话里多出来的开关档） */
export function thinkingLevelLabel(id: string): string {
  if (id === 'off') return t('ui.chat-settings.thinking-off');
  if (id === 'on') return t('ui.chat-settings.thinking-on');
  return effortLabel(id as ReasoningEffort);
}

/** 思考深度档位的显示名 */
export function effortLabel(e: ReasoningEffort): string {
  switch (e) {
    case 'minimal':
      return t('ui.chat-settings.minimal');
    case 'low':
      return t('ui.chat-settings.low');
    case 'medium':
      return t('ui.chat-settings.medium');
    case 'high':
      return t('ui.chat-settings.high');
    case 'xhigh':
      return t('ui.chat-settings.extra-high');
    case 'max':
      return t('ui.chat-settings.max');
    case 'ultra':
      return t('ui.chat-settings.ultra');
  }
}

const AUTO_ORCHESTRATOR_MODEL_RE = /(?:^|[-_/])orchestrator(?:$|[-_/])|^auto$/i;

/** 判断模型是否属于系统自动调度器（如 Antigravity Orchestrator / auto），不可手动调节思考档位 */
export function isAutoOrchestratorModel(modelId?: string | null): boolean {
  const trimmed = modelId?.trim();
  return Boolean(trimmed && AUTO_ORCHESTRATOR_MODEL_RE.test(trimmed));
}
