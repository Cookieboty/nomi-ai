// @vitest-environment happy-dom
import { EXIT_MS } from '@nomi-ai/ui';
import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Sidebar } from '../src/components/Sidebar';
import sidebarStyles from '../src/components/Sidebar/index.module.css';
import { setChatMode } from '../src/services/chatPrefs';

// 会话面板的收回动画比通用退出动画长（Sidebar 里 usePresence(…, 220)，和 .panel[data-closing] 的 0.2s 对齐）
const PANEL_EXIT_MS = Math.max(EXIT_MS, 220);

const list = [
  { id: 'a', name: '修复登录', backend: 'codex', createdAt: 1, updatedAt: Date.now(), tabId: 't1' },
  { id: 'b', name: '聊聊天气', backend: 'nomi', createdAt: 1, updatedAt: Date.now() - 1000 },
  {
    id: 'b2',
    name: '架构探讨',
    backend: 'nomi',
    runtimeBackend: 'claude',
    createdAt: 1,
    updatedAt: Date.now() - 1500,
  },
  {
    id: 'b3',
    name: '自定义底座聊',
    backend: 'nomi',
    runtimeBackend: 'custom-acp',
    createdAt: 1,
    updatedAt: Date.now() - 1800,
  },
  { id: 'c', name: '重构模块', backend: 'claude', createdAt: 1, updatedAt: Date.now() - 2000 },
];

// 返回稳定引用（与生产一致）；每次新对象会让 Sidebar 的 refresh effect 每次渲染都重跑
vi.mock('../src/contexts/AiChatContext', () => {
  const api = {
    state: {
      messages: [],
      ipcClient: {
        listConversations: async () => list,
        currentConversationId: () => 'b',
        conversationStore: () => undefined,
      },
    },
    actions: {},
  };
  return { useAiChat: () => api };
});

beforeEach(() => setChatMode('dev'));
afterEach(() => {
  cleanup();
  localStorage.clear();
});

describe('Sidebar rows', () => {
  it('the rail starts with 对话 (no logo); the panel top row is 新建会话 on the left and search on the right, no mode menu', async () => {
    const props = { onToggle: vi.fn(), onNewChat: () => undefined };
    const view = render(<Sidebar {...props} collapsed={false} />);
    expect(view.queryByTestId('sidebar-toggle')).toBeNull();
    expect(view.queryByTestId('sidebar-brand-mark')).toBeNull();
    expect(view.queryByTestId('chat-mode-trigger')).toBeNull();
    const top = view.getByTestId('new-chat').parentElement!.parentElement!;
    const buttons = Array.from(top.querySelectorAll('button'));
    expect(buttons[0]!.textContent).toBe('新建会话');
    expect(buttons[buttons.length - 1]!.getAttribute('data-testid')).toBe('sidebar-search-toggle');
    expect(view.getByTestId('nav-chats').getAttribute('aria-current')).toBe('page');

    view.rerender(<Sidebar {...props} collapsed />);
    // 收起时先放完收回动画再卸载
    await waitFor(() => expect(view.queryByTestId('sidebar-panel')).toBeNull());
    expect(view.getByTestId('nav-chats')).toBeTruthy();
  });

  it('collapsed: hovering 对话 on the rail floats the chat panel; leaving or Esc hides it', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const view = render(
      <Sidebar collapsed onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    expect(view.queryByTestId('sidebar-panel')).toBeNull();
    fireEvent.mouseEnter(view.getByTestId('nav-chats'));
    expect(view.getByTestId('sidebar-panel').getAttribute('data-floating')).toBe('true');
    expect(view.getByTestId('chat-sidebar').classList.contains(sidebarStyles.collapsed)).toBe(true);
    // 移出侧栏稍等一下才收起；中途回来不收
    fireEvent.mouseLeave(view.getByTestId('chat-sidebar'));
    fireEvent.mouseEnter(view.getByTestId('chat-sidebar'));
    vi.advanceTimersByTime(400);
    expect(view.getByTestId('sidebar-panel')).toBeTruthy();
    fireEvent.mouseLeave(view.getByTestId('chat-sidebar'));
    act(() => void vi.advanceTimersByTime(400));
    // 收起退场期间必须保持浮层定位与 52px 侧栏宽度，绝不掉回文档流挤动右侧卡片
    expect(view.getByTestId('sidebar-panel').hasAttribute('data-closing')).toBe(true);
    expect(view.getByTestId('sidebar-panel').getAttribute('data-floating')).toBe('true');
    expect(view.getByTestId('chat-sidebar').classList.contains(sidebarStyles.collapsed)).toBe(true);
    act(() => void vi.advanceTimersByTime(PANEL_EXIT_MS));
    expect(view.queryByTestId('sidebar-panel')).toBeNull();
    fireEvent.mouseEnter(view.getByTestId('nav-chats'));
    fireEvent.keyDown(window, { key: 'Escape' });
    act(() => void vi.advanceTimersByTime(PANEL_EXIT_MS));
    expect(view.queryByTestId('sidebar-panel')).toBeNull();
    vi.useRealTimers();
  });

  it('floating state resets when sidebar expands, so collapsing again cleanly unmounts the panel', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const props = { onToggle: () => undefined, onNewChat: () => undefined };
    const view = render(<Sidebar {...props} collapsed />);
    fireEvent.mouseEnter(view.getByTestId('nav-chats'));
    expect(view.getByTestId('sidebar-panel').getAttribute('data-floating')).toBe('true');

    // 浮层打开时展开侧栏，切为停靠面板
    view.rerender(<Sidebar {...props} collapsed={false} />);
    expect(view.getByTestId('sidebar-panel').hasAttribute('data-floating')).toBe(false);

    // 再次收起后应正常退场并卸载，不残留上次的浮层 open 状态
    view.rerender(<Sidebar {...props} collapsed />);
    expect(view.getByTestId('sidebar-panel').hasAttribute('data-closing')).toBe(true);
    act(() => void vi.advanceTimersByTime(PANEL_EXIT_MS));
    expect(view.queryByTestId('sidebar-panel')).toBeNull();
    vi.useRealTimers();
  });

  it('floating panel uses GPU-only keyframes without margin-right or clip-path', async () => {
    const { readFileSync } = await import('node:fs');
    const { resolve } = await import('node:path');
    const css = readFileSync(
      resolve(__dirname, '../src/components/Sidebar/index.module.css'),
      'utf8',
    );
    const floatIn = /@keyframes panelFloatIn\s*\{([\s\S]*?)\n\}/.exec(css)?.[1] ?? '';
    const floatOut = /@keyframes panelFloatOut\s*\{([\s\S]*?)\n\}/.exec(css)?.[1] ?? '';
    expect(floatIn).toContain('transform');
    expect(floatOut).toContain('transform');
    expect(floatIn).not.toMatch(/margin-right|clip-path/);
    expect(floatOut).not.toMatch(/margin-right|clip-path/);
  });

  it('每行标题前常驻自己的底座图标（Nomi / 接管的 CLI），行尾不再重复标', async () => {
    const r = render(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    await waitFor(() => expect(r.getAllByTestId('history-item')).toHaveLength(5));
    const rows = r.getAllByTestId('history-item');
    const byBackend = (b: string) => rows.find((x) => x.getAttribute('data-backend') === b)!;
    const codex = byBackend('codex');
    const nomi = byBackend('nomi');
    const claude = byBackend('claude');
    const lead = (row: HTMLElement) => row.querySelector('[data-testid="thread-backend"]')!;
    // 常驻：每一行都有，而且是自己那一行的底座
    expect(lead(codex).querySelector('[data-testid="endpoint-icon-codex"]')).toBeTruthy();
    expect(lead(nomi).querySelector('[data-testid="endpoint-icon-nomi"]')).toBeTruthy();
    expect(lead(claude).querySelector('[data-testid="endpoint-icon-claude"]')).toBeTruthy();
    // 图标在标题之前（行首）
    const title = Array.from(codex.querySelectorAll('span')).find(
      (x) => x.textContent === '修复登录',
    )!;
    expect(
      title.compareDocumentPosition(lead(codex)) & Node.DOCUMENT_POSITION_PRECEDING,
    ).toBeTruthy();
    // 行尾不再重复标一次端点
    for (const row of rows) expect(row.querySelector('[data-testid="thread-endpoint"]')).toBeNull();
    // 去掉 svg 后，行内文本只有标题，没有文字徽标
    for (const row of rows) {
      const c = row.cloneNode(true) as HTMLElement;
      c.querySelectorAll('svg').forEach((n) => n.remove());
      expect(c.textContent).not.toMatch(/Codex|Nomi|Claude/);
    }
  });

  it('项目树全项目唯一：导航栏里没有端点图标列，也没有端点筛选', async () => {
    localStorage.setItem('ai-chat:conversationListView', 'by-endpoint');
    localStorage.setItem('ai-chat:endpointFilter', 'codex');
    const r = render(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    await waitFor(() => r.getAllByTestId('history-item'));
    expect(r.queryByTestId('endpoint-rail')).toBeNull();
    expect(r.queryByTestId('endpoint-filter-codex')).toBeNull();
    // 不按端点筛选：其它端的会话照常列出
    expect(r.getAllByTestId('history-item').map((x) => x.getAttribute('data-backend'))).toEqual(
      expect.arrayContaining(['nomi', 'codex', 'claude']),
    );
  });
});
