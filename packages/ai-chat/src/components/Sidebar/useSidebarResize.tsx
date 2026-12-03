import { t } from '@nomi-ai/ui';
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';

import { useRestoreOnReopen } from '../../hooks/useRestoreOnReopen';
import {
  clampSidebarWidth,
  persistSidebarWidth,
  readSidebarWidth,
  SIDEBAR_WIDTH_DEFAULT,
  SIDEBAR_WIDTH_MAX,
  SIDEBAR_WIDTH_MIN,
} from '../../utils/sidebarWidth';
import { startSplitDrag } from '../../utils/splitDrag';

import styles from './index.module.css';

/**
 * 往左拖得比这还窄，松手就把会话栏整个收起。
 *
 * 取最小宽度（200）而不是一个更小的数（曾经是 132）：
 * 拖到 132~200 之间松手时，既不够“拖到底”收起、又会被 clampSidebarWidth 拉回 200，
 * 看起来就是「回弹一下、再接着拖才隐藏」。拖到比正常最小宽度还窄，本来就只有“收起”一个合理结果。
 */
export const SIDEBAR_COLLAPSE_W = SIDEBAR_WIDTH_MIN;

/**
 * 会话面板宽度的拖动手柄。宽度写到根元素的 --sidebar-panel-w-user：App.css 在 .ai-chat-app 上按窗口宽度封顶
 * 成 --sidebar-panel-w，面板用它、四栏最小宽度也按它扣，窄窗口里侧栏拖宽了也不会把右边各栏挤出屏幕。
 *
 * 传了 onCollapse：左边缘往左拖到比最小宽度还窄（< SIDEBAR_COLLAPSE_W）松手就把整列收起，
 * 与顶栏小房子同一个状态。
 */
export function useSidebarResize(enabled: boolean, onCollapse?: () => void) {
  const [width, setWidth] = useState(readSidebarWidth);
  const [dragging, setDragging] = useState(false);
  const stop = useRef<(() => void) | undefined>(undefined);
  /**
   * 收起前的正常宽度。收起时**不**把它写回 width：
   * 先 setWidth(initialWidth) 再收起，面板会在 220ms 的退场动画里先弹回全宽再滑走（就是「回弹再隐藏」）。
   * 让宽度保持拖到的窄值直接滑出去，下次展开时再靠这里恢复。
   */
  const remembered = useRef(width >= SIDEBAR_WIDTH_MIN ? width : readSidebarWidth());
  useLayoutEffect(() => {
    const root = document.documentElement.style;
    root.setProperty('--sidebar-panel-w-user', `${width}px`);
    return () => {
      root.removeProperty('--sidebar-panel-w-user');
    };
  }, [width]);
  useEffect(() => {
    if (!enabled) stop.current?.();
    return () => stop.current?.();
  }, [enabled]);
  // 收起后再展开：把被压窄的宽度恢复成收起前的值（标准见 hooks/useRestoreOnReopen）。
  // 收起期间它只是滑出动画的起点，绝不还原——否则就是「先弹回全宽再滑走」。
  useRestoreOnReopen(
    enabled,
    useCallback(() => setWidth(remembered.current), []),
  );

  const commit = (next: number) => {
    stop.current?.();
    const value = clampSidebarWidth(next);
    remembered.current = value;
    setWidth(value);
    persistSidebarWidth(value);
  };

  return {
    width,
    splitter: enabled ? (
      <div
        className={`${styles.resizeHandle} ${dragging ? styles.resizing : ''}`}
        data-testid="sidebar-resize-handle"
        role="separator"
        aria-label={t('ui.chat-settings.resize-sidebar')}
        aria-orientation="vertical"
        aria-valuemin={SIDEBAR_WIDTH_MIN}
        aria-valuemax={SIDEBAR_WIDTH_MAX}
        aria-valuenow={width}
        tabIndex={0}
        onLostPointerCapture={() => stop.current?.()}
        onDoubleClick={() => commit(SIDEBAR_WIDTH_DEFAULT)}
        onKeyDown={(event) => {
          // Home / 向左拖到底：直接收起会话栏（与文件目录栏的收起手势一致）
          if (event.key === 'Home' && onCollapse) {
            event.preventDefault();
            onCollapse();
            return;
          }
          const widths: Record<string, number> = {
            ArrowLeft: width - 10,
            ArrowRight: width + 10,
            Home: SIDEBAR_WIDTH_MIN,
            End: SIDEBAR_WIDTH_MAX,
          };
          const next = widths[event.key];
          if (next === undefined) return;
          event.preventDefault();
          commit(next);
        }}
        onPointerDown={(event) => {
          if (event.button !== 0 || stop.current) return;
          event.preventDefault();
          const initialWidth = width;
          const startX = event.clientX;
          const pointerId = event.pointerId;
          let currentWidth = width;
          const cursor = document.body.style.cursor;
          const userSelect = document.body.style.userSelect;
          document.body.style.cursor = 'col-resize';
          document.body.style.userSelect = 'none';
          setDragging(true);
          const cancel = () => stop.current?.();
          const onKey = (ev: KeyboardEvent) => {
            if (ev.key === 'Escape') {
              ev.preventDefault();
              cancel();
            }
          };
          window.addEventListener('blur', cancel);
          window.addEventListener('keydown', onKey);
          stop.current = startSplitDrag({
            el: event.currentTarget,
            pointerId,
            onMove: (ev) => {
              if (ev.pointerId !== pointerId) return;
              const raw = initialWidth + ev.clientX - startX;
              // 能收起时允许一路压到 0（视觉上整列收进去），松手再决定是收起还是回弹；
              // 不能收起（没给 onCollapse）就照旧钳在最小宽度。
              currentWidth = onCollapse
                ? Math.max(0, Math.min(SIDEBAR_WIDTH_MAX, raw))
                : clampSidebarWidth(raw);
              setWidth(currentWidth);
            },
            onEnd: (cancelled) => {
              stop.current = undefined;
              window.removeEventListener('blur', cancel);
              window.removeEventListener('keydown', onKey);
              document.body.style.cursor = cursor;
              document.body.style.userSelect = userSelect;
              setDragging(false);
              if (cancelled) {
                setWidth(initialWidth);
                return;
              }
              if (onCollapse && currentWidth < SIDEBAR_COLLAPSE_W) {
                // 拖到底：直接收起整列。**不**改 width——保持拖到的窄值让面板按自己的宽度滑出去，
                // 先还原成全宽再收起就是「回弹再隐藏」。宽度在下次展开时由 remembered 恢复。
                // （SIDEBAR_COLLAPSE_W === SIDEBAR_WIDTH_MIN，所以下面 clamp 那一支不会出现回弹死区）
                onCollapse();
                return;
              }
              const settled = clampSidebarWidth(currentWidth);
              remembered.current = settled;
              setWidth(settled);
              persistSidebarWidth(settled);
            },
          });
        }}
      />
    ) : null,
  };
}
