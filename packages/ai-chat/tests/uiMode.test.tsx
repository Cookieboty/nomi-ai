// @vitest-environment happy-dom
/**
 * Agents 模式 / CLI 模式：
 * - 默认 Agents 模式；只有装了 agent 且选了 CLI 模式才是工作台（dev）；
 * - 右上角按钮写「要去的模式」，只在装了 agent 时出现；
 * - 看板的「派出」：Agents 模式只能派出 Nomi，CLI 模式还能直接开 CLI；
 * - Nomi 派出的 agent 不算独立 CLI 会话，打开独立 CLI 会话前先进 CLI 模式。
 */
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { FleetPage } from '../src/components/Fleet/FleetPage';
import { ModeSwitch } from '../src/components/ModeSwitch';
import {
  getChatMode,
  getCliPresent,
  getUiMode,
  getUiModeHintSeen,
  setChatMode,
  setCliPresent,
  setUiMode,
  setUiModeHintSeen,
} from '../src/services/chatPrefs';
import type { FleetState } from '../src/services/fleetClient';
import type { HarnessTabMeta } from '../src/services/harnessClient';
import {
  consumeExplicitCliEntry,
  enterCliModeFor,
  isStandaloneCliTab,
  standaloneActivity,
} from '../src/services/uiModeRouting';

beforeEach(() => {
  localStorage.clear();
  consumeExplicitCliEntry();
});
afterEach(cleanup);

const tab = (over: Partial<HarnessTabMeta>): HarnessTabMeta =>
  ({
    id: 't',
    title: '',
    backend: 'claude',
    cwd: '/w',
    cliSessionId: null,
    status: 'idle',
    unread: 0,
    createdAt: 0,
    updatedAt: 0,
    ...over,
  }) as HarnessTabMeta;

describe('界面形态：检测结果与用户选的模式分开存', () => {
  it('默认 Agents 模式；装了 agent 也还是 Agents（normal），选了 CLI 模式才是工作台', () => {
    expect(getUiMode()).toBe('agents');
    expect(getChatMode()).toBe('normal');
    setCliPresent(true);
    expect(getCliPresent()).toBe(true);
    expect(getChatMode()).toBe('normal');
    setUiMode('cli');
    expect(getChatMode()).toBe('dev');
  });

  it('选了 CLI 模式但 agent 被卸载：回到只有 Nomi；装回来后仍记得 CLI 模式', () => {
    setCliPresent(true);
    setUiMode('cli');
    setCliPresent(false);
    expect(getChatMode()).toBe('normal');
    expect(getUiMode()).toBe('cli');
    setCliPresent(true);
    expect(getChatMode()).toBe('dev');
  });

  it('老版本装了 agent 的用户（chatMode=dev、没有 uiMode）升级后进 Agents 模式', () => {
    localStorage.setItem('ai-chat:chatMode', 'dev');
    expect(getCliPresent()).toBe(true);
    expect(getUiMode()).toBe('agents');
    expect(getChatMode()).toBe('normal');
  });

  it('setChatMode 一次设定（测试与旧调用）：dev = 装了 + CLI 模式', () => {
    setChatMode('dev');
    expect(getCliPresent()).toBe(true);
    expect(getUiMode()).toBe('cli');
    setChatMode('normal');
    expect(getChatMode()).toBe('normal');
    expect(getUiMode()).toBe('agents');
  });

  it('升级提示只出现一次', () => {
    expect(getUiModeHintSeen()).toBe(false);
    setUiModeHintSeen();
    expect(getUiModeHintSeen()).toBe(true);
  });
});

describe('会话归属', () => {
  it('Nomi 派出的 agent 与主槽都不算独立 CLI 会话', () => {
    expect(isStandaloneCliTab(tab({ id: 'a' }))).toBe(true);
    expect(isStandaloneCliTab(tab({ id: 'main', backend: 'nomi' }))).toBe(false);
    expect(
      isStandaloneCliTab(
        tab({
          id: 'd',
          delegation: { by: 'nomi', goal: 'g', approvals: { asked: 0, denied: 0, timedOut: 0 } },
        }),
      ),
    ).toBe(false);
  });

  it('后台提醒只数独立 CLI 会话：在跑 / 排队的个数，等授权单独标出', () => {
    const delegated = tab({
      id: 'd',
      status: 'running',
      delegation: { by: 'nomi', goal: 'g', approvals: { asked: 0, denied: 0, timedOut: 0 } },
    });
    expect(
      standaloneActivity([
        tab({ id: 'a', status: 'running' }),
        tab({ id: 'b', status: 'queued' }),
        tab({ id: 'c', status: 'idle' }),
        delegated,
      ]),
    ).toEqual({ standalone: 3, busy: 2, attention: false });
    expect(
      standaloneActivity([
        tab({
          id: 'a',
          sandboxPending: [{ id: 's', kind: 'file', value: 'x', op: 'write', path: '/x', at: 0 }],
        }),
      ]).attention,
    ).toBe(true);
    expect(standaloneActivity(undefined)).toEqual({ standalone: 0, busy: 0, attention: false });
  });

  it('打开独立 CLI 会话先进 CLI 模式，并标记「为打开指定会话」（不再恢复离开前的会话）', () => {
    setCliPresent(true);
    enterCliModeFor('codex');
    expect(getUiMode()).toBe('cli');
    expect(consumeExplicitCliEntry()).toBe(true);
    expect(consumeExplicitCliEntry()).toBe(false);
    // 已经在 CLI 模式：不再标记
    enterCliModeFor('claude');
    expect(consumeExplicitCliEntry()).toBe(false);
  });

  it('没装 agent、或目标是 Nomi：不切模式', () => {
    enterCliModeFor('claude');
    expect(getUiMode()).toBe('agents');
    setCliPresent(true);
    enterCliModeFor('nomi');
    enterCliModeFor(undefined);
    expect(getUiMode()).toBe('agents');
  });
});

describe('右上角的模式切换', () => {
  it('没装 agent 时不出现', () => {
    render(<ModeSwitch />);
    expect(screen.queryByTestId('mode-switch')).toBeNull();
  });

  it('写要去的模式：Agents 模式里点它进 CLI 模式，再点回到 Agents 模式', () => {
    setCliPresent(true);
    render(<ModeSwitch />);
    const btn = screen.getByTestId('mode-switch');
    expect(btn.getAttribute('data-mode')).toBe('agents');
    expect(btn.getAttribute('title')).toBeNull();
    expect(btn.getAttribute('aria-label')).toBeTruthy();
    fireEvent.click(btn);
    expect(getUiMode()).toBe('cli');
    expect(screen.getByTestId('mode-switch').getAttribute('data-mode')).toBe('cli');
    fireEvent.click(screen.getByTestId('mode-switch'));
    expect(getUiMode()).toBe('agents');
  });

  it('agent 被卸载时按钮随之消失', () => {
    setCliPresent(true);
    render(<ModeSwitch />);
    expect(screen.getByTestId('mode-switch')).toBeTruthy();
    act(() => setCliPresent(false));
    expect(screen.queryByTestId('mode-switch')).toBeNull();
  });
});

const emptyBoard: FleetState = {
  agents: [],
  nomi: { usage: { rssBytes: 0, cpuPercent: 0, processes: 0 } },
  externalIdle: { processes: 0, rssBytes: 0, items: [] },
  system: { totalMemBytes: 1, cores: 1, cpuPercent: 0, pressure: 'normal' },
  governor: { autoPause: true },
  policy: { mode: 'balanced', maxParallel: 5 },
  policyOptions: [{ mode: 'balanced', maxParallel: 5 }],
  sampledAt: 0,
} as unknown as FleetState;

describe('看板的「派出」跟着模式走', () => {
  it('Agents 模式：只能派出 Nomi', () => {
    const onDispatchNomi = vi.fn();
    render(
      <FleetPage
        active
        state={emptyBoard}
        onBack={() => undefined}
        onDispatchNomi={onDispatchNomi}
      />,
    );
    expect(screen.queryByTestId('dispatch-cli-claude')).toBeNull();
    expect(screen.queryByTestId('dispatch-cli-codex')).toBeNull();
    fireEvent.click(screen.getByTestId('dispatch-nomi'));
    expect(onDispatchNomi).toHaveBeenCalledTimes(1);
  });

  it('CLI 模式：派出 Nomi 是主按钮，旁边可以直接开 CLI', () => {
    const onDispatchNomi = vi.fn();
    const onDispatch = vi.fn();
    render(
      <FleetPage
        active
        state={emptyBoard}
        onBack={() => undefined}
        onDispatchNomi={onDispatchNomi}
        onDispatch={onDispatch}
      />,
    );
    expect(screen.getByTestId('dispatch-nomi').className).toContain('primary');
    fireEvent.click(screen.getByTestId('dispatch-cli-claude'));
    expect(onDispatch).toHaveBeenCalledWith('claude');
    expect(onDispatchNomi).not.toHaveBeenCalled();
  });
});
