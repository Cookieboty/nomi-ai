/**
 * 「会话详情」：从会话顶栏打开，悬浮在会话区域右上角，不占用分栏宽度：
 * - 项目：工作区名（悬停看路径）、当前分支；
 * - 变更：本会话改过的文件数与增删行，点开中栏 Diff；
 * - Agents：本会话用到的子任务 / 子代理与状态，子任务点开在子任务面板里接着看；
 * - 任务：从这个会话建的持续任务与状态，点开到任务页。
 * 两个列表最多先显示 5 个，「更多」展开其余的。开关与自动收起见 ./context。
 */
import { Icon, t, Tooltip, useLocale, usePresence } from '@nomi-ai/ui';
import {
  IconFileDiff as FileDiff,
  IconRobot as Bot,
  IconChevronUp as ChevronUp,
  IconInfoSquareRounded,
  IconDots as Ellipsis,
  IconGitBranch as GitBranch,
  IconListCheck as ListChecks,
  IconMessageCirclePlus as MessageCirclePlus,
  IconRoute as RouteIcon,
  IconTerminal2 as TerminalIcon,
  IconX as CloseIcon,
} from '@tabler/icons-react';
import React, { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';

import type { AiChatState } from '../../contexts/AiChatContext';
import { selectBusyHere, selectIpcClient, useAiChatSelector } from '../../contexts/aiChatStore';
import {
  useHarnessDetached,
  useHarnessLive,
  useHarnessTabs,
} from '../../contexts/HarnessTabsContext';
import { useSubagentPane } from '../../contexts/SubagentPaneContext';
import { useChatMode } from '../../hooks/useChatMode';
import { useGitBranch } from '../../hooks/useGitBranch';
import type { ConversationStore } from '../../services/conversationStore';
import type { HarnessTraceEvent } from '../../services/harnessClient';
import { sideChatName, useSideChatsIn } from '../../services/sideChat';
import { getTerminalStatus, useTerminalStatusVersion } from '../../services/sideTerminal';
import { groupOf, requestOpenTask, statusLabel, type TaskGroup } from '../../services/tasksClient';
import type { ConvMessage } from '../../types/conversation';
import type { IPCClient } from '../../types/ipc';
import { nestedOwnerBackend, sessionAgentIdentity } from '../../utils/agentIdentity';
import { nomiLiveTrace } from '../../utils/convAdapters';
import type { EndpointKey } from '../../utils/endpointBadge';
import type { TabLive } from '../../utils/liveState';
import {
  aggregateSessionChanges,
  projectNameFromCwd,
  summarizeChanges,
} from '../../utils/sessionChanges';
import type { SubagentTarget } from '../../utils/sideTabs';
import { reduceTraceCached } from '../../utils/toolTrace';
import { AgentHoverCard } from '../AgentHoverCard';
import { EndpointIcon } from '../EndpointIcon';
import { useChangesUi } from '../SessionWorkspace/ChangesUiContext';
import { useTasks } from '../Tasks';
import { useSessionTraceTarget } from '../TraceDrawer/useSessionTraceTarget';

import {
  collectSessionAgents,
  countRunning,
  delegateTaskIds,
  sideChatAgents,
  sortSessionAgents,
  pendingDelegateTaskIds,
  sessionAgentTarget,
  type SessionAgent,
  type SessionAgentStatus,
} from './agents';
import { useSessionDetails } from './context';
import styles from './index.module.css';
import { countActiveTasks, sessionTasks } from './tasks';
import {
  collectSessionTerminals,
  countRunningSessionTerminals,
  type SessionTerminalStatus,
} from './terminals';
import { useDelegateResults } from './useDelegateResults';
import { useWorkspaceChanges } from './useWorkspaceChanges';

export { SessionDetailsProvider, useSessionDetails } from './context';

const STATUS_KEY: Record<SessionAgentStatus, string> = {
  running: 'ui.knowledge-local.running',
  waiting: 'ui.session-workspace.needs-your-approval',
  done: 'ui.foundation.done',
  error: 'ui.chat-settings.error',
  stopped: 'ui.chat-settings.stopped',
  idle: 'ui.mascot-theme.idle',
};

const TERMINAL_STATUS_KEY: Record<SessionTerminalStatus, string> = {
  running: 'ui.knowledge-local.running',
  exited: 'ui.session-workspace.terminal-status-exited',
  error: 'ui.chat-settings.error',
};

const TASK_STATE: Record<TaskGroup, string> = {
  needs_you: 'waiting',
  running: 'running',
  waiting_trigger: 'idle',
  ended: 'done',
};

/** 列表先显示几个，其余点「更多」展开 */
export const DETAILS_LIST_MAX = 5;

/** 区块（分隔线 + 标题 + 计数 + 「更多 / 收起」图标）；没有条目时整块不显示，超过 DETAILS_LIST_MAX 个才有展开按钮 */
function Section<T>({
  id,
  title,
  count,
  items,
  render,
}: {
  id: string;
  title: string;
  count: string;
  items: readonly T[];
  render: (item: T) => React.ReactNode;
}) {
  const [all, setAll] = useState(false);
  if (!items.length) return null;
  const more = items.length > DETAILS_LIST_MAX;
  const shown = all || !more ? items : items.slice(0, DETAILS_LIST_MAX);
  const moreLabel = all
    ? t('ui.knowledge-local.collapse')
    : t('ui.session-workspace.details-show-more', String(items.length - DETAILS_LIST_MAX));
  return (
    <section className={styles.section} data-testid={`session-details-${id}`}>
      <div className={styles.divider} />
      <div className={styles.sectionHead}>
        <span className={styles.sectionTitle}>{title}</span>
        <span className={styles.muted} data-testid={`session-details-${id}-count`}>
          {count}
        </span>
        {more && (
          <button
            type="button"
            className={styles.moreBtn}
            aria-label={moreLabel}
            aria-expanded={all}
            data-testid={`session-details-${id}-more`}
            onClick={() => setAll((v) => !v)}
          >
            <Icon icon={all ? ChevronUp : Ellipsis} size={14} />
          </button>
        )}
      </div>
      <ul className={styles.list}>{shown.map(render)}</ul>
    </section>
  );
}

const AgentRow: React.FC<{
  agent: SessionAgent;
  onOpen?: () => void;
  /** 悬停卡片看哪个子任务；columnMessages：主会话里的进程内子代理从主列消息里取 */
  target?: SubagentTarget | null;
  columnMessages?: readonly ConvMessage[];
  /** 进程内子代理所属的端点（Nomi 对话里的是 Nomi） */
  ownerBackend?: EndpointKey | null;
  boundaryRef?: React.RefObject<HTMLElement | null>;
}> = ({ agent: a, onOpen, target, columnMessages, ownerBackend, boundaryRef }) => {
  const { name, backend } = sessionAgentIdentity(a, ownerBackend);
  const body = (
    <>
      {a.kind === 'side-chat' ? (
        <Icon icon={MessageCirclePlus} size={16} />
      ) : backend ? (
        <EndpointIcon backend={backend} size={16} decorative />
      ) : (
        <Icon icon={Bot} size={16} />
      )}
      <span className={styles.itemText}>
        <span className={styles.itemName}>{name}</span>
        {a.detail && <span className={styles.itemDetail}>{a.detail}</span>}
      </span>
      <span className={styles.itemStatus} data-state={a.status}>
        {t(STATUS_KEY[a.status])}
      </span>
    </>
  );
  return (
    <li data-testid="session-details-agent">
      <AgentHoverCard
        as="div"
        className={styles.hoverRow}
        placement="left"
        boundaryRef={boundaryRef}
        target={target}
        onOpen={onOpen}
        columnMessages={columnMessages}
        fallback={{ lastUser: a.detail }}
      >
        {onOpen ? (
          <button type="button" className={styles.row} onClick={onOpen}>
            {body}
          </button>
        ) : (
          <div className={styles.row} data-static title={a.detail}>
            {body}
          </div>
        )}
      </AgentHoverCard>
    </li>
  );
};

interface Props {
  messages: readonly ConvMessage[];
  /** 当前会话的工作区（没有 = 没选工作区） */
  cwd: string | null;
}

/** Nomi 对话进行中这一轮的轨迹（只在轨迹变化时换引用，流式正文不触发重算） */
const selectNomiLiveTrace = (s: AiChatState) => nomiLiveTrace(s.messages, selectBusyHere(s));
/** 把进行中这一轮的轨迹包成一条消息，和已定稿的消息一起收集 Agents */
const liveTurnCache = new WeakMap<readonly HarnessTraceEvent[], ConvMessage>();
function liveTurnMessage(trace: HarnessTraceEvent[]): ConvMessage {
  let m = liveTurnCache.get(trace);
  if (!m) {
    m = { id: 'session-details-live-turn', role: 'assistant', text: '', at: 0, trace };
    liveTurnCache.set(trace, m);
  }
  return m;
}

/** 「在等你批准」的占位实时状态：delegateView 只看 permissions 有没有 */
const WAITING_LIVE = { permissions: [{}] } as unknown as TabLive;
function waitingLive(key: string): Record<string, TabLive> {
  const out: Record<string, TabLive> = {};
  for (const id of key ? key.split('\n') : []) out[id] = WAITING_LIVE;
  return out;
}

const LazyTraceModal = lazy(() =>
  import('../TraceDrawer').then((m) => ({ default: m.TraceModal })),
);

const SessionTraceModal: React.FC<{
  messages: readonly ConvMessage[];
  onClose: () => void;
}> = ({ messages, onClose }) => {
  const target = useSessionTraceTarget(messages);
  return <LazyTraceModal target={target} onClose={onClose} />;
};

const DetailsPanel: React.FC<
  Props & {
    onClose: () => void;
    onOpenTrace?: () => void;
    floating?: boolean;
    dismissible?: boolean;
    closing?: boolean;
  }
> = ({ messages, cwd, onClose, onOpenTrace, floating, dismissible, closing }) => {
  const ref = useRef<HTMLElement>(null);
  // 自动收起后手动打开的浮层：点在浮层和标题栏按钮以外的地方就收回
  useEffect(() => {
    if (!dismissible) return;
    const onDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!target || ref.current?.contains(target)) return;
      if ((target as Element).closest?.('[data-testid="session-details-toggle"]')) return;
      // 悬停卡片 portal 在 body 上：点卡片去打开子任务时不提前关闭面板
      if ((target as Element).closest?.('[data-testid="agent-hover-card"]')) return;
      // 应用内确认弹窗（关闭运行中终端时弹出）：操作弹窗时不收起浮层
      if ((target as Element).closest?.('[role="dialog"][aria-modal="true"]')) return;
      onClose();
    };
    window.addEventListener('pointerdown', onDown, true);
    return () => window.removeEventListener('pointerdown', onDown, true);
  }, [dismissible, onClose]);
  const tabs = useHarnessTabs();
  const { isDev } = useChatMode();
  const tabId = isDev && tabs.isCliTab ? tabs.activeTab?.id : undefined;
  // 只订阅用到的切片（别的标签 / 本标签的流式输出不让这一栏重算）：当前标签的实时子代理，
  // 以及哪些标签在等你批准（委派状态只看这一项，见 delegateView）
  const turnAgents = useHarnessLive((l) => (tabId ? l[tabId]?.agents : undefined));
  // 标签这一轮结束后还在跑的后台子代理（DetachedCtx）：和子任务面板一样以它为准，否则一轮结束就只剩工具调用的状态
  const offTurnAgents = useHarnessDetached((l) => (tabId ? l[tabId]?.agents : undefined));
  const liveAgents = useMemo(
    () =>
      offTurnAgents && turnAgents
        ? { ...turnAgents, ...offTurnAgents }
        : (offTurnAgents ?? turnAgents),
    [turnAgents, offTurnAgents],
  );
  // 进行中这一轮的工具调用：主列只给已定稿的消息，第一次派出子任务 / 子代理时它们还只在实时轨迹里
  const cliLiveTrace = useHarnessLive((l) => (tabId ? l[tabId]?.trace : undefined));
  const nomiLiveTrace = useAiChatSelector(selectNomiLiveTrace);
  const liveTrace = tabId ? cliLiveTrace : tabs.isCliTab ? undefined : nomiLiveTrace;
  const agentMessages = useMemo(
    () => (liveTrace?.length ? [...messages, liveTurnMessage(liveTrace)] : messages),
    [messages, liveTrace],
  );
  const waitingKey = useHarnessLive((l) =>
    Object.keys(l)
      .filter((id) => l[id]?.permissions?.length)
      .sort()
      .join('\n'),
  );
  const locale = useLocale();
  const pane = useSubagentPane();
  const parentTabId = isDev && tabs.isCliTab ? (tabs.activeTab?.id ?? null) : null;
  // 进程内子代理属于谁：agent 标签的子代理是那个助手；Nomi 对话的按主标签当前的后端（默认 Nomi）
  const ownerBackend = nestedOwnerBackend(parentTabId, tabs.state?.tabs);
  const { openWorkbench } = useChangesUi();
  const branch = useGitBranch(cwd);
  const sessionChanges = useMemo(
    () => summarizeChanges(aggregateSessionChanges(messages)),
    [messages],
  );
  // git 仓库里以工作区改动为准（委派出去的 agent 改的也算）；不是 git 仓库时退回本会话的改动
  const gitChanges = useWorkspaceChanges(cwd, messages.length);
  const changes = gitChanges ?? sessionChanges;
  const allDelegateIds = useMemo(() => delegateTaskIds(agentMessages), [agentMessages]);
  const pending = useMemo(() => pendingDelegateTaskIds(agentMessages), [agentMessages]);
  const queryIds = useMemo(() => {
    const out = [...pending];
    const seen = new Set(out);
    for (const tab of tabs.state?.tabs ?? []) {
      const id = tab.delegation?.taskId ?? (tab.delegation ? tab.id : undefined);
      if (id && allDelegateIds.includes(id) && !seen.has(id)) {
        seen.add(id);
        out.push(id);
      }
    }
    return out;
  }, [pending, allDelegateIds, tabs.state?.tabs]);
  const { results, followUps } = useDelegateResults(allDelegateIds, queryIds);
  const sideChats = useSideChatsIn(pane?.scope ?? '');
  const agents = useMemo(
    () =>
      sortSessionAgents([
        ...collectSessionAgents(
          agentMessages,
          tabs.state?.tabs,
          waitingLive(waitingKey),
          liveAgents ?? {},
          results,
          followUps,
          locale,
        ),
        ...sideChatAgents(
          sideChats.map((c) => ({
            id: c.id,
            name: sideChatName(c),
            running: !!c.running,
            messages: c.messages,
          })),
        ),
      ]),
    [
      agentMessages,
      tabs.state?.tabs,
      waitingKey,
      liveAgents,
      results,
      followUps,
      locale,
      sideChats,
    ],
  );
  // 这个会话的持续任务：Nomi 对话用当前会话 id；agent 标签用它在会话列表里的镜像项
  const ipc = useAiChatSelector(selectIpcClient) as IPCClient | undefined;
  const store = ipc?.conversationStore?.() as ConversationStore | undefined;
  const conversationId = tabId
    ? store?.list().find((c) => c.tabId === tabId)?.id
    : (ipc?.currentConversationId?.() ?? undefined);
  const { data } = useTasks(true);
  const tasks = useMemo(
    () => sessionTasks(data?.tasks ?? [], conversationId),
    [data, conversationId],
  );
  useTerminalStatusVersion();
  const terminals = collectSessionTerminals(pane?.pages ?? [], getTerminalStatus);
  const turnCount = useMemo(
    () => agentMessages.filter((m) => m.role === 'assistant').length,
    [agentMessages],
  );
  const toolCount = useMemo(() => {
    let n = 0;
    for (const m of agentMessages) {
      if (!m.trace?.length) continue;
      for (const e of reduceTraceCached(m.trace)) if (e.type === 'tool') n += 1;
    }
    return n;
  }, [agentMessages]);

  return (
    <aside
      ref={ref}
      role="complementary"
      aria-label={t('ui.session-workspace.session-details')}
      className={`${styles.panel} ${floating ? styles.floating : ''} cd-motion-slide-right`}
      data-testid="session-details"
      data-floating={floating || undefined}
      data-closing={closing || undefined}
      aria-hidden={closing || undefined}
      onKeyDown={(e) => {
        if (e.key !== 'Escape') return;
        e.stopPropagation();
        onClose();
      }}
    >
      <div className={styles.project}>
        <span className={styles.projectName} title={cwd ?? undefined}>
          {cwd ? projectNameFromCwd(cwd) : t('ui.session-workspace.details-no-workspace')}
        </span>
        {branch && (
          <span className={styles.branch} title={branch} data-testid="session-details-branch">
            <Icon icon={GitBranch} size={12} />
            <span className={styles.ellipsis}>{branch}</span>
          </span>
        )}
      </div>
      {/* 有改动才能点开中栏 Diff；没有改动只是一行说明 */}
      {cwd &&
        (changes.files > 0 ? (
          <button
            type="button"
            className={styles.row}
            data-testid="session-details-changes"
            onClick={() => openWorkbench({})}
          >
            <Icon icon={FileDiff} size="nav" className={styles.rowIcon} />
            <span className={styles.rowLabel}>{t('ui.session-workspace.changed')}</span>
            <span className={styles.stats}>
              <span className={styles.muted}>
                {t('ui.usage-tools.files', String(changes.files))}
              </span>
              <span className={styles.added}>+{changes.added.toLocaleString()}</span>
              <span className={styles.removed}>-{changes.removed.toLocaleString()}</span>
            </span>
          </button>
        ) : (
          <div className={styles.row} data-static data-testid="session-details-changes">
            <Icon icon={FileDiff} size="nav" className={styles.rowIcon} />
            <span className={styles.rowLabel}>{t('ui.session-workspace.changed')}</span>
            <span className={styles.muted}>{t('ui.session-workspace.details-no-changes')}</span>
          </div>
        ))}
      {messages.length > 0 && onOpenTrace && (
        <button
          type="button"
          className={styles.row}
          data-testid="session-details-trace"
          onClick={onOpenTrace}
        >
          <Icon icon={RouteIcon} size="nav" className={styles.rowIcon} />
          <span className={styles.rowLabel}>{t('ui.devtools.session-trace')}</span>
          <span className={styles.muted}>
            {agents.length > 0
              ? t(
                  'ui.devtools.session-trace-summary-agents',
                  String(turnCount),
                  String(toolCount),
                  String(agents.length),
                )
              : t('ui.devtools.session-trace-summary', String(turnCount), String(toolCount))}
          </span>
        </button>
      )}
      <Section
        id="agents"
        title={t('ui.cli-monitor.fleet')}
        count={t(
          'ui.session-workspace.details-agents-count',
          String(agents.length),
          String(countRunning(agents)),
        )}
        items={agents}
        render={(a) => (
          <AgentRow
            key={a.id}
            agent={a}
            boundaryRef={ref}
            ownerBackend={
              a.kind === 'subagent'
                ? nestedOwnerBackend(parentTabId, tabs.state?.tabs, a.id, messages)
                : ownerBackend
            }
            target={sessionAgentTarget(a, parentTabId)}
            columnMessages={messages}
            onOpen={
              pane
                ? a.chatId
                  ? () => pane.openSideChatTab(a.chatId!)
                  : a.tabId
                    ? () => pane.openSubagent(a.tabId!)
                    : // 委派的标签已经关掉：不再当成「进程内子代理」打开（那是只读的空会话）
                      a.kind === 'delegate'
                      ? undefined
                      : () => pane.openNested(a.id, parentTabId)
                : undefined
            }
          />
        )}
      />
      <Section
        id="terminals"
        title={t('ui.cli-monitor.fleet-origin-terminal')}
        count={t(
          'ui.session-workspace.details-terminals-count',
          String(terminals.length),
          String(countRunningSessionTerminals(terminals)),
        )}
        items={terminals}
        render={(term) => (
          <li key={term.id} className={styles.terminalRow} data-testid="session-details-terminal">
            <button
              type="button"
              className={styles.row}
              data-testid="session-details-terminal-open"
              onClick={() => pane?.focusTerminal(term.id)}
            >
              <Icon icon={TerminalIcon} size={16} className={styles.rowIcon} />
              <span className={styles.itemText}>
                <span className={styles.itemName} title={term.name}>
                  {term.name}
                </span>
                {term.detail && (
                  <span className={styles.itemDetail} title={term.cwd ?? term.detail}>
                    {term.detail}
                  </span>
                )}
              </span>
              <span className={styles.itemStatus} data-state={term.status}>
                {t(TERMINAL_STATUS_KEY[term.status])}
              </span>
            </button>
            <button
              type="button"
              className={styles.rowCloseBtn}
              aria-label={t('ui.session-workspace.terminal-close-action', term.name)}
              data-testid="session-details-terminal-close"
              onClick={() => void pane?.requestCloseTerminal(term.tabKey)}
            >
              <Icon icon={CloseIcon} size={14} />
            </button>
          </li>
        )}
      />
      <Section
        id="tasks"
        title={t('ui.providers-schedule.tasks')}
        count={t(
          'ui.session-workspace.details-agents-count',
          String(tasks.length),
          String(countActiveTasks(tasks)),
        )}
        items={tasks}
        render={(task) => (
          <li key={task.id} data-testid="session-details-task">
            <AgentHoverCard
              as="div"
              className={styles.hoverRow}
              placement="left"
              boundaryRef={ref}
              target={
                task.origin?.via === 'delegate' && task.executor.kind === 'nomi'
                  ? { kind: 'nomi-task', taskId: task.id }
                  : null
              }
              onOpen={pane ? () => pane.openNomiTask(task.id) : undefined}
            >
              <button
                type="button"
                className={styles.row}
                onClick={() => {
                  if (pane && task.origin?.via === 'delegate' && task.executor.kind === 'nomi') {
                    pane.openNomiTask(task.id);
                    return;
                  }
                  requestOpenTask(task.id);
                }}
              >
                <Icon icon={ListChecks} size={16} />
                <span className={styles.itemText}>
                  <span className={styles.itemName}>{task.title}</span>
                  {task.goal && task.goal !== task.title && (
                    <span className={styles.itemDetail}>{task.goal}</span>
                  )}
                </span>
                <span className={styles.itemStatus} data-state={TASK_STATE[groupOf(task)]}>
                  {statusLabel(task)}
                </span>
              </button>
            </AgentHoverCard>
          </li>
        )}
      />
    </aside>
  );
};

export const SessionDetailsToggle: React.FC<{
  /** 文件栏是否开着（屏幕窄时自动收起会话详情要看它） */
  railOpen?: boolean;
  bubbleClassName?: string;
}> = ({ railOpen = false, bubbleClassName }) => {
  const v = useSessionDetails();
  const setRailOpen = v?.setRailOpen;
  useEffect(() => setRailOpen?.(railOpen), [setRailOpen, railOpen]);
  if (!v) return null;
  const label = v.visible
    ? t('ui.session-workspace.hide-session-details')
    : v.autoHidden
      ? t('ui.session-workspace.session-details-auto-hidden')
      : t('ui.session-workspace.show-session-details');
  return (
    <Tooltip placement="bottom" content={label} bubbleClassName={bubbleClassName}>
      <button
        type="button"
        className="app-titlebar-btn"
        aria-label={label}
        aria-pressed={v.visible}
        aria-expanded={v.visible}
        data-auto-hidden={v.autoHidden || undefined}
        data-testid="session-details-toggle"
        onClick={v.toggle}
      >
        <Icon icon={IconInfoSquareRounded} size={16} />
      </button>
    </Tooltip>
  );
};

/**
 * 会话详情：会话有消息时悬浮在对话列右上角，不挤压对话或展开文件栏。
 */
export const SessionDetailsDock: React.FC<Props & { overlay?: boolean }> = ({
  overlay = false,
  ...props
}) => {
  const v = useSessionDetails();
  const pane = useSubagentPane();
  const [traceOpen, setTraceOpen] = useState(false);
  const hasTerminals = !!pane?.pages.some((p) => p.kind === 'terminal');
  const close = useCallback(() => {
    // 浮层只收回（还是自动收起的状态）；平时的一栏是用户关掉
    if (v?.dismissible) v.dismiss();
    else v?.close();
    (
      document.querySelector<HTMLElement>(
        '[data-testid="app-titlebar-split-pane"][data-focused="true"] [data-testid="session-details-toggle"]',
      ) ?? document.querySelector<HTMLElement>('[data-testid="session-details-toggle"]')
    )?.focus();
  }, [v]);
  const show =
    !!v?.visible && (props.messages.length > 0 || hasTerminals) && overlay === v.floating;
  // 收起时先放完滑出动画再卸载（值用字符串，渲染间保持稳定）
  const mode = usePresence(show ? (v!.dismissible ? 'dismissible' : 'shown') : null);
  const openTrace = useCallback(() => {
    if (pane?.hasHost) {
      const title = t('ui.devtools.session-trace');
      pane.openTrace({ kind: 'session', title }, { dedupeKey: 'session', title });
      if (v?.dismissible) v.dismiss();
      return;
    }
    setTraceOpen(true);
  }, [pane, v]);
  return (
    <>
      {mode.value && (
        <DetailsPanel
          {...props}
          onClose={close}
          onOpenTrace={openTrace}
          floating={overlay}
          dismissible={mode.value === 'dismissible' && !mode.closing}
          closing={mode.closing}
        />
      )}
      {traceOpen && (
        <Suspense fallback={null}>
          <SessionTraceModal messages={props.messages} onClose={() => setTraceOpen(false)} />
        </Suspense>
      )}
    </>
  );
};
