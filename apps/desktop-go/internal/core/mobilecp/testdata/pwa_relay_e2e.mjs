// relay_e2e_test.go 用的脚本：在 Node 里跑真实的 PWA 客户端（pwa/protocol.js + relaylink.js + relaycrypto.js），
// 用 Node 自带的 WebSocket 连真实的控制服务（自签证书经 NODE_EXTRA_CA_CERTS 信任）与真实的中继服务：
//   1. 局域网上配对（pair.complete，拿到 token 与中继凭据）；
//   2. 直连握手（hello，relay.info 记下中继地址）；
//   3. 「离开局域网」：保存的地址改成一个连不上的端口，再 connect() —— 只能经中继连回电脑；
//   4. 经中继调 hello / devices.list / sessions.list，把结果打印成一行 JSON 给 Go 测试核对。
// 没有任何口令出现在输出里（只打印是否存在）。
import { PhoneClient, memoryStore, withCache } from '../pwa/protocol.js';

const env = process.env;
const port = Number(env.E2E_PORT);
const deadPort = Number(env.E2E_DEAD_PORT);
const out = { steps: [] };
try {
  const store = withCache(memoryStore(), memoryStore());
  const c = new PhoneClient({ store, timeoutMs: 8000, name: 'Node PWA' });
  c.configure({ host: '127.0.0.1', port, token: 'placeholder' });
  const paired = await c.pair(
    { secret: env.E2E_SECRET, host: '127.0.0.1', port, hostname: '', tlsSpkiSha256: env.E2E_PIN },
    { onOwnOrigin: true },
  );
  out.steps.push('paired');
  out.deviceId = paired.device && paired.device.id;
  out.hasRelayKey = !!(c.conn.relay && c.conn.relay.key);
  const direct = await c.connect();
  out.steps.push('direct');
  out.directReachability = direct.reachability;
  out.directVia = c.state.via;
  out.relayUrl = c.conn.relay && c.conn.relay.url;
  out.hasRelayAccess = !!(c.conn.relay && c.conn.relay.access);

  // 离开局域网：原地址连不上
  c.conn.port = deadPort;
  c.save();
  const viaRelay = await c.connect();
  out.steps.push('relay');
  out.relayVia = c.state.via;
  out.relayReachability = viaRelay.reachability;
  out.relayDeviceId = viaRelay.deviceId;
  const devices = await c.link.request('devices.list');
  out.devices = (devices.devices || []).map((d) => d.id);
  try {
    await c.link.request('sessions.list');
    out.sessionsList = 'ok';
  } catch (e) {
    out.sessionsList = e.code;
  }
  try {
    await c.link.request('pair.complete', { secret: 'x', name: 'y' });
    out.pairOverRelay = 'ok';
  } catch (e) {
    out.pairOverRelay = e.code;
  }
  c.closeLink();
} catch (e) {
  out.error = (e && (e.code || e.message)) || String(e);
}
process.stdout.write(JSON.stringify(out) + '\n');
process.exit(0);
