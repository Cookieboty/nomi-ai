/**
 * 组装输入框模式（CLI 标签 vs Nomi 主对话）所需的稳定 props，守住 MessageInput 的 memo。
 */
import { t } from '@nomi-ai/ui';
import { useMemo } from 'react';

import type { HarnessTabsCore } from '../contexts/HarnessTabsContext';
import { useCliTabReadiness } from '../hooks/useCliTabReadiness';
import type { useComposerPending } from '../hooks/useComposerPending';
import { toHarnessImages } from '../services/chatImages';
import { smartTitleOnFirstSend } from '../services/cliSmartTitle';
import { openModelMenu } from '../services/modelMenu';
import type { ImageAttachment } from '../services/screenClient';
import { useCliImageSupport } from '../utils/cliImageSupport';
import { cliTabPlaceholder } from '../utils/cliTabPlaceholder';

export interface UseComposerModePropsOptions {
  isDev: boolean;
  tabs: HarnessTabsCore;
  chatEmpty: boolean;
  nomiEmpty: boolean;
  queueProps: ReturnType<typeof useComposerPending>['queueProps'];
  setToast: (msg: string) => void;
}

export function useComposerModeProps({
  isDev,
  tabs,
  chatEmpty,
  nomiEmpty,
  queueProps,
  setToast,
}: UseComposerModePropsOptions) {
  const cliActive = isDev && tabs.isCliTab ? tabs.activeTab : null;
  const cliTabId = cliActive?.id;
  const cliReadiness = useCliTabReadiness(cliActive);
  const cliEmpty = chatEmpty && !!cliActive;
  // 能不能附图看这个会话当前用的模型（dsh 例外：命令行没有图片输入）
  const cliImages = useCliImageSupport(cliActive);
  const tabSend = tabs.send;
  // 只依赖用到的原始字段：当前标签的 updatedAt / unread 等变化不重建 props，MessageInput 的 memo 才守得住
  const cliBusy = !!cliActive && (cliActive.status === 'running' || cliActive.status === 'queued');
  const cliPlaceholder = cliActive ? cliTabPlaceholder(cliActive) : undefined;
  const hasCliActive = !!cliActive;
  const cliReadinessStatus = cliReadiness.status;
  const cliReadinessReason = cliReadiness.reason;

  const onCliBeforeSend = useMemo(() => {
    if (!hasCliActive || !cliTabId) return undefined;
    return () => {
      if (cliReadinessStatus === 'needs-model') {
        openModelMenu(cliTabId);
        setToast(t('ui.models.cli-pick-model-before-send'));
        return false;
      }
      if (cliReadinessStatus === 'needs-setup') {
        document.querySelector<HTMLElement>('[data-testid="cli-welcome-configure"]')?.focus();
        setToast(cliReadinessReason ?? t('ui.models.cli-welcome-setup-title'));
        return false;
      }
      return true;
    };
  }, [hasCliActive, cliTabId, cliReadinessStatus, cliReadinessReason, setToast]);

  // First CLI send (no messages yet): arm smart title for third-party gateway models.
  const cliFresh = hasCliActive && tabs.messages.length === 0;
  const inputModeProps = useMemo(
    () =>
      hasCliActive
        ? {
            onBeforeSend: onCliBeforeSend,
            onSend: (text: string, images?: ImageAttachment[]) => {
              void (async () => {
                const imgs = images?.length ? await toHarnessImages(images) : undefined;
                let failed = false;
                await tabSend(text, imgs, undefined, (msg) => {
                  failed = true;
                  setToast(msg);
                });
                if (!failed && cliActive && cliFresh) void smartTitleOnFirstSend(cliActive, text);
              })();
            },
            busyOverride: cliBusy,
            imageCapability: cliImages.capability,
            imageUnsupportedReason: cliImages.reason,
            placeholder: cliPlaceholder,
            queue: queueProps,
          }
        : {
            queue: queueProps,
            // 空会话主对话：把「输入 / 查看命令 · 点击 + 添加更多」当缺省展示值
            ...(nomiEmpty
              ? {
                  placeholder: t('ui.foundation.type-for-commands-for-knowledge-base-voice-models'),
                }
              : {}),
          },
    [
      hasCliActive,
      onCliBeforeSend,
      cliActive,
      cliFresh,
      cliBusy,
      cliPlaceholder,
      cliImages,
      tabSend,
      setToast,
      queueProps,
      nomiEmpty,
    ],
  );

  return { cliActive, cliReadiness, cliEmpty, inputModeProps };
}
