/**
 * D3 · agents（app/coding.ts）：过程名 / kind / surfaces / dangerous 的快照、schema 的接受与拒绝、
 * 经 in-process 传输（strict 序列化）的往返。
 */

import { describe, expect, it } from 'vitest';

import { canSubscribe } from '../src';
import { appContract, codingEvents, codingProcedures } from '../src/app';
import { createTestClient } from '../src/testing';

type Def = { kind: string; surfaces?: readonly string[]; dangerous?: boolean };

describe('appContract · D3 coding', () => {
  it('过程表快照：名字、kind、surfaces、dangerous', () => {
    const table = Object.entries(codingProcedures as Record<string, Def>).map(
      ([name, d]) =>
        `${name} ${d.kind}${d.surfaces ? ` [${d.surfaces.join(',')}]` : ''}${d.dangerous ? ' dangerous' : ''}`,
    );
    expect(table).toMatchSnapshot();
    expect(Object.keys(codingEvents)).toMatchSnapshot();
  });

  /**
   * surfaces：只给一个窗口用的过程写 surfaces（router 的守卫按它拒绝别的窗口）；两个窗口都会调的不写。
   * 预览、输入框里的本机启动器、发给 agent 的消息只在对话窗口；本机官方登录管理（cli.localAuth*）在对话窗口的
   * 模型菜单与设置页的 ProvidersPage/CliLocalAuthCard 两头都要（事件 cli.localAuthEvent 也推给两个窗口），
   * 所以只允许 chat 与 settings、别的窗口仍然拒绝；写操作（开始登录 / 退出）仍按危险操作边界要 trusted。
   */
  it('预览过程仅允许 chat，本机登录仅限 chat 与 settings，旧过程保留原有 surfaces 与危险操作边界', () => {
    const ns = new Set([
      'project',
      'harness',
      'cli',
      'cliAccount',
      'cliUpdate',
      'delegate',
      'agents',
      'fleet',
      'history',
      'workspace',
    ]);
    for (const name of [...Object.keys(codingProcedures), ...Object.keys(codingEvents)]) {
      expect(ns.has(name.split('.')[0]!)).toBe(true);
      expect(name).not.toMatch(/-/);
    }
    const chatAndSettings = new Set([
      'harness.state',
      'harness.tabs',
      'harness.permissionDefaults',
      'harness.modelCatalog',
      'cli.registry',
      'delegate.settings',
      'delegate.setSettings',
    ]);
    for (const [name, d] of Object.entries(codingProcedures as Record<string, Def>)) {
      if (
        chatAndSettings.has(name) ||
        name.startsWith('cli.localAuth') ||
        name.startsWith('cliAccount.') ||
        name.startsWith('cliUpdate.') ||
        name.startsWith('agents.')
      ) {
        // 对话窗口与设置页共用的配置、账号、更新与巡检状态（绝不放行 mascot）
        expect([...d.surfaces!].sort()).toEqual(['chat', 'settings']);
      } else {
        expect(d.surfaces).toEqual(['chat']);
      }
    }
    const dangerous = Object.entries(codingProcedures as Record<string, Def>)
      .filter(([, d]) => d.dangerous)
      .map(([n]) => n)
      .sort();
    expect(dangerous).toEqual([
      'cli.launcherSet',
      'cli.launcherTest',
      'cli.localAuthLoginStart',
      'cli.localAuthLogout',
      'cliAccount.loginInput',
      'cliAccount.loginStart',
      'cliAccount.networkSet',
      'cliAccount.openUrl',
      'cliAccount.remove',
      'cliUpdate.run',
      'delegate.dispatch',
      'delegate.setSettings',
      'fleet.closeIdle',
      'fleet.pause',
      'fleet.resume',
      'fleet.setAutoPause',
      'fleet.setPolicy',
      'harness.geminiTrustFolder',
      'harness.gitCheckout',
      'harness.gitCommit',
      'harness.gitCommitUndo',
      'harness.gitDiscard',
      'harness.gitDiscardUndo',
      'harness.gitFetch',
      'harness.gitPull',
      'harness.gitPush',
      'harness.gitStage',
      'harness.gitUnstage',
      'harness.gitWorktrees',
      'harness.messageAgent',
      'harness.openTerminal',
      'harness.permissionDefaults',
      'harness.pickDir',
      'harness.previewExternal',
      'harness.previewListDirectory',
      'harness.previewOpen',
      'harness.previewRenew',
      'harness.previewSave',
      'harness.replyApprovePlan',
      'harness.replyPermission',
      'harness.sandboxReply',
      'harness.tabBackend',
      'harness.tabCreate',
      'harness.tabPermissionMode',
      'harness.tabProject',
      'harness.tabRewind',
      'harness.tabSeed',
      'harness.tabSend',
      'harness.tabSteer',
      'harness.workspaceDelete',
      'harness.workspaceGitCheckout',
      'harness.workspaceWrite',
      'history.delete',
      'history.deleteTab',
      'project.create',
      'project.remove',
      'project.update',
      'workspace.checkpointRestore',
    ]);
  });

  it('预览契约拒绝桌面角色窗口与不可信写入，保存必须带完整修订', async () => {
    for (const caller of [
      { surface: 'mascot' as const, trusted: true },
      { surface: 'chat' as const, trusted: false },
    ]) {
      const { api, close } = createTestClient(
        appContract,
        {
          'harness.previewOpen': () => ({ ok: true, content: 'private' }),
          'harness.previewSave': () => ({ ok: true }),
        },
        { caller },
      );
      try {
        await expect(
          api.harness.previewOpen({ cwd: '/work', path: 'private.md' }),
        ).rejects.toMatchObject({ code: 'FORBIDDEN' });
        await expect(
          api.harness.previewSave({
            url: '/__nomi/preview/token',
            revision: 'a'.repeat(64),
            content: 'edit',
          }),
        ).rejects.toMatchObject({ code: 'FORBIDDEN' });
      } finally {
        close();
      }
    }
    expect(
      codingProcedures['harness.previewSave'].input.safeParse({
        url: '/__nomi/preview/token',
        revision: 'stale',
        content: 'edit',
      }).success,
    ).toBe(false);
  });

  it('schema：输入严格（具名对象），输出 loose（未知字段透传）', () => {
    const p = codingProcedures;
    expect(
      p['harness.replyApprovePlan'].input.safeParse({
        tabId: 't',
        requestId: 'r',
        choice: 'manual',
      }).success,
    ).toBe(true);
    expect(
      p['harness.replyApprovePlan'].input.safeParse({ tabId: 't', requestId: 'r', choice: 'yes' })
        .success,
    ).toBe(false);
    expect(p['harness.tabSend'].input.safeParse({ id: 't', prompt: 1 }).success).toBe(false);
    expect(p['harness.tabAccount'].input.safeParse({ id: 't', accountId: null }).success).toBe(
      true,
    );
    expect(p['harness.gitStage'].input.safeParse({ cwd: '/w', paths: 'a' }).success).toBe(false);
    expect(p['history.list'].input.safeParse({ backend: 'claude' }).success).toBe(true);

    const tab = {
      id: 't',
      title: 'T',
      backend: 'claude',
      cwd: '/w',
      cliSessionId: null,
      status: 'idle',
      unread: 0,
      createdAt: 1,
      updatedAt: 2,
      modelOverride: 'x',
    };
    expect(p['harness.tabRename'].output.parse(tab)).toEqual(tab);
    expect(p['harness.tabRename'].output.safeParse({ ...tab, unread: '0' }).success).toBe(false);
    expect(codingEvents['cliAccount.changed'].safeParse(null).success).toBe(true);
    expect(codingEvents['cliAccount.changed'].safeParse({}).success).toBe(false);
    expect(
      codingEvents['harness.events'].safeParse([{ tabId: 't', type: 'text-delta', text: 'hi' }])
        .success,
    ).toBe(true);
  });

  it('往返：经 appContract 的 in-process 传输（strict 序列化），事件推给订阅者', async () => {
    const tabsState = { tabs: [], activeTabId: 'main', running: 0, queued: 0, codexNetwork: true };
    const delegateSettingsView = {
      enabled: true,
      defaults: { coding: 'claude' },
      installed: ['claude', 'codex'],
      pinned: null,
      autoComplexity: true,
      presets: [
        {
          id: 'high',
          label: '高级攻坚',
          cli: 'claude',
          source: 'official' as const,
          accountId: null,
          model: null,
          reasoningEffort: 'high',
          costTier: 'high' as const,
        },
      ],
      routes: {
        coding: { kind: 'preset' as const, presetId: 'high' },
        prd: {
          kind: 'custom' as const,
          cli: 'codex',
          source: 'thirdParty' as const,
          model: 'deep/deepseek-chat',
          reasoningEffort: 'low',
        },
      },
      localAvailable: { claude: true, codex: false },
    };
    const launchersState = {
      claude: { enabled: false, command: '', accountSource: 'nomi' as const, hasLocalLogin: true },
    };
    const { api, router, close } = createTestClient(
      appContract,
      {
        'harness.tabs': () => tabsState,
        'harness.tabSend': ({ id, prompt }) => ({ text: `${id}:${prompt}`, sessionId: null }),
        'cliAccount.remove': (_input, ctx) => ctx.fail('ACCOUNT_UNKNOWN_LIVE', 'unknown live'),
        'history.list': ({ backend, options }) => ({
          items: [{ key: `${backend}:1`, backend, sessionId: '1', title: 'x' }],
          nextOffset: options?.offset ?? null,
          hasMore: false,
        }),
        'delegate.settings': () => delegateSettingsView,
        'delegate.setSettings': ({ settings }) => ({
          enabled: true,
          defaults: {},
          ...(settings as Record<string, unknown>),
        }),
        'cli.launcherGet': () => launchersState,
        'project.remove': () => undefined,
      },
      { caller: { surface: 'chat', trusted: true } },
    );
    try {
      expect(await api.harness.tabs()).toEqual(tabsState);
      expect(await api.delegate.settings()).toEqual(delegateSettingsView);
      expect(
        await api.delegate.setSettings({
          settings: {
            enabled: true,
            defaults: {},
            routes: delegateSettingsView.routes,
          },
        }),
      ).toMatchObject({ routes: delegateSettingsView.routes });
      expect(await api.cli.launcherGet()).toEqual(launchersState);
      expect(await api.project.remove({ id: 'p_1' })).toBeUndefined();
      expect(await api.harness.tabSend({ id: 't', prompt: 'hi' })).toEqual({
        text: 't:hi',
        sessionId: null,
      });
      await expect(api.cliAccount.remove({ id: 'a' })).rejects.toMatchObject({
        code: 'ACCOUNT_UNKNOWN_LIVE',
      });
      expect(await api.history.list({ backend: 'codex', options: { offset: 20 } })).toMatchObject({
        items: [{ key: 'codex:1', title: 'x' }],
        nextOffset: 20,
      });

      const got: unknown[] = [];
      const off = api.on('harness.tabsChanged', (s) => got.push(s));
      const offNull = api.on('agents.changed', (s) => got.push(s));
      await new Promise((r) => setTimeout(r, 0));
      router.events.publish('harness.tabsChanged', tabsState);
      router.events.publish('agents.changed', null);
      await new Promise((r) => setTimeout(r, 0));
      expect(got).toEqual([tabsState, null]);
      off();
      offNull();
      // agent 的会话内容只推给对话窗口（契约 eventSurfaces）
      expect(canSubscribe(appContract, 'harness.tabsChanged', 'mascot')).toBe(false);
      expect(canSubscribe(appContract, 'cli.launcherChanged', 'chat')).toBe(true);
      expect(canSubscribe(appContract, 'cli.launcherChanged', 'mascot')).toBe(false);
      expect(canSubscribe(appContract, 'agents.changed', 'mascot')).toBe(true);
      expect(codingEvents['cli.launcherChanged'].safeParse(launchersState).success).toBe(true);
    } finally {
      close();
    }
  });
});
