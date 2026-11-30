import { t, Icon, useLocale } from '@nomi-ai/ui';
import {
  IconDots as Ellipsis,
  IconPinned as Pin,
  IconPinnedOff as PinOff,
} from '@tabler/icons-react';
import React from 'react';
import { type RowComponentProps } from 'react-window';

import type { ConvoOutcome } from '../../contexts/aiChatState';
import type { HarnessTabMeta } from '../../services/harnessClient';
import type { HistorySession } from '../../services/historyClient';
import type { ConversationBackend } from '../../types/chat';
import { ENDPOINT_NAME } from '../../utils/endpointBadge';
import { isImeComposing } from '../../utils/keyboard';
import { useIsSessionDragging } from '../../utils/sessionPaneDrag';
import { EndpointIcon } from '../EndpointIcon';

import { historyOrigin, routeInitial, routeTag } from './historyRoute';
import styles from './index.module.css';
import type { Meta } from './types';

export const rel = (ts: number) => {
  const d = Date.now() - ts;
  if (d < 60_000) return t('ui.chat-settings.just-now');
  if (d < 3_600_000) return t('ui.chat-settings.min-ago', Math.floor(d / 60_000));
  if (d < 86_400_000) return t('ui.chat-settings.h-ago', Math.floor(d / 3_600_000));
  return t('ui.chat-settings.d-ago', Math.floor(d / 86_400_000));
};

/**
 * 会话行的状态：CLI 标签看标签自己的状态；Nomi 对话没有标签，
 * 由调用方传 running（该会话在 AiChat 的 busyConvos 里）才显示「进行中」，
 * 传 done（刚跑完一轮还没点进去）显示「完成」点。
 */
export function rowLive(
  tab: HarnessTabMeta | undefined,
  running?: boolean,
  done?: boolean,
  outcome?: ConvoOutcome,
): string {
  const resolved = outcome ?? (done ? 'done' : undefined);
  return liveOf(tab) || (running ? 'running' : (resolved ?? ''));
}

export function liveOf(tab: HarnessTabMeta | undefined): string {
  if (!tab) return '';
  if (tab.status === 'running' || tab.status === 'queued' || tab.status === 'error')
    return tab.status;
  // 跑完一轮留下的完成点：点进这个会话就消（取消 / 失败不会留）
  if (tab.finished) return 'done';
  if (tab.unread > 0) return 'unread';
  if (tab.background) return 'background';
  return tab.dormant ? 'dormant' : '';
}

/**
 * 当前会话标题左侧的 agent 底座图标：跟随接管 / 切回底座换图形。
 * 只有当前会话画它（backend 有值）；其余行保持 Codex 式标题左对齐。
 */
const LeadBackendIcon: React.FC<{ backend: ConversationBackend | undefined }> = ({ backend }) => {
  if (!backend) return null;
  return (
    <span
      className={styles.threadLeadIcon}
      data-testid="thread-active-backend"
      data-endpoint={backend}
      role="img"
      aria-label={t('ui.cli-monitor.active-backend', ENDPOINT_NAME[backend])}
    >
      <EndpointIcon backend={backend} size={14} variant="color" decorative />
    </span>
  );
};

/** 行内操作的图标（描边，随文字色） */
const PinIcon = () => <Icon icon={Pin} size={14} />;
const UnpinIcon = () => <Icon icon={PinOff} size={14} />;
const MoreIcon = () => <Icon icon={Ellipsis} size={14} />;

export interface RowActionHandlers {
  /** 置顶 / 取消置顶（改标题在悬停卡片里点标题） */
  onPin?: () => void;
  pinned?: boolean;
  /** 「更多」按钮本身：菜单锚在它下方，再点它关掉菜单 */
  onMore: (anchor: HTMLElement) => void;
}

/**
 * 行尾仅显示置顶 / 更多。悬浮、行内键盘焦点时显示；
 * 删除保留在更多菜单中，沿用原有确认流程。
 */
export const RowActions: React.FC<RowActionHandlers & { kind: 'conv' | 'tab' | 'hist' }> = ({
  onPin,
  pinned,
  onMore,
}) => {
  const pinLabel = pinned ? t('ui.knowledge-local.unpin') : t('ui.cli-monitor.pin-chat');
  return (
    <div
      className={styles.rowActions}
      role="group"
      aria-label={t('ui.cli-monitor.conversation-actions')}
      data-testid="row-actions"
    >
      {onPin && (
        <button
          type="button"
          className={styles.rowBtn}
          aria-label={pinLabel}
          aria-pressed={pinned}
          onClick={onPin}
          data-testid="row-pin"
        >
          {pinned ? <UnpinIcon /> : <PinIcon />}
        </button>
      )}
      <button
        type="button"
        className={styles.rowBtn}
        aria-label={t('ui.cli-monitor.more-actions')}
        aria-haspopup="menu"
        onClick={(e) => onMore(e.currentTarget)}
        data-testid="row-more"
      >
        <MoreIcon />
      </button>
    </div>
  );
};

const ThreadItemImpl: React.FC<{
  c: Meta;
  active: boolean;
  tab?: HarnessTabMeta;
  /** Nomi 对话正在回复（没有标签，状态从 AiChat 的 busyConvos 来） */
  running?: boolean;
  /** Nomi 对话刚跑完一轮、还没点进去看（状态从 AiChat 的 doneConvos 来） */
  done?: boolean;
  /** 最近一轮结束的结果（done / error / stopped） */
  outcome?: ConvoOutcome;
  onOpen: (id: string) => void;
  onCtx: (id: string, e: React.MouseEvent) => void;
  renaming?: boolean;
  onRename?: (id: string, name: string | null) => void;
  /** 行内的置顶 / 取消置顶 */
  onPinToggle?: (id: string) => void;
  onMore?: (id: string, anchor: HTMLElement) => void;
  /** 悬停 / 聚焦：el 为 null 时收起详情卡片 */
  onPeek?: (id: string, el: HTMLElement | null) => void;
  /** 按下拖出分屏 */
  onDragPointerDown?: (id: string, e: React.PointerEvent) => void;
  /**
   * 行尾的端点品牌图标：只在工坊「全部」里给 agent 的会话标出端点；Nomi 是默认，不标。
   * 行首不画图标，所有标题左对齐（Codex 式）。
   */
  showIcon?: boolean;
  /**
   * 当前会话实际使用的 agent 底座：只有当前会话在标题左侧画它的图标，
   * 换底座（接管 / 切回 Nomi）时图标跟着换。
   */
  activeBackend?: ConversationBackend;
  style?: React.CSSProperties;
}> = ({
  c,
  active,
  tab,
  running,
  done,
  outcome,
  onOpen,
  onCtx,
  renaming,
  onRename,
  onPinToggle,
  onMore,
  onPeek,
  onDragPointerDown,
  showIcon = true,
  activeBackend,
  style,
}) => {
  // 语言切换时重渲染：memo 挡住了根组件的更新，这里自己订阅（#140）
  useLocale();
  const dragging = useIsSessionDragging(c.id);
  const cls = `${styles.thread} ${active ? styles.threadActive : ''}`;
  const live = rowLive(tab, running, done, outcome);
  // 当前会话的标题左侧画底座图标（其余行保持 Codex 式标题左对齐）
  const leadBackend = active && activeBackend ? activeBackend : undefined;
  const layout = leadBackend ? 'icon' : 'plain';
  // 当前会话已经在标题左侧画了底座图标，行尾就不再重复标一次
  const endpointMark = showIcon && c.backend !== 'nomi' && !leadBackend;
  // 状态点不占列：压在行首内边距里，只有运行 / 新结果 / 出错时才看得见
  const lead = <span className={styles.dot} data-live={live || undefined} aria-hidden />;
  if (renaming) {
    return (
      <div
        className={cls}
        style={style}
        data-layout={layout}
        data-testid="history-item"
        data-backend={c.backend}
      >
        {lead}
        <LeadBackendIcon backend={leadBackend} />
        <input
          className={styles.renameInput}
          data-testid="conversation-rename-input"
          defaultValue={c.name ? t(c.name) : ''}
          aria-label={t('ui.cli-monitor.rename')}
          maxLength={60}
          autoFocus
          onFocus={(e) => e.currentTarget.select()}
          onBlur={(e) => onRename?.(c.id, e.currentTarget.value.trim() || null)}
          onKeyDown={(e) => {
            e.stopPropagation();
            if (e.key === 'Enter' && !isImeComposing(e.nativeEvent))
              onRename?.(c.id, e.currentTarget.value.trim() || null);
            if (e.key === 'Escape') onRename?.(c.id, null);
          }}
        />
      </div>
    );
  }
  return (
    <div
      className={styles.row}
      style={style}
      data-active={active || undefined}
      data-dragging={dragging || undefined}
      data-testid="conversation-row"
      data-pinned={c.pinnedAt ? true : undefined}
      onMouseEnter={onPeek ? (e) => onPeek(c.id, e.currentTarget) : undefined}
      onMouseLeave={onPeek ? () => onPeek(c.id, null) : undefined}
    >
      <button
        className={cls}
        onPointerDown={onDragPointerDown ? (e) => onDragPointerDown(c.id, e) : undefined}
        onClick={() => {
          onPeek?.(c.id, null);
          void onOpen(c.id);
        }}
        onContextMenu={(e) => {
          onPeek?.(c.id, null);
          onCtx(c.id, e);
        }}
        data-layout={layout}
        data-testid="history-item"
        data-backend={c.backend}
        data-conversation-id={c.id}
      >
        {lead}
        <LeadBackendIcon backend={leadBackend} />
        <span className={styles.threadName}>
          {c.name ? t(c.name) : t('ui.chat-settings.new-chat')}
        </span>
        {/* 不显示时间（悬停卡片里有）；进行中 / 排队 / 完成 / 失败 / 已停止只看行首的状态点，不再重复写字，文字只给读屏 */}
        {(live === 'running' ||
          live === 'queued' ||
          live === 'done' ||
          live === 'error' ||
          live === 'stopped') && (
          <span className={styles.srOnly} data-live={live} data-testid="thread-live">
            {live === 'running'
              ? t('ui.chat-settings.in-progress')
              : live === 'queued'
                ? t('ui.mascot-theme.queued')
                : live === 'error'
                  ? t('ui.chat-settings.error')
                  : live === 'stopped'
                    ? t('ui.chat-settings.stopped')
                    : t('ui.foundation.done')}
          </span>
        )}
        {/* 行尾：置顶标记（置顶的会话排在所在项目最前，没有单独的分组）+ 端点图标；悬停时让位给行内操作 */}
        {endpointMark || c.pinnedAt ? (
          <span className={styles.threadTail}>
            {c.pinnedAt ? (
              <span
                className={styles.threadPin}
                data-testid="thread-pinned"
                title={t('ui.knowledge-local.pinned-state')}
              >
                <Icon icon={Pin} size={12} />
                <span className={styles.srOnly}>{t('ui.knowledge-local.pinned-state')}</span>
              </span>
            ) : null}
            {endpointMark ? (
              <span className={styles.threadEp} data-testid="thread-endpoint" aria-hidden>
                <EndpointIcon backend={c.backend} size={12} variant="color" decorative />
              </span>
            ) : null}
          </span>
        ) : (
          <span />
        )}
      </button>
      {onMore && (
        <RowActions
          kind={c.tabId ? 'tab' : 'conv'}
          onPin={onPinToggle ? () => onPinToggle(c.id) : undefined}
          pinned={Boolean(c.pinnedAt)}
          onMore={(r) => onMore(c.id, r)}
        />
      )}
    </div>
  );
};

/** Memoized: a sidebar rerender only rerenders rows whose props changed. */
export const ThreadItem = React.memo(ThreadItemImpl);

export type VirtualProps = {
  items: Meta[];
  current?: string;
  tabById: Map<string, HarnessTabMeta>;
  /** 正在回复的 Nomi 会话 id（Nomi 对话没有标签，状态只能从这里取） */
  runningIds?: ReadonlySet<string>;
  /** 刚跑完一轮、还没点进去看的 Nomi 会话 id */
  doneIds?: ReadonlySet<string>;
  /** Nomi 会话最近一轮结束状态 */
  outcomes?: Readonly<Record<string, ConvoOutcome>>;
  open: (id: string) => void;
  onCtx: (id: string, e: React.MouseEvent) => void;
  renamingId: string | null;
  onRename: (id: string, name: string | null) => void;
  onPinToggle: (id: string) => void;
  onMore: (id: string, anchor: HTMLElement) => void;
  onPeek?: (id: string, el: HTMLElement | null) => void;
  onDragPointerDown?: (id: string, e: React.PointerEvent) => void;
  showIcon?: boolean;
  /** 当前会话实际使用的 agent 底座（标题左侧图标） */
  activeBackend?: ConversationBackend;
};

/** react-window 2 already memoizes rowComponent (shallow props compare); no extra memo here. */
export const VirtualRow = ({
  index,
  style,
  items,
  current,
  tabById,
  runningIds,
  doneIds,
  outcomes,
  open,
  onCtx,
  renamingId,
  onRename,
  onPinToggle,
  onMore,
  onPeek,
  onDragPointerDown,
  showIcon,
  activeBackend,
  ariaAttributes,
}: RowComponentProps<VirtualProps>) => {
  const c = items[index]!;
  return (
    <div style={style} {...ariaAttributes}>
      <ThreadItem
        c={c}
        active={c.id === current}
        tab={c.tabId ? tabById.get(c.tabId) : undefined}
        running={c.tabId ? undefined : runningIds?.has(c.id)}
        done={c.tabId ? undefined : doneIds?.has(c.id)}
        outcome={c.tabId ? undefined : outcomes?.[c.id]}
        onOpen={open}
        onCtx={onCtx}
        renaming={renamingId === c.id}
        onRename={onRename}
        onPinToggle={onPinToggle}
        onMore={onMore}
        onPeek={onPeek}
        onDragPointerDown={onDragPointerDown}
        showIcon={showIcon}
        activeBackend={activeBackend}
      />
    </div>
  );
};

/**
 * 「本机历史」里的一行（磁盘上的 CLI 会话）：点开在标签里打开；右键 / 「更多」出菜单；
 * 没有重命名，删除 = 把 CLI 的会话记录移到废纸篓。
 */
export const HistoryRow: React.FC<{
  h: HistorySession;
  /** 正在打开这一条 */
  busy: boolean;
  onOpen: () => void;
  /** 在 (x, y) 打开这一行的菜单（右键或「更多」） */
  onMenu: (x: number, y: number, anchor?: HTMLElement) => void;
}> = ({ h, busy, onOpen, onMenu }) => {
  const tag = routeTag(h);
  return (
    <div className={`${styles.row} ${styles.histRow}`} data-testid="history-session-row">
      <button
        type="button"
        className={styles.thread}
        data-testid="history-session-item"
        data-layout="plain"
        data-backend={h.backend}
        data-session-id={h.sessionId}
        data-cwd-missing={h.cwdMissing || undefined}
        aria-busy={busy}
        onClick={onOpen}
        onContextMenu={(e) => {
          e.preventDefault();
          onMenu(e.clientX, e.clientY);
        }}
      >
        <span className={styles.dot} aria-hidden />
        {/* 标签放在标题格里：行是 4 列网格，多一个子元素会把时间挤到第二行 */}
        <span className={styles.histTitle}>
          <span
            className={styles.threadName}
            title={[
              h.title,
              h.cwd,
              ...(h.cwdMissing ? [t('ui.cli-monitor.project-folder-missing')] : []),
              ...historyOrigin(h),
            ]
              .filter(Boolean)
              .join('\n')}
          >
            {h.title}
          </span>
          {tag && (
            <span className={styles.histTag} aria-label={tag} data-testid="history-route-tag">
              {routeInitial(h)}
            </span>
          )}
        </span>
        <span className={styles.threadTail}>
          <span className={styles.threadEp} aria-hidden>
            <EndpointIcon backend={h.backend} size={12} decorative />
          </span>
          <span className={styles.threadTime}>{rel(h.updatedAt)}</span>
        </span>
      </button>
      <RowActions
        kind="hist"
        onMore={(a) => {
          const r = a.getBoundingClientRect();
          onMenu(r.right - 184, r.bottom + 2, a);
        }}
      />
    </div>
  );
};
