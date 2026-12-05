// @vitest-environment happy-dom
/**
 * 右栏 · 一个目录里放了多个项目：直接子目录各自是 git 仓库时，改动按这些子仓库分段，
 * 每段是自己的分支和改动文件（不把嵌套仓库目录当成父仓库的一条未跟踪目录）。
 */
import { cleanup, fireEvent, render, waitFor, within } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ChangesUiProvider, SessionChangesPanel } from '../src/components/SessionWorkspace';
import { harnessClient } from '../src/services/harnessClient';
import type { ConvMessage } from '../src/types/conversation';

const diff = (status: string, gitRoot: string) => ({
  ok: true,
  status,
  stat: '',
  diff: '',
  truncated: false,
  gitRoot,
});

/** 父目录本身不是仓库：子目录各自是仓库 */
const bareParent: Record<string, unknown> = {
  '/w': {
    ok: false,
    status: '',
    stat: '',
    diff: '',
    truncated: false,
    error: 'not a git repository',
  },
  '/w/CTG_container': diff(' M src/a.ts', '/w/CTG_container'),
  '/w/CTG_domestic': diff('?? new.go', '/w/CTG_domestic'),
  '/w/xingyunos-front': diff('', '/w/xingyunos-front'),
};

/** 父目录也是仓库：它只看得到子仓库目录这一条未跟踪项 */
const parentRepo: Record<string, unknown> = {
  '/w': diff('?? CTG_container/\n?? CTG_domestic/', '/w'),
  '/w/CTG_container': diff(' M src/a.ts', '/w/CTG_container'),
  '/w/CTG_domestic': diff('', '/w/CTG_domestic'),
};

let diffs: Record<string, unknown> = bareParent;
let nested: Record<string, string[]> = {
  '/w': ['/w/CTG_container', '/w/CTG_domestic', '/w/xingyunos-front'],
};

vi.mock('../src/services/harnessClient', () => ({
  harnessClient: {
    workspaceList: vi.fn(async () => ({ ok: true, entries: [] })),
    gitBranch: vi.fn(async (cwd: string) => ({ branch: `b-${cwd.split('/').pop()}` })),
    gitSyncStatus: vi.fn(async () => null),
    gitWorktrees: vi.fn(async () => null),
    gitDiff: vi.fn(async (cwd: string) => diffs[cwd]),
    gitRepos: vi.fn(async (cwd: string) => nested[cwd] ?? []),
  },
}));

afterEach(() => {
  cleanup();
  diffs = bareParent;
  nested = {
    '/w': ['/w/CTG_container', '/w/CTG_domestic', '/w/xingyunos-front'],
  };
});

const messages: ConvMessage[] = [];
const mount = (roots: string[]) =>
  render(
    <ChangesUiProvider>
      <SessionChangesPanel rail messages={messages} cwd={roots[0]} roots={roots} />
    </ChangesUiProvider>,
  );

const sectionCwds = (r: ReturnType<typeof mount>) =>
  r.getAllByTestId('repo-section').map((x) => x.getAttribute('data-cwd'));

describe('rail · nested git projects', () => {
  it('父目录不是仓库：每个子仓库一段，段里是自己的分支和改动文件', async () => {
    const r = mount(['/w']);
    await waitFor(() => expect(r.queryAllByTestId('repo-section')).toHaveLength(3));
    expect(sectionCwds(r)).toEqual(['/w/CTG_container', '/w/CTG_domestic', '/w/xingyunos-front']);
    const heads = r.getAllByTestId('repo-section-toggle').map((x) => x.textContent);
    expect(heads[0]).toContain('CTG_container');
    expect(heads[1]).toContain('CTG_domestic');
    expect(heads[2]).toContain('xingyunos-front');
    const sections = r.getAllByTestId('repo-section');
    // 改动来自各自子仓库的 git status（父目录的 not a git repository 不当成一段）
    const filesOf = (s: HTMLElement) =>
      within(s)
        .getAllByTestId('git-row')
        .map((x) => x.getAttribute('data-file'));
    expect(filesOf(sections[0]!)).toEqual(['src/a.ts']);
    expect(filesOf(sections[1]!)).toEqual(['new.go']);
    expect(within(sections[2]!).getByTestId('git-clean')).toBeTruthy();
    await waitFor(() =>
      expect(within(sections[0]!).getByTestId('rail-git-branch').textContent).toContain(
        'b-CTG_container',
      ),
    );
    // 展开的段都有文件列表，合计是各段之和
    for (const s of sections) expect(within(s).getByTestId('git-list')).toBeTruthy();
    expect(r.getByTestId('rail-tab-changes').textContent).toContain('2');
    expect(r.getByTestId('session-changes-panel').getAttribute('data-source')).toBe('git');
  });

  it('父目录也是仓库、自己的改动只有子仓库目录：只列子仓库段，不把目录列成未跟踪项', async () => {
    diffs = parentRepo;
    nested = { '/w': ['/w/CTG_container', '/w/CTG_domestic'] };
    const r = mount(['/w']);
    await waitFor(() => expect(r.queryAllByTestId('repo-section')).toHaveLength(2));
    expect(sectionCwds(r)).toEqual(['/w/CTG_container', '/w/CTG_domestic']);
    const all = r.queryAllByTestId('git-row').map((x) => x.getAttribute('data-file'));
    expect(all).toEqual(['src/a.ts']);
    expect(all.some((f) => /\/$/.test(f ?? ''))).toBe(false);
    const heads = r
      .getAllByTestId('repo-section-toggle')
      .map((x) => x.textContent)
      .join(' ');
    expect(heads).not.toContain('主文件夹');
  });

  it('父目录自己还有别的改动：父目录一段（主文件夹）+ 子仓库段，父目录段不重复子仓库的文件', async () => {
    diffs = { ...parentRepo, '/w': diff('?? CTG_container/\n M README.md', '/w') };
    nested = { '/w': ['/w/CTG_container'] };
    const r = mount(['/w']);
    await waitFor(() => expect(r.queryAllByTestId('repo-section')).toHaveLength(2));
    expect(sectionCwds(r)).toEqual(['/w', '/w/CTG_container']);
    const sections = r.getAllByTestId('repo-section');
    expect(within(sections[0]!).getByTestId('repo-section-toggle').textContent).toContain(
      '主文件夹',
    );
    expect(
      within(sections[0]!)
        .getAllByTestId('git-row')
        .map((x) => x.getAttribute('data-file')),
    ).toEqual(['README.md']);
  });

  it('只有一个文件夹、里面只有一个子仓库：不分段，照常显示这个文件夹', async () => {
    diffs = {
      '/w': diff('?? CTG_container/', '/w'),
      '/w/CTG_container': diff(' M src/a.ts', '/w/CTG_container'),
    };
    nested = { '/w': ['/w/CTG_container'] };
    const r = mount(['/w']);
    await waitFor(() => expect(r.queryAllByTestId('git-row')).toHaveLength(1));
    expect(r.queryAllByTestId('repo-section-toggle')).toHaveLength(0);
    expect(r.queryByTestId('repo-stack')).toBeNull();
    expect(harnessClient.gitDiff).toHaveBeenCalledWith('/w');
  });

  it('段可以收起：收起只剩标题一行；展开的段看得到文件列表', async () => {
    const r = mount(['/w']);
    await waitFor(() => expect(r.queryAllByTestId('repo-section')).toHaveLength(3));
    const first = r.getAllByTestId('repo-section')[0]!;
    expect(within(first).getAllByTestId('git-row')).toHaveLength(1);
    fireEvent.click(within(first).getByTestId('repo-section-toggle'));
    expect(first.getAttribute('data-collapsed')).toBe('true');
    expect(within(first).queryByTestId('git-list')).toBeNull();
    expect(within(first).queryByTestId('git-row')).toBeNull();
    // 收起段头的标题行仍有一行说明：分支
    expect(within(first).getByTestId('repo-section-branch').textContent).toContain(
      'b-CTG_container',
    );
    fireEvent.click(within(first).getByTestId('repo-section-toggle'));
    expect(first.getAttribute('data-collapsed')).toBeNull();
    expect(within(first).getAllByTestId('git-row')).toHaveLength(1);
  });

  it('单目录多子仓库同名文件各自有独立 keyPrefix，点击不会跨段误高亮', async () => {
    diffs = {
      '/w': {
        ok: false,
        status: '',
        stat: '',
        diff: '',
        truncated: false,
        error: 'not a git repository',
      },
      '/w/repo-a': diff(' M README.md', '/w/repo-a'),
      '/w/repo-b': diff(' M README.md', '/w/repo-b'),
    };
    nested = { '/w': ['/w/repo-a', '/w/repo-b'] };
    const r = mount(['/w']);
    await waitFor(() => expect(r.queryAllByTestId('repo-section')).toHaveLength(2));
    const sections = r.getAllByTestId('repo-section');
    const rowA = within(sections[0]!).getByTestId('git-row');
    const rowB = within(sections[1]!).getByTestId('git-row');
    fireEvent.click(within(rowA).getByText('README.md'));
    expect(rowA.getAttribute('data-selected')).toBe('true');
    expect(rowB.getAttribute('data-selected')).not.toBe('true');
  });

  it('父目录存在符号链接（cwd 与 gitRoot 前缀不同）时仍正确过滤嵌套仓库目录', async () => {
    diffs = {
      '/var/w': diff('?? CTG_container/\n?? CTG_domestic/', '/private/var/w'),
      '/var/w/CTG_container': diff(' M src/a.ts', '/private/var/w/CTG_container'),
      '/var/w/CTG_domestic': diff('', '/private/var/w/CTG_domestic'),
    };
    nested = { '/var/w': ['/var/w/CTG_container', '/var/w/CTG_domestic'] };
    const r = mount(['/var/w']);
    await waitFor(() => expect(r.queryAllByTestId('repo-section')).toHaveLength(2));
    expect(sectionCwds(r)).toEqual(['/var/w/CTG_container', '/var/w/CTG_domestic']);
    const heads = r
      .getAllByTestId('repo-section-toggle')
      .map((x) => x.textContent)
      .join(' ');
    expect(heads).not.toContain('主文件夹');
  });

  it('已加载完成后触发刷新不会先把各段清空回 loading 态', async () => {
    const r = mount(['/w']);
    await waitFor(() => expect(r.queryAllByTestId('repo-section')).toHaveLength(3));
    let resolveNextDiff: ((v: unknown) => void) | undefined;
    vi.mocked(harnessClient.gitDiff).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveNextDiff = resolve;
        }),
    );
    fireEvent.click(r.getByTestId('git-refresh'));
    await waitFor(() => expect(resolveNextDiff).toBeDefined());
    expect(r.getAllByTestId('repo-section')).toHaveLength(3);
    expect(r.getByTestId('session-changes-panel').getAttribute('data-source')).toBe('git');
    resolveNextDiff!(bareParent['/w/CTG_container']);
  });
});
