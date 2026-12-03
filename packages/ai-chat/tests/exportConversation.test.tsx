// @vitest-environment happy-dom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ExportConversationDialog } from '../src/components/ExportConversationDialog';
import { Sidebar } from '../src/components/Sidebar';
import { HarnessTabsProvider } from '../src/contexts/HarnessTabsContext';
import { setChatMode } from '../src/services/chatPrefs';
import type { ConversationStore } from '../src/services/conversationStore';
import {
  buildExportFileName,
  exportConversation,
  formatConversationJson,
  formatConversationMarkdown,
  type ExportSource,
} from '../src/services/exportConversation';
import type { HarnessTabMeta, HarnessTabsState } from '../src/services/harnessClient';
import type { ChatMessage } from '../src/types/chat';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

const sidebarList: Array<Record<string, unknown>> = [
  { id: 'c1', name: '设计评审', backend: 'nomi', createdAt: 1000, updatedAt: 2000 },
];

vi.mock('../src/contexts/AiChatContext', () => {
  let api: unknown;
  return {
    useAiChat: () => {
      if (api) return api;
      const store = {
        updateMeta: vi.fn(),
        upsertFromTab: () => undefined,
        list: () => [],
        removeByTabId: () => undefined,
        ensureCurrent: () => 'c1',
        get: (id: string) => sidebarList.find((x) => x.id === id),
      };
      api = {
        state: {
          messages: [],
          ipcClient: {
            listConversations: async () => sidebarList,
            currentConversationId: () => 'c1',
            conversationStore: () => store,
            deleteConversation: vi.fn(),
          },
        },
        actions: {
          loadChatHistory: vi.fn(async () => undefined),
          clearChatHistory: vi.fn(async () => undefined),
        },
      };
      return api;
    },
  };
});

beforeEach(() => {
  setChatMode('dev');
  localStorage.clear();
});

afterEach(() => {
  cleanup();
  resetFakeApi();
  vi.restoreAllMocks();
});

describe('buildExportFileName', () => {
  it('sanitizes illegal characters, truncates long names, and falls back when empty', () => {
    const fixed = new Date(2026, 11, 2, 10, 0, 0).getTime();
    expect(buildExportFileName('a/b\\c:d*e?f"g<h>i|j', 'md', fixed)).toBe(
      'a-b-c-d-e-f-g-h-i-j-2026-12-02.md',
    );
    expect(buildExportFileName('...///', 'json', fixed)).toBe('nomi-chat-2026-12-02.json');
    const longName = 'x'.repeat(80);
    expect(buildExportFileName(longName, 'md', fixed)).toBe(`${'x'.repeat(60)}-2026-12-02.md`);
  });
});

describe('formatConversationMarkdown & formatConversationJson', () => {
  const sampleSource: ExportSource = {
    id: 'conv-1',
    title: '架构讨论',
    backend: 'nomi',
    runtimeBackend: 'claude',
    createdAt: 1_700_000_000_000,
    updatedAt: 1_700_000_100_000,
    messages: [
      {
        id: 'u1',
        role: 'user',
        content: '帮我看下登录问题',
        timestamp: 1_700_000_001_000,
        images: [{ url: 'chat-asset://images/user-1.png', source: 'upload' }],
      },
      {
        id: 'a1',
        role: 'assistant',
        content: '已经排查并修复了 token 刷新逻辑。',
        timestamp: 1_700_000_010_000,
        model: 'claude-sonnet',
        responseModel: 'claude-sonnet-4-5',
        runtimeBackend: 'claude',
        durationMs: 1200,
        usage: { inputTokens: 100, outputTokens: 50 },
        stopped: true,
        error: 'partial timeout',
        trace: [
          { type: 'thinking', text: '先检查刷新接口和过期时间' },
          { type: 'tool', id: 'call-1', name: 'Read', status: 'start', detail: 'auth.ts' },
          {
            type: 'tool',
            id: 'call-1',
            name: 'Read',
            status: 'done',
            detail: 'auth.ts',
            output: 'ok',
          },
          {
            type: 'tool',
            id: 'sub-1',
            parentId: 'call-1',
            name: 'SubTool',
            status: 'done',
          },
          {
            type: 'plan',
            entries: [
              { content: '检查鉴权中间件', status: 'completed' },
              { content: '补充单元测试', status: 'pending' },
            ],
          },
        ],
        sources: [{ n: 1, title: 'Auth Doc', path: 'docs/auth.md' }],
      },
    ],
  };

  it('formats Markdown respecting includeTrace and includeMeta options', () => {
    const withAll = formatConversationMarkdown(sampleSource, {
      includeTrace: true,
      includeMeta: true,
    });
    expect(withAll).toContain('# 架构讨论');
    expect(withAll).toContain('导出时间');
    expect(withAll).toContain('Claude Code');
    expect(withAll).toContain('claude-sonnet (claude-sonnet-4-5)');
    expect(withAll).toContain('[图片]');
    expect(withAll).toContain('<summary>思考过程</summary>');
    expect(withAll).toContain('先检查刷新接口和过期时间');
    expect(withAll).toContain('<summary>工具调用：Read (done)</summary>');
    expect(withAll).not.toContain('Read (start)');
    expect(withAll).not.toContain('SubTool');
    expect(withAll).toContain('- [x] 检查鉴权中间件');
    expect(withAll).toContain('- [ ] 补充单元测试');
    expect(withAll).toContain('> 错误: partial timeout');
    expect(withAll).toContain('*已停止生成*');
    expect(withAll).toContain('- [1] Auth Doc (docs/auth.md)');

    const plain = formatConversationMarkdown(sampleSource, {
      includeTrace: false,
      includeMeta: false,
    });
    expect(plain).not.toContain('导出时间');
    expect(plain).not.toContain('claude-sonnet');
    expect(plain).not.toContain('<summary>思考过程</summary>');
    expect(plain).toContain('已经排查并修复了 token 刷新逻辑。');
  });

  it('formats JSON cleanly without thumb/steps and respects toggles', () => {
    const raw = formatConversationJson(sampleSource, {
      includeTrace: true,
      includeMeta: false,
    });
    const parsed = JSON.parse(raw) as {
      version: number;
      conversation: { id: string; runtimeBackend?: string };
      messages: Array<Record<string, unknown>>;
    };
    expect(parsed.version).toBe(1);
    expect(parsed.conversation.id).toBe('conv-1');
    expect(parsed.conversation.runtimeBackend).toBe('claude');
    expect(parsed.messages[1]!.timestamp).toBeUndefined();
    expect(parsed.messages[1]!.model).toBeUndefined();
    expect(parsed.messages[1]!.usage).toBeUndefined();
    const trace = parsed.messages[1]!.trace as Array<{ id?: string; status?: string }>;
    expect(trace.filter((x) => x.id === 'call-1')).toHaveLength(1);
    expect(trace.find((x) => x.id === 'call-1')?.status).toBe('done');
    expect(trace.find((x) => x.id === 'sub-1')).toBeUndefined();
  });
});

describe('exportConversation service', () => {
  const makeStore = (meta: Record<string, unknown>, messages: ChatMessage[]): ConversationStore =>
    ({
      get: (id: string) => (id === meta.id ? meta : undefined),
      loadMessages: vi.fn(async () => messages),
    }) as unknown as ConversationStore;

  it('exports Nomi conversation via contract exportFile and omits hidden/steer/thumb/steps', async () => {
    const fake = installFakeApi({
      'conversations.exportFile': (input: {
        defaultName: string;
        format: string;
        content: string;
      }) => ({
        ok: true,
        path: `/tmp/${input.defaultName}`,
      }),
    });

    const store = makeStore(
      {
        id: 'nomi-1',
        name: '我的对话',
        backend: 'nomi',
        runtimeBackend: 'antigravity',
        createdAt: 100,
        updatedAt: 200,
      },
      [
        {
          id: 'm0',
          role: 'system',
          content: 'system prompt',
          timestamp: 101,
        },
        {
          id: 'm1',
          role: 'user',
          content: '你好',
          timestamp: 102,
          images: [
            { thumb: 'data:image/png;base64,SECRET_THUMB', width: 10, height: 10, source: 'paste' },
          ],
        },
        {
          id: 'm2',
          role: 'user',
          content: 'steer msg',
          timestamp: 103,
          steer: true,
        },
        {
          id: 'm3',
          role: 'assistant',
          content: '你好！有什么可以帮你的？',
          timestamp: 104,
          hidden: false,
          steps: 'INTERNAL_STEPS_JSON',
          runtimeBackend: 'antigravity',
        },
        {
          id: 'm4',
          role: 'assistant',
          content: 'hidden msg',
          timestamp: 105,
          hidden: true,
        },
      ],
    );

    const res = await exportConversation(store, 'nomi-1', {
      format: 'json',
      includeTrace: false,
      includeMeta: true,
    });
    expect(res.ok).toBe(true);
    expect(res.path).toMatch(/^\/tmp\/我的对话-\d{4}-\d{2}-\d{2}\.json$/);

    const callInput = fake.inputs('conversations.exportFile')[0] as {
      format: string;
      content: string;
    };
    expect(callInput.format).toBe('json');
    expect(callInput.content).not.toContain('SECRET_THUMB');
    expect(callInput.content).not.toContain('INTERNAL_STEPS_JSON');
    expect(callInput.content).not.toContain('system prompt');
    expect(callInput.content).not.toContain('steer msg');
    expect(callInput.content).not.toContain('hidden msg');
    expect(callInput.content).toContain('你好！有什么可以帮你的？');
  });

  it('handles user cancellation from native save dialog', async () => {
    installFakeApi({
      'conversations.exportFile': () => ({ ok: false }),
    });
    const store = makeStore(
      { id: 'nomi-2', name: 'Cancel test', backend: 'nomi', createdAt: 1, updatedAt: 2 },
      [{ id: 'm1', role: 'user', content: 'hi', timestamp: 1 }],
    );
    const res = await exportConversation(store, 'nomi-2', { format: 'md' });
    expect(res.ok).toBe(false);
    expect(res.path).toBeUndefined();
  });

  it('exports CLI tab conversation via harness.tabMessages', async () => {
    const tabMeta: HarnessTabMeta = {
      id: 'tab-1',
      title: 'CLI 实时标题',
      backend: 'codex',
      cwd: '/w',
      cliSessionId: null,
      status: 'idle',
      unread: 0,
      createdAt: 10,
      updatedAt: 20,
    };
    const fake = installFakeApi({
      'harness.tabMessages': () => [
        { id: 'tm1', role: 'user', content: 'Run tests', timestamp: 11 },
        {
          id: 'tm2',
          role: 'assistant',
          content: 'All passed.',
          timestamp: 12,
          model: 'gpt-5-codex',
        },
      ],
      'harness.tabs': () => ({ tabs: [tabMeta], activeTabId: 'tab-1', running: 0, queued: 0 }),
      'conversations.exportFile': (input: { defaultName: string }) => ({
        ok: true,
        path: `/tmp/${input.defaultName}`,
      }),
    });

    const store = makeStore(
      {
        id: 'cli-conv',
        name: '旧标题',
        backend: 'codex',
        tabId: 'tab-1',
        createdAt: 10,
        updatedAt: 20,
      },
      [],
    );
    const res = await exportConversation(store, 'cli-conv', {
      format: 'md',
      includeMeta: true,
      includeTrace: false,
    });
    expect(res.ok).toBe(true);
    const callInput = fake.inputs('conversations.exportFile')[0] as { content: string };
    expect(callInput.content).toContain('# CLI 实时标题');
    expect(callInput.content).toContain('Run tests');
    expect(callInput.content).toContain('All passed.');
  });

  it('throws on empty conversation', async () => {
    const store = makeStore(
      { id: 'empty-1', name: '空会话', backend: 'nomi', createdAt: 1, updatedAt: 2 },
      [],
    );
    await expect(exportConversation(store, 'empty-1', { format: 'md' })).rejects.toThrow(
      '这个会话还没有消息可导出',
    );
  });

  it('falls back to browser Blob download when no transport is installed', async () => {
    resetFakeApi();
    const createObjectURL = vi.fn(() => 'blob:mock-url');
    const revokeObjectURL = vi.fn();
    URL.createObjectURL = createObjectURL;
    URL.revokeObjectURL = revokeObjectURL;
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => undefined);

    const store = makeStore(
      { id: 'web-1', name: 'Web Preview', backend: 'nomi', createdAt: 1, updatedAt: 2 },
      [{ id: 'm1', role: 'user', content: 'hello', timestamp: 1 }],
    );
    const res = await exportConversation(store, 'web-1', { format: 'md' });
    expect(res.ok).toBe(true);
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    expect(clickSpy).toHaveBeenCalledTimes(1);
  });
});

describe('ExportConversationDialog & Sidebar menu entry', () => {
  it('allows changing format/options, persists preferences, and submits on confirm', () => {
    const onConfirm = vi.fn();
    const onClose = vi.fn();
    const r = render(
      <ExportConversationDialog open title="测试对话" onConfirm={onConfirm} onClose={onClose} />,
    );

    expect(screen.getByTestId('export-conversation-dialog').textContent).toContain('测试对话');
    fireEvent.click(screen.getByTestId('export-format-json'));
    fireEvent.click(screen.getByTestId('export-include-trace'));
    fireEvent.click(screen.getByTestId('export-include-meta'));
    fireEvent.click(screen.getByTestId('export-confirm'));

    expect(onConfirm).toHaveBeenCalledWith({
      format: 'json',
      includeTrace: true,
      includeMeta: false,
    });

    r.unmount();
    render(
      <ExportConversationDialog open title="再次打开" onConfirm={onConfirm} onClose={onClose} />,
    );
    expect(screen.getByTestId('export-format-json').getAttribute('aria-checked')).toBe('true');
    expect((screen.getByTestId('export-include-trace') as HTMLInputElement).checked).toBe(true);
    expect((screen.getByTestId('export-include-meta') as HTMLInputElement).checked).toBe(false);
  });

  it('shows Export conversation in sidebar context menu and calls onExportRequest', async () => {
    const tabsState: HarnessTabsState = {
      tabs: [
        {
          id: 'main',
          title: 'Nomi',
          backend: 'nomi',
          cwd: '/w',
          cliSessionId: null,
          status: 'idle',
          unread: 0,
          createdAt: 0,
          updatedAt: 0,
        },
      ],
      activeTabId: 'main',
      running: 0,
      queued: 0,
    };
    installFakeApi({
      'harness.tabs': () => tabsState,
      'harness.state': () => ({ backend: 'nomi', cwd: '/w', bins: {} }),
      'harness.recentCwds': () => [],
      'projects.list': () => ({ projects: [] }),
    });
    const onExportRequest = vi.fn();
    const r = render(
      <HarnessTabsProvider>
        <Sidebar
          collapsed={false}
          onToggle={() => undefined}
          onNewChat={() => undefined}
          onExportRequest={onExportRequest}
        />
      </HarnessTabsProvider>,
    );

    await waitFor(() => expect(r.getAllByTestId('history-item')).toHaveLength(1));
    fireEvent.contextMenu(r.getByTestId('history-item'));
    const menu = r.getByTestId('conversation-context-menu');
    const exportBtn = within(menu).getByTestId('conversation-export');
    expect(exportBtn.textContent).toBe('导出对话');
    fireEvent.click(exportBtn);
    expect(onExportRequest).toHaveBeenCalledWith('c1');
  });
});
