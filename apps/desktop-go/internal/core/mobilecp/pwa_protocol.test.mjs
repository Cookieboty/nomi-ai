// protocol.js 的单元测试（没有 DOM）：node --test apps/desktop-go/internal/core/mobilecp/pwa_protocol.test.mjs
// 测试放在 pwa/ 之外：pwa/ 整个目录会被嵌进控制服务的静态文件（pwa.go），测试文件不该被服务出去。
// 用一个假的 WebSocket 对象（注入 wsFactory）模拟控制服务：配对、握手、水位补拉、断线。
import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  PROTOCOL,
  PhoneClient,
  RpcError,
  b64urlEncode,
  displayedStatus,
  parsePairLink,
  compactMessages,
  createHintTracker,
  memoryStore,
  withCache,
} from './pwa/protocol.js';

// FakeServer：每个连接一个 FakeWS；按 method 回帧。subscribe 之后可以用 push() 推事件。
function fakeServer() {
  const srv = {
    sockets: [],
    calls: [],
    handlers: {},
    clock: 1,
    open(url, protos) {
      const ws = {
        url,
        protocols: protos,
        readyState: 0,
        sent: [],
        onopen: null,
        onmessage: null,
        onclose: null,
        onerror: null,
        send(data) {
          const f = JSON.parse(data);
          srv.calls.push({ method: f.method, params: f.params });
          const h = srv.handlers[f.method];
          queueMicrotask(() => {
            if (ws.readyState !== 1) return;
            if (!h) return reply(ws, { id: f.id, error: { code: 'NOT_FOUND', message: f.method } });
            Promise.resolve(h(f.params, ws, f))
              .then((result) => reply(ws, { v: 1, id: f.id, result }))
              .catch((e) =>
                reply(ws, {
                  v: 1,
                  id: f.id,
                  error: { code: e.code || 'INTERNAL', message: e.message },
                }),
              );
          });
        },
        close() {
          ws.readyState = 3;
          queueMicrotask(() => queueMicrotask(() => ws.onclose && ws.onclose({})));
        },
        // 测试里：服务端主动断开
        drop() {
          ws.readyState = 3;
          queueMicrotask(() => ws.onclose && ws.onclose({}));
        },
        // push(event, data)：data 自己带 seq 就用它（和真实服务端一样，每帧都有 seq）；否则取假服务器的时钟
        push(event, data) {
          if (ws.readyState !== 1) return;
          const seq = data && data.seq ? data.seq : srv.clock++;
          queueMicrotask(() => {
            if (ws.readyState !== 1) return;
            if (ws.onmessage) {
              ws.onmessage({
                data: JSON.stringify({ v: 1, event, data: Object.assign({}, data, { seq }) }),
              });
            }
          });
        },
      };
      // 下一个任务里打开（和真实浏览器的时序一致）；onclose 也在下一轮补发
      srv.sockets.push(ws);
      setTimeout(() => {
        if (ws.readyState !== 0) return; // 打开前就被关了（超时 / 放弃）
        ws.readyState = 1;
        ws.protocol = PROTOCOL;
        if (ws.onopen) ws.onopen({});
      }, 0);
      return ws;
    },
  };
  function reply(ws, frame) {
    if (ws.readyState === 1 && ws.onmessage) ws.onmessage({ data: JSON.stringify(frame) });
  }
  return srv;
}

function pairedClient(srv) {
  const store = withCache(memoryStore(), memoryStore());
  const wsFactory = (_url, protos) => srv.open(_url, protos);
  const c = new PhoneClient({ store, wsFactory, timeoutMs: 500 });
  c.configure({
    host: '192.168.1.20',
    port: 47800,
    token: 'tok',
    deviceId: 'dev1',
    hostname: 'studio',
  });
  return c;
}

const flush = () => new Promise((r) => setTimeout(r, 0));

// 控制服务证书公钥的固定值（SPKI 的 SHA-256，小写 hex 64 位）——和 Go 侧 PairPayload.TLS.SPKISHA256 同一个值
const PIN = 'a'.repeat(64);

test('parsePairLink 读 nomi-phone://pair# 的 base64url JSON：来源是 https，载荷里的 tls.spkiSha256 被解析', () => {
  const payload = b64urlEncode(
    JSON.stringify({
      v: 1,
      host: '192.168.1.20',
      port: 47800,
      secret: 's3cret',
      hostname: 'studio',
      tls: { spkiSha256: PIN },
    }),
  );
  const p = parsePairLink('nomi-phone://pair#' + payload);
  assert.equal(p.host, '192.168.1.20');
  assert.equal(p.port, 47800);
  assert.equal(p.secret, 's3cret');
  assert.equal(p.tlsSpkiSha256, PIN);
  assert.equal(p.origin, 'https://192.168.1.20:47800');
  // 大写 / 带冒号的写法规范成小写 hex；不规范的值算没带（浏览器本来就固定不了，不能存一个错的值）
  const upper = parsePairLink(
    'nomi-phone://pair#' +
      b64urlEncode(
        JSON.stringify({
          host: '10.0.0.5',
          port: 47800,
          secret: 's',
          tls: { spkiSha256: PIN.toUpperCase() },
        }),
      ),
  );
  assert.equal(upper.tlsSpkiSha256, PIN);
  assert.equal(upper.origin, 'https://10.0.0.5:47800');
  const bad = parsePairLink(
    'nomi-phone://pair#' +
      b64urlEncode(
        JSON.stringify({ host: '10.0.0.5', port: 47800, secret: 's', tls: { spkiSha256: 'nope' } }),
      ),
  );
  assert.equal(bad.tlsSpkiSha256, '');
  // http:// 页面不是配对链接（控制服务只说 TLS）
  assert.equal(parsePairLink('http://192.168.1.20:47800/'), null);
  // 坏链接：报错但不回显链接内容
  try {
    parsePairLink('nomi-phone://pair#garbage!!');
    assert.fail('should throw');
  } catch (e) {
    assert.equal(e.code, 'BAD_PAIR_LINK');
    assert.ok(!String(e.message).includes('garbage'));
  }
  // 载荷里没带口令：报错也不回显载荷
  try {
    parsePairLink(
      'nomi-phone://pair#' + b64urlEncode(JSON.stringify({ host: '10.0.0.5', port: 1 })),
    );
    assert.fail('should throw');
  } catch (e) {
    assert.equal(e.code, 'BAD_PAIR_LINK');
    assert.ok(!String(e.message).includes('10.0.0.5'));
  }
});

test('parsePairLink 没有 tls 的旧载荷照样解析：固定值为空', () => {
  const p = parsePairLink(
    'nomi-phone://pair#' +
      b64urlEncode(JSON.stringify({ host: '192.168.1.20', port: 47800, secret: 's3cret' })),
  );
  assert.equal(p.origin, 'https://192.168.1.20:47800');
  assert.equal(p.tlsSpkiSha256, '');
});

test('pair：同源页面直接换凭据，只保存 token 与连接信息（含证书固定值，不含口令）', async () => {
  const srv = fakeServer();
  srv.handlers['hello'] = () => ({ protocol: 1, tls: { spkiSha256: PIN } });
  srv.handlers['pair.complete'] = (p) => {
    assert.equal(p.secret, 's3cret');
    return { protocol: 1, token: 'tok-new', device: { id: 'dev9', name: 'iPhone' } };
  };
  const store = withCache(memoryStore(), memoryStore());
  let dialed = [];
  const c = new PhoneClient({
    store,
    wsFactory: (u, p, meta) => {
      dialed.push(u);
      pins.push(meta && meta.pin);
      return srv.open(u, p);
    },
    timeoutMs: 500,
  });
  const pins = [];
  // 之前配过另一台电脑：配对拨的是链接里的地址，不是旧的那台（原生外壳里页面不在电脑上，也只能这样）
  c.configure({ host: '192.168.1.99', port: 47801, token: 'x' });
  // 带 tls 的链接：拨号走 wss，固定值随连接保存
  const parsed = parsePairLink(
    'nomi-phone://pair#' +
      b64urlEncode(
        JSON.stringify({
          host: '192.168.1.20',
          port: 47800,
          secret: 's3cret',
          tls: { spkiSha256: PIN },
        }),
      ),
  );
  const res = await c.pair(parsed, { onOwnOrigin: true });
  assert.equal(res.token, 'tok-new');
  assert.equal(res.tlsPin, PIN);
  assert.deepEqual(dialed, ['wss://192.168.1.20:47800/']);
  // 原生外壳按 wsFactory 的第三个参数做证书固定：配对时就是载荷里的固定值
  assert.deepEqual(pins, [PIN]);
  const saved = JSON.parse(store.get('nomi.mobilecp.v1'));
  assert.deepEqual(
    Object.keys(saved.conn).sort(),
    [
      'deviceId',
      'deviceName',
      'host',
      'hostname',
      'pairedAt',
      'port',
      'relay',
      'tlsPin',
      'token',
    ].sort(),
  );
  assert.equal(saved.conn.relay, null); // 这台电脑没给中继凭据
  assert.equal(saved.conn.tlsPin, PIN);
  assert.equal(c.savedPin(), PIN);
  assert.ok(!JSON.stringify(saved).includes('s3cret'), 'pairing secret must not be stored');
  // 重新载入是从存储里读回同一个固定值
  const c2 = new PhoneClient({ store, wsFactory: (u, p) => srv.open(u, p), timeoutMs: 500 });
  assert.equal(c2.load().tlsPin, PIN);
  assert.equal(c2.origin(), 'https://192.168.1.20:47800');
  assert.equal(c2.wsURL(), 'wss://192.168.1.20:47800/');
  // 之后的直连带保存的固定值
  await c.connect();
  assert.deepEqual(pins, [PIN, PIN]);
  c.closeLink();
  // 不在控制服务自己的来源上：不连，交给调用方去那个 https 来源
  const r2 = await c.pair(parsed, { onOwnOrigin: false });
  assert.equal(r2.redirect, 'https://192.168.1.20:47800');
});

test('pair：载荷没有 tls 的旧链接照样能配（固定值先空着，连上后 hello 里再对上）', async () => {
  const srv = fakeServer();
  srv.handlers['hello'] = () => ({ protocol: 1, deviceId: 'dev9', tls: { spkiSha256: PIN } });
  srv.handlers['pair.complete'] = () => ({
    protocol: 1,
    token: 'tok-new',
    device: { id: 'dev9', name: 'iPhone' },
  });
  const store = withCache(memoryStore(), memoryStore());
  const c = new PhoneClient({ store, wsFactory: (u, p) => srv.open(u, p), timeoutMs: 500 });
  c.configure({ host: '192.168.1.20', port: 47800, token: 'x' });
  const parsed = parsePairLink(
    'nomi-phone://pair#' +
      b64urlEncode(JSON.stringify({ host: '192.168.1.20', port: 47800, secret: 's3cret' })),
  );
  assert.equal(parsed.tlsSpkiSha256, '');
  const res = await c.pair(parsed, { onOwnOrigin: true });
  assert.equal(res.tlsPin, '');
  assert.equal(JSON.parse(store.get('nomi.mobilecp.v1')).conn.tlsPin, '');
  // 用新 token 连上：hello 里的固定值与「空」不算不一致，也不悄悄补写进保存的连接信息
  await c.connect();
  assert.equal(c.pinMismatch, null);
  assert.equal(c.savedPin(), '');
});

test('connect：拨号走 wss；hello 的固定值与保存的不一致时只报告，不悄悄改写', async () => {
  const srv = fakeServer();
  srv.handlers['hello'] = () => ({
    protocol: 1,
    deviceId: 'dev1',
    tls: { spkiSha256: 'b'.repeat(64) },
  });
  const dialed = [];
  const store = withCache(memoryStore(), memoryStore());
  const c = new PhoneClient({
    store,
    wsFactory: (u, p) => {
      dialed.push(u);
      return srv.open(u, p);
    },
    timeoutMs: 500,
  });
  c.configure({ host: '192.168.1.20', port: 47800, token: 'tok', tlsPin: PIN });
  assert.equal(c.origin(), 'https://192.168.1.20:47800');
  assert.equal(c.wsURL(), 'wss://192.168.1.20:47800/');
  await c.connect();
  assert.deepEqual(dialed, ['wss://192.168.1.20:47800/']);
  // 不一致：保存的还是原来的固定值（不跟着 hello 改写），由界面提示重新配对
  assert.deepEqual(c.pinMismatch, { saved: PIN, reported: 'b'.repeat(64) });
  assert.equal(c.savedPin(), PIN);
  assert.equal(JSON.parse(store.get('nomi.mobilecp.v1')).conn.tlsPin, PIN);
});

test('connect：hello 的固定值与保存的一致（或两边有一边没有）不算不一致', async () => {
  for (const [saved, reported, mismatch] of [
    [PIN, PIN, false],
    [PIN, undefined, false],
    ['', PIN, false],
  ]) {
    const srv = fakeServer();
    srv.handlers['hello'] = () => ({
      protocol: 1,
      deviceId: 'dev1',
      tls: reported ? { spkiSha256: reported } : undefined,
    });
    const c = new PhoneClient({
      store: withCache(memoryStore(), memoryStore()),
      wsFactory: (u, p) => srv.open(u, p),
      timeoutMs: 500,
    });
    c.configure({ host: '192.168.1.20', port: 47800, token: 'tok', tlsPin: saved });
    await c.connect();
    assert.equal(!!c.pinMismatch, mismatch, `saved=${saved} reported=${reported}`);
  }
});

// ---- 局域网发现（discover / adoptDiscovery）----
// 只有原地址连不上时才去发现；候选的 pin 必须与保存的固定值一样，hello 里的固定值也要一样才算数。

/** 只让 cands 里的 host:port 能连上（别的地址拨号就 onerror / onclose，模拟电脑换了 IP）；hello 回广告里的 pin */
function lanServer(cands) {
  const srv = fakeServer();
  const open = srv.open;
  const factory = (url, protos) => {
    const m = /^wss:\/\/([^:/]+):(\d+)\/$/.exec(url);
    const cand = m && cands.find((c) => c.host === m[1] && c.port === Number(m[2]));
    if (!cand) {
      // 不可达：浏览器里先 onerror 再 onclose，拿不到状态码
      const dead = {
        readyState: 0,
        send() {},
        close() {
          dead.readyState = 3;
        },
        onopen: null,
        onmessage: null,
        onclose: null,
        onerror: null,
      };
      setTimeout(() => {
        if (dead.readyState !== 0) return;
        dead.readyState = 3;
        if (dead.onerror) dead.onerror({});
        if (dead.onclose) dead.onclose({});
      }, 0);
      return dead;
    }
    srv.handlers['hello'] = () => ({
      protocol: 1,
      deviceId: 'dev1',
      tls: { spkiSha256: cand.pin },
    });
    return open(url, protos);
  };
  return { srv, factory };
}

function discoveryClient(lan, { discover, conn }) {
  const store = withCache(memoryStore(), memoryStore());
  const dialed = [];
  const c = new PhoneClient({
    store,
    wsFactory: (u, p) => {
      dialed.push(u);
      return lan.factory(u, p);
    },
    discover,
    timeoutMs: 500,
  });
  c.configure(
    Object.assign({ host: '192.168.1.20', port: 47800, token: 'tok', deviceId: 'dev1' }, conn),
  );
  return { c, store, dialed };
}

test('discover：默认是空操作（浏览器浏览不了 mDNS）；原地址连不上时就报「连不上」', async () => {
  let dials = 0;
  const c = new PhoneClient({
    store: withCache(memoryStore(), memoryStore()),
    wsFactory: () => {
      dials++;
      throw new Error('no network');
    },
    timeoutMs: 500,
  });
  assert.equal(typeof c.discover, 'function');
  assert.deepEqual(await c.discover(), []);
  c.configure({ host: '192.168.1.20', port: 47800, token: 'tok', tlsPin: PIN });
  await assert.rejects(c.connect(), (e) => e.code === 'UNREACHABLE');
  assert.equal(dials, 1, '没有发现就没有第二次拨号');
  assert.equal(c.state.reason, 'unreachable');
  assert.equal(c.discovered, null);
});

test('discover：原地址连不上，发现到 pin 对得上的候选：换地址连上，保存新的 host/port', async () => {
  const cand = { host: '192.168.1.77', port: 47901, pin: PIN, instance: 'studio' };
  const lan = lanServer([cand]);
  let calls = 0;
  const { c, store, dialed } = discoveryClient(lan, {
    conn: { tlsPin: PIN },
    discover: async () => {
      calls++;
      assert.equal(c.conn.host, '192.168.1.20');
      return [cand];
    },
  });
  // 地址变了：原来的 host/port 上没人
  const before = JSON.parse(store.get('nomi.mobilecp.v1')).conn;
  assert.equal(before.host, '192.168.1.20');
  const hello = await c.connect();
  assert.equal(hello.deviceId, 'dev1');
  assert.equal(c.state.site, 'ready');
  assert.equal(c.online, true);
  assert.equal(calls, 1);
  assert.deepEqual(c.discovered, { host: '192.168.1.77', port: 47901, via: 'mdns' });
  // 新地址写回存储，其余字段（token / 固定值 / 设备名）不动
  const saved = JSON.parse(store.get('nomi.mobilecp.v1')).conn;
  assert.deepEqual(saved, Object.assign({}, before, { host: '192.168.1.77', port: 47901 }));
  assert.equal(c.origin(), 'https://192.168.1.77:47901');
  assert.equal(dialed[0], 'wss://192.168.1.20:47800/');
  assert.ok(dialed.length >= 2);
  assert.equal(dialed[dialed.length - 1], 'wss://192.168.1.77:47901/');
  assert.equal(c.pinMismatch, null);
});

test('discover：pin 不一样的候选不试；全都不行就报「连不上」，保存的地址不变', async () => {
  const other = { host: '192.168.1.99', port: 47902, pin: 'b'.repeat(64) };
  const dead = { host: '192.168.1.88', port: 47903, pin: PIN }; // 固定值对，但连不上
  const lan = lanServer([other]);
  const { c, store, dialed } = discoveryClient(lan, {
    conn: { tlsPin: PIN },
    discover: async () => [
      other,
      dead,
      { host: '', port: 1, pin: PIN },
      { host: 'x', port: 0, pin: PIN },
    ],
  });
  const before = store.get('nomi.mobilecp.v1');
  await assert.rejects(c.connect(), (e) => e.code !== 'PIN_MISMATCH');
  assert.equal(c.state.reason, 'unreachable');
  assert.equal(c.discovered, null);
  assert.ok(!dialed.includes('wss://192.168.1.99:47902/'), 'pin 不一样的候选根本不该拨');
  assert.ok(!dialed.some((u) => u.includes('192.168.1.99')));
  assert.ok(dialed.includes('wss://192.168.1.88:47903/'), 'pin 对得上的候选要试一次');
  assert.equal(store.get('nomi.mobilecp.v1'), before, '没连上就不改保存的连接信息');
});

test('discover：钉住的候选握手后 hello 的固定值不对 → pinMismatch，不保存新地址', async () => {
  // 广告里写着我们的 pin，但那台电脑实际报的是另一把：adoptDiscovery 读到 hello 才发现
  const liar = { host: '192.168.1.66', port: 47904, pin: PIN };
  const srv = fakeServer();
  srv.handlers.hello = () => ({
    protocol: 1,
    deviceId: 'dev9',
    tls: { spkiSha256: 'c'.repeat(64) },
  });
  const store = withCache(memoryStore(), memoryStore());
  // 原地址（192.168.1.20）拨不通
  const lanFail = () => {
    throw new Error('ECONNREFUSED');
  };
  const c = new PhoneClient({
    store,
    wsFactory: (u, p) => (u.includes('192.168.1.66') ? srv.open(u, p) : lanFail()),
    discover: async () => [liar],
    timeoutMs: 500,
  });
  c.configure({ host: '192.168.1.20', port: 47800, token: 'tok', deviceId: 'dev1', tlsPin: PIN });
  const before = store.get('nomi.mobilecp.v1');
  let err = null;
  try {
    await c.connect();
  } catch (e) {
    err = e;
  }
  assert.ok(err instanceof RpcError);
  assert.equal(err.code, 'PIN_MISMATCH');
  assert.deepEqual(err.pinMismatch, { saved: PIN, reported: 'c'.repeat(64) });
  assert.equal(err.found, true);
  assert.equal(c.state.site, 'unreachable');
  assert.equal(c.state.reason, 'pinMismatch');
  // 保存的连接信息一个字节都不改：还是原来的地址与固定值
  assert.equal(store.get('nomi.mobilecp.v1'), before);
  assert.deepEqual([c.conn.host, c.conn.port, c.conn.tlsPin], ['192.168.1.20', 47800, PIN]);
  assert.equal(c.discovered, null);
  await flush();
  assert.equal(srv.sockets[0].readyState, 3, '对不上的连接要关掉');
});

test('discover：未配对（没有 token）或没有固定值的手机，发现永远不用', async () => {
  // [保存的连接信息（null = 没配过对 / 已被撤销）, 手机算不算已配对]
  for (const [conn, paired] of [
    [null, false],
    [{ tlsPin: PIN }, false], // 只有固定值、没有 token：configure 当成没配对
    [{ token: 'tok', tlsPin: '' }, true], // 旧链接配的对，没固定值
    [{ token: 'tok' }, true],
  ]) {
    const lan = lanServer([]);
    let calls = 0;
    const store = withCache(memoryStore(), memoryStore());
    const c = new PhoneClient({
      store,
      wsFactory: (u, p) => lan.factory(u, p),
      discover: async () => {
        calls++;
        return [{ host: '192.168.1.77', port: 47901, pin: PIN }];
      },
      timeoutMs: 500,
    });
    if (conn) c.configure(Object.assign({ host: '192.168.1.20', port: 47800 }, conn));
    if (!paired) {
      await assert.rejects(c.connect(), (e) => e.code === 'UNPAIRED');
    } else {
      // 连不上（假服务器那边回了 CLOSED / DISCONNECTED 也算），但不是因为发现
      await assert.rejects(c.connect(), (e) => e instanceof RpcError && e.code !== 'PIN_MISMATCH');
    }
    assert.equal(calls, 0, `conn=${JSON.stringify(conn)} 不该调用 discover`);
    assert.equal(c.discovered, null);
    assert.equal(await c.adoptDiscovery(), null);
    assert.equal(calls, 0);
  }
});

test('discover：原地址就连得上时不发现', async () => {
  const cand = { host: '192.168.1.77', port: 47901, pin: PIN };
  const lan = lanServer([cand]);
  let calls = 0;
  const { c, dialed } = discoveryClient(lan, {
    conn: { tlsPin: PIN, host: '192.168.1.77', port: 47901 },
    discover: async () => {
      calls++;
      return [cand];
    },
  });
  await c.connect();
  assert.equal(calls, 0);
  assert.deepEqual(dialed, ['wss://192.168.1.77:47901/']);
  assert.equal(c.discovered, null);
});

test('connect：握手 hello 之后才是在线；订阅带 after 水位，replay 去重并补历史', async () => {
  const srv = fakeServer();
  srv.handlers.hello = () => ({ protocol: 1, deviceId: 'dev1', hostname: 'studio', methods: {} });
  srv.handlers['sessions.subscribe'] = (p) => {
    assert.equal(p.after, undefined); // 第一次没有水位
    return {
      session: { id: 'c:1', title: 'T', status: 'running' },
      watermark: 5,
      approvals: [],
      replay: [
        {
          type: 'session.message',
          sessionId: 'c:1',
          seq: 6,
          message: { id: 'm1', role: 'assistant', text: 'hel', partial: true },
        },
        {
          type: 'session.message',
          sessionId: 'c:1',
          seq: 7,
          message: { id: 'm1', role: 'assistant', text: 'hello', partial: true },
        },
      ],
    };
  };
  srv.handlers['sessions.history'] = () => ({
    session: { id: 'c:1', title: 'T', status: 'running' },
    events: [{ id: 'm0', role: 'user', text: 'hi' }],
    approvals: [],
    watermark: 7,
  });
  const c = pairedClient(srv);
  const hello = await c.connect();
  assert.equal(hello.hostname, 'studio');
  assert.equal(c.online, true);
  await c.openStream('c:1');
  const st = c.streams.get('c:1');
  assert.equal(st.watermark, 7);
  assert.equal(st.messages.length, 2);
  assert.equal(st.messages[1].text, 'hello');
  assert.equal(c.isLive('c:1'), true);
  // 新事件：seq 更大就并进来；同一个 id 原位更新。线上每帧都带 seq（见 sessions.go 的 SubscribeResult），
  // 没带 seq 的帧不算新事件、水位不动。
  st.c.ws.push('session.message', {
    sessionId: 'c:1',
    seq: 8,
    message: { id: 'm1', role: 'assistant', text: 'hello world', partial: true },
  });
  await flush();
  assert.equal(st.messages.length, 2);
  assert.equal(st.messages[1].text, 'hello world');
  assert.equal(st.watermark, 8);
  assert.equal(c.isLive('c:1'), true);
  // 缓存里是 last-known 的转录与水位（断线后只读）
  const cached = c.cachedTranscript('c:1');
  assert.equal(cached.watermark, 8);
  assert.equal(cached.messages.length, 2);
});

test('断线：立刻不在线、不假装在跑；重连订阅带 after 水位补上错过的事件', async () => {
  const srv = fakeServer();
  srv.handlers.hello = () => ({ protocol: 1, deviceId: 'dev1' });
  let subCalls = 0;
  let historyCalls = 0;
  srv.handlers['sessions.subscribe'] = (p) => {
    subCalls++;
    if (subCalls === 1) {
      assert.equal(p.after, undefined); // 第一次订阅没有水位
      return {
        session: { id: 'c:1', title: 'T', status: 'running' },
        watermark: 10,
        approvals: [],
        replay: [],
      };
    }
    assert.equal(p.after, 12); // 断线前处理到 12（11、12 是断线前就到的事件）
    return {
      session: { id: 'c:1', title: 'T', status: 'running' },
      watermark: 14,
      approvals: [],
      replay: [
        {
          type: 'session.message',
          sessionId: 'c:1',
          seq: 13,
          message: { id: 'm2', role: 'assistant', text: 'missed' },
        },
        {
          type: 'session.approval',
          sessionId: 'c:1',
          seq: 14,
          approval: { id: 'a1', kind: 'tool', summary: 'rm -rf build', toolName: 'Bash' },
        },
      ],
    };
  };
  // 第一次的 history 与当时的水位一致（10）；重连之后会话按协议不再拉 history，水位只来自 replay
  srv.handlers['sessions.history'] = () => ({
    session: { id: 'c:1' },
    events: [],
    approvals: [],
    watermark: ++historyCalls === 1 ? 10 : 14,
  });
  const c = pairedClient(srv);
  await c.connect();
  await c.openStream('c:1');
  const st = c.streams.get('c:1');
  assert.equal(st.watermark, 10);
  st.c.ws.push('session.message', {
    sessionId: 'c:1',
    seq: 11,
    message: { id: 'm1', role: 'assistant', text: 'half', partial: true },
  });
  await flush();
  // 断线前最后一次推进水位的是一个「还在跑」的事件（下一句已经发出去了）
  st.c.ws.push('session.update', {
    sessionId: 'c:1',
    seq: 12,
    id: 'c:1',
    title: 'T',
    status: 'running',
  });
  await flush();
  assert.equal(st.watermark, 12);
  assert.equal(c.isLive('c:1'), true);
  assert.equal(c.displayedStatus(st.summary), 'running');

  // 浏览器掐断 WebSocket（切后台）
  st.c.ws.drop();
  await flush();
  assert.equal(st.active, false);
  assert.equal(c.isLive('c:1'), false);
  assert.notEqual(c.displayedStatus(st.summary), 'running', '断线时 running 不能显示成还在跑');
  assert.equal(c.displayedStatus(st.summary), 'idle');

  // 退避重连（1s）之后把错过的事件补上
  await new Promise((r) => setTimeout(r, 1200));
  assert.equal(subCalls, 2, '断线后应该按 after 重新订阅一次');
  assert.equal(historyCalls, 1, '重连只走 subscribe，不重新拉 history');
  assert.equal(st.watermark, 14);
  assert.equal(st.active, true);
  assert.ok(st.messages.some((m) => m.text === 'missed'));
  assert.equal(st.approvals.length, 1);
  // 补回来的那张批准卡还没处理：在线时如实显示「等你批准」，不是还在跑
  assert.equal(c.displayedStatus(st.summary), 'waitingApproval');

  // 自己断（返回列表）：不再重连（主连接 + 被掐的流连接 + 重连的流连接）
  // 主连接 + 会话连接；断线后重连的会话连接用的是主连接，不会再多开一条
  assert.equal(srv.sockets.length, 2);
  c.closeStream('c:1');
  assert.equal(st.active, false);
  await new Promise((r) => setTimeout(r, 1200));
  assert.equal(srv.sockets.length, 2, '自己断开后不再重连');
  assert.equal(subCalls, 2, '自己断开后不再订阅');
  for (const sock of srv.sockets.slice(1)) assert.equal(sock.readyState, 3, '会话连接都应该被关掉');
});

test('approve / reject：按协议发对应方法', async () => {
  const srv = fakeServer();
  srv.handlers.hello = () => ({ protocol: 1, deviceId: 'dev1' });
  srv.handlers['sessions.subscribe'] = () => ({
    session: { id: 'c:1' },
    watermark: 1,
    approvals: [],
    replay: [],
  });
  srv.handlers['sessions.history'] = () => ({ events: [], approvals: [], watermark: 1 });
  srv.handlers['sessions.approve'] = (p) => ({
    sessionId: p.sessionId,
    approvalId: p.approvalId,
    decision: 'allow',
  });
  srv.handlers['sessions.reject'] = (p) => ({
    sessionId: p.sessionId,
    approvalId: p.approvalId,
    decision: 'reject',
  });
  const c = pairedClient(srv);
  await c.connect();
  const st = await c.openStream('c:1');
  await st.c.request('sessions.approve', { sessionId: 'c:1', approvalId: 'a1' });
  await st.c.request('sessions.reject', { sessionId: 'c:1', approvalId: 'a2' });
  const methods = srv.calls.map((x) => x.method);
  assert.ok(methods.includes('sessions.approve') && methods.includes('sessions.reject'));
});

test('displayedStatus / compactMessages：离线与截断', () => {
  assert.equal(displayedStatus({ status: 'running' }, { online: false }), 'idle');
  assert.equal(
    displayedStatus({ status: 'waitingApproval' }, { online: false }),
    'waitingApproval',
  );
  assert.equal(displayedStatus({ status: 'running' }, { online: true, live: false }), 'idle');
  assert.equal(displayedStatus({ status: 'running' }, { online: true, live: true }), 'running');
  const many = Array.from({ length: 10 }, (_, i) => ({ id: 'm' + i }));
  const kept = compactMessages(many, 4);
  assert.equal(kept.length, 4);
  assert.equal(kept[0]._trim, true);
});

test('撤销自己：清掉凭据', async () => {
  const srv = fakeServer();
  srv.handlers.hello = () => ({ protocol: 1, deviceId: 'dev1' });
  srv.handlers['devices.list'] = () => ({ devices: [{ id: 'dev1', name: 'iPhone' }] });
  // 协议上撤销只回 revoked（self 是服务端内部的判断），之后服务端断开这条连接
  srv.handlers['devices.revoke'] = () => {
    setTimeout(() => srv.sockets[0].drop(), 0);
    return { revoked: true };
  };
  const c = pairedClient(srv);
  await c.connect();
  await c.listDevices();
  const r = await c.revokeDevice('dev1');
  assert.equal(r.self, true);
  assert.equal(c.conn, null);
  assert.equal(c.store.get('nomi.mobilecp.v1'), null);
  assert.equal(c.state.site, 'unpaired');
  assert.ok(RpcError);
});

// 手机只能撤掉自己：别的设备的 id 服务端回 FORBIDDEN，客户端不因此清掉本机凭据。
// （手机页面上别的设备根本没有「撤销」按钮，见 pwa/app.js 的 renderDevices；这里只钉住协议一侧。）
test('撤销别的设备：服务端 FORBIDDEN，本机凭据与状态不变', async () => {
  const srv = fakeServer();
  srv.handlers.hello = () => ({ protocol: 1, deviceId: 'dev1' });
  srv.handlers['devices.list'] = () => ({
    devices: [
      { id: 'dev1', name: 'iPhone' },
      { id: 'dev2', name: 'iPad' },
    ],
  });
  // 服务端的撤销范围：只接受本机自己的 id，别的（存在的或不存在的一样）回 FORBIDDEN
  srv.handlers['devices.revoke'] = (p) =>
    p.id === 'dev1'
      ? { revoked: true }
      : Promise.reject(new RpcError('FORBIDDEN', 'a device can only revoke itself'));
  const c = pairedClient(srv);
  await c.connect();
  await c.listDevices();
  let err = null;
  try {
    await c.revokeDevice('dev2');
  } catch (e) {
    err = e;
  }
  assert.ok(err instanceof RpcError, '撤销别的设备应该报错');
  assert.equal(err.code, 'FORBIDDEN');
  assert.ok(c.conn, '本机凭据还在');
  assert.equal(c.store.get('nomi.mobilecp.v1') !== null, true);
  assert.equal(c.state.site, 'ready');
  // 自己仍然可以撤
  const r = await c.revokeDevice('dev1');
  assert.equal(r.self, true);
  assert.equal(c.conn, null);
});

// ---- 页内提示（不是系统通知）----
// createHintTracker 是纯函数：事件 data 的形状与线上一样（见 sessions.go 的 liveHub.append：
// session.approval 的字段是平的，session.update 就是 SessionSummary，session.error 带 message）。

const live = (type, extra) =>
  Object.assign({ id: 'c:1', type, seq: 1, active: true, online: true }, extra || {});

test('hint：即使不在那条会话里，订阅着的会话开始等批准也出提示（一次等待只出一次）', () => {
  const h = createHintTracker();
  h.sync('c:1', { id: 'c:1', status: 'running' });
  const hit = h.feed(live('session.approval'), {
    id: 'a1',
    kind: 'tool',
    toolName: 'Bash',
    summary: 'rm -rf build',
  });
  assert.equal(hit.kind, 'approval');
  assert.equal(hit.sessionId, 'c:1');
  assert.equal(hit.approvalId, 'a1');
  assert.match(hit.text, /Bash/);
  // 同一张卡再来一次（重复帧 / 一样的 update）：不重复提示
  assert.equal(h.feed(live('session.approval'), { id: 'a1', kind: 'tool' }), null);
  assert.equal(
    h.feed(live('session.update'), { id: 'c:1', status: 'waitingApproval', pendingApprovals: 1 }),
    null,
  );
  // 第二张卡（还没处理完第一张时又来了）：再提示一次
  const second = h.feed(live('session.approval'), { id: 'a2', kind: 'tool', toolName: 'Edit' });
  assert.equal(second && second.approvalId, 'a2');
  // 计划卡：手机不能批准，文案指向电脑
  h.sync('c:1', { id: 'c:1', status: 'running' });
  const plan = h.feed(live('session.approval'), { id: 'p1', kind: 'plan', summary: '计划' });
  assert.equal(plan.kind, 'approval');
  assert.match(plan.text, /电脑/);
});

test('hint：只有 session.update 说等批准时也提示；电脑那边处理完再等，会重新提示', () => {
  const h = createHintTracker();
  h.sync('c:1', { id: 'c:1', status: 'running' });
  const hit = h.feed(live('session.update'), { id: 'c:1', status: 'waitingApproval' });
  assert.equal(hit.kind, 'approval');
  // 批准结果（allow）不改状态：下一次 running → waitingApproval 才再报
  assert.equal(
    h.feed(live('session.approvalResolved'), { approvalId: 'a1', decision: 'allow' }),
    null,
  );
  assert.equal(h.feed(live('session.update'), { id: 'c:1', status: 'running' }), null);
  const again = h.feed(live('session.update'), { id: 'c:1', status: 'waitingApproval' });
  assert.equal(again.kind, 'approval');
});

test('hint：一轮跑完（running → idle）出「这一轮结束了」，从 idle 开始跑不出提示', () => {
  const h = createHintTracker();
  h.sync('c:1', { id: 'c:1', title: '改登录', status: 'running' });
  const done = h.feed(live('session.update'), { id: 'c:1', title: '改登录', status: 'idle' });
  assert.equal(done.kind, 'turnDone');
  assert.match(done.text, /改登录/);
  // 同一条 idle 再来一次：不重复
  assert.equal(
    h.feed(live('session.update'), { id: 'c:1', title: '改登录', status: 'idle' }),
    null,
  );
  // idle → running（用户自己在电脑上发了一轮）：不提示「开始了」
  assert.equal(h.feed(live('session.update'), { id: 'c:1', status: 'running' }), null);
  // 手机自己点发送引起的一轮：结束时照报
  h.noteUserTurn('c:1');
  h.sync('c:1', { id: 'c:1', status: 'running' });
  assert.equal(h.feed(live('session.update'), { id: 'c:1', status: 'idle' }).kind, 'turnDone');
  // 等批准时被打断回 idle：也算这一轮结束
  h.sync('c:1', { id: 'c:1', status: 'waitingApproval' });
  assert.equal(h.feed(live('session.update'), { id: 'c:1', status: 'idle' }).kind, 'turnDone');
  // 从错误状态起来不算结束
  h.sync('c:1', { id: 'c:1', status: 'error' });
  assert.equal(h.feed(live('session.update'), { id: 'c:1', status: 'idle' }), null);
});

test('hint：出错出提示；用户自己发的消息不是「结束」', () => {
  const h = createHintTracker();
  h.sync('c:1', { id: 'c:1', status: 'running' });
  assert.equal(h.feed(live('session.message'), { message: { role: 'user', text: 'hi' } }), null);
  assert.equal(
    h.feed(live('session.message'), { message: { role: 'assistant', text: 'hi' } }),
    null,
  );
  const err = h.feed(live('session.error'), { message: 'boom' });
  assert.equal(err.kind, 'error');
  assert.equal(err.text, 'boom');
});

test('hint：离线 / 断线时一条都不出（不把补回来的旧事件当成「刚刚」），在线后从未知状态重新开始', () => {
  const h = createHintTracker();
  h.sync('c:1', { id: 'c:1', status: 'running' });
  // 流不活着（active=false）或不在线：怎么都不出
  assert.equal(
    h.feed(live('session.approval', { active: false }), { id: 'a1', kind: 'tool' }),
    null,
  );
  assert.equal(
    h.feed(live('session.update', { online: false }), { id: 'c:1', status: 'waitingApproval' }),
    null,
  );
  assert.equal(
    h.feed(live('session.update', { online: false }), { id: 'c:1', status: 'idle' }),
    null,
  );
  assert.equal(h.feed(live('session.error', { online: false }), { message: 'x' }), null);
  // 页面看到断线：状态清成未知；恢复后第一次 update 是 idle 不算「刚刚结束」
  h.setOnline(false);
  h.setOnline(true);
  assert.equal(h.feed(live('session.update'), { id: 'c:1', status: 'idle' }), null);
  // 恢复后真在等批准：照常提示
  assert.equal(
    h.feed(live('session.update'), { id: 'c:1', status: 'waitingApproval' }).kind,
    'approval',
  );
});

test('streamEvents：订阅着的事件按协议原样交付，已经处理过的 seq 不再交付（不另开通道）', async () => {
  const srv = fakeServer();
  srv.handlers.hello = () => ({ protocol: 1, deviceId: 'dev1' });
  srv.handlers['sessions.subscribe'] = () => ({
    session: { id: 'c:1', title: 'T', status: 'running' },
    watermark: 5,
    approvals: [],
    replay: [],
  });
  srv.handlers['sessions.history'] = () => ({ events: [], approvals: [], watermark: 5 });
  const seen = [];
  const hints = createHintTracker();
  const store = withCache(memoryStore(), memoryStore());
  const c = new PhoneClient({
    store,
    wsFactory: (u, p) => srv.open(u, p),
    timeoutMs: 500,
    streamEvents: (info, data) => {
      seen.push(info);
      hints.feed(info, data);
    },
  });
  c.configure({ host: '192.168.1.20', port: 47800, token: 'tok', deviceId: 'dev1' });
  await c.connect();
  const st = await c.openStream('c:1');
  assert.equal(seen.length, 0, '订阅 / 补历史本身不算新事件');
  st.c.ws.push('session.approval', {
    sessionId: 'c:1',
    seq: 6,
    id: 'a1',
    kind: 'tool',
    toolName: 'Bash',
  });
  await flush();
  assert.equal(seen.length, 1);
  assert.deepEqual(
    {
      id: seen[0].id,
      type: seen[0].type,
      seq: seen[0].seq,
      active: seen[0].active,
      online: seen[0].online,
    },
    { id: 'c:1', type: 'session.approval', seq: 6, active: true, online: true },
  );
  // 已经处理过的 seq（重连 replay）：applyEvent 去重，不该再交付
  c.applyEvent('c:1', 'session.approval', { seq: 6, sessionId: 'c:1', id: 'a1', kind: 'tool' });
  assert.equal(seen.length, 1);
  // 没订阅的会话：不交付
  c.applyEvent('c:2', 'session.update', { seq: 9, sessionId: 'c:2', id: 'c:2', status: 'idle' });
  assert.equal(seen.length, 1);
  // 不注入 streamEvents 时照旧什么都不发生（默认）
  const plain = pairedClient(srv);
  assert.equal(plain.streamEvents, null);
});
