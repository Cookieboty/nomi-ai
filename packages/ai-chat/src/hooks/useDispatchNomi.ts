/**
 * 派出 Nomi：写下要做什么，在一个新的 Nomi 对话里转成后台任务，由 Nomi 自己调度
 * （按「路由」设置决定要不要、派哪个 CLI agent 去做）。看板空态与命令面板共用。
 * 派出的 agent 带委派标记，只在 Nomi 里看（对话旁的标签区、任务页、看板），不进独立 CLI 界面。
 */
import { brand } from '@nomi-ai/types';
import { t } from '@nomi-ai/ui';
import { useCallback } from 'react';

import { promptDialog } from '../components/ConfirmDialog';
import { useAiChatActions } from '../contexts/aiChatStore';
import { useHarnessTabsCore } from '../contexts/HarnessTabsContext';
import { MAIN_TAB_ID } from '../services/harnessClient';

export function useDispatchNomi(): (onBeforeStart?: () => void) => Promise<void> {
  const { actions } = useAiChatActions();
  const tabs = useHarnessTabsCore();
  return useCallback(
    async (onBeforeStart?: () => void) => {
      const goal = (
        await promptDialog({
          title: t('ui.cli-monitor.fleet-dispatch-nomi-title', brand.appName),
          label: t('ui.cli-monitor.fleet-dispatch-nomi-label'),
          confirmLabel: t('ui.cli-monitor.fleet-dispatch-nomi-confirm'),
        })
      )?.trim();
      if (!goal) return;
      onBeforeStart?.();
      const projectId = tabs.activeTabId !== MAIN_TAB_ID ? tabs.activeTab?.projectId : undefined;
      // 正停在某个 CLI 标签上（CLI 模式）：先回到 Nomi 主对话，新对话才会显示出来；并继承该标签所属项目
      if (tabs.available && tabs.activeTabId !== MAIN_TAB_ID)
        await tabs.activate(MAIN_TAB_ID).catch(() => undefined);
      await actions.newConversation(projectId ? { projectId } : undefined);
      await actions.sendAsBackgroundTask(goal);
    },
    [actions, tabs],
  );
}
