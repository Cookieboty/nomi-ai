/**
 * Agent 看板（docs/development/agent-board.md）的两个入口：
 * - 左侧导航栏独立一项（与任务、素材库并列），打开后整页显示看板；图标带「要你处理」角标、在跑的数量与负载提示；
 * - 标题栏右侧的负载指示，点开小浮层看正在跑的，再进完整看板。
 * 两个入口共用一份数据（useFleet）：看板或浮层开着时 3 秒刷新占用，平时 15 秒，窗口隐藏时不刷新。
 */
import { isBuiltinCliId, type BuiltinCliId } from '@nomi-ai/cli-catalog';
import { isContractError } from '@nomi-ai/contract';
import { brand } from '@nomi-ai/types';
import { t } from '@nomi-ai/ui';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import {
  selectFirstMessageId,
  selectIpcClient,
  useAiChatSelector,
} from '../../contexts/aiChatStore';
import { useHarnessTabs } from '../../contexts/HarnessTabsContext';
import { useSubagentPane } from '../../contexts/SubagentPaneContext';
import { useChatMode } from '../../hooks/useChatMode';
import { useDispatchNomi } from '../../hooks/useDispatchNomi';
import { requestOpenConversation, type ConversationStore } from '../../services/conversationStore';
import {
  fleetApi,
  fleetAvailable,
  summarize,
  type FleetAgent,
  type FleetIdleItem,
  type FleetPolicyMode,
  type LoadLevel,
} from '../../services/fleetClient';
import { MAIN_TAB_ID, harnessClient, isNomiDelegated } from '../../services/harnessClient';
import { requestOpenTask } from '../../services/tasksClient';
import { enterCliModeFor } from '../../services/uiModeRouting';
import { OPEN_FLEET_EVENT } from '../../services/workbenchNav';
import type { IPCClient } from '../../types/ipc';
import { ENDPOINT_NAME } from '../../utils/endpointBadge';
import { confirmDialog } from '../ConfirmDialog';
import { lazyComponent } from '../lazyPanels';
import { SIDEBAR_ICONS } from '../Sidebar/icons';
import { SideNavItem } from '../Sidebar/SideNavItem';

import { agentTitle } from './AgentCard';
import styles from './Fleet.module.css';
import { FleetIndicator } from './FleetIndicator';
import type { IdleCloseError } from './FleetPage';
import { useFleet } from './useFleet';

/** 看板主体：首次打开时才加载（不进对话窗首屏 chunk；首屏空闲后会预取） */
const FleetPage = lazyComponent(() => import('./FleetPage').then((m) => m.FleetPage));

export const FleetNav: React.FC<{
  collapsed: boolean;
  active: boolean;
  needsYou: number;
  running: number;
  level: LoadLevel;
  onOpen: () => void;
}> = ({ collapsed, active, needsYou, running, level, onOpen }) => {
  const base = needsYou
    ? t('ui.cli-monitor.fleet-nav-needs-you', needsYou)
    : running
      ? t('ui.cli-monitor.fleet-nav-running', running)
      : t('ui.cli-monitor.fleet');
  const title =
    level === 'normal'
      ? base
      : `${base} · ${t(level === 'critical' ? 'ui.cli-monitor.fleet-load-critical' : 'ui.cli-monitor.fleet-load-warn')}`;
  return (
    <SideNavItem
      icon={SIDEBAR_ICONS.agents}
      label={t('ui.cli-monitor.fleet')}
      title={title}
      collapsed={collapsed}
      active={active}
      badge={needsYou}
      count={running}
      onOpen={onOpen}
      plain
      testId="fleet-open"
    />
  );
};

export function useFleetHost(collapsed: boolean) {
  const [open, setOpen] = useState(false);
  const [mounted, setMounted] = useState(false);
  const [popover, setPopover] = useState(false);
  const { state, apply, reload } = useFleet(open || popover);
  const sum = summarize(state);
  const ipc = useAiChatSelector(selectIpcClient) as IPCClient | undefined;
  /** Nomi 对话的名称（会话列表里的名字是文案 key 或用户起的名字） */
  const chatName = useCallback(
    (id: string) => {
      const store = ipc?.conversationStore?.() as ConversationStore | undefined;
      const name = store?.get(id)?.name;
      return name ? t(name) : '';
    },
    [ipc],
  );

  const show = useCallback(() => {
    setOpen(true);
    setMounted(true);
  }, []);
  const close = useCallback(() => setOpen(false), []);
  useEffect(() => {
    const on = () => show();
    window.addEventListener(OPEN_FLEET_EVENT, on);
    return () => window.removeEventListener(OPEN_FLEET_EVENT, on);
  }, [show]);

  // 切到别的会话 / 标签时回到对话（与任务页一致）
  const first = useAiChatSelector(selectFirstMessageId);
  const tabs = useHarnessTabs();
  const tabId = tabs.state?.activeTabId;
  const last = useRef({ first, tabId });
  useEffect(() => {
    if (last.current.first !== first || last.current.tabId !== tabId) setOpen(false);
    last.current = { first, tabId };
  }, [first, tabId]);

  const pane = useSubagentPane();
  const { isDev } = useChatMode();
  /** 打开 Nomi 派出的 agent：先切到来源对话，等标签区换到那个会话再打开（见下方 effect） */
  const pendingSubagent = useRef<{ scope: string; tabId: string } | null>(null);
  const paneScope = pane?.scope;
  const openSubagentIn = pane?.openSubagent;
  useEffect(() => {
    const p = pendingSubagent.current;
    if (!p || !openSubagentIn || paneScope !== p.scope) return;
    pendingSubagent.current = null;
    openSubagentIn(p.tabId);
  }, [paneScope, openSubagentIn]);

  /**
   * 「打开」一个 CLI 标签：
   * - Nomi 派出的 agent 只在 Nomi 里看：回到来源对话，在对话旁的标签区打开（不在独立 CLI 界面里打开）；
   *   没有来源对话的（任务派出的）打开任务；
   * - 独立 CLI 会话：先切到 CLI 模式，再切过去。
   */
  const openTab = useCallback(
    (id: string) => {
      const tab = tabs.state?.tabs.find((x) => x.id === id);
      const agent = state?.agents.find((a) => a.tabId === id);
      const delegated = tab ? isNomiDelegated(tab) : !!agent && agent.origin !== 'workbench';
      if (delegated) {
        setOpen(false);
        const convId = agent?.conversationId;
        if (convId) {
          const scope = `nomi:${convId}`;
          if (tabs.available && tabs.state?.activeTabId !== MAIN_TAB_ID)
            void tabs.activate(MAIN_TAB_ID).catch(() => undefined);
          if (pane?.scope === scope) {
            pane.openSubagent(id);
            return;
          }
          pendingSubagent.current = { scope, tabId: id };
          requestOpenConversation(convId);
        } else if (agent?.taskId) {
          requestOpenTask(agent.taskId);
        } else {
          pane?.openSubagent(id);
        }
        return;
      }
      enterCliModeFor(tab?.backend ?? agent?.backend);
      void harnessClient
        .activateTab(id)
        .then(() => setOpen(false))
        .catch(() => undefined);
    },
    [tabs, state, pane],
  );
  const openTask = useCallback((id: string) => {
    setOpen(false);
    requestOpenTask(id);
  }, []);
  const openChat = useCallback((id: string) => {
    setOpen(false);
    requestOpenConversation(id);
  }, []);
  const archive = useCallback(
    (id: string) => {
      void fleetApi
        .archive(id)
        .then(apply)
        .catch(() => undefined);
    },
    [apply],
  );
  const pause = useCallback(
    (id: string) =>
      void fleetApi
        .pause(id)
        .then(apply)
        .catch(() => reload()),
    [apply, reload],
  );
  const resume = useCallback(
    (id: string) =>
      void fleetApi
        .resume(id)
        .then(apply)
        .catch(() => reload()),
    [apply, reload],
  );
  const setAutoPause = useCallback(
    (on: boolean) =>
      void fleetApi
        .setAutoPause(on)
        .then(apply)
        .catch(() => reload()),
    [apply, reload],
  );
  /** CLI 模式里直接开一个独立 CLI 会话（Agents 模式没有这个入口） */
  const dispatchCli = useCallback(
    (backend: BuiltinCliId) => {
      setOpen(false);
      if (!tabs.available) return;
      enterCliModeFor(backend);
      void tabs.create(backend).catch(() => undefined);
    },
    [tabs],
  );
  /** 派出 Nomi（两种模式都有）：后台任务，由 Nomi 自己调度 */
  const dispatchNomiRaw = useDispatchNomi();
  const dispatchNomi = useCallback(() => dispatchNomiRaw(() => setOpen(false)), [dispatchNomiRaw]);
  const setPolicy = useCallback(
    (mode: FleetPolicyMode) =>
      void fleetApi
        .setPolicy(mode)
        .then(apply)
        .catch(() => reload()),
    [apply, reload],
  );
  /**
   * 手动关闭空闲的外部进程（一个或勾选的几个）：先确认一次；逐个关（内核每个都重新核对进程表），没关掉的在列表下面
   * 各写一条为什么（没有权限、已经不是空闲进程、读不到进程表、其他原因），不静默刷新
   */
  const [idleErrors, setIdleErrors] = useState<IdleCloseError[]>([]);
  const closeIdle = useCallback(
    async (items: FleetIdleItem[]) => {
      if (!items.length) return;
      const nameOf = (b: string) => (isBuiltinCliId(b) ? t(ENDPOINT_NAME[b]) : b);
      const ok = await confirmDialog({
        message:
          items.length === 1
            ? t(
                'ui.cli-monitor.fleet-close-idle-confirm',
                nameOf(items[0].backend),
                items[0].pid,
                brand.appName,
              )
            : t('ui.cli-monitor.fleet-close-idle-many-confirm', items.length, brand.appName),
      });
      if (!ok) return;
      setIdleErrors([]);
      const errors: IdleCloseError[] = [];
      for (const it of items) {
        await fleetApi
          .closeIdle(it)
          .then(apply)
          .catch((e: unknown) => {
            const reason = isContractError(e, 'FLEET_CLOSE_DENIED')
              ? 'denied'
              : isContractError(e, 'FLEET_NOT_IDLE')
                ? 'gone'
                : isContractError(e, 'FLEET_CLOSE_UNVERIFIED')
                  ? 'unverified'
                  : 'failed';
            errors.push({
              pid: it.pid,
              backend: it.backend,
              reason,
              detail: e instanceof Error ? e.message : String(e),
            });
          });
      }
      if (errors.length) {
        setIdleErrors(errors);
        reload();
      }
    },
    [apply, reload],
  );
  const closeTab = useCallback(async (a: FleetAgent) => {
    if (!a.tabId) return;
    const ok = await confirmDialog({
      message: t('ui.cli-monitor.fleet-close-tab-confirm', agentTitle(a)),
    });
    if (ok) await harnessClient.closeTab(a.tabId).catch(() => undefined);
  }, []);

  const available = fleetAvailable();
  // 侧栏是 React.memo：入口元素记住，免得根组件每次重渲染都带着侧栏
  const nav = useMemo(
    () =>
      available ? (
        <FleetNav
          collapsed={collapsed}
          active={open}
          needsYou={sum.needsYou}
          running={sum.running}
          level={sum.level}
          onOpen={show}
        />
      ) : null,
    [available, collapsed, open, sum.needsYou, sum.running, sum.level, show],
  );
  const indicator = available ? (
    <FleetIndicator
      state={state}
      onOpenBoard={show}
      onOpenChange={setPopover}
      boardOpen={open}
      chatName={chatName}
    />
  ) : null;
  if (!available) return { nav: null, page: null, indicator: null, chatHidden: false, close };
  const page = mounted ? (
    <div className={styles.main} hidden={!open} data-testid="fleet-main">
      <FleetPage
        active={open}
        state={state}
        onBack={close}
        onOpenTab={openTab}
        onOpenTask={openTask}
        onOpenChat={openChat}
        chatName={chatName}
        onArchive={archive}
        onCloseTab={(a) => void closeTab(a)}
        onCloseIdle={(items) => void closeIdle(items)}
        idleErrors={idleErrors}
        onPause={pause}
        onResume={resume}
        onSetAutoPause={setAutoPause}
        onSetPolicy={setPolicy}
        onDispatchNomi={() => void dispatchNomi()}
        onDispatch={isDev ? dispatchCli : undefined}
      />
    </div>
  ) : null;
  return { nav, page, indicator, chatHidden: open, close };
}
