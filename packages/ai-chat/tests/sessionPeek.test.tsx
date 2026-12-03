// @vitest-environment happy-dom
/** 悬停卡片：Nomi 委派出去的 agent 会话写明「由 Nomi 委派给 X」 */
import { cleanup, render, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it } from 'vitest';

import { SessionPeek } from '../src/components/Sidebar/SessionPeek';
import type { HarnessTabMeta } from '../src/services/harnessClient';

afterEach(cleanup);

const meta = {
  id: 'c1',
  name: '分析当前工作区',
  backend: 'codex',
  createdAt: 1,
  updatedAt: 2,
} as never;
const tab = (delegation?: unknown) =>
  ({
    id: 't1',
    backend: 'codex',
    cwd: '/w/app',
    status: 'idle',
    unread: 0,
    delegation,
  }) as unknown as HarnessTabMeta;

describe('SessionPeek', () => {
  it('委派出去的会话写明由谁委派给哪个 agent', () => {
    render(<SessionPeek c={meta} tab={tab({ by: 'nomi' })} top={0} left={0} />);
    expect(screen.getByTestId('session-peek-delegated').textContent).toBe('由 Nomi 委派给 Codex');
  });

  it('自己开的 agent 会话没有这一行', () => {
    render(<SessionPeek c={meta} tab={tab()} top={0} left={0} />);
    expect(screen.queryByTestId('session-peek-delegated')).toBeNull();
  });

  it('Nomi 会话按 done / outcome 显示对应状态文字，失败与停止不误显示已完成 (#408)', () => {
    const nomi = { ...meta, backend: 'nomi' } as never;
    const { rerender } = render(
      <SessionPeek c={nomi} tab={undefined} done outcome="done" top={0} left={0} />,
    );
    expect(screen.getByText('已完成')).toBeTruthy();

    rerender(<SessionPeek c={nomi} tab={undefined} outcome="error" top={0} left={0} />);
    expect(screen.getByText('出错')).toBeTruthy();
    expect(screen.queryByText('已完成')).toBeNull();

    rerender(<SessionPeek c={nomi} tab={undefined} outcome="stopped" top={0} left={0} />);
    expect(screen.getByText('已停止')).toBeTruthy();
    expect(screen.queryByText('已完成')).toBeNull();
  });

  it('Nomi 会话悬停卡展示 runtimeBackend 对应的底座图标与名称', () => {
    const nomiClaude = { ...meta, backend: 'nomi', runtimeBackend: 'claude' } as never;
    const { rerender } = render(<SessionPeek c={nomiClaude} tab={undefined} top={0} left={0} />);
    const card = screen.getByTestId('session-peek');
    expect(card.querySelector('[data-testid="endpoint-icon-claude"]')).toBeTruthy();
    expect(screen.getByRole('img', { name: 'Claude Code' })).toBeTruthy();

    const nomiApi = { ...meta, backend: 'nomi', runtimeBackend: 'api' } as never;
    rerender(<SessionPeek c={nomiApi} tab={undefined} top={0} left={0} />);
    expect(card.querySelector('[data-testid="endpoint-icon-nomi"]')).toBeTruthy();
    expect(screen.getByRole('img', { name: 'Nomi' })).toBeTruthy();
  });
});
