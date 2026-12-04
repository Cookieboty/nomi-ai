// @vitest-environment happy-dom
import type { ClientAIClient } from '@nomi-ai/ai-sdk-client';
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import React, { type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { AiChatContextProvider, useAiChat } from '../src/contexts/AiChatContext';
import { INTERRUPTED_REPLY_PREFIX } from '../src/contexts/chatTurn';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

describe('external managed runtime sync (e.g. mobilecp)', () => {
  afterEach(() => {
    resetFakeApi();
    cleanup();
    vi.clearAllMocks();
  });

  function setupProvider(options: {
    initialMessages?: Array<Record<string, unknown>>;
    isRunningAtLoad?: boolean;
  }) {
    let storedMessages: Array<Record<string, unknown>> = options.initialMessages ?? [];
    const refreshManaged = vi.fn(async () => undefined);
    const fake = installFakeApi({
      'conversations.messages': ({ id }: { id: string }) => {
        if (id !== 'c1') return { messages: [] };
        return { messages: storedMessages };
      },
      'conversations.runtimeState': ({ id }: { id: string }) => ({
        id,
        generation: 1,
        phase: options.isRunningAtLoad ? 'running' : 'idle',
        recovery: 'none',
        backend: 'antigravity',
        model: 'gemini-4-neon',
        effort: 'xhigh',
        partial: options.isRunningAtLoad ? '正在生成...' : '',
        capabilities: {
          permissionModes: [],
          attachments: false,
          steer: true,
        },
        ...(options.isRunningAtLoad
          ? {
              token: {
                attemptId: 'att_ext_1',
                generation: 1,
                conversationId: 'c1',
              },
            }
          : {}),
      }),
      'conversations.runtimeCancel': () => ({ canceled: true }),
    });

    const mockClient = {
      chat: { sendMessage: vi.fn(), sendStream: vi.fn(), abort: vi.fn() },
      memory: { userProfile: { get: vi.fn(), update: vi.fn() } },
    } as unknown as ClientAIClient;

    const fakeIpcClient = {
      getConfig: async () => ({
        theme: 'light',
        language: 'zh-CN',
        fontSize: 14,
        autoSave: true,
        maxHistoryLength: 1000,
      }),
      getChatHistory: async () => storedMessages,
      updateConfig: async () => undefined,
      saveMessage: async () => undefined,
      clearChatHistory: async () => undefined,
      newConversation: async () => 'c2',
      currentConversationId: () => 'c1',
      isManagedConversation: (id: string) => id === 'c1',
      conversationStore: () => ({
        get: (id: string) => (id === 'c1' ? { id: 'c1', backend: 'antigravity' } : undefined),
        refreshManaged,
        getMessages: () => storedMessages,
      }),
    };

    const wrapper = ({ children }: { children: ReactNode }) => (
      <AiChatContextProvider client={mockClient}>{children}</AiChatContextProvider>
    );

    const rendered = renderHook(() => useAiChat(), { wrapper });
    act(() => {
      rendered.result.current.dispatch({ type: 'SET_IPC_CLIENT', payload: fakeIpcClient as never });
    });
    act(() => {
      void rendered.result.current.actions.loadChatHistory();
    });

    return {
      fake,
      rendered,
      refreshManaged,
      setStoredMessages(next: Array<Record<string, unknown>>) {
        storedMessages = next;
      },
    };
  }

  it('tracks external mobilecp managed run without showing interrupted-reply error card', async () => {
    const ctx = setupProvider({ initialMessages: [] });
    await waitFor(() => expect(ctx.rendered.result.current.state.viewConvoId).toBe('c1'));

    ctx.setStoredMessages([
      { id: 'm_user_1', role: 'user', content: '翻译成韩语', timestamp: 1000 },
    ]);

    await act(async () => {
      await ctx.fake.emit('conversations.runtimeChanged', {
        id: 'c1',
        generation: 2,
        phase: 'running',
        recovery: 'none',
        backend: 'antigravity',
        model: 'gemini-4-neon',
        partial: '선장 (韩语翻译中)',
        token: {
          attemptId: 'att_mobile_1',
          turnId: 'turn_mobile_1',
          generation: 2,
          conversationId: 'c1',
        },
        capabilities: { permissionModes: [], attachments: false, steer: true },
      });
    });

    await waitFor(() => {
      const s = ctx.rendered.result.current.state;
      expect(s.busyConvos).toContain('c1');
      expect(s.streamingConvos).toContain('c1');
      expect(s.messages.some((m) => m.id === 'm_user_1')).toBe(true);
      expect(
        s.messages.some((m) => m.id === 'draft_att_mobile_1' && m.content.includes('선장')),
      ).toBe(true);
      expect(s.messages.some((m) => m.id.startsWith(INTERRUPTED_REPLY_PREFIX))).toBe(false);
    });

    // Simulate external completion
    ctx.setStoredMessages([
      { id: 'm_user_1', role: 'user', content: '翻译成韩语', timestamp: 1000 },
      { id: 'm_asst_1', role: 'assistant', content: '선장 (完整译文)', timestamp: 1001 },
    ]);

    await act(async () => {
      await ctx.fake.emit('conversations.runtimeChanged', {
        id: 'c1',
        generation: 2,
        phase: 'completed',
        recovery: 'none',
        backend: 'antigravity',
        model: 'gemini-4-neon',
        partial: '',
        token: {
          attemptId: 'att_mobile_1',
          turnId: 'turn_mobile_1',
          generation: 2,
          conversationId: 'c1',
        },
        capabilities: { permissionModes: [], attachments: false, steer: true },
      });
    });

    await waitFor(() => {
      const s = ctx.rendered.result.current.state;
      expect(s.busyConvos).not.toContain('c1');
      expect(s.streamingConvos).not.toContain('c1');
      expect(s.messages).toHaveLength(2);
      expect(s.messages[1]?.id).toBe('m_asst_1');
      expect(s.messages[1]?.content).toBe('선장 (完整译文)');
      expect(s.messages.some((m) => m.id.startsWith(INTERRUPTED_REPLY_PREFIX))).toBe(false);
    });
    expect(ctx.refreshManaged).toHaveBeenCalledWith('c1');
  });

  it('does not insert interrupted card when history loads mid-turn with user message at tail', async () => {
    const ctx = setupProvider({
      initialMessages: [{ id: 'm_user_1', role: 'user', content: '翻译成韩语', timestamp: 1000 }],
      isRunningAtLoad: true,
    });

    await waitFor(() => {
      const s = ctx.rendered.result.current.state;
      expect(s.busyConvos).toContain('c1');
      expect(s.messages.some((m) => m.id === 'm_user_1')).toBe(true);
      expect(s.messages.some((m) => m.id === 'draft_att_ext_1')).toBe(true);
      expect(s.messages.some((m) => m.id.startsWith(INTERRUPTED_REPLY_PREFIX))).toBe(false);
    });
  });

  it('reloads current conversation when external conversations.changed arrives while idle', async () => {
    const ctx = setupProvider({
      initialMessages: [
        { id: 'm0', role: 'user', content: 'hi', timestamp: 1000 },
        { id: 'm1', role: 'assistant', content: 'hello', timestamp: 1001 },
      ],
    });
    await waitFor(() => expect(ctx.rendered.result.current.state.messages).toHaveLength(2));

    ctx.setStoredMessages([
      { id: 'm0', role: 'user', content: 'hi', timestamp: 1000 },
      { id: 'm1', role: 'assistant', content: 'hello', timestamp: 1001 },
      { id: 'm2', role: 'assistant', content: '切换底座提示', timestamp: 1002 },
    ]);

    await act(async () => {
      await ctx.fake.emit('conversations.changed', {
        source: 'mobilecp',
        ids: ['c1'],
        index: true,
      });
    });

    await waitFor(() => {
      expect(ctx.rendered.result.current.state.messages).toHaveLength(3);
      expect(ctx.rendered.result.current.state.messages[2]?.content).toBe('切换底座提示');
    });
  });
});
