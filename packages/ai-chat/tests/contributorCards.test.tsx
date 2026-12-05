// @vitest-environment happy-dom
import type { CardEdition } from '@nomi-ai/contributor-cards';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ContributorCards } from '../src/components/SettingsView/ContributorCards';

vi.mock('@nomi-ai/contributor-cards', async () => {
  const actual = await vi.importActual('@nomi-ai/contributor-cards');
  return {
    ...actual,
    rasterizeSvgToPng: vi.fn(async () => new Blob(['png'], { type: 'image/png' })),
  };
});

const edition: CardEdition = {
  repo: 'Cookieboty/nomi-ai',
  editionYear: 2026,
  generatedAt: '2026-12-05T00:00:00.000Z',
  permissions: 'resolved',
  cards: [
    {
      id: 2,
      login: 'ada',
      displayName: 'Ada',
      avatarUrl: null,
      role: 'Contributor',
      rarity: 'ink',
      rarityLabel: '墨迹 · Ink',
      mergedPrs: 1,
      commits: 3,
      prReviews: 0,
      firstContribution: '2025-11-01T00:00:00.000Z',
      sinceLabel: 'Since Nov 2025',
      serial: 'NOMI-2026-#0002',
    },
    {
      id: 1,
      login: 'cookieboty',
      displayName: 'CookieBoty',
      avatarUrl: null,
      role: 'Maintainer',
      rarity: 'core',
      rarityLabel: '核心 · Core',
      mergedPrs: 10,
      commits: 20,
      prReviews: 1,
      firstContribution: '2025-05-01T00:00:00.000Z',
      sinceLabel: 'Since May 2025',
      serial: 'NOMI-2026-#0001',
    },
  ],
};

afterEach(() => {
  cleanup();
  localStorage.clear();
});

describe('贡献者卡', () => {
  it('按用户名显示卡面，未知账号说明没有这张卡', () => {
    render(<ContributorCards edition={edition} />);
    expect(screen.getByTestId('contributor-cards').textContent).toContain('不是全网排名');
    fireEvent.change(screen.getByTestId('contributor-cards-login'), {
      target: { value: '@ada' },
    });
    fireEvent.click(screen.getByTestId('contributor-cards-view'));
    const preview = screen.getByTestId('contributor-cards-preview');
    expect(preview.innerHTML).toContain('NOMI-2026-#0002');
    expect(preview.innerHTML).toContain('>3<');
    expect(preview.innerHTML).toContain('>0<');
    expect(preview.innerHTML).not.toContain('percentile');
    fireEvent.change(screen.getByTestId('contributor-cards-login'), {
      target: { value: 'nobody' },
    });
    fireEvent.click(screen.getByTestId('contributor-cards-view'));
    expect(screen.getByTestId('contributor-cards-missing').textContent).toContain('没有这个账号');
  });

  it('贡献者墙按快照顺序排列，点一个人就显示那张卡', () => {
    render(<ContributorCards edition={edition} />);
    const buttons = screen.getAllByRole('button', { name: /@/ });
    expect(buttons.map((button) => button.textContent)).toEqual([
      'Ada@ada',
      'CookieBoty@cookieboty',
    ]);
    fireEvent.click(buttons[1]!);
    expect(screen.getByTestId('contributor-cards-preview').innerHTML).toContain('NOMI-2026-#0001');
    expect(screen.getByTestId('contributor-cards-preview').innerHTML).toContain('Maintainer');
  });

  it('下载 SVG，并在复制失败时说明可以改下 PNG', async () => {
    const create = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:card');
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
    render(<ContributorCards edition={edition} />);
    fireEvent.change(screen.getByTestId('contributor-cards-login'), { target: { value: 'ada' } });
    fireEvent.click(screen.getByTestId('contributor-cards-view'));
    fireEvent.click(screen.getByTestId('contributor-cards-svg'));
    expect(create).toHaveBeenCalled();
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { write: vi.fn(async () => Promise.reject(new Error('no'))) },
    });
    fireEvent.click(screen.getByTestId('contributor-cards-copy'));
    expect(await screen.findByTestId('contributor-cards-notice')).toHaveProperty(
      'textContent',
      '没有复制成功，可以改用下载 PNG。',
    );
  });
});
