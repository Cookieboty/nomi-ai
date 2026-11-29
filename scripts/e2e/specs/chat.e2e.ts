// 对话主流程：新建 Grok 会话、发消息、流式回复；ACP 计划 / 工具 / diff 渲染；权限模式切换；斜杠命令。
import { expect } from 'playwright/test';
import { afterAll, afterEach, beforeAll, describe, it } from 'vitest';

import { E2E } from '../lib/ui';

describe('chat (Grok over ACP, mock CLI)', () => {
  let e: E2E;
  beforeAll(async () => {
    e = await E2E.launch(() => ({ NOMI_MOCK_GROK_COMMANDS: '1' }));
    await e.openGrok();
  });
  afterEach(async (ctx) => {
    if (ctx.task.result?.state === 'fail') await e?.dump(`chat-${ctx.task.name}`);
  });
  afterAll(async () => {
    await e?.close();
  });

  it('sends a message and renders the streamed reply', async () => {
    await e.send('[e2e:stream] 你好，介绍一下这个项目');
    const reply = e.panel().getByText(/【Mock Grok】acp new/);
    // 流式：回复先出现、还没写完时轮次仍在进行
    await expect(reply).toBeVisible();
    await expect(e.page.getByRole('button', { name: '停止生成' })).toBeVisible();
    const partial = (await reply.innerText()).length;
    await e.waitIdle();
    const full = e
      .panel()
      .getByText('【Mock Grok】acp new nokey: [e2e:stream] 你好，介绍一下这个项目');
    await expect(full).toBeVisible();
    expect(partial).toBeLessThan((await full.innerText()).length);
    // 后端确实走了 ACP：session/new + session/prompt
    expect(e.acpRequests('session/new').length).toBeGreaterThan(0);
    expect(e.acpRequests('session/prompt').at(-1)?.params).toMatchObject({
      prompt: [expect.objectContaining({ text: expect.stringContaining('[e2e:stream]') })],
    });
  });

  it('renders ACP plan, tool calls and file diff', async () => {
    await e.send('[e2e:plan] 把 a 改成 42');
    await e.waitIdle();
    const plan = e.panel().getByRole('region', { name: '执行计划' }).last();
    await expect(plan.getByRole('listitem')).toHaveText([
      '阅读 README',
      '修改 src/a.ts',
      '补充单测',
    ]);
    // 编辑工具的 diff：文件改动卡片
    await expect(
      e
        .panel()
        .getByRole('button', { name: /src\/a\.ts \+1 −1/ })
        .last(),
    ).toBeVisible();
    // 工具步骤可以展开查看
    const steps = e
      .panel()
      .getByRole('button', { name: /已处理 .* 步/ })
      .last();
    await steps.click();
    await expect(
      e
        .panel()
        .getByRole('button', { name: /^读取 README\.md/ })
        .last(),
    ).toBeVisible();
    await expect(
      e
        .panel()
        .getByRole('button', { name: /^编辑 src\/a\.ts \+1 −1/ })
        .last(),
    ).toBeVisible();
  });

  it('switches permission modes and forwards them to the CLI', async () => {
    await e.setPermission(/^计划 · Plan/);
    await expect(e.page.getByRole('button', { name: /^权限模式：计划 · Plan/ })).toBeVisible();
    await expect
      .poll(() => e.acpRequests('session/set_mode').map((r) => r.params.modeId))
      .toContain('plan');
    await e.setPermission(/^默认 · Default/);
    await expect(e.page.getByRole('button', { name: /^权限模式：默认 · Default/ })).toBeVisible();
    await expect
      .poll(() => e.acpRequests('session/set_mode').at(-1)?.params.modeId)
      .toBe('default');
  });

  it('offers ACP slash commands and sends them verbatim', async () => {
    const box = e.input();
    await box.click();
    await box.fill('/mock');
    const menu = e.page.getByRole('menu', { name: '斜杠命令' });
    await expect(menu.getByRole('menuitem', { name: /^\/mock-review/ })).toBeVisible();
    await expect(menu.getByRole('menuitem', { name: /^\/mock-test/ })).toBeVisible();
    await menu.getByRole('menuitem', { name: /^\/mock-review/ }).click();
    await expect(box).toHaveValue(/^\/mock-review\s?/);
    await box.press('End');
    await box.pressSequentially(' src');
    await box.press('Enter');
    await e.waitIdle();
    await expect(e.panel().getByText(/acp new nokey: \/mock-review\s+src/)).toBeVisible();
    expect(String(JSON.stringify(e.acpRequests('session/prompt').at(-1)?.params))).toContain(
      '/mock-review',
    );
  });
});
