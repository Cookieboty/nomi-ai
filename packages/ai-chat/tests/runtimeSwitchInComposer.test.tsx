// @vitest-environment happy-dom
import { t } from '@nomi-ai/ui';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { resetConfirmDialogForTest } from '../src/components/ConfirmDialog';
import { EndpointControls, NewChatContext } from '../src/components/EndpointControls';
import { ManagedRuntimeDock } from '../src/components/ManagedRuntimeDock';
import { NomiModelSwitch } from '../src/components/NomiModelSwitch';
import { HarnessTabsProvider } from '../src/contexts/HarnessTabsContext';
import { ManagedRuntimeProvider } from '../src/contexts/ManagedRuntimeContext';
import {
  clearManagedDefaultRuntime,
  saveManagedDefaultRuntime,
  setChatMode,
} from '../src/services/chatPrefs';
import { CONVERSATIONS_CHANGED_EVENT } from '../src/services/conversationStore';
import { clearModelCatalogCache } from '../src/services/harnessClient';
import type { ChatMessage } from '../src/types/chat';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

const harness = vi.hoisted(() => {
  const convo = {
    id: 'c1',
    backend: 'nomi',
    projectId: 'p1',
  } as { id: string; backend: string; projectId?: string; reasoningEffort?: string };
  let managedFlag = false;
  const store = {
    isNomi: (id: string) => id === convo.id,
    isManaged: () => managedFlag,
    get: (id: string) => (id === convo.id ? convo : undefined),
    currentId: () => convo.id,
    defaultNomiProject: () => convo.projectId,
    updateMeta: vi.fn((id: string, patch: Record<string, unknown>) => {
      if (managedFlag) throw new Error('managed-view-write');
      if (id === convo.id) Object.assign(convo, patch);
    }),
    flush: vi.fn(async () => undefined),
    refreshManaged: vi.fn(async () => undefined),
  };
  const ipcClient = {
    currentConversationId: () => convo.id,
    conversationStore: () => store,
    ensureConversationId: () => convo.id,
  };
  const state = {
    messages: [] as ChatMessage[],
    ipcClient,
  };
  return {
    convo,
    store,
    ipcClient,
    state,
    setManaged: (v: boolean) => {
      managedFlag = v;
    },
  };
});

vi.mock('../src/contexts/AiChatContext', () => ({
  useAiChat: () => ({
    state: harness.state,
    actions: { newConversation: async () => undefined },
    dispatch: () => undefined,
  }),
}));

const bridges = {
  computer: { status: 'unsupported' as const, detail: 'No computer use' },
  mcp: { status: 'unsupported' as const, detail: 'No MCP' },
  persona: { status: 'degraded' as const, detail: 'No persona' },
  memory: { status: 'degraded' as const, detail: 'Handoff only' },
  knowledge: { status: 'unsupported' as const, detail: 'No KB' },
  skills: { status: 'degraded' as const, detail: 'No skills' },
  attachments: { status: 'unsupported' as const, detail: 'No attachments' },
};

const gatewayWithProviders = {
  status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
  providers: [
    {
      id: 'amux',
      name: 'Amux',
      enabled: true,
      urls: { chat: 'https://gateway.amux.ai/v1' },
      keys: [],
      models: [
        {
          id: 'gpt-5',
          label: 'GPT-5',
          enabled: true,
          effective: {
            ctx: 1,
            maxOutput: 1,
            source: 'catalog',
            maxOutputSource: 'catalog',
            thinking: { control: 'effort', levels: ['low', 'medium', 'high'], default: 'medium' },
          },
        },
      ],
      source: 'user',
    },
  ],
  clients: { nomi: { models: { main: 'amux/gpt-5' } } },
  allowedPrivateHosts: [],
  port: 1,
};

const gatewayWithoutProviders = {
  status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
  providers: [],
  clients: { nomi: { models: {} } },
  allowedPrivateHosts: [],
  port: 1,
};

function setupBackendApi(opts?: {
  gateway?: Record<string, unknown>;
  initialManaged?: boolean;
  initialBackend?: string;
  initialSource?: 'local' | 'official' | 'thirdParty';
  initialModel?: string;
  initialEffort?: string;
  initialAccountId?: string;
  initialPhase?: string;
  initialRecovery?: string;
  initialDetail?: string;
  choices?: Array<Record<string, unknown>>;
  cliAccounts?: Array<Record<string, unknown>>;
  catalogResolver?: (input?: {
    backend?: string;
    source?: string;
    refresh?: boolean;
  }) => Record<string, unknown> | undefined;
}) {
  let managed = opts?.initialManaged ?? false;
  type Cfg = { source?: string; model: string; accountId?: string; effort: string };
  const initialB = opts?.initialBackend ?? 'claude';
  const backendConfigs = new Map<string, Cfg>([
    [
      initialB,
      {
        source: opts?.initialSource,
        model: opts?.initialModel ?? 'cli-default',
        accountId: opts?.initialAccountId,
        effort: opts?.initialEffort ?? '',
      },
    ],
  ]);
  let runtimeState: Record<string, unknown> & {
    backend: string;
    generation: number;
    source?: string;
    model?: string;
    accountId?: string;
    permissionMode: string;
    effort: string;
    capabilities: {
      resume: boolean;
      cancel: boolean;
      approval: boolean;
      attachments: boolean;
      permissionModes: string[];
      degraded: string[];
      bridges: typeof bridges;
    };
  } = {
    id: 'c1',
    backend: initialB,
    source: opts?.initialSource,
    generation: 1,
    phase: opts?.initialPhase ?? 'idle',
    queued: 0,
    partial: '',
    detail: opts?.initialDetail ?? '',
    approvals: [],
    recovery: opts?.initialRecovery ?? 'none',
    model: opts?.initialModel ?? 'cli-default',
    accountId: opts?.initialAccountId,
    permissionMode: 'ask',
    effort: opts?.initialEffort ?? '',
    capabilities: {
      resume: true,
      cancel: true,
      approval: true,
      attachments: false,
      permissionModes: ['ask'],
      degraded: [],
      bridges,
    },
  };
  const choices = opts?.choices ?? [
    {
      id: 'api',
      available: true,
      status: 'requires-provider',
      detail: '',
      login: 'not-applicable',
      requiresProject: false,
      degraded: [],
      models: [{ id: 'chat-route', label: 'Gateway Default' }],
      permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
      bridges,
    },
    {
      id: 'claude',
      available: true,
      status: 'ready',
      detail: '',
      login: 'unverified',
      requiresProject: true,
      degraded: [],
      models: [
        { id: 'cli-default', label: 'CLI Default' },
        { id: 'claude-sonnet-4-5', label: 'Claude Sonnet 4.5' },
      ],
      permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
      bridges,
    },
    {
      id: 'gemini',
      available: true,
      status: 'ready',
      detail: '',
      login: 'unverified',
      requiresProject: true,
      degraded: [],
      models: [{ id: 'cli-default', label: 'CLI Default' }],
      permissionModes: ['deny', 'ask', 'acceptEdits', 'bypass'],
      bridges,
    },
    {
      id: 'antigravity',
      available: true,
      status: 'ready',
      detail: '',
      login: 'unverified',
      requiresProject: true,
      degraded: [],
      models: [{ id: 'cli-default', label: 'CLI Default' }],
      permissionModes: ['deny', 'ask', 'acceptEdits', 'auto'],
      bridges,
    },
    {
      id: 'codex',
      available: false,
      status: 'missing-executable',
      detail: '',
      login: 'not-advertised',
      requiresProject: true,
      degraded: [],
      permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
    },
  ];
  const defaultModeFor = (backendId: string): string => {
    const activeChoice = choices.find((c) => c.id === backendId);
    const modes = (activeChoice?.permissionModes as string[] | undefined) ?? [];
    for (const want of ['auto', 'acceptEdits', 'ask']) {
      if (modes.includes(want)) return want;
    }
    return modes[0] ?? 'ask';
  };
  const fake = installFakeApi((name, input) => {
    if (name === 'gateway.state') return opts?.gateway ?? gatewayWithProviders;
    if (name === 'providers.state') return { overrideId: null, effectiveModel: '' };
    if (name === 'cliAccount.list') {
      const kind = input?.kind as string | undefined;
      return (opts?.cliAccounts ?? []).filter((a) => !kind || !a.kind || a.kind === kind);
    }
    if (name === 'harness.modelCatalog') {
      return (
        opts?.catalogResolver?.(
          input as { backend?: string; source?: string; refresh?: boolean } | undefined,
        ) ?? {}
      );
    }
    if (name === 'harness.tabs') {
      return {
        tabs: [{ id: 'main', backend: 'nomi', cwd: '/w', title: '', permissionMode: 'auto' }],
        activeTabId: 'main',
        running: 0,
        queued: 0,
      };
    }
    if (name === 'harness.state') {
      return { backend: 'nomi', cwd: '/w', permissionMode: 'auto', bins: {} };
    }
    if (name === 'project.list') {
      return [
        { id: 'p1', name: 'nomi-ai', primary: '/w', folders: ['/w'], createdAt: 1, updatedAt: 1 },
      ];
    }
    if (name === 'conversations.state') {
      return { conversations: [], managed: managed ? ['c1'] : [] };
    }
    if (name === 'conversations.runtimeCapabilities') {
      return {
        supported: true,
        backends: ['api', 'claude', 'gemini', 'antigravity'],
        detail: '',
        choices,
      };
    }
    if (name === 'conversations.runtimeState') {
      const activeChoice = choices.find((c) => c.id === runtimeState.backend);
      return {
        ...runtimeState,
        capabilities: {
          ...runtimeState.capabilities,
          permissionModes: (activeChoice?.permissionModes as string[] | undefined) ?? ['ask'],
        },
      };
    }
    if (name === 'conversations.runtimeAdopt') {
      managed = true;
      const b = input.backend as string;
      const cfg: Cfg = {
        source: (input.source as string | undefined) ?? 'local',
        model: (input.model as string | undefined) ?? 'cli-default',
        accountId: input.accountId as string | undefined,
        effort: (input.effort as string | undefined) ?? '',
      };
      backendConfigs.set(b, cfg);
      const activeChoice = choices.find((c) => c.id === b);
      runtimeState = {
        ...runtimeState,
        backend: b,
        ...cfg,
        permissionMode: (input.permissionMode as string | undefined) ?? defaultModeFor(b),
        generation: runtimeState.generation + 1,
        capabilities: {
          ...runtimeState.capabilities,
          permissionModes: (activeChoice?.permissionModes as string[] | undefined) ?? ['ask'],
        },
      };
      return runtimeState;
    }
    if (name === 'conversations.runtimeResolve') {
      runtimeState = {
        ...runtimeState,
        phase: 'idle',
        recovery: 'none',
        detail: '',
        generation: runtimeState.generation + 1,
      };
      return runtimeState;
    }
    if (name === 'conversations.runtimeSwitch') {
      const nextBackend = (input.backend as string | undefined) ?? runtimeState.backend;
      const isCrossBackend = nextBackend !== runtimeState.backend;
      const baseCfg: Cfg = backendConfigs.get(nextBackend) ?? {
        source: 'local',
        model: 'cli-default',
        accountId: undefined,
        effort: '',
      };
      const prevSource = baseCfg.source;
      const nextSource = input.source !== undefined ? (input.source as string) : prevSource;
      const sourceChanged = input.source !== undefined && input.source !== prevSource;
      let nextModel = sourceChanged ? 'cli-default' : baseCfg.model;
      let nextAccount = sourceChanged ? undefined : baseCfg.accountId;
      let nextEffort = sourceChanged ? '' : baseCfg.effort;
      let nextLongContext: boolean | undefined = sourceChanged
        ? undefined
        : (runtimeState.longContext as boolean | undefined);
      if (input.model !== undefined) {
        if (input.model !== baseCfg.model && input.longContext === undefined) {
          nextLongContext = undefined;
        }
        nextModel = input.model as string;
      }
      if (input.accountId !== undefined) {
        nextAccount = input.accountId === 'default' ? undefined : (input.accountId as string);
      }
      if (nextSource === 'official' && !nextAccount) {
        const firstAcc = (opts?.cliAccounts ?? []).find((a) => !a.kind || a.kind === nextBackend);
        if (firstAcc?.id) nextAccount = firstAcc.id as string;
      }
      if (input.effort !== undefined) {
        nextEffort = input.effort === 'default' ? '' : (input.effort as string);
      }
      if (input.longContext !== undefined) {
        nextLongContext = input.longContext === 'default' ? undefined : input.longContext === 'on';
      }
      const nextCfg: Cfg = {
        source: nextSource,
        model: nextModel,
        accountId: nextAccount,
        effort: nextEffort,
      };
      backendConfigs.set(nextBackend, nextCfg);
      const nextPerm =
        input.permissionMode !== undefined
          ? (input.permissionMode as string)
          : isCrossBackend
            ? defaultModeFor(nextBackend)
            : runtimeState.permissionMode;
      const activeChoice = choices.find((c) => c.id === nextBackend);
      runtimeState = {
        ...runtimeState,
        backend: nextBackend,
        ...nextCfg,
        longContext: nextLongContext,
        permissionMode: nextPerm,
        generation: runtimeState.generation + 1,
        capabilities: {
          ...runtimeState.capabilities,
          permissionModes: (activeChoice?.permissionModes as string[] | undefined) ?? ['ask'],
        },
      };
      return runtimeState;
    }
    return {};
  });
  return fake;
}

function mountComposer() {
  return render(
    <HarnessTabsProvider>
      <ManagedRuntimeProvider conversationId="c1" hidden={false}>
        <ManagedRuntimeDock />
        <EndpointControls />
      </ManagedRuntimeProvider>
    </HarnessTabsProvider>,
  );
}

beforeEach(() => {
  clearManagedDefaultRuntime();
  setChatMode('dev');
  harness.setManaged(false);
  harness.convo.projectId = 'p1';
  harness.convo.reasoningEffort = undefined;
  harness.store.updateMeta.mockClear();
  harness.state.messages = [];
});

afterEach(() => {
  cleanup();
  resetConfirmDialogForTest();
  resetFakeApi();
});

describe('Composer runtime switching (scheme 1)', () => {
  it('stays completely invisible at rest and puts runtime row at the bottom inside the popover', async () => {
    const fake = setupBackendApi();
    mountComposer();

    await waitFor(() => {
      const chip = screen.getByTestId('nomi-model-chip');
      expect(chip.textContent).toContain('GPT-5');
      expect(chip.querySelector('[data-testid="endpoint-icon-nomi"]')).toBeTruthy();
      expect(chip.querySelector('[data-testid="nomi-model-chip-sep"]')).toBeTruthy();
      expect(chip.querySelector('[data-brand="openai"]')).toBeTruthy();
    });
    expect(screen.queryByTestId('managed-runtime-dock')).toBeNull();

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    const runtimeRow = await waitFor(() => screen.getByTestId('nomi-model-runtime-open'));
    expect(runtimeRow.textContent).toContain('底座');
    expect(runtimeRow.textContent).toContain('Nomi');

    // 底座行应位于推理强度视图最下方，在模型行之后；不再渲染重复的第三方供应商行；模型行展示模型品牌图标而非底座图标
    const effortView = screen.getByTestId('nomi-effort-view');
    const modelRow = screen.getByTestId('nomi-model-open');
    expect(screen.queryByTestId('nomi-model-provider-open')).toBeNull();
    const children = Array.from(effortView.children);
    expect(effortView.lastElementChild).toBe(runtimeRow);
    expect(children.indexOf(modelRow)).toBeLessThan(children.indexOf(runtimeRow));
    expect(modelRow.querySelector('[data-testid^="endpoint-icon-"]')).toBeNull();
    expect(modelRow.querySelector('[data-brand="openai"]')).toBeTruthy();

    // 点开底座页并无确认框直接切换到 Claude Code（空会话）
    fireEvent.click(runtimeRow);
    expect(screen.getByTestId('runtime-option-api').textContent).toContain('内置底座');
    const codexOpt = screen.getByTestId('runtime-option-codex');
    expect(codexOpt.getAttribute('aria-disabled')).toBe('true');
    fireEvent.click(codexOpt);
    expect(fake.inputs('conversations.runtimeAdopt')).toHaveLength(0);

    fireEvent.click(screen.getByTestId('runtime-option-claude'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeAdopt')).toContainEqual({
        id: 'c1',
        backend: 'claude',
        confirm: true,
      });
    });

    // 切到 Claude Code 本机默认（无具体模型）后：胶囊只展示底座图标且无竖线分隔；左下角权限默认自动档并展示完整 5 项
    await waitFor(() => {
      const chip = screen.getByTestId('nomi-model-chip');
      expect(chip.textContent).toContain('Claude Code');
      expect(chip.textContent).not.toContain('CLI Default');
      expect(chip.firstElementChild?.getAttribute('data-testid')).toBe('endpoint-icon-claude');
      expect(chip.querySelector('[data-testid="nomi-model-chip-sep"]')).toBeNull();
      expect(screen.getByTestId('permission-mode-chip').getAttribute('data-mode')).toBe('auto');
    });
    fireEvent.click(screen.getByTestId('permission-mode-chip'));
    for (const id of [
      'permission-mode-plan',
      'permission-mode-manual',
      'permission-mode-acceptEdits',
      'permission-mode-auto',
      'permission-mode-bypass',
    ]) {
      expect(screen.getByTestId(id)).toBeTruthy();
    }
    fireEvent.click(screen.getByTestId('permission-mode-chip'));

    // 浮层内模型行在未选具体模型时不展示底座图标，底座行仍在最下方
    const cliModelRow = await waitFor(() => screen.getByTestId('nomi-model-open'));
    const cliEffortView = screen.getByTestId('nomi-effort-view');
    const cliRuntimeRow = screen.getByTestId('nomi-model-runtime-open');
    expect(cliModelRow.querySelector('[data-testid="endpoint-icon-claude"]')).toBeNull();
    expect(cliModelRow.textContent).toContain(t('ui.providers-schedule.default-model'));
    expect(cliEffortView.lastElementChild).toBe(cliRuntimeRow);
  });

  it('switches runtimes directly without a confirmation dialog even when the conversation has existing messages', async () => {
    harness.state.messages = [{ id: 'm1', role: 'user', content: 'hello', timestamp: 1 }];
    const fake = setupBackendApi({ initialManaged: true, initialBackend: 'claude' });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Code');
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    fireEvent.click(screen.getByTestId('nomi-model-runtime-open'));
    fireEvent.click(screen.getByTestId('runtime-option-api'));

    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ id: 'c1', backend: 'api', confirm: true }),
      );
    });
    expect(screen.queryByTestId('confirm-dialog')).toBeNull();
  });

  it('supports CLI model/effort changes, effort reset to default, omits capability matrix details, and hides model row for single-model CLIs', async () => {
    const fake = setupBackendApi({ initialManaged: true, initialBackend: 'claude' });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Code');
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    // 已彻底移除能力说明与底座底部登录提示
    expect(screen.queryByTestId('nomi-model-details-open')).toBeNull();
    expect(document.body.textContent).not.toContain('能力说明');
    expect(document.body.textContent).not.toContain('发送时由官方 CLI 使用本机登录');

    // 切换模型到 Claude Sonnet 4.5（同品牌：胶囊去重仅显示 Claude Code 图标，模型行展示 Claude 品牌图标）
    fireEvent.click(screen.getByTestId('nomi-model-open'));
    fireEvent.click(screen.getByTestId('managed-model-claude-sonnet-4-5'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', model: 'claude-sonnet-4-5' }),
      );
    });
    await waitFor(() => {
      const chip = screen.getByTestId('nomi-model-chip');
      expect(chip.textContent).toContain('Claude Sonnet 4.5');
      expect(chip.querySelector('[data-testid="endpoint-icon-claude"]')).toBeTruthy();
      expect(chip.querySelector('[data-testid="nomi-model-chip-sep"]')).toBeNull();
      expect(chip.querySelector('[data-brand="claude"]')).toBeNull();
    });
    const claudeModelRow = screen.getByTestId('nomi-model-open');
    expect(claudeModelRow.querySelector('[data-brand="claude"]')).toBeTruthy();
    expect(claudeModelRow.querySelector('[data-testid="endpoint-icon-claude"]')).toBeNull();

    // 设高强度并恢复默认（传 effort: 'default'）
    const highTick = screen.getByText('高');
    fireEvent.click(highTick);
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', effort: 'high' }),
      );
    });
    const restoreBtn = await waitFor(() => screen.getByTestId('nomi-effort-default'));
    fireEvent.click(restoreBtn);
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', effort: 'default' }),
      );
    });

    // 切到仅包含 cli-default 的 Gemini CLI 后，模型行隐藏
    fireEvent.click(screen.getByTestId('nomi-model-runtime-open'));
    fireEvent.click(screen.getByTestId('runtime-option-gemini'));
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Gemini CLI');
    });
    expect(screen.queryByTestId('nomi-model-open')).toBeNull();
  });

  it('keeps chip interactive without API providers and prompts inline project selection for no-project CLIs', async () => {
    harness.convo.projectId = undefined;
    const fake = setupBackendApi({
      gateway: gatewayWithoutProviders,
      choices: [
        {
          id: 'api',
          available: true,
          status: 'requires-provider',
          detail: '',
          login: 'not-applicable',
          requiresProject: false,
          degraded: [],
        },
        {
          id: 'claude',
          available: false,
          status: 'no-project',
          detail: '',
          login: 'not-advertised',
          requiresProject: true,
          degraded: [],
        },
      ],
    });
    mountComposer();

    const chip = await waitFor(() => screen.getByTestId('nomi-model-chip') as HTMLButtonElement);
    expect(chip.disabled).toBe(false);
    fireEvent.click(chip);

    // 无 API 供应商时直接停在底座列表页
    const claudeOpt = await waitFor(() => screen.getByTestId('runtime-option-claude'));
    expect(claudeOpt.getAttribute('aria-disabled')).toBeNull();
    fireEvent.click(claudeOpt);

    // 内联出现选项目引导
    await waitFor(() => {
      expect(screen.getByTestId('runtime-project-prompt')).toBeTruthy();
    });
    expect(fake.inputs('conversations.runtimeAdopt')).toHaveLength(0);

    // 通过内联 ProjectPicker 选择项目 p1 后自动 adopt 并平滑切回主视图
    fireEvent.click(screen.getByTestId('runtime-project-picker-button'));
    const projectItem = await waitFor(() => screen.getByTestId('project-picker-item'));
    fireEvent.click(projectItem);

    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeAdopt')).toContainEqual({
        id: 'c1',
        backend: 'claude',
        confirm: true,
      });
    });
    await waitFor(() => {
      expect(screen.getByTestId('nomi-effort-view')).toBeTruthy();
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Code');
    });
  });

  it('prompts bypass confirmation in managed API mode and passes confirmUnsafe=true', async () => {
    const fake = setupBackendApi({ initialManaged: true, initialBackend: 'api' });
    mountComposer();

    const permChip = await waitFor(() => screen.getByTestId('permission-mode-chip'));
    fireEvent.click(permChip);
    fireEvent.click(await waitFor(() => screen.getByTestId('permission-mode-bypass')));

    const okBtn = await waitFor(() => screen.getByTestId('confirm-dialog-ok'));
    fireEvent.click(okBtn);

    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({
          id: 'c1',
          backend: 'api',
          permissionMode: 'bypass',
          confirmUnsafe: true,
        }),
      );
    });
  });

  it('does not render runtime row in SideChat binding mode', async () => {
    setupBackendApi();
    render(
      <ManagedRuntimeProvider conversationId="c1" hidden={false}>
        <NomiModelSwitch
          binding={{
            model: 'amux/gpt-5',
            onModel: vi.fn(),
            effort: undefined,
            onEffort: vi.fn(),
            menuKey: 'side-1',
            testPrefix: 'side',
          }}
        />
      </ManagedRuntimeProvider>,
    );

    const chip = await waitFor(() => screen.getByTestId('side-model-chip'));
    expect(chip.querySelector('[data-testid="endpoint-icon-nomi"]')).toBeNull();
    expect(chip.querySelector('[data-testid="side-model-chip-sep"]')).toBeNull();
    expect(chip.querySelector('[data-brand="openai"]')).toBeTruthy();
    fireEvent.click(chip);
    expect(screen.getByTestId('side-effort-view')).toBeTruthy();
    expect(screen.queryByTestId('side-model-runtime-open')).toBeNull();
  });

  it('supports tri-state source switching (local / official accounts / thirdParty providers & models) on Claude', async () => {
    const multiGateway = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        gatewayWithProviders.providers[0],
        {
          id: 'deep',
          name: 'DeepX',
          enabled: true,
          urls: { chat: 'https://deep.example.com/v1' },
          keys: [],
          models: [
            {
              id: 'ds-reasoner',
              label: 'DeepSeek Reasoner',
              enabled: true,
              effective: {
                ctx: 1,
                maxOutput: 1,
                source: 'catalog',
                maxOutputSource: 'catalog',
                thinking: {
                  control: 'effort',
                  levels: ['low', 'medium', 'high'],
                  default: 'medium',
                },
              },
            },
          ],
          source: 'user',
        },
      ],
      clients: {
        nomi: { models: { main: 'amux/gpt-5' } },
        claude: { models: { main: 'amux/gpt-5' } },
      },
      allowedPrivateHosts: [],
      port: 1,
    };
    const fake = setupBackendApi({
      gateway: multiGateway,
      initialManaged: true,
      initialBackend: 'claude',
      initialSource: 'local',
      cliAccounts: [
        {
          id: 'acc-1',
          kind: 'claude',
          label: 'Work',
          active: true,
          loggedIn: true,
          identity: null,
          inUse: 0,
          createdAt: 1,
        },
        {
          id: 'acc-2',
          kind: 'claude',
          label: 'Personal',
          active: false,
          loggedIn: true,
          identity: null,
          inUse: 0,
          createdAt: 2,
        },
      ],
    });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Code');
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    await waitFor(() => {
      expect(fake.inputs('cliAccount.list').length).toBeGreaterThan(0);
    });
    expect(screen.getByTestId('managed-source-local')).toBeTruthy();
    expect(screen.getByTestId('managed-source-official')).toBeTruthy();
    expect(screen.getByTestId('managed-source-thirdParty')).toBeTruthy();
    // local 下不显示官方账号行与第三方供应商行，胶囊仅显示底座图标、无竖线分隔；模型行不含底座图标；底座行在最下方
    expect(screen.queryByTestId('account-open')).toBeNull();
    expect(screen.queryByTestId('nomi-model-provider-open')).toBeNull();
    expect(
      screen.getByTestId('nomi-model-chip').firstElementChild?.getAttribute('data-testid'),
    ).toBe('endpoint-icon-claude');
    expect(
      screen.getByTestId('nomi-model-chip').querySelector('[data-testid="nomi-model-chip-sep"]'),
    ).toBeNull();
    expect(
      screen.getByTestId('nomi-model-open').querySelector('[data-testid="endpoint-icon-claude"]'),
    ).toBeNull();
    expect(screen.getByTestId('nomi-effort-view').lastElementChild).toBe(
      screen.getByTestId('nomi-model-runtime-open'),
    );

    // 1. 切换到官方账号并切换多账号
    fireEvent.click(screen.getByTestId('managed-source-official'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', source: 'official', accountId: 'acc-1' }),
      );
    });
    expect(
      screen.getByTestId('nomi-model-chip').firstElementChild?.getAttribute('data-testid'),
    ).toBe('endpoint-icon-claude');
    expect(
      screen.getByTestId('nomi-model-chip').querySelector('[data-testid="nomi-model-chip-sep"]'),
    ).toBeNull();
    expect(
      screen.getByTestId('nomi-model-open').querySelector('[data-testid="endpoint-icon-claude"]'),
    ).toBeNull();
    expect(screen.getByTestId('nomi-effort-view').lastElementChild).toBe(
      screen.getByTestId('nomi-model-runtime-open'),
    );
    const accOpen = await waitFor(() => screen.getByTestId('account-open'));
    fireEvent.click(accOpen);
    fireEvent.click(screen.getByTestId('account-acc-2'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', accountId: 'acc-2' }),
      );
    });
    expect(screen.queryByTestId('nomi-model-provider-open')).toBeNull();

    // 2. 切换到第三方来源：展示多供应商 ModelPicker 与网关思考深度；不渲染重复的第三方供应商行；胶囊展示双图标+竖线；模型行展示模型品牌图标而非底座图标
    fireEvent.click(screen.getByTestId('managed-source-thirdParty'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', source: 'thirdParty', model: 'amux/gpt-5' }),
      );
    });
    await waitFor(() => {
      const chip = screen.getByTestId('nomi-model-chip');
      expect(chip.firstElementChild?.getAttribute('data-testid')).toBe('endpoint-icon-claude');
      expect(chip.querySelector('[data-testid="nomi-model-chip-sep"]')).toBeTruthy();
      expect(chip.querySelector('[data-brand="openai"]')).toBeTruthy();
      expect(chip.textContent).toContain('GPT-5');
    });
    const tpModelRow = screen.getByTestId('nomi-model-open');
    expect(tpModelRow.querySelector('[data-testid="endpoint-icon-claude"]')).toBeNull();
    const tpModelIcon = tpModelRow.querySelector('[data-brand="openai"]');
    expect(tpModelIcon).toBeTruthy();
    expect(tpModelIcon?.nextElementSibling?.textContent).toBe('GPT-5');
    expect(screen.queryByTestId('account-open')).toBeNull();
    expect(screen.queryByTestId('nomi-model-provider-open')).toBeNull();
    expect(screen.getByTestId('nomi-effort-view').lastElementChild).toBe(
      screen.getByTestId('nomi-model-runtime-open'),
    );
    fireEvent.click(tpModelRow);
    fireEvent.click(await waitFor(() => screen.getByTestId('model-picker-tab-deep')));
    fireEvent.click(await waitFor(() => screen.getByTestId('model-deep/ds-reasoner')));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', model: 'deep/ds-reasoner' }),
      );
    });
    fireEvent.click(screen.getByText('高'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', effort: 'high' }),
      );
    });

    // 3. 切回 local 后隐藏模型行与账号行
    fireEvent.click(screen.getByTestId('managed-source-local'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'claude', source: 'local' }),
      );
    });
    await waitFor(() => {
      expect(screen.queryByTestId('nomi-model-provider-open')).toBeNull();
      expect(screen.queryByTestId('account-open')).toBeNull();
    });
  });

  it('supports dual-source (local & thirdParty only) on Gemini and single-source without tabs on Antigravity', async () => {
    const fake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'gemini',
      initialSource: 'local',
    });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Gemini CLI');
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    // Gemini 仅有本机和第三方，无官方账号选项；local 下无思考深度时直接隐藏整块（不显示不可用提示）且无单模型行
    expect(screen.getByTestId('managed-source-local')).toBeTruthy();
    expect(screen.queryByTestId('managed-source-official')).toBeNull();
    expect(screen.getByTestId('managed-source-thirdParty')).toBeTruthy();
    expect(screen.queryByTestId('nomi-effort-unavailable')).toBeNull();
    expect(screen.queryByTestId('nomi-effort-hint')).toBeNull();
    expect(screen.queryByTestId('nomi-effort-slider')).toBeNull();
    expect(document.body.textContent).not.toContain('没有文档化的思考深度控制');
    expect(screen.queryByTestId('nomi-model-open')).toBeNull();

    // 切到第三方后出现模型行与网关思考深度滑杆，不显示重复的第三方供应商行
    fireEvent.click(screen.getByTestId('managed-source-thirdParty'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'gemini', source: 'thirdParty', model: 'amux/gpt-5' }),
      );
    });
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-open')).toBeTruthy();
      expect(screen.queryByTestId('nomi-model-provider-open')).toBeNull();
      expect(screen.getByTestId('nomi-effort-view')).toBeTruthy();
      expect(screen.queryByTestId('nomi-effort-unavailable')).toBeNull();
    });

    // 无论空白还是非空白 Gemini 会话，都可以自由切入 Antigravity
    fireEvent.click(screen.getByTestId('nomi-model-runtime-open'));
    const emptyAgyOpt = screen.getByTestId('runtime-option-antigravity');
    expect(emptyAgyOpt.getAttribute('aria-disabled')).not.toBe('true');

    cleanup();
    resetFakeApi();
    harness.state.messages = [
      { id: 'm-gem-1', role: 'user', content: 'hello', timestamp: 1 } as ChatMessage,
    ];
    setupBackendApi({
      initialManaged: true,
      initialBackend: 'gemini',
      initialSource: 'thirdParty',
      initialModel: 'amux/gpt-5',
    });
    mountComposer();
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    const agyOpt = screen.getByTestId('runtime-option-antigravity');
    expect(agyOpt.getAttribute('aria-disabled')).not.toBe('true');
    fireEvent.click(agyOpt);
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Antigravity');
    });

    // 独立新建的空白 Antigravity 单态底座会话不渲染来源分段条且可自由切换底座
    cleanup();
    resetFakeApi();
    harness.state.messages = [];
    setupBackendApi({
      initialManaged: true,
      initialBackend: 'antigravity',
      initialSource: 'local',
    });
    mountComposer();
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Antigravity');
    });
    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    expect(screen.queryByTestId('managed-source-tabs')).toBeNull();
    const unlockedRow = screen.getByTestId('nomi-model-runtime-open') as HTMLButtonElement;
    expect(unlockedRow.disabled).toBe(false);

    cleanup();
    resetFakeApi();
    harness.state.messages = [
      { id: 'm-agy-1', role: 'user', content: 'hi', timestamp: 1 } as ChatMessage,
    ];
    setupBackendApi({
      initialManaged: true,
      initialBackend: 'antigravity',
      initialSource: 'local',
    });
    mountComposer();
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Antigravity');
    });
    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    const unlockedNonEmptyRow = screen.getByTestId('nomi-model-runtime-open') as HTMLButtonElement;
    expect(unlockedNonEmptyRow.disabled).toBe(false);
    expect(unlockedNonEmptyRow.getAttribute('aria-label')).toContain('Antigravity CLI');
    harness.state.messages = [];
  });

  it('renders catalog error notice and refreshes catalog on click without crashing chip', async () => {
    const fake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'claude',
      initialSource: 'local',
      catalogResolver: (input) => ({
        backend: input?.backend ?? 'claude',
        models: [],
        defaultModel: null,
        error: 'auth expired',
      }),
    });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Code');
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-open')));
    expect(await waitFor(() => screen.getByTestId('model-error'))).toBeTruthy();

    fireEvent.click(screen.getByTestId('model-refresh'));
    await waitFor(() => {
      expect(fake.inputs('harness.modelCatalog')).toContainEqual(
        expect.objectContaining({ backend: 'claude', refresh: true }),
      );
    });
  });

  it('disables local source tab when hasLocalLogin is false and enables it when hasLocalLogin is true', async () => {
    const fake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'gemini',
      initialSource: 'thirdParty',
      initialModel: 'amux/gpt-5',
      choices: [
        {
          id: 'api',
          available: true,
          status: 'requires-provider',
          detail: '',
          login: 'not-applicable',
          requiresProject: false,
          degraded: [],
          models: [{ id: 'chat-route', label: 'Gateway Default' }],
          permissionModes: ['ask'],
        },
        {
          id: 'gemini',
          available: true,
          status: 'ready',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          hasLocalLogin: false,
          degraded: [],
          models: [{ id: 'cli-default', label: 'CLI Default' }],
          permissionModes: ['ask'],
        },
        {
          id: 'claude',
          available: true,
          status: 'ready',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          hasLocalLogin: true,
          degraded: [],
          models: [{ id: 'cli-default', label: 'CLI Default' }],
          permissionModes: ['ask'],
        },
      ],
    });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('GPT-5');
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    const localTab = await waitFor(
      () => screen.getByTestId('managed-source-local') as HTMLButtonElement,
    );
    expect(localTab.disabled).toBe(true);
    fireEvent.click(localTab);
    expect(fake.inputs('conversations.runtimeSwitch')).toHaveLength(0);

    // 切换到已检测到本机登录的 Claude：本机来源可用
    fireEvent.click(screen.getByTestId('nomi-model-runtime-open'));
    fireEvent.click(screen.getByTestId('runtime-option-claude'));
    const claudeLocalTab = await waitFor(
      () => screen.getByTestId('managed-source-local') as HTMLButtonElement,
    );
    expect(claudeLocalTab.disabled).toBe(false);
  });

  it('renders all 5 permission modes for grok and strips provider prefix from thirdParty catalog label', async () => {
    const fake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'grok',
      initialSource: 'thirdParty',
      initialModel: 'amux/deepseek-v4.1-flash',
      choices: [
        {
          id: 'grok',
          available: true,
          status: 'ready',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          hasLocalLogin: true,
          degraded: [],
          models: [{ id: 'cli-default', label: 'CLI Default' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
          bridges,
        },
      ],
      catalogResolver: (input) => ({
        backend: input?.backend ?? 'grok',
        models: [
          {
            id: 'amux/deepseek-v4.1-flash',
            label: 'Amux AI / deepseek-v4.1-flash',
          },
        ],
        defaultModel: 'amux/deepseek-v4.1-flash',
      }),
    });
    mountComposer();

    await waitFor(() => {
      const chip = screen.getByTestId('nomi-model-chip');
      const chipText = chip.textContent ?? '';
      expect(chipText).toContain('deepseek-v4.1-flash');
      expect(chipText).not.toContain('Amux AI');
      expect(chip.querySelector('[data-testid="endpoint-icon-grok"]')).toBeTruthy();
      expect(chip.querySelector('[data-testid="nomi-model-chip-sep"]')).toBeTruthy();
      expect(chip.querySelector('[data-brand="deepseek"]')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    await waitFor(() => {
      const modelRow = screen.getByTestId('nomi-model-open');
      const rowText = modelRow.textContent ?? '';
      expect(rowText).toContain('deepseek-v4.1-flash');
      expect(rowText).not.toContain('Amux AI');
      expect(modelRow.querySelector('[data-brand="deepseek"]')).toBeTruthy();
      expect(modelRow.querySelector('[data-testid="endpoint-icon-grok"]')).toBeNull();
    });

    fireEvent.click(await waitFor(() => screen.getByTestId('permission-mode-chip')));
    for (const id of [
      'permission-mode-plan',
      'permission-mode-manual',
      'permission-mode-acceptEdits',
      'permission-mode-auto',
      'permission-mode-bypass',
    ]) {
      expect(screen.getByTestId(id)).toBeTruthy();
    }

    fireEvent.click(screen.getByTestId('permission-mode-auto'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({
          id: 'c1',
          backend: 'grok',
          permissionMode: 'auto',
        }),
      );
    });

    fireEvent.click(await waitFor(() => screen.getByTestId('permission-mode-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('permission-mode-bypass')));
    fireEvent.click(await waitFor(() => screen.getByTestId('confirm-dialog-ok')));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({
          id: 'c1',
          backend: 'grok',
          permissionMode: 'bypass',
          confirmUnsafe: true,
        }),
      );
    });
  });

  it('defaults to auto permission when switching runtimes or adopting after project selection even with cached ask preference', async () => {
    harness.convo.projectId = undefined;
    saveManagedDefaultRuntime({
      backend: 'antigravity',
      source: 'local',
      model: 'gemini-4-neon',
      effort: 'high',
      permissionMode: 'ask',
    });
    saveManagedDefaultRuntime({
      backend: 'grok',
      source: 'local',
      model: 'grok-3',
      permissionMode: 'ask',
    });

    let managed = false;
    let runtimeState = {
      id: 'c1',
      backend: 'api',
      source: undefined as string | undefined,
      generation: 1,
      phase: 'idle',
      queued: 0,
      partial: '',
      detail: '',
      approvals: [] as string[],
      recovery: 'none',
      model: 'chat-route',
      effort: '',
      permissionMode: 'auto',
      capabilities: {
        resume: true,
        cancel: true,
        approval: true,
        attachments: false,
        permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
        degraded: [],
        bridges,
      },
    };
    const apiFake = installFakeApi((name, input) => {
      if (name === 'gateway.state') return gatewayWithProviders;
      if (name === 'providers.state') return { overrideId: null, effectiveModel: '' };
      if (name === 'harness.modelCatalog') return {};
      if (name === 'harness.tabs') {
        return {
          tabs: [{ id: 'main', backend: 'nomi', cwd: '/w', title: '', permissionMode: 'auto' }],
          activeTabId: 'main',
          running: 0,
          queued: 0,
        };
      }
      if (name === 'harness.state') {
        return { backend: 'nomi', cwd: '/w', permissionMode: 'auto', bins: {} };
      }
      if (name === 'project.list') {
        return [
          { id: 'p1', name: 'nomi-ai', primary: '/w', folders: ['/w'], createdAt: 1, updatedAt: 1 },
        ];
      }
      if (name === 'conversations.state') {
        return { conversations: [], managed: managed ? ['c1'] : [] };
      }
      const projBound = Boolean(harness.convo.projectId);
      const currentChoices = [
        {
          id: 'api',
          available: true,
          status: 'requires-provider',
          detail: '',
          login: 'not-applicable',
          requiresProject: false,
          degraded: [],
          models: [{ id: 'chat-route', label: 'Gateway Default' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
          bridges,
        },
        {
          id: 'antigravity',
          available: projBound,
          status: projBound ? 'ready' : 'no-project',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          degraded: [],
          models: [{ id: 'gemini-4-neon', label: 'Gemini 4 Neon' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto'],
          bridges,
        },
        {
          id: 'grok',
          available: true,
          status: 'ready',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          degraded: [],
          models: [{ id: 'grok-3', label: 'Grok 3' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
          bridges,
        },
      ];
      if (name === 'conversations.runtimeCapabilities') {
        return {
          supported: true,
          backends: ['api', 'antigravity', 'grok'],
          detail: '',
          choices: currentChoices,
        };
      }
      if (name === 'conversations.runtimeState') {
        const c = currentChoices.find((x) => x.id === runtimeState.backend);
        return {
          ...runtimeState,
          capabilities: {
            ...runtimeState.capabilities,
            permissionModes: c?.permissionModes ?? ['auto'],
          },
        };
      }
      if (name === 'conversations.runtimeAdopt') {
        managed = true;
        const b = input.backend as string;
        const c = currentChoices.find((x) => x.id === b);
        runtimeState = {
          ...runtimeState,
          backend: b,
          source: (input.source as string | undefined) ?? 'local',
          model: (input.model as string | undefined) ?? 'cli-default',
          effort: (input.effort as string | undefined) ?? '',
          permissionMode: (input.permissionMode as string | undefined) ?? 'auto',
          generation: runtimeState.generation + 1,
          capabilities: {
            ...runtimeState.capabilities,
            permissionModes: c?.permissionModes ?? ['auto'],
          },
        };
        return runtimeState;
      }
      if (name === 'conversations.runtimeSwitch') {
        const b = input.backend as string;
        const c = currentChoices.find((x) => x.id === b);
        runtimeState = {
          ...runtimeState,
          backend: b,
          source: (input.source as string | undefined) ?? runtimeState.source,
          model: (input.model as string | undefined) ?? 'cli-default',
          effort: (input.effort as string | undefined) ?? '',
          permissionMode: (input.permissionMode as string | undefined) ?? 'auto',
          generation: runtimeState.generation + 1,
          capabilities: {
            ...runtimeState.capabilities,
            permissionModes: c?.permissionModes ?? ['auto'],
          },
        };
        return runtimeState;
      }
      return {};
    });

    mountComposer();

    // 1. 无项目时点选 antigravity，内联绑定项目后 adopt：应保留 model/effort/source，但不带缓存的 ask 权限
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    fireEvent.click(await waitFor(() => screen.getByTestId('runtime-option-antigravity')));
    await waitFor(() => expect(screen.getByTestId('runtime-project-prompt')).toBeTruthy());

    fireEvent.click(screen.getByTestId('runtime-project-picker-button'));
    fireEvent.click(await waitFor(() => screen.getByTestId('project-picker-item')));

    await waitFor(() => {
      const adopts = apiFake.inputs('conversations.runtimeAdopt');
      expect(adopts).toHaveLength(1);
      expect(adopts[0]).toEqual({
        id: 'c1',
        backend: 'antigravity',
        confirm: true,
        source: 'local',
        model: 'gemini-4-neon',
        effort: 'high',
      });
      expect(adopts[0]).not.toHaveProperty('permissionMode');
      expect(screen.getByTestId('permission-mode-chip').getAttribute('data-mode')).toBe('auto');
    });

    // 2. 空对话处于 antigravity 时，仍可自由切换出到其他底座（如 grok）；仅在已有消息后才锁定
    const emptyRuntimeRow = (await waitFor(() =>
      screen.getByTestId('nomi-model-runtime-open'),
    )) as HTMLButtonElement;
    expect(emptyRuntimeRow.disabled).toBe(false);
    fireEvent.click(emptyRuntimeRow);
    fireEvent.click(await waitFor(() => screen.getByTestId('runtime-option-grok')));

    await waitFor(() => {
      const switches = apiFake.inputs('conversations.runtimeSwitch');
      expect(switches).toHaveLength(1);
      expect(switches[0]).toMatchObject({
        id: 'c1',
        backend: 'grok',
        confirm: true,
      });
    });

    // 2b. 对话已有消息时：antigravity 仍可自由切出，非 antigravity 也可自由切入
    cleanup();
    resetFakeApi();
    harness.state.messages = [{ id: 'm-1', role: 'user', content: 'hi', timestamp: 1 }];
    const agyUnlockedFake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'antigravity',
      initialSource: 'local',
      initialModel: 'gemini-4-neon',
    });
    mountComposer();
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    const runtimeOpenRow = (await waitFor(() =>
      screen.getByTestId('nomi-model-runtime-open'),
    )) as HTMLButtonElement;
    expect(runtimeOpenRow.disabled).toBe(false);
    fireEvent.click(runtimeOpenRow);
    const claudeOpt = await waitFor(() => screen.getByTestId('runtime-option-claude'));
    fireEvent.click(claudeOpt);
    await waitFor(() => {
      expect(agyUnlockedFake.inputs('conversations.runtimeSwitch')).toHaveLength(1);
    });

    cleanup();
    resetFakeApi();
    const nonEmptyGrokFake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'grok',
      initialSource: 'local',
      initialModel: 'grok-3',
    });
    mountComposer();
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    const agyOption = await waitFor(() => screen.getByTestId('runtime-option-antigravity'));
    expect(agyOption.getAttribute('aria-disabled')).not.toBe('true');
    fireEvent.click(agyOption);
    await waitFor(() => {
      expect(nonEmptyGrokFake.inputs('conversations.runtimeSwitch')).toHaveLength(1);
    });
    harness.state.messages = [];

    // 3. 常规 CLI (grok) 切回 Nomi 内置底座 api 时直接默认进入 auto
    cleanup();
    resetFakeApi();
    const grokFake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'grok',
      initialSource: 'local',
      initialModel: 'grok-3',
    });
    mountComposer();
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    fireEvent.click(await waitFor(() => screen.getByTestId('runtime-option-api')));

    await waitFor(() => {
      const switches = grokFake.inputs('conversations.runtimeSwitch');
      expect(switches).toHaveLength(1);
      expect(switches[0]).toEqual({
        id: 'c1',
        backend: 'api',
        confirm: true,
        expectedGeneration: 1,
      });
      expect(screen.getByTestId('permission-mode-chip').getAttribute('data-mode')).toBe('auto');
    });
  });

  it('hides abandon banner on uncertain failure and auto-abandons before switching backend', async () => {
    const apiFake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'claude',
      initialSource: 'thirdParty',
      initialModel: 'maas/deepseek-v4.1-flash',
      initialPhase: 'uncertain',
      initialRecovery: 'new',
      initialDetail: 'native error',
    });

    mountComposer();

    await waitFor(() => expect(screen.getByTestId('nomi-model-chip')).toBeTruthy());
    expect(screen.queryByTestId('managed-runtime-dock')).toBeNull();
    expect(screen.queryByTestId('managed-recovery-banner')).toBeNull();
    expect(screen.queryByTestId('managed-runtime-abandon')).toBeNull();

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    fireEvent.click(await waitFor(() => screen.getByTestId('runtime-option-api')));

    await waitFor(() => {
      expect(apiFake.inputs('conversations.runtimeResolve')).toEqual([
        {
          id: 'c1',
          decision: 'abandon',
          confirm: true,
          expectedGeneration: 1,
        },
      ]);
      expect(apiFake.inputs('conversations.runtimeSwitch')).toEqual([
        {
          id: 'c1',
          backend: 'api',
          confirm: true,
          expectedGeneration: 2,
        },
      ]);
    });
  });

  it('defaults to auto and exposes all 5 permission options when switching between claude and codex', async () => {
    setupBackendApi({
      initialManaged: false,
      choices: [
        {
          id: 'api',
          available: true,
          status: 'requires-provider',
          detail: '',
          login: 'not-applicable',
          requiresProject: false,
          degraded: [],
          models: [{ id: 'chat-route', label: 'Gateway Default' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
          bridges,
        },
        {
          id: 'claude',
          available: true,
          status: 'ready',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          degraded: [],
          models: [{ id: 'cli-default', label: 'CLI Default' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
          bridges,
        },
        {
          id: 'codex',
          available: true,
          status: 'ready',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          degraded: [],
          models: [{ id: 'cli-default', label: 'CLI Default' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
          bridges,
        },
      ],
    });
    mountComposer();

    // 切换到 Claude Code：默认选中 auto 且菜单列出全部 5 项
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    fireEvent.click(await waitFor(() => screen.getByTestId('runtime-option-claude')));
    await waitFor(() => {
      expect(screen.getByTestId('permission-mode-chip').getAttribute('data-mode')).toBe('auto');
    });
    fireEvent.click(screen.getByTestId('permission-mode-chip'));
    for (const id of [
      'permission-mode-plan',
      'permission-mode-manual',
      'permission-mode-acceptEdits',
      'permission-mode-auto',
      'permission-mode-bypass',
    ]) {
      expect(screen.getByTestId(id)).toBeTruthy();
    }

    // 再切换到 Codex：同样默认选中 auto 且菜单列出全部 5 项
    fireEvent.click(screen.getByTestId('permission-mode-chip'));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    fireEvent.click(await waitFor(() => screen.getByTestId('runtime-option-codex')));
    await waitFor(() => {
      expect(screen.getByTestId('permission-mode-chip').getAttribute('data-mode')).toBe('auto');
    });
    fireEvent.click(screen.getByTestId('permission-mode-chip'));
    for (const id of [
      'permission-mode-plan',
      'permission-mode-manual',
      'permission-mode-acceptEdits',
      'permission-mode-auto',
      'permission-mode-bypass',
    ]) {
      expect(screen.getByTestId(id)).toBeTruthy();
    }
  });

  it('exposes longContext switch for managed CLI thirdParty model and passes runtimeSwitch longContext', async () => {
    const gwLong = structuredClone(gatewayWithProviders);
    (gwLong.providers[0]!.models[0]!.effective as Record<string, unknown>).longContext = {
      standard: 262_144,
      full: 1_048_576,
      on: false,
      price: { size: 262_144, input: 0.14, output: 0.42, tierInput: 0.28, tierOutput: 0.84 },
    };
    const fake = setupBackendApi({
      gateway: gwLong,
      initialManaged: true,
      initialBackend: 'claude',
      initialSource: 'thirdParty',
      initialModel: 'amux/gpt-5',
      catalogResolver: () => ({
        models: [
          {
            id: 'amux/gpt-5',
            label: 'GPT-5',
            reasoning: true,
            efforts: ['low', 'medium', 'high'],
          },
        ],
      }),
    });
    mountComposer();

    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    const slider = await waitFor(() => screen.getByTestId('nomi-model-long-context-slider'));
    expect(screen.getByTestId('nomi-model-long-context-value').textContent).toBe('262K');

    fireEvent.keyDown(slider, { key: 'End' });
    await waitFor(() =>
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({
          id: 'c1',
          backend: 'claude',
          longContext: 'on',
          contextLimit: 1_048_576,
        }),
      ),
    );
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip-long').textContent).toBe('长');
      expect(screen.getByTestId('nomi-model-long-context-value').textContent).toBe('1M');
    });

    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-long-context-restore')));
    await waitFor(() =>
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({
          id: 'c1',
          backend: 'claude',
          longContext: 'default',
          contextLimit: 0,
        }),
      ),
    );
    await waitFor(() => expect(screen.queryByTestId('nomi-model-chip-long')).toBeNull());
  });

  it('disables project picker for managed conversations without triggering store.updateMeta', async () => {
    harness.setManaged(true);
    setupBackendApi({
      initialManaged: true,
      initialBackend: 'api',
    });
    render(
      <HarnessTabsProvider>
        <ManagedRuntimeProvider conversationId="c1" hidden={false}>
          <ManagedRuntimeDock />
          <EndpointControls />
          <NewChatContext />
        </ManagedRuntimeProvider>
      </HarnessTabsProvider>,
    );

    const btn = await waitFor(() => screen.getByTestId('nomi-project-button'));
    await waitFor(() => expect((btn as HTMLButtonElement).disabled).toBe(true));
    fireEvent.click(btn);
    expect(harness.store.updateMeta).not.toHaveBeenCalled();
  });

  it('allows adopting antigravity option in non-empty API conversations', async () => {
    harness.state.messages = [
      { id: 'm1', role: 'user', content: 'hello', timestamp: 1 } as ChatMessage,
    ];
    const fake = setupBackendApi({
      initialManaged: false,
      initialBackend: 'api',
    });
    mountComposer();

    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    const agyOpt = await waitFor(() => screen.getByTestId('runtime-option-antigravity'));
    expect(agyOpt.getAttribute('aria-disabled')).not.toBe('true');
    fireEvent.click(agyOpt);
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeAdopt')).toHaveLength(1);
    });
  });

  it('refreshes runtime choices from missing-executable to ready when cli.launcherChanged arrives', async () => {
    const dynamicChoices: Array<Record<string, unknown>> = [
      {
        id: 'api',
        available: true,
        status: 'requires-provider',
        detail: '',
        login: 'not-applicable',
        requiresProject: false,
        degraded: [],
        models: [{ id: 'chat-route', label: 'Gateway Default' }],
        permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
      },
      {
        id: 'codex',
        available: false,
        status: 'missing-executable',
        detail: '',
        login: 'not-advertised',
        requiresProject: true,
        degraded: [],
        permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
      },
    ];
    const fake = setupBackendApi({
      initialManaged: false,
      initialBackend: 'api',
      choices: dynamicChoices,
    });
    mountComposer();

    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-chip')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    expect(
      (await waitFor(() => screen.getByTestId('runtime-option-codex'))).getAttribute(
        'aria-disabled',
      ),
    ).toBe('true');

    // 模拟冷启动登录 shell PATH 合并完成并广播 cli.launcherChanged
    dynamicChoices[1] = {
      id: 'codex',
      available: true,
      status: 'ready',
      detail: '',
      login: 'unverified',
      requiresProject: true,
      degraded: [],
      models: [{ id: 'cli-default', label: 'CLI Default' }],
      permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
    };
    await fake.emit('cli.launcherChanged', {});

    await waitFor(() =>
      expect(screen.getByTestId('runtime-option-codex').getAttribute('aria-disabled')).not.toBe(
        'true',
      ),
    );
  });

  it('does not redundantly re-fetch runtimeCapabilities on switch, runtimeChanged, or unrelated conversation changes', async () => {
    harness.setManaged(true);
    const fake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'claude',
      initialSource: 'local',
    });
    mountComposer();

    await waitFor(() =>
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Code'),
    );
    const baselineCaps = fake.inputs('conversations.runtimeCapabilities').length;
    expect(baselineCaps).toBeGreaterThan(0);

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-runtime-open')));
    fireEvent.click(await waitFor(() => screen.getByTestId('runtime-option-gemini')));

    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ id: 'c1', backend: 'gemini' }),
      );
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Gemini CLI');
    });

    await fake.emit('conversations.runtimeChanged', {
      id: 'c1',
      backend: 'gemini',
      generation: 3,
      phase: 'idle',
      queued: 0,
      partial: '',
      detail: '',
      approvals: [],
      recovery: 'none',
      source: 'local',
      model: 'cli-default',
      permissionMode: 'acceptEdits',
      effort: '',
      capabilities: {
        resume: true,
        cancel: true,
        approval: true,
        attachments: false,
        permissionModes: ['deny', 'ask', 'acceptEdits', 'bypass'],
        degraded: [],
      },
    });
    window.dispatchEvent(new CustomEvent(CONVERSATIONS_CHANGED_EVENT));
    await Promise.resolve();

    expect(fake.inputs('conversations.runtimeCapabilities')).toHaveLength(baselineCaps);
  });

  it('reconciles stale grok local source to signed-in official account and fetches official catalog', async () => {
    const fake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'grok',
      initialSource: 'local',
      initialModel: 'cli-default',
      choices: [
        {
          id: 'grok',
          available: true,
          status: 'ready',
          detail: '',
          login: 'unverified',
          requiresProject: true,
          hasLocalLogin: false,
          degraded: [],
          models: [{ id: 'cli-default', label: 'CLI Default' }],
          permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
          bridges,
        },
      ],
      cliAccounts: [
        {
          id: 'grok-acc-1',
          kind: 'grok',
          label: 'cookieboty',
          active: true,
          loggedIn: true,
        },
      ],
      catalogResolver: (input) => {
        if (input?.source === 'local') {
          return {
            backend: 'grok',
            models: [],
            defaultModel: null,
            error: 'grok CLI is not authenticated',
          };
        }
        return {
          backend: 'grok',
          models: [
            {
              id: 'grok-4.7',
              label: 'Grok 4.7',
              reasoning: true,
              efforts: ['low', 'medium', 'high'],
            },
            { id: 'grok-4.6', label: 'Grok 4.6', reasoning: false, efforts: [] },
          ],
          defaultModel: {
            id: 'grok-4.7',
            label: 'Grok 4.7',
            reasoning: true,
            efforts: ['low', 'medium', 'high'],
          },
        };
      },
    });
    mountComposer();

    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({
          id: 'c1',
          backend: 'grok',
          source: 'official',
          accountId: 'grok-acc-1',
        }),
      );
    });

    await waitFor(() => {
      const chip = screen.getByTestId('nomi-model-chip');
      expect(chip.textContent).toContain('Grok');
      expect(fake.inputs('harness.modelCatalog')).toContainEqual(
        expect.objectContaining({ backend: 'grok' }),
      );
    });
    expect(
      fake
        .inputs('harness.modelCatalog')
        .some((call) => call?.backend === 'grok' && call?.source === undefined),
    ).toBe(true);
  });

  it('preserves or clamps reasoning effort when switching models in the same managed CLI conversation', async () => {
    const fake = setupBackendApi({
      initialManaged: true,
      initialBackend: 'codex',
      initialSource: 'local',
      initialModel: 'gpt-5.6-pro',
      catalogResolver: () => ({
        backend: 'codex',
        models: [
          {
            id: 'gpt-5.6-pro',
            label: 'GPT-5.6 Pro',
            reasoning: true,
            efforts: ['low', 'medium', 'high', 'xhigh'],
          },
          {
            id: 'gpt-5.5',
            label: 'GPT-5.5',
            reasoning: true,
            efforts: ['low', 'medium', 'high'],
          },
        ],
        defaultModel: {
          id: 'gpt-5.6-pro',
          label: 'GPT-5.6 Pro',
          reasoning: true,
          efforts: ['low', 'medium', 'high', 'xhigh'],
        },
      }),
    });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('GPT-5.6 Pro');
    });

    // 先在 4 档模型上选择「极高」（xhigh）
    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    fireEvent.click(screen.getByText('极高'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'codex', effort: 'xhigh' }),
      );
    });
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('极高');
    });

    // 从 4 档 xhigh 切换到 3 档（low/medium/high）模型：就近钳制到 high
    fireEvent.click(screen.getByTestId('nomi-model-open'));
    fireEvent.click(screen.getByTestId('model-gpt-5.5'));

    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'codex', model: 'gpt-5.5', effort: 'high' }),
      );
    });
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('GPT-5.5 · 高');
    });

    // 调整为 medium 再切回 4 档模型：保持 medium 不变
    fireEvent.click(screen.getByText('中'));
    await waitFor(() => {
      expect(fake.inputs('conversations.runtimeSwitch')).toContainEqual(
        expect.objectContaining({ backend: 'codex', effort: 'medium' }),
      );
    });
    fireEvent.click(screen.getByTestId('nomi-model-open'));
    fireEvent.click(screen.getByTestId('model-gpt-5.6-pro'));
    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('GPT-5.6 Pro · 中');
    });
  });

  it('keeps antigravity model row visible with loading placeholder and preserves xhigh effort while modelCatalog is pending', async () => {
    let resolveCatalog!: (val: Record<string, unknown>) => void;
    const pendingCatalog = new Promise<Record<string, unknown>>((resolve) => {
      resolveCatalog = resolve;
    });
    setupBackendApi({
      initialManaged: true,
      initialBackend: 'antigravity',
      initialSource: 'local',
      initialModel: 'gemini-4-neon',
      initialEffort: 'xhigh',
      catalogResolver: () => pendingCatalog as unknown as Record<string, unknown>,
    });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('gemini-4-neon · 极高');
    });

    // catalog 尚在加载时：弹窗依然显示模型行，点击后显示加载中提示，且滑块不呈现锁态
    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    expect(screen.getByTestId('nomi-model-open')).toBeTruthy();
    expect(screen.queryByTestId('slider-auto-crystal')).toBeNull();
    expect(screen.getByTestId('effort-slider').getAttribute('aria-disabled')).toBeNull();

    fireEvent.click(screen.getByTestId('nomi-model-open'));
    expect(screen.getByTestId('model-loading')).toBeTruthy();

    // 目录加载完成后立即展示真实模型列表
    resolveCatalog({
      backend: 'antigravity',
      models: [
        {
          id: 'gemini-4-neon',
          label: 'Gemini 4 Neon',
          reasoning: true,
          efforts: ['low', 'medium', 'high', 'xhigh'],
          defaultEffort: 'medium',
        },
        {
          id: 'gemini-4-pro',
          label: 'Gemini 4 Pro',
          reasoning: true,
          efforts: ['low', 'medium', 'high'],
        },
      ],
      defaultModel: {
        id: 'gemini-4-neon',
        label: 'Gemini 4 Neon',
        reasoning: true,
        efforts: ['low', 'medium', 'high', 'xhigh'],
        defaultEffort: 'medium',
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('model-gemini-4-pro')).toBeTruthy();
      expect(screen.queryByTestId('model-loading')).toBeNull();
    });
  });

  it('retains cached models and selection with refreshError notice on transient refresh error, isolates sources and clears on auth error', async () => {
    clearModelCatalogCache();
    let mode: 'ok' | 'transient' | 'auth' | 'recovered' = 'ok';
    const localModels = [
      {
        id: 'claude-opus-4-6',
        label: 'Claude Opus 4.6',
        reasoning: true,
        efforts: ['low', 'medium', 'high'],
        defaultEffort: 'medium',
      },
      {
        id: 'claude-sonnet-4-6',
        label: 'Claude Sonnet 4.6',
        reasoning: true,
        efforts: ['low', 'medium', 'high'],
      },
    ];
    setupBackendApi({
      initialManaged: true,
      initialBackend: 'claude',
      initialSource: 'local',
      initialModel: 'claude-opus-4-6',
      initialEffort: 'high',
      cliAccounts: [{ id: 'acc1', kind: 'claude', label: 'Work', loggedIn: true, active: true }],
      catalogResolver: (input) => {
        if (input?.source !== 'local') {
          return { backend: 'claude', models: [], defaultModel: null, error: 'official fail' };
        }
        if (mode === 'ok') {
          return { backend: 'claude', models: localModels, defaultModel: localModels[0] };
        }
        if (mode === 'transient') {
          return {
            backend: 'claude',
            models: localModels,
            defaultModel: localModels[0],
            refreshError: 'upstream 503',
          };
        }
        if (mode === 'recovered') {
          return {
            backend: 'claude',
            models: [
              ...localModels,
              {
                id: 'claude-haiku-4-6',
                label: 'Claude Haiku 4.6',
                reasoning: false,
                efforts: [],
              },
            ],
            defaultModel: localModels[0],
          };
        }
        return { backend: 'claude', models: [], defaultModel: null, error: 'not authenticated' };
      },
    });
    mountComposer();

    await waitFor(() => {
      expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Opus 4.6');
    });

    fireEvent.click(screen.getByTestId('nomi-model-chip'));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-open')));
    expect(screen.getByTestId('model-claude-opus-4-6').getAttribute('aria-selected')).toBe('true');
    expect(screen.getByTestId('model-claude-sonnet-4-6')).toBeTruthy();

    // 1. 临时刷新错误：保留原有模型与选中项，显示警告
    mode = 'transient';
    fireEvent.click(screen.getByTestId('model-refresh'));
    await waitFor(() => {
      expect(screen.getByTestId('model-error').textContent).toContain('upstream 503');
    });
    expect(screen.getByTestId('model-claude-opus-4-6').getAttribute('aria-selected')).toBe('true');
    expect(screen.getByTestId('model-claude-sonnet-4-6')).toBeTruthy();
    expect(screen.getByTestId('nomi-model-chip').textContent).toContain('Claude Opus 4.6');

    // 2. 下一次成功刷新：警告消失且展示最新列表
    mode = 'recovered';
    fireEvent.click(screen.getByTestId('model-refresh'));
    await waitFor(() => {
      expect(screen.queryByTestId('model-error')).toBeNull();
    });
    expect(screen.getByTestId('model-claude-haiku-4-6')).toBeTruthy();

    // 3. 登录失效：清空列表与选中项展示，不复用缓存
    mode = 'auth';
    fireEvent.click(screen.getByTestId('model-refresh'));
    await waitFor(() => {
      expect(screen.getByTestId('model-error').textContent).toContain('not authenticated');
    });
    expect(screen.queryByTestId('model-claude-sonnet-4-6')).toBeNull();

    // 4. 切换到 official 来源时不复用 local 缓存
    fireEvent.click(screen.getByTestId('nomi-model-back'));
    fireEvent.click(await waitFor(() => screen.getByTestId('managed-source-official')));
    fireEvent.click(await waitFor(() => screen.getByTestId('nomi-model-open')));
    await waitFor(() => {
      expect(screen.getByTestId('model-error').textContent).toContain('official fail');
    });
    expect(screen.queryByTestId('model-claude-sonnet-4-6')).toBeNull();
    clearModelCatalogCache();
  });

  it('waits for pending store flush before querying runtimeCapabilities when managedDefaultRuntime is empty and drops stale refresh', async () => {
    expect(localStorage.getItem('ai-chat:managedDefaultRuntime')).toBeNull();
    let persistedProjectId: string | undefined;
    const flushResolvers: Array<() => void> = [];

    harness.convo.projectId = undefined;
    const origFlush = harness.store.flush;
    harness.store.flush = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          flushResolvers.push(() => {
            persistedProjectId = harness.convo.projectId;
            resolve();
          });
        }),
    );

    const fake = installFakeApi((name) => {
      if (name === 'harness.tabs') {
        return {
          tabs: [{ id: 'main', backend: 'nomi', cwd: '/w', title: '', permissionMode: 'auto' }],
          activeTabId: 'main',
          running: 0,
          queued: 0,
        };
      }
      if (name === 'harness.state') {
        return { backend: 'nomi', cwd: '/w', permissionMode: 'auto', bins: {} };
      }
      if (name === 'project.list') {
        return [
          { id: 'p1', name: 'nomi-ai', primary: '/w', folders: ['/w'], createdAt: 1, updatedAt: 1 },
        ];
      }
      if (name === 'gateway.state') return gatewayWithoutProviders;
      if (name === 'conversations.state') return { managed: [] };
      if (name === 'conversations.runtimeCapabilities') {
        const hasProject = Boolean(persistedProjectId);
        return {
          supported: true,
          backends: ['api', 'claude'],
          detail: '',
          choices: [
            {
              id: 'api',
              available: true,
              status: 'requires-provider',
              detail: '',
              login: 'not-applicable',
              requiresProject: false,
              degraded: [],
            },
            {
              id: 'claude',
              available: hasProject,
              status: hasProject ? 'ready' : 'no-project',
              detail: '',
              login: 'unverified',
              requiresProject: true,
              degraded: [],
              permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
              bridges,
            },
          ],
        };
      }
      return {};
    });

    try {
      mountComposer();

      // 首次挂载时 flush 尚未 resolve，不能抢跑发出 runtimeCapabilities
      await waitFor(() => expect(flushResolvers).toHaveLength(1));
      expect(fake.inputs('conversations.runtimeCapabilities')).toHaveLength(0);

      // 在第一次 flush 等待期间模拟用户选择了项目并触发 CONVERSATIONS_CHANGED_EVENT
      harness.convo.projectId = 'p1';
      window.dispatchEvent(new CustomEvent(CONVERSATIONS_CHANGED_EVENT));
      await waitFor(() => expect(flushResolvers).toHaveLength(2));
      expect(fake.inputs('conversations.runtimeCapabilities')).toHaveLength(0);

      // 放行第一次 flush：由于 seqRef 已递增，旧的 refresh 应被作废，不发出陈旧查询
      flushResolvers[0]!();
      await Promise.resolve();
      expect(fake.inputs('conversations.runtimeCapabilities')).toHaveLength(0);

      // 放行第二次 flush：最新一次 refresh 才发出 runtimeCapabilities，且此时内核已可见 projectId
      flushResolvers[1]!();

      await waitFor(() => {
        expect(fake.inputs('conversations.runtimeCapabilities')).toHaveLength(1);
      });

      fireEvent.click(screen.getByTestId('nomi-model-chip'));
      await waitFor(() => {
        expect(screen.getByTestId('runtime-option-claude').getAttribute('aria-disabled')).not.toBe(
          'true',
        );
      });
    } finally {
      harness.store.flush = origFlush;
    }
  });
});
