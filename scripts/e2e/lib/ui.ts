// e2e 的界面操作：Playwright 驱动视图页（真实 Go 内核 + 假 CLI），选择器一律用无障碍名称 / data-testid。
// 界面文案改了这里跟着改；用例失败时会把页面截图与无障碍结构写进 artifacts 目录（见 dump）。
import fs from 'node:fs';
import path from 'node:path';

import { chromium, expect, type Browser, type Locator, type Page } from 'playwright/test';

// @ts-expect-error -- 纯 JS 模块（与 scripts/site-screenshots 同风格），无类型声明
import { makeSandbox, ROOT, startApp, tail } from './app.mjs';

export interface Sandbox {
  work: string;
  home: string;
  userData: string;
  project: string;
  env: Record<string, string>;
  cleanup(): void;
}

export interface RunningApp {
  chatPageUrl: string;
  logFile: string;
  stop(): Promise<void>;
}

export const TIMEOUT = 20_000;

/** 一个用例文件一套：隔离沙箱 + 一个应用进程 + 一个无头 Chromium */
export class E2E {
  sandbox!: Sandbox;
  app!: RunningApp;
  browser!: Browser;
  page!: Page;
  /** 假 Grok 的 ACP 请求日志（NOMI_MOCK_GROK_ACP_LOG） */
  acpLog = '';

  static async launch(
    mockEnv: (work: string) => Record<string, string> = () => ({}),
  ): Promise<E2E> {
    const e = new E2E();
    e.browser = await chromium.launch();
    e.sandbox = (await makeSandbox({
      mockEnv: (work: string) => ({
        NOMI_MOCK_GROK_ACP_LOG: path.join(work, 'grok-acp.jsonl'),
        ...mockEnv(work),
      }),
    })) as Sandbox;
    e.acpLog = e.sandbox.env.NOMI_MOCK_GROK_ACP_LOG!;
    await e.start();
    return e;
  }

  async start(): Promise<void> {
    this.app = (await startApp(this.sandbox)) as RunningApp;
    // 减少动态效果：启动品牌动画直接跳过（只等「正在载入对话记录」）
    this.page = await this.browser.newPage({
      viewport: { width: 1400, height: 900 },
      reducedMotion: 'reduce',
    });
    this.page.setDefaultTimeout(TIMEOUT);
    await this.page.goto(this.app.chatPageUrl);
    await this.dismissOnboarding();
    // 看端点栏的用例要 CLI 模式（见 enterCliMode）；只读会话历史的用例不受影响：两种模式都有「历史对话」
    await this.enterCliMode();
  }

  /** 关掉应用（保留沙箱：同一份 userData 再 start 就是「重启后续接」） */
  async stop(): Promise<void> {
    await this.page?.close().catch(() => {});
    await this.app?.stop();
  }

  async close(): Promise<void> {
    await this.stop();
    await this.browser?.close().catch(() => {});
    this.sandbox?.cleanup();
  }

  /** 失败时附上内核日志尾部，便于 CI 上排查 */
  logTail(): string {
    return tail(this.app.logFile, 60) as string;
  }

  private async dismissOnboarding(): Promise<void> {
    const skip = this.page.getByRole('button', { name: '跳过引导' });
    const box = this.input();
    await expect(skip.or(box).first()).toBeVisible({ timeout: 30_000 });
    if (await skip.isVisible().catch(() => false)) await skip.click();
    // 「开始使用」卡片占侧栏位置，收起
    await this.page
      .getByRole('button', { name: '隐藏' })
      .click({ timeout: 1500 })
      .catch(() => {});
  }

  /**
   * 启动遮罩（「Nomi 正在启动 · 正在载入对话记录…」）在时会吞掉按键：等它退场。
   * 遮罩可能稍后才挂上（跳过引导后进入应用时），所以要连续几次都不在才算退场。
   */
  async waitSplash(): Promise<void> {
    const splash = this.page.getByRole('dialog', { name: 'Nomi 正在启动' });
    let clear = 0;
    for (const end = Date.now() + 30_000; clear < 3;) {
      if (Date.now() > end) throw new Error('startup splash did not go away');
      clear = (await splash.isVisible().catch(() => false)) ? 0 : clear + 1;
      await this.page.waitForTimeout(200);
    }
  }

  panel(): Locator {
    return this.page.getByRole('region', { name: '会话面板' }).first();
  }

  input(scope?: Locator): Locator {
    return (scope ?? this.page).getByRole('textbox', { name: '消息输入框' }).first();
  }

  /**
   * 进入 CLI 模式：2.5.6 默认 Agents 模式只有 Nomi，侧边端点栏只在 CLI 模式出现。
   * 右上角模式切换按钮（装了 agent 才渲染）写的是要去的模式：无障碍名称是「切换到 CLI 模式…」就是在
   * Agents 模式，点一下切过去，等按钮变成「切换到 Agents 模式…」再返回。已经在 CLI 模式就不点。
   *
   * 模式存在 localStorage，按页面地址（回环端口）分：重启应用后端口变了，视图又会回到默认 Agents
   * 模式，所以每次 start() 之后都要重新进一次。模式存的是所有窗口共用的，但新页面的 localStorage
   * 要等视图与内核握手、读写过存储之后才可靠，只连上端口就立刻点可能被旧值当成「已经是 CLI 模式」，
   * 所以以按钮文案为准，实在变了再点一次。
   *
   * 没渲染 = 本机没装 agent，没有模式可切，交给调用方去点端点栏时报错。
   */
  async enterCliMode(): Promise<void> {
    const modeSwitch = this.page.getByTestId('mode-switch');
    const inAgents = modeSwitch.and(this.page.getByRole('button', { name: /^切换到 CLI 模式/ }));
    const inCli = modeSwitch.and(this.page.getByRole('button', { name: /^切换到 Agents 模式/ }));
    if (!(await modeSwitch.isVisible().catch(() => false))) return;
    for (let click = 3; click > 0; click--) {
      if ((await modeSwitch.getAttribute('data-mode')) === 'cli') return;
      await inAgents.click();
      if (await inCli.isVisible({ timeout: 1000 }).catch(() => false)) return;
    }
    await expect(inCli).toBeVisible();
  }

  /** 从「新建会话」菜单新建一个 Grok 会话（先进入 CLI 模式再从菜单选 Grok） */
  async openGrok(): Promise<void> {
    await this.waitSplash();
    await this.enterCliMode();
    await this.page.getByRole('button', { name: '新建会话' }).click();
    await this.page.getByTestId('new-chat-grok').click();
    await expect(this.page.getByRole('button', { name: /^权限模式/ }).first()).toBeVisible();
  }

  /** 切到侧栏左列的指定 agent 视图（已在对应视图或无筛选列时不点） */
  async selectAgentFilter(backend: string): Promise<void> {
    const btn = this.page.getByTestId(`agent-filter-${backend}`);
    if (!(await btn.isVisible().catch(() => false))) return;
    if ((await btn.getAttribute('aria-pressed')) !== 'true') {
      await btn.click();
    }
    await expect(btn).toHaveAttribute('aria-pressed', 'true');
  }

  /** 侧栏「历史对话」里的会话行按钮（保留底座图标后，用 data-testid / data-backend / data-conversation-id 定位） */
  historyItems(backend?: string): Locator {
    const backendAttr = backend ? `[data-backend="${backend}"]` : '';
    return this.page
      .getByRole('navigation', { name: '历史对话' })
      .locator(`[data-testid="history-item"]${backendAttr}[data-conversation-id]`);
  }

  /** 按 conversationId（及可选 backend）定位侧栏会话行按钮 */
  sessionRowById(conversationId: string, backend?: string): Locator {
    const backendAttr = backend ? `[data-backend="${backend}"]` : '';
    return this.page
      .getByRole('navigation', { name: '历史对话' })
      .locator(
        `[data-testid="history-item"]${backendAttr}[data-conversation-id="${conversationId}"]`,
      );
  }

  /** 新建一个空白 Grok 会话（CLI 模式下「新建会话」总打开菜单，从菜单选 Grok），返回新建会话 ID */
  async newGrokSession(): Promise<string> {
    await this.selectAgentFilter('grok');
    const grokRows = this.historyItems('grok');
    const beforeCount = await grokRows.count();
    const beforeIds = new Set(
      await grokRows.evaluateAll((els) =>
        els
          .map((el) => el.getAttribute('data-conversation-id'))
          .filter((id): id is string => Boolean(id)),
      ),
    );
    await this.page.getByRole('button', { name: '新建会话' }).click();
    await this.page.getByTestId('new-chat-grok').click();
    // 新会话出现在侧栏（「Grok 2」这类默认名），用 conversationId 识别新增行并打开它
    await expect(grokRows).toHaveCount(beforeCount + 1);
    const afterIds = await grokRows.evaluateAll((els) =>
      els
        .map((el) => el.getAttribute('data-conversation-id'))
        .filter((id): id is string => Boolean(id)),
    );
    const createdId = afterIds.find((id) => !beforeIds.has(id));
    expect(createdId).toBeTruthy();
    const createdRow = this.sessionRowById(createdId!, 'grok');
    await expect(createdRow.getByText(/^Grok \d+$/)).toBeVisible();
    await expect(createdRow.getByRole('img', { name: /Grok/ })).toBeVisible();
    await createdRow.click();
    await expect(
      this.panel().getByRole('heading', { name: /^Grok( \d+)? · 新会话$/ }),
    ).toBeVisible();
    return createdId!;
  }

  /** 把侧栏的一个会话行拖进主区的左 / 右半边（分屏）。拖拽是 Pointer 实现，要逐步移动 */
  async dragSessionToPane(
    target: Locator | string | RegExp,
    side: 'left' | 'right',
  ): Promise<void> {
    const row =
      typeof target === 'string' || target instanceof RegExp
        ? this.historyItems().filter({ hasText: target }).first()
        : target;
    await expect(row).toBeVisible();
    const from = (await row.boundingBox())!;
    const main = (await this.panel().boundingBox())!;
    const to = {
      x: main.x + main.width * (side === 'right' ? 0.75 : 0.25),
      y: main.y + main.height * 0.4,
    };
    await this.page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
    await this.page.mouse.down();
    await this.page.mouse.move(from.x + from.width / 2 + 20, from.y + from.height / 2, {
      steps: 4,
    });
    await this.page.mouse.move(to.x, to.y, { steps: 20 });
    await expect(this.page.getByTestId('session-drop-zone').first()).toBeVisible();
    await this.page.mouse.up();
  }

  async send(text: string, scope?: Locator): Promise<void> {
    await this.waitSplash();
    const box = this.input(scope);
    await box.click();
    await box.fill(text);
    await box.press('Enter');
  }

  async setPermission(label: RegExp): Promise<void> {
    await this.page
      .getByRole('button', { name: /^权限模式/ })
      .first()
      .click();
    await this.page.getByRole('menuitemradio', { name: label }).click();
    await expect(this.page.getByRole('menu', { name: '权限模式' })).toBeHidden();
  }

  /** 等这一轮结束：输入框旁的「停止生成」消失 */
  async waitIdle(scope?: Locator, timeout = TIMEOUT): Promise<void> {
    await expect((scope ?? this.page).getByRole('button', { name: '停止生成' })).toHaveCount(0, {
      timeout,
    });
  }

  /** 失败诊断：页面截图 + 无障碍结构 + 内核日志尾部，写到 NOMI_E2E_ARTIFACTS（默认 apps/desktop-go/build/e2e/artifacts） */
  async dump(name: string): Promise<void> {
    const dir =
      process.env.NOMI_E2E_ARTIFACTS ?? path.join(ROOT, 'apps/desktop-go/build/e2e/artifacts');
    fs.mkdirSync(dir, { recursive: true });
    const base = path.join(dir, name.replace(/[^\w\u4e00-\u9fff-]+/g, '_').slice(0, 80));
    await this.page.screenshot({ path: `${base}.png` }).catch(() => {});
    const aria = await this.page
      .locator('body')
      .ariaSnapshot()
      .catch((err: unknown) => String(err));
    fs.writeFileSync(`${base}.aria.yml`, aria);
    fs.writeFileSync(`${base}.nomi.log`, this.logTail());
    console.error(`[e2e] failure artifacts: ${base}.*`);
  }

  /** 假 Grok 收到的 ACP 请求（按方法过滤） */
  acpRequests(method?: string): Array<{ method: string; params: Record<string, unknown> }> {
    if (!fs.existsSync(this.acpLog)) return [];
    return fs
      .readFileSync(this.acpLog, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((l) => JSON.parse(l) as { method: string; params: Record<string, unknown> })
      .filter((r) => !method || r.method === method);
  }
}
