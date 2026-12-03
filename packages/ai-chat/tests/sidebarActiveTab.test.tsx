// @vitest-environment happy-dom
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Sidebar } from '../src/components/Sidebar';
import type * as HarnessTabs from '../src/contexts/HarnessTabsContext';
import { setChatMode, setAgentFilter, getAgentFilter } from '../src/services/chatPrefs';
const now = Date.now();
const list = [
  { id: 'new', name: 'Codex 2', backend: 'codex', createdAt: 2, updatedAt: now, tabId: 't2' },
  {
    id: 'old',
    name: '你是什么模型？',
    backend: 'codex',
    createdAt: 1,
    updatedAt: now - 1000,
    tabId: 't1',
  },
  { id: 'chat', name: '聊聊天气', backend: 'nomi', createdAt: 1, updatedAt: now - 2000 },
  {
    id: 'cc',
    name: '修个 bug',
    backend: 'claude',
    createdAt: 1,
    updatedAt: now - 3000,
    tabId: 't3',
  },
];
const current = vi.hoisted(() => ({ id: 'old' }));

// 新建 CLI 标签不会切换 Nomi 侧的当前会话：currentConversationId 仍是之前打开的 old
vi.mock('../src/contexts/AiChatContext', () => {
  const api = {
    state: {
      messages: [],
      ipcClient: {
        listConversations: async () => list,
        currentConversationId: () => current.id,
        switchConversation: async () => undefined,
        conversationStore: () => undefined,
      },
    },
    actions: { loadChatHistory: async () => undefined },
  };
  return { useAiChat: () => api };
});

const tabsState = vi.hoisted(() => ({ activeTabId: 't2' }));
vi.mock('../src/contexts/HarnessTabsContext', async (importOriginal) => {
  const mod = await importOriginal<typeof HarnessTabs>();
  const tab = (id: string, title: string, backend = 'codex') => ({
    id,
    title,
    backend,
    status: 'idle',
  });
  return {
    ...mod,
    useHarnessTabs: () => ({
      ...mod.useHarnessTabs(),
      available: true,
      state: {
        activeTabId: tabsState.activeTabId,
        tabs: [
          tab('main', 'Nomi'),
          tab('t1', '你是什么模型？'),
          tab('t2', 'Codex 2'),
          tab('t3', '修个 bug', 'claude'),
        ],
      },
    }),
  };
});

beforeEach(() => {
  setChatMode('dev');
  // 视图始终挂在某一个 agent 上（默认 Nomi）：这些用例看的是 codex 的会话
  setAgentFilter('codex');
  current.id = 'old';
});
afterEach(() => {
  cleanup();
  localStorage.clear();
});

const activeRows = (r: ReturnType<typeof render>) =>
  r
    .getAllByTestId('conversation-row')
    .filter((x) => x.hasAttribute('data-active'))
    .map((x) => x.textContent);

describe('Sidebar 高亮项', () => {
  it('当前在 CLI 标签时高亮该标签对应的项，而不是之前打开的会话', async () => {
    tabsState.activeTabId = 't2';
    const r = render(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    // 视图只列当前视图 agent 的会话：这里是 codex 的两条
    await waitFor(() => expect(r.getAllByTestId('conversation-row')).toHaveLength(2));
    const active = activeRows(r);
    expect(active).toHaveLength(1);
    expect(active[0]).toContain('Codex 2');
    await waitFor(() => expect(getAgentFilter()).toBe('codex'));
  });

  it('在主标签时仍按当前会话高亮', async () => {
    tabsState.activeTabId = 'main';
    const r = render(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    // 主标签看的是 codex 的当前会话（old）
    await waitFor(() => expect(r.getAllByTestId('conversation-row')).toHaveLength(2));
    const active = activeRows(r);
    expect(active).toHaveLength(1);
    expect(active[0]).toContain('你是什么模型');
  });
});

describe('Sidebar 回到对话', () => {
  it('任务页 / 素材库打开时点会话（包括当前这个）：先关掉整页回到对话', async () => {
    tabsState.activeTabId = 't1';
    const leave = vi.fn();
    const r = render(
      <Sidebar
        collapsed={false}
        onToggle={() => undefined}
        onNewChat={() => undefined}
        pageOpen
        onLeavePage={leave}
      />,
    );
    await waitFor(() => expect(r.getAllByTestId('conversation-row')).toHaveLength(2));
    const row = r
      .getAllByTestId('conversation-row')
      .find((x) => x.textContent?.includes('你是什么模型'))!;
    fireEvent.click(row.querySelector('button') ?? row);
    await waitFor(() => expect(leave).toHaveBeenCalled());
  });
});

describe('左下角的端信息卡已整个下线', () => {
  it('侧栏里不再有端信息卡；切到别的 agent 的标签时图标条跟着选中它', async () => {
    tabsState.activeTabId = 't3';
    const r = render(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    await waitFor(() => expect(r.getByTestId('agent-filter-rail')).toBeTruthy());
    // 老的端点图标列与左下角卡片都不在了
    expect(r.queryByTestId('endpoint-rail')).toBeNull();
    expect(r.queryByTestId('endpoint-info-card')).toBeNull();
    tabsState.activeTabId = 't2';
    r.rerender(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    expect(getAgentFilter()).toBe('codex');
    tabsState.activeTabId = 't3';
    r.rerender(
      <Sidebar collapsed={false} onToggle={() => undefined} onNewChat={() => undefined} />,
    );
    await waitFor(() => expect(getAgentFilter()).toBe('claude'));
  });
});
