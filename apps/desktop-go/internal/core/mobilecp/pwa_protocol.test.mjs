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

test('parsePairLink 读 nomi-phone://pair# 的 base64url JSON', () => {
  const payload = b64urlEncode(
    JSON.stringify({
      v: 1,
      host: '192.168.1.20',
      port: 47800,
      secret: 's3cret',
      hostname: 'studio',
    }),
  );
  const p = parsePairLink('nomi-phone://pair#' + payload);
  assert.equal(p.host, '192.168.1.20');
  assert.equal(p.port, 47800);
  assert.equal(p.secret, 's3cret');
  assert.equal(p.origin, 'http://192.168.1.20:47800');
  assert.equal(parsePairLink('http://192.168.1.20:47800/'), null);
  // 坏链接：报错但不回显链接内容
  try {
    parsePairLink('nomi-phone://pair#garbage!!');
    assert.fail('should throw');
  } catch (e) {
    assert.equal(e.code, 'BAD_PAIR_LINK');
    assert.ok(!String(e.message).includes('garbage'));
  }
});

test('pair：同源页面直接换凭据，只保存 token 与连接信息', async () => {
  const srv = fakeServer();
  srv.handlers['pair.complete'] = (p) => {
    assert.equal(p.secret, 's3cret');
    return { protocol: 1, token: 'tok-new', device: { id: 'dev9', name: 'iPhone' } };
  };
  const store = withCache(memoryStore(), memoryStore());
  const c = new PhoneClient({ store, wsFactory: (u, p) => srv.open(u, p), timeoutMs: 500 });
  c.configure({ host: '192.168.1.20', port: 47800, token: 'x' });
  const parsed = parsePairLink(
    'nomi-phone://pair#' +
      b64urlEncode(JSON.stringify({ host: '192.168.1.20', port: 47800, secret: 's3cret' })),
  );
  const res = await c.pair(parsed, { onOwnOrigin: true });
  assert.equal(res.token, 'tok-new');
  const saved = JSON.parse(store.get('nomi.mobilecp.v1'));
  assert.deepEqual(
    Object.keys(saved.conn).sort(),
    ['deviceId', 'deviceName', 'host', 'hostname', 'pairedAt', 'port', 'token'].sort(),
  );
  assert.ok(!JSON.stringify(saved).includes('s3cret'), 'pairing secret must not be stored');
  // 不在控制服务自己的来源上：不连，交给调用方去那个来源
  const r2 = await c.pair(parsed, { onOwnOrigin: false });
  assert.equal(r2.redirect, 'http://192.168.1.20:47800');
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
