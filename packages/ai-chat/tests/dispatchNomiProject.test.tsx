// @vitest-environment happy-dom
/** 看板「派出 Nomi」：停在 CLI 标签时，切回主对话前继承它的 projectId */
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
  promptDialog: vi.fn(async () => '检查权限逻辑'),
  newConversation: vi.fn(async () => undefined),
  sendAsBackgroundTask: vi.fn(async () => 'task_1'),
  activate: vi.fn(async () => undefined),
  tabsState: {
    available: true,
    activeTabId: 'tab-cli-1' as string,
    activeTab: { projectId: 'proj-alpha' } as { projectId?: string } | null,
  },
}));

vi.mock('../src/components/ConfirmDialog', () => ({
  promptDialog: mocks.promptDialog,
}));
vi.mock('../src/contexts/aiChatStore', () => ({
  useAiChatActions: () => ({
    actions: {
      newConversation: mocks.newConversation,
      sendAsBackgroundTask: mocks.sendAsBackgroundTask,
    },
  }),
}));
vi.mock('../src/contexts/HarnessTabsContext', () => ({
  useHarnessTabsCore: () => ({
    available: mocks.tabsState.available,
    activeTabId: mocks.tabsState.activeTabId,
    activeTab: mocks.tabsState.activeTab,
    activate: mocks.activate,
  }),
}));

import { useDispatchNomi } from '../src/hooks/useDispatchNomi';
import { MAIN_TAB_ID } from '../src/services/harnessClient';

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('useDispatchNomi', () => {
  it('停在 CLI 标签时继承该标签的 projectId 再回主对话新建后台任务', async () => {
    mocks.tabsState = {
      available: true,
      activeTabId: 'tab-cli-1',
      activeTab: { projectId: 'proj-alpha' },
    };
    const { result } = renderHook(() => useDispatchNomi());
    await act(async () => {
      await result.current();
    });
    expect(mocks.activate).toHaveBeenCalledWith(MAIN_TAB_ID);
    expect(mocks.newConversation).toHaveBeenCalledWith({ projectId: 'proj-alpha' });
    expect(mocks.sendAsBackgroundTask).toHaveBeenCalledWith('检查权限逻辑');
  });

  it('已经在主对话时按默认项目（undefined）新建后台任务', async () => {
    mocks.tabsState = {
      available: true,
      activeTabId: MAIN_TAB_ID,
      activeTab: { projectId: 'should-not-pass' },
    };
    const { result } = renderHook(() => useDispatchNomi());
    await act(async () => {
      await result.current();
    });
    expect(mocks.activate).not.toHaveBeenCalled();
    expect(mocks.newConversation).toHaveBeenCalledWith(undefined);
    expect(mocks.sendAsBackgroundTask).toHaveBeenCalledWith('检查权限逻辑');
  });
});
