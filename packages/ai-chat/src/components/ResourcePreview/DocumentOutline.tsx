import { Icon, t } from '@nomi-ai/ui';
import { IconLayoutSidebarLeftCollapse as PanelLeftClose } from '@tabler/icons-react';
import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';

import { startSplitDrag } from '../../utils/splitDrag';

import styles from './ResourcePreview.module.css';

export interface DocumentHeading {
  id: string;
  text: string;
  level: number;
}
/** 拖到比这个还窄就收起文档目录（与右侧文件目录栏同一阈值） */
const COLLAPSE_W = 96;
/** A reversible outline rail. The resize handle always remains inside the pane. */
export function DocumentOutline({
  headings,
  active,
  open,
  onOpen,
  width = 256,
  onWidth,
  onPick,
}: {
  headings: DocumentHeading[];
  active: string;
  open: boolean;
  onOpen: (open: boolean) => void;
  width?: number;
  onWidth?: (width: number) => void;
  onPick: (id: string) => void;
}) {
  const root = useRef<HTMLDivElement>(null);
  const nav = useRef<HTMLElement>(null);
  const stop = useRef<(() => void) | undefined>(undefined);
  const remembered = useRef(width);
  const [localWidth, setLocalWidth] = useState(width);
  const [dragging, setDragging] = useState(false);
  /** 拖动中最后一帧的宽度：松手时用它判断是收起还是记住这个宽度 */
  const dragWidth = useRef(width);
  useEffect(() => () => stop.current?.(), []);
  useLayoutEffect(() => {
    const list = nav.current;
    const item = list?.querySelector<HTMLElement>('[aria-current="location"]');
    if (!list || !item) return;
    const bounds = list.getBoundingClientRect();
    const target = item.getBoundingClientRect();
    // Scroll only this rail, and only when the active item is clipped. No focus stealing.
    if (target.top < bounds.top) list.scrollTop += target.top - bounds.top;
    else if (target.bottom > bounds.bottom) list.scrollTop += target.bottom - bounds.bottom;
  }, [active, open, headings]);
  const maxWidth = () =>
    Math.max(160, Math.min(480, (root.current?.parentElement?.clientWidth || 960) - 180));
  const resize = (next: number) => {
    if (next < COLLAPSE_W) {
      onOpen(false);
      return;
    }
    const value = Math.max(160, Math.min(maxWidth(), next));
    remembered.current = value;
    setLocalWidth(value);
    onWidth?.(value);
    onOpen(true);
  };
  /**
   * 拖动中的一帧：允许一路压到 0（看着就是缩进去了），**不在拖动过程中收起**。
   * 拖动中收起会把这整个组件卸载，而卸载会把进行中的拖拽当成取消并弹回来，
   * 看起来就是「拖到快要收起来时又自己展开」。是否收起放到松手时决定。
   */
  const dragResize = (next: number) => {
    const value = Math.max(0, Math.min(maxWidth(), next));
    dragWidth.current = value;
    setLocalWidth(value);
  };
  const toggle = () => {
    stop.current?.();
    if (!open) {
      const next = Math.min(maxWidth(), remembered.current);
      setLocalWidth(next);
      onWidth?.(next);
    }
    onOpen(!open);
  };
  // 收起后完全隐藏：连左侧那条只有按钮的窄条也不留（改由操作区的「文档目录」按钮开合）。
  // 拖动中仍保持挂载，否则拖拽会被当成取消。
  if (!open && !dragging) return null;
  return (
    <div
      ref={root}
      className={`${styles.outlinePane} ${dragging ? styles.outlineDragging : ''}`}
      data-testid="preview-outline-pane"
      style={{ width: localWidth }}
    >
      <div className={styles.outlineHead}>
        <strong>{t('ui.session-workspace.preview-outline')}</strong>
        <button
          type="button"
          onClick={toggle}
          aria-expanded
          aria-label={t('ui.session-workspace.preview-hide-outline')}
          data-testid="preview-outline-toggle"
        >
          <Icon icon={PanelLeftClose} size={16} />
        </button>
      </div>
      {
        <nav
          ref={nav}
          className={styles.outline}
          aria-label={t('ui.session-workspace.preview-outline')}
          data-testid="preview-outline"
        >
          {!headings.length && <p>{t('ui.session-workspace.preview-no-headings')}</p>}
          {headings.map((heading) => (
            <button
              key={heading.id}
              type="button"
              data-active={active === heading.id || undefined}
              aria-current={active === heading.id ? 'location' : undefined}
              style={{
                paddingInlineStart: `calc(var(--cd-space-3) + ${heading.level - 1} * var(--cd-space-3))`,
              }}
              onClick={() => onPick(heading.id)}
            >
              <span>{heading.text}</span>
            </button>
          ))}
        </nav>
      }
      <div
        role="separator"
        aria-label={t('ui.session-workspace.preview-outline-resize')}
        aria-orientation="vertical"
        aria-valuemin={40}
        aria-valuemax={480}
        aria-valuenow={Math.round(localWidth)}
        tabIndex={0}
        className={styles.outlineSplitter}
        data-testid="preview-outline-splitter"
        onKeyDown={(event) => {
          if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
          event.preventDefault();
          if (event.key === 'Home') {
            onOpen(false);
            return;
          }
          if (event.key === 'End') {
            resize(maxWidth());
            return;
          }
          resize((open ? localWidth : 120) + (event.key === 'ArrowRight' ? 32 : -32));
        }}
        onPointerDown={(event) => {
          if (event.button !== 0) return;
          const bounds = root.current?.getBoundingClientRect();
          if (!bounds) return;
          event.preventDefault();
          stop.current?.();
          const before = localWidth,
            wasOpen = open,
            oldRemembered = remembered.current;
          dragWidth.current = localWidth;
          setDragging(true);
          stop.current = startSplitDrag({
            el: event.currentTarget,
            pointerId: event.pointerId,
            onMove: (ev) => dragResize(ev.clientX - bounds.left),
            onEnd: (cancelled) => {
              stop.current = undefined;
              setDragging(false);
              if (cancelled) {
                remembered.current = oldRemembered;
                setLocalWidth(before);
                onWidth?.(before);
                onOpen(wasOpen);
                return;
              }
              const final = dragWidth.current;
              if (final < COLLAPSE_W) {
                // 拖得很窄：完全收起（不写宽度，下次展开还是收起前那个宽度）
                setLocalWidth(before);
                onOpen(false);
                return;
              }
              // 停在最小与最大之间：比 160 还窄就回弹到 160，与记住的宽度一致
              const settled = Math.max(160, Math.min(maxWidth(), final));
              remembered.current = settled;
              setLocalWidth(settled);
              onWidth?.(settled);
              onOpen(true);
            },
          });
        }}
      />
    </div>
  );
}
