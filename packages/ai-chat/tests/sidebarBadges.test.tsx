// @vitest-environment happy-dom
import { EXIT_MS } from '@nomi-ai/ui';
import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Sidebar } from '../src/components/Sidebar';
import sidebarStyles from '../src/components/Sidebar/index.module.css';
import { setChatMode, setAgentFilter } from '../src/services/chatPrefs';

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
  it('52px 导航栏已整条移除：面板顶行是 新建会话 + 搜索，没有 logo / 模式菜单 / 收起按钮', async () => {
    const props = { onToggle: vi.fn(), onNewChat: () => undefined };
    const view = render(<Sidebar {...props} collapsed={false} />);
    // 导航栏（含「对话」入口）整条移除，任务 / 看板 / 素材库 / 设置都收进用户菜单
    expect(view.queryByTestId('app-rail')).toBeNull();
    expect(view.queryByTestId('nav-chats')).toBeNull();
    expect(view.queryByTestId('sidebar-toggle')).toBeNull();
    expect(view.queryByTestId('sidebar-brand-mark')).toBeNull();
    expect(view.queryByTestId('chat-mode-trigger')).toBeNull();
    const top = view.getByTestId('new-chat').parentElement!.parentElement!;
    const buttons = Array.from(top.querySelectorAll('button'));
    expect(buttons[0]!.textContent).toBe('新建会话');
    expect(buttons[buttons.length - 1]!.getAttribute('data-testid')).toBe('sidebar-search-toggle');
  });

  it('收起时胶囊仍然渲染并悬浮，点里面的小房子能展开；展开态胶囊跟着会话栏', async () => {
    const onToggle = vi.fn();
    const pill = (
      <button type="button" data-testid="pill-sidebar-toggle">
        home
      </button>
    );
    const view = render(
      <Sidebar collapsed onToggle={onToggle} onNewChat={() => undefined} pill={pill} />,
    );
    // 收起：胶囊不随面板一起消失，改为悬浮在左上角固定位置
    const top = view.getByTestId('sidebar-top-pill');
    expect(top.hasAttribute('data-collapsed')).toBe(true);
    expect(view.getByTestId('pill-sidebar-toggle')).toBeTruthy();
    // 面板本身已退场
    expect(view.queryByTestId('sidebar-panel')).toBeNull();
    fireEvent.click(view.getByTestId('pill-sidebar-toggle'));

    // 展开：胶囊不再悬浮，回到会话栏顶部那一行
    view.rerender(
      <Sidebar collapsed={false} onToggle={onToggle} onNewChat={() => undefined} pill={pill} />,
    );
    expect(view.getByTestId('sidebar-top-pill').hasAttribute('data-collapsed')).toBe(false);
    expect(view.getByTestId('sidebar-panel')).toBeTruthy();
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
    // 视图挂在 Nomi 上：先看 Nomi 那几行
    await waitFor(() => expect(r.getAllByTestId('history-item')).toHaveLength(3));
    const rows = r.getAllByTestId('history-item');
    expect(rows.every((x) => x.getAttribute('data-backend') === 'nomi')).toBe(true);
    const lead = (row: HTMLElement) => row.querySelector('[data-testid="thread-backend"]')!;
    const nomi = rows[0]!;
    expect(lead(nomi).querySelector('[data-testid="endpoint-icon-nomi"]')).toBeTruthy();
    // 图标在标题之前（行首）
    const title = Array.from(nomi.querySelectorAll('span')).find(
      (x) => x.textContent === '聊聊天气',
    )!;
    expect(
      title.compareDocumentPosition(lead(nomi)) & Node.DOCUMENT_POSITION_PRECEDING,
    ).toBeTruthy();
    // 行尾不再重复标一次端点
    expect(nomi.querySelector('[data-testid="thread-endpoint"]')).toBeNull();

    // CLI 行在各自的视图里，行首同样是自己的图标
    for (const [backend, name] of [
      ['codex', '修复登录'],
      ['claude', '重构模块'],
    ] as const) {
      act(() => setAgentFilter(backend));
      const row = await waitFor(() => {
        const found = r.getAllByTestId('history-item').find((x) => x.textContent?.includes(name));
        if (!found) throw new Error(`${backend} row not ready`);
        return found;
      });
      expect(lead(row).querySelector(`[data-testid="endpoint-icon-${backend}"]`)).toBeTruthy();
      expect(row.querySelector('[data-testid="thread-endpoint"]')).toBeNull();
    }
  });

  it('行尾不再重复标端点；行内文字里没有端点名', async () => {
    const r = render(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    await waitFor(() => expect(r.getAllByTestId('history-item')).toHaveLength(3));
    const rows = r.getAllByTestId('history-item');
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
    // 视图只挂在一个 agent 上（默认 Nomi）：列表里不会混进别的端的会话
    expect(r.getAllByTestId('history-item').map((x) => x.getAttribute('data-backend'))).toEqual([
      'nomi',
      'nomi',
      'nomi',
    ]);
  });
});
