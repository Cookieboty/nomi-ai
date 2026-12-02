// @vitest-environment happy-dom
import { appContract } from '@nomi-ai/contract/app';
import { createTestClient } from '@nomi-ai/contract/testing';
import {
  DEFAULT_THEME,
  THEMES,
  applyTheme,
  currentTheme,
  initTheme,
  normalizeThemePref,
  resolveTheme,
  setLocaleBackend,
  setThemeBackend,
} from '@nomi-ai/ui';
import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  orderThemes,
  ThemeSettings,
  THEMES_FIRST_ROW,
} from '../src/components/SettingsView/ThemeSettings';
import { CHAT_BG_PRESET_URL, setChatBackground } from '../src/services/chatBackground';
import { installShellBackends } from '../src/services/hostBackends/shell';

afterEach(() => {
  cleanup();
  applyTheme(DEFAULT_THEME);
  localStorage.clear();
  document.documentElement.removeAttribute('data-theme');
});

describe('themes', () => {
  it('new users default to Alabaster; saved choice respected', () => {
    expect(DEFAULT_THEME).toBe('alabaster');
    initTheme();
    expect(document.documentElement.getAttribute('data-theme')).toBe('alabaster');
    localStorage.setItem('cd.theme', 'crystal');
    initTheme();
    // 每个主题都写 data-theme（:root 只是浅色的默认值）
    expect(document.documentElement.getAttribute('data-theme')).toBe('crystal');
    expect(THEMES.map((t) => t.id).sort()).toEqual([
      'alabaster',
      'charcoal',
      'crystal',
      'image',
      'obsidian',
      'sunset',
      'system',
    ]);
  });
  it('maps legacy and consolidated theme ids', () => {
    expect(normalizeThemePref('paper')).toBe('alabaster');
    expect(normalizeThemePref('cream')).toBe('alabaster');
    expect(normalizeThemePref('mist')).toBe('crystal');
    expect(normalizeThemePref('ink')).toBe('charcoal');
    expect(normalizeThemePref('graphite')).toBe('obsidian');
    expect(normalizeThemePref('light')).toBe('light');
    expect(normalizeThemePref('dark')).toBe('dark');
    localStorage.setItem('cd.theme', 'light');
    initTheme();
    expect(currentTheme()).toEqual({ pref: 'alabaster', resolved: 'alabaster' });
    localStorage.setItem('cd.theme', 'dark');
    initTheme();
    expect(currentTheme()).toEqual({ pref: 'obsidian', resolved: 'obsidian' });
  });
  it('follow system resolves dark → obsidian, light → alabaster', () => {
    expect(resolveTheme('system', true)).toBe('obsidian');
    expect(resolveTheme('system', false)).toBe('alabaster');
  });
  it('image theme uses the obsidian palette and persists the image preference', () => {
    expect(normalizeThemePref('image')).toBe('image');
    expect(resolveTheme('image', true)).toBe('obsidian');
    expect(resolveTheme('image', false)).toBe('obsidian');
    localStorage.setItem('cd.theme', 'image');
    initTheme();
    expect(currentTheme()).toEqual({ pref: 'image', resolved: 'obsidian' });
    expect(document.documentElement.dataset.themePref).toBe('image');
    expect(document.documentElement.dataset.theme).toBe('obsidian');
  });
  it('only image theme reveals image controls and hides them on other themes', async () => {
    applyTheme(DEFAULT_THEME);
    await setChatBackground({ imageUrl: CHAT_BG_PRESET_URL });
    const view = render(<ThemeSettings />);
    // 精简后内置共 6 个，默认一行全部展示；「跟随系统」是标题行的开关，不占色卡
    expect(view.getAllByRole('radio')).toHaveLength(6);
    expect(view.queryByTestId('theme-more')).toBeNull();
    expect(view.queryByTestId('theme-system')).toBeNull();
    expect(view.getByTestId('theme-follow-system')).toBeTruthy();
    expect(view.queryByTestId('image-theme-settings')).toBeNull();
    fireEvent.click(view.getByTestId('theme-image'));
    await waitFor(() => expect(view.getByTestId('image-theme-settings')).toBeTruthy());
    expect(view.getAllByRole('slider')).toHaveLength(2);
    expect(view.queryByTestId('settings-chat-bg')).toBeNull();
    fireEvent.click(view.getByTestId('theme-obsidian'));
    expect(view.queryByTestId('image-theme-settings')).toBeNull();
    expect(view.queryAllByRole('slider')).toHaveLength(0);
    act(() => applyTheme('image'));
    expect(view.getByTestId('chat-bg-pick')).toBeTruthy();
  });
  it('picker applies theme and persists via the contract (theme.set)', async () => {
    const set = vi.fn(({ pref }: { pref: string }) =>
      pref === 'system'
        ? { pref: 'system' as const, resolved: 'crystal' as const }
        : { pref: 'crystal' as const, resolved: 'crystal' as const },
    );
    const { api, close } = createTestClient(
      appContract,
      { 'theme.set': set },
      { caller: { surface: 'chat', trusted: true } },
    );
    installShellBackends(api);
    try {
      const r = render(<ThemeSettings />);
      fireEvent.click(r.getByTestId('theme-crystal'));
      expect(document.documentElement.getAttribute('data-theme')).toBe('crystal');
      await waitFor(() => expect(set).toHaveBeenCalledWith({ pref: 'crystal' }, expect.anything()));
      expect(r.getByTestId('theme-crystal').getAttribute('aria-checked')).toBe('true');
      fireEvent.click(r.getByTestId('theme-follow-system'));
      await waitFor(() => expect(set).toHaveBeenCalledWith({ pref: 'system' }, expect.anything()));
      await waitFor(() => expect(currentTheme()).toEqual({ pref: 'system', resolved: 'crystal' }));
      // 关掉跟随系统：停在当前看到的那套
      fireEvent.click(r.getByTestId('theme-follow-system'));
      await waitFor(() =>
        expect(set).toHaveBeenLastCalledWith({ pref: 'crystal' }, expect.anything()),
      );
      applyTheme('charcoal');
      expect(currentTheme().resolved).toBe('charcoal');
    } finally {
      setThemeBackend(null);
      setLocaleBackend(null);
      close();
    }
  });
});

describe('主题排序', () => {
  const custom = (id: string) => ({
    id,
    format: 1,
    name: { zh: id },
    base: 'light' as const,
    seeds: {},
  });
  const ids = (pref: Parameters<typeof orderThemes>[0], customs = [custom('mine01')]) =>
    orderThemes(pref, customs).map((x) => x.id);

  it('我的主题在最前，不含跟随系统；当前主题在第一行时不动', () => {
    const base = ids('alabaster');
    expect(base[0]).toBe('custom:mine01');
    expect(base).not.toContain('system');
    expect(ids(base[2]!)).toEqual(base);
  });

  it('当前主题不在第一行时挪到第一行最后一个', () => {
    const base = ids('alabaster');
    const far = base[base.length - 1]!;
    const moved = ids(far);
    expect(moved[0]).toBe('custom:mine01');
    expect(moved[THEMES_FIRST_ROW - 1]).toBe(far);
    expect([...moved].sort()).toEqual([...base].sort());
  });
});
