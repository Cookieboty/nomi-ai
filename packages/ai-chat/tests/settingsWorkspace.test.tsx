// @vitest-environment happy-dom
/** 设置仅替换内容区：应用导航可用，会话输入框保持同一个实例。 */
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, expect, it } from 'vitest';

import App from '../src/App';
import { onboardingClient } from '../src/components/Onboarding/client';

afterEach(cleanup);

it('在工作台内容区打开设置，返回后保留原来的草稿和会话树', async () => {
  onboardingClient.setPreparedDone(true);
  const r = render(<App />);
  const input = (await r.findByTestId('chat-input')) as HTMLTextAreaElement;
  fireEvent.change(input, { target: { value: '尚未发送的草稿' } });
  // 52px 导航栏已整条移除：设置入口在侧栏顶部胶囊的用户菜单里
  const sidebar = r.getByTestId('chat-sidebar');
  fireEvent.click(r.getByTestId('user-menu-toggle'));
  fireEvent.click(await r.findByTestId('user-menu-settings'));
  const settings = await r.findByTestId('settings-view');
  expect(settings.closest('[data-testid="workspace-card"]')).toBeTruthy();
  // 侧栏本身不重建（草稿与树都还在里面）；设置占满内容区时会话面板整体撤下
  expect(r.getByTestId('chat-sidebar')).toBe(sidebar);
  expect(r.queryByTestId('sidebar-panel')).toBeNull();
  expect(r.queryByTestId('settings-brand')).toBeNull();
  // 回到对话：面板重新显示
  fireEvent.click(r.getByTestId('pill-sidebar-toggle'));
  await waitFor(() => expect(r.queryByTestId('settings-view')).toBeNull());
  expect(r.getByTestId('chat-input')).toBe(input);
  expect(input.value).toBe('尚未发送的草稿');
  expect(r.getByTestId('sidebar-panel')).toBeTruthy();
  // 再进设置 → Esc 也能回（两条入口都在）
  fireEvent.click(r.getByTestId('user-menu-toggle'));
  fireEvent.click(await r.findByTestId('user-menu-settings'));
  await r.findByTestId('settings-view');
  // 侧栏不再有「返回对话」按钮，Esc 是关闭设置的入口
  fireEvent.keyDown(window, { key: 'Escape' });
  await waitFor(() => expect(r.queryByTestId('settings-view')).toBeNull());
  expect(r.getByTestId('chat-input')).toBe(input);
  expect(input.value).toBe('尚未发送的草稿');
});
