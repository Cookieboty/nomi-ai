// @vitest-environment happy-dom
/**
 * 本机官方登录卡片按清单能力位 capabilities.localAuth 显示（不按 CLI 名字）：
 * 有能力的（现只有 antigravity）显示状态与登录；没有的不显示登录 / 退出，也不问内核。
 */
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { resetConfirmDialogForTest } from '../src/components/ConfirmDialog';
import { CliLocalAuthCard } from '../src/components/ProvidersPage/CliLocalAuthCard';
import { cliLocalAuthClient } from '../src/services/cliLocalAuthClient';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

// fakeApi 没导出事件订阅（`api.on`，本机登录事件）：这里补上，卡片才能订阅；过程调用仍走 fake API
const listeners = new Map<string, Set<(payload: unknown) => void>>();

vi.mock('../src/services/api', async () => {
  const fake = await import('./helpers/fakeApi');
  return {
    ...fake.fakeApiModule(),
    on: (event: string, fn: (payload: unknown) => void) => {
      const set = listeners.get(event) ?? new Set();
      set.add(fn);
      listeners.set(event, set);
      return () => set.delete(fn);
    },
  };
});

/** 记下卡片问内核的过程名（经 cliLocalAuthClient 的调用） */
const calls: string[] = [];

beforeEach(() => {
  const status = cliLocalAuthClient.status.bind(cliLocalAuthClient);
  vi.spyOn(cliLocalAuthClient, 'status').mockImplementation((kind, probe) => {
    calls.push(`cli.localAuthStatus:${kind}:${probe ? 1 : 0}`);
    return status(kind, probe);
  });
  const loginStart = cliLocalAuthClient.loginStart.bind(cliLocalAuthClient);
  vi.spyOn(cliLocalAuthClient, 'loginStart').mockImplementation((kind) => {
    calls.push(`cli.localAuthLoginStart:${kind}`);
    return loginStart(kind);
  });
});

afterEach(() => {
  cleanup();
  resetConfirmDialogForTest();
  listeners.clear();
  calls.length = 0;
  vi.restoreAllMocks();
  resetFakeApi();
});

/** 假内核：本机登录状态（其余过程给空对象） */
function setupLocalAuth(loggedIn: boolean) {
  installFakeApi(async (name: string, input?: { kind?: string }) => {
    if (name === 'cli.localAuthStatus')
      return { kind: input?.kind, loggedIn, canLogin: true, canLogout: true };
    return {};
  });
}

describe('CliLocalAuthCard 按能力位显示', () => {
  it('antigravity 已登录但缓存未命中时：探测期间显示检测中，不误闪未登录，完成后显示已登录', async () => {
    let resolveProbe!: (v: unknown) => void;
    const probePromise = new Promise((resolve) => {
      resolveProbe = resolve;
    });
    installFakeApi(async (name: string, input?: { kind?: string; probe?: boolean }) => {
      if (name === 'cli.localAuthStatus') {
        if (input?.probe) return probePromise;
        return { kind: input?.kind, loggedIn: false, canLogin: true, canLogout: true };
      }
      return {};
    });

    const r = render(<CliLocalAuthCard kind="antigravity" />);
    await waitFor(() => {
      expect(calls).toContain('cli.localAuthStatus:antigravity:0');
      expect(calls).toContain('cli.localAuthStatus:antigravity:1');
    });
    expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('检测中…');

    resolveProbe({ kind: 'antigravity', loggedIn: true, canLogin: true, canLogout: true });
    await waitFor(() =>
      expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('已登录'),
    );
    expect(r.getByTestId('cli-local-auth-logout')).toBeTruthy();
  });

  it('antigravity 未登录时：自动探测完成后显示未登录，点击刷新可再次发起探针', async () => {
    setupLocalAuth(false);
    const r = render(<CliLocalAuthCard kind="antigravity" />);
    await waitFor(() =>
      expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('未登录'),
    );
    expect(r.getByTestId('cli-local-auth-login')).toBeTruthy();
    expect(r.queryByTestId('cli-local-auth-logout')).toBeNull();
    expect(calls).toContain('cli.localAuthStatus:antigravity:0');
    expect(calls).toContain('cli.localAuthStatus:antigravity:1');

    const probeCallsBefore = calls.filter((c) => c === 'cli.localAuthStatus:antigravity:1').length;
    fireEvent.click(r.getByTestId('cli-local-auth-refresh'));
    await waitFor(() =>
      expect(calls.filter((c) => c === 'cli.localAuthStatus:antigravity:1').length).toBe(
        probeCallsBefore + 1,
      ),
    );
  });

  it('没有 localAuth 能力的 CLI（claude）：只说明用本机登录，不渲染登录 / 退出，也不问内核', async () => {
    setupLocalAuth(false);
    const r = render(<CliLocalAuthCard kind="claude" />);
    expect(r.getByTestId('cli-local-only-claude')).toBeTruthy();
    expect(r.queryByTestId('cli-local-auth-login')).toBeNull();
    expect(r.queryByTestId('cli-local-auth-logout')).toBeNull();
    expect(r.queryByTestId('cli-local-auth-refresh')).toBeNull();
    expect(r.queryByTestId('cli-local-auth-status-badge')).toBeNull();
    await waitFor(() => expect(listeners.get('cli.localAuthEvent')?.size ?? 0).toBe(0));
    expect(calls).toEqual([]);
  });

  it('点击退出登录时弹出共享客户端警示确认框，取消不登出、确认后才登出', async () => {
    let loggedIn = true;
    installFakeApi(async (name: string, input?: { kind?: string }) => {
      if (name === 'cli.localAuthStatus') {
        return { kind: input?.kind, loggedIn, canLogin: true, canLogout: true };
      }
      if (name === 'cli.localAuthLogout') {
        calls.push(`cli.localAuthLogout:${input?.kind}`);
        loggedIn = false;
        return { loggedIn: false };
      }
      return {};
    });

    const r = render(<CliLocalAuthCard kind="antigravity" />);
    await waitFor(() =>
      expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('已登录'),
    );

    fireEvent.click(r.getByTestId('cli-local-auth-logout'));
    const dialog = await screen.findByTestId('confirm-dialog');
    expect(dialog.textContent).toContain('Antigravity 客户端');
    expect(dialog.textContent).toContain('agy CLI');

    fireEvent.click(screen.getByTestId('confirm-dialog-cancel'));
    await waitFor(() => expect(screen.queryByTestId('confirm-dialog')).toBeNull());
    expect(calls.filter((c) => c.startsWith('cli.localAuthLogout:'))).toEqual([]);
    expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('已登录');

    fireEvent.click(r.getByTestId('cli-local-auth-logout'));
    await screen.findByTestId('confirm-dialog');
    fireEvent.click(screen.getByTestId('confirm-dialog-ok'));
    await waitFor(() => expect(calls).toContain('cli.localAuthLogout:antigravity'));
    await waitFor(() =>
      expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('未登录'),
    );
  });

  it('点击登录后收到无 url 的 waiting 事件与 done 事件也能正常展示等待与完成提示', async () => {
    let loggedIn = false;
    const fake = installFakeApi(async (name: string, input?: { kind?: string }) => {
      if (name === 'cli.localAuthStatus') {
        return { kind: input?.kind, loggedIn, canLogin: true, canLogout: true };
      }
      if (name === 'cli.localAuthLoginStart') {
        return { id: 'local:antigravity:1', kind: 'antigravity', state: 'starting' };
      }
      return {};
    });

    const r = render(<CliLocalAuthCard kind="antigravity" />);
    await waitFor(() =>
      expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('未登录'),
    );

    fireEvent.click(r.getByTestId('cli-local-auth-login'));
    await screen.findByTestId('cli-local-auth-login-dialog');

    await act(async () => {
      await fake.emit('cli.localAuthEvent', {
        id: 'local:antigravity:1',
        kind: 'antigravity',
        state: 'waiting',
      });
    });
    await waitFor(() => expect(screen.getByTestId('cli-local-auth-waiting')).toBeTruthy());

    loggedIn = true;
    await act(async () => {
      await fake.emit('cli.localAuthEvent', {
        id: 'local:antigravity:1',
        kind: 'antigravity',
        state: 'done',
      });
    });
    await waitFor(() => expect(screen.getByTestId('cli-local-auth-login-done')).toBeTruthy());
    await waitFor(() =>
      expect(r.getByTestId('cli-local-auth-status-badge').textContent).toBe('已登录'),
    );
  });
});
