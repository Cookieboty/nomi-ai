// @vitest-environment happy-dom
import { cleanup, configure, fireEvent, render, waitFor, within } from '@testing-library/react';
import React, { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { CliLocalAuthCard } from '../src/components/ProvidersPage/CliLocalAuthCard';
import { OfficialAccounts } from '../src/components/ProvidersPage/OfficialAccounts';
import { SettingsView, type SettingsSection } from '../src/components/SettingsView';
import { AiChatContextProvider } from '../src/contexts/AiChatContext';
import { resetActiveCliAccountsMemo } from '../src/hooks/useActiveCliAccounts';
import { resetToolQuotaMemo } from '../src/hooks/useToolQuota';
import { getProviderEndpoint, setProviderEndpoint } from '../src/services/chatPrefs';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

configure({ asyncUtilTimeout: 10_000 });

const NOW = Date.now();

describe('订阅额度 ↔ Agents 与账号双向打通', () => {
  let calls: Array<[string, unknown]>;

  beforeEach(() => {
    resetToolQuotaMemo();
    resetActiveCliAccountsMemo();
    setProviderEndpoint('nomi');
    calls = [];
    const quotaEntries = [
      {
        id: 'claude',
        label: 'Claude Code',
        status: 'ok',
        auth: 'subscription',
        plan: 'Max',
        origin: 'usage-cmd',
        updatedAt: NOW - 60_000,
        windows: [
          { id: 'five_hour', usedPercent: 25, windowMinutes: 300, resetAt: NOW + 3_600_000 },
        ],
      },
      {
        id: 'antigravity',
        label: 'Antigravity CLI',
        status: 'ok',
        auth: 'subscription',
        origin: 'antigravity-usage',
        updatedAt: NOW - 30_000,
        windows: [
          { id: 'gemini-5h', usedPercent: 10, windowMinutes: 300, resetAt: NOW + 3_600_000 },
          { id: 'gemini-weekly', usedPercent: 32, windowMinutes: 10080, resetAt: NOW + 86_400_000 },
          { id: '3p-5h', usedPercent: 0, windowMinutes: 300 },
          { id: '3p-weekly', usedPercent: 50, windowMinutes: 10080, resetAt: NOW + 86_400_000 },
        ],
      },
    ];
    const accounts = [
      {
        id: 'acc-claude-main',
        kind: 'claude',
        label: '工作号 Alice',
        identity: { key: 'alice', name: 'Alice', email: 'alice@example.com', plan: 'Max' },
        active: true,
        loggedIn: true,
        inUse: 0,
        createdAt: NOW,
      },
      {
        id: 'acc-claude-alt',
        kind: 'claude',
        label: '备用号 Bob',
        identity: { key: 'bob', name: 'Bob', email: 'bob@example.com', plan: 'Pro' },
        active: false,
        loggedIn: true,
        inUse: 0,
        createdAt: NOW,
      },
    ];

    installFakeApi({
      'cliAccount.list': () => accounts,
      'cliAccount.refresh': () => accounts,
      'cliAccount.networkGet': () => ({ useShellProxy: false, shellProxy: null }),
      'cli.localAuthStatus': (input) => ({
        kind: (input as { kind: string }).kind,
        loggedIn: true,
        canLogin: true,
        canLogout: true,
      }),
      'cli.updateInspect': () => [],
      'cli.env': () => ({ ok: true }),
      'cli.autoApproveGet': () => ({ enabled: false }),
      'cli.thirdPartyModelGet': () => ({ model: '' }),
      'cli.launcherGet': () => ({}),
      'harness.settingsGet': () => ({}),
      'harness.delegateGet': () => ({}),
      'updates.get': () => ({ status: 'idle', currentVersion: '1.1.1', autoCheck: true }),
      'usage.state': () => ({
        settings: {
          enabled: true,
          readToolLogs: true,
          activeQuotaRefresh: true,
          retention: '1y',
          currency: 'USD',
          cnyPerUsd: 7.2,
          customPrices: [],
          clearedAt: 0,
          dailyBudget: 0,
          monthlyBudget: 0,
          taskAlert: 0,
        },
        detected: ['claude', 'antigravity'],
        records: 1,
        lastScanAt: NOW,
        pricing: { date: '2026-10-01', builtin: [] },
      }),
      'usage.query': () => ({
        range: { id: '7d', from: NOW - 86_400_000, to: NOW, bucket: 'day' },
        summary: {
          costUsd: 1,
          input: 1000,
          output: 500,
          total: 1500,
          cacheRead: 0,
          cacheWrite: 0,
          calls: 1,
          estimatedCalls: 0,
          unpriced: [],
        },
        prev: {
          costUsd: 0,
          input: 0,
          output: 0,
          total: 0,
          cacheRead: 0,
          cacheWrite: 0,
          calls: 0,
          estimatedCalls: 0,
          unpriced: [],
        },
        series: [],
        bySource: [],
        byProvider: [],
        byModel: [],
      }),
      'usage.heatmap': () => ({ days: [], today: '2026-12-05' }),
      'usage.quota': () => quotaEntries,
      'usage.quotaHook': () => ({
        supported: true,
        enabled: false,
        hadOwnStatusLine: false,
        hasSnapshot: false,
      }),
      'usage.quotaRefresh': (input) => {
        calls.push(['usage.quotaRefresh', input]);
        const tool = (input as { tool?: string })?.tool ?? 'claude';
        return { entries: quotaEntries, tools: { [tool]: { state: 'ok' } } };
      },
    });
  });

  afterEach(() => {
    cleanup();
    resetFakeApi();
    resetToolQuotaMemo();
    resetActiveCliAccountsMemo();
  });

  it('OfficialAccounts 当前默认已登录账号下方内嵌订阅额度并支持单工具刷新', async () => {
    const r = render(<OfficialAccounts kind="claude" />);
    const inline = await r.findByTestId('account-inline-quota-claude');
    expect(inline.textContent).toContain('剩余 75%');
    fireEvent.click(within(inline).getByTestId('account-inline-quota-refresh-claude'));
    await waitFor(() => expect(calls).toContainEqual(['usage.quotaRefresh', { tool: 'claude' }]));
  });

  it('CliLocalAuthCard（Antigravity 已登录态）内嵌 4 窗口额度与「本机登录」徽标并支持刷新', async () => {
    const r = render(<CliLocalAuthCard kind="antigravity" />);
    const inline = await r.findByTestId('account-inline-quota-antigravity');
    expect(inline.textContent).toContain('本机登录');
    expect(within(inline).getAllByTestId('usage-quota-window')).toHaveLength(4);
    fireEvent.click(within(inline).getByTestId('account-inline-quota-refresh-antigravity'));
    await waitFor(() =>
      expect(calls).toContainEqual(['usage.quotaRefresh', { tool: 'antigravity' }]),
    );
  });

  it('用量与分析 → 订阅额度展示活跃账号名，点「账号设置」跳到 Agents 与账号并选中对应 Agent', async () => {
    const Harness = () => {
      const [section, setSection] = useState<SettingsSection>('usage');
      return (
        <AiChatContextProvider>
          <SettingsView section={section} onSection={setSection} onClose={() => undefined} />
        </AiChatContextProvider>
      );
    };
    const r = render(<Harness />);
    fireEvent.click(r.getByTestId('settings-usage-page-tab-quota'));
    const card = await r.findByTestId('usage-quota-claude');
    await waitFor(() =>
      expect(within(card).getByTestId('usage-quota-account-name-claude').textContent).toContain(
        '工作号 Alice',
      ),
    );
    fireEvent.click(within(card).getByTestId('usage-quota-manage-claude'));
    await waitFor(() =>
      expect(r.getByTestId('settings-ai-page').getAttribute('data-tab')).toBe('assistants'),
    );
    expect(getProviderEndpoint()).toBe('claude');
  });
});
