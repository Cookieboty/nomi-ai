/**
 * 三态 0fps 语义余晖状态机（Idle / Active / Settle）：
 * - 生成中（active=true）进入 `active` 温和极光呼吸；
 * - 结束后切入 `settle` 余晖淡出并在 settleMs（默认 1.2s）后回落 `idle` 0fps 休眠；
 * - 未完成收尾时若再次开始生成，立即取消回落回到 `active`。
 */
import { useEffect, useState } from 'react';

export type SemanticAuraPhase = 'idle' | 'active' | 'settle';

export function useSemanticAura(active: boolean, settleMs = 1200): SemanticAuraPhase {
  const [wasActive, setWasActive] = useState(active);
  const [settling, setSettling] = useState(false);

  if (active && !wasActive) {
    setWasActive(true);
    if (settling) setSettling(false);
  } else if (!active && wasActive) {
    setWasActive(false);
    setSettling(true);
  }

  useEffect(() => {
    if (!settling || active) return;
    const id = window.setTimeout(() => setSettling(false), settleMs);
    return () => window.clearTimeout(id);
  }, [active, settling, settleMs]);

  if (active) return 'active';
  return settling ? 'settle' : 'idle';
}
