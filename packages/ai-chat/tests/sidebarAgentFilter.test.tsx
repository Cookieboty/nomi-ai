// @vitest-environment happy-dom
/**
 * CLI 模式：会话列表顶部的 agent 视图切换条。
 *
 * 钉住这几件事：
 *   1. CLI 模式没有「全部」视图：默认就是 Nomi 的视图，会话列表、项目树、其他对话、
 *      本机历史、搜索都只算当前这一个 agent；
 *   2. 条上只列已安装的 agent（Nomi 常驻第一枚），未安装的不展示、也不能加回来或调序；
 *   3. 点一枚切过去、再点另一枚切回来，偏好不会被清成「全部」；
 *   4. 图标正下方的小提示灯反映该 agent 的会话活动，多个在跑时取最后有更新的那个；
 *   5. 设置菜单里能收起某一枚、调序；收起正在看的 agent 时视图回落到 Nomi。
 */
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Sidebar } from '../src/components/Sidebar';
import {
  agentLive,
  agentMenuOrder,
  autoAgentStrip,
  moveAgentInStrip,
  resolveAgentStrip,
  toggleAgentInStrip,
} from '../src/components/Sidebar/agentStrip';
import { HarnessTabsProvider } from '../src/contexts/HarnessTabsContext';
import {
  getAgentFilter,
  getAgentOrder,
  setAgentFilter,
  setAgentOrder,
  setChatMode,
} from '../src/services/chatPrefs';
import type { HarnessTabMeta } from '../src/services/harnessClient';
import type { HistorySession } from '../src/services/historyClient';
import { __setProjectsForTest, type Project } from '../src/services/projects';
import { CONVERSATION_BACKENDS } from '../src/types/chat';
import { CLI_BACKENDS } from '../src/utils/endpointBadge';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

const now = Date.now();
const proj = (id: string, name: string, primary: string): Project => ({
  id,
  name,
  primary,
  folders: [],
  createdAt: 1,
  updatedAt: 1,
});
const PROJECTS = [proj('p_app', 'app', '/work/app'), proj('p_api', 'api', '/work/api')];
const conv = (id: string, name: string, backend: string, age: number, extra = {}) => ({
  id,
  name,
  backend,
  createdAt: 1,
  updatedAt: now - age * 60_000,
  ...extra,
});
let convs: ReturnType<typeof conv>[] = [];

const hist = (backend: HistorySession['backend'], i: number): HistorySession => ({
  key: `${backend}:${backend}-${i}`,
  backend,
  sessionId: `${backend}-${i}`,
  title: `${backend} 历史 ${i}`,
  cwd: '/work/app',
  cwdMissing: false,
  updatedAt: now - i * 60_000,
});

/** 已装的 CLI：gemini / kimi / minimax / antigravity 都没装，不该出现在条与菜单里 */
const BINS: Record<string, string | null> = {
  claude: '/c',
  codex: '/x',
  grok: '/g',
  dsh: '/d',
  gemini: null,
  kimi: null,
};
/** 每个用例都可以换一套标签，用来验证提示灯 */
let tabList: Partial<HarnessTabMeta>[] = [];
/** 这份 mock 里装了哪些 CLI：竖排 rail 就排这几个（加上 Nomi） */
const INSTALLED_CLIS = CLI_BACKENDS.filter((b) => typeof BINS[b] === 'string');
/** 竖排 rail 一屏能看到的枚数：Nomi + 所有已装 CLI，不设上限 */
const RAIL_SIZE = INSTALLED_CLIS.length + 1;

const idleTab = (id: string, backend: string, extra: Partial<HarnessTabMeta> = {}) =>
  ({
    id,
    backend,
    cliSessionId: `s-${id}`,
    cwd: '/work/app',
    status: 'idle',
    unread: 0,
    finished: false,
    updatedAt: now,
    ...extra,
  }) as HarnessTabMeta;

vi.mock('../src/contexts/AiChatContext', () => {
  let api: unknown;
  return {
    useAiChat: () => {
      if (api) return api;
      const store = {
        upsertFromTab: () => undefined,
        removeByTabId: () => undefined,
        list: () => convs,
        currentId: () => 'n1',
        get: (id: string) => convs.find((x) => x.id === id),
        updateMeta: () => undefined,
        getMessages: () => [],
      };
      api = {
        state: {
          messages: [],
          ipcClient: {
            listConversations: async () => convs,
            currentConversationId: () => 'n1',
            switchConversation: async () => undefined,
            deleteConversation: async () => undefined,
            conversationStore: () => store,
          },
        },
        actions: { loadChatHistory: async () => undefined },
      };
      return api;
    },
  };
});

function mockIpc() {
  installFakeApi(
    vi.fn(async (ch: string, input?: Record<string, unknown>) => {
      if (ch === 'harness.tabs')
        return { tabs: tabList, activeTabId: 'main', running: 0, queued: 0 };
      if (ch === 'harness.state') return { backend: 'nomi', cwd: '/w', bins: BINS };
      if (ch === 'harness.recentCwds') return [];
      if (ch === 'history.list') {
        // 两端各有磁盘历史：用来验证本机历史与搜索也按 agent 隔离
        const b = input?.backend as HistorySession['backend'];
        if (b === 'claude') return { items: [hist('claude', 1)], nextOffset: null, hasMore: false };
        if (b === 'codex') return { items: [hist('codex', 2)], nextOffset: null, hasMore: false };
        return { items: [], nextOffset: null, hasMore: false };
      }
      return {};
    }),
  );
}

const mount = () =>
  render(
    <HarnessTabsProvider>
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />
    </HarnessTabsProvider>,
  );

const chipIds = () =>
  Array.from(document.querySelectorAll<HTMLElement>('[data-testid^="agent-filter-"]'))
    .map((x) => x.getAttribute('data-testid'))
    .filter(
      (x): x is string =>
        !!x &&
        x !== 'agent-filter-rail' &&
        x !== 'agent-filter-menu' &&
        x !== 'agent-filter-menu-panel',
    );

const rowTexts = () =>
  Array.from(document.querySelectorAll<HTMLElement>('[data-testid="history-item"]')).map(
    (x) => x.textContent ?? '',
  );

beforeEach(() => {
  setChatMode('dev');
  convs = [
    conv('n1', 'app nomi chat', 'nomi', 1, { projectId: 'p_app' }),
    conv('c1', 'api via claude', 'claude', 3, { tabId: 't1' }),
    conv('x1', 'app via codex', 'codex', 5, { tabId: 't2' }),
  ];
  tabList = [
    idleTab('t1', 'claude', { cwd: '/work/api', projectId: 'p_api' }),
    idleTab('t2', 'codex', { cwd: '/work/app', projectId: 'p_app' }),
  ];
  mockIpc();
  __setProjectsForTest(PROJECTS);
});
afterEach(() => {
  cleanup();
  localStorage.clear();
  resetFakeApi();
  vi.restoreAllMocks();
});

describe('agent 视图偏好', () => {
  it('没存过就是 null（界面按 Nomi 显示）；读写都落到 localStorage', () => {
    expect(getAgentFilter()).toBeNull();
    expect(getAgentOrder()).toBeNull();

    setAgentFilter('codex');
    expect(getAgentFilter()).toBe('codex');
    expect(localStorage.getItem('ai-chat:sidebarAgentFilter')).toBe('"codex"');

    setAgentFilter(null);
    expect(getAgentFilter()).toBeNull();

    setAgentOrder(['grok', 'claude']);
    expect(getAgentOrder()).toEqual(['grok', 'claude']);
    setAgentOrder(null);
    expect(getAgentOrder()).toBeNull();
  });

  it('Nomi 也能当视图目标；非法的 backend 不认', () => {
    setAgentFilter('nomi');
    expect(getAgentFilter()).toBe('nomi');
    setAgentFilter(null);
    localStorage.setItem('ai-chat:sidebarAgentFilter', '"external"');
    expect(getAgentFilter()).toBeNull();
    setAgentOrder(['nomi', 'codex', 'bogus'] as never);
    expect(getAgentOrder()).toEqual(['nomi', 'codex']);
  });

  it('把正在看的 agent 从条上收起来：视图回落到 Nomi（不会停在一个看不见的图标上）', () => {
    setAgentFilter('claude');
    setAgentOrder(['codex']);
    // 偏好清空，界面按 Nomi 显示
    expect(getAgentFilter()).toBeNull();
  });

  it('自动顺序：Nomi 打头，CLI 有会话的优先、会话多的在前，装几个排几个（不截断）', () => {
    const counts = { grok: 3, gemini: 1 };
    const auto = autoAgentStrip(CONVERSATION_BACKENDS, counts);
    // 内置 CLI 全在内置候选里（这里不负责过滤装没装，过滤在调用方）→ 全部排上，不设上限
    expect(auto).toEqual([
      'nomi',
      'grok',
      'gemini',
      ...CLI_BACKENDS.filter((b) => b !== 'grok' && b !== 'gemini'),
    ]);
  });

  it('resolveAgentStrip：Nomi 恒在第一枚，自定义只排后面的 CLI（保留仍存在的、不截断）', () => {
    expect(resolveAgentStrip(CONVERSATION_BACKENDS, null, {})).toEqual(
      autoAgentStrip(CONVERSATION_BACKENDS, {}),
    );
    expect(resolveAgentStrip(CONVERSATION_BACKENDS, ['grok', 'claude'], {})).toEqual([
      'nomi',
      'grok',
      'claude',
    ]);
    // 自定义里写了 Nomi：不会因此多出一枚，它本来就固定在第一位
    expect(resolveAgentStrip(CONVERSATION_BACKENDS, ['nomi', 'grok'], {})).toEqual([
      'nomi',
      'grok',
    ]);
    // CLI 全收起来：条上只剩 Nomi
    expect(resolveAgentStrip(CONVERSATION_BACKENDS, ['nomi'], {})).toEqual(['nomi']);
    // 自定义里有已经不在列表里的项：忽略；列了多少就排多少（全部都在）
    expect(resolveAgentStrip(['claude', 'codex'], ['gemini', 'codex'], {})).toEqual(['codex']);
    expect(
      resolveAgentStrip(
        CONVERSATION_BACKENDS,
        ['gemini', 'grok', 'dsh', 'codex', 'claude', 'kimi'],
        {},
      ),
    ).toEqual(['nomi', 'gemini', 'grok', 'dsh', 'codex', 'claude', 'kimi']);
  });

  it('resolveAgentStrip：当前视图的 agent 一定留在条上（被收起时补到末尾）', () => {
    const counts = { kimi: 9, minimax: 8 };
    expect(resolveAgentStrip(CONVERSATION_BACKENDS, null, counts, 'nomi')[0]).toBe('nomi');
    // 自定义顺序里没有 gemini（被收起）：但它正是当前视图 → 追加到末尾
    const pinned = resolveAgentStrip(CONVERSATION_BACKENDS, ['nomi', 'claude'], {}, 'gemini');
    expect(pinned).toEqual(['nomi', 'claude', 'gemini']);
  });

  it('toggleAgentInStrip：加回就排到末尾（不挤掉已显示的）；Nomi 收不起来也不挪；上下移一位', () => {
    const shown = ['nomi', 'claude', 'codex'];
    expect(toggleAgentInStrip(CONVERSATION_BACKENDS, shown, 'grok', true)).toEqual([
      'nomi',
      'claude',
      'codex',
      'grok',
    ]);
    // 已经很多枚了：继续加也不挤掉任何一枚
    expect(
      toggleAgentInStrip(
        CONVERSATION_BACKENDS,
        ['nomi', 'claude', 'codex', 'dsh', 'grok'],
        'gemini',
        true,
      ),
    ).toEqual(['nomi', 'claude', 'codex', 'dsh', 'grok', 'gemini']);
    expect(toggleAgentInStrip(CONVERSATION_BACKENDS, shown, 'codex', false)).toEqual([
      'nomi',
      'claude',
    ]);
    // Nomi：收不起来
    expect(toggleAgentInStrip(CONVERSATION_BACKENDS, shown, 'nomi', false)).toEqual(shown);

    expect(moveAgentInStrip(shown, 'codex', -1)).toEqual(['nomi', 'codex', 'claude']);
    // Nomi：不挪
    expect(moveAgentInStrip(shown, 'nomi', 1)).toEqual(shown);
    expect(agentMenuOrder(CONVERSATION_BACKENDS, shown).slice(0, 3)).toEqual(shown);
  });

  it('agentLive：多个会话在跑时取最后有更新的那个；都跑完取最近一个的结束状态', () => {
    const tabs = [
      idleTab('a', 'claude', { status: 'running', updatedAt: now - 5000 }),
      idleTab('b', 'claude', { status: 'queued', updatedAt: now }),
      idleTab('c', 'codex', { status: 'running', updatedAt: now }),
    ];
    // claude 一个在跑一个在排队：以最后有更新的那个（queued）为准
    expect(agentLive('claude', tabs)).toBe('queued');
    // 只有一个在跑就是 running
    expect(agentLive('codex', tabs)).toBe('running');
    // 没会话 / 完全没标签：不亮
    expect(agentLive('grok', tabs)).toBe('');
    // 都结束了：取最近那个的结束状态
    expect(
      agentLive('claude', [
        idleTab('a', 'claude', { updatedAt: now - 9000 }),
        idleTab('b', 'claude', { finished: true, updatedAt: now - 1000 }),
        idleTab('c', 'claude', { status: 'error', updatedAt: now - 20000 }),
      ]),
    ).toBe('done');
    // Nomi：有会话在跑就是 running，否则取最近那个会话的结束结果
    const nomi = [
      { id: 'n1', updatedAt: now },
      { id: 'n2', updatedAt: now - 1000 },
    ];
    expect(agentLive('nomi', [], { running: new Set(['n2']), convs: nomi })).toBe('running');
    expect(
      agentLive('nomi', [], { running: new Set(), outcomes: { n1: 'error' }, convs: nomi }),
    ).toBe('error');
    expect(agentLive('nomi', [], { convs: nomi })).toBe('');
  });
});

describe('CLI 模式的 agent 视图条', () => {
  it('CLI 模式渲染：Nomi 常驻第一枚且默认选中，只列已装的 CLI', async () => {
    const r = mount();
    await r.findByTestId('agent-filter-rail');
    await waitFor(() => expect(chipIds()).toHaveLength(RAIL_SIZE));
    expect(chipIds()[0]).toBe('agent-filter-nomi');
    expect(r.getByTestId('agent-filter-nomi').getAttribute('aria-pressed')).toBe('true');
    // 未安装的不进条
    for (const b of ['gemini', 'kimi', 'minimax', 'antigravity'])
      expect(r.queryByTestId(`agent-filter-${b}`)).toBeNull();
    // 条上其余都是已装的 CLI
    for (const id of chipIds().slice(1))
      expect(CLI_BACKENDS).toContain(id!.replace('agent-filter-', ''));
  });

  it('Agents 模式（普通模式）不渲染图标条', async () => {
    setChatMode('normal');
    const r = mount();
    await r.findByTestId('sidebar-panel');
    expect(r.queryByTestId('agent-filter-rail')).toBeNull();
  });

  it('默认就是 Nomi 的视图：列表、项目树、本机历史都不混别的 agent', async () => {
    const r = mount();
    await waitFor(() => expect(rowTexts().some((x) => x.includes('app nomi chat'))).toBe(true));
    // 只有 Nomi 这一条；Claude / Codex 的不在
    expect(rowTexts().filter((x) => x.includes('nomi chat'))).toHaveLength(1);
    expect(rowTexts().some((x) => x.includes('api via claude'))).toBe(false);
    expect(rowTexts().some((x) => x.includes('app via codex'))).toBe(false);
    // 项目树只留 Nomi 有会话的项目（p_api 只有 Codex 会话，收起来）
    expect(
      Array.from(r.queryAllByTestId('workspace-group')).map((g) => g.getAttribute('data-project')),
    ).toEqual(['p_app']);
    // Nomi 没有磁盘历史：这一段整段不出现
    expect(r.queryByTestId('history-session-item')).toBeNull();
  });

  it('点一枚切到它的视图，再点 Nomi 切回来（偏好不会被清成「全部」）', async () => {
    const r = mount();
    await waitFor(() => expect(rowTexts().some((x) => x.includes('app nomi chat'))).toBe(true));

    fireEvent.click(r.getByTestId('agent-filter-claude'));
    await waitFor(() => expect(getAgentFilter()).toBe('claude'));
    await waitFor(() => expect(rowTexts().some((x) => x.includes('api via claude'))).toBe(true));
    expect(rowTexts().some((x) => x.includes('nomi chat'))).toBe(false);
    expect(
      Array.from(r.queryAllByTestId('workspace-group')).map((g) => g.getAttribute('data-project')),
    ).toEqual(['p_api']);

    fireEvent.click(r.getByTestId('agent-filter-nomi'));
    await waitFor(() => expect(getAgentFilter()).toBe('nomi'));
    await waitFor(() => expect(rowTexts().some((x) => x.includes('nomi chat'))).toBe(true));
    expect(rowTexts().some((x) => x.includes('api via claude'))).toBe(false);
  });

  it('切到没有会话的 agent：列表为空，不写说明文字', async () => {
    const r = mount();
    await waitFor(() => expect(rowTexts().some((x) => x.includes('nomi chat'))).toBe(true));
    fireEvent.click(r.getByTestId('agent-filter-grok'));
    await waitFor(() => expect(rowTexts()).toHaveLength(0));
    // 空态文案已下线：这一列空着就行
    expect(r.queryByTestId('conversation-list-empty')).toBeNull();
    expect(r.queryAllByTestId('workspace-group')).toHaveLength(0);
    expect(r.queryByTestId('workspace-recent')).toBeNull();
  });

  it('设置菜单只列已装的 agent（未安装的不能加回来，也不能调序）', async () => {
    const r = mount();
    await r.findByTestId('agent-filter-rail');
    fireEvent.click(r.getByTestId('agent-filter-menu'));
    const panel = await r.findByTestId('agent-filter-menu-panel');
    expect(panel.textContent).toContain('点图标切到那个 agent 的视图');
    for (const b of ['claude', 'codex', 'grok', 'dsh', 'nomi'])
      expect(r.queryByTestId(`agent-hide-${b}`)).toBeTruthy();
    for (const b of ['gemini', 'kimi', 'minimax', 'antigravity'])
      expect(r.queryByTestId(`agent-hide-${b}`)).toBeNull();
  });

  it('设置菜单：收起某一枚后能加回来；收起正在看的 agent 时视图回落到 Nomi', async () => {
    const r = mount();
    await waitFor(() => expect(rowTexts().some((x) => x.includes('nomi chat'))).toBe(true));
    fireEvent.click(r.getByTestId('agent-filter-claude'));
    await waitFor(() => expect(getAgentFilter()).toBe('claude'));

    fireEvent.click(r.getByTestId('agent-filter-menu'));
    await r.findByTestId('agent-filter-menu-panel');
    fireEvent.click(r.getByTestId('agent-hide-claude'));
    await waitFor(() => expect(r.queryByTestId('agent-filter-claude')).toBeNull());
    expect(getAgentOrder()).not.toContain('claude');
    // 视图回落到 Nomi，列表只剩 Nomi 会话
    expect(getAgentFilter()).toBeNull();
    await waitFor(() => expect(rowTexts().some((x) => x.includes('nomi chat'))).toBe(true));
    expect(rowTexts().some((x) => x.includes('api via claude'))).toBe(false);

    fireEvent.click(r.getByTestId('agent-hide-claude'));
    await waitFor(() => expect(r.getByTestId('agent-filter-claude')).toBeTruthy());
    expect(chipIds()).toHaveLength(RAIL_SIZE);
  });

  it('设置菜单：左右调序写入自定义顺序（Nomi 不挪），恢复后回到自动顺序', async () => {
    const r = mount();
    await r.findByTestId('agent-filter-rail');
    fireEvent.click(r.getByTestId('agent-filter-menu'));
    await r.findByTestId('agent-filter-menu-panel');

    // Nomi 常驻第一枚：它的收起/左右移都是置灰的
    expect((r.getByTestId('agent-hide-nomi') as HTMLButtonElement).disabled).toBe(true);
    expect((r.getByTestId('agent-order-down-nomi') as HTMLButtonElement).disabled).toBe(true);

    const first = chipIds()[1]!.replace('agent-filter-', '');
    // 紧跟常驻 Nomi 之后的第一个 CLI：上移按钮必须禁用且无法移越 Nomi
    expect((r.getByTestId(`agent-order-up-${first}`) as HTMLButtonElement).disabled).toBe(true);
    expect(moveAgentInStrip(['nomi', 'claude', 'codex'], 'claude', -1)).toEqual([
      'nomi',
      'claude',
      'codex',
    ]);
    fireEvent.click(r.getByTestId(`agent-order-down-${first}`));
    await waitFor(() => expect(chipIds()[1]).not.toBe(`agent-filter-${first}`));
    expect(chipIds()[0]).toBe('agent-filter-nomi');
    expect(getAgentOrder()).toBeTruthy();

    fireEvent.click(r.getByTestId('agent-order-reset'));
    await waitFor(() => expect(getAgentOrder()).toBeNull());
  });

  it('「其他对话」（没项目的会话）也按 agent 隔离', async () => {
    convs = [
      conv('n1', 'app nomi chat', 'nomi', 1, { projectId: 'p_app' }),
      conv('o1', 'loose claude', 'claude', 7),
      conv('o2', 'loose codex', 'codex', 8),
    ];
    const r = mount();
    await waitFor(() => expect(rowTexts().some((x) => x.includes('nomi chat'))).toBe(true));
    // 默认 Nomi 视图：两个「其他对话」的裸会话都不出来
    expect(rowTexts().some((x) => x.includes('loose claude'))).toBe(false);
    expect(rowTexts().some((x) => x.includes('loose codex'))).toBe(false);

    fireEvent.click(r.getByTestId('agent-filter-claude'));
    await waitFor(() => expect(getAgentFilter()).toBe('claude'));
    await waitFor(() => expect(rowTexts().some((x) => x.includes('loose claude'))).toBe(true));
    expect(rowTexts().some((x) => x.includes('loose codex'))).toBe(false);
    // 项目分组跟着收起（p_app 只剩 Nomi 的会话）
    expect(rowTexts().some((x) => x.includes('nomi chat'))).toBe(false);
  });

  it('本机历史 / 搜索都跟着当前 agent 隔离', async () => {
    const r = mount();
    await r.findByTestId('agent-filter-rail');
    fireEvent.click(r.getByTestId('agent-filter-claude'));
    await waitFor(() => expect(getAgentFilter()).toBe('claude'));
    await waitFor(() => expect(r.getAllByTestId('history-session-item')).toHaveLength(1));
    expect(r.getByTestId('history-session-item').textContent).toContain('claude 历史');

    // 搜索索引也只索引当前 agent：codex 的历史搜不到，claude 的能搜到
    fireEvent.click(r.getByTestId('sidebar-search-toggle'));
    const input = r.getByTestId('sidebar-search-input') as HTMLInputElement;
    fireEvent.change(input, { target: { value: 'codex' } });
    await waitFor(() => expect(r.queryAllByTestId('search-result')).toHaveLength(0));
    fireEvent.change(input, { target: { value: 'claude 历史' } });
    await waitFor(() =>
      expect(r.queryAllByTestId('search-result').map((x) => x.textContent ?? '')).toEqual([
        expect.stringContaining('claude 历史'),
      ]),
    );
  });

  it('图标正下方的小提示灯：会话在跑就亮 running，都结束按最近一个的状态', async () => {
    tabList = [
      idleTab('t1', 'claude', { status: 'running', updatedAt: now - 1000 }),
      idleTab('t2', 'claude', { status: 'running', updatedAt: now }),
    ];
    const r = mount();
    await r.findByTestId('agent-filter-rail');
    await waitFor(() =>
      expect(r.getByTestId('agent-live-claude').getAttribute('data-live')).toBe('running'),
    );
    // 没有活动的 agent 不亮
    expect(r.queryByTestId('agent-live-codex')).toBeNull();
    expect(r.queryByTestId('agent-live-grok')).toBeNull();

    cleanup();
    tabList = [idleTab('t1', 'claude', { finished: true, updatedAt: now })];
    const r2 = mount();
    await r2.findByTestId('agent-filter-rail');
    await waitFor(() =>
      expect(r2.getByTestId('agent-live-claude').getAttribute('data-live')).toBe('done'),
    );

    // Nomi 提示灯不被更新的 CLI 会话误熄灭；委派子任务不点亮 CLI 图标
    expect(
      agentLive('nomi', [], {
        running: new Set(),
        outcomes: { n1: 'done' },
        convs: [
          { id: 'n1', backend: 'nomi', updatedAt: now - 5000 },
          { id: 'c1', backend: 'claude', updatedAt: now },
        ],
      }),
    ).toBe('done');
    expect(
      agentLive('claude', [
        idleTab('d1', 'claude', {
          status: 'running',
          delegation: { by: 'nomi', goal: 'sub', approvals: { asked: 0, denied: 0, timedOut: 0 } },
          updatedAt: now,
        }),
      ]),
    ).toBe('');
  });
});
