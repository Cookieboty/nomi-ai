import { describe, expect, it } from 'vitest';

import { modeHint, modeLabel, supportedModes } from '../src/utils/permissionModes';

describe('per-CLI permission labels', () => {
  it('Kimi: Nomi auto is native yolo (still asks on risky actions), bypass is native auto (approves all)', () => {
    expect(modeLabel('auto', 'kimi')).toBe('日常自动 · YOLO');
    expect(modeLabel('bypass', 'kimi')).toBe('全部自动 · Auto');
    expect(modeHint('auto', 'kimi')).toContain('危险动作仍询问');
    expect(modeHint('bypass', 'kimi')).toContain('不再询问');
  });

  it('every built-in CLI shows distinct labels for its supported modes', () => {
    for (const backend of ['antigravity', 'gemini', 'kimi', 'minimax', 'grok'] as const) {
      const labels = supportedModes(backend).map((m) => modeLabel(m, backend));
      expect(new Set(labels).size, `${backend}: ${labels.join(' | ')}`).toBe(labels.length);
    }
  });

  it('Grok acceptEdits and auto are labelled differently', () => {
    expect(modeLabel('acceptEdits', 'grok')).not.toBe(modeLabel('auto', 'grok'));
  });
});
