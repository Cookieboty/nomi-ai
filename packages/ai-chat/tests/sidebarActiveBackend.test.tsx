// @vitest-environment happy-dom
/**
 * 侧栏当前会话标题左侧的底座图标：Nomi 对话被托管成 CLI 时显示那个 agent，
 * 改回 Nomi 自己的 API 时回到 Nomi 图标；接管 / 切底座时 runtimeChanged 或会话变更都会让它跟着换。
 */
import { act, cleanup, render, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Sidebar } from '../src/components/Sidebar';
import { HarnessTabsProvider } from '../src/contexts/HarnessTabsContext';
import { setChatMode, setGroupByWorkspace } from '../src/services/chatPrefs';

import { installFakeApi, resetFakeApi, type FakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

const list = [
  { id: 'n1', name: '当前会话', backend: 'nomi', createdAt: 1, updatedAt: Date.now() },
  {
    id: 'n2',
    name: '另一个会话',
    backend: 'nomi',
    createdAt: 1,
    updatedAt: Date.now() - 1000,
  },
];

let managed: string[] = [];
let runtimeBackend = 'api';

vi.mock('../src/contexts/AiChatContext', () => {
  const store = {
    isManaged: (id: string) => managed.includes(id),
    isNomi: (id: string) => list.some((c) => c.id === id),
    list: () => list,
    currentId: () => 'n1',
    get: (id: string) => list.find((c) => c.id === id),
    updateMeta: () => undefined,
    getMessages: () => [],
  };
  const api = {
    state: {
      messages: [],
      ipcClient: {
        listConversations: async () => list,
        currentConversationId: () => 'n1',
        conversationStore: () => store,
      },
    },
    actions: {},
  };
  return { useAiChat: () => api };
});

let fake: FakeApi;

function mockIpc() {
  fake = installFakeApi(
    vi.fn(async (ch: string) => {
      if (ch === 'harness.tabs') return { tabs: [], activeTabId: 'main', running: 0, queued: 0 };
      if (ch === 'harness.state')
        return { backend: 'nomi', cwd: '/w', bins: { claude: '/c', codex: '/x' } };
      if (ch === 'history.list') return { items: [], nextOffset: null, hasMore: false };
      if (ch === 'conversations.runtimeState')
        return {
          id: 'n1',
          backend: runtimeBackend,
          generation: 1,
          phase: 'idle',
          queued: 0,
          partial: '',
          detail: '',
          approvals: [],
          recovery: 'none',
          capabilities: { resume: false, cancel: false, approval: false, attachments: false },
        };
      if (ch === 'conversations.state')
        return { conversations: list, previews: {}, counts: {}, migrated: true, managed };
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

const activeRow = (r: ReturnType<typeof render>) => {
  const row = r.getAllByTestId('conversation-row').find((x) => x.hasAttribute('data-active'))!;
  return row.querySelector('[data-testid="history-item"]')!;
};

beforeEach(() => {
  setChatMode('dev');
  setGroupByWorkspace(false);
  managed = [];
  runtimeBackend = 'api';
  mockIpc();
});
afterEach(() => {
  cleanup();
  localStorage.clear();
  resetFakeApi();
});

describe('sidebar active session backend icon', () => {
  it('shows Nomi own mark for a plain Nomi conversation and leaves other rows unmarked', async () => {
    const r = mount();
    await waitFor(() => r.getAllByTestId('conversation-row'));
    const active = activeRow(r);
    await waitFor(() =>
      expect(
        active.querySelector(
          '[data-testid="thread-active-backend"] [data-testid="endpoint-icon-nomi"]',
        ),
      ).toBeTruthy(),
    );
    expect(active.getAttribute('data-layout')).toBe('icon');
    // 可访问名说明这是当前会话的底座
    expect(
      active.querySelector('[data-testid="thread-active-backend"]')!.getAttribute('aria-label'),
    ).toContain('Nomi');
    // 非当前会话不画图标，保持 Codex 式标题左对齐
    const others = r
      .getAllByTestId('conversation-row')
      .filter((x) => !x.hasAttribute('data-active'));
    for (const row of others) {
      expect(row.querySelector('[data-testid="thread-active-backend"]')).toBeNull();
      expect(row.querySelector('[data-testid="history-item"]')!.getAttribute('data-layout')).toBe(
        'plain',
      );
    }
  });

  it('switches the icon to the adopted CLI and back to Nomi when the runtime changes', async () => {
    managed = ['n1'];
    runtimeBackend = 'claude';
    const r = mount();
    await waitFor(() =>
      expect(activeRow(r).querySelector('[data-testid="endpoint-icon-claude"]')).toBeTruthy(),
    );
    // 内核推 runtimeChanged：切回 Nomi 自己的 API
    runtimeBackend = 'api';
    await act(async () => {
      await fake.emit('conversations.runtimeChanged', {
        id: 'n1',
        backend: 'api',
        generation: 2,
        phase: 'idle',
        queued: 0,
        partial: '',
        detail: '',
        approvals: [],
        recovery: 'none',
        capabilities: { resume: false, cancel: false, approval: false, attachments: false },
      });
    });
    await waitFor(() =>
      expect(activeRow(r).querySelector('[data-testid="endpoint-icon-nomi"]')).toBeTruthy(),
    );
    // 再接管成 Codex：会话变更（source: runtime）后重新查一次运行时
    managed = ['n1'];
    runtimeBackend = 'codex';
    await act(async () => {
      window.dispatchEvent(new Event('nomi:conversations-changed'));
      await fake.settle();
    });
    await waitFor(() =>
      expect(activeRow(r).querySelector('[data-testid="endpoint-icon-codex"]')).toBeTruthy(),
    );
  });
});
