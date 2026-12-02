// @vitest-environment happy-dom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  ChangesUiProvider,
  INLINE_DIFF_MAX_FILES,
  TurnEditSummaryCard,
} from '../src/components/SessionWorkspace';
import { ResourceScopeProvider } from '../src/contexts/ResourceContext';
import { harnessClient } from '../src/services/harnessClient';
import type { ChangeEntry } from '../src/utils/sessionChanges';
import type { FileDiff } from '../src/utils/toolTrace';

vi.mock('../src/services/harnessClient', () => ({
  harnessClient: {
    workspaceRead: vi.fn(),
    workspaceWrite: vi.fn(),
    workspaceDelete: vi.fn(),
    workspaceGitCheckout: vi.fn(),
  },
}));

function fakeDiff(file: string, added = 1, removed = 0): FileDiff {
  return {
    file,
    changeKind: 'edit',
    diff: {
      added,
      removed,
      lines: [
        { type: 'del', text: 'old', oldNo: 1 },
        { type: 'add', text: 'new', newNo: 1 },
      ],
    },
  };
}

function entry(file: string, i: number): ChangeEntry {
  return {
    file,
    added: 1 + i,
    removed: i,
    status: 'modified',
    letter: 'M',
    diff: fakeDiff(file, 1 + i, i),
    messageId: 'm1',
  };
}

describe('TurnEditSummaryCard', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it(`renders inline DiffView when file count ≤ ${INLINE_DIFF_MAX_FILES}`, () => {
    expect(INLINE_DIFF_MAX_FILES).toBe(3);
    const entries = [entry('a.ts', 0), entry('b.ts', 1), entry('c.ts', 2)];
    render(
      <ChangesUiProvider>
        <TurnEditSummaryCard messageId="m1" entries={entries} cwd="/tmp" />
      </ChangesUiProvider>,
    );
    const card = screen.getByTestId('turn-edit-summary');
    expect(card.getAttribute('data-mode')).toBe('inline');
    expect(screen.getByTestId('turn-inline-diffs')).toBeTruthy();
    expect(screen.getAllByTestId('turn-inline-diff')).toHaveLength(3);
    // 默认只列文件，行级 Diff 收起
    expect(screen.queryByTestId('tool-diff')).toBeNull();
    expect(screen.queryByTestId('turn-edit-file')).toBeNull();
    expect(screen.queryByTestId('turn-show-more')).toBeNull();
    expect(screen.getByTestId('turn-view-changes')).toBeTruthy();
    expect(screen.getByTestId('turn-open-fullscreen')).toBeTruthy();
  });

  it('only shows the change record, with an "open to the side" button when a preview is available', () => {
    const entries = [entry('a.ts', 0), entry('b.ts', 1)];
    const open = vi.fn();
    render(
      <ResourceScopeProvider
        value={{ scope: { id: 'nomi:1', cwd: '/tmp' }, open, openDiff: vi.fn() }}
      >
        <ChangesUiProvider>
          <TurnEditSummaryCard messageId="m1" entries={entries} cwd="/tmp" />
        </ChangesUiProvider>
      </ResourceScopeProvider>,
    );
    // 只有变更记录，没有跳转到源文件（点击行仍是看变更）
    const buttons = screen.getAllByTestId('turn-open-in-side');
    expect(buttons).toHaveLength(2);
    // 已改成文字按钮（不再是图标 + aria-label）
    expect(buttons[0]!.textContent).toBe('打开文件');
    expect(buttons[0]!.getAttribute('aria-label')).toBeNull();
    expect(buttons[0]!.getAttribute('title')).toBeNull();
    fireEvent.click(buttons[0]!);
    expect(open).toHaveBeenCalledWith('/tmp/a.ts', expect.objectContaining({ cwd: '/tmp' }));
  });

  it('uses compact file list when file count ≥ 4', () => {
    const entries = [0, 1, 2, 3].map((i) => entry(`f${i}.ts`, i));
    render(
      <ChangesUiProvider>
        <TurnEditSummaryCard messageId="m1" entries={entries} cwd="/tmp" />
      </ChangesUiProvider>,
    );
    const card = screen.getByTestId('turn-edit-summary');
    expect(card.getAttribute('data-mode')).toBe('compact');
    expect(screen.queryByTestId('turn-inline-diffs')).toBeNull();
    expect(screen.getAllByTestId('turn-edit-file')).toHaveLength(3);
    expect(screen.getByTestId('turn-show-more').textContent).toMatch(/再显示\s*1/);
  });

  it('expands an inline Diff on toggle and collapses it again', () => {
    const entries = [entry('only.ts', 0)];
    render(
      <ChangesUiProvider>
        <TurnEditSummaryCard messageId="m1" entries={entries} cwd="/tmp" />
      </ChangesUiProvider>,
    );
    expect(screen.queryByTestId('tool-diff')).toBeNull();
    fireEvent.click(screen.getByTestId('turn-inline-toggle'));
    expect(screen.getByTestId('tool-diff')).toBeTruthy();
    fireEvent.click(screen.getByTestId('turn-inline-toggle'));
    expect(screen.queryByTestId('tool-diff')).toBeNull();
  });

  describe('撤销：应用内确认（不再使用 window.confirm / alert）', () => {
    const renderCard = () =>
      render(
        <ChangesUiProvider>
          <TurnEditSummaryCard messageId="m1" entries={[entry('only.ts', 0)]} cwd="/tmp" />
        </ChangesUiProvider>,
      );

    it('先显示确认条，取消后不写盘', () => {
      const confirm = vi.fn();
      vi.stubGlobal('confirm', confirm);
      renderCard();
      fireEvent.click(screen.getByTestId('turn-undo'));
      expect(screen.getByTestId('turn-undo-confirm')).toBeTruthy();
      fireEvent.click(screen.getByTestId('turn-undo-cancel'));
      expect(screen.queryByTestId('turn-undo-confirm')).toBeNull();
      expect(harnessClient.workspaceWrite).not.toHaveBeenCalled();
      expect(confirm).not.toHaveBeenCalled();
    });

    it('确认后写回旧内容并收起卡片（读当前内容，只把新片段换回旧片段）', async () => {
      vi.mocked(harnessClient.workspaceRead).mockResolvedValue({
        ok: true,
        content: 'head\nnew\ntail\n',
      });
      vi.mocked(harnessClient.workspaceWrite).mockResolvedValue({ ok: true });
      renderCard();
      fireEvent.click(screen.getByTestId('turn-undo'));
      fireEvent.click(screen.getByTestId('turn-undo-confirm-ok'));
      await waitFor(() => expect(screen.queryByTestId('turn-edit-summary')).toBeNull());
      expect(harnessClient.workspaceWrite).toHaveBeenCalledWith(
        '/tmp',
        'only.ts',
        'head\nold\ntail\n',
      );
    });

    it('失败时在卡片内提示，不弹 window.alert', async () => {
      const alert = vi.fn();
      vi.stubGlobal('alert', alert);
      vi.mocked(harnessClient.workspaceRead).mockResolvedValue({ ok: true, content: 'new\n' });
      vi.mocked(harnessClient.workspaceWrite).mockResolvedValue({ ok: false, error: 'EACCES' });
      renderCard();
      fireEvent.click(screen.getByTestId('turn-undo'));
      fireEvent.click(screen.getByTestId('turn-undo-confirm-ok'));
      const notice = await screen.findByTestId('turn-undo-notice');
      expect(notice.textContent).toContain('EACCES');
      expect(alert).not.toHaveBeenCalled();
      expect(screen.getByTestId('turn-edit-summary')).toBeTruthy();
    });

    it('文件之后又被改过：提示无法安全撤销，不写盘', async () => {
      vi.mocked(harnessClient.workspaceRead).mockResolvedValue({ ok: true, content: 'other\n' });
      renderCard();
      fireEvent.click(screen.getByTestId('turn-undo'));
      fireEvent.click(screen.getByTestId('turn-undo-confirm-ok'));
      const notice = await screen.findByTestId('turn-undo-notice');
      expect(notice.textContent).toContain('无法安全撤销');
      expect(harnessClient.workspaceWrite).not.toHaveBeenCalled();
    });
  });
});
