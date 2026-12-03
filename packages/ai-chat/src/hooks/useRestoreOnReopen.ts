import { useLayoutEffect, useRef } from 'react';

/**
 * 「拖动收起 → 再次展开时才还原宽度」的统一实现。
 *
 * 这是**所有可拖动收起的侧边栏共用的标准**（文档目录 / 会话侧栏 / 文件列表 / 旁栏 / 侧边工作区）：
 *
 * 1. 收起过程中**绝不还原宽度** —— 那一栏已经按拖到的窄宽度滑出去了，
 *    先还原成全宽再隐藏就是「消失前先弹开一下」。
 * 2. 还原只发生在 `open` 由 `false` 变 `true` 的那一次。
 *
 * ⚠️ 反面写法（曾经踩过两次坑）：
 *
 * ```ts
 * // 错：只要宽度超界就还原。它依赖 width，**拖动中就生效**：
 * // 手一拖窄就被弹回全宽、下一帧指针又把它压低，每帧来回一次 → 持续时间「不停闪烁」。
 * useEffect(() => {
 *   if (open && width < MIN) restore();
 * }, [open, width]);
 * ```
 *
 * 正确做法就是下面这样：只看 `open` 的方向（false → true），根本不去监听宽度。
 */
export function useRestoreOnReopen(open: boolean, restore?: () => void): void {
  const prev = useRef(open);
  useLayoutEffect(() => {
    const reopened = open && !prev.current;
    prev.current = open;
    if (reopened) restore?.();
  }, [open, restore]);
}
