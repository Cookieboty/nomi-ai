// 会话列表与续接：ACP session/list（harness.listAcpSessions，无界面入口，经契约直连断言）；
// 重启应用后从侧栏打开历史会话继续聊，CLI 收到 session/load（回复里带 resumed）。
import fs from 'node:fs';
import path from 'node:path';

import { expect } from 'playwright/test';
import { afterAll, afterEach, beforeAll, describe, it } from 'vitest';

import { connectContract } from '../lib/contract';
import { E2E } from '../lib/ui';

describe('session list & resume', () => {
  let e: E2E;
  let listFile = '';
  beforeAll(async () => {
    e = await E2E.launch((work) => ({
      NOMI_MOCK_GROK_LIST: (listFile = path.join(work, 'grok-sessions.json')),
    }));
    await e.openGrok();
  });
  afterEach(async (ctx) => {
    if (ctx.task.result?.state === 'fail') await e?.dump(`sessions-${ctx.task.name}`);
  });
  afterAll(async () => {
    await e?.close();
  });

  let sessionId = '';
  let cwd = '';

  it('lists ACP sessions through harness.listAcpSessions', async () => {
    await e.send('续接测试的第一轮');
    await e.waitIdle();
    await expect(e.panel().getByText('【Mock Grok】acp new nokey: 续接测试的第一轮')).toBeVisible();
    // 这一轮所在的 ACP 会话与目录（假 CLI 自己的会话存档）
    const prompted = String(e.acpRequests('session/prompt').at(-1)!.params.sessionId);
    const stored = JSON.parse(fs.readFileSync(listFile, 'utf8')) as Array<{
      sessionId: string;
      cwd: string;
    }>;
    cwd = stored.find((r) => r.sessionId === prompted)!.cwd;
    expect(cwd).toBeTruthy();
    const { client, close } = connectContract(e.app.chatPageUrl);
    try {
      const res = await client.harness.listAcpSessions({ backend: 'grok', cwd });
      expect(res.supported).toBe(true);
      const row = res.sessions.find((s) => s.title === '续接测试的第一轮');
      expect(row).toBeDefined();
      expect(row!.cwd).toBe(cwd);
      expect(row!.sessionId).toBe(prompted);
      sessionId = row!.sessionId;
      // 不支持 ACP 的端：supported=false，不报错
      const other = await client.harness.listAcpSessions({ backend: 'claude', cwd });
      expect(other.supported).toBe(false);
    } finally {
      close();
    }
  });

  it('resumes the session after an app restart', async () => {
    expect(sessionId).not.toBe('');
    await e.stop();
    await e.start();
    // 重启后视图回到默认 Agents 模式（重启即新端口、新的 localStorage，见 lib/ui.ts 的 enterCliMode），
    // 进 CLI 模式才有端点栏与 Grok 会话；下面的断言照旧
    await e.openGrok();
    await e.page
      .getByRole('navigation', { name: '历史对话' })
      .getByText('续接测试的第一轮')
      .first()
      .click();
    await expect(e.panel().getByText('【Mock Grok】acp new nokey: 续接测试的第一轮')).toBeVisible();
    await e.send('重启之后的第二轮');
    await e.waitIdle();
    await expect(
      e.panel().getByText('【Mock Grok】acp resumed nokey: 重启之后的第二轮'),
    ).toBeVisible();
    expect(e.acpRequests('session/load').map((r) => r.params.sessionId)).toContain(sessionId);
  });
});
