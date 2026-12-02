/**
 * 两条可拖动的分割线：对话列 | 中栏，对话区 | 右栏（改动 · 文件）。拖动时实时改宽度，松手记住，Esc 取消，双击复位。
 */
import type React from 'react';
import { useCallback, useRef, useState } from 'react';

import {
  FILES_RAIL_W_COLLAPSE,
  FILES_RAIL_W_DEFAULT,
  FILES_RAIL_W_KEY,
  FILES_RAIL_W_MAX,
  FILES_RAIL_W_MIN,
  readFilesRailWidth,
} from '../services/filesRailPrefs';
import {
  CHAT_COL_MAXIMIZE_NEAR_EDGE_PX,
  CHAT_COL_RATIO_COVER_SNAP,
  CHAT_COL_RATIO_COVERED,
  CHAT_COL_RATIO_DEFAULT,
  CHAT_COL_RATIO_MAX,
  CHAT_COL_RATIO_MIN,
  clampChatColumnRatio,
  persistChatColumnRatio,
  readChatColumnRatio,
} from '../utils/chatColumnWidth';
import { startSplitDrag } from '../utils/splitDrag';

export interface SplitWidth {
  width: number;
  /** 第二参数给「收起」回调：拖到 min 以下继续压到底时，松手就调它把这一栏直接藏掉 */
  onPointerDown: (e: React.PointerEvent<HTMLDivElement>, onCollapse?: () => void) => void;
  onDoubleClick: () => void;
  /**
   * 收起（拖到隐藏）之后再展开时，把宽度回到收起前的值。
   * 收起过程中**不**还原宽度，否则滑出动画一开始会先弹回全宽再消失。
   * 可选：只读的测试桩 / 外部传入的分栏对象可以不带它。
   */
  restore?: () => void;
}

export interface SplitRatio {
  ratio: number;
  onPointerDown: (e: React.PointerEvent<HTMLDivElement>) => void;
  onDoubleClick: () => void;
}

/** 目录栏隐藏时的滑出动画时长（与 SideWorkspace 里 usePresence 的 190ms 对齐，多留一点余量） */
const RAIL_HIDE_ANIM_MS = 220;

const persistRail = (w: number) => {
  try {
    localStorage.setItem(FILES_RAIL_W_KEY, String(w));
  } catch {
    /* ignore */
  }
};

function useSplit(opts: {
  read: () => number;
  persist: (w: number) => void;
  min: number;
  max: number;
  def: number;
  /** 右栏在右边：往左拖变宽 */
  fromRight?: boolean;
  /** 窄屏下当前列被 flex 压缩时，以实际渲染宽度作为拖拽起点 */
  measureActual?: (splitter: HTMLDivElement) => number | undefined;
  /**
   * 支持「拖到最小继续压就收起」：传了值才生效。拖动中可以压到 0（视觉上这一栏一路收窄到没），
   * 松手时若窄于这个宽度就回调 onCollapse 把栏藏掉。
   */
  collapseBelow?: number;
}): SplitWidth {
  const [width, setWidth] = useState(opts.read);
  // 收起前的正常宽度：收起动画期间不还原（否则会先弹回全宽再滑走），只在下次展开时用 restore() 回来
  const remembered = useRef(width >= opts.min ? width : opts.read());
  const restore = useCallback(() => {
    setWidth(remembered.current);
  }, []);
  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>, onCollapse?: () => void) => {
    e.preventDefault();
    const startX = e.clientX;
    // 起点宽度：万一 width 还留着收起时的窄值，就按记住的正常宽度算
    const savedW = width >= opts.min ? width : remembered.current;
    remembered.current = savedW;
    const actual = opts.measureActual?.(e.currentTarget);
    const startW = actual && actual > 0 && actual < savedW ? Math.round(actual) : savedW;
    // 有收起回调时允许压到 0；没有就照旧钳在 min（普通分栏）
    const canCollapse = !!(onCollapse && opts.collapseBelow);
    const floor = canCollapse ? 0 : opts.min;
    let collapsing = false;
    startSplitDrag({
      el: e.currentTarget,
      pointerId: e.pointerId,
      onMove: (ev) => {
        const dx = opts.fromRight ? startX - ev.clientX : ev.clientX - startX;
        const next = Math.min(opts.max, Math.max(floor, startW + dx));
        // 拖动中实时判断：窄于收起阈值就标记，松手时直接藏掉
        collapsing = canCollapse && next < (opts.collapseBelow as number);
        setWidth(next);
      },
      onEnd: (cancelled) => {
        if (cancelled) {
          setWidth(savedW);
          return;
        }
        if (collapsing && onCollapse) {
          // 不 setWidth(savedW)：保留当前（已经很窄的）宽度，让这一栏按自己的宽度滑出去。
          // 先还原成全宽再隐藏，就是「消失前是一次向左展开」的那个跳变。
          onCollapse();
          // 等滑出动画走完再把宽度还原：这时这一栏已不在画面上，不会看到跳变；
          // 万一调用方没真的隐藏（比如没打开文件时目录树常驻），也不会停在一条细缝上。
          window.setTimeout(() => setWidth(remembered.current), RAIL_HIDE_ANIM_MS);
          return;
        }
        setWidth((w) => {
          // 停在 min 与 max 之间：拖到比最小宽度还窄但没窄到收起时，回弹到最小宽度（与记住的宽度一致）
          const settled = Math.min(opts.max, Math.max(opts.min, w));
          opts.persist(settled);
          remembered.current = settled;
          return settled;
        });
      },
    });
  };
  const onDoubleClick = () => {
    setWidth(opts.def);
    remembered.current = opts.def;
    opts.persist(opts.def);
  };
  return { width, onPointerDown, onDoubleClick, restore };
}

function useChatColumnSplit(onCovered?: () => void): SplitRatio {
  const [ratio, setRatio] = useState(() => {
    const r = readChatColumnRatio();
    // 「覆盖」（0）是旧行为：对话列变成浮窗压在文件区上。现在拖到最左改为把文件区切全屏，
    // 读到 0 就回到默认分栏 —— 「打开侧边」不会一上来就把主会话盖掉。
    return r <= 0 ? CHAT_COL_RATIO_DEFAULT : r;
  });
  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    const host = e.currentTarget.parentElement;
    if (!host) return;
    const hostW = host.getBoundingClientRect().width;
    if (hostW <= 0) return;
    e.preventDefault();
    const avail = Math.max(1, hostW - 1);
    // 对话列包在 .session-panes 里（与文件区并列的是这一层）：按它的宽度与最小宽度算比例
    const chatEl = host.querySelector<HTMLElement>(':scope > [data-testid="session-panes"]');
    const wsEl = host.querySelector<HTMLElement>(':scope > [data-testid="side-workspace"]');
    const parseMin = (el: HTMLElement | null) => {
      if (!el) return 0;
      const n = parseFloat(getComputedStyle(el).minWidth);
      return Number.isFinite(n) && n > 0 ? n : 0;
    };
    const chatMin = parseMin(chatEl);
    const sideMin = parseMin(wsEl);
    const minR = Math.max(CHAT_COL_RATIO_MIN, Math.min(0.5, chatMin / avail));
    const maxR = Math.min(CHAT_COL_RATIO_MAX, Math.max(0.5, 1 - sideMin / avail));
    const savedRatio = ratio;
    const actualChatW = chatEl?.getBoundingClientRect().width ?? 0;
    // 「覆盖」状态下对话列是浮窗（宽度与分割线无关）：起点按 0 算，分割线就在最左，向右拖才展开
    const covered = savedRatio <= 0;
    const startRatio = covered
      ? 0
      : actualChatW > 0
        ? clampChatColumnRatio(actualChatW / avail)
        : savedRatio;
    const startX = e.clientX;
    let current = covered ? CHAT_COL_RATIO_COVERED : startRatio;
    let moved = false;
    // 拖到最左：不再无限把主会话压窄。以前一越过对话列最小宽度就当场铺满（触发太早，手还没拉到底），
    // 现在要真正拉回左边缘（距左 ≤ CHAT_COL_MAXIMIZE_NEAR_EDGE_PX）才当场把文件区铺满；
    // 中间那段对话列已经停在最小宽度，靠分隔条亮起来提示「再往左就全屏」。
    const coverLine = onCovered
      ? Math.min(minR, CHAT_COL_MAXIMIZE_NEAR_EDGE_PX / avail)
      : CHAT_COL_RATIO_COVER_SNAP;
    let coveredHit = false;
    let fired = false;
    const fire = () => {
      if (fired) return;
      fired = true;
      coveredHit = true;
      delete host.dataset.coverArmed;
      // 全屏与对话列宽度无关：比例立刻回到拖动前的值，免得记下一个被压窄的分栏
      setRatio(savedRatio);
      onCovered?.();
    };
    /** 按当前指针位置落一帧；拉到贴近左边缘（coverLine）就把文件区铺满 */
    const apply = (clientX: number) => {
      if (fired) return;
      const dx = clientX - startX;
      if (!moved && Math.abs(dx) < 1) return;
      moved = true;
      const next = startRatio + dx / avail;
      if (next <= coverLine) {
        if (onCovered) {
          host.dataset.coverArmed = 'true';
          fire();
          return;
        }
        // 没有调用方（旧行为）：吸附成覆盖
        host.dataset.coverArmed = 'true';
        coveredHit = true;
        current = CHAT_COL_RATIO_COVERED;
        setRatio(current);
        return;
      }
      // 已经拉到对话列最小宽度、但还没到铺满线：亮着分隔条，提示再往左就全屏
      if (onCovered && next <= minR) {
        host.dataset.coverArmed = 'true';
      } else {
        delete host.dataset.coverArmed;
      }
      const clamped = Math.min(maxR, Math.max(minR, next));
      const rounded = Math.round(clamped * 10000) / 10000;
      if (rounded === current) return;
      current = rounded;
      setRatio(current);
    };
    let raf = 0;
    let pendingX: number | null = null;
    startSplitDrag({
      el: e.currentTarget,
      pointerId: e.pointerId,
      // 每帧最多算一次：pointermove 在触控板 / 高刷屏上比刷新率还密，
      // 逐条 setRatio 会让主会话整段重排（消息多时就是“很卡”）。
      onMove: (ev) => {
        pendingX = ev.clientX;
        if (raf) return;
        const run = () => {
          raf = 0;
          if (pendingX !== null) apply(pendingX);
        };
        raf = typeof requestAnimationFrame === 'function' ? requestAnimationFrame(run) : 0;
        if (!raf) run();
      },
      onEnd: (cancelled) => {
        delete host.dataset.coverArmed;
        // 松手前还压着的那一帧先落定，否则末尾几像素会丢
        if (!cancelled && !fired && pendingX !== null) apply(pendingX);
        if (raf) {
          cancelAnimationFrame(raf);
          raf = 0;
        }
        pendingX = null;
        if (cancelled) {
          if (!fired) setRatio(savedRatio);
          return;
        }
        if (coveredHit) {
          // 已经铺满（或旧行为的覆盖态）：不要再写一个被压窄的比例进设置
          if (!fired) {
            setRatio(savedRatio);
            onCovered?.();
          }
          return;
        }
        if (moved) persistChatColumnRatio(current);
      },
    });
  };
  const onDoubleClick = () => {
    setRatio(CHAT_COL_RATIO_DEFAULT);
    persistChatColumnRatio(CHAT_COL_RATIO_DEFAULT);
  };
  return { ratio, onPointerDown, onDoubleClick };
}

export function useSplitWidths(opts?: {
  /** 分栏拖到最左（文件区要吃满主区）：切到文件全屏，而不是把对话列压成浮窗 */
  onSideMaximize?: () => void;
}): { filesRail: SplitWidth; chatColumn: SplitRatio } {
  const filesRail = useSplit({
    read: readFilesRailWidth,
    persist: persistRail,
    min: FILES_RAIL_W_MIN,
    max: FILES_RAIL_W_MAX,
    def: FILES_RAIL_W_DEFAULT,
    fromRight: true,
    measureActual: (el) => el.nextElementSibling?.getBoundingClientRect().width,
    // 往右拖到比最小宽度还窄就收起目录：一路压到底松手即隐藏（下一次展开还是原来的宽度）
    collapseBelow: FILES_RAIL_W_COLLAPSE,
  });
  const chatColumn = useChatColumnSplit(opts?.onSideMaximize);
  return { filesRail, chatColumn };
}
