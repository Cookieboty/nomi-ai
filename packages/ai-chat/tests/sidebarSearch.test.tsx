// @vitest-environment happy-dom
import { applyLocale } from '@nomi-ai/ui';
import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Sidebar } from '../src/components/Sidebar';
import { HarnessTabsProvider } from '../src/contexts/HarnessTabsContext';
import { setChatMode, setGroupByWorkspace, setAgentFilter } from '../src/services/chatPrefs';
import { HISTORY_MAX_ITEMS, type HistorySession } from '../src/services/historyClient';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

const now = Date.now();
const conv = (id: string, name: string, backend: string, age: number, extra = {}) => ({
  id,
  name,
  backend,
  createdAt: 1,
  updatedAt: now - age * 60_000,
  ...extra,
});
let convs: ReturnType<typeof conv>[] = [];
let currentId = 'n1';
const switchConversation = vi.fn(async () => undefined);
const listConversations = vi.fn(async () => convs);
const FIRST: Record<string, string> = { n2: '帮我整理 login 日志，按天归档' };

// 与生产一致：state.ipcClient 与 conversationStore() 是稳定引用。每次调用都返回新对象会让
// Sidebar 的 refresh effect 每次渲染都重跑（每秒数千次），慢的 CI 机器上把其他等待拖到超时。
vi.mock('../src/contexts/AiChatContext', () => {
  let api: unknown;
  return {
    useAiChat: () => {
      if (api) return api;
      const store = {
        upsertFromTab: () => undefined,
        removeByTabId: () => undefined,
        list: () => convs,
        currentId: () => currentId,
        ensureCurrent: () => currentId ?? 'new',
        get: (id: string) => convs.find((x) => x.id === id),
        updateMeta: () => undefined,
        getMessages: (id: string) => (FIRST[id] ? [{ role: 'user', content: FIRST[id] }] : []),
        firstUserPreview: (id: string) => FIRST[id] ?? '',
      };
      api = {
        state: {
          messages: [],
          ipcClient: {
            listConversations,
            currentConversationId: () => currentId,
            switchConversation,
            conversationStore: () => store,
          },
        },
        actions: { loadChatHistory: async () => undefined },
      };
      return api;
    },
  };
});

const h = (backend: HistorySession['backend'], i: number, o: Partial<HistorySession> = {}) =>
  ({
    key: `${backend}:${i}`,
    backend,
    sessionId: `${backend}-${i}`,
    title: `${backend} task ${i}`,
    cwd: '/work/app',
    cwdMissing: false,
    updatedAt: now - (i + 10) * 60_000,
    ...o,
  }) as HistorySession;

let indexPages: Record<string, HistorySession[][]> = {};
type Input = {
  id?: string;
  backend?: string;
  sessionId?: string;
  options?: { offset?: number; limit?: number };
};
let calls: Array<[string, Input]> = [];

function mockIpc() {
  calls = [];
  const invoke = vi.fn(async (ch: string, input?: Input) => {
    calls.push([ch, input ?? {}]);
    if (ch === 'harness.tabs')
      return {
        tabs: [
          { id: 't1', backend: 'claude', cwd: '/work/pay-service', status: 'idle', unread: 0 },
        ],
        activeTabId: 'main',
        running: 0,
        queued: 0,
      };
    if (ch === 'harness.state')
      return { backend: 'nomi', cwd: '/w', bins: { claude: '/c', codex: '/x', dsh: null } };
    if (ch === 'harness.recentCwds') return [];
    if (ch === 'history.list') {
      const b = input?.backend;
      return {
        items: b === 'claude' ? [h('claude', 1)] : b === 'codex' ? [h('codex', 2)] : [],
        nextOffset: null,
        hasMore: false,
      };
    }
    if (ch === 'history.index') {
      const b = String(input?.backend);
      const o = input?.options ?? {};
      const pages = indexPages[b] ?? [[]];
      // offset 是文件游标：每页 20 条（与后端 HISTORY_PAGE_SIZE 一致）
      const pi = (o.offset ?? 0) / 20;
      const items = pages[pi] ?? [];
      const more = pi + 1 < pages.length;
      return { items, nextOffset: more ? (o.offset ?? 0) + 20 : null, hasMore: more };
    }
    if (ch === 'history.open') return { ok: true };
    return {};
  });
  installFakeApi(invoke);
}

/** 「本机历史」默认折叠：这里的用例要看历史行，挂载后自动点开一次 */
const mount = (onNewChat = vi.fn()) => {
  const r = render(
    <HarnessTabsProvider>
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={onNewChat} />
    </HarnessTabsProvider>,
  );
  void r
    .findByTestId('cli-history-toggle')
    .then((t) => {
      if (t.getAttribute('aria-expanded') === 'false') fireEvent.click(t);
    })
    .catch(() => undefined);
  return r;
};

const type = async (r: ReturnType<typeof mount>, text: string) => {
  fireEvent.click(r.getByTestId('sidebar-search-toggle'));
  const input = r.getByTestId('sidebar-search-input') as HTMLInputElement;
  fireEvent.change(input, { target: { value: text } });
  return input;
};
const titles = (r: ReturnType<typeof mount>) =>
  r.queryAllByTestId('search-result').map((x) => x.textContent ?? '');

beforeEach(() => {
  setChatMode('dev');
  currentId = 'n1';
  switchConversation.mockClear();
  listConversations.mockClear();
  convs = [
    conv('n1', '周报', 'nomi', 1),
    conv('n2', '今天的待办', 'nomi', 2),
    conv('n3', '登录页样式', 'nomi', 3),
    conv('c1', 'Refactor login flow', 'claude', 4, { tabId: 't1' }),
  ];
  indexPages = {
    claude: [[h('claude', 1), h('claude', 5, { title: 'Fix payment webhook' })]],
    codex: [[h('codex', 2)]],
  };
  mockIpc();
});
afterEach(() => {
  cleanup();
  localStorage.clear();
  resetFakeApi();
});

describe('sidebar search', () => {
  it('top row: 新建会话 button (icon + text) on the left, search icon on the right', async () => {
    setGroupByWorkspace(false);
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    // 端信息卡只留图标，不再有端名文本
    expect(r.getAllByTestId('endpoint-icon-nomi').length).toBeGreaterThan(0);
    expect(r.getByTestId('sidebar-search-toggle').getAttribute('aria-label')).toBe('搜索对话');
    const nb = r.getByTestId('new-chat');
    expect(nb.getAttribute('aria-label')).toBe('新建会话');
    expect(nb.hasAttribute('title')).toBe(false); // 不加悬停提示
    expect(nb.textContent).toBe('新建会话'); // 图标 + 文字
  });

  it('settles after mount instead of refreshing the list in a loop', async () => {
    // 本机历史只跟随当前 agent：切到 claude 的视图才有磁盘历史行
    setAgentFilter('claude');
    const r = mount();
    // 全量并行（尤其 Windows runner）时首批行可能晚于默认的 1s 才出现
    await waitFor(() => r.getAllByTestId('history-session-item'), { timeout: 5_000 });
    // 挂载时几路数据（会话、标签、磁盘历史）各自到达，各自可能触发一次刷新；全量并行时它们会晚于首批行出现，
    // 落进下面的观察窗口。先等调用数停下来（100ms 内不再增长）：真在循环刷新时它永远停不下来，这一步就会超时失败
    const sleep = (ms: number) => act(() => new Promise<void>((res) => setTimeout(res, ms)));
    await waitFor(
      async () => {
        const n = listConversations.mock.calls.length;
        await sleep(100);
        expect(listConversations.mock.calls.length).toBe(n);
      },
      { timeout: 5_000 },
    );
    const settled = listConversations.mock.calls.length;
    await sleep(300);
    expect(listConversations.mock.calls.length - settled).toBeLessThanOrEqual(2);
  });

  it('filters in real time (150ms debounce) over title, first message, workspace and endpoint name', async () => {
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    const input = await type(r, '登录');
    // 防抖：立刻还在原列表
    expect(r.queryAllByTestId('search-result')).toHaveLength(0);
    await waitFor(() => expect(titles(r).some((t) => t.includes('登录页样式'))).toBe(true));
    expect(r.getByRole('search')).toBeTruthy();
    expect(r.getByRole('listbox')).toBeTruthy();
    // 首条用户消息（Nomi 会话 n2）
    fireEvent.change(input, { target: { value: '按天归档' } });
    await waitFor(() => expect(titles(r)[0] ?? '').toContain('今天的待办'));
    expect(titles(r)).toHaveLength(1);
    // 工作区路径 / 端点名 / 磁盘历史都在 claude 的视图里
    act(() => setAgentFilter('claude'));
    fireEvent.change(input, { target: { value: 'pay-service' } });
    await waitFor(() => expect(titles(r)[0] ?? '').toContain('Refactor login flow'));
    expect(titles(r)).toHaveLength(1);
    // 端点名（当前视图只有 claude 这一个 agent）
    fireEvent.change(input, { target: { value: 'claude code' } });
    await waitFor(() => expect(titles(r).length).toBeGreaterThanOrEqual(1));
    // 磁盘历史（来自主进程索引）
    fireEvent.change(input, { target: { value: 'webhook' } });
    await waitFor(() => expect(titles(r)[0] ?? '').toContain('Fix payment webhook'));
    expect(r.getByTestId('search-result').getAttribute('data-kind')).toBe('hist');
  });

  it('搜索范围跟着视图走：换一个 agent 就只搜它的会话', async () => {
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    const input = await type(r, 'login');
    // 默认看 Nomi：claude 那条 Refactor login flow 搜不到
    await waitFor(() =>
      expect(titles(r).some((t) => t.includes('Refactor login flow'))).toBe(false),
    );
    // 切到 claude：同一个关键词命中了
    act(() => setAgentFilter('claude'));
    await waitFor(() =>
      expect(titles(r).some((t) => t.includes('Refactor login flow'))).toBe(true),
    );
    fireEvent.change(input, { target: { value: '周报' } });
    await waitFor(() => expect(r.getByTestId('sidebar-search-empty')).toBeTruthy());
  });

  it('highlights the matched fragment', async () => {
    setAgentFilter('claude');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    await type(r, 'login');
    // 搜索窗挂在 body 上（不在侧栏容器里）
    await waitFor(() => expect(document.querySelectorAll('mark').length).toBeGreaterThan(0));
    expect(document.querySelector('mark')!.textContent!.toLowerCase()).toBe('login');
  });

  it('keyboard: ↑/↓ moves, Enter opens, Esc clears then closes', async () => {
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    const input = await type(r, '登录');
    await waitFor(() => r.getAllByTestId('search-result'));
    fireEvent.keyDown(input, { key: 'ArrowDown' });
    fireEvent.keyDown(input, { key: 'ArrowUp' });
    fireEvent.keyDown(input, { key: 'Enter' });
    await waitFor(() => expect(switchConversation).toHaveBeenCalledWith('n3'));
    // 打开结果后搜索窗关掉；再开一次看 Esc：先清空再关闭
    expect(r.queryByTestId('sidebar-search')).toBeNull();
    const again = await type(r, '登录');
    fireEvent.keyDown(again, { key: 'Escape' });
    expect((r.getByTestId('sidebar-search-input') as HTMLInputElement).value).toBe('');
    fireEvent.keyDown(r.getByTestId('sidebar-search-input'), { key: 'Escape' });
    expect(r.queryByTestId('sidebar-search-input')).toBeNull();
    expect(r.getByTestId('sidebar-search-toggle')).toBeTruthy();
  });

  it('clicking a disk-history result opens it through the main process', async () => {
    setAgentFilter('claude');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    await type(r, 'webhook');
    await waitFor(() => r.getByTestId('search-result'));
    fireEvent.click(r.getByTestId('search-result'));
    await waitFor(() =>
      expect(calls.some(([c, a]) => c === 'history.open' && a.sessionId === 'claude-5')).toBe(true),
    );
  });

  it('a session known to both the paged list and the index appears once', async () => {
    setAgentFilter('claude');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-session-item'));
    await type(r, 'claude task 1');
    await waitFor(() => r.getAllByTestId('search-result'));
    const keys = r
      .getAllByTestId('search-result')
      .map((x) => x.getAttribute('data-session-id'))
      .filter(Boolean);
    expect(new Set(keys).size).toBe(keys.length);
    expect(keys.filter((k) => k === 'claude-1')).toHaveLength(1);
  });

  it('hides local history when the same CLI session is already mirrored in conversations', async () => {
    convs = convs.map((c) => (c.id === 'c1' ? { ...c, cliSessionId: '1' } : c));
    setAgentFilter('claude');
    const r = mount();
    // 镜像后那一条盘上历史被藏起来（同一个会话不重复出现）
    await waitFor(() =>
      expect(
        r.queryAllByTestId('history-item').some((x) => x.textContent?.includes('login flow')),
      ).toBe(true),
    );
    expect(
      r.queryAllByTestId('history-session-item').some((x) => x.dataset.sessionId === 'claude-1'),
    ).toBe(false);

    await type(r, 'claude task 1');
    await waitFor(() => r.getByTestId('sidebar-search-empty'));
    expect(r.queryAllByTestId('search-result')).toHaveLength(0);
  });

  it('no match: empty state, and "搜索更早的历史" fetches the next page', async () => {
    indexPages.claude = [[h('claude', 1)], [h('claude', 7, { title: 'ancient zebra migration' })]];
    setAgentFilter('claude');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    // 第一页没有 zebra → 空态且可加载更早（等第一页加载完、按钮出现）
    await type(r, 'zebra');
    await waitFor(() => r.getByTestId('sidebar-search-more'));
    expect(r.getByTestId('sidebar-search-empty').textContent).toBe('没有匹配的会话');
    // 点「搜索更早的历史」取下一页 → 命中
    fireEvent.click(r.getByTestId('sidebar-search-more'));
    await waitFor(() => expect(titles(r).some((t) => t.includes('zebra'))).toBe(true));
    fireEvent.change(r.getByTestId('sidebar-search-input'), { target: { value: 'qqqqzzzz' } });
    await waitFor(() => r.getByTestId('sidebar-search-empty'));
    expect(r.getByTestId('sidebar-search-empty').textContent).toBe('没有匹配的会话');
  });

  it('搜索只覆盖当前视图的 agent，不会把别的 agent 的会话搜出来', async () => {
    setAgentFilter('claude');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    await type(r, 'task');
    await waitFor(() => r.getAllByTestId('search-result'));
    const backends = new Set(
      r.getAllByTestId('search-result').map((x) => x.getAttribute('data-backend')),
    );
    expect(backends).toEqual(new Set(['claude']));
  });

  it('search state does not break the context menu', async () => {
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    await type(r, '周报');
    const row = await waitFor(() => r.getByTestId('search-result'));
    fireEvent.contextMenu(row);
    await waitFor(() =>
      expect(r.container.ownerDocument.querySelector('[role="menu"]')).toBeTruthy(),
    );
  });
});

describe('large history', () => {
  it('搜索时先取第一页（20），「搜索更早的历史」逐页加载，最多索引到每端硬上限条', async () => {
    const pages = HISTORY_MAX_ITEMS / 20;
    const page = (p: number) =>
      Array.from({ length: 20 }, (_, i) => h('claude', p * 20 + i, { title: `bulk ${p}-${i}` }));
    // 比硬上限多一页，但前端只索引到第 HISTORY_MAX_ITEMS 条
    indexPages = { claude: Array.from({ length: pages + 1 }, (_, p) => page(p)), codex: [[]] };
    setAgentFilter('claude');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    await type(r, 'qqqzzzxxx');
    await waitFor(() => r.getByTestId('sidebar-search-empty'));
    // 空态可能先于索引请求渲染（慢机器上更明显），等请求记录到再断言
    await waitFor(() =>
      expect(
        calls.filter(([c, a]) => c === 'history.index' && a.backend === 'claude'),
      ).toHaveLength(1),
    );
    // 逐页点到最后一页为止：累计到硬上限后前端主动收尾，按钮消失。
    // loading 期间按钮是 disabled，需要等它恢复可用再点
    const clickMoreWhenEnabled = async () => {
      await waitFor(() =>
        expect((r.getByTestId('sidebar-search-more') as HTMLButtonElement).disabled).toBe(false),
      );
      fireEvent.click(r.getByTestId('sidebar-search-more'));
    };
    for (let p = 1; p < pages; p++) {
      const off = p * 20;
      await clickMoreWhenEnabled();
      await waitFor(() =>
        expect(
          calls.filter(([c, a]) => c === 'history.index' && a.options?.offset === off),
        ).toHaveLength(1),
      );
    }
    // 到硬上限；多出来的那一页不会再被请求
    expect(calls.filter(([c, a]) => c === 'history.index' && a.backend === 'claude')).toHaveLength(
      pages,
    );
    await waitFor(() => expect(r.queryByTestId('sidebar-search-more')).toBeNull());
  }, 30_000);

  it('renders at most 100 results at once (the rest narrows via paging)', async () => {
    // 当前视图只有 claude：首页 20 条同名命中，后面还有更早的页
    const makePages = () =>
      [0, 1, 2, 3, 4].map((p) =>
        Array.from({ length: 20 }, (_, i) =>
          h('claude', p * 20 + i, {
            key: `claude:${p * 20 + i}`,
            title: `same title ${p * 20 + i}`,
          }),
        ),
      );
    indexPages = { claude: makePages(), codex: [[]] };
    setAgentFilter('claude');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    await type(r, 'same title');
    await waitFor(() => expect(r.getAllByTestId('search-result').length).toBeGreaterThan(0));
    // 一次最多显示 100 条（MAX_RESULTS），超出的靠分页与关键词收窄
    expect(r.getAllByTestId('search-result').length).toBeLessThanOrEqual(100);
    expect(r.getByTestId('sidebar-search-more')).toBeTruthy();
  }, 60_000);
});

describe('normal mode: Nomi only', () => {
  beforeEach(() => setChatMode('normal'));

  it('hides the all/by-endpoint switch, CLI sessions and the history group; new chat is direct', async () => {
    // 新建按钮在合并列表的标题上（按项目分组时侧栏标题上没有新建，项目行上有）
    setGroupByWorkspace(false);
    localStorage.setItem('ai-chat:conversationListView', 'by-endpoint');
    const onNewChat = vi.fn();
    const r = mount(onNewChat);
    await waitFor(() => expect(r.getAllByTestId('history-item')).toHaveLength(3));
    expect(r.queryByTestId('list-view-all')).toBeNull();
    expect(r.queryByTestId('cli-history')).toBeNull();
    expect(r.queryAllByTestId('history-item').every((x) => x.dataset.backend === 'nomi')).toBe(
      true,
    );
    fireEvent.click(r.getByTestId('new-chat'));
    await waitFor(() => expect(onNewChat).toHaveBeenCalled());
    expect(r.queryByTestId('new-chat-menu')).toBeNull();
    expect(calls.some(([c]) => c === 'history.list' || c === 'history.index')).toBe(false);
  });

  it('search only covers Nomi conversations', async () => {
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    await type(r, 'login');
    await waitFor(() => expect(r.queryAllByTestId('search-result').length).toBeGreaterThan(0));
    expect(
      r.getAllByTestId('search-result').every((x) => x.getAttribute('data-backend') === 'nomi'),
    ).toBe(true);
    expect(calls.some(([c]) => c === 'history.index')).toBe(false);
  });

  it('switching back to dev mode brings the CLI sessions and history group back', async () => {
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    expect(r.queryByTestId('list-view-all')).toBeNull();
    act(() => setChatMode('dev'));
    // 切回开发模式只是恢复顶部 agent 图标条与本机历史，不恢复端点筛选
    await waitFor(() => expect(r.getByTestId('agent-filter-rail')).toBeTruthy());
    act(() => setAgentFilter('claude'));
    await waitFor(() => expect(r.getByTestId('cli-history')).toBeTruthy());
    expect(r.queryByTestId('endpoint-rail')).toBeNull();
    expect(r.queryByTestId('list-view-all')).toBeNull();
  });
});

describe('normal mode: current CLI conversation is swapped for a Nomi one', () => {
  it('switches to the most recent Nomi conversation when the selected one is a CLI session', async () => {
    currentId = 'c1';
    setChatMode('normal');
    mount();
    await waitFor(() => expect(switchConversation).toHaveBeenCalledWith('n1'));
  });

  it('does nothing when the selected conversation is already a Nomi one', async () => {
    currentId = 'n2';
    setChatMode('normal');
    const r = mount();
    await waitFor(() => r.getAllByTestId('history-item'));
    expect(switchConversation).not.toHaveBeenCalled();
  });
});

describe('侧栏随语言刷新', () => {
  afterEach(() => applyLocale('zh-CN'));
  it('memo 的 Sidebar props 不变时，切到 English 后按钮文案也会刷新', async () => {
    applyLocale('zh-CN');
    const r = mount();
    const btn = r.getByTestId('sidebar-search-toggle');
    expect(btn.getAttribute('aria-label')).toBe('搜索对话');
    // 先等初始的异步刷新全部落定，排除它们顺带触发的重渲染
    await act(async () => {
      await new Promise((r) => setTimeout(r, 50));
    });
    act(() => applyLocale('en'));
    expect(r.getByTestId('sidebar-search-toggle').getAttribute('aria-label')).toBe(
      'Search conversations',
    );
  });
});
