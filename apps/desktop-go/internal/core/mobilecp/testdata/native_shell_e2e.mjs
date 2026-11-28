// native_shell_e2e_test.go 用的脚本：在 Node 里模拟原生外壳，跑真实的 PWA 客户端（pwa/protocol.js）+
// 外壳桥（apps/mobile/shared/native-bridge.js，和 WebView 里一样以普通脚本加载），连真实的控制服务与中继：
//   - 「钥匙串」是外壳一侧的 Map：桥发来的 secure.set / secure.remove 落在这里；WebView 的 localStorage 是另一个 Map；
//   - ws.open 带 pin 时，外壳先自己拨一条 TLS、算 SHA-256(SPKI) 与 pin 比对，对不上就不开 WebSocket（与
//     ios/…/PinnedWebSocket.swift、android/…/PinnedSocket.kt 的规则一样），对上了再开（自签证书经 NODE_EXTRA_CA_CERTS 信任）；
//     不带 pin（经中继）就直接开。
// 步骤：配对 → 直连 → 「离开局域网」经中继连回 → 钥匙串 / localStorage 里各有什么 → 固定值被改掉后外壳拒绝拨号。
// 输出一行 JSON；不打印任何口令。
import { X509Certificate, createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import tls from 'node:tls';
import vm from 'node:vm';

import { PhoneClient } from '../pwa/protocol.js';

const env = process.env;
const port = Number(env.E2E_PORT);
const deadPort = Number(env.E2E_DEAD_PORT);
const BRIDGE = new URL('../../../../../mobile/shared/native-bridge.js', import.meta.url);
const KEY = 'nomi.mobilecp.v1';

function spkiPin(host, p) {
  return new Promise((resolve) => {
    const s = tls.connect({ host, port: p, servername: host === '127.0.0.1' ? undefined : host, rejectUnauthorized: false }, () => {
      const cert = s.getPeerCertificate();
      s.destroy();
      if (!cert || !cert.raw) return resolve('');
      // SHA-256(SPKI DER)：与 tls.go 的 TLSPin、Swift / Kotlin 外壳里算的是同一个值
      const spki = new X509Certificate(cert.raw).publicKey.export({ type: 'spki', format: 'der' });
      resolve(createHash('sha256').update(spki).digest('hex'));
    });
    s.on('error', () => resolve(''));
  });
}

// 一个「外壳」：keychain 跨实例保留（模拟重启 App），WebView 的 localStorage 也一样
function makeShell(keychain, local, counters) {
  const sockets = new Map();
  const g = {
    URL, Map, Uint8Array, ArrayBuffer, TypeError, Error, JSON, String, Object, btoa, atob,
    localStorage: {
      getItem: (k) => (local.has(k) ? local.get(k) : null),
      setItem: (k, v) => local.set(k, String(v)),
      removeItem: (k) => local.delete(k),
    },
    __nomiNativeInit: { platform: 'ios', secure: Object.fromEntries(keychain) },
  };
  g.globalThis = g;
  const call = (id, type, payload) => g.nomiNative._socket(id, type, payload);
  g.webkit = {
    messageHandlers: {
      nomi: {
        postMessage(m) {
          if (m.op === 'secure.set') keychain.set(m.key, m.value);
          else if (m.op === 'secure.remove') keychain.delete(m.key);
          else if (m.op === 'ws.open') open(m);
          else if (m.op === 'ws.send') {
            const ws = sockets.get(m.id);
            if (ws) ws.send(m.text != null ? m.text : Buffer.from(m.b64, 'base64'));
          } else if (m.op === 'ws.close') {
            const ws = sockets.get(m.id);
            if (ws) ws.close(m.code, m.reason);
          }
        },
      },
    },
  };
  async function open(m) {
    if (m.pin !== null) {
      const u = new URL(m.url);
      const got = await spkiPin(u.hostname, Number(u.port));
      if (got !== m.pin) {
        counters.refused++;
        queueMicrotask(() => {
          call(m.id, 'error', {});
          call(m.id, 'close', { code: 1015, reason: 'certificate pin mismatch' });
        });
        return;
      }
      counters.pinned++;
    } else counters.unpinned++;
    const ws = new WebSocket(m.url, m.protocols);
    ws.binaryType = 'arraybuffer';
    sockets.set(m.id, ws);
    ws.onopen = () => call(m.id, 'open', { protocol: ws.protocol });
    ws.onmessage = (e) =>
      call(m.id, 'message', typeof e.data === 'string' ? { text: e.data } : { b64: Buffer.from(e.data).toString('base64') });
    ws.onerror = () => call(m.id, 'error', {});
    ws.onclose = (e) => {
      sockets.delete(m.id);
      call(m.id, 'close', { code: e.code, reason: e.reason, wasClean: e.wasClean });
    };
  }
  vm.runInNewContext(readFileSync(BRIDGE, 'utf8'), g);
  return g.nomiNative;
}

const out = { steps: [] };
const keychain = new Map();
const local = new Map();
const counters = { pinned: 0, unpinned: 0, refused: 0 };
try {
  let n = makeShell(keychain, local, counters);
  let c = new PhoneClient({ store: n.store, wsFactory: n.wsFactory, timeoutMs: 8000, name: 'Native shell' });
  await c.pair(
    { secret: env.E2E_SECRET, host: '127.0.0.1', port, hostname: '', tlsSpkiSha256: env.E2E_PIN },
    { onOwnOrigin: true },
  );
  out.steps.push('paired');
  await c.connect();
  out.steps.push('direct');
  out.directVia = c.state.via;
  c.closeLink();

  // 「离开局域网」并重启 App：从钥匙串里读回连接信息，原地址连不上，只能经中继
  const saved = JSON.parse(keychain.get(KEY));
  saved.conn.port = deadPort;
  keychain.set(KEY, JSON.stringify(saved));
  n = makeShell(keychain, local, counters);
  c = new PhoneClient({ store: n.store, wsFactory: n.wsFactory, timeoutMs: 8000, name: 'Native shell' });
  if (!c.load()) throw new Error('not loaded from keychain');
  const relayed = await c.connect();
  out.steps.push('relay');
  out.relayVia = c.state.via;
  out.relayReachability = relayed.reachability;
  const devices = await c.link.request('devices.list');
  out.devices = (devices.devices || []).length;
  c.closeLink();

  const conn = JSON.parse(keychain.get(KEY)).conn;
  out.keychainHasToken = !!conn.token;
  out.keychainHasRelayKey = !!(conn.relay && conn.relay.key);
  out.keychainPin = conn.tlsPin === env.E2E_PIN;
  out.localHasToken = [...local.values()].some((v) => v.includes(conn.token));
  out.localHasRelayKey = [...local.values()].some((v) => conn.relay && v.includes(conn.relay.key));
  out.localKeys = [...local.keys()].filter((k) => k === KEY).length;

  // 固定值对不上（例如有人冒充这台电脑）：外壳拒绝拨号，不开 WebSocket
  const bad = JSON.parse(keychain.get(KEY));
  bad.conn.port = port;
  bad.conn.tlsPin = 'b'.repeat(64);
  bad.conn.relay = null; // 不让它退到中继
  keychain.set(KEY, JSON.stringify(bad));
  n = makeShell(keychain, local, counters);
  c = new PhoneClient({ store: n.store, wsFactory: n.wsFactory, timeoutMs: 8000, name: 'Native shell' });
  c.load();
  const before = { ...counters };
  try {
    await c.connect();
    out.badPin = 'connected';
  } catch (e) {
    out.badPin = (e && e.code) || 'error';
  }
  out.badPinRefused = counters.refused - before.refused;
  out.badPinOpened = counters.pinned - before.pinned;
} catch (e) {
  out.error = (e && (e.code || e.message)) || String(e);
}
out.counters = counters;
process.stdout.write(JSON.stringify(out) + '\n');
process.exit(0);
