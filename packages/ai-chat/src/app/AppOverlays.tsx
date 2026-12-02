/**
 * 盖在对话窗口上的一层：命令面板、agent 插件面板、桌面能力 / 扩展 /
 * 知识中心抽屉、分叉目标选择框与底部的短提示。
 */
import { ModalHostContext } from '@nomi-ai/ui';
import React, { useCallback, useEffect, useRef, useState } from 'react';

import { CommandPalette } from '../components/CommandPalette';
import { ExportConversationDialog } from '../components/ExportConversationDialog';
import { ForkDialog } from '../components/ForkMenu';
import { HubDrawer } from '../components/HubDrawer';
import { DesktopPanel, ExtensionsPanel } from '../components/lazyPanels';
import { PluginPanel } from '../components/PluginPanel';
import { useConversationWriteNotice } from '../hooks/useConversationWriteNotice';
import {
  DELEGATE_NOTICE_DURATION_MS,
  DELEGATE_NOTICE_EVENT,
  formatDelegateNotice,
  type DelegateNoticeDetail,
  type DelegateNoticeKind,
} from '../services/delegateNotice';
import type { SlashHook } from '../slash/useSlashCommands';
import type { ConversationBackend } from '../types/chat';

import type { useAppCommands } from './useAppCommands';
import type { AppPanels } from './useAppPanels';

interface ToastState {
  text: string;
  seq: number;
  durationMs: number;
}

/** 底部的短提示（分叉结果、写入失败、后台委派终态聚合等），到期自动消失 */
export function useToast(): [string | null, (msg: string | null) => void] {
  const [toast, setToast] = useState<ToastState | null>(null);
  const seqRef = useRef(0);
  const groupRef = useRef<{ kind: DelegateNoticeKind; count: number } | null>(null);

  useEffect(() => {
    if (!toast) return;
    const tid = window.setTimeout(() => {
      groupRef.current = null;
      setToast(null);
    }, toast.durationMs);
    return () => window.clearTimeout(tid);
  }, [toast]);

  useEffect(() => {
    const onDelegateNotice = (e: Event) => {
      const detail = (e as CustomEvent<DelegateNoticeDetail | undefined>).detail;
      if (!detail) return;
      const prev = groupRef.current;
      const count = prev?.kind === detail.kind ? prev.count + 1 : 1;
      groupRef.current = { kind: detail.kind, count };
      setToast({
        text: formatDelegateNotice(detail, count),
        seq: ++seqRef.current,
        durationMs: DELEGATE_NOTICE_DURATION_MS,
      });
    };
    window.addEventListener(DELEGATE_NOTICE_EVENT, onDelegateNotice);
    return () => window.removeEventListener(DELEGATE_NOTICE_EVENT, onDelegateNotice);
  }, []);

  const set = useCallback((msg: string | null) => {
    groupRef.current = null;
    if (!msg) {
      setToast(null);
      return;
    }
    setToast({ text: msg, seq: ++seqRef.current, durationMs: 2400 });
  }, []);
  useConversationWriteNotice(set);
  return [toast?.text ?? null, set];
}

export const AppOverlays: React.FC<{
  panels: AppPanels;
  commands: ReturnType<typeof useAppCommands>;
  slash: SlashHook;
  slashBackend: ConversationBackend;
  slashCwd: string;
  toast: string | null;
}> = ({ panels: p, commands: c, slash, slashBackend, slashCwd, toast }) => (
  <>
    {/* 模型配置保持为弹窗；日常功能为右侧抽屉（快速视图） */}
    <CommandPalette open={c.palette} onClose={c.closePalette} commands={c.paletteCommands} />
    <PluginPanel
      isVisible={p.showPlugins}
      onClose={p.closePlugins}
      backend={slashBackend}
      cwd={slashCwd}
      entries={slash.discovered}
      onRefresh={slash.bridge.refresh}
      onManageNomi={p.pluginsToExt}
    />
    <ModalHostContext.Provider value={p.drawerHost.desktop}>
      <DesktopPanel isVisible={p.showDesktop} onClose={p.closeDesktop} />
    </ModalHostContext.Provider>
    <ModalHostContext.Provider value={p.drawerHost.ext}>
      <ExtensionsPanel isVisible={p.showExt} onClose={p.closeExt} />
    </ModalHostContext.Provider>
    <HubDrawer open={p.showHub} onClose={p.closeHub} onOpenSettings={p.hubToSettings} />
    <ForkDialog
      open={!!c.forkTarget}
      current={c.forkTarget?.backend ?? 'nomi'}
      allowCross={c.isDev}
      fromMessage={!!c.forkTarget?.upto}
      project={c.forkTarget?.projectId}
      onClose={c.closeFork}
      onPick={c.pickFork}
    />
    <ExportConversationDialog
      open={!!c.exportTarget}
      title={c.exportTarget?.title ?? ''}
      busy={c.exportBusy}
      onClose={c.closeExport}
      onConfirm={(opts) => void c.confirmExport(opts)}
    />
    {toast && (
      <div
        role="status"
        data-testid="fork-toast"
        style={{
          position: 'fixed',
          bottom: 24,
          left: '50%',
          transform: 'translateX(-50%)',
          zIndex: 120,
          maxWidth: 'min(420px, calc(100vw - 32px))',
          pointerEvents: 'none',
          padding: 'var(--cd-space-2) var(--cd-space-3)',
          borderRadius: 'var(--cd-radius-md)',
          background: 'var(--cd-color-surface-raised)',
          border: '1px solid var(--cd-color-border)',
          boxShadow: 'var(--cd-shadow-popover)',
          fontSize: 'var(--cd-font-size-sm)',
        }}
      >
        {toast}
      </div>
    )}
  </>
);
