/**
 * D2 · 应用外壳（`contract/src/app/shell.ts`）：
 * - 过程表快照：名字、kind、surfaces、dangerous 不漂移；事件名；
 * - schema：合法值通过、不合法值拒绝、loose 字段透传；
 * - 端到端：createTestClient（strict 序列化）跑通 query / mutation / 事件，surfaces / dangerous 由守卫判定。
 */

import { describe, expect, it } from 'vitest';

import type { ProcedureDef } from '../src';
import { appContract, shellEvents, shellProcedures } from '../src/app';
import * as S from '../src/app/shell/schemas';
import * as ST from '../src/app/shell/sideTerminal';
import { createTestClient } from '../src/testing';

const tick = () => new Promise((r) => setTimeout(r, 0));

const flags = (d: ProcedureDef) =>
  [
    d.kind,
    ...(d.surfaces ? [`surfaces=${d.surfaces.join('|')}`] : []),
    ...(d.dangerous ? ['dangerous'] : []),
  ].join(' ');

describe('shell · 过程表', () => {
  it('名字 / kind / surfaces / dangerous', () => {
    const table = Object.fromEntries(
      Object.entries(shellProcedures as unknown as Record<string, ProcedureDef>).map(([n, d]) => [
        n,
        flags(d),
      ]),
    );
    expect(table).toEqual({
      'theme.get': 'query',
      'theme.set': 'mutation',
      'theme.customList': 'query surfaces=chat',
      'theme.customSave': 'mutation surfaces=chat',
      'theme.customDelete': 'mutation surfaces=chat',
      'theme.customImport': 'mutation surfaces=chat',
      'theme.customExport': 'mutation surfaces=chat',
      'theme.customPickBackground': 'mutation surfaces=chat',
      'theme.customImportData': 'mutation surfaces=chat',
      'theme.customTemplate': 'mutation surfaces=chat',
      'locale.get': 'query',
      'locale.set': 'mutation',
      'locale.dict': 'query',
      'startup.get': 'query',
      'startup.set': 'mutation',
      'onboarding.get': 'query',
      'onboarding.complete': 'mutation',
      'onboarding.reopen': 'mutation',
      'onboarding.mascot': 'mutation',
      'onboarding.profile': 'query',
      'onboarding.setProfile': 'mutation',
      'providers.presets': 'query',
      'providers.meta': 'query',
      'providers.state': 'query',
      'providers.setActive': 'mutation',
      'gateway.state': 'query',
      'gateway.catalogModels': 'query',
      'gateway.nomiContext': 'query',
      'gateway.detect': 'mutation',
      'gateway.retry': 'mutation',
      'gateway.upsertProvider': 'mutation',
      'gateway.removeProvider': 'mutation',
      'gateway.reorderProviders': 'mutation',
      'gateway.setProviderEnabled': 'mutation',
      'gateway.setAssignment': 'mutation',
      'gateway.setOptions': 'mutation',
      'gateway.resetToken': 'mutation',
      'gateway.clearLearned': 'mutation',
      'gateway.confirmPrivateHost': 'mutation dangerous',
      'gateway.privacyPreview': 'query',
      'gateway.privacyLog': 'query',
      'gateway.privacyClearLog': 'mutation',
      'gateway.privacyAddAllow': 'mutation',
      'gateway.privacyRemoveAllow': 'mutation',
      'gateway.privacyAddSecret': 'mutation',
      'gateway.privacyRemoveSecret': 'mutation',
      'gateway.privacySetAction': 'mutation',
      'gateway.terminalState': 'query',
      'gateway.terminalSet': 'mutation',
      'providerLink.list': 'query surfaces=chat',
      'providerLink.accept': 'mutation surfaces=chat',
      'providerLink.reject': 'mutation surfaces=chat',
      'providerLink.connect': 'mutation surfaces=chat',
      'usage.state': 'query',
      'usage.setSettings': 'mutation',
      'usage.query': 'query',
      'usage.details': 'query',
      'usage.heatmap': 'query',
      'usage.csv': 'query',
      'usage.clear': 'mutation',
      'usage.scan': 'mutation',
      'usage.endpoint': 'query',
      'usage.priceSync': 'mutation',
      'usage.quota': 'query',
      'usage.quotaRefresh': 'mutation',
      'usage.quotaHook': 'query',
      'usage.quotaHookSet': 'mutation',
      'quality.query': 'query',
      'quality.series': 'query',
      'quality.requests': 'query',
      'quality.facets': 'query',
      'quality.getSettings': 'query',
      'quality.setSettings': 'mutation',
      'quality.clear': 'mutation',
      'quality.exportCsv': 'mutation',
      'updates.get': 'query',
      'updates.check': 'mutation',
      'updates.download': 'mutation',
      'updates.install': 'mutation',
      'updates.releaseNotes': 'query',
      'updates.setAutoCheck': 'mutation',
      'diagnostics.get': 'query surfaces=chat',
      'diagnostics.set': 'mutation surfaces=chat',
      'diagnostics.openFolder': 'mutation surfaces=chat',
      'diagnostics.export': 'mutation surfaces=chat',
      'diagnostics.cliRecords': 'query surfaces=chat',
      'diagnostics.gatewayTrace': 'query surfaces=chat',
      'appIcon.get': 'query surfaces=chat',
      'appIcon.set': 'mutation surfaces=chat',
      'migration.chatHistory': 'query surfaces=chat',
      'conversations.state': 'query surfaces=chat',
      'conversations.runtimeCapabilities': 'query surfaces=chat',
      'conversations.runtimeAdopt': 'mutation surfaces=chat dangerous',
      'conversations.runtimeState': 'query surfaces=chat',
      'conversations.runtimeSelect': 'mutation surfaces=chat dangerous',
      'conversations.runtimeSwitch': 'mutation surfaces=chat dangerous',
      'conversations.runtimeResolve': 'mutation surfaces=chat dangerous',
      'conversations.runtimeSend': 'mutation surfaces=chat dangerous',
      'conversations.runtimeCancel': 'mutation surfaces=chat',
      'conversations.runtimeApprove': 'mutation surfaces=chat dangerous',
      'conversations.runtimeEdit': 'mutation surfaces=chat dangerous',
      'conversations.runtimeRewind': 'mutation surfaces=chat dangerous',
      'conversations.runtimeRelease': 'mutation surfaces=chat',
      'conversations.runtimeUpdateMeta': 'mutation surfaces=chat',
      'conversations.messages': 'query surfaces=chat',
      'conversations.append': 'mutation surfaces=chat',
      'conversations.replace': 'mutation surfaces=chat',
      'conversations.put': 'mutation surfaces=chat',
      'conversations.delete': 'mutation surfaces=chat',
      'conversations.setPointers': 'mutation surfaces=chat',
      'conversations.import': 'mutation surfaces=chat',
      'conversations.markMigrated': 'mutation surfaces=chat',
      'conversations.exportFile': 'mutation surfaces=chat',
      'chatWindow.detachTab': 'mutation surfaces=chat',
      'chatWindow.detachedTabs': 'query surfaces=chat',
      'chatWindow.registerHost': 'mutation surfaces=chat',
      'chatWindow.dockTab': 'mutation surfaces=chat',
      'chatWindow.dockAck': 'mutation surfaces=chat',
      'chatWindow.handoffPut': 'mutation surfaces=chat',
      'chatWindow.handoffTake': 'mutation surfaces=chat',
      'browserWindow.show': 'mutation surfaces=chat',
      'browserWindow.setRegion': 'mutation surfaces=chat',
      'browserWindow.navigate': 'mutation surfaces=chat',
      'browserWindow.reload': 'mutation surfaces=chat',
      'browserWindow.close': 'mutation surfaces=chat',
      'browserWindow.closeAll': 'mutation surfaces=chat',
      'browserWindow.sync': 'mutation surfaces=chat',
      'sideTerminal.open': 'mutation surfaces=chat',
      'sideTerminal.write': 'mutation surfaces=chat',
      'sideTerminal.resize': 'mutation surfaces=chat',
      'sideTerminal.close': 'mutation surfaces=chat',
      'sideTerminal.closeAll': 'mutation surfaces=chat',
      'sideTerminal.sync': 'mutation surfaces=chat',
      'mobileCp.state': 'query surfaces=chat|settings',
      'mobileCp.setAllowPhone': 'mutation surfaces=chat|settings',
      'mobileCp.setAdvertisedHost': 'mutation surfaces=chat|settings',
      'mobileCp.setDiscoverable': 'mutation surfaces=chat|settings',
      'mobileCp.setRelay': 'mutation surfaces=chat|settings',
      'mobileCp.setPush': 'mutation surfaces=chat|settings',
      'mobileCp.testPush': 'mutation surfaces=chat|settings',
      'mobileCp.pairingLink': 'mutation surfaces=chat|settings',
      'mobileCp.cancelPairing': 'mutation surfaces=chat|settings',
      'mobileCp.shortCode': 'mutation surfaces=chat|settings',
      'mobileCp.cancelShortCode': 'mutation surfaces=chat|settings',
      'mobileCp.confirmPair': 'mutation surfaces=chat|settings',
      'mobileCp.rejectPair': 'mutation surfaces=chat|settings',
      'mobileCp.revokeDevice': 'mutation surfaces=chat|settings',
    });
  });

  it('事件名', () => {
    expect(Object.keys(shellEvents)).toEqual([
      'theme.changed',
      'locale.changed',
      'startup.changed',
      'onboarding.show',
      'onboarding.profileChanged',
      'providers.changed',
      'providers.openPanel',
      'gateway.changed',
      'gateway.retrying',
      'providerLink.changed',
      'usage.changed',
      'quality.changed',
      'updates.changed',
      'conversations.changed',
      'conversations.runtimeChanged',
      'chatWindow.detachedChanged',
      'chatWindow.dockRequest',
      'chatWindow.tabDocked',
      'browserWindow.loaded',
      'browserWindow.closed',
      'sideTerminal.data',
      'sideTerminal.exit',
      'mobileCp.changed',
    ]);
  });

  it('只用 D2 的命名空间，都汇总进应用契约', () => {
    const ns = new Set([
      'theme',
      'locale',
      'startup',
      'onboarding',
      'providers',
      'gateway',
      'providerLink',
      'usage',
      'quality',
      'updates',
      'diagnostics',
      'appIcon',
      'migration',
      'conversations',
      'chatWindow',
      'browserWindow',
      'sideTerminal',
      'mobileCp',
    ]);
    for (const name of [...Object.keys(shellProcedures), ...Object.keys(shellEvents)]) {
      expect(ns.has(name.split('.')[0]!)).toBe(true);
      expect(name).toMatch(/^[a-z][A-Za-z]*\.[a-z][A-Za-z]*$/);
    }
    for (const name of Object.keys(shellProcedures))
      expect(appContract.procedures).toHaveProperty([name]);
    for (const name of Object.keys(shellEvents)) expect(appContract.events).toHaveProperty([name]);
  });
});

describe('shell · schema', () => {
  it('主题 / 语言：已知值通过，未知值拒绝；旧 id 交给主进程归一', () => {
    expect(S.ThemeState.safeParse({ pref: 'system', resolved: 'obsidian' }).success).toBe(true);
    expect(S.ThemeState.safeParse({ pref: 'paper', resolved: 'alabaster' }).success).toBe(false);
    expect(S.ThemeSetInput.safeParse({ pref: 'paper' }).success).toBe(true);
    expect(S.ThemeSetInput.safeParse('charcoal').success).toBe(false);
    expect(S.LocaleState.safeParse({ pref: 'system', locale: 'en' }).success).toBe(true);
    expect(S.LocaleState.safeParse({ pref: 'fr', locale: 'fr' }).success).toBe(false);
  });

  it('启动设置：部分更新；showMascot 必须是布尔', () => {
    expect(S.StartupPatch.safeParse({ showMascot: false }).success).toBe(true);
    expect(S.StartupPatch.safeParse({ showMascot: 'no' }).success).toBe(false);
    expect(
      S.StartupState.safeParse({ defaultView: 'main', closeMain: 'quit', showMascot: true })
        .success,
    ).toBe(true);
    expect(
      S.StartupState.safeParse({ defaultView: 'desk', closeMain: 'quit', showMascot: true })
        .success,
    ).toBe(false);
  });

  it('引导转发给桌面角色的指令只开放 say / gesture / reply，且只有语义名', () => {
    expect(
      S.OnboardingMascotCmd.safeParse({ type: 'say', text: 'hi', gesture: 'wave' }).success,
    ).toBe(true);
    expect(S.OnboardingMascotCmd.safeParse({ type: 'gesture', name: 'nod' }).success).toBe(true);
    expect(S.OnboardingMascotCmd.safeParse({ type: 'reply', phase: 'waiting' }).success).toBe(true);
    expect(S.OnboardingMascotCmd.safeParse({ type: 'motion', name: 'nod' }).success).toBe(false);
    expect(S.OnboardingMascotCmd.safeParse({ type: 'gesture', name: 'think-on' }).success).toBe(
      false,
    );
    expect(S.OnboardingMascotCmd.safeParse({ type: 'open-panel', panel: 'x' }).success).toBe(false);
  });

  it('网关：状态的未知字段透传，入参类型不对拒绝', () => {
    const state = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        {
          id: 'p',
          name: 'P',
          enabled: true,
          urls: { chat: 'https://x' },
          keys: [{ id: 'k', masked: 'sk-…1', enabled: true, decryptable: true }],
          models: [{ id: 'm', enabled: true, effective: { ctx: 1, maxOutput: 1 } }],
          source: 'user',
          createdAt: 0,
          updatedAt: 0,
        },
      ],
      clients: { nomi: { models: { main: 'p/m' } } },
      allowedPrivateHosts: [],
      port: 1,
      privacy: { strict: false },
      catalog: { models: 1, version: 'v', synced: false },
    };
    const r = S.GatewayState.safeParse(state);
    expect(r.success).toBe(true);
    expect((r.data as typeof state).catalog).toEqual(state.catalog);
    expect((r.data as typeof state).providers[0]!.models[0]!.effective).toEqual({
      ctx: 1,
      maxOutput: 1,
    });
    expect(S.GatewayState.safeParse({ ...state, status: { state: 'weird' } }).success).toBe(false);
    expect(S.GatewayProviderInput.safeParse({ name: 'x', urls: {} }).success).toBe(true);
    expect(S.GatewayProviderInput.safeParse({ urls: {} }).success).toBe(false);
    expect(
      S.GatewayProviderInput.safeParse({ name: 'x', urls: {}, newKeys: [{ value: 1 }] }).success,
    ).toBe(false);
    expect(S.PrivacyAllowInput.safeParse({ value: 'secret' }).success).toBe(true);
    expect(S.PrivacyAllowInput.safeParse({ tag: 't', kind: 'k', len: 3, head: 'a' }).success).toBe(
      true,
    );
    expect(S.PrivacyAllowInput.safeParse({ tag: 't' }).success).toBe(false);
    expect(S.TerminalSetInput.safeParse({ enabled: 'yes' }).success).toBe(false);
  });

  it('手机控制面：状态没有口令；入参类型不对拒绝；配对链接只在结果里', () => {
    const state = {
      enabled: false,
      listening: true,
      address: '127.0.0.1:4711',
      lanAddresses: [],
      advertisedHost: '',
      discoverable: true,
      pairingHost: '127.0.0.1',
      pairingReachability: 'loopback',
      pairingOpen: false,
      pairingSecs: 0,
      devices: [{ id: 'd1', name: 'Pixel', createdAt: 1, lastSeenAt: 0 }],
      relay: {
        enabled: false,
        url: '',
        hasAccessSecret: false,
        workers: 0,
        online: 0,
        lastError: '',
      },
      push: { enabled: false, url: '', hasToken: false, lastSentAt: 0, lastError: '' },
    };
    expect(S.MobileCpState.safeParse(state).success).toBe(true);
    expect(
      S.MobileCpState.safeParse({
        ...state,
        fileTransfer: {
          fromPhone: '/Users/x/Documents/Nomi Mobile/From Phone',
          toPhone: '/Users/x/Documents/Nomi Mobile/To Phone',
          maxBytes: 26214400,
        },
      }).success,
    ).toBe(true);
    // 用户自己搭的通道：配对地址是一个主机名，可达路径是 tunnel
    expect(
      S.MobileCpState.safeParse({
        ...state,
        advertisedHost: 'studio.tail1abc.ts.net',
        pairingHost: 'studio.tail1abc.ts.net',
        pairingReachability: 'tunnel',
      }).success,
    ).toBe(true);
    expect(S.MobileCpState.safeParse({ ...state, pairingReachability: 'relay' }).success).toBe(
      false,
    );
    expect(S.MobileCpState.safeParse({ ...state, enabled: 'yes' }).success).toBe(false);
    // 「在局域网里被发现」：布尔，缺了就是不合法的状态（内核总是给）
    expect(S.MobileCpState.safeParse({ ...state, discoverable: false }).success).toBe(true);
    expect(S.MobileCpState.safeParse({ ...state, discoverable: 'on' }).success).toBe(false);
    const { discoverable: _discoverable, ...withoutDiscoverable } = state;
    expect(S.MobileCpState.safeParse(withoutDiscoverable).success).toBe(false);
    expect(S.MobileCpSetDiscoverableInput.safeParse({ on: true }).success).toBe(true);
    expect(S.MobileCpSetDiscoverableInput.safeParse({ on: false }).success).toBe(true);
    expect(S.MobileCpSetDiscoverableInput.safeParse({}).success).toBe(false);
    expect(S.MobileCpSetDiscoverableInput.safeParse({ on: 'on' }).success).toBe(false);
    expect(S.MobileCpSetDiscoverableInput.safeParse({ on: 1 }).success).toBe(false);
    // 可选中继：状态里必须有（内核总是给），没有口令 / 密钥；设备可以带公开的邮箱名
    const { relay: _relay, ...withoutRelay } = state;
    expect(S.MobileCpState.safeParse(withoutRelay).success).toBe(false);
    expect(
      S.MobileCpState.safeParse({
        ...state,
        devices: [{ id: 'd1', name: 'Pixel', createdAt: 1, lastSeenAt: 0, relayMailbox: 'mb' }],
        relay: {
          enabled: true,
          url: 'wss://relay.example.com',
          hasAccessSecret: true,
          workers: 1,
          online: 0,
          lastError: 'http 404',
        },
      }).success,
    ).toBe(true);
    expect(
      S.MobileCpState.safeParse({ ...state, relay: { ...state.relay, online: 'yes' } }).success,
    ).toBe(false);
    // 推送提醒：状态里必须有；setPush 打开必须是 https://主机/主题（http:// 只给本机回环）
    const { push: _push, ...withoutPush } = state;
    expect(S.MobileCpState.safeParse(withoutPush).success).toBe(false);
    expect(
      S.MobileCpState.safeParse({
        ...state,
        push: {
          enabled: true,
          url: 'https://ntfy.sh/t',
          hasToken: true,
          lastSentAt: 1,
          lastError: 'http 401',
        },
      }).success,
    ).toBe(true);
    const pushOk = (v: unknown) => S.MobileCpSetPushInput.safeParse(v).success;
    expect(pushOk({ enabled: true, url: 'https://ntfy.sh/nomi-abc_1' })).toBe(true);
    expect(pushOk({ enabled: true, url: 'https://ntfy.example.com:8443/t/' })).toBe(true);
    expect(pushOk({ enabled: true, url: 'http://127.0.0.1:2586/t' })).toBe(true);
    expect(pushOk({ enabled: false, url: '' })).toBe(true);
    expect(pushOk({ enabled: true, url: '' })).toBe(false);
    expect(pushOk({ enabled: true, url: 'http://ntfy.example.com/t' })).toBe(false);
    expect(pushOk({ enabled: true, url: 'https://ntfy.example.com' })).toBe(false);
    expect(pushOk({ enabled: true, url: 'https://ntfy.example.com/a/b' })).toBe(false);
    expect(pushOk({ enabled: true, url: 'https://ntfy.example.com/t?x=1' })).toBe(false);
    expect(pushOk({ enabled: true, url: 'https://ntfy.sh/t', token: 'tk_1' })).toBe(true);
    expect(pushOk({ enabled: true, url: 'https://ntfy.sh/t', token: 'bad token' })).toBe(false);
    expect(pushOk({ url: 'https://ntfy.sh/t' })).toBe(false);
    // setRelay：打开必须是 wss://（ws:// 只给本机回环）；关着可以留着任何地址（内核再校验）
    const relayOk = (v: unknown) => S.MobileCpSetRelayInput.safeParse(v).success;
    expect(relayOk({ enabled: true, url: 'wss://relay.example.com' })).toBe(true);
    expect(relayOk({ enabled: true, url: 'wss://relay.example.com:8443/nomi' })).toBe(true);
    expect(relayOk({ enabled: true, url: 'ws://127.0.0.1:47910' })).toBe(true);
    expect(relayOk({ enabled: true, url: 'ws://localhost:47910' })).toBe(true);
    expect(relayOk({ enabled: false, url: '' })).toBe(true);
    expect(relayOk({ enabled: true, url: '' })).toBe(false);
    expect(relayOk({ enabled: true, url: 'https://relay.example.com' })).toBe(false);
    expect(relayOk({ enabled: true, url: 'ws://relay.example.com' })).toBe(false);
    expect(relayOk({ enabled: true, url: 'ws://192.168.1.5:47910' })).toBe(false);
    expect(relayOk({ enabled: true, url: 'wss://u:p@relay.example.com' })).toBe(false);
    expect(relayOk({ enabled: true, url: 'wss://relay.example.com/?k=1' })).toBe(false);
    expect(relayOk({ enabled: true, url: 'relay.example.com' })).toBe(false);
    expect(
      relayOk({ enabled: true, url: 'wss://relay.example.com', accessSecret: 'a-b_c.d~1' }),
    ).toBe(true);
    expect(relayOk({ enabled: true, url: 'wss://relay.example.com', accessSecret: '' })).toBe(true);
    expect(
      relayOk({ enabled: true, url: 'wss://relay.example.com', accessSecret: 'has space' }),
    ).toBe(false);
    expect(relayOk({ enabled: 'on', url: 'wss://relay.example.com' })).toBe(false);
    expect(relayOk({ url: 'wss://relay.example.com' })).toBe(false);
    expect(
      S.MobileCpState.safeParse({ ...state, devices: [{ id: 'd1', name: 'Pixel' }] }).success,
    ).toBe(false);
    expect(S.MobileCpSetAllowPhoneInput.safeParse({ allow: true }).success).toBe(true);
    expect(S.MobileCpSetAllowPhoneInput.safeParse({ allow: 'on' }).success).toBe(false);
    expect(S.MobileCpSetAllowPhoneInput.safeParse({}).success).toBe(false);
    // 对外公布的地址：一个主机名或 IP，空 = 自动；类型不对拒绝
    expect(S.MobileCpSetAdvertisedHostInput.safeParse({ host: '' }).success).toBe(true);
    expect(S.MobileCpSetAdvertisedHostInput.safeParse({ host: '100.64.0.7' }).success).toBe(true);
    expect(S.MobileCpSetAdvertisedHostInput.safeParse({ host: 'nomi.example.com' }).success).toBe(
      true,
    );
    expect(S.MobileCpSetAdvertisedHostInput.safeParse({}).success).toBe(false);
    expect(S.MobileCpSetAdvertisedHostInput.safeParse({ host: 7 }).success).toBe(false);
    expect(S.MobileCpDeviceIdInput.safeParse({ id: 'd1' }).success).toBe(true);
    expect(S.MobileCpDeviceIdInput.safeParse({ id: '' }).success).toBe(false);
    expect(
      S.MobileCpPairingLink.safeParse({
        url: 'nomi-phone://pair#p',
        expiresIn: 300,
        qrDataUrl: 'data:image/png;base64,AA==',
      }).success,
    ).toBe(true);
    expect(S.MobileCpPairingLink.safeParse({ url: 'nomi-phone://pair#p' }).success).toBe(false);
  });

  it('用量 / 质量：查询参数与结果', () => {
    expect(S.UsageDetailQuery.safeParse({}).success).toBe(true);
    expect(S.UsageDetailQuery.safeParse({ dir: 'sideways' }).success).toBe(false);
    expect(S.UsageRangeId.safeParse('30d').success).toBe(true);
    expect(S.UsageRangeId.safeParse('1y').success).toBe(false);
    expect(S.QualityQuery.safeParse({ from: 0, to: 1, groupBy: 'model' }).success).toBe(true);
    expect(S.QualityQuery.safeParse({ from: '0', to: 1 }).success).toBe(false);
    expect(
      S.QualitySeries.safeParse({
        buckets: [1],
        series: [{ key: 'a', label: 'A', values: [null, 1] }],
      }).success,
    ).toBe(true);
  });

  it('更新状态：releaseName 可为 null；未知状态拒绝', () => {
    const base = { status: 'available', currentVersion: '2.0.5', autoCheck: true };
    expect(
      S.UpdateState.safeParse({ ...base, releaseName: null, releaseNotes: null }).success,
    ).toBe(true);
    expect(S.UpdateState.safeParse({ ...base, status: 'paused' }).success).toBe(false);
  });
});

describe('shell · 自定义主题', () => {
  it('ThemePref 接受 custom:<id>，拒绝别的写法', () => {
    expect(S.ThemePref.safeParse('custom:abc123').success).toBe(true);
    expect(S.ThemePref.safeParse('custom:../x').success).toBe(false);
    expect(S.ThemePref.safeParse('custom:').success).toBe(false);
  });

  it('ThemeState 带上自定义主题定义', () => {
    const custom = {
      id: 'abc123',
      format: 1,
      name: { zh: '深海' },
      base: 'dark',
      seeds: { accent: '#4fa3d9' },
    };
    expect(
      S.ThemeState.safeParse({ pref: 'custom:abc123', resolved: 'dark', custom }).success,
    ).toBe(true);
    expect(
      S.ThemeState.safeParse({
        pref: 'custom:abc123',
        resolved: 'dark',
        custom: { ...custom, base: 'x' },
      }).success,
    ).toBe(false);
  });
});

describe('shell · 端到端（strict 序列化）', () => {
  it('query / mutation：入参打包、结果原样（含未知字段）', async () => {
    const seen: unknown[] = [];
    const { api, close } = createTestClient(
      appContract,
      {
        'theme.set': ({ pref }) => {
          seen.push(pref);
          return { pref: 'charcoal', resolved: 'charcoal' };
        },
        'startup.get': () => ({
          defaultView: 'main',
          closeMain: 'hide',
          showMascot: false,
          extra: 1,
        }),
        'gateway.setAssignment': (i) => {
          seen.push(i);
        },
        'usage.quotaRefresh': (i) => {
          seen.push(i);
          return { entries: [], tools: {} };
        },
        'locale.dict': () => ({ 'ui.a': 'A' }),
      },
      { caller: { surface: 'chat', trusted: true } },
    );
    try {
      expect(await api.theme.set({ pref: 'charcoal' })).toEqual({
        pref: 'charcoal',
        resolved: 'charcoal',
      });
      expect(await api.startup.get()).toEqual({
        defaultView: 'main',
        closeMain: 'hide',
        showMascot: false,
        extra: 1,
      });
      await api.gateway.setAssignment({ client: 'nomi', patch: { models: { main: null } } });
      expect(await api.usage.quotaRefresh({})).toEqual({ entries: [], tools: {} });
      expect(await api.locale.dict()).toEqual({ 'ui.a': 'A' });
      expect(seen).toEqual(['charcoal', { client: 'nomi', patch: { models: { main: null } } }, {}]);
    } finally {
      close();
    }
  });

  it('只在对话窗口的过程：桌面角色窗口调用 FORBIDDEN', async () => {
    const handlers = {
      'diagnostics.get': () => ({
        enabled: true,
        forced: false,
        saveLogs: true,
        dir: '/tmp',
        bodyTrace: false,
      }),
      'appIcon.set': () => 'ink' as const,
      'updates.get': () => ({ status: 'idle' as const, currentVersion: '1', autoCheck: true }),
      'migration.chatHistory': () => ({
        status: 'ready' as const,
        entries: { 'ai-chat:conversations': '[]' },
      }),
      'mobileCp.state': () => ({
        enabled: false,
        listening: true,
        address: '127.0.0.1:1',
        lanAddresses: [],
        advertisedHost: '',
        discoverable: true,
        pairingHost: '127.0.0.1',
        pairingReachability: 'loopback' as const,
        pairingOpen: false,
        pairingSecs: 0,
        devices: [],
        relay: {
          enabled: false,
          url: '',
          hasAccessSecret: false,
          workers: 0,
          online: 0,
          lastError: '',
        },
        push: { enabled: false, url: '', hasToken: false, lastSentAt: 0, lastError: '' },
      }),
    };
    const mascot = createTestClient(appContract, handlers, {
      caller: { surface: 'mascot', trusted: true },
    });
    const chat = createTestClient(appContract, handlers, {
      caller: { surface: 'chat', trusted: true },
    });
    try {
      await expect(mascot.api.diagnostics.get()).rejects.toMatchObject({ code: 'FORBIDDEN' });
      await expect(mascot.api.appIcon.set({ variant: 'ink' })).rejects.toMatchObject({
        code: 'FORBIDDEN',
      });
      // updates 两个窗口都有
      expect(await mascot.api.updates.get()).toMatchObject({ status: 'idle' });
      expect(await chat.api.diagnostics.get()).toMatchObject({ dir: '/tmp' });
      expect(await chat.api.appIcon.set({ variant: 'ink' })).toBe('ink');
      // 旧对话只交给对话窗口
      await expect(mascot.api.migration.chatHistory()).rejects.toMatchObject({
        code: 'FORBIDDEN',
      });
      // 手机控制面只在对话窗口 / 设置页，桌面角色窗口不行
      await expect(mascot.api.mobileCp.state()).rejects.toMatchObject({ code: 'FORBIDDEN' });
      expect(await chat.api.mobileCp.state()).toMatchObject({ enabled: false });
      expect(await chat.api.migration.chatHistory()).toEqual({
        status: 'ready',
        entries: { 'ai-chat:conversations': '[]' },
      });
    } finally {
      mascot.close();
      chat.close();
    }
  });

  it('dangerous：不可信调用者不能确认私有地址', async () => {
    const handlers = { 'gateway.confirmPrivateHost': () => undefined };
    const untrusted = createTestClient(appContract, handlers, {
      caller: { surface: 'chat', trusted: false },
    });
    const trusted = createTestClient(appContract, handlers, {
      caller: { surface: 'chat', trusted: true },
    });
    try {
      await expect(
        untrusted.api.gateway.confirmPrivateHost({ hostPort: '127.0.0.1:11434' }),
      ).rejects.toMatchObject({ code: 'FORBIDDEN' });
      await expect(
        trusted.api.gateway.confirmPrivateHost({ hostPort: '127.0.0.1:11434' }),
      ).resolves.toBeUndefined();
    } finally {
      untrusted.close();
      trusted.close();
    }
  });

  it('事件：null 事件与状态事件推给订阅者', async () => {
    // 带界面白名单的事件（mobileCp.changed）只推给 chat / settings，所以这里用对话窗口身份
    const { api, router, close } = createTestClient(
      appContract,
      {},
      {
        caller: { surface: 'chat', trusted: true },
      },
    );
    try {
      const got: unknown[] = [];
      const off1 = api.on('gateway.changed', (p) => got.push(['gateway', p]));
      const off2 = api.on('updates.changed', (p) => got.push(['updates', p.status]));
      const off3 = api.on('mobileCp.changed', (p) => got.push(['mobileCp', p.enabled]));
      await tick();
      router.events.publish('gateway.changed', null);
      router.events.publish('updates.changed', {
        status: 'downloaded',
        currentVersion: '1',
        autoCheck: false,
      });
      router.events.publish('mobileCp.changed', {
        enabled: true,
        listening: true,
        address: '0.0.0.0:1',
        lanAddresses: ['192.168.1.2'],
        advertisedHost: '',
        discoverable: true,
        pairingHost: '192.168.1.2',
        pairingReachability: 'lan',
        pairingOpen: false,
        pairingSecs: 0,
        devices: [],
        relay: {
          enabled: false,
          url: '',
          hasAccessSecret: false,
          workers: 0,
          online: 0,
          lastError: '',
        },
        push: { enabled: false, url: '', hasToken: false, lastSentAt: 0, lastError: '' },
      });
      await tick();
      expect(got).toEqual([
        ['gateway', null],
        ['updates', 'downloaded'],
        ['mobileCp', true],
      ]);
      off1();
      off2();
      off3();
    } finally {
      close();
    }
  });
});

describe('conversation id（与 Go convstore.ValidID 同一条规则）', () => {
  it('字符 / 长度 / Windows 保留名', async () => {
    const { isValidConversationId } = await import('../src/app');
    const ok = ['a', 'c_1-x', 'A'.repeat(128), 'con1', 'com', 'comx', 'lpt10'];
    const bad = [
      '',
      'a/b',
      'a.b',
      'A'.repeat(129),
      'con',
      'CON',
      'Prn',
      'aux',
      'nul',
      'com0',
      'COM9',
      'lpt1',
    ];
    for (const id of ok) {
      expect(isValidConversationId(id), id).toBe(true);
      expect(S.ConversationId.safeParse(id).success, id).toBe(true);
    }
    for (const id of bad) {
      expect(isValidConversationId(id), id).toBe(false);
      expect(S.ConversationId.safeParse(id).success, id).toBe(false);
    }
    expect(isValidConversationId(42)).toBe(false);
  });
});

describe('sideTerminal · 代次与偏移契约校验', () => {
  it('校验合法与非法的 generation / offset / replayOffset / replace 字段', () => {
    expect(ST.SideTerminalOpenInput.safeParse({ id: 't1', replace: true }).success).toBe(true);
    expect(ST.SideTerminalOpenInput.safeParse({ id: 't1', replace: 'yes' }).success).toBe(false);

    expect(
      ST.SideTerminalOpenResult.safeParse({ ok: true, generation: 1, replayOffset: 0 }).success,
    ).toBe(true);
    expect(ST.SideTerminalOpenResult.safeParse({ ok: true, generation: 0 }).success).toBe(false);
    expect(ST.SideTerminalOpenResult.safeParse({ ok: true, replayOffset: -1 }).success).toBe(false);

    expect(ST.SideTerminalIdInput.safeParse({ id: 't1', generation: 2 }).success).toBe(true);
    expect(ST.SideTerminalIdInput.safeParse({ id: 't1', generation: 0 }).success).toBe(false);

    expect(
      ST.SideTerminalData.safeParse({ id: 't1', data: 'aGk=', generation: 1, offset: 0 }).success,
    ).toBe(true);
    expect(
      ST.SideTerminalData.safeParse({ id: 't1', data: 'aGk=', generation: 1, offset: -5 }).success,
    ).toBe(false);

    expect(ST.SideTerminalExit.safeParse({ id: 't1', generation: 3, exitCode: 0 }).success).toBe(
      true,
    );
    expect(ST.SideTerminalExit.safeParse({ id: 't1', generation: 0 }).success).toBe(false);
  });
});

describe('chatWindow · 多窗口交接与两阶段放回契约校验', () => {
  it('校验 handoff / dockTab / dockAck / dockRequest 的新字段', () => {
    expect(
      S.HandoffPutInput.safeParse({
        id: 'w1',
        data: '{}',
        transferId: 't1',
        direction: 'dock',
        keepUntilAck: true,
      }).success,
    ).toBe(true);
    expect(
      S.HandoffPutInput.safeParse({
        id: 'w1',
        data: '{}',
        direction: 'other',
      }).success,
    ).toBe(false);

    expect(
      S.HandoffTakeInput.safeParse({ id: 'w1', transferId: 't1', direction: 'detach' }).success,
    ).toBe(true);
    expect(S.HandoffTakeInput.safeParse({ id: '' }).success).toBe(false);

    expect(S.DockTabInput.safeParse({ id: 'w1', transferId: 't1', requireAck: true }).success).toBe(
      true,
    );
    expect(S.DockAckInput.safeParse({ id: 'w1', transferId: 't1', ok: true }).success).toBe(true);
    expect(S.DockAckInput.safeParse({ id: 'w1', transferId: '', ok: true }).success).toBe(false);
    expect(S.DockRequestEvent.safeParse({ id: 'w1', transferId: 't1' }).success).toBe(true);
  });
});

describe('managedConversations · autoTitle 契约校验', () => {
  it('conversations.runtimeUpdateMeta 接受布尔 autoTitle 并拒绝非布尔值', () => {
    const schema = shellProcedures['conversations.runtimeUpdateMeta'].input;
    expect(schema.safeParse({ id: 'c1', name: '智能标题', autoTitle: true }).success).toBe(true);
    expect(schema.safeParse({ id: 'c1', name: '手动标题', autoTitle: false }).success).toBe(true);
    expect(schema.safeParse({ id: 'c1', name: '坏类型', autoTitle: 'yes' }).success).toBe(false);
  });
});
