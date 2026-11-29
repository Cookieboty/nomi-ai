// 工具审批：「默认」权限下 CLI 发 session/request_permission，界面显示选项按钮；
// 选 allow 继续这一轮，选 reject 结束这一轮，回给 CLI 的 optionId 与所点按钮一致。
import { expect } from 'playwright/test';
import { afterAll, afterEach, beforeAll, describe, it } from 'vitest';

import { connectContract } from '../lib/contract';
import { E2E } from '../lib/ui';

describe('tool approval (ACP request_permission)', () => {
  let e: E2E;
  beforeAll(async () => {
    e = await E2E.launch();
    await e.openGrok();
    await e.setPermission(/^默认 · Default/);
  });
  afterEach(async (ctx) => {
    if (ctx.task.result?.state === 'fail') await e?.dump(`approval-${ctx.task.name}`);
  });
  afterAll(async () => {
    await e?.close();
  });

  const outcomes = () =>
    e
      .acpRequests()
      .map((r) => (r as unknown as { result?: { outcome?: { optionId?: string } } }).result)
      .filter((r) => r?.outcome)
      .map((r) => r!.outcome!.optionId);

  it('allows a tool call via its allow option', async () => {
    await e.send('[e2e:perm] 第一次：允许');
    const card = e.panel().getByRole('alertdialog', { name: '需要确认工具权限' });
    await expect(card).toBeVisible();
    await expect(card.getByText('Execute `echo hi`')).toBeVisible();
    await card.getByRole('button', { name: 'Allow' }).click();
    await expect(card).toBeHidden();
    await e.waitIdle();
    await expect(
      e.panel().getByText('【Mock Grok】acp new nokey: [e2e:perm] 第一次：允许'),
    ).toBeVisible();
    expect(outcomes()).toEqual(['allow-once']);
  });

  it('denies a tool call via its reject option and ends the turn', async () => {
    await e.send('[e2e:perm] 第二次：拒绝');
    const card = e.panel().getByRole('alertdialog', { name: '需要确认工具权限' });
    await expect(card).toBeVisible();
    await card.getByRole('button', { name: 'Reject' }).click();
    await expect(card).toBeHidden();
    await e.waitIdle();
    // CLI 以 cancelled 结束整轮：不会有这一轮的回复
    await expect(e.panel().getByText(/acp new nokey: \[e2e:perm\] 第二次/)).toHaveCount(0);
    expect(outcomes()).toEqual(['allow-once', 'reject-once']);
    // 拒绝后会话仍可继续
    await e.send('拒绝之后还能接着聊');
    await e.waitIdle();
    await expect(
      e.panel().getByText('【Mock Grok】acp new nokey: 拒绝之后还能接着聊'),
    ).toBeVisible();
  });

  it('rejects optionIds that were not offered or contradict allow (contract)', async () => {
    const { client, close } = connectContract(e.app.chatPageUrl);
    const seen: Array<{ tabId: string; type: string; id?: string }> = [];
    const off = client.on('harness.events', (events) => {
      for (const ev of events) seen.push(ev as { tabId: string; type: string; id?: string });
    });
    try {
      await client.harness.tabs(); // 握手完成后再发消息，事件不丢
      await e.send('[e2e:perm] 第三次：篡改的选项');
      const card = e.panel().getByRole('alertdialog', { name: '需要确认工具权限' });
      await expect(card).toBeVisible();
      await expect.poll(() => seen.find((ev) => ev.type === 'permission')).toBeTruthy();
      const req = seen.find((ev) => ev.type === 'permission')!;
      const reply = (allow: boolean, optionId: string) =>
        client.harness.replyPermission({ tabId: req.tabId, requestId: req.id!, allow, optionId });
      // 不在本次选项里的 optionId、与 allow 矛盾的 optionId：都不接受，请求仍在等待
      expect(await reply(true, 'bogus-option')).toBe(false);
      expect(await reply(true, 'reject-once')).toBe(false);
      expect(await reply(false, 'allow-once')).toBe(false);
      await expect(card).toBeVisible();
      expect(outcomes()).toEqual(['allow-once', 'reject-once']);
      // 合法的拒绝选项照常生效
      expect(await reply(false, 'reject-once')).toBe(true);
      await expect(card).toBeHidden();
      await e.waitIdle();
      expect(outcomes()).toEqual(['allow-once', 'reject-once', 'reject-once']);
    } finally {
      off();
      close();
    }
  });
});
