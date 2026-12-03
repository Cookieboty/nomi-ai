import React, { createContext, useContext, useEffect, useId, useRef } from 'react';
import { createPortal } from 'react-dom';

import { cx } from './cx';
import { t } from './i18n';
import { useDrawerResize } from './useDrawerResize';
import { useFocusTrap } from './useFocusTrap';

export interface ModalProps {
  open: boolean;
  onClose: () => void;
  title?: React.ReactNode;
  footer?: React.ReactNode;
  /** md 560 / lg 820 / xl 1040（左右两栏的编辑器） */
  size?: 'md' | 'lg' | 'xl';
  /** 点击遮罩关闭（默认 true） */
  closeOnOverlay?: boolean;
  /** 关闭按钮的无障碍名称（默认「关闭」；按钮可见文字固定为「关闭」） */
  closeLabel?: string;
  className?: string;
  bodyClassName?: string;
  /** top：确认 / 输入框这类必须盖在所有浮层（如新手引导）之上的弹窗 */
  layer?: 'default' | 'top';
  children?: React.ReactNode;
  'data-testid'?: string;
  /** 抽屉（drawer）的初始宽度；不传用 DRAWER_W_DEF（560）。由 useDrawerResize 夹到 [MIN, 92vw] */
  drawerWidth?: number;
  /** 拖动结束后持久化宽度（拖动中不调） */
  onDrawerWidthChange?: (width: number) => void;
  /** 抽屉宽度的 localStorage 键（没传 onDrawerWidthChange 时用它记忆宽度）；按抽屉区分 */
  drawerStorageKey?: string;
  /**
   * 抽屉的最大宽度（px）。用来把「向右变宽」封顶在某个区域里：
   * 比如端详情只允许盖住主会话列（workspace-card），不压到左侧会话列表；
   * 会话列表收起后 workspace-card 就是全宽，自然又能拖满。
   */
  drawerMaxWidth?: () => number;
}

/**
 * 宿主模式：让同一个面板既能当弹窗，也能嵌进设置页（inline）或作为右侧抽屉（drawer）。
 * 只作用于最外层 Modal；面板内部的子对话框仍是普通弹窗。
 */
export interface ModalHost {
  mode: 'inline' | 'drawer';
  /** 内嵌时外层已有同名标签 / 标题：面板标题只留给读屏，不再显示 */
  hideTitle?: boolean;
  /** 抽屉头部「在设置中打开」 */
  onOpenSettings?: () => void;
  /** 抽屉头部、「关闭」左侧的额外按钮 */
  actions?: React.ReactNode;
}
export const ModalHostContext = createContext<ModalHost | null>(null);

/** 模态对话框：遮罩点击 / Esc 关闭，role="dialog" + aria-modal，焦点陷阱 + 关闭后焦点归还。 */
export const Modal: React.FC<ModalProps> = ({
  open,
  onClose,
  title,
  footer,
  size = 'md',
  closeOnOverlay = true,
  closeLabel = t('ui.providers-schedule.close'),
  className,
  bodyClassName,
  layer = 'default',
  drawerWidth,
  onDrawerWidthChange,
  drawerStorageKey = 'nomi:drawer-width',
  drawerMaxWidth,
  children,
  'data-testid': testId,
}) => {
  const titleId = useId();
  const host = useContext(ModalHostContext);
  const inline = host?.mode === 'inline';
  const dialogRef = useRef<HTMLDivElement>(null);
  const pointerDownInsideRef = useRef(false);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  // 焦点进入 / Tab 循环 / Esc 关闭最上层 / 关闭后焦点归还
  useFocusTrap(dialogRef, open && !inline, () => closeRef.current());
  /*
   * 抽屉宽度拖拽 + 拖动收起（四条硬规矩见 useDrawerResize 的注释）。
   * ⚠️ 必须在 `if (!open) return null` **之前**调用：open 由 false 变 true 时，
   * 放在 return 之后会让本次渲染比上次多出几个 hook，React 直接抛
   * 「Rendered more hooks than during the previous render」。
   */
  const drawerResize = useDrawerResize({
    onCollapse: onClose,
    initialWidth: drawerWidth,
    persist: onDrawerWidthChange,
    // 没传 persist 时自己存：抽屉关闭会卸载组件，state 会没，
    // 存下来的宽度才能让「下次打开」回到收起前那档（硬规矩 2）。按抽屉区分 key。
    storageKey: drawerStorageKey,
    maxWidth: drawerMaxWidth,
  });
  const prevOpenRef = useRef(open);
  useEffect(() => {
    const reopened = open && !prevOpenRef.current;
    prevOpenRef.current = open;
    if (reopened && host?.mode === 'drawer') drawerResize.restoreOnReopen();
  }, [open, host?.mode, drawerResize.restoreOnReopen]);

  if (!open) return null;
  const body = (
    <ModalHostContext.Provider value={null}>
      <div className={cx('cd-modal__body', bodyClassName)}>{children}</div>
      {footer != null && <div className="cd-modal__footer">{footer}</div>}
    </ModalHostContext.Provider>
  );
  if (inline) {
    return (
      <section
        aria-labelledby={title != null ? titleId : undefined}
        className={cx('cd-modal', 'cd-modal--inline', className)}
        data-testid={testId}
      >
        <div className={cx('cd-modal__header', host.hideTitle && 'cd-modal__header--sr')}>
          <h2 id={titleId} className="cd-modal__title">
            {title}
          </h2>
        </div>
        {body}
      </section>
    );
  }
  const drawer = host?.mode === 'drawer';
  const overlay = (
    <div
      className={cx(
        'cd-modal-overlay',
        drawer && 'cd-modal-overlay--drawer',
        layer === 'top' && 'cd-modal-overlay--top',
      )}
      data-testid={testId ? `${testId}-overlay` : undefined}
      onPointerDown={(e) => {
        pointerDownInsideRef.current = e.target !== e.currentTarget;
      }}
      onClick={(e) => {
        if (!closeOnOverlay) return;
        const fromInside = pointerDownInsideRef.current;
        pointerDownInsideRef.current = false;
        // 若 pointerdown 从弹窗/手柄发起并拖到遮罩松手，不误关闭抽屉；同时兼容直接 click(overlay)
        if (!fromInside && e.target === e.currentTarget) onClose();
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={title != null ? titleId : undefined}
        className={cx(
          'cd-modal',
          size === 'lg' && 'cd-modal--lg',
          size === 'xl' && 'cd-modal--xl',
          drawer && 'cd-modal--drawer',
          className,
        )}
        style={drawer ? { width: drawerResize.width } : undefined}
        data-resizing={drawer && drawerResize.resizing ? 'true' : undefined}
        data-collapse-armed={drawer && drawerResize.armed ? 'true' : undefined}
        onClick={(e) => e.stopPropagation()}
        data-testid={testId}
      >
        {drawer && (
          <div
            className="cd-modal__resize"
            role="separator"
            aria-orientation="vertical"
            aria-label={t('ui.providers-schedule.drag-to-resize-drawer')}
            data-testid={testId ? `${testId}-resize` : 'cd-modal-resize'}
            onPointerDown={drawerResize.onPointerDown}
            onDoubleClick={drawerResize.onDoubleClick}
          />
        )}
        <div className="cd-modal__header">
          <h2 id={titleId} className="cd-modal__title">
            {title}
          </h2>
          {drawer && host?.onOpenSettings && (
            <button
              type="button"
              className="cd-btn cd-btn--ghost cd-btn--sm"
              onClick={host.onOpenSettings}
              data-testid="open-in-settings"
            >
              {t('ui.mascot-theme.open-in-settings')}
            </button>
          )}
          {drawer && host?.actions}
          <button
            type="button"
            className="cd-btn cd-btn--ghost cd-btn--sm cd-modal__close"
            aria-label={closeLabel}
            onClick={onClose}
          >
            {t('ui.providers-schedule.close')}
          </button>
        </div>
        {body}
      </div>
    </div>
  );
  // 挂到 body：弹窗可能开在消息区等有自己层叠上下文的容器里（如对话里点开大图），
  // 不挂出去会被输入栏等兄弟元素盖住。遮罩本来就是 fixed，位置不变；React 上下文照常穿过 portal
  return typeof document === 'undefined' ? overlay : createPortal(overlay, document.body);
};

export const Dialog = Modal;
