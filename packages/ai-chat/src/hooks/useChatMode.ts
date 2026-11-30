/**
 * 界面形态（React 订阅）：
 * - hasAgents：本机装了内置 agent（services/cliPresence 检测）；
 * - uiMode：用户在右上角选的模式（agents = 默认，只有 Nomi；cli = CLI 的图形界面）；
 * - isDev：装了 agent 且在 CLI 模式（原来的工作台：左侧端点、独立 CLI 会话、本机历史……）；
 * - isNormal：其余情况（只有 Nomi）。
 */
import { useSyncExternalStore } from 'react';

import {
  getChatMode,
  getCliPresent,
  getUiMode,
  setUiMode,
  subscribeChatMode,
  type ChatMode,
  type UiMode,
} from '../services/chatPrefs';

export function useChatMode(): {
  mode: ChatMode;
  isDev: boolean;
  isNormal: boolean;
  hasAgents: boolean;
  uiMode: UiMode;
  setUiMode: (mode: UiMode) => void;
} {
  const mode = useSyncExternalStore(subscribeChatMode, getChatMode, () => 'normal' as ChatMode);
  const hasAgents = useSyncExternalStore(subscribeChatMode, getCliPresent, () => false);
  const uiMode = useSyncExternalStore(subscribeChatMode, getUiMode, () => 'agents' as UiMode);
  return { mode, isDev: mode === 'dev', isNormal: mode === 'normal', hasAgents, uiMode, setUiMode };
}
