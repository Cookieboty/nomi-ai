// @vitest-environment happy-dom
/**
 * 设置 → 隐私与权限 → 手机（docs/design/mobile-control-plane.md）：
 * 开关默认关（读到状态前也是关、不可点）、关着不能配对、开着才生成二维码 / 链接、
 * 链接按口令对待（过期即收起、不进错误消息）、设备列表与撤销（先确认）。
 * 假内核与 diagnosticsSettings.test.tsx 同一套：契约过程名 + 具名入参，事件走 `fake.emit`。
 */
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { MobileCpSettings } from '../src/components/SettingsView/MobileCpSettings';
import type { MobileCpState } from '../src/services/mobileCpClient';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());
// 应用内确认框 → window.confirm：沿用各测试的 confirm mock（真实弹窗由 confirmDialog.test.tsx 覆盖）
vi.mock('../src/components/ConfirmDialog', () => import('./helpers/confirmViaWindow'));

const LINK = 'nomi-phone://pair#' + 'c2VjcmV0LXBhc3N3b3JkLXRva2VuLTEyMzQ1Ng';
const QR = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUg==';

const off: MobileCpState = {
  enabled: false,
  listening: true,
  address: '127.0.0.1:4711',
  lanAddresses: [],
  advertisedHost: '',
  pairingHost: '127.0.0.1',
  pairingReachability: 'loopback',
  pairingOpen: false,
  pairingSecs: 0,
  discoverable: true,
  devices: [],
  relay: { enabled: false, url: '', hasAccessSecret: false, workers: 0, online: 0, lastError: '' },
};

const on: MobileCpState = {
  ...off,
  enabled: true,
  address: '0.0.0.0:4711',
  lanAddresses: ['192.168.1.20'],
  pairingHost: '192.168.1.20',
  pairingReachability: 'lan',
};

const phone = {
  id: 'd1',
  name: 'Pixel 8',
  createdAt: Date.UTC(2026, 0, 2, 3, 4),
  lastSeenAt: 0,
};

interface Handlers {
  state: unknown;
  allow?: (allow: boolean) => unknown;
  pair?: () => unknown;
  cancel?: () => unknown;
  short?: () => unknown;
  cancelShort?: () => unknown;
  confirm?: (id: string) => unknown;
  reject?: (id: string) => unknown;
  revoke?: (id: string) => unknown;
  advertised?: (host: string) => unknown;
  discoverable?: (on: boolean) => unknown;
  relay?: (input: { enabled: boolean; url: string; accessSecret?: string }) => unknown;
}

function mount(h: Handlers) {
  const api = {
    state: vi.fn(async () => h.state),
    setAllowPhone: vi.fn(async ({ allow }: { allow: boolean }) => {
      const next = allow ? on : off;
      return h.allow ? h.allow(allow) : next;
    }),
    pairingLink: vi.fn(async () =>
      h.pair ? h.pair() : { url: LINK, expiresIn: 300, qrDataUrl: QR },
    ),
    cancelPairing: vi.fn(async () => (h.cancel ? h.cancel() : off)),
    shortCode: vi.fn(async () => (h.short ? h.short() : { code: '7K3M-9Q2P', expiresIn: 300 })),
    cancelShortCode: vi.fn(async () => (h.cancelShort ? h.cancelShort() : on)),
    confirmPair: vi.fn(async ({ id }: { id: string }) =>
      h.confirm
        ? h.confirm(id)
        : { ...on, shortCodeOpen: false, pendingPair: null, devices: [phone] },
    ),
    rejectPair: vi.fn(async ({ id }: { id: string }) =>
      h.reject ? h.reject(id) : { ...on, shortCodeOpen: false, pendingPair: null },
    ),
    revokeDevice: vi.fn(async ({ id }: { id: string }) =>
      h.revoke ? h.revoke(id) : { ...off, devices: [] },
    ),
    setAdvertisedHost: vi.fn(async ({ host }: { host: string }) =>
      h.advertised
        ? h.advertised(host)
        : {
            ...on,
            advertisedHost: host,
            pairingHost: host || '192.168.1.20',
            pairingReachability: host ? 'tunnel' : 'lan',
          },
    ),
    setDiscoverable: vi.fn(async ({ on: value }: { on: boolean }) =>
      h.discoverable ? h.discoverable(value) : { ...on, discoverable: value },
    ),
    setRelay: vi.fn(async (input: { enabled: boolean; url: string; accessSecret?: string }) =>
      h.relay
        ? h.relay(input)
        : {
            ...on,
            relay: {
              enabled: input.enabled,
              url: input.url,
              hasAccessSecret: !!input.accessSecret,
              workers: input.enabled ? 1 : 0,
              online: 0,
              lastError: '',
            },
          },
    ),
  };
  const fake = installFakeApi({
    'mobileCp.setRelay': api.setRelay,
    'mobileCp.state': api.state,
    'mobileCp.setAllowPhone': api.setAllowPhone,
    'mobileCp.setAdvertisedHost': api.setAdvertisedHost,
    'mobileCp.setDiscoverable': api.setDiscoverable,
    'mobileCp.pairingLink': api.pairingLink,
    'mobileCp.cancelPairing': api.cancelPairing,
    'mobileCp.shortCode': api.shortCode,
    'mobileCp.cancelShortCode': api.cancelShortCode,
    'mobileCp.confirmPair': api.confirmPair,
    'mobileCp.rejectPair': api.rejectPair,
    'mobileCp.revokeDevice': api.revokeDevice,
  });
  const r = render(<MobileCpSettings />);
  return { api, fake, r };
}

const switchOf = (r: ReturnType<typeof render>) => r.getByTestId('mobile-allow-switch');

/** window.confirm 的 mock：happy-dom 不一定带着它，照着 privacyTab.test.tsx 直接挂一个函数上去 */
const confirmMock = (answer: boolean): ReturnType<typeof vi.fn> =>
  ((window as unknown as { confirm: unknown }).confirm = vi.fn(() => answer));

afterEach(() => {
  cleanup();
  resetFakeApi();
  vi.restoreAllMocks();
});

describe('MobileCpSettings：开关', () => {
  it('默认关：读到状态前也是关且不可点；读到关闭状态后说明只在本机监听、配对不可用', async () => {
    const { r } = mount({ state: off });
    const sw = switchOf(r);
    // 还没有状态：永远是关，绝不会先显示成开
    expect(sw.getAttribute('aria-checked')).toBe('false');
    expect(sw.hasAttribute('disabled')).toBe(true);
    await waitFor(() => expect(sw.hasAttribute('disabled')).toBe(false));
    expect(sw.getAttribute('aria-checked')).toBe('false');
    expect(r.getByTestId('mobile-off-hint').textContent).toContain('127.0.0.1');
    // 关着：配对按钮禁用，不会显示二维码
    expect(r.getByTestId('mobile-pair-button').hasAttribute('disabled')).toBe(true);
    expect(r.queryByTestId('mobile-pairing-qr')).toBeNull();
    expect(r.getByTestId('mobile-devices').textContent).toBe('还没有配对的手机。');
    expect(r.queryByText(/诺米|Nomi/)).toBeNull();
  });

  it('读不到状态时保持关，不默认打开，并提示具体错误', async () => {
    installFakeApi({
      'mobileCp.state': () => {
        throw new Error('boom');
      },
    });
    const r = render(<MobileCpSettings />);
    const msg = await r.findByTestId('mobile-message');
    expect(msg.textContent).toContain('boom');
    const sw = switchOf(r);
    expect(sw.getAttribute('aria-checked')).toBe('false');
    expect(sw.hasAttribute('disabled')).toBe(true);
  });

  it('打开前先确认（会绑局域网、必须认证）；取消就不发请求', async () => {
    const confirm = confirmMock(false);
    const { api, r } = mount({ state: off });
    const sw = switchOf(r);
    await waitFor(() => expect(sw.hasAttribute('disabled')).toBe(false));
    fireEvent.click(sw);
    await waitFor(() => expect(confirm).toHaveBeenCalled());
    expect(String(confirm.mock.calls[0]![0])).toMatch(/认证/);
    expect(api.setAllowPhone).not.toHaveBeenCalled();
    expect(sw.getAttribute('aria-checked')).toBe('false');
  });

  it('确认后打开：开关转开，配对可用', async () => {
    confirmMock(true);
    const { api, r } = mount({ state: off });
    const sw = switchOf(r);
    await waitFor(() => expect(sw.hasAttribute('disabled')).toBe(false));
    fireEvent.click(sw);
    await waitFor(() => expect(sw.getAttribute('aria-checked')).toBe('true'));
    expect(api.setAllowPhone).toHaveBeenCalledWith({ allow: true });
    expect(r.queryByTestId('mobile-off-hint')).toBeNull();
    expect(r.getByTestId('mobile-address').textContent).toContain('0.0.0.0:4711');
    expect(r.getByTestId('mobile-pair-button').hasAttribute('disabled')).toBe(false);
  });
});

describe('MobileCpSettings：配对', () => {
  it('关着时没有配对链接：点配对按钮什么也不发', async () => {
    const { api, r } = mount({ state: off });
    await waitFor(() => expect(switchOf(r).hasAttribute('disabled')).toBe(false));
    fireEvent.click(r.getByTestId('mobile-pair-button'));
    await new Promise((res) => setTimeout(res, 10));
    expect(api.pairingLink).not.toHaveBeenCalled();
    expect(r.queryByTestId('mobile-pairing')).toBeNull();
  });

  it('开着时配对：显示二维码（qrDataUrl 当 <img src>）与链接、剩余时间；复制走剪贴板', async () => {
    const writeText = vi.fn(async () => undefined);
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    const { api, r } = mount({ state: on });
    fireEvent.click(await r.findByTestId('mobile-pair-button'));
    const img = await r.findByTestId('mobile-pairing-qr');
    expect(img.getAttribute('src')).toBe(QR);
    const link = r.getByTestId('mobile-pairing-link');
    expect(link.textContent).toBe(LINK); // 展示整条，方便手动选中复制
    expect(r.getByTestId('mobile-pairing-left').textContent).toMatch(/\d+/);
    expect(api.pairingLink).toHaveBeenCalledTimes(1);
    fireEvent.click(r.getByTestId('mobile-copy-link'));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(LINK));
    expect(r.getByTestId('mobile-copy-link').textContent).toBe('已复制');
  });

  it('配对失败只显示原因，不显示链接', async () => {
    const { r } = mount({
      state: on,
      pair: () => {
        throw new Error('手机控制面没在监听');
      },
    });
    fireEvent.click(await r.findByTestId('mobile-pair-button'));
    const msg = await r.findByTestId('mobile-message');
    expect(msg.textContent).toContain('手机控制面没在监听');
    expect(msg.textContent).not.toContain('nomi-phone://');
    expect(r.queryByTestId('mobile-pairing')).toBeNull();
  });

  it('本地倒计时到 0：丢掉二维码与链接，只提示已过期', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const { r } = mount({ state: on, pair: () => ({ url: LINK, expiresIn: 2, qrDataUrl: QR }) });
      fireEvent.click(await r.findByTestId('mobile-pair-button'));
      expect(await r.findByTestId('mobile-pairing-qr')).toBeTruthy();
      fireEvent.click(r.getByTestId('mobile-regen'));
      await waitFor(() => expect(r.getByTestId('mobile-pairing-left').textContent).toContain('2'));
      await vi.advanceTimersByTimeAsync(2100);
      await waitFor(() => expect(r.queryByTestId('mobile-pairing')).toBeNull());
      expect(r.queryByTestId('mobile-pairing')).toBeNull();
      expect(r.queryByTestId('mobile-pairing-qr')).toBeNull();
      expect(r.getByTestId('mobile-pairing-expired').textContent).toContain('已过期');
      expect(r.container.textContent).not.toContain(LINK);
    } finally {
      vi.useRealTimers();
    }
  });

  it('取消配对：调 cancelPairing 并收起链接', async () => {
    const { api, r } = mount({ state: { ...on, pairingOpen: true, pairingSecs: 120 } });
    fireEvent.click(await r.findByTestId('mobile-pair-button'));
    fireEvent.click(await r.findByTestId('mobile-cancel-pairing'));
    // 契约过程没有入参：client 就是不带参数地调一次
    await waitFor(() => expect(api.cancelPairing).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(r.queryByTestId('mobile-pairing')).toBeNull());
  });

  it('开关被关（事件）：手里的链接立即丢掉', async () => {
    const { fake, r } = mount({ state: on });
    fireEvent.click(await r.findByTestId('mobile-pair-button'));
    expect(await r.findByTestId('mobile-pairing-qr')).toBeTruthy();
    await fake.emit('mobileCp.changed', off);
    await waitFor(() => expect(r.queryByTestId('mobile-pairing')).toBeNull());
    expect(switchOf(r).getAttribute('aria-checked')).toBe('false');
    expect(r.getByTestId('mobile-pair-button').hasAttribute('disabled')).toBe(true);
  });
});

describe('MobileCpSettings：短码配对', () => {
  it('显示短码：调 shortCode，短码只出现在展示区', async () => {
    const { api, r } = mount({ state: on });
    fireEvent.click(await r.findByTestId('mobile-short-code-button'));
    await waitFor(() => expect(api.shortCode).toHaveBeenCalledTimes(1));
    expect(r.getByTestId('mobile-short-code-value').textContent).toBe('7K3M-9Q2P');
    expect(r.queryByText('7K3M-9Q2P', { selector: '[data-testid="mobile-message"]' })).toBeNull();
  });

  it('收起短码：调 cancelShortCode 并收起短码', async () => {
    const { api, r } = mount({
      state: on,
      cancelShort: () => ({ ...on, shortCodeOpen: false }),
    });
    fireEvent.click(await r.findByTestId('mobile-short-code-button'));
    await r.findByTestId('mobile-short-code');
    fireEvent.click(r.getByTestId('mobile-cancel-short-code'));
    await waitFor(() => expect(api.cancelShortCode).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(r.queryByTestId('mobile-short-code')).toBeNull());
  });

  it('待确认设备：确认后才调 confirmPair', async () => {
    const pendingOn = { ...on, shortCodeOpen: true, pendingPair: { id: 'p1', name: 'Pixel 9' } };
    const { api, r } = mount({ state: pendingOn });
    expect((await r.findByTestId('mobile-pending-name')).textContent).toBe('Pixel 9');
    fireEvent.click(r.getByTestId('mobile-pending-confirm'));
    await waitFor(() => expect(api.confirmPair).toHaveBeenCalledWith({ id: 'p1' }));
  });

  it('待确认设备：拒绝调 rejectPair', async () => {
    const pendingOn = { ...on, shortCodeOpen: true, pendingPair: { id: 'p1', name: 'Pixel 9' } };
    const { api, r } = mount({ state: pendingOn });
    fireEvent.click(await r.findByTestId('mobile-pending-reject'));
    await waitFor(() => expect(api.rejectPair).toHaveBeenCalledWith({ id: 'p1' }));
  });
});

describe('MobileCpSettings：设备', () => {
  it('列出已配对的手机（名字与日期）；撤销先确认，确认后才调 API', async () => {
    const confirm = confirmMock(false);
    const { api, r } = mount({ state: { ...off, devices: [phone] } });
    // 等状态到、行渲染出来再断言（`mobile-devices` 在空列表时就存在，不能拿它当「已加载」的信号）
    const revoke = (await r.findByTestId('mobile-revoke')) as HTMLElement;
    const list = r.getByTestId('mobile-devices');
    expect(list.textContent).toContain('Pixel 8');
    expect(list.textContent).toContain('还没连接过');
    expect(revoke.getAttribute('aria-label')).toBe('撤销「Pixel 8」');
    fireEvent.click(revoke);
    await waitFor(() => expect(confirm).toHaveBeenCalled());
    expect(String(confirm.mock.calls[0]![0])).toContain('Pixel 8');
    expect(api.revokeDevice).not.toHaveBeenCalled();
    confirm.mockReturnValue(true);
    fireEvent.click(revoke);
    await waitFor(() => expect(api.revokeDevice).toHaveBeenCalledWith({ id: 'd1' }));
    await waitFor(() =>
      expect(r.getByTestId('mobile-devices').textContent).toBe('还没有配对的手机。'),
    );
  });
});

describe('MobileCpSettings：对外公布的地址', () => {
  it('开关关着时不显示地址输入框', async () => {
    const { r } = mount({ state: off });
    await waitFor(() => expect(switchOf(r).hasAttribute('disabled')).toBe(false));
    expect(r.queryByTestId('mobile-advertised-input')).toBeNull();
    expect(r.queryByTestId('mobile-advertised-save')).toBeNull();
    expect(r.queryByTestId('mobile-reachability')).toBeNull();
  });

  it('开着时显示：当前地址与可达路径、说明（不要 ngrok / 改地址作废未用的链接）', async () => {
    const { r } = mount({ state: on });
    const input = (await r.findByTestId('mobile-advertised-input')) as HTMLInputElement;
    expect(input.value).toBe(''); // 没填 = 用局域网 IP
    expect(
      (r.getByTestId('mobile-advertised-save') as HTMLButtonElement).hasAttribute('disabled'),
    ).toBe(false);
    const reach = r.getByTestId('mobile-reachability');
    expect(reach.textContent).toContain('192.168.1.20');
    expect(reach.querySelector('[data-reachability="lan"]')?.textContent).toBe('局域网');
    const hint = r.getByTestId('mobile-advertised-hint').textContent ?? '';
    expect(hint).toContain('ngrok');
    expect(hint).toContain('作废');
    expect(hint).toContain('认证');
  });

  it('保存：调 setAdvertisedHost，主机名去掉首尾空白；结果里的地址与可达路径跟着变', async () => {
    const { api, r } = mount({ state: on });
    const input = (await r.findByTestId('mobile-advertised-input')) as HTMLInputElement;
    fireEvent.change(input, { target: { value: '  nomi.tail1234.ts.net  ' } });
    fireEvent.click(r.getByTestId('mobile-advertised-save'));
    await waitFor(() =>
      expect(api.setAdvertisedHost).toHaveBeenCalledWith({ host: 'nomi.tail1234.ts.net' }),
    );
    await waitFor(() =>
      expect(
        r.getByTestId('mobile-reachability').querySelector('[data-reachability="tunnel"]'),
      ).not.toBeNull(),
    );
    expect(r.getByTestId('mobile-reachability').textContent).toContain('nomi.tail1234.ts.net');
    expect(
      r.getByTestId('mobile-reachability').querySelector('[data-reachability="tunnel"]')
        ?.textContent,
    ).toBe('自建通道');
    // 保存成功：输入框显示内核返回的值（不是带空白的草稿）
    await waitFor(() => expect(input.value).toBe('nomi.tail1234.ts.net'));
    expect(r.getByTestId('mobile-message').textContent).toContain('已保存');
  });

  it('清空后保存：发空字符串（= 回到局域网 IP）', async () => {
    const { api, r } = mount({
      state: { ...on, advertisedHost: 'nomi.tail1234.ts.net', pairingReachability: 'tunnel' },
    });
    const input = (await r.findByTestId('mobile-advertised-input')) as HTMLInputElement;
    expect(input.value).toBe('nomi.tail1234.ts.net');
    fireEvent.change(input, { target: { value: '   ' } });
    fireEvent.click(r.getByTestId('mobile-advertised-save'));
    await waitFor(() => expect(api.setAdvertisedHost).toHaveBeenCalledWith({ host: '' }));
  });

  it('失败：原因显示在输入框下面，草稿保留；改一下就收掉错误', async () => {
    const { r } = mount({
      state: on,
      advertised: () => {
        throw new Error('只能填主机名或 IP，不要带协议和端口');
      },
    });
    const input = (await r.findByTestId('mobile-advertised-input')) as HTMLInputElement;
    fireEvent.change(input, { target: { value: 'https://x.example:8443' } });
    fireEvent.click(r.getByTestId('mobile-advertised-save'));
    const err = await r.findByTestId('mobile-advertised-error');
    expect(err.textContent).toContain('不要带协议和端口');
    expect(input.getAttribute('aria-invalid')).toBe('true');
    expect(input.value).toBe('https://x.example:8443');
    fireEvent.change(input, { target: { value: 'x.example' } });
    expect(r.queryByTestId('mobile-advertised-error')).toBeNull();
  });

  it('改了地址：手里那条还没用掉的配对链接收起来（作废，不留在屏幕上）', async () => {
    const { r } = mount({ state: on });
    fireEvent.click(await r.findByTestId('mobile-pair-button'));
    expect(await r.findByTestId('mobile-pairing-qr')).toBeTruthy();
    fireEvent.click(r.getByTestId('mobile-advertised-save'));
    await waitFor(() => expect(r.queryByTestId('mobile-pairing')).toBeNull());
    expect(r.container.textContent).not.toContain(LINK);
  });

  it('电脑要保持开机联网的提示一直显示（开着和关着都在）', async () => {
    const { fake, r } = mount({ state: on });
    const hint = await r.findByTestId('mobile-keep-awake');
    expect(hint.textContent).toContain('休眠');
    expect(hint.textContent).toContain('缓存');
    expect(hint.textContent).toContain('云端');
    await fake.emit('mobileCp.changed', off);
    await waitFor(() => expect(switchOf(r).getAttribute('aria-checked')).toBe('false'));
    expect(r.getByTestId('mobile-keep-awake').textContent).toContain('缓存');
  });
});

describe('MobileCpSettings：在局域网里被发现（mDNS）', () => {
  it('「允许手机连接」关着时不显示发现开关', async () => {
    const { r } = mount({ state: off });
    await waitFor(() => expect(switchOf(r).hasAttribute('disabled')).toBe(false));
    expect(r.queryByTestId('mobile-discoverable-switch')).toBeNull();
  });

  it('开着时显示，跟着 state.discoverable 走；关掉时调 setDiscoverable(false) 并跟着结果变', async () => {
    const confirm = confirmMock(true);
    const { api, fake, r } = mount({ state: off });
    await waitFor(() => expect(switchOf(r).hasAttribute('disabled')).toBe(false));
    fireEvent.click(switchOf(r)); // 打开「允许手机连接」（先确认）
    await waitFor(() => expect(switchOf(r).getAttribute('aria-checked')).toBe('true'));
    expect(confirm).toHaveBeenCalledTimes(1);
    const sw = await r.findByTestId('mobile-discoverable-switch');
    expect(sw.getAttribute('aria-checked')).toBe('true');
    expect(sw.hasAttribute('disabled')).toBe(false);
    fireEvent.click(sw);
    await waitFor(() => expect(api.setDiscoverable).toHaveBeenCalledWith({ on: false }));
    await waitFor(() => expect(sw.getAttribute('aria-checked')).toBe('false'));
    expect(api.setAllowPhone).toHaveBeenCalledTimes(1);
    expect(confirm).toHaveBeenCalledTimes(1); // 发现开关不需要再确认
    // 内核事件里的值说了算
    await fake.emit('mobileCp.changed', { ...on, discoverable: true });
    await waitFor(() => expect(sw.getAttribute('aria-checked')).toBe('true'));
  });

  it('打开时调 setDiscoverable(true)；失败显示原因，开关留在原状', async () => {
    const { api, r } = mount({
      state: { ...on, discoverable: false },
      discoverable: () => {
        throw new Error('组播起不来');
      },
    });
    const sw = await r.findByTestId('mobile-discoverable-switch');
    expect(sw.getAttribute('aria-checked')).toBe('false');
    fireEvent.click(sw);
    await waitFor(() => expect(api.setDiscoverable).toHaveBeenCalledWith({ on: true }));
    expect((await r.findByTestId('mobile-message')).textContent).toContain('组播起不来');
    await waitFor(() => expect(sw.hasAttribute('disabled')).toBe(false));
    expect(sw.getAttribute('aria-checked')).toBe('false');
  });
});

describe('MobileCpSettings：没有桥', () => {
  it('浏览器预览：不渲染', () => {
    const r = render(<MobileCpSettings />);
    expect(r.queryByTestId('mobile-allow-switch')).toBeNull();
  });

  describe('可选的自托管中继', () => {
    const relayOn = (extra: Partial<NonNullable<MobileCpState['relay']>> = {}): MobileCpState => ({
      ...on,
      relay: {
        enabled: true,
        url: 'wss://relay.example.com',
        hasAccessSecret: false,
        workers: 1,
        online: 1,
        lastError: '',
        ...extra,
      },
    });

    it('允许手机连接关着时不显示；开着时默认关、显示「已关闭」', async () => {
      const a = mount({ state: off });
      await waitFor(() => expect(switchOf(a.r).hasAttribute('disabled')).toBe(false));
      expect(a.r.queryByTestId('mobile-relay-switch')).toBeNull();
      cleanup();
      const { r } = mount({ state: on });
      const sw = await r.findByTestId('mobile-relay-switch');
      await waitFor(() => expect(sw.hasAttribute('disabled')).toBe(false));
      expect(sw.getAttribute('aria-checked')).toBe('false');
      expect(r.getByTestId('mobile-relay-status').textContent).toContain('中继已关闭');
    });

    it('没有合法的 wss:// 地址不能打开：不调内核，显示原因', async () => {
      const { api, r } = mount({ state: on });
      const sw = await r.findByTestId('mobile-relay-switch');
      await waitFor(() => expect(sw.hasAttribute('disabled')).toBe(false));
      fireEvent.click(sw);
      await r.findByTestId('mobile-relay-error');
      for (const bad of [
        'https://relay.example.com',
        'ws://relay.example.com',
        'wss://u:p@r.example',
      ]) {
        fireEvent.change(r.getByTestId('mobile-relay-url'), { target: { value: bad } });
        fireEvent.click(sw);
        await r.findByTestId('mobile-relay-error');
      }
      expect(api.setRelay).not.toHaveBeenCalled();
      expect(sw.getAttribute('aria-checked')).toBe('false');
    });

    it('填好地址打开：调 setRelay，状态跟着内核走；口令只写不显示，保存后清空', async () => {
      const { api, fake, r } = mount({ state: on });
      const sw = await r.findByTestId('mobile-relay-switch');
      await waitFor(() => expect(sw.hasAttribute('disabled')).toBe(false));
      fireEvent.change(r.getByTestId('mobile-relay-url'), {
        target: { value: ' wss://relay.example.com ' },
      });
      fireEvent.click(sw);
      await waitFor(() =>
        expect(api.setRelay).toHaveBeenCalledWith({
          enabled: true,
          url: 'wss://relay.example.com',
        }),
      );
      await waitFor(() => expect(sw.getAttribute('aria-checked')).toBe('true'));
      expect(r.getByTestId('mobile-relay-status').textContent).toContain('0/1');

      const secret = r.getByTestId('mobile-relay-secret') as HTMLInputElement;
      expect(secret.type).toBe('password');
      fireEvent.change(secret, { target: { value: 'op-secret' } });
      fireEvent.click(r.getByTestId('mobile-relay-save'));
      await waitFor(() =>
        expect(api.setRelay).toHaveBeenLastCalledWith({
          enabled: true,
          url: 'wss://relay.example.com',
          accessSecret: 'op-secret',
        }),
      );
      await waitFor(() => expect(secret.value).toBe(''));
      expect(r.container.textContent).not.toContain('op-secret');

      // 内核推来的连接状态：已连上 / 连不上（只有错误类别）
      await fake.emit('mobileCp.changed', relayOn({ hasAccessSecret: true }));
      await waitFor(() =>
        expect(r.getByTestId('mobile-relay-status').textContent).toContain('1/1'),
      );
      await fake.emit('mobileCp.changed', relayOn({ online: 0, lastError: 'auth rejected' }));
      await waitFor(() =>
        expect(r.getByTestId('mobile-relay-status').textContent).toContain('auth rejected'),
      );
    });

    it('清除口令传空字符串；内核拒绝时原因显示在中继分组里', async () => {
      const { api, r } = mount({
        state: relayOn({ hasAccessSecret: true }),
        relay: (input) => {
          if (input.accessSecret === '') throw new Error('keychain unavailable');
          return relayOn();
        },
      });
      const clear = await r.findByTestId('mobile-relay-secret-clear');
      await waitFor(() => expect(clear.hasAttribute('disabled')).toBe(false));
      fireEvent.click(clear);
      await waitFor(() =>
        expect(api.setRelay).toHaveBeenCalledWith({
          enabled: true,
          url: 'wss://relay.example.com',
          accessSecret: '',
        }),
      );
      expect((await r.findByTestId('mobile-relay-error')).textContent).toContain(
        'keychain unavailable',
      );
    });

    it('旧内核的状态没有 relay：按关处理', async () => {
      const { relay: _relay, ...legacy } = on;
      const { r } = mount({ state: legacy });
      const sw = await r.findByTestId('mobile-relay-switch');
      expect(sw.getAttribute('aria-checked')).toBe('false');
    });
  });
});

describe('MobileCpSettings：扫码绑定主路径与多种连接方式 Tabs', () => {
  it('开启后显示手机连接方式 Tabs（排在扫码绑定与已配对设备之后）并支持切换，且不再显示与手机互传文件区块', async () => {
    const { r } = mount({
      state: {
        ...on,
        advertisedHost: 'studio.ts.net',
        fileTransfer: {
          fromPhone: '/tmp/From Phone',
          toPhone: '/tmp/To Phone',
          maxBytes: 26_214_400,
        },
      },
    });
    const methods = await r.findByTestId('mobile-conn-methods');
    expect(r.queryByTestId('mobile-advanced')).toBeNull();
    expect(r.queryByTestId('mobile-files-from-phone')).toBeNull();
    expect(r.queryByTestId('mobile-files-to-phone')).toBeNull();
    expect(r.queryByText(/诺米|Nomi/)).toBeNull();

    // 验证页面层次顺序：扫码按钮 → 已配对设备 → 手机连接方式 Tabs
    const pairBtn = r.getByTestId('mobile-pair-button');
    const devices = r.getByTestId('mobile-devices');
    expect(
      pairBtn.compareDocumentPosition(devices) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      devices.compareDocumentPosition(methods) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    const lanTab = r.getByTestId('mobile-conn-tab-lan');
    const tunnelTab = r.getByTestId('mobile-conn-tab-tunnel');
    const relayTab = r.getByTestId('mobile-conn-tab-relay');
    const lanPanel = r.getByTestId('mobile-conn-panel-lan') as HTMLElement;
    const tunnelPanel = r.getByTestId('mobile-conn-panel-tunnel') as HTMLElement;
    const relayPanel = r.getByTestId('mobile-conn-panel-relay') as HTMLElement;

    expect(lanTab.getAttribute('aria-selected')).toBe('true');
    expect(tunnelTab.getAttribute('aria-selected')).toBe('false');
    expect(relayTab.getAttribute('aria-selected')).toBe('false');
    expect(lanPanel.hidden).toBe(false);
    expect(tunnelPanel.hidden).toBe(true);
    expect(relayPanel.hidden).toBe(true);

    fireEvent.click(tunnelTab);
    expect(lanTab.getAttribute('aria-selected')).toBe('false');
    expect(tunnelTab.getAttribute('aria-selected')).toBe('true');
    expect(lanPanel.hidden).toBe(true);
    expect(tunnelPanel.hidden).toBe(false);
    expect(relayPanel.hidden).toBe(true);

    fireEvent.click(relayTab);
    expect(tunnelTab.getAttribute('aria-selected')).toBe('false');
    expect(relayTab.getAttribute('aria-selected')).toBe('true');
    expect(lanPanel.hidden).toBe(true);
    expect(tunnelPanel.hidden).toBe(true);
    expect(relayPanel.hidden).toBe(false);
  });

  it('关闭手机连接时不显示手机连接方式 Tabs 卡片', async () => {
    const { r } = mount({ state: off });
    await waitFor(() => expect(switchOf(r).hasAttribute('disabled')).toBe(false));
    expect(r.queryByTestId('mobile-conn-methods')).toBeNull();
  });

  it('首次开启（尚无已配对手机）自动生成二维码；已有设备时打开开关不自动出码', async () => {
    confirmMock(true);
    const first = mount({ state: off });
    const sw1 = switchOf(first.r);
    await waitFor(() => expect(sw1.hasAttribute('disabled')).toBe(false));
    fireEvent.click(sw1);
    const qr = await first.r.findByTestId('mobile-pairing-qr');
    expect(qr.getAttribute('src')).toBe(QR);
    expect(first.api.pairingLink).toHaveBeenCalledTimes(1);

    cleanup();
    resetFakeApi();
    confirmMock(true);
    const second = mount({
      state: { ...off, devices: [phone] },
      allow: (allow) => (allow ? { ...on, devices: [phone] } : { ...off, devices: [phone] }),
    });
    const sw2 = switchOf(second.r);
    await waitFor(() => expect(sw2.hasAttribute('disabled')).toBe(false));
    fireEvent.click(sw2);
    await waitFor(() => expect(sw2.getAttribute('aria-checked')).toBe('true'));
    expect(second.api.pairingLink).not.toHaveBeenCalled();
    expect(second.r.queryByTestId('mobile-pairing')).toBeNull();
  });

  it('扫码绑定新设备成功（mobileCp.changed 推送新设备）时自动收起二维码并提示成功', async () => {
    const { fake, r } = mount({ state: on });
    fireEvent.click(await r.findByTestId('mobile-pair-button'));
    expect(await r.findByTestId('mobile-pairing-qr')).toBeTruthy();

    await fake.emit('mobileCp.changed', { ...on, pairingOpen: false, devices: [phone] });
    await waitFor(() => expect(r.queryByTestId('mobile-pairing')).toBeNull());
    const msg = await r.findByTestId('mobile-message');
    expect(msg.textContent).toContain('Pixel 8');
    expect(msg.textContent).toContain('绑定成功');
  });
});
