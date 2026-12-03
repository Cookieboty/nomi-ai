import { useCallback, useEffect, useRef, useState } from 'react';

import { startSplitDrag } from './splitDrag';

/**
 * 右侧详情抽屉（drawer）的宽度拖拽 + 拖动收起。
 *
 * **严格沿用《侧边栏拖动收起标准.md》的四条硬规矩**（与文档目录 / 会话侧栏 /
 * 文件列表 / 旁栏 / 侧边工作区同一套，底层就是同一个 startSplitDrag）：
 *
 * 1. **收起过程中绝不还原宽度** —— 手一松就 onClose，不 setWidth。
 *    「先还原成全宽再滑出去」就是用户说的「消失前先弹开一下」。
 * 2. **还原只发生在「收起 → 展开」那一次** —— 见 restoreOnReopen()。
 * 3. **拖动中不卸载面板** —— 拖动全程 open 都是 true，只在松手时才 onClose。
 * 4. **收起阈值等于最小宽度** —— 拖到比 MIN 还窄就收起，不留「既不能停、也不收起」的死区。
 *
 * 为什么不用 `useEffect` 监听宽度做还原（那个反面写法踩过两次）：
 * 依赖 width 的 effect 在**拖动中**就生效，手一拖窄就被弹回全宽、下一帧指针又压低，
 * 每帧来回一次 —— 表现就是「不停闪烁」。
 */

/** 最小宽度：低于这个宽度内容就挤成一柱字，所以它就是收起阈值 */
export const DRAWER_W_MIN = 340;
/** 默认宽度（与原来的 width: min(560px, 92vw) 一致） */
export const DRAWER_W_DEF = 560;
/** 默认最大宽度：不超过视口的 92% */
const defaultMaxWidth = () =>
  typeof window === 'undefined'
    ? 1200
    : Math.max(DRAWER_W_MIN, Math.round(window.innerWidth * 0.92));

export interface DrawerResize {
  /** 当前宽度（px） */
  width: number;
  /** 挂到左边缘那个拖拽手柄上 */
  onPointerDown: (e: React.PointerEvent<HTMLDivElement>) => void;
  /** 双击手柄回到默认宽度 */
  onDoubleClick: () => void;
  /** 正在拖动（用于给手柄 / 面板加视觉标记） */
  resizing: boolean;
  /** 已拖过收起阈值但要等松手（预告态，与侧边栏的 data-armed 同一套） */
  armed: boolean;
  /** 收起 → 展开时调用一次，把宽度回到收起前的值（硬规矩 2） */
  restoreOnReopen: () => void;
}

export function useDrawerResize(opts: {
  /** 松手时低于收起阈值 → 调用它把抽屉关掉 */
  onCollapse: () => void;
  /** 记住的宽度（通常来自外部持久化）；缺省用 DRAWER_W_DEF */
  initialWidth?: number;
  /** 宽度变化时持久化（拖拽结束才调，拖动中不写） */
  persist?: (width: number) => void;
  /** localStorage 键：没传 persist 时用它自己存，让「收起后重开」回到收起前宽度 */
  storageKey?: string;
  /**
   * 最宽能到多少（px）。缺省是视口的 92%。
   * 抽屉向右变宽时用它封顶：比如只允许盖住主会话列、不压到左侧会话列表。
   */
  maxWidth?: () => number;
}): DrawerResize {
  const { onCollapse, initialWidth, persist, storageKey, maxWidth: maxWidthOpt } = opts;
  /*
   * 封顶宽度在拖动开始时实时量（每次 pointerdown），而不是挂载时算一次：
   * 会话列表展开 / 收起、窗口缩放都会改变「主会话列」的宽度，
   * 缓存的旧值会让抽屉拖过界（盖到会话列表上）或者拖不到边。
   */
  const maxWidth = useCallback(
    () => Math.max(DRAWER_W_MIN, Math.round(maxWidthOpt?.() ?? defaultMaxWidth())),
    [maxWidthOpt],
  );
  const readStored = (): number | undefined => {
    if (initialWidth != null || !storageKey || typeof localStorage === 'undefined')
      return undefined;
    const raw = Number(localStorage.getItem(storageKey));
    return Number.isFinite(raw) && raw > 0 ? raw : undefined;
  };
  const write = useCallback(
    (w: number) => {
      persist?.(w);
      if (!persist && storageKey && typeof localStorage !== 'undefined') {
        localStorage.setItem(storageKey, String(Math.round(w)));
      }
    },
    [persist, storageKey],
  );
  const [width, setWidth] = useState(() => {
    const w = initialWidth ?? readStored() ?? DRAWER_W_DEF;
    return Math.min(maxWidth(), Math.max(DRAWER_W_MIN, w));
  });
  const [resizing, setResizing] = useState(false);
  const [armed, setArmed] = useState(false);
  const stopRef = useRef<(() => void) | undefined>(undefined);
  // 收起前的正常宽度：拖动收起后「再次展开」时用它还原（硬规矩 2）
  const remembered = useRef(Math.max(DRAWER_W_MIN, initialWidth ?? readStored() ?? DRAWER_W_DEF));
  // onEnd 里读到的 width 是闭包旧值（拖动中 setWidth 不会重建闭包），用 ref 兜住最新值
  const widthRef = useRef(width);
  widthRef.current = width;

  useEffect(() => () => stopRef.current?.(), []);

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onResize = () => {
      const cap = maxWidth();
      setWidth((cur) => (cur > cap ? cap : cur));
    };
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, [maxWidth]);

  const onPointerDown = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (e.button !== 0) return;
      e.preventDefault();
      stopRef.current?.();
      const startX = e.clientX;
      const max = maxWidth();
      const curW = width >= DRAWER_W_MIN ? width : remembered.current;
      const startW = Math.min(max, curW);
      remembered.current = startW;
      // 抽屉在右侧：向左拖变宽（dx 取反）
      let collapsing = false;
      setResizing(true);
      stopRef.current = startSplitDrag({
        el: e.currentTarget,
        pointerId: e.pointerId,
        onMove: (ev) => {
          /*
           * 【丝滑 / 能压到底】下限是 0，不是 MIN——与文档目录的 dragResize 完全一致：
           * 一路跟着指针缩到看不见，**拖动中绝不夹在 MIN**，也绝不在拖动中收起。
           * 拖动中收起会把面板卸载，而卸载会把进行中的拖拽当成取消弹回来，
           * 表现就是「拖到快收起时又自己展开」（文档目录踩过）。是否收起放到松手时决定。
           */
          const next = Math.min(max, Math.max(0, startW + (startX - ev.clientX)));
          // 硬规矩 4：阈值就是最小宽度，不留死区
          const willCollapse = next < DRAWER_W_MIN;
          collapsing = willCollapse;
          setArmed(willCollapse);
          setWidth(next);
        },
        onEnd: (cancelled) => {
          stopRef.current = undefined;
          setResizing(false);
          setArmed(false);
          if (cancelled) {
            setWidth(startW);
            return;
          }
          if (collapsing) {
            /*
             * 松手时已拖过阈值 → 收起。
             * 硬规矩 1：不在拖动过程中还原（上面 onMove 让它一路缩到底）；
             * 这里把宽度写回「收起前」的值，是为了**下次展开**时直接就是它（硬规矩 2）——
             * 面板卸载后 state 会没，所以同时写进持久化存储。
             */
            setWidth(startW);
            remembered.current = startW;
            write(startW);
            onCollapse();
            return;
          }
          // 停在合法区间：夹回 [MIN, MAX] 并持久化
          const settled = Math.min(max, Math.max(DRAWER_W_MIN, widthRef.current));
          remembered.current = settled;
          setWidth(settled);
          write(settled);
        },
      });
    },
    [width, onCollapse, write, maxWidth],
  );

  const onDoubleClick = useCallback(() => {
    const next = Math.min(maxWidth(), DRAWER_W_DEF);
    setWidth(next);
    remembered.current = next;
    write(next);
  }, [write, maxWidth]);

  const restoreOnReopen = useCallback(() => {
    setWidth(Math.min(maxWidth(), Math.max(DRAWER_W_MIN, remembered.current)));
  }, [maxWidth]);

  return { width, onPointerDown, onDoubleClick, resizing, armed, restoreOnReopen };
}
