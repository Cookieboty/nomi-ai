/**
 * 近场指针边框高光（Prism Rim Light）：
 * 鼠标在面板/暗盒边缘移动时更新本地 `--rim-x` / `--rim-y` 与 `--rim-opacity`，
 * 离开后即刻回落隐藏，零常驻 rAF，且在 prefers-reduced-motion 下完全静默。
 */
import { useCallback, useRef } from 'react';

function reducedMotionPreferred(): boolean {
  if (typeof window === 'undefined') return false;
  return Boolean(window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches);
}

export function usePrismRim<T extends HTMLElement = HTMLDivElement>() {
  const ref = useRef<T>(null);

  const onPointerMove = useCallback((e: React.PointerEvent<T>) => {
    const el = ref.current ?? e.currentTarget;
    if (!el || reducedMotionPreferred()) return;
    const rect = el.getBoundingClientRect();
    el.style.setProperty('--rim-x', `${(e.clientX - rect.left).toFixed(1)}px`);
    el.style.setProperty('--rim-y', `${(e.clientY - rect.top).toFixed(1)}px`);
    el.style.setProperty('--rim-opacity', '1');
  }, []);

  const onPointerLeave = useCallback((e: React.PointerEvent<T>) => {
    const el = ref.current ?? e.currentTarget;
    if (!el) return;
    el.style.setProperty('--rim-opacity', '0');
  }, []);

  return { ref, onPointerMove, onPointerLeave };
}
