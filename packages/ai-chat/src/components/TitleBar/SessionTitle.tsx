/**
 * 标题栏里与当前会话有关的部分（与对话卡片对齐）：
 * - 左：文件夹 + 有宽度上限的会话名 + 项目 + 下拉箭头；点击整组打开共享会话菜单；
 * - 右：详情与文件栏开关。
 */
import { Icon, t, useLocale, usePresence } from '@nomi-ai/ui';
import { IconChevronDown, IconFolder } from '@tabler/icons-react';
import React, { useEffect, useMemo, useRef, useState } from 'react';

import {
  selectIpcClient,
  selectMessageCount,
  useAiChatActions,
  useAiChatSelector,
} from '../../contexts/aiChatStore';
import { useHarnessTabs } from '../../contexts/HarnessTabsContext';
import { useSessionPanes } from '../../contexts/SessionPanesContext';
import { useSubagentPane } from '../../contexts/SubagentPaneContext';
import { useChatMode } from '../../hooks/useChatMode';
import { api } from '../../services/api';
import {
  CONVERSATIONS_CHANGED_EVENT,
  notifyConversationsChanged,
  type ConversationMeta,
  type ConversationStore,
} from '../../services/conversationStore';
import { updateManagedConversationMeta } from '../../services/managedMainChat';
import { sessionPlace } from '../../services/projects';
import { clearNomiAutoTitle } from '../../services/sessionTitle';
import { cliTranscriptKey } from '../../services/transcriptView';
import type { ConversationBackend } from '../../types/chat';
import type { ConvMessage } from '../../types/conversation';
import type { IPCClient } from '../../types/ipc';
import { isInteractiveOnly } from '../../utils/cliCaps';
import { aggregateSessionChanges } from '../../utils/sessionChanges';
import { nomiSessionKey } from '../../utils/sessionPanes';
import { titlebarMenuTop } from '../../utils/titlebarMenu';
import chatHeaderStyles from '../ChatHeader/index.module.css';
import { confirmDialog, promptDialog } from '../ConfirmDialog';
import { ConversationMenu } from '../ConversationMenu';
import { SessionDetailsToggle, useSessionDetails } from '../SessionDetails';
import { FilesRailToggle } from '../SessionWorkspace';

import { TitlebarContent } from './panels';

interface CurrentSession {
  /** 会话列表里的 id（CLI 标签是它的镜像项） */
  id: string | undefined;
  tabId: string | undefined;
  backend?: ConversationBackend;
  name: string;
  /** 会话在哪（项目名 / agent 标签的目录名）；title 是悬停提示 */
  place: { label: string; title: string };
  hasMessages: boolean;
  running: boolean;
}

/** 当前显示的会话：工作台里停在 CLI 标签时是标签，否则是 Nomi 当前会话 */
function useCurrentSession(): CurrentSession | null {
  useLocale();
  const { isDev } = useChatMode();
  const tabs = useHarnessTabs();
  const ipc = useAiChatSelector(selectIpcClient) as IPCClient | undefined;
  const count = useAiChatSelector(selectMessageCount);
  const [, bump] = useState(0);
  useEffect(() => {
    const on = () => bump((n) => n + 1);
    window.addEventListener(CONVERSATIONS_CHANGED_EVENT, on);
    return () => window.removeEventListener(CONVERSATIONS_CHANGED_EVENT, on);
  }, []);
  const store = ipc?.conversationStore?.() as ConversationStore | undefined;
  const tab = isDev && tabs.isCliTab ? tabs.activeTab : null;
  if (tab) {
    const meta = store?.list().find((c) => c.tabId === tab.id);
    return {
      id: meta?.id,
      tabId: tab.id,
      backend: tab.backend,
      name: tab.title,
      place: sessionPlace({}, tab),
      hasMessages: (tabs.messages ?? []).length > 0,
      running: tab.status === 'running' || tab.status === 'queued',
    };
  }
  const id = ipc?.currentConversationId?.();
  const meta: ConversationMeta | undefined = id ? store?.get(id) : undefined;
  if (!meta) return null;
  return {
    id: meta.id,
    tabId: undefined,
    backend: meta.backend,
    name: meta.name ? t(meta.name) : t('ui.chat-settings.new-chat'),
    place: sessionPlace(meta, undefined),
    hasMessages: count > 0,
    running: false,
  };
}

export const SessionTitle: React.FC<{
  onFork?: (id: string) => void;
  onExport?: (id: string) => void;
}> = ({ onFork, onExport }) => {
  const s = useCurrentSession();
  const tabs = useHarnessTabs();
  const ipc = useAiChatSelector(selectIpcClient) as IPCClient | undefined;
  // 主区的会话面板：「向右打开」把当前会话放到右边，左边不动
  const panes = useSessionPanes();
  const { actions } = useAiChatActions();
  const [at, setAt] = useState<{ x: number; y: number } | null>(null);
  // 菜单收起时先放完淡出动画再卸载
  const atP = usePresence(at);
  const btn = useRef<HTMLButtonElement>(null);
  if (!s?.hasMessages) return null;
  const store = ipc?.conversationStore?.() as ConversationStore | undefined;

  /** 当前 Nomi 会话被归档 / 删除后：store 已切到同端最近的会话，没有就只清空消息区 */
  const reload = async () => {
    if (ipc?.currentConversationId?.()) await actions.loadChatHistory();
    else await actions.clearChatHistory();
  };
  const rename = async () => {
    const name = (
      await promptDialog({ title: t('ui.cli-monitor.rename'), defaultValue: s.name })
    )?.trim();
    if (!name || name === s.name) return;
    if (s.tabId) await tabs.rename(s.tabId, name).catch(() => undefined);
    else if (s.id && store) {
      clearNomiAutoTitle(s.id);
      if (store.isManaged?.(s.id)) {
        await updateManagedConversationMeta(api, s.id, { name });
        await store.refreshManaged?.(s.id);
      } else {
        store.updateMeta(s.id, { name });
      }
      notifyConversationsChanged();
    }
  };
  const archive = async () => {
    if (!s.id || !store) return;
    if (store.isManaged?.(s.id)) {
      await updateManagedConversationMeta(api, s.id, { archivedAt: Date.now() });
      await store.refreshManaged?.(s.id);
      store.advanceFromArchived?.(s.id);
      await reload();
      return;
    }
    store.setArchived(s.id, true);
    await reload();
  };
  const closeTab = async () => {
    if (!s.tabId) return;
    if (
      s.running &&
      !(await confirmDialog({
        message: t('ui.mascot-theme.this-tab-is-still-running-closing-it-will'),
      }))
    )
      return;
    await tabs.close(s.tabId);
  };
  const remove = async () => {
    if (!s.id || !ipc) return;
    const ok = await confirmDialog({
      message: t('ui.cli-monitor.delete-chat-permanently-confirm', s.name),
      confirmLabel: t('ui.cli-monitor.delete-permanently'),
      danger: true,
    });
    if (!ok) return;
    actions.abortConversation?.(s.id);
    await ipc.deleteConversation?.(s.id);
    await reload();
  };

  return (
    <>
      <button
        ref={btn}
        type="button"
        className="app-titlebar-session-trigger"
        aria-label={[s.name, s.place.label, t('ui.cli-monitor.more-actions')]
          .filter(Boolean)
          .join(' · ')}
        aria-haspopup="menu"
        aria-expanded={!!at}
        data-testid="titlebar-session-menu"
        onKeyDown={(e) => {
          if (e.key !== 'ArrowDown') return;
          e.preventDefault();
          const rect = btn.current?.getBoundingClientRect();
          if (rect) setAt({ x: rect.left, y: titlebarMenuTop(rect) });
        }}
        onClick={() => {
          const r = btn.current?.getBoundingClientRect();
          setAt(at || !r ? null : { x: r.left, y: titlebarMenuTop(r) });
        }}
      >
        <span className="app-titlebar-session" data-testid="titlebar-session">
          <Icon icon={IconFolder} size="nav" className="app-titlebar-session-icon" />
          <span className="app-titlebar-session-name" title={s.name}>
            {s.name}
          </span>
          {s.place.label && (
            <span className="app-titlebar-session-cwd" title={s.place.title}>
              {s.place.label}
            </span>
          )}
          <Icon icon={IconChevronDown} size={16} className="app-titlebar-session-chevron" />
        </span>
      </button>
      {atP.value && (
        <ConversationMenu
          x={atP.value.x}
          y={atP.value.y}
          closing={atP.closing}
          anchor={btn}
          isTab={!!s.tabId}
          sessionKey={
            s.tabId && tabs.activeTab
              ? cliTranscriptKey(tabs.activeTab)
              : s.id
                ? `nomi:${s.id}`
                : undefined
          }
          onDismiss={() => setAt(null)}
          onRename={() => void rename()}
          onFork={
            s.id && onFork && !(s.backend && isInteractiveOnly(s.backend))
              ? () => onFork(s.id!)
              : undefined
          }
          onExport={s.id && onExport ? () => onExport(s.id!) : undefined}
          onClose={s.tabId ? () => void closeTab() : undefined}
          // 单面板时在右侧开一个空面板（不把当前会话左右复制成两份）；已拆分且在左面板时移到右面板
          onOpenToSide={(() => {
            if (!panes) return undefined;
            if (!panes.isSplit) return () => panes.openToSide(null);
            const active = tabs.activeTab;
            const key = s.tabId
              ? active
                ? cliTranscriptKey(active)
                : nomiSessionKey(s.id)
              : nomiSessionKey(s.id);
            if (!key || panes.panes[1]?.sessionKey === key) return undefined;
            return () => panes.openToSide(key);
          })()}
          onArchive={s.tabId ? undefined : () => void archive()}
          onDelete={s.tabId ? undefined : () => void remove()}
        />
      )}
    </>
  );
};

/** 标题栏右侧：详情与文件栏开关；更多操作与详细程度归入标题下拉。 */
export const SessionTools: React.FC<{
  /** 当前会话的消息（变更统计、用到的 Agents） */
  messages: readonly ConvMessage[];
  rail: { open: boolean; onToggle: () => void } | null;
  /** 工作区全屏铺满时直接隐藏会话详情按钮 */
  hideDetails?: boolean;
  /** 分屏顶栏每个格已常驻各自的工作区开关，隐藏全局重复开关 */
  hideRailToggle?: boolean;
}> = ({ messages, rail, hideDetails = false, hideRailToggle = false }) => {
  const s = useCurrentSession();
  const pane = useSubagentPane();
  const details = useSessionDetails();
  const setRailOpen = details?.setRailOpen;
  const railOpen = !!rail?.open;
  useEffect(() => setRailOpen?.(railOpen), [setRailOpen, railOpen]);
  const hasTerminals = !!pane?.pages.some((p) => p.kind === 'terminal');
  const count = useMemo(() => aggregateSessionChanges(messages).length, [messages]);
  return (
    <>
      <TitlebarContent name="session">
        {!hideDetails && (messages.length > 0 || s?.hasMessages || hasTerminals) && (
          <SessionDetailsToggle
            railOpen={!!rail?.open}
            bubbleClassName={chatHeaderStyles.actionsTipBubble}
          />
        )}
      </TitlebarContent>
      {rail && !hideRailToggle && (
        <TitlebarContent name="rail-toggle">
          <FilesRailToggle
            open={rail.open}
            count={count}
            onToggle={rail.onToggle}
            bubbleClassName={chatHeaderStyles.actionsTipBubble}
          />
        </TitlebarContent>
      )}
    </>
  );
};

/** 标题栏左侧：任务 / 素材库整页打开时显示页名（不放会话的菜单与工具），否则是当前会话 */
const PAGE_TITLE = {
  tasks: 'ui.providers-schedule.tasks',
  assets: 'ui.media.asset-library',
  fleet: 'ui.cli-monitor.fleet-board',
} as const;

export const TitleBarTitle: React.FC<{
  page: keyof typeof PAGE_TITLE | null;
  onFork?: (id: string) => void;
  onExport?: (id: string) => void;
}> = ({ page, onFork, onExport }) => {
  useLocale();
  if (!page) return <SessionTitle onFork={onFork} onExport={onExport} />;
  return (
    <span className="app-titlebar-session" data-testid="titlebar-page">
      {t(PAGE_TITLE[page])}
    </span>
  );
};
