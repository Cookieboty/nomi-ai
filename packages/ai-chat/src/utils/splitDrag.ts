/**
 * 分栏拖拽：捕获指针，在 window 上跟随 pointermove，直到 pointerup 或 pointercancel。
 * pointercancel（触摸被系统接管 / 窗口失焦等）不会再跟一个 pointerup，
 * 不处理会让监听器和拖拽状态一直留着，宽度跟着之后的任意指针移动。
 * onEnd 的 cancelled=true 时调用方应回到拖拽前的状态、不要持久化。
 *
 * ⚠️ 与 `packages/ui/src/splitDrag.ts` 同源、两份独立实现。
 * 不合并成一份的原因：ai-chat 里大量测试 `vi.mock('@nomi-ai/ui')` 只返回 `{ t }`，
 * 一旦从这里 re-export ui 包，那些测试的拖拽会全部变成 undefined（实测踩过）。
 * 改动拖拽逻辑时两边一起改。
 */
export function startSplitDrag(opts: {
  el: Element;
  pointerId: number;
  onMove: (ev: PointerEvent) => void;
  onEnd: (cancelled: boolean) => void;
}): () => void {
  const { el, pointerId, onMove, onEnd } = opts;
  try {
    el.setPointerCapture(pointerId);
  } catch {
    /* 合成事件 / 指针已失效：退回 window 监听 */
  }
  let finished = false;
  const finish = (cancelled: boolean) => {
    if (finished) return;
    finished = true;
    window.removeEventListener('pointermove', onMove);
    window.removeEventListener('pointerup', onUp);
    window.removeEventListener('pointercancel', onCancel);
    try {
      if (el.hasPointerCapture?.(pointerId)) el.releasePointerCapture(pointerId);
    } catch {
      /* ignore */
    }
    onEnd(cancelled);
  };
  const matchesPointer = (ev: PointerEvent) =>
    ev.pointerId === undefined || ev.pointerId === pointerId;
  const onUp = (ev: PointerEvent) => {
    if (matchesPointer(ev)) finish(false);
  };
  const onCancel = (ev: PointerEvent) => {
    if (matchesPointer(ev)) finish(true);
  };
  window.addEventListener('pointermove', onMove);
  window.addEventListener('pointerup', onUp);
  window.addEventListener('pointercancel', onCancel);
  return () => finish(true);
}
