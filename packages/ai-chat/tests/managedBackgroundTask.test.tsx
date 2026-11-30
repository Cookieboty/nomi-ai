// @vitest-environment happy-dom
import { ContractError } from '@nomi-ai/contract';
import { t } from '@nomi-ai/ui';
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { AiChatState } from '../src/contexts/AiChatContext';
import { useBackgroundHandoff } from '../src/contexts/sends/backgroundHandoff';
import type { ChatMessage } from '../src/types/chat';
import type { IPCClient } from '../src/types/ipc';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

afterEach(() => {
  cleanup();
  resetFakeApi();
  vi.restoreAllMocks();
});

const forbidden = () =>
  vi.fn(() => {
    throw new Error('view must not write a managed conversation');
  });

const prior: ChatMessage = { id: 'old', role: 'assistant', content: 'earlier', timestamp: 1 };

function setup(opts: { managed: boolean; authoritative?: ChatMessage[] }) {
  const refreshManaged = vi.fn(async () => undefined);
  const getChatHistory = vi.fn(async () => opts.authoritative ?? [prior]);
  const save = opts.managed ? forbidden() : vi.fn(async () => undefined);
  const client = {
    ensureConversationId: () => 'c',
    currentConversationId: () => 'c',
    isManagedConversation: () => opts.managed,
    conversationStore: () => ({
      get: () => ({ id: 'c', backend: 'nomi', projectId: 'p1' }),
      getMessages: () => [prior],
      refreshManaged,
    }),
    getChatHistory,
    saveMessage: save,
    saveMessageTo: save,
  } as unknown as IPCClient;
  const dispatch = vi.fn();
  const stateRef = { current: { ipcClient: client, messages: [prior], config: {} } as AiChatState };
  const hook = renderHook(() =>
    useBackgroundHandoff({ stateRef, dispatch, activeStream: { current: new Map() } }),
  );
  return { hook, dispatch, save, refreshManaged, getChatHistory };
}

const actions = (dispatch: ReturnType<typeof vi.fn>, type: string) =>
  dispatch.mock.calls.map(([a]) => a).filter((a) => a.type === type);

describe('托管会话（CLI 底座）发后台任务', () => {
  it('不再拒绝：经内核写入两条记录，乐观显示用户这条，最终以内核投影为准', async () => {
    const authoritative: ChatMessage[] = [
      prior,
      { id: 'm_x', role: 'user', content: '扫描全部 TODO', timestamp: 2 },
      {
        id: 'm_x__bg_task',
        role: 'assistant',
        content: 'moved',
        timestamp: 2,
        handoffTaskId: 't_bg',
      },
    ];
    const fake = installFakeApi({ 'tasks.handoffFromChat': () => ({ id: 't_bg' }) });
    const f = setup({ managed: true, authoritative });
    let id: string | null = null;
    await act(async () => {
      id = await f.hook.result.current.sendAsBackgroundTask('  扫描全部 TODO  ');
    });
    expect(id).toBe('t_bg');
    const inputs = fake.inputs('tasks.handoffFromChat') as Array<Record<string, unknown>>;
    expect(inputs).toHaveLength(1);
    expect(inputs[0]).toMatchObject({
      conversationId: 'c',
      projectId: 'p1',
      userGoal: '扫描全部 TODO',
    });
    expect(inputs[0]!.messageId).toEqual(expect.stringMatching(/^m_/));
    expect(inputs[0]!.reqId).toBeUndefined();

    const sets = actions(f.dispatch, 'SET_MESSAGES');
    // 先乐观显示用户这条（id 就是交给内核的 messageId）
    expect(sets[0].payload).toEqual([
      prior,
      expect.objectContaining({ id: inputs[0]!.messageId, role: 'user', content: '扫描全部 TODO' }),
    ]);
    // 最终换成内核投影（带 handoffTaskId 的任务卡）
    expect(sets.at(-1)).toEqual({ type: 'SET_MESSAGES', payload: authoritative, convoId: 'c' });
    expect(f.refreshManaged).toHaveBeenCalledWith('c');
    expect(f.save).not.toHaveBeenCalled();
    expect(actions(f.dispatch, 'ADD_MESSAGE')).toHaveLength(0);
    expect(actions(f.dispatch, 'SET_ERROR').filter((a) => a.payload)).toHaveLength(0);
  });

  it('会话正忙（内核 RUNTIME_BUSY）：撤掉乐观消息、明确提示，不写视图存储', async () => {
    installFakeApi({
      'tasks.handoffFromChat': () => {
        throw new ContractError('RUNTIME_BUSY', 'conversationruntime: not idle');
      },
    });
    const f = setup({ managed: true });
    let id: string | null = 'unset';
    await act(async () => {
      id = await f.hook.result.current.sendAsBackgroundTask('后台跑');
    });
    expect(id).toBeNull();
    expect(actions(f.dispatch, 'SET_MESSAGES').at(-1)).toEqual({
      type: 'SET_MESSAGES',
      payload: [prior],
      convoId: 'c',
    });
    expect(actions(f.dispatch, 'SET_ERROR').at(-1)?.payload).toBe(
      t('ui.chat-settings.managed-error-busy'),
    );
    expect(actions(f.dispatch, 'SET_ERROR').map((a) => a.payload)).not.toContain(
      t('ui.chat-settings.managed-unsupported'),
    );
    expect(f.save).not.toHaveBeenCalled();
  });

  it('非托管会话：原路径不变（视图写两条，不带 messageId）', async () => {
    const fake = installFakeApi({ 'tasks.handoffFromChat': () => ({ id: 't_plain' }) });
    const f = setup({ managed: false });
    await act(async () => {
      await f.hook.result.current.sendAsBackgroundTask('普通会话');
    });
    const inputs = fake.inputs('tasks.handoffFromChat') as Array<Record<string, unknown>>;
    expect(inputs[0]).toMatchObject({ conversationId: 'c', userGoal: '普通会话' });
    expect(inputs[0]!.messageId).toBeUndefined();
    const saved = f.save.mock.calls.map(([m]) => m as ChatMessage);
    expect(saved.some((m) => m.role === 'user' && m.content === '普通会话')).toBe(true);
    expect(saved.some((m) => m.role === 'assistant' && m.handoffTaskId === 't_plain')).toBe(true);
    expect(f.refreshManaged).not.toHaveBeenCalled();
  });
});
