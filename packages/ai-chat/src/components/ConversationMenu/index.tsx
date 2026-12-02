/**
 * 唯一的对话右键菜单：侧栏条目与顶部标签共用。
 * 重命名 / 分叉为新对话 / 分叉到其他端 /（CLI 标签）关闭标签 / 关闭左右标签 / 删除对话。
 * 归档 = Nomi 对话不在侧栏显示（设置里可找回）；关闭 = 仅关掉标签，CLI 会话仍在磁盘，可从历史重新打开；删除 = 永久移除 Nomi 对话，
 * CLI 会话（标签或本机历史）则把 CLI 的会话记录移到系统废纸篓。
 */
import { t } from '@nomi-ai/ui';
import React, { useEffect, useRef } from 'react';

import { formatCombo, useShortcutBindings } from '../../services/shortcuts';
import { TranscriptViewSection } from '../TranscriptViewMenu';

import styles from './index.module.css';

export interface ConversationMenuProps {
  x: number;
  y: number;
  /** 该对话是否对应一个 CLI 标签 */
  isTab: boolean;
  /** 磁盘历史会话没有重命名 / 分叉，只给 onOpen 与 onDelete */
  onOpen?: () => void;
  onRename?: () => void;
  /** 置顶 / 取消置顶（pinned 为当前状态） */
  onPin?: () => void;
  pinned?: boolean;
  onFork?: () => void;
  onExport?: () => void;
  onClose?: () => void;
  onCloseLeft?: () => void;
  onCloseRight?: () => void;
  /** Nomi 对话：归档（不在侧栏显示，可在设置里找回）；有归档时「删除」写成「永久删除」 */
  onArchive?: () => void;
  onDelete?: () => void;
  /** 「向右打开」：主区右侧的面板打开这个会话，左侧保持不动（没会话面板时不给） */
  onOpenToSide?: () => void;
  /** 仅标题菜单传入；侧栏右键菜单保持轻量。 */
  sessionKey?: string;
  onDismiss: () => void;
  /** 正在收起：放淡出动画（usePresence） */
  closing?: boolean;
  /** 打开菜单的按钮：在它上面按下不算点外面（由按钮自己切换开关，避免先关又被点开） */
  anchor?: React.RefObject<HTMLElement | null> | HTMLElement | null;
}

export const ConversationMenu: React.FC<ConversationMenuProps> = ({
  x,
  y,
  isTab,
  onOpen,
  onRename,
  onPin,
  pinned,
  onFork,
  onExport,
  onClose,
  onCloseLeft,
  onCloseRight,
  onArchive,
  onDelete,
  onOpenToSide,
  onDismiss,
  sessionKey,
  closing,
  anchor,
}) => {
  const ref = useRef<HTMLDivElement>(null);
  const bindings = useShortcutBindings();

  // 打开时把焦点给第一项（只在挂载时；父组件重渲染不再抢焦点）
  useEffect(() => {
    ref.current?.querySelector<HTMLButtonElement>('button:not(:disabled)')?.focus();
  }, []);

  useEffect(() => {
    // 收起中（放淡出动画）：不再抢焦点、不再监听，焦点留给接下来的操作（如重命名输入框）
    if (closing) return;
    const down = (e: MouseEvent) => {
      const target = e.target as Node;
      const anchorEl = anchor && 'current' in anchor ? anchor.current : anchor;
      if (ref.current?.contains(target) || anchorEl?.contains(target)) return;
      onDismiss();
    };
    window.addEventListener('mousedown', down);
    window.addEventListener('blur', onDismiss);
    return () => {
      window.removeEventListener('mousedown', down);
      window.removeEventListener('blur', onDismiss);
    };
  }, [onDismiss, closing, anchor]);

  const dismiss = (restoreFocus = false) => {
    onDismiss();
    if (restoreFocus) {
      const anchorEl = anchor && 'current' in anchor ? anchor.current : anchor;
      anchorEl?.focus();
    }
  };

  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') {
      dismiss(true);
      e.stopPropagation();
      return;
    }
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    const items = Array.from(
      ref.current?.querySelectorAll<HTMLButtonElement>(
        '[role=menuitem]:not(:disabled), [role=menuitemradio]:not(:disabled)',
      ) ?? [],
    );
    if (!items.length) return;
    const i = items.indexOf(document.activeElement as HTMLButtonElement);
    items[(i + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length]?.focus();
    e.preventDefault();
  };

  const act = (fn?: () => void) => () => {
    onDismiss();
    fn?.();
  };

  // 贴边时往里收一点，避免菜单被窗口裁掉
  const left = Math.max(4, Math.min(x, window.innerWidth - 210));
  const baseMenuHeight = sessionKey
    ? 470
    : onCloseLeft || onCloseRight
      ? 360
      : onOpenToSide
        ? 300
        : 260;
  const menuHeight = baseMenuHeight + (onExport ? 36 : 0);
  const top = Math.max(4, Math.min(y, window.innerHeight - menuHeight));

  return (
    <div
      ref={ref}
      role="menu"
      aria-label={t('ui.cli-monitor.conversation-actions')}
      className={`${styles.menu} cd-motion-pop`}
      data-closing={closing || undefined}
      style={{ left, top }}
      data-testid="conversation-context-menu"
      onKeyDown={onKey}
    >
      {onOpen && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onOpen)}
          data-testid="conversation-open"
        >
          {t('ui.cli-monitor.open-in-a-tab')}
        </button>
      )}
      {onOpenToSide && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onOpenToSide)}
          data-testid="conversation-open-to-side"
        >
          {t('ui.session-panes.open-to-the-side')}
        </button>
      )}
      {onRename && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onRename)}
          data-testid="conversation-rename"
        >
          {t('ui.cli-monitor.rename')}
          {isTab && <span className={styles.key}>{formatCombo(bindings.renameTab)}</span>}
        </button>
      )}
      {onPin && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onPin)}
          data-testid="conversation-pin"
        >
          {pinned ? t('ui.knowledge-local.unpin') : t('ui.cli-monitor.pin-chat')}
        </button>
      )}
      {onFork && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onFork)}
          data-testid="fork-same"
        >
          {t('ui.cli-monitor.fork-dialog-title')}
        </button>
      )}
      {onExport && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onExport)}
          data-testid="conversation-export"
        >
          {t('ui.cli-monitor.export-conversation')}
        </button>
      )}
      {sessionKey && (
        <>
          <div className={styles.sep} role="separator" />
          <TranscriptViewSection sessionKey={sessionKey} onDone={dismiss} />
        </>
      )}
      {(onClose || onArchive || onDelete) && <div className={styles.sep} role="separator" />}
      {onClose && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onClose)}
          data-testid="conversation-close"
        >
          {t('ui.mascot-theme.close-tab-action')}
          <span className={styles.key}>{formatCombo(bindings.closeTab)}</span>
        </button>
      )}
      {onCloseLeft && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onCloseLeft)}
          data-testid="conversation-close-left"
        >
          {t('ui.mascot-theme.close-tabs-to-the-left')}
        </button>
      )}
      {onCloseRight && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onCloseRight)}
          data-testid="conversation-close-right"
        >
          {t('ui.mascot-theme.close-tabs-to-the-right')}
        </button>
      )}
      {onArchive && (
        <button
          type="button"
          role="menuitem"
          className={styles.item}
          onClick={act(onArchive)}
          data-testid="conversation-archive"
        >
          {t('ui.cli-monitor.archive-chat')}
        </button>
      )}
      {onDelete && (
        <button
          type="button"
          role="menuitem"
          className={`${styles.item} ${styles.danger}`}
          onClick={act(onDelete)}
          data-testid="conversation-delete"
        >
          {onArchive ? t('ui.cli-monitor.delete-permanently') : t('ui.cli-monitor.delete-chat')}
        </button>
      )}
    </div>
  );
};
