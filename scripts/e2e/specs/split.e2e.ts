// 2.5.4 分屏：从侧栏把另一个会话拖进主区右半边，两个会话并排；两侧各自发消息、各自收到回复。
import { expect } from 'playwright/test';
import { afterAll, afterEach, beforeAll, describe, it } from 'vitest';

import { E2E } from '../lib/ui';

describe('split view with two sessions', () => {
  let e: E2E;
  beforeAll(async () => {
    e = await E2E.launch();
    await e.openGrok();
  });
  afterEach(async (ctx) => {
    if (ctx.task.result?.state === 'fail') await e?.dump(`split-${ctx.task.name}`);
  });
  afterAll(async () => {
    await e?.close();
  });

  it('opens a second session side by side and chats in both', async () => {
    await e.send('分屏左边的会话');
    await e.waitIdle();
    await e.selectAgentFilter('grok');
    const grokRows = e.historyItems('grok');
    await expect(grokRows).toHaveCount(1);
    const firstId = await grokRows.first().getAttribute('data-conversation-id');
    expect(firstId).toBeTruthy();
    const firstRow = e.sessionRowById(firstId!, 'grok');
    await expect(firstRow.getByText(/^分屏左边的会话/)).toBeVisible();
    await expect(firstRow.getByRole('img', { name: /Grok/ })).toBeVisible();

    const secondId = await e.newGrokSession();
    expect(secondId).not.toBe(firstId);
    await e.send('分屏右边的会话');
    await e.waitIdle();
    await expect(e.panel().getByText('【Mock Grok】acp new nokey: 分屏右边的会话')).toBeVisible();
    const secondRow = e.sessionRowById(secondId, 'grok');
    await expect(secondRow.getByText(/^分屏右边的会话/)).toBeVisible();
    await expect(secondRow.getByRole('img', { name: /Grok/ })).toBeVisible();
    // 把第一个会话拖到右半边：当前会话留在左边
    await expect(firstRow.getByText(/^分屏左边的会话/)).toBeVisible();
    await e.dragSessionToPane(firstRow, 'right');
    const panes = e.page.getByRole('region', { name: '会话面板' });
    await expect(panes).toHaveCount(2);
    await expect(e.page.getByTestId('session-pane-name')).toHaveText([
      /分屏右边的会话/,
      /分屏左边的会话/,
    ]);
    const [left, right] = [panes.nth(0), panes.nth(1)];
    await expect(left.getByText('【Mock Grok】acp new nokey: 分屏右边的会话')).toBeVisible();
    await expect(right.getByText('【Mock Grok】acp new nokey: 分屏左边的会话')).toBeVisible();
    // 两侧各自发消息，回复落在各自的面板里
    await right.getByRole('main').click({ position: { x: 20, y: 20 } });
    await e.send('右侧面板的第二轮', right);
    await e.waitIdle(right);
    await expect(right.getByText(/acp new nokey: 右侧面板的第二轮/)).toBeVisible();
    await expect(left.getByText(/右侧面板的第二轮/)).toHaveCount(0);
    // 非焦点面板的输入框不可用：先在左侧面板里按一下，把焦点切过去
    await expect(e.input(left)).toBeDisabled();
    await left.getByRole('main').click({ position: { x: 20, y: 20 } });
    await expect(e.input(left)).toBeEnabled();
    await e.send('左侧面板的第二轮', left);
    await e.waitIdle(left);
    await expect(left.getByText(/acp new nokey: 左侧面板的第二轮/)).toBeVisible();
    await expect(right.getByText(/左侧面板的第二轮/)).toHaveCount(0);
    // 顶栏右半边的「关闭拆分面板」：回到单栏
    await e.page
      .locator('[data-testid="app-titlebar-split-pane"][data-pane-index="1"]')
      .getByRole('button', { name: '关闭拆分面板' })
      .click();
    await expect(panes).toHaveCount(1);
  });
});
