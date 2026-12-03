// @vitest-environment happy-dom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { UserQuestionCard, type UserQuestionRequest } from '../src/components/UserQuestionCard';
import { UserQuestionDock } from '../src/components/UserQuestionCard/dock';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

afterEach(() => {
  cleanup();
  resetFakeApi();
  vi.restoreAllMocks();
});

const request = (): UserQuestionRequest => ({
  id: 'q_1',
  source: 'nomi',
  conversationId: 'c1',
  expiresAt: Date.now() + 60_000,
  questions: [
    {
      id: 'q1',
      prompt: '用哪种？',
      header: '迁移',
      multi: false,
      options: [
        { id: 'a', label: '保留建表', description: '只不回填' },
        { id: 'b', label: '连建表也不要' },
      ],
    },
    {
      id: 'q2',
      prompt: '还要哪些？',
      multi: true,
      options: [
        { id: 'a', label: '索引' },
        { id: 'b', label: '注释' },
      ],
    },
  ],
});

describe('UserQuestionCard', () => {
  it('pages questions and submits the lettered choice plus details', () => {
    const onSubmit = vi.fn();
    const view = render(<UserQuestionCard request={request()} onSubmit={onSubmit} />);
    expect(view.getByTestId('user-question-page').textContent).toMatch(/1/);
    fireEvent.click(view.getAllByTestId('user-question-option')[0]!);
    fireEvent.change(view.getByTestId('user-question-details'), { target: { value: '先别迁' } });
    fireEvent.click(view.getByTestId('user-question-continue'));
    expect(view.getByTestId('user-question-page').textContent).toMatch(/2/);
    fireEvent.keyDown(window, { key: 'b' });
    fireEvent.keyDown(window, { key: 'Enter' });
    expect(onSubmit).toHaveBeenCalledWith({
      action: 'answer',
      answers: [
        { questionId: 'q1', selected: ['a'] },
        { questionId: 'q2', selected: ['b'] },
      ],
      details: '先别迁',
    });
  });

  it('Escape skips, and a typed answer replaces the single choice', () => {
    const onSubmit = vi.fn();
    const view = render(<UserQuestionCard request={request()} onSubmit={onSubmit} />);
    fireEvent.click(view.getAllByTestId('user-question-option')[0]!);
    fireEvent.change(view.getByTestId('user-question-custom'), { target: { value: '我不确定' } });
    fireEvent.keyDown(view.getByTestId('user-question-custom'), { key: 'Enter' });
    expect(onSubmit).not.toHaveBeenCalled();
    fireEvent.keyDown(window, { key: 'Enter' });
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        action: 'answer',
        answers: expect.arrayContaining([
          expect.objectContaining({ questionId: 'q1', selected: [], custom: '我不确定' }),
        ]),
      }),
    );

    onSubmit.mockClear();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onSubmit).toHaveBeenCalledWith({ action: 'skip' });
  });

  it('toggles multi-select with letter keys', () => {
    const onSubmit = vi.fn();
    const view = render(<UserQuestionCard request={request()} onSubmit={onSubmit} />);
    fireEvent.click(view.getByTestId('user-question-next'));
    const opts = view.getAllByTestId('user-question-option');
    fireEvent.keyDown(window, { key: 'a' });
    fireEvent.keyDown(window, { key: 'b' });
    fireEvent.keyDown(window, { key: 'a' });
    fireEvent.click(view.getByTestId('user-question-continue'));
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        answers: [
          { questionId: 'q1', selected: [] },
          { questionId: 'q2', selected: ['b'] },
        ],
      }),
    );
    expect(opts[1]).toBeTruthy();
  });

  it('uses the same card for Codex and ACP questions', () => {
    const onSubmit = vi.fn();
    const codex = request();
    codex.source = 'codex';
    codex.tabId = 'tab-codex';
    codex.questions = [codex.questions[0]!];
    const view = render(<UserQuestionCard request={codex} onSubmit={onSubmit} />);
    fireEvent.click(view.getAllByTestId('user-question-option')[0]!);
    fireEvent.click(view.getByTestId('user-question-continue'));
    expect(onSubmit).toHaveBeenCalledWith({
      action: 'answer',
      answers: [{ questionId: 'q1', selected: ['a'] }],
    });
    view.unmount();

    onSubmit.mockClear();
    const acp = request();
    acp.source = 'acp';
    acp.id = 'q_acp';
    acp.tabId = 'tab-acp';
    const acpView = render(<UserQuestionCard request={acp} onSubmit={onSubmit} />);
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onSubmit).toHaveBeenCalledWith({ action: 'skip' });
    acpView.unmount();
  });

  it('does not animate the card open', () => {
    const css = viewCss();
    expect(css).not.toMatch(/(^|[;\s])animation\s*:/);
    // 图片主题下整张卡要毛玻璃四件套，但普通主题不能有；
    // 把 data-chat-bg 那几段删掉，剩下的（默认主题）必须一点 backdrop 都没有。
    const withoutImageTheme = css.replace(/[^{}]*html\[data-chat-bg\][^{}]*\{[^{}]*\}/g, '');
    expect(withoutImageTheme).not.toMatch(/backdrop-filter\s*:/);
  });
});

function viewCss(): string {
  return readFileSync(
    join(__dirname, '../src/components/UserQuestionCard/index.module.css'),
    'utf8',
  );
}

describe('UserQuestionCard keyboard ownership', () => {
  const one = (): UserQuestionRequest => ({ ...request(), questions: [request().questions[0]!] });

  it('ignores global Enter / Escape while the card is hidden (#358)', () => {
    const onSubmit = vi.fn();
    const view = render(
      <div style={{ display: 'none' }}>
        <UserQuestionCard request={request()} onSubmit={onSubmit} />
      </div>,
    );
    fireEvent.keyDown(window, { key: 'Escape' });
    fireEvent.keyDown(document.body, { key: 'Enter' });
    expect(onSubmit).not.toHaveBeenCalled();
    expect(view.getByTestId('user-question-page').textContent).toMatch(/1/);
  });

  it('leaves keys in the side pane to the side pane card (#358)', () => {
    const main = vi.fn();
    const side = vi.fn();
    const view = render(
      <div>
        <UserQuestionCard request={{ ...one(), id: 'main' }} onSubmit={main} />
        <input data-testid="main-composer" />
        <section data-question-scope="subagent">
          <UserQuestionCard request={{ ...one(), id: 'side' }} onSubmit={side} />
          <input data-testid="side-composer" />
        </section>
      </div>,
    );
    fireEvent.keyDown(view.getByTestId('side-composer'), { key: 'Escape' });
    expect(side).toHaveBeenCalledWith({ action: 'skip' });
    expect(main).not.toHaveBeenCalled();
    side.mockClear();
    fireEvent.keyDown(view.getByTestId('main-composer'), { key: 'Escape' });
    expect(main).toHaveBeenCalledWith({ action: 'skip' });
    expect(side).not.toHaveBeenCalled();
  });

  it('does not submit twice while busy and shows the error (#361)', () => {
    const onSubmit = vi.fn();
    const view = render(<UserQuestionCard request={one()} onSubmit={onSubmit} busy error="oops" />);
    fireEvent.keyDown(window, { key: 'Enter' });
    fireEvent.click(view.getByTestId('user-question-continue'));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(view.getByTestId('user-question-error').textContent).toBe('oops');
  });
});

describe('UserQuestionDock polling & deduplication', () => {
  it('does not resurrect an answered card when 3s poll fires without closed event, and recovers missed events', async () => {
    let pollFn: (() => void) | undefined;
    const origSetInterval = window.setInterval.bind(window);
    vi.spyOn(window, 'setInterval').mockImplementation(((fn: TimerHandler, ms?: number) => {
      if (ms === 3000 && typeof fn === 'function') {
        pollFn = fn as () => void;
        return 9999 as unknown as number;
      }
      return origSetInterval(fn, ms);
    }) as typeof window.setInterval);

    let pendingList: UserQuestionRequest[] = [];
    const fake = installFakeApi(async (ch) => {
      if (ch === 'ai.userQuestion.pending') return pendingList;
      if (ch === 'ai.userQuestion.answer') {
        pendingList = [];
        return { ok: true };
      }
      return {};
    });

    render(<UserQuestionDock conversationId="c1" />);
    await fake.settle();
    expect(pollFn).toBeTypeOf('function');

    // 1. 卡片通过事件到达，用户答复后后端已清空 pending（模拟没推 closed 事件）
    const q1 = {
      ...request(),
      questions: [request().questions[0]!],
      expiresAt: Date.now() + 60_000,
    };
    await fake.emit('ai.userQuestion', q1);
    expect(screen.getByTestId('user-question-card')).toBeTruthy();

    await act(async () => {
      fireEvent.click(screen.getAllByTestId('user-question-option')[0]!);
      fireEvent.click(screen.getByTestId('user-question-continue'));
      await fake.settle();
    });
    expect(screen.queryByTestId('user-question-card')).toBeNull();

    // 2. 触发 3s 轮询：旧事件缓冲不得让已答复的卡复活
    await act(async () => {
      pollFn?.();
      await fake.settle();
    });
    expect(screen.queryByTestId('user-question-card')).toBeNull();

    // 3. 模拟事件通道丢帧，新问题仅出现在 pending 里 → 轮询兜底弹出
    pendingList = [{ ...request(), id: 'q_2', expiresAt: Date.now() + 60_000 }];
    await act(async () => {
      pollFn?.();
      await fake.settle();
    });
    expect(screen.getByTestId('user-question-card')).toBeTruthy();
  });
});
