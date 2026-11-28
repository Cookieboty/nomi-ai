// native-bridge.js 的单测：用 vm 在假的全局里加载（和外壳 WebView 里一样是普通脚本），外壳一侧用假的实现。
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const SRC = readFileSync(new URL('./native-bridge.js', import.meta.url), 'utf8');
const PIN = 'a'.repeat(64);
const KEY = 'nomi.mobilecp.v1';

function fakeLocal(init = {}) {
  const m = new Map(Object.entries(init));
  return {
    m,
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => m.set(k, String(v)),
    removeItem: (k) => m.delete(k),
  };
}

function load(globals) {
  const g = {
    URL,
    Map,
    Uint8Array,
    ArrayBuffer,
    TypeError,
    Error,
    JSON,
    String,
    btoa,
    atob,
    Object,
    ...globals,
  };
  g.globalThis = g;
  vm.runInNewContext(SRC, g);
  return g;
}

function iosShell(secure) {
  const posted = [];
  const local = fakeLocal({ [KEY]: 'stale', 'nomi.mobilecp.cache.x': 'c' });
  const g = load({
    webkit: {
      messageHandlers: { nomi: { postMessage: (m) => posted.push(JSON.parse(JSON.stringify(m))) } },
    },
    __nomiNativeInit: { platform: 'ios', secure },
    localStorage: local,
  });
  return { g, posted, local, n: g.nomiNative };
}

test('浏览器里不装：没有外壳入口就没有 window.nomiNative', () => {
  const g = load({ localStorage: fakeLocal() });
  assert.equal(g.nomiNative, undefined);
  assert.equal(typeof g.nomiCreateNativeBridge, 'function');
});

test('iOS：连接信息只进钥匙串，界面缓存留在 localStorage，注入的初值读完就删', () => {
  const { g, posted, local, n } = iosShell({ [KEY]: '{"v":1}', other: 'ignored' });
  assert.equal(n.platform, 'ios');
  assert.equal(g.__nomiNativeInit, undefined);
  assert.equal(n.store.get(KEY), '{"v":1}');
  assert.equal(local.m.has(KEY), false, 'localStorage 里残留的那一条被清掉');
  n.store.set(KEY, '{"v":1,"conn":{"token":"secret-token"}}');
  assert.deepEqual(posted.at(-1), {
    op: 'secure.set',
    key: KEY,
    value: '{"v":1,"conn":{"token":"secret-token"}}',
  });
  assert.equal(n.store.get(KEY), '{"v":1,"conn":{"token":"secret-token"}}');
  for (const v of local.m.values()) assert.ok(!v.includes('secret-token'));
  n.store.remove(KEY);
  assert.deepEqual(posted.at(-1), { op: 'secure.remove', key: KEY });
  assert.equal(n.store.get(KEY), null);
  // 别的键（不是连接信息）照常走 localStorage，不发给外壳
  const before = posted.length;
  n.store.set('nomi.other', '1');
  n.store.cacheSet('list', '[]');
  assert.equal(local.getItem('nomi.other'), '1');
  assert.equal(n.store.cacheGet('list'), '[]');
  assert.equal(n.store.cacheGet('x'), 'c');
  n.store.cacheRemove('x');
  assert.equal(n.store.cacheGet('x'), null);
  assert.equal(posted.length, before);
});

test('Android：初值同样在文档开始前注入，消息以 JSON 字符串交给 NomiAndroid.postMessage', () => {
  const posted = [];
  const g = load({
    NomiAndroid: { postMessage: (s) => posted.push(JSON.parse(s)) },
    __nomiNativeInit: { platform: 'android', secure: { [KEY]: 'x' } },
    localStorage: fakeLocal(),
  });
  assert.equal(g.nomiNative.platform, 'android');
  assert.equal(g.nomiNative.store.get(KEY), 'x');
  g.nomiNative.store.set(KEY, 'y');
  assert.deepEqual(posted, [{ op: 'secure.set', key: KEY, value: 'y' }]);
});

test('直连电脑必须是 wss 且带固定值；经中继（没有 meta）按系统证书', () => {
  const { posted, n } = iosShell({});
  assert.throws(() => n.wsFactory('wss://10.0.0.2:8443/', ['p'], { pin: '' }), /pin/);
  assert.throws(() => n.wsFactory('wss://10.0.0.2:8443/', ['p'], { pin: 'AB' }), /pin/);
  assert.throws(() => n.wsFactory('ws://10.0.0.2:8443/', ['p'], { pin: PIN }), /wss/);
  assert.throws(() => n.wsFactory('https://10.0.0.2/', []), /WebSocket/);
  assert.equal(posted.length, 0);
  n.wsFactory('wss://10.0.0.2:8443/', ['mobilecp.v1', 'nomi-token.t'], { pin: PIN });
  assert.deepEqual(posted.at(-1), {
    op: 'ws.open',
    id: 1,
    url: 'wss://10.0.0.2:8443/',
    protocols: ['mobilecp.v1', 'nomi-token.t'],
    pin: PIN,
  });
  n.wsFactory('wss://relay.example/v1/mailbox/m', ['nomi-relay.v1']);
  assert.equal(posted.at(-1).pin, null);
});

test('套接字：open / 文本与二进制帧 / close 与 WebSocket 的形状一致', () => {
  const { posted, n } = iosShell({});
  const ws = n.wsFactory('wss://relay.example/v1/mailbox/m', ['nomi-relay.v1']);
  ws.binaryType = 'arraybuffer';
  const seen = [];
  ws.onopen = () => seen.push('open');
  ws.onmessage = (e) => seen.push(e.data);
  ws.onclose = (e) => seen.push(`close:${e.code}`);
  assert.throws(() => ws.send('early'), /not open/);
  n._socket(1, 'open', { protocol: 'nomi-relay.v1' });
  assert.equal(ws.readyState, 1);
  assert.equal(ws.protocol, 'nomi-relay.v1');
  ws.send('hi');
  assert.deepEqual(posted.at(-1), { op: 'ws.send', id: 1, text: 'hi' });
  ws.send(new Uint8Array([0, 1, 2, 255]));
  assert.deepEqual(posted.at(-1), { op: 'ws.send', id: 1, b64: 'AAEC/w==' });
  n._socket(1, 'message', { text: '{"a":1}' });
  n._socket(1, 'message', { b64: 'AAEC/w==' });
  assert.equal(seen[1], '{"a":1}');
  assert.ok(
    seen[2] instanceof ArrayBuffer ||
      Object.prototype.toString.call(seen[2]) === '[object ArrayBuffer]',
  );
  assert.deepEqual([...new Uint8Array(seen[2])], [0, 1, 2, 255]);
  ws.close();
  assert.deepEqual(posted.at(-1), { op: 'ws.close', id: 1, code: 1000, reason: '' });
  assert.equal(ws.readyState, 2);
  n._socket(1, 'close', { code: 1000, wasClean: true });
  assert.equal(ws.readyState, 3);
  assert.deepEqual(seen.slice(0, 1).concat(seen.slice(3)), ['open', 'close:1000']);
  n._socket(1, 'message', { text: 'late' }); // 关掉之后的帧不再交出去
  assert.equal(seen.length, 4);
});

test('配对链接：只认 nomi-phone://pair，app.js 装好处理函数前到的先存着', () => {
  const { n } = iosShell({});
  const got = [];
  n._pairLink('https://evil.example/#pair=x');
  n._pairLink('nomi-phone://pair#abc');
  n.onPairLink = (h) => got.push(h);
  assert.deepEqual(got, ['nomi-phone://pair#abc']);
  n._pairLink('nomi-phone://pair#def');
  assert.deepEqual(got, ['nomi-phone://pair#abc', 'nomi-phone://pair#def']);
});
