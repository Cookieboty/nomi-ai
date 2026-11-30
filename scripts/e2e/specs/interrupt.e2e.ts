// 打断：一轮还在跑时点「停止生成」，内核给 CLI 发 session/cancel，界面回到可输入状态，不出现这一轮的回复。
import { expect } from 'playwright/test';
import { afterAll, afterEach, beforeAll, describe, it } from 'vitest';

import { E2E } from '../lib/ui';

describe('interrupt a running turn', () => {
  let e: E2E;
  beforeAll(async () => {
    e = await E2E.launch();
    await e.openGrok();
  });
  afterEach(async (ctx) => {
    if (ctx.task.result?.state === 'fail') await e?.dump(`interrupt-${ctx.task.name}`);
  });
  afterAll(async () => {
    await e?.close();
  });

  it('stops the turn and sends session/cancel', async () => {
    await e.send('[e2e:slow] 这一轮会很久');
    const stop = e.page.getByRole('button', { name: '停止生成' });
    await expect(stop).toBeVisible();
    await expect.poll(() => e.acpRequests('session/prompt').length).toBe(1);
    await stop.click();
    await e.waitIdle();
    await expect.poll(() => e.acpRequests('session/cancel').length).toBeGreaterThan(0);
    await expect(e.panel().getByText(/acp new nokey: \[e2e:slow\]/)).toHaveCount(0);
    // 打断后可以继续下一轮
    await e.send('打断之后继续');
    await e.waitIdle();
    await expect(e.panel().getByText('【Mock Grok】acp new nokey: 打断之后继续')).toBeVisible();
  });
});
