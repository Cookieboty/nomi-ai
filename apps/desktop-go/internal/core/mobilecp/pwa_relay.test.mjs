// 手机经可选中继连回电脑（pwa/relaylink.js + PhoneClient 的中继路径）的单元测试（没有 DOM）：
//   node --test apps/desktop-go/internal/core/mobilecp/pwa_relay.test.mjs
// 中继与电脑都是假的：fakeRelay 把手机这一侧的 socket 接到一个用 relaycrypto 实现的「电脑」上，
// 电脑按真实协议握手、认证 relay.auth、回 hello / relay.info。真实的中继 + 真实的电脑见 relay_e2e_test.go。
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { PROTOCOL, PhoneClient, cleanRelay, memoryStore, withCache } from './pwa/protocol.js';
import {
  ROLE_DESKTOP,
  ROLE_PHONE,
  derive,
  isHandshake,
  newHandshake,
  newRelayKey,
  newSession,
  parseHandshake,
} from './pwa/relaycrypto.js';
import { isRelayUrl, openRelaySocket } from './pwa/relaylink.js';

const b64url = (bytes) => Buffer.from(bytes).toString('base64url');
const enc = new TextEncoder();
const dec = new TextDecoder();
const flush = () => new Promise((r) => setTimeout(r, 0));

async function relayCred() {
  const key = newRelayKey();
  const { mailboxId, relayAuth } = await derive(key);
  return { key: b64url(key), keyBytes: key, mailbox: mailboxId, auth: relayAuth };
}

// fakeRelay：手机 dial 中继地址时给一个假的 socket；它把帧交给 desktop（用 relaycrypto 的电脑一侧）。
// opts.handlers：电脑上的方法；opts.token：电脑认的设备 token；opts.rejectAuth：中继认证失败（关掉连接）
function fakeRelay(cred, opts = {}) {
  const r = { dials: [], calls: [], sockets: [], desktopFrames: 0 };
  r.open = (url, protos) => {
    r.dials.push({ url, protos });
    const ws = {
      binaryType: 'blob',
      readyState: 0,
      onopen: null,
      onmessage: null,
      onclose: null,
      onerror: null,
      close() {
        if (ws.readyState === 3) return;
        ws.readyState = 3;
        setTimeout(() => ws.onclose && ws.onclose({}), 0);
      },
      send(frame) {
        assert.ok(frame instanceof Uint8Array, 'the phone only sends binary frames to the relay');
        chain = chain.then(() => desktopRecv(frame));
      },
    };
    r.sockets.push(ws);
    let chain = Promise.resolve();
    let session = null;
    let authed = false;
    const toPhone = (bytes) => {
      if (ws.readyState !== 1) return;
      const copy = bytes.slice().buffer;
      setTimeout(() => ws.readyState === 1 && ws.onmessage && ws.onmessage({ data: copy }), 0);
    };
    const reply = async (obj) => toPhone(await session.seal(enc.encode(JSON.stringify(obj))));
    r.push = (obj) => reply(obj);
    async function desktopRecv(frame) {
      if (isHandshake(frame)) {
        const hs = parseHandshake(frame);
        assert.equal(hs.role, ROLE_PHONE);
        const mine = newHandshake(ROLE_DESKTOP);
        session = await newSession({
          relayKey: cred.keyBytes,
          role: ROLE_DESKTOP,
          desktopSalt: mine.salt,
          phoneSalt: hs.salt,
          mailboxId: cred.mailbox,
        });
        toPhone(mine.frame);
        return;
      }
      r.desktopFrames++;
      const f = JSON.parse(dec.decode(await session.open(frame)));
      r.calls.push(f.method);
      if (!authed) {
        if (f.method !== 'relay.auth' || f.params.token !== (opts.token || 'tok')) {
          await reply({ v: 1, id: f.id, error: { code: 'UNAUTHORIZED', message: 'nope' } });
          return;
        }
        authed = true;
        await reply({ v: 1, id: f.id, result: { ok: true } });
        return;
      }
      const h = (opts.handlers || {})[f.method];
      if (!h) {
        await reply({ v: 1, id: f.id, error: { code: 'NOT_FOUND', message: f.method } });
        return;
      }
      await reply({ v: 1, id: f.id, result: await h(f.params) });
    }
    setTimeout(() => {
      if (opts.rejectAuth) {
        ws.readyState = 3;
        if (ws.onerror) ws.onerror({});
        if (ws.onclose) ws.onclose({});
        return;
      }
      ws.readyState = 1;
      if (ws.onopen) ws.onopen({});
    }, 0);
    return ws;
  };
  return r;
}

// 直连永远连不上的 socket（电脑不在这个网络里）
function deadDirect(dials) {
  return (url) => {
    dials.push(url);
    const ws = {
      onopen: null,
      onclose: null,
      onerror: null,
      onmessage: null,
      close() {},
      send() {},
    };
    setTimeout(() => ws.onerror && ws.onerror({}), 0);
    return ws;
  };
}

test('isRelayUrl / cleanRelay：只认 wss://（ws:// 只给回环）；凭据格式不对就当没有', async () => {
  assert.ok(isRelayUrl('wss://relay.example.com'));
  assert.ok(isRelayUrl('wss://relay.example.com:8443/nomi'));
  assert.ok(isRelayUrl('ws://127.0.0.1:47910'));
  assert.ok(!isRelayUrl('ws://relay.example.com'));
  assert.ok(!isRelayUrl('https://relay.example.com'));
  assert.ok(!isRelayUrl('wss://u:p@relay.example.com'));
  const cred = await relayCred();
  assert.deepEqual(cleanRelay({ key: cred.key, mailbox: cred.mailbox }), {
    key: cred.key,
    mailbox: cred.mailbox,
    url: '',
    access: '',
  });
  assert.equal(cleanRelay({ key: 'short', mailbox: cred.mailbox }), null);
  assert.equal(cleanRelay({ key: cred.key, mailbox: '' }), null);
  assert.equal(
    cleanRelay({ key: cred.key, mailbox: cred.mailbox, url: 'http://x', access: 'bad space' }).url,
    '',
  );
});

test('pair：配对结果里的中继凭据和 token 一起存（地址之后经 relay.info 拿）', async () => {
  const cred = await relayCred();
  const store = withCache(memoryStore(), memoryStore());
  const ws = (url, protos) => {
    const s = {
      protocol: PROTOCOL,
      onopen: null,
      onmessage: null,
      onclose: null,
      onerror: null,
      close() {},
      send(data) {
        const f = JSON.parse(data);
        const result = {
          token: 'tok',
          device: { id: 'dev1', name: 'Phone' },
          relay: { key: cred.key, mailbox: cred.mailbox },
        };
        setTimeout(() => s.onmessage({ data: JSON.stringify({ v: 1, id: f.id, result }) }), 0);
      },
    };
    assert.equal(url, 'wss://192.168.1.20:47800/');
    assert.deepEqual(protos, [PROTOCOL]);
    setTimeout(() => s.onopen({}), 0);
    return s;
  };
  const c = new PhoneClient({ store, wsFactory: ws, timeoutMs: 500 });
  c.configure({ host: '192.168.1.20', port: 47800, token: 'x' });
  await c.pair(
    { secret: 's', host: '192.168.1.20', port: 47800, hostname: '', tlsSpkiSha256: '' },
    { onOwnOrigin: true },
  );
  const saved = JSON.parse(store.get('nomi.mobilecp.v1')).conn;
  assert.deepEqual(saved.relay, { key: cred.key, mailbox: cred.mailbox, url: '', access: '' });
});

test('直连时 relay.info 记下中继地址与口令；中继关了就清掉地址（留着 key）', async () => {
  const cred = await relayCred();
  let info = {
    enabled: true,
    url: 'wss://relay.example.com',
    accessSecret: 'op',
    mailbox: cred.mailbox,
  };
  const store = withCache(memoryStore(), memoryStore());
  const ws = () => {
    const s = {
      protocol: PROTOCOL,
      onopen: null,
      onmessage: null,
      onclose: null,
      onerror: null,
      close() {},
      send(data) {
        const f = JSON.parse(data);
        const result =
          f.method === 'hello'
            ? { protocol: 1, deviceId: 'dev1', methods: { 'relay.info': { status: 'ready' } } }
            : info;
        setTimeout(() => s.onmessage({ data: JSON.stringify({ v: 1, id: f.id, result }) }), 0);
      },
    };
    setTimeout(() => s.onopen({}), 0);
    return s;
  };
  const c = new PhoneClient({ store, wsFactory: ws, timeoutMs: 500 });
  c.configure({
    host: '192.168.1.20',
    port: 47800,
    token: 'tok',
    deviceId: 'dev1',
    relay: { key: cred.key, mailbox: cred.mailbox },
  });
  await c.connect();
  assert.equal(c.state.via, 'direct');
  let saved = JSON.parse(store.get('nomi.mobilecp.v1')).conn.relay;
  assert.equal(saved.url, 'wss://relay.example.com');
  assert.equal(saved.access, 'op');
  info = { enabled: false };
  await c.connect();
  saved = JSON.parse(store.get('nomi.mobilecp.v1')).conn.relay;
  assert.equal(saved.url, '');
  assert.equal(saved.key, cred.key);
});

test('原地址连不上 → 经中继：握手、relay.auth、hello；之后的请求共用这一条中继连接', async () => {
  const cred = await relayCred();
  const relay = fakeRelay(cred, {
    handlers: {
      hello: () => ({ protocol: 1, deviceId: 'dev1', reachability: 'relay' }),
      'sessions.list': () => ({ sessions: [{ id: 'c:1', title: 'x', status: 'idle' }] }),
    },
  });
  const direct = [];
  const store = withCache(memoryStore(), memoryStore());
  const c = new PhoneClient({
    store,
    timeoutMs: 1000,
    wsFactory: (url, protos) =>
      url.startsWith('wss://relay.example.com') ? relay.open(url, protos) : deadDirect(direct)(url),
  });
  c.configure({
    host: '192.168.1.20',
    port: 47800,
    token: 'tok',
    deviceId: 'dev1',
    relay: {
      key: cred.key,
      mailbox: cred.mailbox,
      url: 'wss://relay.example.com/',
      access: 'op-1',
    },
  });
  const hello = await c.connect();
  assert.equal(hello.reachability, 'relay');
  assert.equal(c.state.site, 'ready');
  assert.equal(c.state.via, 'relay');
  assert.deepEqual(direct, ['wss://192.168.1.20:47800/']);
  assert.equal(relay.dials.length, 1);
  assert.equal(relay.dials[0].url, 'wss://relay.example.com/v1/mailbox/' + cred.mailbox);
  assert.deepEqual(relay.dials[0].protos, [
    'nomi-relay.v1',
    'nomi-relay-role.phone',
    'nomi-relay-auth.' + cred.auth,
    'nomi-relay-access.op-1',
  ]);
  // 中继看到的只是二进制密文；token 只在加密后的 relay.auth 里
  assert.deepEqual(relay.calls, ['relay.auth', 'hello']);
  const again = await c.openLink(c.conn.token);
  assert.equal(again, c.link, 'over the relay every request shares this.link');
  const list = await c.link.request('sessions.list');
  assert.equal(list.sessions.length, 1);
  assert.equal(relay.dials.length, 1);
  // 电脑主动推的事件帧照常进 _onFrame（解密后的文本）
  let got = null;
  c.link.pending.set('ev', { resolve: (v) => (got = v), reject() {}, timer: null });
  await relay.push({ v: 1, id: 'ev', result: { ok: 1 } });
  await new Promise((r) => setTimeout(r, 20));
  assert.deepEqual(got, { ok: 1 });
});

test('经中继发出的帧按调用顺序到达电脑（加密是异步的，counter 不能乱序）', async () => {
  const cred = await relayCred();
  const seen = [];
  const relay = fakeRelay(cred, {
    handlers: {
      hello: () => ({ protocol: 1, deviceId: 'dev1' }),
      echo: (p) => {
        seen.push(p.n);
        return p.n;
      },
    },
  });
  const c = new PhoneClient({
    store: withCache(memoryStore(), memoryStore()),
    timeoutMs: 2000,
    wsFactory: (url, protos) =>
      url.startsWith('wss://relay') ? relay.open(url, protos) : deadDirect([])(url),
  });
  c.configure({
    host: '10.0.0.9',
    port: 1,
    token: 'tok',
    relay: { key: cred.key, mailbox: cred.mailbox, url: 'wss://relay.example.com' },
  });
  await c.connect();
  const n = 40;
  const out = await Promise.all(
    Array.from({ length: n }, (_, i) => c.link.request('echo', { n: i })),
  );
  assert.deepEqual(
    out,
    Array.from({ length: n }, (_, i) => i),
  );
  assert.deepEqual(
    seen,
    Array.from({ length: n }, (_, i) => i),
  );
});

test('relay.auth 被拒 / 中继拒绝连接 / 没有中继地址：都是「连不上」，不会假装在线', async () => {
  const cred = await relayCred();
  for (const relayOpts of [{ token: 'other' }, { rejectAuth: true }]) {
    const relay = fakeRelay(cred, { ...relayOpts, handlers: { hello: () => ({ protocol: 1 }) } });
    const c = new PhoneClient({
      store: withCache(memoryStore(), memoryStore()),
      timeoutMs: 500,
      wsFactory: (url, protos) =>
        url.startsWith('wss://relay') ? relay.open(url, protos) : deadDirect([])(url),
    });
    c.configure({
      host: '10.0.0.9',
      port: 1,
      token: 'tok',
      relay: { key: cred.key, mailbox: cred.mailbox, url: 'wss://relay.example.com' },
    });
    await assert.rejects(() => c.connect());
    assert.equal(c.state.site, 'unreachable');
    assert.notEqual(c.route, 'relay');
  }
  // 存了 key 但没有地址（电脑没开中继）：不拨中继
  const relay = fakeRelay(cred);
  const c = new PhoneClient({
    store: withCache(memoryStore(), memoryStore()),
    timeoutMs: 500,
    wsFactory: (url, protos) =>
      url.startsWith('wss://relay') ? relay.open(url, protos) : deadDirect([])(url),
  });
  c.configure({
    host: '10.0.0.9',
    port: 1,
    token: 'tok',
    relay: { key: cred.key, mailbox: cred.mailbox },
  });
  await assert.rejects(() => c.connect());
  assert.equal(relay.dials.length, 0);
});

test('openRelaySocket：key 与邮箱对不上不拨号；收到篡改的帧丢掉、不交给上层', async () => {
  const cred = await relayCred();
  const other = await relayCred();
  let dialed = 0;
  const s = openRelaySocket({
    wsFactory: () => {
      dialed++;
      return {};
    },
    url: 'wss://relay.example.com',
    relayKey: cred.key,
    mailbox: other.mailbox,
    token: 'tok',
  });
  const closed = new Promise((r) => (s.onclose = r));
  await closed;
  assert.equal(dialed, 0);

  const relay = fakeRelay(cred, { handlers: { hello: () => ({ protocol: 1 }) } });
  const sock = openRelaySocket({
    wsFactory: (u, p) => relay.open(u, p),
    url: 'wss://relay.example.com',
    relayKey: cred.key,
    mailbox: cred.mailbox,
    token: 'tok',
  });
  const msgs = [];
  sock.onmessage = (ev) => msgs.push(ev.data);
  await new Promise((r) => (sock.onopen = r));
  assert.equal(sock.protocol, PROTOCOL);
  // 篡改：在中继那一侧翻一个字节
  const raw = relay.sockets[0];
  const bogus = new Uint8Array(40);
  bogus[0] = 1;
  raw.onmessage({ data: bogus.buffer });
  await flush();
  sock.send(JSON.stringify({ v: 1, id: '1', method: 'hello' }));
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(msgs.length, 1);
  assert.equal(JSON.parse(msgs[0]).id, '1');
  sock.close();
});
