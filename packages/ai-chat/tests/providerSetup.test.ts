import { describe, expect, it } from 'vitest';

import { NON_CHAT, defaultEnabled, modelRows } from '../src/components/ModelsPage/providerSetup';
import type { DetectResult } from '../src/services/gatewayClient';

describe('NON_CHAT & providerSetup', () => {
  it('excludes happyhorse and media generation models while keeping chat models', () => {
    for (const id of [
      'happyhorse-1.0',
      'seedance-1-0',
      'kling-v2',
      'sora-2',
      'veo-3.0',
      'wan2.2-t2i-flash',
      'dall-e-3',
      'text-embedding-3-large',
    ]) {
      expect(NON_CHAT.test(id)).toBe(true);
    }
    for (const id of [
      'kimi-k2.5',
      'claude-sonnet-4-6',
      'gpt-5.5',
      'gemini-2.5-pro',
      'qwen3-coder-plus',
    ]) {
      expect(NON_CHAT.test(id)).toBe(false);
    }
  });

  it('does not enable happyhorse-1.0 by default in modelRows', () => {
    const result: DetectResult = {
      models: ['happyhorse-1.0', 'kimi-k2.5'],
      urls: { chat: 'https://example.test/v1' },
      wires: {},
    };
    const rows = modelRows(result, null);
    expect(rows.find((r) => r.id === 'happyhorse-1.0')?.chat).toBe(false);
    expect(rows.find((r) => r.id === 'kimi-k2.5')?.chat).toBe(true);
    const enabled = defaultEnabled(rows);
    expect(enabled.has('happyhorse-1.0')).toBe(false);
    expect(enabled.has('kimi-k2.5')).toBe(true);
  });
});
