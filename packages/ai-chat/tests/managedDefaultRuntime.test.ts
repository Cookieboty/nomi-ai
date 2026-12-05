// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  clearManagedDefaultRuntime,
  getManagedDefaultRuntime,
  saveManagedDefaultRuntime,
  subscribeManagedDefaultRuntime,
} from '../src/services/chatPrefs';
import {
  applyManagedDefaultToConversation,
  buildManagedRuntimeInitFromPref,
  defaultManagedPermissionMode,
} from '../src/services/managedDefaultRuntime';
import { resetGatewayStateCache, watchNomiModel } from '../src/services/nomiModel';
import { createSideChat, resetSideChats, sideChatState } from '../src/services/sideChat';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

const TEST_ACP_BACKEND = 'acp-agent-a';
const TEST_ALT_BACKEND = 'acp-agent-b';

describe('managed default runtime preference and new conversation adoption', () => {
  beforeEach(() => {
    clearManagedDefaultRuntime();
  });

  afterEach(() => {
    clearManagedDefaultRuntime();
    resetGatewayStateCache();
    resetFakeApi();
  });

  it('persists backend and per-backend model/effort/source/account, preserves perBackend on api switch, and sanitizes disallowed fields', () => {
    saveManagedDefaultRuntime({
      backend: TEST_ACP_BACKEND,
      source: 'official',
      model: 'model-alpha',
      effort: 'high',
      accountId: 'acc-work',
      permissionMode: 'acceptEdits',
    });

    expect(getManagedDefaultRuntime()).toEqual({
      backend: TEST_ACP_BACKEND,
      perBackend: {
        [TEST_ACP_BACKEND]: {
          source: 'official',
          model: 'model-alpha',
          effort: 'high',
          accountId: 'acc-work',
          permissionMode: 'acceptEdits',
        },
      },
    });

    // Switching back to api updates top-level backend while retaining CLI perBackend config.
    saveManagedDefaultRuntime({ backend: 'api' });
    expect(getManagedDefaultRuntime()).toEqual({
      backend: 'api',
      perBackend: {
        [TEST_ACP_BACKEND]: {
          source: 'official',
          model: 'model-alpha',
          effort: 'high',
          accountId: 'acc-work',
          permissionMode: 'acceptEdits',
        },
      },
    });

    // Disallowed values (bypass, cli-default, default, placeholder accountId) are stripped while valid source stays.
    saveManagedDefaultRuntime({
      backend: TEST_ALT_BACKEND,
      source: 'local',
      model: 'cli-default',
      effort: 'default',
      accountId: 'config-source:/tmp',
      permissionMode: 'bypass',
    });
    expect(getManagedDefaultRuntime()?.perBackend?.[TEST_ALT_BACKEND]).toEqual({
      source: 'local',
    });

    // Invalid source is also stripped.
    saveManagedDefaultRuntime({
      backend: TEST_ALT_BACKEND,
      source: 'invalid-source',
      model: 'cli-default',
    });
    expect(getManagedDefaultRuntime()?.perBackend?.[TEST_ALT_BACKEND]).toEqual({});

    expect(
      buildManagedRuntimeInitFromPref(
        {
          source: 'local',
          model: 'chat-route',
          effort: 'medium',
          accountId: 'acc-stale',
          permissionMode: 'bypass',
        },
        { permissionModes: ['ask'] },
      ),
    ).toEqual({
      source: 'local',
      effort: 'medium',
    });

    expect(
      buildManagedRuntimeInitFromPref(
        {
          source: 'local',
          model: 'model-x',
          effort: 'high',
          permissionMode: 'ask',
        },
        { permissionModes: ['ask', 'auto'] },
        { includePermissionMode: false },
      ),
    ).toEqual({
      source: 'local',
      model: 'model-x',
      effort: 'high',
    });

    // When cached preference points to `local` while current host reports hasLocalLogin: false, omit stale `local` source.
    expect(
      buildManagedRuntimeInitFromPref(
        {
          source: 'local',
          model: 'grok-4.6',
          effort: 'high',
        },
        { permissionModes: ['ask', 'auto'], hasLocalLogin: false },
        { includePermissionMode: false },
      ),
    ).toEqual({
      model: 'grok-4.6',
      effort: 'high',
    });

    expect(defaultManagedPermissionMode(['deny', 'ask', 'acceptEdits', 'auto', 'bypass'])).toBe(
      'auto',
    );
    expect(defaultManagedPermissionMode(['deny', 'acceptEdits', 'bypass'])).toBe('acceptEdits');
    expect(defaultManagedPermissionMode(['deny', 'ask'])).toBe('ask');
    expect(defaultManagedPermissionMode(['deny'])).toBe('deny');
    expect(defaultManagedPermissionMode([])).toBeUndefined();
  });

  it('auto-adopts new empty conversation with remembered backend, model, effort and source while deferring permissionMode to default auto', async () => {
    saveManagedDefaultRuntime({
      backend: TEST_ACP_BACKEND,
      source: 'local',
      model: 'model-neon',
      effort: 'high',
      permissionMode: 'ask',
    });

    const fake = installFakeApi((name, input) => {
      if (name === 'conversations.runtimeCapabilities') {
        return {
          supported: true,
          backends: ['api', TEST_ACP_BACKEND],
          detail: '',
          choices: [
            {
              id: TEST_ACP_BACKEND,
              available: true,
              status: 'ready',
              detail: '',
              login: 'unverified',
              requiresProject: true,
              degraded: [],
              permissionModes: ['deny', 'ask', 'acceptEdits', 'auto', 'bypass'],
            },
          ],
        };
      }
      if (name === 'conversations.runtimeAdopt') {
        return { id: input.id, backend: input.backend, phase: 'idle', generation: 1 };
      }
      return {};
    });

    const flush = vi.fn(async () => undefined);
    const refreshManaged = vi.fn(async () => undefined);
    const ok = await applyManagedDefaultToConversation('c_new', {
      flush,
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged,
    });

    expect(ok).toBe(true);
    expect(flush).toHaveBeenCalledTimes(1);
    expect(refreshManaged).toHaveBeenCalledWith('c_new');
    expect(fake.inputs('conversations.runtimeAdopt')).toEqual([
      {
        id: 'c_new',
        backend: TEST_ACP_BACKEND,
        confirm: true,
        source: 'local',
        model: 'model-neon',
        effort: 'high',
      },
    ]);
  });

  it('silently falls back without clearing saved preference when backend needs project or is unavailable', async () => {
    saveManagedDefaultRuntime({
      backend: TEST_ACP_BACKEND,
      source: 'local',
      model: 'model-neon',
      effort: 'medium',
    });

    const fake = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return {
          supported: true,
          backends: ['api', TEST_ACP_BACKEND],
          detail: '',
          choices: [
            {
              id: TEST_ACP_BACKEND,
              available: false,
              status: 'no-project',
              detail: '',
              login: 'not-advertised',
              requiresProject: true,
              degraded: [],
            },
          ],
        };
      }
      return {};
    });

    const ok = await applyManagedDefaultToConversation('c_no_proj', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
    });

    expect(ok).toBe(false);
    expect(fake.inputs('conversations.runtimeAdopt')).toHaveLength(0);
    expect(getManagedDefaultRuntime()).toEqual({
      backend: TEST_ACP_BACKEND,
      perBackend: {
        [TEST_ACP_BACKEND]: {
          source: 'local',
          model: 'model-neon',
          effort: 'medium',
        },
      },
    });
  });

  it('retries runtimeAdopt with bare backend when remembered model/account configuration is rejected', async () => {
    saveManagedDefaultRuntime({
      backend: TEST_ACP_BACKEND,
      source: 'official',
      model: 'deleted-provider/old-model',
      accountId: 'removed-acc',
    });

    let adoptCalls = 0;
    const fake = installFakeApi((name, input) => {
      if (name === 'conversations.runtimeCapabilities') {
        return {
          supported: true,
          backends: ['api', TEST_ACP_BACKEND],
          detail: '',
          choices: [
            {
              id: TEST_ACP_BACKEND,
              available: true,
              status: 'ready',
              detail: '',
              login: 'unverified',
              requiresProject: true,
              degraded: [],
            },
          ],
        };
      }
      if (name === 'conversations.runtimeAdopt') {
        adoptCalls++;
        if (input.model) {
          throw new Error('stale model');
        }
        return { id: input.id, backend: input.backend, phase: 'idle', generation: 1 };
      }
      return {};
    });

    const ok = await applyManagedDefaultToConversation('c_stale', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
    });

    expect(ok).toBe(true);
    expect(adoptCalls).toBe(2);
    expect(fake.inputs('conversations.runtimeAdopt')[1]).toEqual({
      id: 'c_stale',
      backend: TEST_ACP_BACKEND,
      confirm: true,
    });
  });

  it('reconciles reused empty managed conversations when preference is api or has different model/effort', async () => {
    saveManagedDefaultRuntime({ backend: 'api' });

    const fake = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api', TEST_ACP_BACKEND], detail: '', choices: [] };
      }
      if (name === 'conversations.runtimeState') {
        return {
          id: 'c_reused',
          backend: TEST_ACP_BACKEND,
          phase: 'idle',
          generation: 4,
        };
      }
      return {};
    });

    const refreshManaged = vi.fn(async () => undefined);
    const switchedToApi = await applyManagedDefaultToConversation('c_reused', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => true,
      refreshManaged,
    });

    expect(switchedToApi).toBe(true);
    expect(fake.inputs('conversations.runtimeSwitch')).toEqual([
      {
        id: 'c_reused',
        backend: 'api',
        confirm: true,
        expectedGeneration: 4,
      },
    ]);
    expect(refreshManaged).toHaveBeenCalledWith('c_reused');

    resetFakeApi();
    saveManagedDefaultRuntime({
      backend: TEST_ACP_BACKEND,
      source: 'local',
      model: 'model-v2',
      effort: 'high',
    });

    const fake2 = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return {
          supported: true,
          backends: ['api', TEST_ACP_BACKEND],
          detail: '',
          choices: [
            {
              id: TEST_ACP_BACKEND,
              available: true,
              status: 'ready',
              detail: '',
              login: 'unverified',
              requiresProject: true,
              degraded: [],
            },
          ],
        };
      }
      if (name === 'conversations.runtimeState') {
        return {
          id: 'c_reused',
          backend: TEST_ACP_BACKEND,
          source: 'local',
          model: 'model-v1',
          effort: 'low',
          phase: 'idle',
          generation: 5,
        };
      }
      return {};
    });

    const syncedModel = await applyManagedDefaultToConversation('c_reused', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => true,
      refreshManaged,
    });

    expect(syncedModel).toBe(true);
    expect(fake2.inputs('conversations.runtimeSwitch')).toEqual([
      {
        id: 'c_reused',
        backend: TEST_ACP_BACKEND,
        confirm: true,
        expectedGeneration: 5,
        source: 'local',
        model: 'model-v2',
        effort: 'high',
      },
    ]);
  });

  it('notifies subscribers when the default runtime is saved or cleared', () => {
    const seen: (string | null)[] = [];
    const off = subscribeManagedDefaultRuntime(() => {
      seen.push(getManagedDefaultRuntime()?.backend ?? null);
    });
    saveManagedDefaultRuntime({ backend: TEST_ACP_BACKEND });
    saveManagedDefaultRuntime({ backend: 'claude' });
    clearManagedDefaultRuntime();
    off();
    saveManagedDefaultRuntime({ backend: 'codex' });
    expect(seen).toEqual([TEST_ACP_BACKEND, 'claude', null]);
  });

  it('skips adoption when conversation already has messages', async () => {
    saveManagedDefaultRuntime({ backend: TEST_ACP_BACKEND, model: 'model-neon' });
    const fake = installFakeApi(() => ({}));
    const ok = await applyManagedDefaultToConversation('c_non_empty', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => true,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
    });
    expect(ok).toBe(false);
    expect(fake.inputs('conversations.runtimeCapabilities')).toHaveLength(0);
  });

  it('allows switching an existing managed conversation into and out of antigravity', async () => {
    const setupFake = (activeBackend: string) =>
      installFakeApi((name) => {
        if (name === 'conversations.runtimeCapabilities') {
          return {
            supported: true,
            backends: ['api', 'claude', 'antigravity'],
            detail: '',
            choices: [
              {
                id: 'claude',
                available: true,
                status: 'ready',
                detail: '',
                login: 'unverified',
                requiresProject: true,
                degraded: [],
              },
              {
                id: 'antigravity',
                available: true,
                status: 'ready',
                detail: '',
                login: 'unverified',
                requiresProject: true,
                degraded: [],
              },
            ],
          };
        }
        if (name === 'conversations.runtimeState') {
          return {
            id: 'c_lock',
            backend: activeBackend,
            source: 'local',
            model: 'm1',
            phase: 'idle',
            generation: 2,
          };
        }
        return {};
      });

    saveManagedDefaultRuntime({ backend: 'antigravity', model: 'auto' });
    const fake1 = setupFake('claude');
    const switchedIn = await applyManagedDefaultToConversation('c_lock', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => true,
      refreshManaged: vi.fn(async () => undefined),
    });
    expect(switchedIn).toBe(true);
    expect(fake1.inputs('conversations.runtimeSwitch')).toHaveLength(1);

    saveManagedDefaultRuntime({ backend: 'claude', model: 'sonnet' });
    const fake2 = setupFake('antigravity');
    const switchedOut = await applyManagedDefaultToConversation('c_lock', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => true,
      refreshManaged: vi.fn(async () => undefined),
    });
    expect(switchedOut).toBe(true);
    expect(fake2.inputs('conversations.runtimeSwitch')).toHaveLength(1);
  });

  it('persists api effort (not model) across backend switches and applies it to new empty conversations without overwriting global main', async () => {
    saveManagedDefaultRuntime({ backend: 'api', model: 'amux/gpt-5', effort: 'high' });
    saveManagedDefaultRuntime({
      backend: 'claude',
      source: 'local',
      model: 'opus',
      effort: 'xhigh',
    });
    saveManagedDefaultRuntime({ backend: 'api' });

    expect(getManagedDefaultRuntime()).toEqual({
      backend: 'api',
      perBackend: {
        api: { effort: 'high' },
        claude: { source: 'local', model: 'opus', effort: 'xhigh' },
      },
    });

    const fake = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api', 'claude'], detail: '', choices: [] };
      }
      if (name === 'gateway.state') {
        return {
          status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
          providers: [
            {
              id: 'amux',
              name: 'Amux',
              enabled: true,
              models: [
                {
                  id: 'gpt-5',
                  enabled: true,
                  effective: {
                    ctx: 1,
                    maxOutput: 1,
                    thinking: {
                      control: 'effort',
                      levels: ['low', 'medium', 'high'],
                      default: 'medium',
                    },
                  },
                },
              ],
            },
          ],
          clients: { nomi: { models: { main: 'amux/gpt-5' } } },
        };
      }
      return {};
    });

    const updateMeta = vi.fn();
    const ok = await applyManagedDefaultToConversation('c_api_new', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
      get: () => undefined,
      updateMeta,
    });

    expect(ok).toBe(true);
    expect(updateMeta).toHaveBeenCalledWith('c_api_new', { reasoningEffort: 'high' });
    expect(fake.inputs('gateway.setAssignment')).toHaveLength(0);
    expect(fake.inputs('conversations.runtimeSwitch')).toHaveLength(0);

    resetSideChats();
    const scId = createSideChat('main');
    expect(sideChatState(scId)?.effort).toBe('high');
    resetSideChats();
  });

  it('keeps updated global main model B on new conversation without reverting to old chat preference A and clamps effort for B', async () => {
    saveManagedDefaultRuntime({ backend: 'api', effort: 'xhigh' });

    const makeGateway = (mainRef: string, bThinking: boolean) => ({
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        {
          id: 'provA',
          name: 'Provider A',
          enabled: true,
          models: [
            {
              id: 'model-a',
              enabled: true,
              effective: {
                ctx: 1,
                maxOutput: 1,
                thinking: {
                  control: 'effort',
                  levels: ['low', 'medium', 'high', 'xhigh'],
                  default: 'high',
                },
              },
            },
          ],
        },
        {
          id: 'provB',
          name: 'Provider B',
          enabled: true,
          models: [
            {
              id: 'model-b',
              enabled: true,
              effective: bThinking
                ? {
                    ctx: 1,
                    maxOutput: 1,
                    thinking: {
                      control: 'effort',
                      levels: ['low', 'medium', 'high'],
                      default: 'medium',
                    },
                  }
                : { ctx: 1, maxOutput: 1 },
            },
          ],
        },
      ],
      clients: { nomi: { models: { main: mainRef } } },
    });

    const fake = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api'], detail: '', choices: [] };
      }
      if (name === 'gateway.state') {
        return makeGateway('provB/model-b', true);
      }
      return {};
    });

    const updateMeta = vi.fn();
    const ok = await applyManagedDefaultToConversation('c_new_b', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
      get: () => undefined,
      updateMeta,
    });

    expect(ok).toBe(true);
    expect(fake.inputs('gateway.setAssignment')).toHaveLength(0);
    expect(updateMeta).toHaveBeenCalledWith('c_new_b', { reasoningEffort: 'high' });

    // If current main model B does not support thinking, skip writing reasoningEffort.
    resetFakeApi();
    const fakeNoThink = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api'], detail: '', choices: [] };
      }
      if (name === 'gateway.state') {
        return makeGateway('provB/model-b', false);
      }
      return {};
    });
    const updateMeta2 = vi.fn();
    const ok2 = await applyManagedDefaultToConversation('c_new_b_nothink', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
      get: () => undefined,
      updateMeta: updateMeta2,
    });

    expect(ok2).toBe(false);
    expect(fakeNoThink.inputs('gateway.setAssignment')).toHaveLength(0);
    expect(updateMeta2).not.toHaveBeenCalled();
  });

  it('strips legacy perBackend.api.model from localStorage and skips effort when current main model is disabled', async () => {
    window.localStorage.setItem(
      'ai-chat:managedDefaultRuntime',
      JSON.stringify({
        backend: 'api',
        perBackend: { api: { model: 'provA/disabled-a', effort: 'high' } },
      }),
    );

    expect(getManagedDefaultRuntime()).toEqual({
      backend: 'api',
      perBackend: { api: { effort: 'high' } },
    });

    const fake = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api'], detail: '', choices: [] };
      }
      if (name === 'gateway.state') {
        return {
          status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
          providers: [
            {
              id: 'provA',
              name: 'Provider A',
              enabled: true,
              models: [{ id: 'disabled-a', enabled: false }],
            },
            {
              id: 'provB',
              name: 'Provider B',
              enabled: true,
              models: [
                {
                  id: 'model-b',
                  enabled: true,
                  effective: {
                    ctx: 1,
                    maxOutput: 1,
                    thinking: {
                      control: 'effort',
                      levels: ['low', 'medium'],
                      default: 'low',
                    },
                  },
                },
              ],
            },
          ],
          clients: { nomi: { models: { main: 'provB/model-b' } } },
        };
      }
      return {};
    });

    const updateMeta = vi.fn();
    const ok = await applyManagedDefaultToConversation('c_legacy_pref', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
      get: () => undefined,
      updateMeta,
    });

    expect(ok).toBe(true);
    expect(fake.inputs('gateway.setAssignment')).toHaveLength(0);
    expect(updateMeta).toHaveBeenCalledWith('c_legacy_pref', { reasoningEffort: 'medium' });

    // When the current main model itself is disabled in gateway, do not force reasoningEffort.
    resetFakeApi();
    const fakeDisabledMain = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api'], detail: '', choices: [] };
      }
      if (name === 'gateway.state') {
        return {
          status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
          providers: [
            {
              id: 'provB',
              name: 'Provider B',
              enabled: true,
              models: [
                {
                  id: 'model-b',
                  enabled: false,
                  effective: {
                    ctx: 1,
                    maxOutput: 1,
                    thinking: {
                      control: 'effort',
                      levels: ['low', 'medium', 'high'],
                      default: 'medium',
                    },
                  },
                },
              ],
            },
          ],
          clients: { nomi: { models: { main: 'provB/model-b' } } },
        };
      }
      return {};
    });

    const updateMetaDisabled = vi.fn();
    const okDisabled = await applyManagedDefaultToConversation('c_disabled_main', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
      get: () => undefined,
      updateMeta: updateMetaDisabled,
    });
    expect(okDisabled).toBe(false);
    expect(fakeDisabledMain.inputs('gateway.setAssignment')).toHaveLength(0);
    expect(updateMetaDisabled).not.toHaveBeenCalled();
  });

  it('handles unready gateway state and concurrent gateway updates without overwriting global main', async () => {
    saveManagedDefaultRuntime({ backend: 'api', effort: 'xhigh' });

    // 1) Gateway not ready yet (gateway.state rejects, snapshot is null): preserve effort without global writes.
    resetGatewayStateCache();
    const fakeUnready = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api'], detail: '', choices: [] };
      }
      if (name === 'gateway.state') {
        throw new Error('gateway starting');
      }
      return {};
    });
    const updateMetaUnready = vi.fn();
    const okUnready = await applyManagedDefaultToConversation('c_gw_unready', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => false,
      refreshManaged: vi.fn(async () => undefined),
      get: () => undefined,
      updateMeta: updateMetaUnready,
    });
    expect(okUnready).toBe(true);
    expect(fakeUnready.inputs('gateway.setAssignment')).toHaveLength(0);
    expect(updateMetaUnready).toHaveBeenCalledWith('c_gw_unready', { reasoningEffort: 'xhigh' });

    // 2) Stale local snapshot (main = model-a) while fresh gateway.state already switched to model-b during runtimeSwitch.
    resetFakeApi();
    let gwCalls = 0;
    const staleSnapGw = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        {
          id: 'provA',
          name: 'Provider A',
          enabled: true,
          models: [
            {
              id: 'model-a',
              enabled: true,
              effective: {
                ctx: 1,
                maxOutput: 1,
                thinking: {
                  control: 'effort',
                  levels: ['low', 'medium', 'high', 'xhigh'],
                  default: 'high',
                },
              },
            },
          ],
        },
        {
          id: 'provB',
          name: 'Provider B',
          enabled: true,
          models: [
            {
              id: 'model-b',
              enabled: true,
              effective: {
                ctx: 1,
                maxOutput: 1,
                thinking: {
                  control: 'effort',
                  levels: ['low', 'medium'],
                  default: 'low',
                },
              },
            },
          ],
        },
      ],
      clients: { nomi: { models: { main: 'provA/model-a' } } },
    };
    const fakeConcurrent = installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api', TEST_ACP_BACKEND], detail: '', choices: [] };
      }
      if (name === 'conversations.runtimeState') {
        return {
          id: 'c_concurrent',
          backend: TEST_ACP_BACKEND,
          phase: 'idle',
          generation: 7,
        };
      }
      if (name === 'gateway.state') {
        gwCalls++;
        if (gwCalls === 1) return staleSnapGw;
        return {
          ...staleSnapGw,
          clients: { nomi: { models: { main: 'provB/model-b' } } },
        };
      }
      return {};
    });

    // Populate in-memory snapshot with stale provA/model-a.
    watchNomiModel();
    await vi.waitFor(() => expect(gwCalls).toBe(1));

    const refreshManaged = vi.fn(async () => undefined);
    const okConcurrent = await applyManagedDefaultToConversation('c_concurrent', {
      flush: vi.fn(async () => undefined),
      hasMessages: () => false,
      isManaged: () => true,
      refreshManaged,
    });
    expect(okConcurrent).toBe(true);
    expect(fakeConcurrent.inputs('gateway.setAssignment')).toHaveLength(0);
    expect(fakeConcurrent.inputs('conversations.runtimeUpdateMeta')).toEqual([
      { id: 'c_concurrent', reasoningEffort: 'medium' },
    ]);
  });

  it('still flushes conversation store before returning false when managed default pref is empty', async () => {
    installFakeApi((name) => {
      if (name === 'conversations.runtimeCapabilities') {
        return { supported: true, backends: ['api', TEST_ACP_BACKEND], detail: '', choices: [] };
      }
      return {};
    });
    expect(getManagedDefaultRuntime()).toBeNull();
    const order: string[] = [];
    const flush = vi.fn(async () => {
      await Promise.resolve();
      order.push('flush');
    });
    const ok = await applyManagedDefaultToConversation('c_fresh', {
      flush,
      hasMessages: () => false,
    });
    expect(ok).toBe(false);
    expect(flush).toHaveBeenCalledTimes(1);
    expect(order).toEqual(['flush']);
  });
});
